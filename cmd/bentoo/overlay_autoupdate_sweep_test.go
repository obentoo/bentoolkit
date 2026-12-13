package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
)

// =============================================================================
// Standalone sweep — CLI wiring (S027 task 5)
// =============================================================================

func setSweepConfirm(d *deps, fn func(string) bool) { d.confirmSweep = fn }

func setSweepExecutor(d *deps, fn func(context.Context, string, autoupdate.SweepBatch, ...autoupdate.SweepOption) autoupdate.SweepReport) {
	d.sweepExecutor = fn
}

func setSweepClean(t *testing.T, auOpts *autoupdateOptions, v bool) {
	t.Helper()
	auOpts.clean = v
}

// sweepOverlayFixture writes an overlay with one directory holding residue and
// a registry that pins the surviving version.
func sweepOverlayFixture(t *testing.T) string {
	t.Helper()
	overlayDir := filepath.Join(t.TempDir(), "overlay")
	pkgDir := filepath.Join(overlayDir, "test-cat", "residue")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	for _, v := range []string{"1.0.0", "2.0.0"} {
		body := "EAPI=8\nDESCRIPTION=\"t\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
		if err := os.WriteFile(filepath.Join(pkgDir, "residue-"+v+".ebuild"), []byte(body), 0o644); err != nil {
			t.Fatalf("write ebuild: %v", err)
		}
	}
	registryDir := filepath.Join(overlayDir, ".autoupdate")
	if err := os.MkdirAll(registryDir, 0o755); err != nil {
		t.Fatalf("mkdir registry: %v", err)
	}
	registry := `["test-cat/residue"]
url = "https://example.invalid/releases"
parser = "json"
path = "version"
version = "2.0.0"
`
	if err := os.WriteFile(filepath.Join(registryDir, "packages.toml"), []byte(registry), 0o644); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	return overlayDir
}

// writeSweepOverlay builds an overlay from a package→versions map plus a
// literal registry body, so a test that needs a different shape does not have to
// copy sweepOverlayFixture to change one line.
func writeSweepOverlay(t *testing.T, pkgs map[string][]string, registry string) string {
	t.Helper()
	overlayDir := filepath.Join(t.TempDir(), "overlay")
	for pkg, versions := range pkgs {
		pkgDir := filepath.Join(overlayDir, pkg)
		if err := os.MkdirAll(pkgDir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", pkg, err)
		}
		name := filepath.Base(pkg)
		for _, v := range versions {
			body := "EAPI=8\nDESCRIPTION=\"t\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
			if err := os.WriteFile(filepath.Join(pkgDir, name+"-"+v+".ebuild"), []byte(body), 0o644); err != nil {
				t.Fatalf("write %s-%s: %v", name, v, err)
			}
		}
	}
	registryDir := filepath.Join(overlayDir, ".autoupdate")
	if err := os.MkdirAll(registryDir, 0o755); err != nil {
		t.Fatalf("mkdir registry: %v", err)
	}
	if err := os.WriteFile(filepath.Join(registryDir, "packages.toml"), []byte(registry), 0o644); err != nil {
		t.Fatalf("write registry: %v", err)
	}
	return overlayDir
}

// sweepOverlayFixtureMultiDir gives the batch more than one removable directory,
// which is what makes a prompt count meaningful.
func sweepOverlayFixtureMultiDir(t *testing.T) string {
	t.Helper()
	return writeSweepOverlay(t,
		map[string][]string{
			"test-cat/residue": {"1.0.0", "2.0.0"},
			"test-cat/other":   {"1.0.0", "2.0.0"},
		},
		`["test-cat/residue"]
url = "https://example.invalid/releases"
parser = "json"
path = "version"
version = "2.0.0"

["test-cat/other"]
url = "https://example.invalid/releases"
parser = "json"
path = "version"
version = "2.0.0"
`)
}

// sweepOverlayFixtureHeldOnly holds residue in exactly one directory, and that
// directory is held — so the sweep finds an unclaimed ebuild and removes
// nothing. It is the shape in which "every ebuild is claimed by an entry" would
// be a lie.
func sweepOverlayFixtureHeldOnly(t *testing.T) string {
	t.Helper()
	return writeSweepOverlay(t,
		map[string][]string{"test-cat/held": {"1.0.0", "2.0.0"}},
		`["test-cat/held"]
url = "https://example.invalid/releases"
parser = "json"
path = "version"
version = "2.0.0"
hold = true
`)
}

