package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// cooldownState is the run's cooldown block, shared by every package an
// Applier promotes. The apply command loads and sweeps it, then hands it over
// with WithApplierCooldown; an Applier given none loads it from the overlay
// on first use. Every read and write of the block runs under mu: ApplyAll
// promotes packages concurrently, and Add+Save must not interleave.
type cooldownState struct {
	mu     sync.Mutex
	loaded bool
	lined  bool             // the block's entries without a line had theirs told (ResolveCooldownLines)
	block  *cooldown.Block  // nil = cooldown disabled for this overlay
	err    error            // the block could not be loaded or saved: fail closed
	run    []cooldown.Entry // the entries added in this run (see place)
}

// place records the set of the versions of group masked in this run, which belong
// together (cooldown.Block.Place). Callers hold s.mu.
func (s *cooldownState) place(group string) {
	if group == "" {
		return
	}
	s.block.Place(slices.DeleteFunc(slices.Clone(s.run), func(e cooldown.Entry) bool { return e.Group != group }))
}

// WithApplierCooldown hands the Applier the run's cooldown block, already
// swept by the caller. A nil block with a nil loadErr means cooldown is off
// for this overlay. A non-nil loadErr refuses every promotion that needs an
// entry while the rest of the run continues.
func WithApplierCooldown(block *cooldown.Block, loadErr error) ApplierOption {
	return func(a *Applier) {
		a.cooldown = &cooldownState{loaded: true, block: block, err: loadErr}
	}
}

// WithApplierNowFunc injects the clock that stamps cooldown entries. The
// default is time.Now; a nil fn is ignored.
func WithApplierNowFunc(fn func() time.Time) ApplierOption {
	return func(a *Applier) {
		if fn != nil {
			a.nowFn = fn
		}
	}
}

func (a *Applier) now() time.Time {
	if a.nowFn != nil {
		return a.nowFn()
	}
	return time.Now()
}

// cooldownLocked returns the run's block, loading it on first use. Callers
// hold a.cooldown.mu.
func (a *Applier) cooldownLocked() (*cooldown.Block, error) {
	s := a.cooldown
	if !s.loaded {
		s.block, s.err = cooldown.Load(a.overlayPath)
		s.loaded = true
	}
	if s.block != nil && !s.lined {
		ResolveCooldownLines(a.logger(), a.overlayPath, s.block, a.configs)
		s.lined = true
	}
	return s.block, s.err
}

// CooldownGroup is the sorted set {pkg} ∪ cooldown_with joined by ",", or
// empty without cooldown_with. The registry enforces a clique, so every member
// derives the same string.
func CooldownGroup(pkg string, cfg registry.PackageConfig) string {
	if len(cfg.CooldownWith) == 0 {
		return ""
	}
	members := append([]string{pkg}, cfg.CooldownWith...)
	slices.Sort(members)
	return strings.Join(slices.Compact(members), ",")
}

