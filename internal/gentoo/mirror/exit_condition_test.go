package mirror

import (
	"strings"
	"testing"
)

func TestParseExitCondition(t *testing.T) {
	for text, want := range map[string]ExitCondition{
		"No code change. Remove the copy once ::gentoo ships >=0.13.0.":                         {AtLeast: "0.13.0"},
		"Fold back into ::gentoo once it ships\n  >=5.0.0 with python3_15. The 0.8 copy stays.": {AtLeast: "5.0.0", NeedsTarget: true},
		"remove the copy once ::gentoo ships the version carried here":                          {},
		"once ::gentoo ships the version carried here with python3_15.":                         {NeedsTarget: true},
		"remove both copies once ::gentoo ships >=1.17 listing python3_15.":                     {AtLeast: "1.17", NeedsTarget: true},
		"Drop it once ::gentoo lists >= 1.0_rc2-r1.":                                            {AtLeast: "1.0_rc2-r1"},
	} {
		got, ok := ParseExitCondition(text)
		got.Text = ""
		if !ok || got != want {
			t.Errorf("%q: got %+v, %v; want %+v", text, got, ok, want)
		}
	}
	for _, text := range []string{
		"",
		"remove the copy once ::gentoo lists python3_15.",
		"once ::gentoo ships >=2.6 with Signalsmith handled.",
		"once ::gentoo ships >=9.2.0, unless ::gentoo still caps OpenCV below 5.",
		"once ::gentoo carries >=0.28.2 and chromium no longer needs it ahead.",
		"once ::gentoo ships >=1.0 with python3_15 and enables that protocol.",
	} {
		if got, ok := ParseExitCondition(text); ok {
			t.Errorf("%q: read as %+v, want unreadable", text, got)
		}
	}
}

func TestCheckExit(t *testing.T) {
	body := func(slot, targets, keywords string) string {
		return "EAPI=8\nPYTHON_COMPAT=( python3_{11.." + targets + "} )\nSLOT=\"" + slot + "\"\nKEYWORDS=\"" + keywords + "\"\n"
	}
	const carried = "Remove once ::gentoo ships the version carried here."
	const target = "Remove once ::gentoo ships >=2.0 with python3_15."
	for name, tc := range map[string]struct {
		gentoo  map[string]string
		mask    string
		patched string
		want    string
	}{
		"carried version shipped":      {map[string]string{"2.0": body("0", "14", "~amd64")}, "", carried, "2.0"},
		"newer than ours":              {map[string]string{"1.0": body("0", "14", "amd64"), "2.1": body("0", "14", "~amd64")}, "", carried, "2.1"},
		"below ours":                   {map[string]string{"1.9": body("0", "15", "~amd64")}, "", "Remove once ::gentoo ships >=1.5.", ""},
		"below the condition":          {map[string]string{"2.0": body("0", "15", "~amd64")}, "", "Remove once ::gentoo ships >=2.5.", ""},
		"python3_15 still missing":     {map[string]string{"2.0": body("0", "14", "~amd64")}, "", target, ""},
		"python3_15 listed":            {map[string]string{"2.0": body("0", "15", "~amd64")}, "", target, "2.0"},
		"masked":                       {map[string]string{"2.0": body("0", "15", "~amd64")}, ">=cat/pkg-2", target, ""},
		"no amd64 keyword":             {map[string]string{"2.0": body("0", "15", "~arm64")}, "", target, ""},
		"another slot":                 {map[string]string{"2.0": body("3", "15", "~amd64")}, "", target, ""},
		"package not in ::gentoo":      {nil, "", carried, ""},
		"no condition a program reads": {map[string]string{"2.0": body("0", "15", "~amd64")}, "", "Kept for a patch.", ""},
	} {
		t.Run(name, func(t *testing.T) {
			overlay, gentoo := t.TempDir(), t.TempDir()
			tree(t, overlay, "cat/pkg", map[string]string{"2.0": body("0", "15", "~amd64")})
			tree(t, gentoo, "cat/pkg", tc.gentoo)
			writeFile(t, gentoo+"/profiles/package.mask", tc.mask+"\n")
			got, err := CheckExit(overlay, gentoo, "cat", "pkg", "2.0", tc.patched)
			if err != nil {
				t.Fatal(err)
			}
			switch {
			case tc.want == "" && got != nil:
				t.Errorf("met by %s, want not met", got.Gentoo)
			case tc.want != "" && (got == nil || got.Gentoo != tc.want):
				t.Errorf("got %+v, want met by %s", got, tc.want)
			case got != nil && !strings.Contains(got.Detail("cat/pkg"), "::gentoo now ships cat/pkg-"+tc.want):
				t.Errorf("detail %q does not name ::gentoo's version", got.Detail("cat/pkg"))
			}
		})
	}
}
