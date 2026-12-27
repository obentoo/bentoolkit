package autoupdate

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// graduationURL returns rawURL asked for the newest commit no later than
// until, or false when the endpoint cannot be asked that.
//
// Both commit-list APIs the registry's track = "commit" records use take the
// same parameter: GitHub's /repos/:owner/:repo/commits and GitLab's
// /projects/:id/repository/commits both accept until=<ISO 8601>, and both
// still answer newest-first, so path "[0]..." reads the snapshot the cooldown
// would have let through. A single-commit endpoint (GitHub /commits/<ref>)
// has no such parameter and is refused.
func graduationURL(rawURL string, until time.Time) (string, bool) {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return "", false
	}
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if !strings.HasSuffix(path, "/commits") {
		return "", false
	}
	q := u.Query()
	q.Set("until", until.UTC().Format(time.RFC3339))
	u.RawQuery = q.Encode()
	return u.String(), true
}

// checkerCooldown is the overlay's cooldown block as the checker reads it:
// loaded once per Checker, read-only. A block that cannot be read disables
// graduation for the run (the apply then fails closed on its own).
type checkerCooldown struct {
	once  sync.Once
	block *cooldown.Block
}

// cooldownDays returns the release delay the cooldown applies to the record,
// or 0 when the record is not under the cooldown: no block, cooldown_days = 0.
func (c *Checker) cooldownDays(cfg *registry.PackageConfig) int {
	c.cooldownState.once.Do(func() {
		c.cooldownState.block, _ = cooldown.Load(c.overlayPath)
	})
	b := c.cooldownState.block
	if b == nil || cfg.CooldownOff() {
		return 0
	}
	if d := cfg.CooldownDaysOverride(); d > 0 {
		return d
	}
	return b.Days
}

// graduationTarget returns the snapshot version and commit a commit-tracked
// line under the cooldown graduates to: the newest upstream commit at least
// the cooldown's days old, versioned on the same base and suffix as the
// candidate. Empty when the line is not under the cooldown, its URL cannot be
// asked for an older commit, or the lookup fails (logged; the candidate is
// still masked, only the graduation waits for the next check).
func (c *Checker) graduationTarget(ctx context.Context, pkg string, cfg *registry.PackageConfig, currentVersion string) (version, sha string) {
	days := c.cooldownDays(cfg)
	if days == 0 {
		return "", ""
	}
	until := c.now().AddDate(0, 0, -days)
	gURL, ok := graduationURL(cfg.URL, until)
	if !ok {
		return "", ""
	}
	gCfg := *cfg
	gCfg.URL = gURL
	info, err := c.fetchCommitInfo(ctx, &gCfg)
	if err != nil {
		c.logger().Warn("cooldown: graduation lookup failed; the candidate is masked, the installable snapshot waits for the next check",
			"package", pkg, "err", fmt.Errorf("asking %s for a commit before %s: %w", pkg, until.Format(time.RFC3339), err))
		return "", ""
	}
	info.NewBase = graduationBase(cfg, info)
	version, _ = commitTrackedVersion(currentVersion, info)
	return version, info.SHA
}

// graduationBase returns the base a graduation target may adopt from info, or
// "" to keep the installable snapshot's own base.
//
// fetchCommitInfo resolves base_from = "file" and "tag" from upstream as it is
// NOW -- the file on the default branch, the highest tag of the family -- not
// as it was at the older commit a graduation asks for. Adopting that base
// relabels the old commit as a snapshot of a release it predates: on
// 2026-12-18 vulkan-headers' 27673755, one commit before v1.4.372, graduated as
// 1.4.372_p20261210, which orders above the 1.4.372 release itself. Only an
// exact tag is a fact about that very commit; a commit-title scan reads the
// until-bounded list, so its titles are the commit's own ancestors.
func graduationBase(cfg *registry.PackageConfig, info *commitInfo) string {
	switch cfg.BaseFrom {
	case "tag":
		if info.BaseIsExactTag {
			return info.NewBase
		}
		return ""
	case "file":
		return ""
	}
	return info.NewBase
}

// snapshotDate returns the YYYYMMDD a snapshot version carries after its _p or
// _pre suffix, or "" when version is not a dated snapshot.
func snapshotDate(version string) string {
	i := strings.LastIndex(version, "_p")
	if i < 0 {
		return ""
	}
	rest := strings.TrimPrefix(version[i+2:], "re")
	if j := strings.Index(rest, "-r"); j >= 0 {
		rest = rest[:j]
	}
	if len(rest) != 8 || strings.Trim(rest, "0123456789") != "" {
		return ""
	}
	return rest
}

