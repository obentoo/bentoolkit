package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/provider"
)

// ErrNoLocalPackageDir reports that the ::gentoo provider exposes no on-disk
// package directory (it is not a provider.PackageDirProvider), so a revive has
// no base ebuild to seed from.
var ErrNoLocalPackageDir = errors.New("the gentoo provider has no local package directory")

// ReviveStatus is the result class of reviving one package.
type ReviveStatus string

// The revive results the summary keys on. ReviveWaiting is a bump
// whose required versions are not available yet: the entry is re-enabled and
// the bump stays pending, so it is not a failure.
const (
	ReviveRevived ReviveStatus = "revived"
	ReviveSkipped ReviveStatus = "skipped"
	ReviveWaiting ReviveStatus = "waiting"
	ReviveFailed  ReviveStatus = "failed"
)

// ReviveOutcome is the result of reviving one package. Detail is the
// human-facing note: "<gentoo> → <upstream>" when revived, the skip reason, or
// the failing step's error.
type ReviveOutcome struct {
	Package string
	Status  ReviveStatus
	Detail  string
}

// ReviveApplier is the part of *Applier the pipeline drives. It is an interface
// so a unit test can make Apply report an obsolete bump.
type ReviveApplier interface {
	SeedFromGentoo(pkg, srcDir, version string) error
	// MarkReenabled tells the applier the entry was re-enabled after it loaded
	// packages.toml, so its stale enabled = false does not refuse the bump.
	MarkReenabled(pkg string)
	// Validate proves the revived bump the way `--check --llm` does; Apply
	// publishes only what it proved.
	Validate(ctx context.Context, pkg string, ceiling validate.Depth) validate.EbuildResult
	Apply(ctx context.Context, pkg string) (*ApplyResult, error)
}

var _ ReviveApplier = (*Applier)(nil)

// CanRevive reports, before any other work, whether prov can seed a revive. It
// returns a wrapped ErrNoLocalPackageDir when prov is not a PackageDirProvider.
func CanRevive(prov provider.Provider) error {
	if _, ok := prov.(provider.PackageDirProvider); !ok {
		return fmt.Errorf("revive with provider %T: %w", prov, ErrNoLocalPackageDir)
	}
	return nil
}

// Reviver resurrects orphaned packages one at a time: it seeds the highest
// ::gentoo ebuild into the overlay, re-enables the packages.toml entry, re-checks
// upstream with the cache bypassed and applies the bump. One Reviver serves
// every target of a run.
type Reviver struct {
	overlayPath string
	applier     ReviveApplier
	prov        provider.Provider
	pdp         provider.PackageDirProvider
	newChecker  func() (*Checker, error)
}

// ReviverOption configures a Reviver.
type ReviverOption func(*Reviver)

// NewReviver returns ErrNoLocalPackageDir (wrapped) when prov is not a
// provider.PackageDirProvider. newChecker must build a Checker that shares the
// applier's PendingList: the entry CheckPackage writes is read back by Apply in
// the same process, from the same in-memory map.
func NewReviver(overlayPath string, applier ReviveApplier, prov provider.Provider,
	newChecker func() (*Checker, error), opts ...ReviverOption) (*Reviver, error) {
	if err := CanRevive(prov); err != nil {
		return nil, err
	}
	pdp, _ := prov.(provider.PackageDirProvider) // CanRevive guarantees the assertion holds
	r := &Reviver{
		overlayPath: overlayPath,
		applier:     applier,
		prov:        prov,
		pdp:         pdp,
		newChecker:  newChecker,
	}
	for _, opt := range opts {
		opt(r)
	}
	return r, nil
}

// reviveHeldDetail is the outcome detail of a revive refused by hold = true.
const reviveHeldDetail = "held (hold = true): nothing seeded; drop hold from packages.toml to revive it"