// cooldownMask masks the version about to be promoted: it runs after
// the promotion decision and before the candidate reaches the published
// overlay. An error refuses the promotion. ebuildPath is the candidate's
// ebuild (staged or in place), read for the unkeyworded exemption.
//
// The versions the new one leaves behind stay masked here; retireSuperseded takes
// them out once the promotion completed. Dropping them now would leave an old
// ebuild visible and unmasked if the promotion failed.
//
// This is a DELIBERATE EXCEPTION to completeApply's warn-only rule: a bump
// published unmasked because its cooldown entry could not be written is the
// exact failure the cooldown exists to prevent, so here a write error or an
// unreadable block fails closed.
func (a *Applier) cooldownMask(ctx context.Context, key, currentVersion, version, ebuildPath string, result *ApplyResult) error {
	cfg := a.configs[key]
	if cfg.CooldownOff() {
		return nil // even under a malformed block: no entry is needed
	}
	category, name, ok := ebuilds.SplitPkgAtom(key)
	if !ok {
		return fmt.Errorf("cooldown: %q is not a category/package atom", key)
	}
	pkg := category + "/" + name
	if a.graduating {
		result.CooldownSkipped = exemptGraduation
		return nil // already the cooldown's days old upstream
	}
	if reason := a.cooldownAutoExempt(pkg, key, name, version, ebuildPath); reason != "" {
		result.CooldownSkipped = reason
		a.logger().Info("cooldown: promoted unmasked", "package", pkg, "version", version, "reason", reason)
		return nil
	}
	if reason := a.advisoryExempt(ctx, key, pkg, currentVersion, version); reason != "" {
		result.CooldownSkipped = reason
		a.logger().Info("cooldown: promoted unmasked", "package", pkg, "version", version, "reason", reason)
		return nil
	}

	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()
	block, err := a.cooldownLocked()
	if err != nil {
		return fmt.Errorf("cooldown: refusing to promote %s-%s unmasked: %w", pkg, version, err)
	}
	if block == nil {
		return nil // no block, no cooldown
	}
	if err := cooldown.ValidateAtom(pkg, version); err != nil {
		return fmt.Errorf("cooldown: refusing to promote %s-%s: %w", pkg, version, err)
	}
	entry := cooldown.Entry{
		Package: pkg,
		Version: version,
		Since:   a.now().UTC().Truncate(time.Second),
		Origin:  cooldown.OriginAutoupdate,
		Group:   CooldownGroup(pkg, cfg),
		Line:    key,
		Days:    cfg.CooldownDaysOverride(),
	}
	added := block.Add(entry)
	if added {
		a.cooldown.run = append(a.cooldown.run, entry)
		a.cooldown.place(entry.Group)
	}
	if err := block.Save(a.overlayPath); err != nil {
		// The block in memory may now disagree with the disk; every later
		// promotion of this run that needs an entry is refused too.
		a.cooldown.err = fmt.Errorf("an earlier cooldown save failed: %w", err)
		return fmt.Errorf("cooldown: refusing to promote %s-%s unmasked: %w", pkg, version, err)
	}
	if added {
		result.CooldownAdded = append(result.CooldownAdded, entry)
		a.logger().Info("cooldown: entry added", "package", pkg, "version", version, "line", key,
			"eligible", block.EntryEligible(entry).UTC().Format(time.RFC3339))
	}
	return nil
}

// installable returns the lookup of the newest version of a release line users
// can install (a snapshot that graduated and a bump committed without a mask can
// stand above one that matures). It answers "" when there is none or the line
// cannot be read: then nothing masked is taken for one nobody waits for.
func (a *Applier) installable(block *cooldown.Block) cooldown.Installable {
	masked := maskedInBlock(block)
	return func(pkg, key string) string {
		line, err := ebuilds.LineVersions(a.logger(), a.overlayPath, key, a.configs[key].Series)
		if err != nil {
			a.logger().Warn("cooldown: the release line cannot be read; no masked version is retired as outdated", "package", pkg, "line", key, "err", err)
			return ""
		}
		return newestOf(installableVersions(a.logger(), a.overlayPath, pkg, line, masked[pkg]))
	}
}

// superseded returns the masked versions of the release line key that version,
// just published, leaves behind. A masked one replaces the line's latest and what
// nobody waits for (cooldown.Block.Superseded); one released at once leaves
// nobody waiting for the older ones (OlderInLine). skipped is why version was not
// masked, or "". A block that cannot be read names none: the versions stay masked.
func (a *Applier) superseded(key, version, skipped string) []string {
	cfg := a.configs[key]
	if cfg.CooldownOff() || skipped == exemptUnkeyworded || skipped == exemptGraduation {
		return nil // no cooldown, users do not have it, or its candidate's apply does this
	}
	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()
	block, err := a.cooldownLocked()
	if err != nil || block == nil {
		return nil
	}
	pkg := PackageAtom(key)
	entries := block.Superseded(pkg, key, version, a.installable(block))
	if skipped != "" {
		entries = block.OlderInLine(pkg, key, version, a.installable(block))
	}
	var out []string
	for _, e := range entries {
		if e.Version != version {
			out = append(out, e.Version)
		}
	}
	return out
}

