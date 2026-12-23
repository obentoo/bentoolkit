package main

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/common/output"
)

// runSweep is `bentoo overlay autoupdate --clean` with no `--apply`: it sweeps
// the package directories holding an ebuild no registry entry claims.
//
// It is its own mode because a sweep run only inside an apply never reaches a
// package already at its upstream version: no check produces a pending entry
// for it, so no apply happens, so no sweep happens, and the residue of every
// bump run without `--clean` accumulates.
//
// The order of operations is the safety property: plan, print, confirm,
// execute — and the executor is not entered at all when the confirmation is
// declined, so a declined sweep leaves the overlay byte-identical by
// construction. The overlay auto-commits and pushes, so a wrong removal is a
// published removal within minutes; that is why the non-interactive path
// refuses instead of assuming consent.
//
// concurrency is resolved by the caller — see sweepConcurrency below for why it
// is not read from the flag here.
func (ar *autoupdateRun) runSweep(ctx context.Context, overlayPath string, args []string, concurrency int) error {
	// A sweep with no registry has no claims, and "no entry claims this" is the
	// state in which planSweep refuses to remove anything. Failing loudly here
	// is the honest outcome: the alternative is an empty batch that reads as
	// "nothing to clean" when the truth is "nothing could be read".
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		return failWith(1, fmt.Errorf("cannot sweep: %w", err))
	}

	var target string
	if len(args) > 0 {
		target = args[0]
	}

	batch, err := ar.deps.sweepPlanner(logging.FromContext(ctx), overlayPath, cfg.Packages, target)
	if err != nil {
		return failWith(1, err)
	}

	displaySweepPlan(batch)

	if batch.TotalRemove == 0 {
		// There is nothing to confirm. Asking "remove 0 files?" would
		// train the operator to say yes.
		//
		// The reason matters as much as the fact. "Every ebuild is claimed" is
		// only true when nothing was found at all; saying it after finding
		// unclaimed ebuilds and declining to touch them — because they are held,
		// blocked, or the last non-live file of their directory — contradicts
		// the very report that pointed the operator here. The groups
		// above already list each case; this line only names why the count is 0.
		switch {
		case len(batch.SkippedHeld) > 0 || len(batch.Dirs) > 0:
			output.Info.Println("  " + i18n.T("Nothing to sweep: every unclaimed ebuild found is protected — see the groups above."))
		default:
			output.Info.Println("  " + i18n.T("Nothing to sweep: every ebuild is claimed by an entry."))
		}
		return nil
	}

	if !ar.confirmSweep(batch) {
		return nil
	}

	// Recorded like an apply, so `overlay add --autoupdate` stages the
	// removals and the regenerated Manifests (2026-12-15: a standalone sweep
	// left every deletion unstaged, and the apply after it saw those package
	// directories as dirty before it and refused its own writes).
	owners := make([]string, 0, len(batch.Dirs))
	for _, dir := range batch.Dirs {
		if len(dir.Remove) > 0 {
			owners = append(owners, dir.Atom)
		}
	}
	recGit := ar.recordGit(overlayPath)
	session, startErr := startRecord(ctx, recGit, packagesScope(owners))
	defer recordOwners(ctx, session, startErr, recGit, owners)

	report := ar.deps.sweepExecutor(ctx, overlayPath, batch, ar.sweepOptions(cfg.Packages, concurrency)...)
	displaySweepReport(report)
	return nil
}

// sweepOptions are the options every sweep of this run executes with. A sweep
// regenerates Manifests, so it downloads distfiles, into the same two
// directories every other mode uses.
func (ar *autoupdateRun) sweepOptions(cfgs map[string]registry.PackageConfig, concurrency int) []autoupdate.SweepOption {
	return []autoupdate.SweepOption{
		autoupdate.WithSweepConcurrency(concurrency),
		autoupdate.WithSweepPackagesConfig(cfgs),
		autoupdate.WithSweepDistdir(ar.dirs.Distdir, ar.dirs.ConfiguredDistdir),
		autoupdate.WithSweepDistfilesCache(ar.dirs.Cache),
		autoupdate.WithSweepLogger(ar.log()),
	}
}

// sweepConcurrency returns how many directories the sweep may process at once.
//
// It is 1 unless --concurrency was passed explicitly, and that is a deliberate
// departure from the flag's default of DefaultConcurrency (10). Nobody has
// confirmed that concurrent `pkgdev manifest` runs do not collide on DISTDIR or
// on pkgdev's locking. ExecuteOverlaySweep already defaults to 1 for that reason, but that
// default was unreachable in production, because runSweep is its only caller and
// it forwarded a flag whose own help text describes "parallel checks/applies"
// and says nothing about sweeps.
//
// Running the fan-out anyway would mean shipping ten concurrent processes that
// delete files, on an assumption that was flagged and never checked. An
// operator who has verified it can still say so with --concurrency.
//
// flagWasSet is passed in rather than read off the command here: runAutoupdate
// holds the *cobra.Command, and Flags().Changed is the one question it answers
// that a zero value in autoupdateOptions cannot.
func (ar *autoupdateRun) sweepConcurrency(flagWasSet bool) int {
	if flagWasSet {
		return ar.opts.concurrency
	}
	return 1
}