func residueExists(t *testing.T, overlayDir, version string) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(overlayDir, "test-cat", "residue", "residue-"+version+".ebuild"))
	return err == nil
}

// TestSweepRoutingKeepsApplyClean is the G6 guard: the `--clean` case must sit
// below both `--apply` cases, or every existing `--apply … --clean` invocation
// silently becomes an overlay-wide sweep.
func TestSweepRoutingKeepsApplyClean(t *testing.T) {
	// The switch in runAutoupdate is ordered source-wise; assert the ordering
	// directly rather than driving the whole command, which would need config,
	// network seams and a pending list.
	src, err := os.ReadFile("overlay_autoupdate.go")
	if err != nil {
		t.Fatalf("read source: %v", err)
	}
	text := string(src)
	applyAll := strings.Index(text, `case ar.opts.apply == "all":`)
	applyOne := strings.Index(text, `case ar.opts.apply != "":`)
	clean := strings.Index(text, "case ar.opts.clean:")
	if applyAll < 0 || applyOne < 0 || clean < 0 {
		t.Fatal("the routing switch no longer has the expected cases")
	}
	if clean < applyAll || clean < applyOne {
		t.Error("the --clean case is above an --apply case: `--apply … --clean` would become an overlay sweep")
	}
}

// TestRunSweepRejectsInvalidTarget: R1.4 — a typo fails loudly, before any file
// is touched, rather than reading as "nothing to clean".
func TestRunSweepRejectsInvalidTarget(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixture(t)
	setSweepClean(t, auOpts, true)
	setSweepConfirm(td, func(string) bool {
		t.Fatal("a confirmation was asked for an invalid target")
		return false
	})

	var err error
	_ = captureStdout(t, func() {
		err = testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, []string{"no-such-category"}, 1)
	})
	code, exited := exitOf(err)
	if !exited || code == 0 {
		t.Errorf("exit code = %d, exited = %v; want a non-zero exit", code, exited)
	}
	if !residueExists(t, overlayDir, "1.0.0") {
		t.Error("a file was removed despite the invalid target")
	}
}

// TestRunSweepFailsWithoutARegistry: a sweep with no registry has no claims,
// and "no entry claims this" is the state in which nothing may be removed.
// Failing beats an empty batch that reads as "nothing to clean".
func TestRunSweepFailsWithoutARegistry(t *testing.T) {
	auOpts := testAutoupdateOptions()
	overlayDir := filepath.Join(t.TempDir(), "overlay")
	if err := os.MkdirAll(overlayDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	setSweepClean(t, auOpts, true)

	var err error
	_ = captureStdout(t, func() {
		err = testAutoupdateRun(auOpts).runSweep(context.Background(), overlayDir, nil, 1)
	})
	code, exited := exitOf(err)
	if !exited || code == 0 {
		t.Errorf("exit code = %d, exited = %v; want a non-zero exit", code, exited)
	}
}

// TestRunSweepDeclinedRemovesNothing: R3.3 — the executor is never entered, so
// the overlay is byte-identical by construction rather than by care.
func TestRunSweepDeclinedRemovesNothing(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixture(t)
	setSweepClean(t, auOpts, true)
	setReconcileYes(t, auOpts, false)
	setReconcileInteractive(td, func() bool { return true })
	setSweepConfirm(td, func(string) bool { return false })
	setSweepExecutor(td, func(context.Context, string, autoupdate.SweepBatch, ...autoupdate.SweepOption) autoupdate.SweepReport {
		t.Fatal("the executor ran after the confirmation was declined")
		return autoupdate.SweepReport{}
	})

	out := captureStdout(t, func() {
		testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, nil, 1)
	})

	if !residueExists(t, overlayDir, "1.0.0") || !residueExists(t, overlayDir, "2.0.0") {
		t.Error("a declined sweep removed a file")
	}
	if !strings.Contains(out, "residue-1.0.0.ebuild") {
		t.Errorf("the plan did not list the candidate before the prompt:\n%s", out)
	}
}

