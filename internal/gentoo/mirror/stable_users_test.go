package mirror

import (
	"strings"
	"testing"
)

func TestCheckStableCopy(t *testing.T) {
	body := func(slot, keywords string) string {
		return "EAPI=8\nSLOT=\"" + slot + "\"\nKEYWORDS=\"" + keywords + "\"\n"
	}
	const declared = "Backport of a security fix. Kept for users of stable keywords: ::gentoo's 3.0 is ~arch."
	for name, tc := range map[string]struct {
		ours    string
		gentoo  map[string]string
		mask    string
		patched string
		// needed is Needed(); stable and best are what it was read from.
		found, needed bool
		stable, best  string
	}{
		"::gentoo's stable is older": {
			gentoo: map[string]string{"1.9": body("0", "amd64"), "3.0": body("0", "~amd64")},
			found:  true, needed: true, stable: "1.9", best: "3.0",
		},
		"nothing stable in ::gentoo": {
			gentoo: map[string]string{"3.0": body("0", "~amd64")},
			found:  true, needed: true, best: "3.0",
		},
		"declaration split over lines": {
			gentoo:  map[string]string{"3.0": body("0", "~amd64")},
			patched: "Kept for users of\n  stable keywords.",
			found:   true, needed: true, best: "3.0",
		},
		"::gentoo stabilised a newer one": {
			gentoo: map[string]string{"1.9": body("0", "amd64"), "3.0": body("0", "amd64 ~arm64")},
			found:  true, stable: "3.0", best: "3.0",
		},
		"::gentoo stabilised our version": {
			gentoo: map[string]string{"2.0": body("0", "amd64"), "3.0": body("0", "~amd64")},
			found:  true, stable: "2.0", best: "3.0",
		},
		"the newer stable one is masked": {
			gentoo: map[string]string{"1.9": body("0", "amd64"), "3.0": body("0", "amd64")}, mask: ">=cat/pkg-3",
			found: true, needed: true, stable: "1.9", best: "1.9",
		},
		"the newer stable one is another slot": {
			gentoo: map[string]string{"1.9": body("0", "amd64"), "3.0": body("3", "amd64")},
			found:  true, needed: true, stable: "1.9", best: "1.9",
		},
		"our copy is not stable": {ours: body("0", "~amd64"), gentoo: map[string]string{"3.0": body("0", "~amd64")}},
		"another reason declared": {
			gentoo: map[string]string{"3.0": body("0", "~amd64")}, patched: "Kept for a patch of ours.",
		},
		"package not in ::gentoo": {},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.ours == "" {
				tc.ours = body("0", "amd64")
			}
			if tc.patched == "" {
				tc.patched = declared
			}
			overlay, gentoo := t.TempDir(), t.TempDir()
			tree(t, overlay, "cat/pkg", map[string]string{"2.0": tc.ours})
			tree(t, gentoo, "cat/pkg", tc.gentoo)
			writeFile(t, gentoo+"/profiles/package.mask", tc.mask+"\n")

			got, err := CheckStableCopy(overlay, gentoo, "cat", "pkg", "2.0", tc.patched)
			if err != nil {
				t.Fatal(err)
			}
			if !tc.found {
				if got != nil {
					t.Errorf("got %+v, want nothing", got)
				}
				return
			}
			if got == nil {
				t.Fatal("got nothing, want the copy measured")
			}
			if want := (StableCopy{Ours: "2.0", Slot: "0", Stable: tc.stable, Best: tc.best}); *got != want || got.Needed() != tc.needed {
				t.Errorf("got %+v, needed %t; want %+v, needed %t", *got, got.Needed(), want, tc.needed)
			}
		})
	}
}

func TestStableCopyDetail(t *testing.T) {
	for name, tc := range map[string]struct {
		copy StableCopy
		want string
	}{
		"needed":        {StableCopy{Ours: "2.0", Slot: "0", Stable: "1.9", Best: "3.0"}, "cat/pkg-3.0 (SLOT 0) is only ~amd64, and without our 2.0 they would get 1.9"},
		"nothing there": {StableCopy{Ours: "2.0", Slot: "0", Best: "3.0"}, "they would get no version at all"},
		"reason gone":   {StableCopy{Ours: "2.0", Slot: "0", Stable: "3.0", Best: "3.0"}, "::gentoo now has cat/pkg-3.0 stable (SLOT 0, ours is 2.0); compare the two and retire the copy"},
	} {
		if got := tc.copy.Detail("cat/pkg"); !strings.Contains(got, tc.want) {
			t.Errorf("%s: %q does not contain %q", name, got, tc.want)
		}
	}
}

func TestMetaStable(t *testing.T) {
	for name, tc := range map[string]struct {
		meta              Meta
		stable, keyworded bool
	}{
		"stable":                    {Meta{Body: `KEYWORDS="amd64 ~arm64"`}, true, true},
		"testing":                   {Meta{Body: `KEYWORDS="~amd64 arm64"`}, false, true},
		"another arch":              {Meta{Body: `KEYWORDS="arm64"`}, false, false},
		"the cache outranks text":   {Meta{Body: `KEYWORDS="amd64"`, cache: map[string]string{"KEYWORDS": "~amd64"}}, false, true},
		"a cache without KEYWORDS=": {Meta{Body: `KEYWORDS="amd64"`, cache: map[string]string{"SLOT": "0"}}, true, true},
	} {
		if s, k := tc.meta.Stable(Arch), tc.meta.Keyworded(Arch); s != tc.stable || k != tc.keyworded {
			t.Errorf("%s: Stable %t, Keyworded %t; want %t, %t", name, s, k, tc.stable, tc.keyworded)
		}
	}
}