// displaySweepPlan prints the whole batch before anything is removed.
//
// The full list, never a sample: the operator approves one batch, and a
// truncated list hides exactly the line that is wrong — the same reasoning the
// registry reconciliation's report already states.
func displaySweepPlan(batch autoupdate.SweepBatch) {
	fmt.Println()
	output.Header.Println(i18n.T("Overlay Sweep"))
	fmt.Println()

	if len(batch.Dirs) == 0 && len(batch.PlanErrors) == 0 && len(batch.SkippedHeld) == 0 {
		output.Info.Println("  " + i18n.T("No package directory holds an ebuild that no entry claims."))
		return
	}

	removable, blocked := partitionSweepDirs(batch.Dirs)

	displaySweepRemovable(batch.TotalRemove, removable)
	displaySweepBlocked(blocked)
	displaySweepHeld(batch.SkippedHeld)
	displaySweepPlanErrors(batch.PlanErrors)
}

// partitionSweepDirs splits the planned directories into the blocked ones and
// the ones with something to remove, each in plan order. A directory that is
// neither is in no list.
func partitionSweepDirs(dirs []autoupdate.SweepDirPlan) (removable, blocked []autoupdate.SweepDirPlan) {
	for _, d := range dirs {
		if d.IsBlocked() {
			blocked = append(blocked, d)
			continue
		}
		if len(d.Remove) > 0 {
			removable = append(removable, d)
		}
	}
	return removable, blocked
}

// displaySweepRemovable prints the plan's removals, each directory followed by
// the versions it keeps and who claims them. An empty list prints nothing.
func displaySweepRemovable(totalRemove int, removable []autoupdate.SweepDirPlan) {
	if len(removable) == 0 {
		return
	}
	fmt.Printf("  "+i18n.TCount("To remove (%d ebuild(s) in %d director(ies)):", totalRemove)+"\n", totalRemove, len(removable))
	for _, d := range removable {
		pkgName := filepath.Base(d.Atom)
		for _, v := range d.Remove {
			fmt.Printf("    %-45s %s-%s.ebuild\n", d.Atom, pkgName, v)
		}
		for _, f := range d.Files {
			fmt.Printf("    %-45s "+i18n.T("%s (used by no other ebuild)")+"\n", d.Atom, f)
		}
		for _, line := range keptLines(d.Keep) {
			output.Info.Printf("      "+i18n.T("keeps %s")+"\n", line)
		}
	}
	fmt.Println()
}

// displaySweepBlocked prints the directories nothing is removed from, with why
// and what would otherwise have gone. An empty list prints nothing.
func displaySweepBlocked(blocked []autoupdate.SweepDirPlan) {
	if len(blocked) == 0 {
		return
	}
	fmt.Printf("  "+i18n.T("Blocked — nothing removed (%d):")+"\n", len(blocked))
	for _, d := range blocked {
		if d.Blocked != "" {
			fmt.Printf("    %-45s "+i18n.T("entry %q has no version pin")+"\n", d.Atom, d.Blocked)
		} else {
			fmt.Printf("    %-45s "+i18n.T("no registry entry claims this directory")+"\n", d.Atom)
		}
		if len(d.WouldRemove) > 0 {
			output.Info.Printf("      "+i18n.T("would have removed: %s")+"\n", strings.Join(d.WouldRemove, ", "))
		}
	}
	fmt.Println()
}

// displaySweepHeld prints the held packages the sweep never touches. An empty
// list prints nothing.
func displaySweepHeld(held []string) {
	if len(held) == 0 {
		return
	}
	fmt.Printf("  "+i18n.T("Held — reported by --check, never swept (%d):")+"\n", len(held))
	for _, a := range held {
		fmt.Printf("    %-45s "+i18n.T("held: clean it by hand if you want it gone")+"\n", a)
	}
	output.Info.Println("      " + i18n.T("A held package's older ebuild is usually the fallback `hold` exists to keep."))
	fmt.Println()
}

// displaySweepPlanErrors prints the directories that could not be planned. An
// empty list prints nothing.
func displaySweepPlanErrors(planErrors []autoupdate.SweepPlanError) {
	if len(planErrors) == 0 {
		return
	}
	fmt.Printf("  "+i18n.T("Could not be planned (%d):")+"\n", len(planErrors))
	for _, e := range planErrors {
		output.Error.Printf("    %-45s %v\n", e.Atom, e.Err)
	}
	fmt.Println()
}

