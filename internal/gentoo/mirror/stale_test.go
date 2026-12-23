package mirror

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestAssess_StaleSameVersion is llvm-core/llvm-23.1.8 on 2026-12-23: ::gentoo
// edited its ebuild in place after we copied it, and still lacks python3_15.
// Both sides read "23.1.8", so every report called the mirror up to date.
func TestAssess_StaleSameVersion(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	was := gentooGdb(">=dev-libs/rocdbgapi-6.3")
	edited := strings.Replace(was, "\tdefault\n", "\tfilter-lto\n\tdefault\n", 1)
	patched := strings.Replace(was, "\tdefault\n", "\teapply \"${FILESDIR}\"/${P}-fix.patch\n\tdefault\n", 1)
	asOurs := func(theirs string) string {
		return strings.Replace(strings.Replace(theirs, "{11..14}", "{11..15}", 1), "PYTHON_COMPAT=(",
			"# Mirrored from ::gentoo only to add python3_15.\n# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\nPYTHON_COMPAT=(", 1)
	}
	for _, c := range []struct {
		atom, ours, theirs string
		state              State
		evidence           []string
	}{
		{"dev-libs/edited", asOurs(was), edited, StateStale, []string{"filter-lto", "declare only the python3_15 change"}},
		{"dev-libs/dropped", asOurs(edited), was, StateStale, []string{"filter-lto"}},
		{"dev-libs/untagged", strings.Replace(asOurs(was), "# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\n", "", 1), edited,
			StateStale, []string{"filter-lto", "cannot tell"}},
		{"dev-libs/patch", asOurs(patched), patched, StateStale, []string{"files/patch-1.0-fix.patch (::gentoo's has other bytes)"}},
		{"dev-libs/same", asOurs(was), strings.Replace(was, "KEYWORDS=\"", "KEYWORDS=\"~sparc ", 1) + "# a comment\n", StateCurrent, nil},
		// Two edits on one ebuild: nobody can tell them apart line by line.
		{"dev-libs/ours", strings.Replace(asOurs(was), "PYTHON_COMPAT=(", "# BENTOO-DIVERGENCE: src_prepare - LTO kept, it builds here.\nPYTHON_COMPAT=(", 1), edited, StateCurrent, nil},
		{"dev-libs/fork", strings.Replace(asOurs(was), "# Mirrored from ::gentoo only to add python3_15.\n", "", 1), edited, StateCurrent, nil},
	} {
		tree(t, overlay, c.atom, map[string]string{"1.0": c.ours})
		tree(t, gentoo, c.atom, map[string]string{"1.0": c.theirs})
		category, pn, _ := strings.Cut(c.atom, "/")
		if pn == "patch" {
			writeFile(t, filepath.Join(overlay, category, pn, "files", "patch-1.0-fix.patch"), "ours\n")
			writeFile(t, filepath.Join(gentoo, category, pn, "files", "patch-1.0-fix.patch"), "theirs\n")
		}
		got, err := Assess(overlay, gentoo, category, pn, "")
		if err != nil || len(got) != 1 || got[0].State != c.state {
			t.Errorf("%s: %+v, %v, want %s", c.atom, got, err, c.state)
			continue
		}
		for _, w := range c.evidence {
			if d := got[0].Detail(); !strings.Contains(d, w) || !strings.Contains(d, got[0].Stale) {
				t.Errorf("%s: detail %q does not name %q", c.atom, d, w)
			}
		}
	}
	if StateStale.String() != "stale" {
		t.Errorf("state word = %q", StateStale.String())
	}
}