// withdrawUnpublishedCooldown drops the entries cooldownMask added for an
// apply that did not publish its version: a vendor tarball left "upload
// pending", a failed upload, a promotion that failed and was rolled back. The
// entry was written before publication so the version can never be visible
// unmasked; once the apply ends without it, the entry would only start the
// cooldown clock early and mask a version the tree does not hold. The apply
// that later publishes the version adds the entry with its own time.
//
// An entry whose ebuild is still in the published overlay (a rollback that
// could not remove it) is kept: there the mask is what protects the users.
func (a *Applier) withdrawUnpublishedCooldown(result *ApplyResult) {
	if result == nil || result.Success || len(result.CooldownAdded) == 0 {
		return
	}
	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()
	block, err := a.cooldownLocked()
	if err != nil || block == nil {
		return
	}
	var kept, withdrawn []cooldown.Entry
	for _, e := range result.CooldownAdded {
		if _, statErr := os.Stat(a.sweeper().ebuildPath(e.Package, e.Version)); !errors.Is(statErr, os.ErrNotExist) {
			kept = append(kept, e)
			continue
		}
		if block.Remove(e.Package, e.Version) {
			withdrawn = append(withdrawn, e)
			a.cooldown.run = slices.DeleteFunc(a.cooldown.run, func(r cooldown.Entry) bool { return r.Atom() == e.Atom() })
			a.cooldown.place(e.Group)
		}
	}
	if len(withdrawn) == 0 {
		return
	}
	if err := block.Save(a.overlayPath); err != nil {
		a.cooldown.err = fmt.Errorf("an earlier cooldown save failed: %w", err)
		a.logger().Warn("cooldown: the entry of an unpublished version could not be withdrawn; it stays in the block until the sweep",
			"package", result.Package, "err", err)
		return
	}
	result.CooldownAdded = kept
	for _, e := range withdrawn {
		a.logger().Info("cooldown: entry withdrawn, the version was not published",
			"package", e.Package, "version", e.Version, "line", e.Line)
	}
}

// Why a version was not masked, where nothing masked before it is retired for it:
// an ebuild without KEYWORDS gives users nothing to install, so the older ones keep
// waiting, and what a graduation passed is retired with its candidate's apply.
const (
	exemptUnkeyworded = "unkeyworded"
	exemptGraduation  = "graduation"
)

// cooldownAutoExempt returns why the version needs no cooldown entry, or "".
//
//   - --urgent named the package or its record: a security fix must not wait.
//   - ::gentoo ships the very same version AND the candidate is ::gentoo's
//     copy plus only a mirror's changes (derivedFromGentoo): such a copy (a
//     PYTHON_COMPAT mirror, say) adds no release ::gentoo users do not already
//     get, so holding it back protects nobody. A copy carried forward from our
//     previous version is not that release, whatever its file is named.
//   - the ebuild carries no KEYWORDS: Portage already refuses it without an
//     explicit ** acceptance, which is a stronger gate than the cooldown.
func (a *Applier) cooldownAutoExempt(pkg, key, name, version, ebuildPath string) string {
	if a.urgent[pkg] || a.urgent[key] {
		return "urgent"
	}
	if a.gentooPath != "" {
		category, _, _ := ebuilds.SplitPkgAtom(pkg)
		theirs := filepath.Join(a.gentooPath, category, name, name+"-"+version+".ebuild")
		if _, err := os.Stat(theirs); err == nil && derivedFromGentooCopy(ebuildPath, theirs) {
			return "same version in ::gentoo"
		}
	}
	if ebuildPath != "" && !ebuildHasKeywords(ebuildPath) {
		return exemptUnkeyworded
	}
	return ""
}

// keywordsAssignRe matches an uncommented KEYWORDS assignment with a value.
var keywordsAssignRe = regexp.MustCompile(`(?m)^[ \t]*KEYWORDS="[^"]*[^"\s][^"]*"`)

// ebuildHasKeywords reports whether the ebuild assigns a non-empty KEYWORDS
// anywhere outside a comment. A conditional assignment (the usual 9999 /
// release split) counts. An unreadable ebuild counts as keyworded, so a read
// failure never turns into a skipped cooldown.
func ebuildHasKeywords(path string) bool {
	data, err := os.ReadFile(filepath.Clean(path)) //nolint:gosec // G703: path is the candidate ebuild in the overlay or its staged tree; the result only decides a cooldown exemption
	if err != nil {
		return true
	}
	return keywordsAssignRe.Match(data)
}