// TestRunSweepNonInteractiveWithoutYesRemovesNothing is the A5 guard: `--clean`
// used to print help, so a script may already pass it. Making it act must not
// make that script delete anything.
func TestRunSweepNonInteractiveWithoutYesRemovesNothing(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixture(t)
	setSweepClean(t, auOpts, true)
	setReconcileYes(t, auOpts, false)
	setReconcileInteractive(td, func() bool { return false })
	setSweepConfirm(td, func(string) bool {
		t.Fatal("a piped run was prompted")
		return true
	})
	setSweepExecutor(td, func(context.Context, string, autoupdate.SweepBatch, ...autoupdate.SweepOption) autoupdate.SweepReport {
		t.Fatal("a piped run reached the executor")
		return autoupdate.SweepReport{}
	})

	out := captureStdout(t, func() {
		testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, nil, 1)
	})

	if !residueExists(t, overlayDir, "1.0.0") {
		t.Error("a piped sweep removed a file")
	}
	if !strings.Contains(out, "--yes") {
		t.Errorf("the report does not say how to run it unattended:\n%s", out)
	}
}

// TestRunSweepWithYesProceedsUnprompted: R3.4 — an explicit, in-so-many-words
// approval works from a pipe, a cron job or a CI step.
func TestRunSweepWithYesProceedsUnprompted(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixture(t)
	setSweepClean(t, auOpts, true)
	setReconcileYes(t, auOpts, true)
	setReconcileInteractive(td, func() bool { return false })
	setSweepConfirm(td, func(string) bool {
		t.Fatal("--yes still prompted")
		return true
	})

	var ran bool
	setSweepExecutor(td, func(_ context.Context, _ string, batch autoupdate.SweepBatch, _ ...autoupdate.SweepOption) autoupdate.SweepReport {
		ran = true
		if batch.TotalRemove != 1 {
			t.Errorf("TotalRemove = %d, want 1", batch.TotalRemove)
		}
		return autoupdate.SweepReport{
			Results: []autoupdate.SweepDirResult{{
				Atom:    "test-cat/residue",
				Removed: []string{"1.0.0"},
				Kept:    map[string]string{"2.0.0": "test-cat/residue"},
			}},
			Removed: 1, Swept: 1,
		}
	})

	out := captureStdout(t, func() {
		testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, nil, 1)
	})
	if !ran {
		t.Fatal("--yes did not reach the executor")
	}
	if !strings.Contains(out, "claimed by test-cat/residue") {
		t.Errorf("the report does not name the claiming entry:\n%s", out)
	}
}

// TestRunSweepPromptsExactlyOnceForTheBatch is R3.2's missing half. Every other
// test stubs the confirmation and checks WHETHER it fired; none counted it, so
// "one confirmation covers the whole batch" was the one listed behaviour of
// sub-task 5.3 with no assertion behind it. A per-directory prompt is the
// regression this catches — it is how a batch gate decays into the click-through
// the story set out to avoid, and it would pass every other test in this file.
func TestRunSweepPromptsExactlyOnceForTheBatch(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixtureMultiDir(t)
	setSweepClean(t, auOpts, true)
	setReconcileYes(t, auOpts, false)
	setReconcileInteractive(td, func() bool { return true })

	var prompts int
	setSweepConfirm(td, func(string) bool {
		prompts++
		return true
	})

	var dirsInBatch int
	setSweepExecutor(td, func(_ context.Context, _ string, batch autoupdate.SweepBatch, _ ...autoupdate.SweepOption) autoupdate.SweepReport {
		dirsInBatch = len(batch.Dirs)
		return autoupdate.SweepReport{}
	})

	captureStdout(t, func() {
		testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, nil, 1)
	})

	if dirsInBatch < 2 {
		t.Fatalf("the fixture produced %d candidate director(ies); this test proves nothing below 2", dirsInBatch)
	}
	if prompts != 1 {
		t.Errorf("confirmation fired %d time(s) for %d directories, want exactly 1", prompts, dirsInBatch)
	}
}

