package overlay

import (
	"testing"

	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// TestCompare_ExitConditionMet: a patched copy whose recorded exit condition
// ::gentoo meets gets a finding and keeps its verdict; one whose condition is
// not met, or that belongs to a sibling line, gets none.
func TestCompare_ExitConditionMet(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	const body = "EAPI=8\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
	for _, tree := range []string{overlay, gentoo} {
		writeVerifyEbuild(t, tree, "app-crypt", "age", "1.4.0", body)
	}
	prov := &localRootedFakeProvider{root: gentoo, versions: map[string][]string{"app-crypt/age": {"1.4.0"}}}
	pkg := repo.PackageInfo{Category: "app-crypt", Package: "age", LatestVersion: "1.4.0"}

	const met = "Vendored tarball. Remove the copy once ::gentoo ships >=1.3.2."
	for name, tc := range map[string]struct {
		div  Divergence
		want int
	}{
		"met":          {Divergence{Patched: true, Entry: "app-crypt/age", Reason: met}, 1},
		"not met":      {Divergence{Patched: true, Entry: "app-crypt/age", Reason: "Remove the copy once ::gentoo ships >=1.5."}, 0},
		"sibling line": {Divergence{Patched: true, Entry: "app-crypt/age@old", Reason: met, LineClaims: map[string]LineClaim{"1.4.0": {Entry: "app-crypt/age"}}}, 0},
	} {
		t.Run(name, func(t *testing.T) {
			got, findings := verifyRun(t, overlay, prov, pkg, map[string]Divergence{"app-crypt/age": tc.div})
			if got.Verdict != VerdictKeep {
				t.Errorf("verdict %v, want keep: the condition informs, it decides nothing", got.Verdict)
			}
			n := 0
			for _, f := range findings {
				if f.Kind == FindingExitConditionMet {
					n++
				}
			}
			if n != tc.want {
				t.Errorf("%d exit-condition findings, want %d", n, tc.want)
			}
		})
	}
	if FindingExitConditionMet.String() != "exit-condition-met" {
		t.Error("finding word changed")
	}
}