// liberatedVersion returns the newest version of the record's release line
// that the cooldown block does not mask: what a user installs today. Empty
// when every version of the line is masked.
func (a *Applier) liberatedVersion(key string) (string, error) {
	line, err := ebuilds.LineVersions(a.logger(), a.overlayPath, key, a.configs[key].Series)
	if err != nil {
		return "", err
	}
	a.cooldown.mu.Lock()
	block, berr := a.cooldownLocked()
	best, err := newestUnmasked(block, key, line)
	a.cooldown.mu.Unlock()
	if berr != nil {
		return "", berr
	}
	return best, err
}

// newestUnmasked returns the newest of line, a release line of key, that block
// does not mask. A nil block masks nothing.
func newestUnmasked(block *cooldown.Block, key string, line []string) (string, error) {
	category, name, ok := ebuilds.SplitPkgAtom(key)
	if !ok {
		return "", fmt.Errorf("%q is not a category/package atom", key)
	}
	masked := map[string]bool{}
	if block != nil {
		for _, e := range block.Entries {
			if e.Package == category+"/"+name {
				masked[e.Version] = true
			}
		}
	}
	best := ""
	for _, v := range line {
		if masked[v] {
			continue
		}
		if best == "" || ebuild.CompareVersions(v, best) > 0 {
			best = v
		}
	}
	return best, nil
}

// graduationBump is the bump a graduation makes for the candidate entry upd:
// from current, the line's newest unmasked version, to the target the check
// queued. Check and apply build it here alone, so the inputs a check records
// beside the target's staged tree are the ones the apply digests again.
func graduationBump(key, current string, upd PendingUpdate) PendingUpdate {
	return PendingUpdate{
		Package:        key,
		CurrentVersion: current,
		NewVersion:     upd.GraduateVersion,
		CommitHash:     upd.GraduateCommit,
		Status:         StatusPending,
		DetectedAt:     upd.DetectedAt,
	}
}

// graduationSkip returns why no graduation from current to upd's target is
// attempted, or "" when one is. A target already in the overlay is an earlier
// candidate, published and masked: restaging it would overwrite a proven
// ebuild. The line's maturing version is released when its own days are over.
func graduationSkip(overlayPath, key, current string, upd PendingUpdate) string {
	switch {
	case upd.GraduateVersion == "":
		return "no graduation target was queued"
	case current == "":
		return "every version of the line is masked"
	case ebuild.CompareVersions(upd.GraduateVersion, current) <= 0:
		return fmt.Sprintf("the installable snapshot %s is already at or past the target %s", current, upd.GraduateVersion)
	}
	// A higher version is not a newer commit when only the base moved: the
	// target must be a later snapshot than the one users install, or the
	// graduation republishes the same commit (or an older one) under a new
	// name. Seen 2026-12-18: vulkan-loader 1.4.371_p20261215 -> 1.4.372_p20261210.
	if cd, td := snapshotDate(current), snapshotDate(upd.GraduateVersion); cd != "" && td != "" && td <= cd {
		return fmt.Sprintf("the target %s is not a later snapshot than the installable %s (commit date %s, not after %s)",
			upd.GraduateVersion, current, td, cd)
	}
	if cand, err := publishedCandidate(overlayPath, key, upd.GraduateVersion); err == nil {
		if _, statErr := os.Stat(cand.ebuildPath); statErr == nil {
			return fmt.Sprintf("the target %s is already in the overlay as an earlier candidate, released when its own days are over", upd.GraduateVersion)
		}
	}
	return ""
}

