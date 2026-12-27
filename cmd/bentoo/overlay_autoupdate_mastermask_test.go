package main

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestReportMasterMasks: the footer of a check names the package, its hidden
// version and ::gentoo's line; a check of one other package stays silent, and
// so does an overlay ::gentoo hides nothing from.
func TestReportMasterMasks(t *testing.T) {
	root := t.TempDir()
	overlay, gentoo := filepath.Join(root, "overlay"), filepath.Join(root, "gentoo")
	writeMirrorFile(t, filepath.Join(overlay, "metadata", "layout.conf"), "masters = gentoo\n")
	writeMirrorFile(t, filepath.Join(overlay, "dev-python", "seaborn", "seaborn-0.13.2.ebuild"), "EAPI=8\nSLOT=\"0\"\n")
	writeMirrorFile(t, filepath.Join(gentoo, "profiles", "package.mask"), "# Removal on 2027-01-13.\ndev-python/seaborn\n")
	t.Setenv("BENTOO_GENTOO_REPO", gentoo)
	report := func(only string) string {
		return captureStdout(t, func() { testAutoupdateRun(testAutoupdateOptions()).reportMasterMasks(overlay, only) })
	}

	out := report("")
	for _, want := range []string{"1 mask(s) of ::gentoo hide ebuilds of this overlay", "dev-python/seaborn 0.13.2 — masked by dev-python/seaborn (" + gentoo} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if out := report("dev-python/seaborn:0"); !strings.Contains(out, "0.13.2") {
		t.Errorf("a check of the package itself says nothing:\n%s", out)
	}
	if out := report("dev-libs/other"); strings.TrimSpace(out) != "" {
		t.Errorf("a check of another package printed:\n%s", out)
	}
	writeMirrorFile(t, filepath.Join(overlay, "profiles", "package.unmask"), "dev-python/seaborn\n")
	if out := report(""); strings.TrimSpace(out) != "" {
		t.Errorf("an unmasked package was reported:\n%s", out)
	}
}
