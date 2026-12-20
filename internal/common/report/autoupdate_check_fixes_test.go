package report

import "testing"

// TestWithFixesLine: an update nobody queued names the advisories it fixes
// under its reason, and a package without any gains no line.
func TestWithFixesLine(t *testing.T) {
	ids := []string{"CVE-2026-1", "GHSA-x"}
	for name, tc := range map[string]struct {
		detail string
		fixes  []string
		want   string
	}{
		"none":          {"on hold", nil, "on hold"},
		"after a cause": {"on hold", ids, "on hold\nsecurity: fixes CVE-2026-1, GHSA-x"},
		"alone":         {"", ids, "security: fixes CVE-2026-1, GHSA-x"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := withFixesLine(tc.detail, tc.fixes, SectionOptions{}); got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}
