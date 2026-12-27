package report

import "testing"

// TestWithAdvisoryLines: an update nobody queued names the advisories it fixes,
// those without a known fix and a lookup that had nobody to ask, under its
// reason. A package with none of them gains no line.
func TestWithAdvisoryLines(t *testing.T) {
	ids := []string{"CVE-2026-1", "GHSA-x"}
	for name, tc := range map[string]struct {
		detail  string
		scanned PackageResult
		want    string
	}{
		"none":          {"on hold", PackageResult{}, "on hold"},
		"after a cause": {"on hold", PackageResult{Fixes: ids}, "on hold\nsecurity: fixes CVE-2026-1, GHSA-x"},
		"alone":         {"", PackageResult{Fixes: ids}, "security: fixes CVE-2026-1, GHSA-x"},
		"unfixed": {"on hold", PackageResult{CurrentVersion: "1.2", Fixes: ids[:1], Unfixed: ids[1:]},
			"on hold\nsecurity: fixes CVE-2026-1\nsecurity: 1.2 is listed as affected, no fix known: GHSA-x"},
		"no source": {"on hold", PackageResult{NoAdvisorySource: true}, "on hold\nsecurity: no advisory source"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := withAdvisoryLines(tc.detail, tc.scanned, SectionOptions{}); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
