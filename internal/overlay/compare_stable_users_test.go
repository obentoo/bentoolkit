package overlay

import (
	"testing"

	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// A copy the registry keeps for users of stable keywords is not behind while
// ::gentoo's newer version is ~arch only. dev-libs/libical 3.0.20-r3, a security
// backport next to ::gentoo's ~arch 4.0.9, was reported as a rebase owed.
func TestCompareKeepsACopyForStableUsers(t *testing.T) {
	const (
		atom     = "dev-libs/libical"
		declared = "CVE backport. Kept for users of stable keywords: ::gentoo's 4.0.9 is ~arch only."
	)
	body := func(target, keywords string) string {
		return "EAPI=8\nPYTHON_COMPAT=( python3_{11.." + target + "} )\nSLOT=\"0/3\"\nKEYWORDS=\"" + keywords + "\"\n"
	}
	for name, tc := range map[string]struct {
		gentooKeywords, gentooTarget string
		div                          Divergence
		want                         Verdict
		kept, exitMet                int
	}{
		"newer version is testing": {
			"~amd64", "15", Divergence{Patched: true, Entry: atom, Reason: declared}, VerdictKeep, 1, 0,
		},
		"not declared": {
			"~amd64", "15", Divergence{Patched: true, Entry: atom, Reason: "CVE backport."}, VerdictNeedsRebase, 0, 0,
		},
		"declared by a sibling line": {
			"~amd64", "15", Divergence{Patched: true, Entry: atom + "@old", Reason: declared,
				LineClaims: map[string]LineClaim{"3.0.20-r3": {Entry: atom}}}, VerdictNeedsRebase, 0, 0,
		},
		"newer version was stabilised": {
			"amd64", "15", Divergence{Patched: true, Entry: atom, Reason: declared}, VerdictNeedsRebase, 0, 1,
		},
		"an exit condition only ~arch meets": {
			"~amd64", "15", Divergence{Patched: true, Entry: atom, Reason: declared + " Remove the copy once ::gentoo ships >=4.0."}, VerdictKeep, 1, 0,
		},
		// Portage picks 4.0.9 for ~arch users, whose python3_15 it lacks.
		"overtaken mirror": {
			"~amd64", "14", Divergence{Patched: true, Entry: atom, Reason: declared}, VerdictNeedsRebase, 1, 0,
		},
	} {
		t.Run(name, func(t *testing.T) {
			overlay, gentoo := t.TempDir(), t.TempDir()
			writeVerifyEbuild(t, overlay, "dev-libs", "libical", "3.0.20-r3", body("15", "amd64"))
			writeVerifyEbuild(t, gentoo, "dev-libs", "libical", "3.0.20-r2", body("14", "amd64"))
			writeVerifyEbuild(t, gentoo, "dev-libs", "libical", "4.0.9", body(tc.gentooTarget, tc.gentooKeywords))
			prov := &localRootedFakeProvider{root: gentoo, versions: map[string][]string{atom: {"3.0.20-r2", "4.0.9"}}}
			pkg := repo.PackageInfo{Category: "dev-libs", Package: "libical", LatestVersion: "3.0.20-r3"}

			got, findings := verifyRun(t, overlay, prov, pkg, map[string]Divergence{atom: tc.div})
			if got.Status != StatusOutdated || got.Verdict != tc.want {
				t.Errorf("status %v, verdict %v; want outdated, %v", got.Status, got.Verdict, tc.want)
			}
			count := map[FindingKind]int{}
			for _, f := range findings {
				count[f.Kind]++
			}
			if count[FindingKeptForStable] != tc.kept || count[FindingExitConditionMet] != tc.exitMet {
				t.Errorf("%d kept-for-stable and %d exit-condition findings, want %d and %d",
					count[FindingKeptForStable], count[FindingExitConditionMet], tc.kept, tc.exitMet)
			}
		})
	}
	if FindingKeptForStable.String() != "kept-for-stable" {
		t.Error("finding word changed")
	}
}