// GraduationUpdates returns the graduation bump of every update that queues a
// graduation target (PendingUpdate.GraduateVersion) still worth attempting,
// in the order of updates. --check plans and proves each one beside its
// candidate, so --apply can graduate it under the rule that publishes only
// proven bumps. CurrentVersion is the line's newest unmasked version. A line
// whose versions cannot be read, or an unreadable cooldown block, yields no
// bump (logged); --apply then skips the graduation as unproven.
func GraduationUpdates(logger *slog.Logger, overlayPath string, configs map[string]registry.PackageConfig, updates []PendingUpdate) []PendingUpdate {
	if logger == nil {
		logger = slog.Default()
	}
	var out []PendingUpdate
	var block *cooldown.Block
	loaded := false
	for _, upd := range updates {
		if upd.GraduateVersion == "" {
			continue
		}
		if !loaded {
			var err error
			block, err = cooldown.Load(overlayPath)
			if err != nil {
				logger.Warn("cooldown: graduation targets not planned: the cooldown block cannot be read", "err", err)
				return nil
			}
			loaded = true
		}
		line, err := ebuilds.LineVersions(logger, overlayPath, upd.Package, configs[upd.Package].Series)
		var current string
		if err == nil {
			current, err = newestUnmasked(block, upd.Package, line)
		}
		if err != nil {
			logger.Warn("cooldown: graduation target not planned: the line's unmasked version cannot be read",
				"package", upd.Package, "version", upd.GraduateVersion, "err", err)
			continue
		}
		if why := graduationSkip(overlayPath, upd.Package, current, upd); why != "" {
			logger.Debug("cooldown: graduation target not planned", "package", upd.Package, "version", upd.GraduateVersion, "reason", why)
			continue
		}
		out = append(out, graduationBump(upd.Package, current, upd))
	}
	return out
}

// graduationView returns a view of the Applier that bumps key to the
// graduation target of upd, from current, on its own throwaway pending list,
// so the candidate's pending entry, its status and the registry pin are never
// touched. It never sweeps the package directory: the candidate apply that
// follows stages from the version it resolved before the graduation, and owns
// the --clean sweep. done removes the list.
func (a *Applier) graduationView(key, current string, upd PendingUpdate) (view *Applier, done func(), err error) {
	dir, err := os.MkdirTemp("", "bentoo-graduate-")
	if err != nil {
		return nil, nil, fmt.Errorf("creating the pending list of %s's graduation: %w", key, err)
	}
	done = func() {
		if err := os.RemoveAll(dir); err != nil {
			a.logger().Warn("cooldown: graduation left its temporary pending list behind", "dir", dir, "err", err)
		}
	}
	pl, err := NewPendingList(dir)
	if err == nil {
		err = pl.Add(graduationBump(key, current, upd))
	}
	if err != nil {
		done()
		return nil, nil, fmt.Errorf("queueing %s-%s: %w", key, upd.GraduateVersion, err)
	}
	v := *a
	v.pending = pl
	v.pendingDeleteFn = pl.Delete
	v.setVersionsFn = func(string, map[string]string) error { return nil }
	v.graduating = true
	v.adoptedRoot = ""
	v.clean = false
	return &v, done, nil
}

// GraduationTargetNote marks the check row of a graduation target.
const GraduationTargetNote = "graduation target of the cooldown: --apply moves the installable snapshot " +
	"to this version, unmasked, on this check's proof"

// ValidateGraduation proves the graduation target the check queued beside
// pkg's candidate, as Validate proves the candidate: staged under its own
// version, from the line's newest unmasked version, with the record --apply
// reads before it graduates. It publishes nothing and never returns an error;
// a target that is not worth attempting is reported SKIPPED with the reason.
func (a *Applier) ValidateGraduation(ctx context.Context, pkg string, ceiling validate.Depth) validate.EbuildResult {
	upd, found := a.pending.Get(pkg)
	if !found {
		return checkSkipped(pkg, "", fmt.Sprintf("%s is no longer in the pending list, so there was no graduation target to validate", pkg))
	}
	current, err := a.liberatedVersion(pkg)
	if err != nil {
		return checkSkipped(pkg, upd.GraduateVersion, fmt.Sprintf("the unmasked version of %s could not be read: %v", pkg, err))
	}
	if why := graduationSkip(a.overlayPath, pkg, current, *upd); why != "" {
		return checkSkipped(pkg, upd.GraduateVersion, why+", so no graduation was validated")
	}
	view, done, err := a.graduationView(pkg, current, *upd)
	if err != nil {
		return checkSkipped(pkg, upd.GraduateVersion, err.Error())
	}
	defer done()
	view.reporter = &relabelledReporter{inner: a.reporter, from: pkg,
		id: pkg + "@graduation", label: fmt.Sprintf(i18n.T("%s (graduation to %s)"), pkg, upd.GraduateVersion)}
	res := view.Validate(ctx, pkg, ceiling)
	res.Notes = append(res.Notes, GraduationTargetNote)
	requested, err := validate.ParseDepth(res.DepthRequested)
	if err != nil {
		requested = validate.DepthNone
	}
	a.logger().Info("cooldown: graduation target validated", "package", pkg, "from", current,
		"version", upd.GraduateVersion, "state", proofState(res.Gates, requested))
	return res
}

