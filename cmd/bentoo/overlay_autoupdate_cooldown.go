package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/output"
)

// cooldownRun is what the apply-start sweep leaves for the rest of the run.
type cooldownRun struct {
	enabled bool
	lifts   []cooldown.Lift
	option  autoupdate.ApplierOption
}

// ebuildExistsFn reports whether overlayPath holds pkg's ebuild of version.
func ebuildExistsFn(overlayPath string) func(pkg, ver string) bool {
	return func(pkg, ver string) bool {
		category, name, ok := ebuilds.SplitPkgAtom(pkg)
		if !ok {
			return false
		}
		_, err := os.Stat(filepath.Join(overlayPath, category, name, name+"-"+ver+".ebuild"))
		return err == nil
	}
}

// sweepCooldown loads the block of overlayPath, reconciles its entries with the
// registry as it stands now (cooldownReconcile), and applies every release
// rule: elapsed, installed under pkgdbRoot, stale. It logs one Warn per
// entry dated in the future and per stale lift, one Info per lift, and one
// Warn when the installed-package database cannot be read. It does not
// save. A nil block with a nil error is cooldown disabled.
func sweepCooldown(ctx context.Context, log *slog.Logger, overlayPath, pkgdbRoot string, confirms []cooldown.Confirm) (*cooldown.Block, []cooldown.Lift, error) {
	block, err := cooldown.Load(overlayPath)
	if err != nil || block == nil {
		return nil, nil, err
	}
	records := cooldownRecords(log, overlayPath)
	inst, err := cooldown.NewPkgdbInstalledContext(ctx, pkgdbRoot, autoupdate.CooldownLineFilter(log, overlayPath, records))
	if err != nil {
		log.Warn("cooldown: release by installation skipped this run", "root", pkgdbRoot, "err", err)
		inst = nil
	}
	now := time.Now().UTC()
	for _, e := range block.Future(now) {
		log.Warn("cooldown: entry dated in the future, read as now", "package", e.Package, "version", e.Version,
			"since", e.Since.Format(time.RFC3339))
	}
	reconciled := cooldownReconcile(log, block, records)
	lifts, rest := cooldown.Sweep(block, now, inst, confirms, ebuildExistsFn(overlayPath))
	lifts = append(reconciled, lifts...)
	logCooldownLifts(log, lifts)
	return rest, lifts, nil
}

// cooldownRecords is the registry as the release rules read it, nil when it
// cannot be read. That is warned about and not fatal: the time rules need no
// registry, and refusing them would keep every entry masked over an unrelated
// typo.
func cooldownRecords(log *slog.Logger, overlayPath string) map[string]registry.PackageConfig {
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		log.Warn("cooldown: the registry cannot be read; masked entries keep the cooldown_days they were masked with, and no installed version speaks for a labelled line (cat/pkg@label)", "err", err)
		return nil
	}
	return cfg.Packages
}

// cooldownReconcile applies the registry's current cooldown_days to the
// entries already masked: an entry froze the policy of the day it was masked,
// so a record taken out of the cooldown kept its version masked until the old
// clock ran out.
func cooldownReconcile(log *slog.Logger, block *cooldown.Block, records map[string]registry.PackageConfig) []cooldown.Lift {
	policy := make(map[string]cooldown.LinePolicy, len(records))
	for key, rec := range records {
		policy[key] = cooldown.LinePolicy{Off: rec.CooldownOff(), Days: rec.CooldownDaysOverride()}
	}
	lifts, retimed := block.Reconcile(policy)
	for _, r := range retimed {
		log.Info("cooldown: entry retimed to the registry's cooldown_days", "package", r.Package, "version", r.Version,
			"from_days", r.From, "to_days", r.To)
	}
	return lifts
}

// logCooldownLifts logs one Info per lift, and a Warn for a stale one.
func logCooldownLifts(log *slog.Logger, lifts []cooldown.Lift) {
	for _, l := range lifts {
		if l.Reason == cooldown.ReasonStale {
			log.Warn("cooldown: lifted an entry whose ebuild is gone", "package", l.Package, "version", l.Version, "reason", l.Reason)
			continue
		}
		log.Info("cooldown: lifted", "package", l.Package, "version", l.Version, "reason", l.Reason)
	}
}

