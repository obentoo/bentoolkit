package mirror

import (
	"path/filepath"
	"strings"
	"testing"
)

// keptQtwebengine assesses a dev-qt/qtwebengine-6.140.0 mirror whose ebuild is
// ours (oursGdb with header and patch lines rewritten by edit), against a
// ::gentoo that carries the same version and lists python3_15.
func keptQtwebengine(t *testing.T, edit func(string) string) Assessment {
	t.Helper()
	overlay, gentoo := t.TempDir(), t.TempDir()
	gentooPy := strings.Replace(gentooGdb("x"), "{11..14}", "{11..15}", 1)
	ours := edit(strings.Replace(oursGdb, ">=dev-libs/rocdbgapi-6.3", "x", 1))
	tree(t, overlay, "dev-qt/qtwebengine", map[string]string{"6.140.0": ours})
	writeFile(t, filepath.Join(overlay, "dev-qt", "qtwebengine", "files", "qtwebengine-6.140.0-icu79.patch"), "ours\n")
	writeFile(t, filepath.Join(overlay, "dev-qt", "qtwebengine", "files", "qtwebengine-6.140.0-extra.patch"), "ours\n")
	tree(t, gentoo, "dev-qt/qtwebengine", map[string]string{"6.140.0": gentooPy, "6.140.0-r1": gentooPy})
	got, err := Assess(overlay, gentoo, "dev-qt", "qtwebengine", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].State != StateKept {
		t.Fatalf("%+v, want %s", got, StateKept)
	}
	return got[0]
}

const (
	ackHeader    = "# Mirrored from ::gentoo for the ICU 79 patch tagged below.\n# python3_15 is no longer a reason for it: ::gentoo lists it too."
	staleHeader  = "# Mirrored from ::gentoo only to add python3_15."
	icuTag       = "# BENTOO-DIVERGENCE: PATCHES - V8's regexp generator traps under ICU 79;\n# see the patch header.\n"
	icuPatches   = "PATCHES=( \"${FILESDIR}\"/${PN}-6.140.0-icu79.patch )\n\nsrc_prepare() {"
	extraPatches = "PATCHES+=( \"${FILESDIR}\"/${P}-extra.patch )\n\nsrc_prepare() {"
)

// TestAssess_KeptAcknowledged is dev-qt/qtwebengine:6 (2026-12-13): its
// header already said python3_15 was no longer its reason and its patch
// carried a BENTOO-DIVERGENCE tag, yet every run told the operator to update
// both. Only an ebuild meeting the whole rule of Acknowledges stops the
// instruction; every partial one keeps it.
func TestAssess_KeptAcknowledged(t *testing.T) {
	cases := []struct {
		name string
		edit func(string) string
		want bool
	}{
		{"header and tag acknowledge it", func(s string) string {
			s = strings.Replace(s, staleHeader, ackHeader, 1)
			return strings.Replace(s, "src_prepare() {", icuTag+icuPatches, 1)
		}, true},
		{"header still claims python3_15", func(s string) string {
			return strings.Replace(s, "src_prepare() {", icuTag+icuPatches, 1)
		}, false},
		{"patch untagged", func(s string) string {
			s = strings.Replace(s, staleHeader, ackHeader, 1)
			return strings.Replace(s, "src_prepare() {", icuPatches, 1)
		}, false},
		{"python-only tag covers nothing", func(s string) string {
			s = strings.Replace(s, staleHeader, ackHeader, 1)
			return strings.Replace(s, "src_prepare() {", "# BENTOO-DIVERGENCE: PATCHES - python3_15 fix.\n"+icuPatches, 1)
		}, false},
		{"a second patch outside the tag", func(s string) string {
			s = strings.Replace(s, staleHeader, ackHeader, 1)
			return strings.Replace(s, "src_prepare() {", icuTag+icuPatches+"\n}\n\n"+extraPatches, 1)
		}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := keptQtwebengine(t, tc.edit)
			if a.Acknowledged != tc.want {
				t.Fatalf("Acknowledged = %v, want %v (kept for %q)", a.Acknowledged, tc.want, a.Kept)
			}
			d := a.Detail()
			if nags := strings.Contains(d, "update its header"); nags == tc.want {
				t.Errorf("detail %q: asks for the header edit = %v, want %v", d, nags, !tc.want)
			}
			if !strings.Contains(d, "the mirror is kept for: "+a.Kept) {
				t.Errorf("detail %q must still say why the mirror is kept", d)
			}
		})
	}
}

func TestAcknowledgesNeedsADivergence(t *testing.T) {
	body := ackHeader + "\n" + icuTag + icuPatches + "\n"
	if Acknowledges(body, "qtwebengine", "6.140.0", "", nil) {
		t.Error("an ebuild with no reported divergence was called acknowledged")
	}
	if !Acknowledges(body, "qtwebengine", "6.140.0", "", []string{"qtwebengine-6.140.0-icu79.patch"}) {
		t.Error("a tagged files/ entry was not covered")
	}
}