// TestRunSweepReportsHeldInsteadOfClaimingEverythingIsClaimed guards the
// contradiction that the held filter would otherwise create: --check ends its
// unclaimed group by pointing at --clean (R7.1), so a --clean that answers
// "every ebuild is claimed by an entry" for a held finding tells the operator
// the opposite of what they were just shown. The ebuild is unclaimed; it is
// protected.
func TestRunSweepReportsHeldInsteadOfClaimingEverythingIsClaimed(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixtureHeldOnly(t)
	setSweepClean(t, auOpts, true)
	setReconcileYes(t, auOpts, false)
	setReconcileInteractive(td, func() bool { return false })
	setSweepConfirm(td, func(string) bool {
		t.Fatal("a batch with nothing to remove must not prompt")
		return false
	})
	setSweepExecutor(td, func(_ context.Context, _ string, _ autoupdate.SweepBatch, _ ...autoupdate.SweepOption) autoupdate.SweepReport {
		t.Fatal("the executor must not run when nothing is removable")
		return autoupdate.SweepReport{}
	})

	out := captureStdout(t, func() {
		testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, nil, 1)
	})

	if !strings.Contains(out, "test-cat/held") {
		t.Errorf("the held directory is not named; the operator cannot tell why nothing happened:\n%s", out)
	}
	if strings.Contains(out, "every ebuild is claimed by an entry") {
		t.Errorf("the sweep claims every ebuild is claimed, contradicting the --check report that sent the operator here:\n%s", out)
	}
}

// TestRunSweepNothingToDoDoesNotPrompt: R3.5 — asking "remove 0 files?" would
// train the operator to say yes.
func TestRunSweepNothingToDoDoesNotPrompt(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	overlayDir := sweepOverlayFixture(t)
	// Remove the residue so the plan is empty.
	if err := os.Remove(filepath.Join(overlayDir, "test-cat", "residue", "residue-1.0.0.ebuild")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	setSweepClean(t, auOpts, true)
	setReconcileYes(t, auOpts, false)
	setReconcileInteractive(td, func() bool { return true })
	setSweepConfirm(td, func(string) bool {
		t.Fatal("an empty plan asked for confirmation")
		return false
	})

	out := captureStdout(t, func() {
		testAutoupdateRunWith(auOpts, td).runSweep(context.Background(), overlayDir, nil, 1)
	})
	if !strings.Contains(out, "Nothing to sweep") {
		t.Errorf("an empty plan did not say so:\n%s", out)
	}
}

// TestDisplaySweepPlanShowsBlockedDirectories: R5.1/R5.2 — a blocked directory
// names the entry to fix and states what it would have removed.
func TestDisplaySweepPlanShowsBlockedDirectories(t *testing.T) {
	batch := autoupdate.SweepBatch{
		Dirs: []autoupdate.SweepDirPlan{
			{
				Atom:        "test-cat/blocked",
				Blocked:     "test-cat/blocked",
				WouldRemove: []string{"1.0.0"},
				Keep:        map[string]string{},
			},
			{
				Atom:        "test-cat/orphan",
				WouldRemove: []string{"0.9.0"},
				Keep:        map[string]string{},
			},
		},
	}
	out := captureStdout(t, func() { displaySweepPlan(batch) })

	for _, want := range []string{
		"has no version pin",
		"no registry entry claims this directory",
		"would have removed: 1.0.0",
		"would have removed: 0.9.0",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("plan output missing %q:\n%s", want, out)
		}
	}
}

// TestDisplaySweepReportCountsAndExitPolicy: R6.2/R6.3 — the summary is where a
// human sees that work remains; a blocked or failed directory does not turn the
// command into a failure.
func TestDisplaySweepReportCountsAndExitPolicy(t *testing.T) {
	report := autoupdate.SweepReport{
		Results: []autoupdate.SweepDirResult{
			{Atom: "a/one", Removed: []string{"1.0.0"}, Kept: map[string]string{"2.0.0": "a/one"}},
			{Atom: "a/two", Blocked: "a/two", WouldRemove: []string{"1.0.0"}},
			{Atom: "a/three", Err: context.Canceled},
		},
		Removed: 1, Swept: 1, BlockedN: 1, Failed: 1,
	}
	out := captureStdout(t, func() { displaySweepReport(report) })

	for _, want := range []string{
		"Removed: one-1.0.0.ebuild",
		"claimed by a/one",
		"Swept 1 director(ies), removed 1 ebuild(s).",
		"1 director(ies) blocked",
		"1 director(ies) failed",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report output missing %q:\n%s", want, out)
		}
	}
}