// cooldownApplyStart runs under the apply lock, before any candidate is
// checked: it releases what is due and what an advisory calls a security fix, saves, and hands the swept block to the
// Applier. A block that cannot be read is reported and the run continues
// with every promotion that needs an entry refused; a failed save
// stops the run before anything is staged.
func (ar *autoupdateRun) cooldownApplyStart(ctx context.Context, overlayPath string) (cooldownRun, error) {
	block, lifts, err := sweepCooldown(ctx, ar.log(), overlayPath, ar.deps.cooldownPkgdbRoot, nil)
	if err != nil {
		ar.log().Error("cooldown: the block cannot be read; every promotion that needs an entry is refused this run", "err", err)
		output.Error.Printf("cooldown: %v\n", err)
		return cooldownRun{enabled: true, option: autoupdate.WithApplierCooldown(nil, err)}, nil
	}
	if block == nil {
		return cooldownRun{option: autoupdate.WithApplierCooldown(nil, nil)}, nil
	}
	lifts = append(lifts, ar.liftAdvised(ctx, overlayPath, block)...)
	if err := block.Save(overlayPath); err != nil {
		return cooldownRun{}, failWith(1, fmt.Errorf("cooldown: saving the swept block before the apply: %w", err))
	}
	return cooldownRun{enabled: true, lifts: lifts, option: autoupdate.WithApplierCooldown(block, nil)}, nil
}

// liftAdvised releases the masked versions an advisory published since they
// were masked says are security fixes. A registry that cannot be read was
// already warned about by the sweep.
func (ar *autoupdateRun) liftAdvised(ctx context.Context, overlayPath string, block *cooldown.Block) []cooldown.Lift {
	if len(block.Entries) == 0 {
		return nil
	}
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		return nil
	}
	lifts := autoupdate.RecheckAdvisories(ctx, ar.log(), overlayPath, block, cfg.Packages, ar.advisoryFinder())
	logCooldownLifts(ar.log(), lifts)
	return lifts
}

// liftedPackages are the packages whose cooldown mask the start-of-apply
// sweep lifted: the owners its writes to the block are recorded under.
func liftedPackages(run cooldownRun) []string {
	var pkgs []string
	for _, l := range run.lifts {
		if !slices.Contains(pkgs, l.Package) {
			pkgs = append(pkgs, l.Package)
		}
	}
	return pkgs
}

// closeApplyAll ends `--apply all`: with --clean it sweeps the packages the
// cooldown released, then it prints the Cooldown section.
func (ar *autoupdateRun) closeApplyAll(ctx context.Context, overlayPath string, cd cooldownRun, results []*autoupdate.ApplyResult) {
	if ar.opts.clean {
		ar.sweepReleased(ctx, overlayPath, cd, results)
	}
	displayCooldownSummary(cd, results)
}

// sweepReleased removes what the cooldown alone was keeping. A masked version
// holds the one before it in the tree; once the mask goes, nothing claims that
// older ebuild, and no apply will visit a package already at its newest
// version. A package this run bumped was swept by its own apply, and one whose
// ebuild is gone has nothing newer to make the older one redundant.
//
// The plan is the standalone sweep's, so the same rules protect live, held,
// masked and last-remaining ebuilds. A package that cannot be planned is
// warned about and left: the bumps of this run are already published.
func (ar *autoupdateRun) sweepReleased(ctx context.Context, overlayPath string, cd cooldownRun, results []*autoupdate.ApplyResult) {
	done := map[string]bool{}
	for _, r := range results {
		if r != nil && r.Success {
			done[cooldownAtomOf(r.Package)] = true
		}
	}
	var atoms []string
	for _, l := range cd.lifts {
		if l.Reason != cooldown.ReasonStale && !done[l.Package] && !slices.Contains(atoms, l.Package) {
			atoms = append(atoms, l.Package)
		}
	}
	if len(atoms) == 0 || ctx.Err() != nil {
		return
	}
	// Read again: the applies of this run moved the registry's pins.
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		ar.log().Warn("clean: released packages not swept, the registry cannot be read", "err", err)
		return
	}
	var batch autoupdate.SweepBatch
	for _, atom := range atoms {
		plan, err := ar.deps.sweepPlanner(ar.log(), overlayPath, cfg.Packages, atom)
		if err != nil {
			ar.log().Warn("clean: released package not swept", "package", atom, "err", err)
			continue
		}
		for _, e := range plan.PlanErrors {
			ar.log().Warn("clean: released package not swept", "package", e.Atom, "err", e.Err)
		}
		for _, dir := range plan.Dirs {
			if len(dir.Remove) > 0 {
				batch.Dirs = append(batch.Dirs, dir)
				batch.TotalRemove += len(dir.Remove)
			}
		}
	}
	if batch.TotalRemove == 0 {
		return
	}
	displaySweepReport(ar.deps.sweepExecutor(ctx, overlayPath, batch, ar.sweepOptions(cfg.Packages, 1)...))
}

