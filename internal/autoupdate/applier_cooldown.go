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
	run    []cooldown.Entry // the entries added in this run (see alignGroup)
}

// alignGroup gives the versions of entry's cooldown_with group masked in this
// run entry's own time (cooldown.Block.Align). Callers hold s.mu.
func (s *cooldownState) alignGroup(entry cooldown.Entry) {
	if entry.Group != "" {
		var mates []cooldown.Entry
		for _, e := range s.run {
			if e.Group == entry.Group {
				mates = append(mates, e)
			}
		}
		s.block.Align(mates, entry.Since)
	}
	s.run = append(s.run, entry)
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
// A release line — the registry record key, so app-editors/zed@stable and
// @preview are separate lines — holds two masked versions: the oldest, which
// keeps maturing, and the new one. A masked version between them is SUPERSEDED
// (cooldown.Block.Superseded), and so is one below what users can install
// already (installable), or every older one when this promotion is not
// masked at all (supersededByRelease). It is left masked here and listed on
// the result, and completeApply retires it (ebuild removed, then entry dropped)
// only once the promotion completed. Dropping it now would leave the old ebuild
// visible and unmasked if the promotion failed.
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
		result.CooldownSkipped = "graduation"
		return nil // already the cooldown's days old upstream
	}
	if reason := a.cooldownAutoExempt(pkg, key, name, version, ebuildPath); reason != "" {
		result.CooldownSkipped = reason
		if reason != exemptUnkeyworded {
			result.CooldownSuperseded = a.supersededByRelease(pkg, key, version)
		}
		a.logger().Info("cooldown: promoted unmasked", "package", pkg, "version", version, "reason", reason)
		return nil
	}
	if reason := a.advisoryExempt(ctx, key, pkg, currentVersion, version); reason != "" {
		result.CooldownSkipped = reason
		result.CooldownSuperseded = a.supersededByRelease(pkg, key, version)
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
	superseded := entryVersions(block.Superseded(pkg, key, version, a.installable(block, pkg, version)))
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
		a.cooldown.alignGroup(entry)
	}
	if err := block.Save(a.overlayPath); err != nil {
		// The block in memory may now disagree with the disk; every later
		// promotion of this run that needs an entry is refused too.
		a.cooldown.err = fmt.Errorf("an earlier cooldown save failed: %w", err)
		return fmt.Errorf("cooldown: refusing to promote %s-%s unmasked: %w", pkg, version, err)
	}
	result.CooldownSuperseded = superseded
	if added {
		result.CooldownAdded = append(result.CooldownAdded, entry)
		a.logger().Info("cooldown: entry added", "package", pkg, "version", version, "line", key,
			"eligible", block.EntryEligible(entry).UTC().Format(time.RFC3339))
	}
	return nil
}

// installable returns the lookup of the newest version of a release line users
// can install before promoted-version is published (a snapshot that graduated and
// a bump committed without a mask can stand above one that matures). It answers
// "" when there is none or the line cannot be read: then nothing masked is taken
// for one nobody waits for. promoted-version is left out, since it may be in the
// tree already and is about to be masked.
func (a *Applier) installable(block *cooldown.Block, promoted, version string) cooldown.Installable {
	masked := maskedInBlock(block)
	masked[promoted] = append(masked[promoted], version)
	return func(pkg, key string) string {
		line, err := ebuilds.LineVersions(a.logger(), a.overlayPath, key, a.configs[key].Series)
		if err != nil {
			a.logger().Warn("cooldown: the release line cannot be read; no masked version is retired as outdated", "package", pkg, "line", key, "err", err)
			return ""
		}
		return newestOf(installableVersions(a.logger(), a.overlayPath, pkg, line, masked[pkg]))
	}
}

// supersededByRelease returns the masked versions of the line that promoting
// version unmasked leaves behind: the older ones, which users no longer wait
// for. One that a cooldown_with partner's users still wait for stays: the partner
// cannot be installed without it. A block that cannot be read names none, since a
// promotion that needs no entry does not depend on it.
func (a *Applier) supersededByRelease(pkg, key, version string) []string {
	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()
	block, err := a.cooldownLocked()
	if err != nil || block == nil {
		return nil
	}
	return entryVersions(block.OlderInLine(pkg, key, version, a.installable(block, pkg, version)))
}

// entryVersions returns the version of each entry.
func entryVersions(es []cooldown.Entry) []string {
	var out []string
	for _, e := range es {
		out = append(out, e.Version)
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
	result.CooldownSuperseded = nil
	for _, e := range withdrawn {
		a.logger().Info("cooldown: entry withdrawn, the version was not published",
			"package", e.Package, "version", e.Version, "line", e.Line)
	}
}

// exemptUnkeyworded is the one exemption that gives users nothing to install, so
// the versions masked before it keep waiting.
const exemptUnkeyworded = "unkeyworded"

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

// retireSuperseded removes the masked versions of the line this promotion superseded:
// first their ebuilds (and the Manifest's distfiles with them), then their
// block entries. It runs only after a completed promotion and is warn-only,
// like the rest of completeApply: a version that could not be removed simply
// stays masked, and the next apply or sweep retries — its entry is dropped
// only once its ebuild is gone.
func (a *Applier) retireSuperseded(ctx context.Context, pkg, newVersion string, result *ApplyResult) {
	if len(result.CooldownSuperseded) == 0 {
		return
	}
	category, name, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return
	}
	atom := category + "/" + name
	var remove []string
	for _, v := range result.CooldownSuperseded {
		if v != newVersion {
			remove = append(remove, v)
		}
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
// under cooldown at once keeps one installable version per line. nil for a nil
// block.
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
		if len(masked[atom]) == 0 {
			continue
		}
		line, err := ebuilds.LineVersions(log, overlayPath, key, cfgs[key].Series)
		if err != nil {
			continue // unreadable directory: planSweep fails on it anyway
		}
		if !slices.ContainsFunc(line, func(v string) bool { return slices.Contains(masked[atom], v) }) {
			continue // nothing of this line waits
		}
		if v := lineInstallable(log, overlayPath, atom, line, masked[atom]); v != "" && !slices.Contains(held[atom], v) {
			held[atom] = append(held[atom], v)
			slices.SortFunc(held[atom], ebuild.CompareVersions)
		}
	}
	return held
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