// TestKeptLinesNamesTheClaimingEntry: R6.1 — "kept 1.28.5" invites the question
// the report exists to answer.
func TestKeptLinesNamesTheClaimingEntry(t *testing.T) {
	lines := keptLines(map[string]string{
		"1.28.5": "media-plugins/gst-vpx@stable",
		"9999":   "",
	})
	if len(lines) != 2 {
		t.Fatalf("lines = %v, want 2", lines)
	}
	if !strings.Contains(lines[0], "claimed by media-plugins/gst-vpx@stable") {
		t.Errorf("first line = %q", lines[0])
	}
	if !strings.Contains(lines[1], "kept by rule") {
		t.Errorf("second line = %q", lines[1])
	}
}

// =============================================================================
// The reconciliation points at the sweep (S027 sub-task 6.1)
// =============================================================================

// TestDivergenceReportPointsAtTheSweep: R7.1 — the report used to end at the
// finding. It now names the command that acts on it, but only when there is
// something to act on.
func TestDivergenceReportPointsAtTheSweep(t *testing.T) {
	const pointer = "bentoo overlay autoupdate --clean"

	t.Run("printed after a non-empty unclaimed group", func(t *testing.T) {
		divs := []autoupdate.Divergence{
			{Key: "cat/pkg", Kind: autoupdate.UnclaimedEbuild, Disk: "1.0.0"},
		}
		out := captureStdout(t, func() { displayDivergences(divs, 0) })
		if !strings.Contains(out, pointer) {
			t.Errorf("the unclaimed group did not name the sweep command:\n%s", out)
		}
	})

	// A held directory is never swept, so its ebuilds get a group of their
	// own that says so, and the --clean pointer is not offered for them.
	t.Run("held ebuilds are listed apart, without the pointer", func(t *testing.T) {
		divs := []autoupdate.Divergence{
			{Key: "dev-lang/rust", Kind: autoupdate.UnclaimedEbuild, Disk: "1.99.0", Held: true},
		}
		out := captureStdout(t, func() { displayDivergences(divs, 0) })
		if !strings.Contains(out, "hold = true") || !strings.Contains(out, "dev-lang/rust 1.99.0") {
			t.Errorf("the held group is missing or unworded:\n%s", out)
		}
		if strings.Contains(out, "no entry claims") || strings.Contains(out, pointer) {
			t.Errorf("a held ebuild is reported as entry-less or as --clean's to remove:\n%s", out)
		}
	})

	t.Run("absent when no ebuild is unclaimed", func(t *testing.T) {
		divs := []autoupdate.Divergence{
			{Key: "cat/pkg", Kind: autoupdate.StalePin, Pin: "1.0.0", Disk: "2.0.0"},
			{Key: "cat/other", Kind: autoupdate.NoEbuild, Pin: "1.0.0"},
		}
		out := captureStdout(t, func() { displayDivergences(divs, 1) })
		if strings.Contains(out, pointer) {
			t.Errorf("the sweep command was suggested with nothing to sweep:\n%s", out)
		}
	})
}

// TestKeptLinesNamesTheMaskLine: a version kept because the overlay masks the
// claimed one says so, naming the mask line, instead of "claimed by".
func TestKeptLinesNamesTheMaskLine(t *testing.T) {
	lines := keptLines(map[string]string{
		"3.2.1": "package.mask >=dev-util/mdds-4",
		"4.0.0": "dev-util/mdds",
	})
	if len(lines) != 2 {
		t.Fatalf("lines = %v, want 2", lines)
	}
	if want := "3.2.1 — kept: newest unmasked, >=dev-util/mdds-4 masked in profiles/package.mask"; lines[0] != want {
		t.Errorf("first line = %q, want %q", lines[0], want)
	}
	if !strings.Contains(lines[1], "claimed by dev-util/mdds") {
		t.Errorf("second line = %q", lines[1])
	}
}