// displayCooldownSummary prints the run's Cooldown section: the
// versions this run masked and the ones it released, each by atom.
func displayCooldownSummary(run cooldownRun, results []*autoupdate.ApplyResult) {
	if !run.enabled {
		return
	}
	var added []cooldown.Entry
	var retired, skipped, graduated []string
	for _, r := range results {
		if r == nil {
			continue
		}
		added = append(added, r.CooldownAdded...)
		for _, v := range r.CooldownRetired {
			retired = append(retired, "="+cooldownAtomOf(r.Package)+"-"+v)
		}
		if g := r.Graduated; g != nil && g.Success {
			graduated = append(graduated, fmt.Sprintf(i18n.T("=%s-%s (from %s)"), cooldownAtomOf(g.Package), g.NewVersion, g.OldVersion))
		}
		if r.CooldownSkipped != "" && r.Success {
			skipped = append(skipped, fmt.Sprintf("=%s-%s (%s)", cooldownAtomOf(r.Package), r.NewVersion, r.CooldownSkipped))
		}
	}
	fmt.Println()
	output.Header.Printf(i18n.T("Cooldown: %d added, %d replaced, %d graduated, %d lifted, %d unmasked")+"\n",
		len(added), len(retired), len(graduated), len(run.lifts), len(skipped))
	for _, e := range added {
		fmt.Printf("  "+i18n.T("masked    %s (since %s)")+"\n", e.Atom(), e.Since.UTC().Format(time.RFC3339))
	}
	for _, a := range retired {
		fmt.Printf("  "+i18n.T("replaced  %s")+"\n", a)
	}
	for _, g := range graduated {
		fmt.Printf("  "+i18n.T("graduated %s")+"\n", g)
	}
	for _, s := range skipped {
		fmt.Printf("  "+i18n.T("unmasked  %s")+"\n", s)
	}
	for _, l := range run.lifts {
		fmt.Printf("  "+i18n.T("lifted    %s (%s)")+"\n", l.Atom(), l.Reason)
	}
}

// cooldownAtomOf strips a record key's ":slot" or "@label" to the bare
// cat/pkg an atom is built from.
func cooldownAtomOf(key string) string {
	if c, n, ok := ebuilds.SplitPkgAtom(key); ok {
		return c + "/" + n
	}
	return key
}

// validateCooldownFlag refuses --cooldown outside --apply and --revive, and a
// value outside 1..cooldown.MaxDays.
func (o *autoupdateOptions) validateCooldownFlag() error {
	if !o.cooldownSet {
		return nil
	}
	if o.apply == "" && o.revive == "" {
		return fmt.Errorf("--cooldown only applies to --apply or --revive: it switches on the cooldown those promotions are masked by")
	}
	if o.cooldown < 1 || o.cooldown > cooldown.MaxDays {
		return fmt.Errorf("--cooldown=%d: the delay must be 1 to %d days", o.cooldown, cooldown.MaxDays)
	}
	return nil
}

// enableCooldownFlag runs under the overlay lock, before any mode: with
// --cooldown it writes or retunes the overlay's cooldown block, which every
// host syncing the overlay then reads. A failure stops the run before
// anything is promoted, since the user asked for masked promotions.
func (ar *autoupdateRun) enableCooldownFlag(overlayPath string) error {
	if !ar.opts.cooldownSet {
		return nil
	}
	outcome, prev, err := cooldown.Enable(overlayPath, ar.opts.cooldown)
	if err != nil {
		return failWith(1, fmt.Errorf("--cooldown: %w", err))
	}
	days := ar.opts.cooldown
	switch outcome {
	case cooldown.EnableCreated:
		ar.log().Info("cooldown: enabled for the overlay", "days", days, "file", cooldown.MaskRel)
		output.Info.Printf(i18n.T("Cooldown enabled: every promoted version stays masked in %s for %d days")+"\n", cooldown.MaskRel, days)
	case cooldown.EnableRetuned:
		ar.log().Info("cooldown: delay changed", "from", prev, "to", days, "file", cooldown.MaskRel)
		output.Info.Printf(i18n.T("Cooldown delay changed from %d to %d days")+"\n", prev, days)
	default:
		ar.log().Debug("cooldown: already enabled with the requested delay", "days", days)
	}
	return nil
}