// retireSuperseded removes the masked versions this promotion leaves behind
// (superseded): first their ebuilds (and the Manifest's distfiles with them), then
// their block entries. It runs only after a completed promotion and is warn-only,
// like the rest of completeApply: a version that could not be removed simply
// stays masked, and the next apply or sweep retries — its entry is dropped
// only once its ebuild is gone.
//
// ApplyAll runs it for a cooldown_with group after its last apply: what a member
// leaves behind depends on which of its partners were published too.
func (a *Applier) retireSuperseded(ctx context.Context, key, newVersion string, result *ApplyResult) {
	atom := PackageAtom(key)
	remove := a.superseded(key, newVersion, result.CooldownSkipped)
	if len(remove) == 0 {
		return
	}
	slices.SortFunc(remove, ebuild.CompareVersions)
	plan, err := a.sweeper().execute(ctx, atom, sweepPlan{Remove: remove}, newVersion)
	if err != nil {
		a.logger().Warn("cooldown: superseded candidate not fully removed; it stays masked",
			"package", atom, "versions", strings.Join(remove, ","), "err", err)
	}
	gone := plan.Remove
	for _, v := range remove {
		if _, statErr := os.Stat(a.sweeper().ebuildPath(atom, v)); errors.Is(statErr, os.ErrNotExist) && !slices.Contains(gone, v) {
			gone = append(gone, v) // already absent: its entry can go too
		}
	}
	if len(gone) == 0 {
		return
	}
	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()
	block, err := a.cooldownLocked()
	if err != nil || block == nil {
		return
	}
	for _, v := range gone {
		block.Remove(atom, v)
	}
	if err := block.Save(a.overlayPath); err != nil {
		a.cooldown.err = fmt.Errorf("an earlier cooldown save failed: %w", err)
		a.logger().Warn("cooldown: superseded entries removed from disk but the block could not be saved; the sweep drops them as stale",
			"package", atom, "err", err)
		return
	}
	result.CooldownRetired = append(result.CooldownRetired, gone...)
	// A coupled one's --clean ran before its batch was done and listed them.
	for _, v := range gone {
		delete(result.CleanKept, v)
	}
	for _, v := range gone {
		a.logger().Info("cooldown: superseded candidate retired", "package", atom, "version", v, "by", newVersion)
	}
}

// cooldownHeldFor returns the versions of atom the run's block holds in the
// tree: what --clean must keep. cfgs are the registry records, whose release
// lines each keep the version users install. A block that cannot be read is an
// error, so the sweep refuses rather than delete what might be held.
func (a *Applier) cooldownHeldFor(atom string, cfgs map[string]registry.PackageConfig) ([]string, error) {
	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()
	block, err := a.cooldownLocked()
	if err != nil {
		return nil, fmt.Errorf("the cooldown block cannot be read, so nothing is swept: %w", err)
	}
	return heldVersions(a.logger(), a.overlayPath, block, cfgs)[atom], nil
}

// heldVersions returns, per package with an entry, the versions that must
// stay in the tree: Block.Held over the directory — every masked version and
// what users install below the newest one — plus, for each registry record
// (release line: ":slot" and series) holding a masked version, the version of
// THAT line users install today (lineInstallable). A directory with two lines
// under cooldown at once keeps one installable version per line. A line in a
// cooldown_with group also keeps what users can install it with its partners at
// (installableTogether). nil for a nil block.
func heldVersions(log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig) map[string][]string {
	if block == nil {
		return nil
	}
	masked := maskedInBlock(block)
	held := block.Held(func(pkg string) []string {
		category, name, ok := ebuilds.SplitPkgAtom(pkg)
		if !ok {
			return nil
		}
		paths, err := ebuilds.FindEbuilds(filepath.Join(overlayPath, category, name))
		if err != nil {
			return nil // no directory: nothing present to hold
		}
		_, nonLive := splitEbuildVersions(paths, category, name)
		if usable := installableVersions(log, overlayPath, pkg, nonLive, masked[pkg]); len(usable) > 0 {
			return usable
		}
		return nonLive
	})
	for _, key := range slices.Sorted(maps.Keys(cfgs)) {
		category, name, ok := ebuilds.SplitPkgAtom(key)
		if !ok {
			continue
		}
		atom := category + "/" + name
		coupled := cfgs[key].CooldownWith
		if len(masked[atom]) == 0 && len(coupled) == 0 {
			continue
		}
		line, err := ebuilds.LineVersions(log, overlayPath, key, cfgs[key].Series)
		if err != nil {
			continue // unreadable directory: planSweep fails on it anyway
		}
		keep := installableTogether(log, overlayPath, atom, line, coupled, masked)
		if slices.ContainsFunc(line, func(v string) bool { return slices.Contains(masked[atom], v) }) { // one of this line waits
			keep = append(keep, lineInstallable(log, overlayPath, atom, line, masked[atom]))
		}
		for _, v := range keep {
			if v != "" && !slices.Contains(held[atom], v) {
				held[atom] = append(held[atom], v)
			}
		}
		slices.SortFunc(held[atom], ebuild.CompareVersions)
	}
	return held
}

