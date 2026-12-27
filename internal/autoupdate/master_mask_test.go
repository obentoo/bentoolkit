package autoupdate

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// masterMaskTrees is an overlay of the given ebuilds with masters = gentoo, its
// own package.mask and package.unmask, and a ::gentoo tree with mask.
func masterMaskTrees(t *testing.T, tree map[string][]string, mask, ownMask, ownUnmask string) (overlay, gentoo string) {
	t.Helper()
	overlay, gentoo = sweepOverlay(t, tree, ownMask), t.TempDir()
	for path, body := range map[string]string{
		filepath.Join(overlay, "metadata", "layout.conf"):    "masters = gentoo\n",
		filepath.Join(overlay, "profiles", "repo_name"):      "bentoo\n",
		filepath.Join(overlay, "profiles", "package.unmask"): ownUnmask,
		filepath.Join(gentoo, "profiles", "package.mask"):    mask,
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return overlay, gentoo
}

// The entries ::gentoo added on 2026-12-14 and 2026-12-26, and the ways an
// overlay answers one.
func TestFindMasterMasks(t *testing.T) {
	const (
		seaborn = "# Fails tests.  Removal on 2027-01-13.\ndev-python/seaborn\n"
		kernels = "=virtual/dist-kernel-6.18.70\n=virtual/dist-kernel-6.18.71\n"
	)
	tree := map[string][]string{
		"dev-python/seaborn":  {"0.13.2"},
		"virtual/dist-kernel": {"6.18.69", "6.18.70", "7.4.0", "9999"},
	}
	cases := []struct {
		name, mask, ownMask, ownUnmask string
		want                           map[string][]string // package + mask line -> versions
	}{
		{name: "both cases of 2026-12-26", mask: seaborn + "\n" + kernels,
			want: map[string][]string{"dev-python/seaborn dev-python/seaborn": {"0.13.2"}, "virtual/dist-kernel =virtual/dist-kernel-6.18.70": {"6.18.70"}}},
		{name: "a range hides several versions", mask: "<virtual/dist-kernel-7 # old\n",
			want: map[string][]string{"virtual/dist-kernel <virtual/dist-kernel-7": {"6.18.69", "6.18.70"}}},
		{name: "a cooldown mask of ours does not answer ::gentoo's", mask: seaborn,
			ownMask: "# BEGIN bentoo-cooldown format=1 days=7\n# cooldown since=2026-12-24T20:42:00Z origin=manual\n=dev-python/seaborn-0.13.2\n# END bentoo-cooldown\n",
			want:    map[string][]string{"dev-python/seaborn dev-python/seaborn": {"0.13.2"}}},
		{name: "an unmask of another version does not", mask: seaborn, ownUnmask: "<dev-python/seaborn-0.13\n",
			want: map[string][]string{"dev-python/seaborn dev-python/seaborn": {"0.13.2"}}},
		{name: "nor does one of ::gentoo's own copy", mask: seaborn, ownUnmask: "dev-python/seaborn::gentoo\n",
			want: map[string][]string{"dev-python/seaborn dev-python/seaborn": {"0.13.2"}}},

		{name: "unmasked by the overlay", mask: seaborn, ownUnmask: "# we keep it\ndev-python/seaborn\n"},
		{name: "removed by the overlay", mask: seaborn, ownMask: "-dev-python/seaborn\n"},
		{name: "masked by hand here too", mask: seaborn, ownMask: "dev-python/seaborn\n"},
		{name: "a line for ::gentoo's copy only", mask: "dev-python/seaborn::gentoo\n"},
		{name: "a live ebuild", mask: "=virtual/dist-kernel-9999\n"},
		{name: "a package of another name", mask: "dev-python/seaborn-extras\nx11-libs/dev-python\n"},
		{name: "a commented line", mask: "#dev-python/seaborn\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			overlay, gentoo := masterMaskTrees(t, tree, tc.mask, tc.ownMask, tc.ownUnmask)
			masks, err := FindMasterMasks(overlay, gentoo)
			if err != nil {
				t.Fatalf("FindMasterMasks: %v", err)
			}
			got := map[string][]string{}
			for _, m := range masks {
				got[m.Package+" "+m.Mask] = m.Versions
				if want := filepath.Join(gentoo, "profiles", "package.mask"); m.File != want {
					t.Errorf("%s: File = %s, want %s", m.Package, m.File, want)
				}
			}
			if len(got)+len(tc.want) > 0 && !reflect.DeepEqual(got, tc.want) {
				t.Errorf("masks = %v, want %v", got, tc.want)
			}
		})
	}
}

// Without a ::gentoo tree, or below another master, there is nothing to say;
// an overlay whose masters cannot be read is an error, never a clean answer.
func TestFindMasterMasks_NothingToMeasure(t *testing.T) {
	overlay, gentoo := masterMaskTrees(t, map[string][]string{"dev-python/seaborn": {"0.13.2"}}, "dev-python/seaborn\n", "", "")
	if got, err := FindMasterMasks(overlay, ""); err != nil || got != nil {
		t.Errorf("no ::gentoo tree: %v, %v", got, err)
	}
	if got, err := FindMasterMasks(overlay, t.TempDir()); err != nil || got != nil {
		t.Errorf("a tree without package.mask: %v, %v", got, err)
	}
	layout := filepath.Join(overlay, "metadata", "layout.conf")
	if err := os.WriteFile(layout, []byte("masters = other\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, err := FindMasterMasks(overlay, gentoo); err != nil || got != nil {
		t.Errorf("another master: %v, %v", got, err)
	}
	if err := os.Remove(layout); err != nil {
		t.Fatal(err)
	}
	if _, err := FindMasterMasks(overlay, gentoo); err == nil {
		t.Error("an unreadable layout.conf read as no masks")
	}
}
