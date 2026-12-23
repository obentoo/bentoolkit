package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

func writeMirrorFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

const mirrorTestRecord = `["dev-debug/gdb"]
hold = true
url = "https://sourceware.org/pub/gdb/releases/"
parser = "regex"
pattern = 'gdb-([0-9.]+)\.tar\.xz'
comments = """
gdb — fixture.
"""
# END
`

// mirrorTestOverlay is an overlay whose held gdb mirror ::gentoo overtook by a
// version (a revision-only overtake is re-mirrored despite the hold), with a
// guard block holding one stale line, and the ::gentoo tree beside it.
func mirrorTestOverlay(t *testing.T) (overlay, gentoo string) {
	t.Helper()
	root := t.TempDir()
	overlay, gentoo = filepath.Join(root, "overlay"), filepath.Join(root, "gentoo")
	body := "EAPI=8\nPYTHON_COMPAT=( python3_{11..14} )\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
	writeMirrorFile(t, filepath.Join(overlay, "dev-debug", "gdb", "gdb-18.1-r2.ebuild"),
		"# Mirrored from ::gentoo only to add python3_15.\n"+strings.Replace(body, "{11..14}", "{11..15}", 1))
	writeMirrorFile(t, filepath.Join(gentoo, "dev-debug", "gdb", "gdb-18.2.ebuild"), body)
	py15 := strings.Replace(body, "{11..14}", "{11..15}", 1)
	writeMirrorFile(t, filepath.Join(overlay, "dev-debug", "rr", "rr-5.10.0.ebuild"),
		"# Based on ::gentoo's 5.9.0-r1 ebuild; python3_15 added.\n"+py15+"newinitd \"${FILESDIR}\"/rr-zen_workaround.initd rr-zen_workaround\n")
	writeMirrorFile(t, filepath.Join(gentoo, "dev-debug", "rr", "rr-5.10.0.ebuild"), py15)
	writeMirrorFile(t, filepath.Join(overlay, ".autoupdate", "packages.toml"), mirrorTestRecord)
	writeMirrorFile(t, filepath.Join(overlay, "profiles", "package.mask"),
		mirror.GuardBegin+"\n>dev-debug/gdb-18.1-r2:0::gentoo\n>dev-python/gone-1.0:0::gentoo\n"+mirror.GuardEnd+"\n")
	return overlay, gentoo
}

// TestRunLint_StaleMirrorGuardFails: a registry with no issue still fails the
// lint on a stale guard line, and the line is named.
func TestRunLint_StaleMirrorGuardFails(t *testing.T) {
	overlay, _ := mirrorTestOverlay(t)
	var code int
	out := captureStdout(t, func() {
		code = exitCodeFor(testAutoupdateRun(testAutoupdateOptions()).runLint(overlay))
	})
	if code != 1 || !strings.Contains(out, "profiles/package.mask:3: mirror-guard: >dev-python/gone-1.0:0::gentoo") {
		t.Errorf("exit %d, output:\n%s", code, out)
	}
	if strings.Contains(out, "gdb-18.1-r2:0::gentoo") {
		t.Errorf("a guard line that still guards our mirror was reported:\n%s", out)
	}
}