// applyGraduation bumps the line's newest unmasked version to the graduation
// target the check queued (PendingUpdate.GraduateVersion), through the same
// apply as any bump — staging, gates, promotion, md5-cache — but unmasked: the
// target is already the cooldown's days old upstream.
//
// It runs on a graduation view (graduationView). The apply publishes only a
// proof the check that queued the target took: one recorded before upd's
// DetectedAt is refused, as an older check's proof of the same version would
// be about another day's line. Nothing is done when the line has no unmasked
// version, is already at or past the target, or holds it already, or when no
// such proof exists; the last is logged at DEBUG only. The returned result is
// nil when nothing was attempted.
func (a *Applier) applyGraduation(ctx context.Context, key string, upd PendingUpdate) *ApplyResult {
	current, err := a.liberatedVersion(key)
	if err != nil {
		a.logger().Warn("cooldown: graduation skipped: the line's unmasked version cannot be read", "package", key, "err", err)
		return nil
	}
	if why := graduationSkip(a.overlayPath, key, current, upd); why != "" {
		a.logger().Debug("cooldown: graduation skipped", "package", key, "version", upd.GraduateVersion, "reason", why)
		return nil
	}
	view, done, err := a.graduationView(key, current, upd)
	if err != nil {
		a.logger().Warn("cooldown: graduation skipped", "package", key, "err", err)
		return nil
	}
	defer done()
	view.proofNotBefore = upd.DetectedAt
	view.reporter = tui.Noop()
	// The error is also on res.Error, logged below; a failed graduation never
	// fails the candidate, so it is not returned.
	res, _ := view.Apply(ctx, key)
	if res != nil && res.Unproven {
		// Nothing was attempted: the check that queued the target did not
		// prove it (refuseUnproven logged it at DEBUG). The candidate apply
		// goes on.
		return nil
	}
	if res != nil {
		res.Graduation = true
		if res.Success {
			a.logger().Info("cooldown: graduated", "package", key, "from", current, "version", res.NewVersion,
				"validation", res.ValidationSource)
		} else if res.Error != nil {
			a.logger().Warn("cooldown: graduation failed; the installable snapshot stays where it was",
				"package", key, "version", upd.GraduateVersion, "err", res.Error)
		}
	}
	return res
}

// relabelledReporter forwards to inner, moving the task with id from to its
// own id and label: a graduation target is validated under its candidate's
// package name, and the live region keys a task by id.
type relabelledReporter struct {
	inner           tui.Reporter
	from, id, label string
}

func (r *relabelledReporter) task(id string) string {
	if id == r.from {
		return r.id
	}
	return id
}

func (r *relabelledReporter) BatchStart(total int) { r.inner.BatchStart(total) }
func (r *relabelledReporter) TaskStart(id, label string) {
	if id == r.from {
		id, label = r.id, r.label
	}
	r.inner.TaskStart(id, label)
}
func (r *relabelledReporter) TaskStage(id, stage string) { r.inner.TaskStage(r.task(id), stage) }
func (r *relabelledReporter) TaskProgress(id string, frac float64) {
	r.inner.TaskProgress(r.task(id), frac)
}
func (r *relabelledReporter) TaskLine(id string, stream tui.Stream, text string, eol bool) {
	r.inner.TaskLine(r.task(id), stream, text, eol)
}
func (r *relabelledReporter) TaskDone(id string, ok bool, summary, capturedOutput string) {
	r.inner.TaskDone(r.task(id), ok, summary, capturedOutput)
}
func (r *relabelledReporter) TaskDoneHint(id string, ok bool, summary, hint, capturedOutput string) {
	tui.TaskDoneWithHint(r.inner, r.task(id), ok, summary, hint, capturedOutput)
}
func (r *relabelledReporter) TaskSkipped(id, summary, hint string) {
	tui.TaskSkippedWithHint(r.inner, r.task(id), summary, hint)
}
func (r *relabelledReporter) Log(level, text string)   { r.inner.Log(level, text) }
func (r *relabelledReporter) BatchDone(summary string) { r.inner.BatchDone(summary) }