// installableTogether returns the versions of line, a release line of atom, that
// keep an installable set of a cooldown_with group in the tree while newer versions
// are masked or were released apart: the newest one that each partner also has
// installable, and the newest one that all of them have. Versions match by number,
// a revision aside, since a partner is pinned with ~. Members with numbers of their
// own (openshot, libopenshot) match by accident or not at all.
func installableTogether(log *slog.Logger, overlayPath, atom string, line, partners []string, masked map[string][]string) []string {
	if len(partners) == 0 {
		return nil
	}
	upstream := func(v string) string { return ebuilds.RevisionSuffixRegex.ReplaceAllString(v, "") }
	usable := installableVersions(log, overlayPath, atom, line, masked[atom])
	shared := usable
	var keep []string
	for _, partner := range partners {
		category, name, ok := ebuilds.SplitPkgAtom(partner)
		if !ok {
			continue
		}
		paths, err := ebuilds.FindEbuilds(filepath.Join(overlayPath, category, name))
		if err != nil {
			continue // nothing of the partner to go with
		}
		_, theirs := splitEbuildVersions(paths, category, name)
		theirs = installableVersions(log, overlayPath, partner, theirs, masked[partner])
		lacks := func(v string) bool {
			return !slices.ContainsFunc(theirs, func(t string) bool { return upstream(t) == upstream(v) })
		}
		keep = append(keep, newestOf(slices.DeleteFunc(slices.Clone(usable), lacks)))
		shared = slices.DeleteFunc(slices.Clone(shared), lacks)
	}
	return append(keep, newestOf(shared))
}

// maskedInBlock returns the versions block masks, per package.
func maskedInBlock(block *cooldown.Block) map[string][]string {
	masked := map[string][]string{}
	for _, e := range block.Entries {
		masked[e.Package] = append(masked[e.Package], e.Version)
	}
	return masked
}

// lineInstallable returns the version of line, a release line of atom, users
// install today: the newest installable one. Without any it is the newest that
// the cooldown does not mask, the closest thing to it; "" when every version is
// masked.
func lineInstallable(log *slog.Logger, overlayPath, atom string, line, masked []string) string {
	if v := newestOf(installableVersions(log, overlayPath, atom, line, masked)); v != "" {
		return v
	}
	return newestOf(slices.DeleteFunc(slices.Clone(line), func(v string) bool { return slices.Contains(masked, v) }))
}

// installableVersions returns the versions of atom among candidates that a user
// can install: not in masked (the cooldown's), not masked by hand in the
// overlay's profiles/package.mask, and with KEYWORDS. Portage refuses
// an ebuild without them, so it gives users nothing. nil when the hand masks
// cannot be read.
func installableVersions(log *slog.Logger, overlayPath, atom string, candidates, masked []string) []string {
	category, name, ok := ebuilds.SplitPkgAtom(atom)
	if !ok {
		return nil
	}
	masks, err := readOverlayMasks(overlayPath, atom)
	if err != nil {
		logging.OrDiscard(log).Warn("cooldown: the hand masks cannot be read, so no version is taken for installable", "package", atom, "err", err)
		return nil
	}
	dir := filepath.Join(overlayPath, category, name)
	byHand := maskedVersions(masks, dir, name, candidates)
	var out []string
	for _, v := range candidates {
		if _, hidden := byHand[v]; !hidden && !slices.Contains(masked, v) && ebuildHasKeywords(filepath.Join(dir, name+"-"+v+".ebuild")) {
			out = append(out, v)
		}
	}
	return out
}

// newestOf is the highest of versions, "" when there is none.
func newestOf(versions []string) string {
	if len(versions) == 0 {
		return ""
	}
	return slices.MaxFunc(versions, ebuild.CompareVersions)
}

// loadHeldVersions loads the overlay's block and returns heldVersions for it.
func loadHeldVersions(log *slog.Logger, overlayPath string, cfgs map[string]registry.PackageConfig) (map[string][]string, error) {
	block, err := cooldown.Load(overlayPath)
	if err != nil {
		return nil, fmt.Errorf("the cooldown block cannot be read, so nothing is swept or reported unclaimed: %w", err)
	}
	return heldVersions(log, overlayPath, block, cfgs), nil
}