// TestReportMirrors_PrintsOvertakenHeldAndGuard: the footer of a check names
// the overtaken mirror, why it was not queued (its hold), and the stale guard.
func TestReportMirrors_PrintsOvertakenHeldAndGuard(t *testing.T) {
	overlay, gentoo := mirrorTestOverlay(t)
	t.Setenv("BENTOO_GENTOO_REPO", gentoo)
	out := captureStdout(t, func() {
		testAutoupdateRun(testAutoupdateOptions()).reportMirrors(overlay, nil, "")
	})
	for _, want := range []string{"1 mirror(s) overtaken by ::gentoo", "dev-debug/gdb:0  ours 18.1-r2, ::gentoo 18.2", "hold = true", "1 stale line(s)", "dev-python/gone",
		"1 mirror(s) kept although ::gentoo lists python3_15", "dev-debug/rr:0  ours 5.10.0, ::gentoo 5.10.0 — python3_15 now in ::gentoo; the mirror is kept for: the ebuild differs"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	scoped := captureStdout(t, func() {
		testAutoupdateRun(testAutoupdateOptions()).reportMirrors(overlay, nil, "dev-libs/other")
	})
	if strings.TrimSpace(scoped) != "" {
		t.Errorf("a single-package check of another package printed:\n%s", scoped)
	}
	if strings.Contains(out, "retire the mirror") {
		t.Errorf("a mirror with a divergence of its own was offered for retirement:\n%s", out)
	}
}

// TestReportMirrors_BaseGoneIsARetireCandidate is sys-auth/polkit-128: a pure
// python3_15 mirror whose version ::gentoo replaced with 128-r1, which lists
// python3_15 and rewrote the inherit line. The footer offers the retirement
// and never calls ::gentoo's own edit a divergence the mirror is kept for.
func TestReportMirrors_BaseGoneIsARetireCandidate(t *testing.T) {
	root := t.TempDir()
	overlay, gentoo := filepath.Join(root, "overlay"), filepath.Join(root, "gentoo")
	body := func(inherit string) string {
		return "EAPI=8\nPYTHON_COMPAT=( python3_{12..15} )\n" + inherit + "\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
	}
	writeMirrorFile(t, filepath.Join(overlay, "sys-auth", "polkit", "polkit-128.ebuild"),
		"# Mirrored from ::gentoo only to add python3_15.\n# BENTOO-DIVERGENCE: BDEPEND - python3_15 added to PYTHON_COMPAT, nothing else.\n"+body("inherit meson pam"))
	writeMirrorFile(t, filepath.Join(gentoo, "sys-auth", "polkit", "polkit-128-r1.ebuild"), body("inherit meson optfeature pam"))
	writeMirrorFile(t, filepath.Join(overlay, "sys-auth", "untagged", "untagged-1.ebuild"),
		"# Mirrored from ::gentoo only to add python3_15.\n"+body("inherit meson pam"))
	writeMirrorFile(t, filepath.Join(gentoo, "sys-auth", "untagged", "untagged-1-r1.ebuild"), body("inherit meson optfeature pam"))
	t.Setenv("BENTOO_GENTOO_REPO", gentoo)

	out := captureStdout(t, func() {
		testAutoupdateRun(testAutoupdateOptions()).reportMirrors(overlay, nil, "")
	})
	for _, want := range []string{
		"2 mirror(s) ::gentoo passed with python3_15 after dropping the version they copy",
		`sys-auth/polkit:0  ours 128, ::gentoo 128-r1 — retire candidate, its tags declare only python3_15; differs by: the ebuild has a line no ::gentoo ebuild has: "inherit meson pam"`,
		"sys-auth/untagged:0  ours 1, ::gentoo 1-r1 — cannot tell whose change it is; differs by:",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, never := range []string{"mirror(s) kept although", "the mirror is kept for", "instead of retiring"} {
		if strings.Contains(out, never) {
			t.Errorf("output claims a divergence nobody can attribute (%q):\n%s", never, out)
		}
	}
}

// TestReportMirrors_NamesTheOnesGentooEditedInPlace is llvm-core/llvm-23.1.8:
// ::gentoo added a patchset to its ebuild of the version we mirror, and no
// comparison of versions shows that.
func TestReportMirrors_NamesTheOnesGentooEditedInPlace(t *testing.T) {
	root := t.TempDir()
	overlay, gentoo := filepath.Join(root, "overlay"), filepath.Join(root, "gentoo")
	theirs := "EAPI=8\nPYTHON_COMPAT=( python3_{12..14} )\nSLOT=\"23\"\nKEYWORDS=\"~amd64\"\n"
	header := "# Mirrored from ::gentoo only to add python3_15.\n"
	tag := "# BENTOO-DIVERGENCE: BDEPEND - python3_15 added to PYTHON_COMPAT, nothing else.\n"
	ours := strings.Replace(theirs, "{12..14}", "{12..15}", 1)
	for name, head := range map[string]string{"llvm": header + tag, "untagged": header} {
		writeMirrorFile(t, filepath.Join(overlay, "llvm-core", name, name+"-23.1.8.ebuild"), head+ours)
		writeMirrorFile(t, filepath.Join(gentoo, "llvm-core", name, name+"-23.1.8.ebuild"), theirs+"LLVM_PATCHSET=23.1.6\n")
	}
	t.Setenv("BENTOO_GENTOO_REPO", gentoo)

	out := captureStdout(t, func() {
		testAutoupdateRun(testAutoupdateOptions()).reportMirrors(overlay, nil, "")
	})
	for _, want := range []string{
		"2 mirror(s) ::gentoo edited in place after we copied them",
		`llvm-core/llvm:23  23.1.8 — ::gentoo's has "LLVM_PATCHSET=23.1.6"` + "\n",
		`llvm-core/untagged:23  23.1.8 — ::gentoo's has "LLVM_PATCHSET=23.1.6" (no tag says what is ours)` + "\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func TestMirrorDisposition(t *testing.T) {
	f := autoupdate.MirrorFinding{Record: "a/b"}
	for want, c := range map[string]struct {
		refused string
		queued  bool
	}{
		"re-mirror queued":   {queued: true},
		"no registry record": {refused: autoupdate.MirrorNoRecord},
		"enabled = false":    {refused: "enabled = false"},
		"not queued by this": {},
	} {
		f.Refused = c.refused
		if got := mirrorDisposition(f, map[string]bool{"a/b": c.queued}); !strings.Contains(got, want) {
			t.Errorf("disposition %q, want it to say %q", got, want)
		}
	}
}

// TestDisplayMirrorConversion_GuardLine: the apply summary names the guard
// line it moved and the one still stale.
func TestDisplayMirrorConversion_GuardLine(t *testing.T) {
	result := &autoupdate.ApplyResult{
		MirrorGuardMoved: []mirror.GuardMove{{Line: 3, Package: "dev-debug/gdb", Slot: "0", From: "18.1-r2", To: "18.1-r3"}},
		MirrorGuard:      []mirror.GuardIssue{{Line: 4, Text: ">dev-python/gone-1.0:0::gentoo", Reason: "the overlay no longer carries dev-python/gone:0"}},
	}
	out := captureStdout(t, func() { displayMirrorConversion(result) })
	if !strings.Contains(out, "guard line moved to our version") || !strings.Contains(out, "profiles/package.mask:3: mirror-guard: >dev-debug/gdb-18.1-r2:0::gentoo -> >dev-debug/gdb-18.1-r3:0::gentoo") ||
		!strings.Contains(out, "guard line still stale") || !strings.Contains(out, "profiles/package.mask:4") {
		t.Errorf("output:\n%s", out)
	}
	if strings.Contains(out, "same-version mirror") {
		t.Errorf("a re-mirror without a conversion warned about prose:\n%s", out)
	}
}