// isHeld reports whether pkg's packages.toml record carries hold = true. With
// no packages.toml there is no record and nothing is held; the re-enable step
// reports that case, as it did before this check existed. Any other load error
// (a file that does not decode) is returned: it cannot prove the record is not
// held, so the revive must stop before it writes.
func (r *Reviver) isHeld(pkg string) (bool, error) {
	cfg, err := registry.LoadPackagesConfig(r.overlayPath)
	if errors.Is(err, registry.ErrPackagesConfigNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	rec, ok := cfg.Packages[pkg]
	return ok && rec.IsHeld(), nil
}

// Revive performs the full revive of one package and returns its outcome. It
// never returns an error: every failure is an outcome, so the caller can
// continue with the remaining targets.
//
// Steps, in order: refuse a held record (nothing is written), locate the
// ::gentoo package dir, pick the highest ::gentoo
// version, seed it into the overlay, re-enable the entry in packages.toml
// BEFORE checking (so the checker does not skip it), CheckPackage(force=true)
// on a fresh Checker to populate pending with the upstream version, then Apply.
// A failure after the seed puts the package directory and packages.toml back
// (reviveUndo); a bump that is only waiting keeps both, to be applied later.
func (r *Reviver) Revive(ctx context.Context, pkg string) ReviveOutcome {
	failed := func(detail string) ReviveOutcome {
		return ReviveOutcome{Package: pkg, Status: ReviveFailed, Detail: detail}
	}

	category, pkgName, ok := ebuilds.SplitPackageKey(pkg)
	if !ok {
		return failed(fmt.Sprintf("invalid package name %q (want category/package)", pkg))
	}

	// A held record is a maintainer's "keep this out of autoupdate", and a
	// revive must not undo it. Ask BEFORE any step that writes: the apply
	// refuses a held bump too, but by then the ::gentoo ebuild is seeded and
	// enabled = false is gone, so the overlay keeps a copy nobody asked for.
	held, err := r.isHeld(pkg)
	if err != nil {
		return failed(fmt.Sprintf("read packages.toml failed: %v", err))
	}
	if held {
		return ReviveOutcome{Package: pkg, Status: ReviveSkipped, Detail: reviveHeldDetail}
	}

	// On-disk ::gentoo package dir to seed from.
	srcDir, err := r.pdp.LocalPackagePath(category, pkgName)
	if err != nil {
		return failed(fmt.Sprintf("gentoo package dir lookup failed: %v", err))
	}

	// The highest ::gentoo version is the base ebuild copied in.
	versions, err := r.prov.GetPackageVersions(ctx, category, pkgName)
	if err != nil {
		return failed(fmt.Sprintf("gentoo version lookup failed: %v", err))
	}
	gentooVersion := maxGentooVersion(versions)
	if gentooVersion == "" {
		return failed("no comparable gentoo version found")
	}

	// From here on the overlay is written, so every failure undoes it.
	undo, err := newReviveUndo(r.overlayPath, category, pkgName)
	if err != nil {
		return failed(fmt.Sprintf("recording the package directory failed, nothing seeded: %v", err))
	}
	failed = func(detail string) ReviveOutcome {
		if err := undo.run(); err != nil {
			detail = fmt.Sprintf("%s (the overlay was not fully restored: %v)", detail, err)
		}
		return ReviveOutcome{Package: pkg, Status: ReviveFailed, Detail: detail}
	}

	// Seed the ::gentoo ebuild (+ metadata.xml / files/) into the overlay.
	// SeedFromGentoo takes the full "category/package" (it splits internally).
	seedErr := r.applier.SeedFromGentoo(pkg, srcDir, gentooVersion)
	markErr := undo.markSeeded()
	if err := errors.Join(seedErr, markErr); err != nil {
		return failed(fmt.Sprintf("seed from gentoo failed: %v", err))
	}

	// Re-enable the entry BEFORE checking: the checker skips disabled entries, so
	// a still-disabled package would never produce a pending update.
	if err := undo.reenable(func() error {
		return registry.EnablePackagesInConfig(r.overlayPath, []string{pkg})
	}); err != nil {
		return failed(fmt.Sprintf("re-enable in packages.toml failed: %v", err))
	}
	// The shared Applier loaded packages.toml before this entry was enabled;
	// without this its stale enabled = false would refuse the bump below.
	r.applier.MarkReenabled(pkg)

	// A FRESH Checker loads the now re-enabled packages.toml; force=true bypasses
	// the cache so the pending list gets the current upstream version.
	checker, err := r.newChecker()
	if err != nil {
		return failed(fmt.Sprintf("checker init failed: %v", err))
	}
	result, err := checker.CheckPackage(ctx, pkg, true)
	if err != nil {
		return failed(fmt.Sprintf("check failed: %v", err))
	}
	if result.Skipped != "" {
		return ReviveOutcome{Package: pkg, Status: ReviveSkipped,
			Detail: fmt.Sprintf("re-enabled, but %s still keeps it out of autoupdate", result.Skipped)}
	}
	if !result.HasUpdate {
		// The seeded base already equals upstream: nothing to bump. The base
		// ebuild is in place and the entry re-enabled, so a normal --check
		// tracks it from here on.
		return ReviveOutcome{Package: pkg, Status: ReviveSkipped,
			Detail: fmt.Sprintf("gentoo %s already current with upstream %s", gentooVersion, result.UpstreamVersion)}
	}

	// Proved first, then published: the apply publishes only the tree a check
	// proved, and a revive is no exception. No plan was confirmed by anyone, so
	// there is no ceiling.
	proof := r.applier.Validate(ctx, pkg, validate.DepthNone)
	applyResult, err := r.applier.Apply(ctx, pkg)
	if out := unpublishedOutcome(pkg, proof, applyResult, err); out != nil {
		if out.Status == ReviveFailed {
			return failed(out.Detail)
		}
		return *out
	}

	detail := fmt.Sprintf("%s → %s", gentooVersion, result.UpstreamVersion)
	if err := undo.dropBase(gentooVersion); err != nil {
		detail = fmt.Sprintf("%s (%v)", detail, err)
	}
	return ReviveOutcome{Package: pkg, Status: ReviveRevived, Detail: detail}
}

// unpublishedOutcome is the outcome of an apply that published nothing, or nil
// when the bump reached the overlay.
func unpublishedOutcome(pkg string, proof validate.EbuildResult, applyResult *ApplyResult, err error) *ReviveOutcome {
	if err != nil {
		detail := err.Error()
		if applyResult != nil && applyResult.LogPath != "" {
			detail = fmt.Sprintf("%v (log: %s)", err, applyResult.LogPath)
		}
		// A revive whose bump failed kept its staged tree exactly like
		// any other failed apply, and this outcome is the only report the operator
		// gets for it. A tree named in no report is found only by going looking.
		if applyResult != nil && applyResult.StagedPath != "" {
			detail = fmt.Sprintf("%s (staged tree kept at %s)", detail, applyResult.StagedPath)
		}
		return &ReviveOutcome{Package: pkg, Status: ReviveFailed, Detail: detail}
	}
	if applyResult != nil && applyResult.Held {
		return &ReviveOutcome{Package: pkg, Status: ReviveSkipped,
			Detail: "held (" + applyResult.HoldReason + "); the bump stays pending"}
	}
	if applyResult != nil && len(applyResult.Waiting) > 0 {
		return &ReviveOutcome{Package: pkg, Status: ReviveWaiting,
			Detail: "waiting for " + strings.Join(applyResult.Waiting, ", ")}
	}
	if applyResult != nil && applyResult.Obsolete {
		return &ReviveOutcome{Package: pkg, Status: ReviveSkipped, Detail: applyResult.ObsoleteReason}
	}
	if applyResult != nil && applyResult.NeedsReview {
		// Proven, so nothing is undone: the revived record stays enabled and
		// its bump waits for the maintainer.
		return &ReviveOutcome{Package: pkg, Status: ReviveWaiting, Detail: applyResult.UnprovenReason}
	}
	if applyResult != nil && applyResult.Unproven {
		return &ReviveOutcome{Package: pkg, Status: ReviveFailed,
			Detail: fmt.Sprintf("not published, the revived bump was not proven: %s (%s)",
				proofSummary(proof), applyResult.UnprovenReason)}
	}
	return nil
}

// proofSummary names the gates of a revive's check that did not pass, or says
// that every gate passed.
func proofSummary(proof validate.EbuildResult) string {
	var stopped []string
	for _, gate := range proof.Gates {
		if gate.Outcome != validate.OutcomePass {
			stopped = append(stopped, fmt.Sprintf("%s %s: %s", gate.Gate, gate.Outcome, gate.Reason))
		}
	}
	if len(stopped) == 0 {
		return "every gate passed"
	}
	return strings.Join(stopped, "; ")
}