// keptLines renders a directory's surviving versions with the entry claiming
// each, in Gentoo order so it reads alongside the removal list. Naming the
// claiming entry is the point: "keeps 1.28.5" invites the question the report
// exists to answer — kept by whom, and may I delete it?
func keptLines(keep map[string]string) []string {
	versions := make([]string, 0, len(keep))
	for v := range keep {
		versions = append(versions, v)
	}
	sort.SliceStable(versions, func(i, j int) bool {
		if c := ebuild.CompareVersions(versions[i], versions[j]); c != 0 {
			return c < 0
		}
		return versions[i] < versions[j]
	})

	lines := make([]string, 0, len(versions))
	for _, v := range versions {
		if atom, masked := autoupdate.MaskHolderAtom(keep[v]); masked {
			lines = append(lines, fmt.Sprintf(i18n.T("%s — kept: newest unmasked, %s masked in profiles/package.mask"), v, atom))
			continue
		}
		if key := keep[v]; key != "" {
			lines = append(lines, fmt.Sprintf(i18n.T("%s — claimed by %s"), v, key))
			continue
		}
		lines = append(lines, fmt.Sprintf(i18n.T("%s — kept by rule (live ebuild, or the last release)"), v))
	}
	return lines
}

// confirmSweep takes ONE confirmation covering the whole batch.
//
// The three gates, in order of how much they trust the caller: --yes deletes
// unattended because the operator asked for that in so many words; an
// interactive terminal is asked; anything else prints the plan and removes
// nothing. deps.registryPromptIsInteractive requires BOTH a stdin and a stdout TTY,
// so `yes | bentoo overlay autoupdate --clean` cannot answer for a human.
func (ar *autoupdateRun) confirmSweep(batch autoupdate.SweepBatch) bool {
	dirs := 0
	for _, d := range batch.Dirs {
		if len(d.Remove) > 0 {
			dirs++
		}
	}

	if ar.opts.yes {
		output.Warning.Printf("  "+i18n.TCount("--yes given: removing %d ebuild(s) without a prompt.", batch.TotalRemove)+"\n", batch.TotalRemove)
		return true
	}
	if !ar.deps.registryPromptIsInteractive() {
		output.Warning.Println("  " + i18n.T("Not an interactive terminal and --yes was not given: nothing removed."))
		output.Info.Printf("  "+i18n.TCount("Re-run with --yes to remove these %d ebuild(s) unattended.", batch.TotalRemove)+"\n", batch.TotalRemove)
		return false
	}

	fmt.Println()
	output.Warning.Println("  " + noteDeletionNotPublished())
	return ar.deps.confirmSweep(fmt.Sprintf(
		i18n.TCount("Remove %d ebuild(s) from %d director(ies)?", batch.TotalRemove), batch.TotalRemove, dirs))
}

// displayRemovedFiles names the files/ entries that were deleted with their
// ebuild. An empty list prints nothing.
func displayRemovedFiles(files []string) {
	if len(files) > 0 {
		fmt.Printf("    "+i18n.T("Removed: %s (used by no other ebuild)")+"\n", strings.Join(files, ", "))
	}
}

// displaySweepReport prints what actually happened, per directory and in total.
//
// It reuses the apply-time sweep's vocabulary ("Removed:", "Kept: … claimed
// by") so the two sweeps read alike, and reports only files that really went
// away — under-reporting a deletion is survivable, claiming one that did not
// happen is not.
func displaySweepReport(report autoupdate.SweepReport) {
	fmt.Println()
	output.Header.Println(i18n.T("Sweep Result"))
	fmt.Println()

	for _, r := range report.Results {
		if len(r.Removed) == 0 && r.Err == nil {
			continue
		}
		fmt.Printf("  %s\n", r.Atom)
		if len(r.Removed) > 0 {
			pkgName := filepath.Base(r.Atom)
			names := make([]string, 0, len(r.Removed))
			for _, v := range r.Removed {
				names = append(names, fmt.Sprintf("%s-%s.ebuild", pkgName, v))
			}
			fmt.Printf("    "+i18n.T("Removed: %s")+"\n", strings.Join(names, ", "))
		}
		displayRemovedFiles(r.RemovedFiles)
		if lines := keptLines(r.Kept); len(lines) > 0 {
			fmt.Println("    " + i18n.T("Kept:"))
			for _, l := range lines {
				fmt.Printf("      %s\n", l)
			}
		}
		if r.Err != nil {
			output.Error.Printf("    "+i18n.T("Error:   %v")+"\n", r.Err)
		}
	}

	fmt.Println()
	output.Success.Printf("  "+i18n.TCount("Swept %d director(ies), removed %d ebuild(s).", report.Swept)+"\n", report.Swept, report.Removed)
	if report.BlockedN > 0 {
		output.Warning.Printf("  "+i18n.TCount("%d director(ies) blocked — see the plan above for the entry to fix.", report.BlockedN)+"\n", report.BlockedN)
	}
	if report.Failed > 0 {
		// Reported, but the exit code still says the command ran. The
		// removals that succeeded really happened, and a non-zero exit would
		// claim otherwise.
		output.Warning.Printf("  "+i18n.TCount("%d director(ies) failed — nothing else was affected.", report.Failed)+"\n", report.Failed)
	}
	if report.Removed > 0 {
		output.Info.Println("  " + noteNotPublished())
	}
}
