package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// lintGuardOverlay is an overlay with a lint-clean registry, our gdb mirror
// at 18.1-r2 and a guard block holding guard.
func lintGuardOverlay(t *testing.T, guard string) (overlay, maskPath string) {
	t.Helper()
	overlay = filepath.Join(t.TempDir(), "overlay")
	writeMirrorFile(t, filepath.Join(overlay, "dev-debug", "gdb", "gdb-18.1-r2.ebuild"),
		"# Mirrored from ::gentoo only to add python3_15.\nEAPI=8\nPYTHON_COMPAT=( python3_{11..15} )\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n")
	writeMirrorFile(t, filepath.Join(overlay, ".autoupdate", "packages.toml"), mirrorTestRecord)
	maskPath = filepath.Join(overlay, "profiles", "package.mask")
	writeMirrorFile(t, maskPath, "# hand mask\n=dev-libs/x-1\n\n"+mirror.GuardBegin+"\n"+guard+mirror.GuardEnd+"\n")
	return overlay, maskPath
}

func readMaskFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// runLintGuard runs --lint (with --fix when fix) and returns the exit code,
// the error text and the output.
func runLintGuard(t *testing.T, overlay string, fix, yes bool) (int, string, string) {
	t.Helper()
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	setLintFix(t, auOpts, fix)
	setReconcileYes(t, auOpts, yes)
	setReconcileInteractive(td, func() bool { return false })
	setReconcileConfirm(td, func(string) bool {
		t.Error("a non-interactive run must not prompt")
		return false
	})
	var err error
	out := captureStdout(t, func() { err = testAutoupdateRunWith(auOpts, td).runLint(overlay) })
	msg := ""
	if err != nil {
		msg = err.Error()
		if st, ok := err.(*exitStatus); ok && st.cause != nil { //nolint:errorlint // the same identity test as func execute
			msg = st.cause.Error()
		}
	}
	return exitCodeFor(err), msg, out
}

// TestRunLintFix_MovesTheGuardBound: a bound below our mirror is the one
// guard finding --fix repairs; the run then describes the state after it.
func TestRunLintFix_MovesTheGuardBound(t *testing.T) {
	overlay, mask := lintGuardOverlay(t, ">dev-debug/gdb-18.1:0::gentoo\n")

	code, msg, out := runLintGuard(t, overlay, true, true)
	if code != 0 {
		t.Errorf("exit %d (%s), want 0 once the bound moved:\n%s", code, msg, out)
	}
	if want := "# hand mask\n=dev-libs/x-1\n\n" + mirror.GuardBegin + "\n>dev-debug/gdb-18.1-r2:0::gentoo\n" + mirror.GuardEnd + "\n"; readMaskFile(t, mask) != want {
		t.Errorf("package.mask:\n%s\nwant:\n%s", readMaskFile(t, mask), want)
	}
	for _, s := range []string{"- >dev-debug/gdb-18.1:0::gentoo", "+ >dev-debug/gdb-18.1-r2:0::gentoo", "Moved 1 mirror guard line(s)", "record model OK"} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
	if code, msg, _ := runLintGuard(t, overlay, false, false); code != 0 {
		t.Errorf("a plain --lint after --fix exits %d (%s)", code, msg)
	}
}

// TestRunLintFix_UnrepairableGuardStillFails: a line --fix cannot repair keeps
// the run failing with the guard's error, and no "OK" line follows, even
// after the repairable line beside it moved.
func TestRunLintFix_UnrepairableGuardStillFails(t *testing.T) {
	overlay, mask := lintGuardOverlay(t, ">dev-debug/gdb-18.1:0::gentoo\n>dev-python/gone-1.0:0::gentoo\n")

	code, msg, out := runLintGuard(t, overlay, true, true)
	if code != 1 || !strings.Contains(msg, "1 stale mirror guard line(s)") {
		t.Errorf("exit %d, error %q; want 1 and the stale guard error:\n%s", code, msg, out)
	}
	if strings.Contains(out, "record model OK") {
		t.Errorf("an OK line was printed while a guard line is stale:\n%s", out)
	}
	if !strings.Contains(out, "still need a human") || !strings.Contains(out, "dev-python/gone") {
		t.Errorf("the remaining line is not named:\n%s", out)
	}
	if got := readMaskFile(t, mask); !strings.Contains(got, ">dev-debug/gdb-18.1-r2:0::gentoo\n>dev-python/gone-1.0:0::gentoo\n") {
		t.Errorf("package.mask:\n%s", got)
	}

	// Nothing left to move: the same verdict, said once.
	code, msg, out = runLintGuard(t, overlay, true, true)
	if code != 1 || !strings.Contains(msg, "1 stale mirror guard line(s)") || strings.Contains(out, "record model OK") || !strings.Contains(out, "Nothing to move") {
		t.Errorf("second run: exit %d, error %q:\n%s", code, msg, out)
	}
}

// TestRunLint_GuardNotFixedWithoutFixOrConsent: plain --lint reports and
// fails without writing, and --fix without --yes off a terminal writes nothing.
func TestRunLint_GuardNotFixedWithoutFixOrConsent(t *testing.T) {
	overlay, mask := lintGuardOverlay(t, ">dev-debug/gdb-18.1:0::gentoo\n")
	before := readMaskFile(t, mask)
	for _, fix := range []bool{false, true} {
		code, msg, out := runLintGuard(t, overlay, fix, false)
		if code != 1 || !strings.Contains(msg, "stale mirror guard line(s)") || strings.Contains(out, "record model OK") {
			t.Errorf("fix=%v: exit %d, error %q:\n%s", fix, code, msg, out)
		}
		if readMaskFile(t, mask) != before {
			t.Errorf("fix=%v: package.mask was written:\n%s", fix, readMaskFile(t, mask))
		}
	}
}
