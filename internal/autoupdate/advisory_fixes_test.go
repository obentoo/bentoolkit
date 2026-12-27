package autoupdate

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/advisory"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// askedFinder answers CVE-1 for every lookup but those of the failing url, and
// records the questions it was asked.
type askedFinder struct {
	mu      sync.Mutex
	asked   map[string][2]string
	failing string
}

func (f *askedFinder) Lookup(_ context.Context, url, current, candidate string) (advisory.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.asked == nil {
		f.asked = map[string][2]string{}
	}
	f.asked[url] = [2]string{current, candidate}
	if url == f.failing {
		return advisory.Answer{}, errors.New("HTTP 503")
	}
	if url == "u/unknown" {
		return advisory.Answer{NoSource: true}, nil
	}
	return advisory.Answer{Fixes: []string{"CVE-1"}, Unfixed: []string{"CVE-2"}}, nil
}

func fixesChecker() *Checker {
	return &Checker{config: &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
		"a/hold":    {URL: "u/hold"},
		"a/young":   {URL: "u/young"},
		"a/queued":  {URL: "u/queued"},
		"a/same":    {URL: "u/same"},
		"a/commit":  {URL: "u/commit", Track: "commit"},
		"a/nourl":   {},
		"a/down":    {URL: "u/down"},
		"a/unknown": {URL: "u/unknown"},
	}}}
}

// TestMarkHeldFixes: only an update nobody queued is asked about, with the
// versions the report shows, and a failed lookup claims nothing.
func TestMarkHeldFixes(t *testing.T) {
	results := []CheckResult{
		{Package: "a/hold", CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true, Hold: true},
		{Package: "a/young", CurrentVersion: "3", UpstreamVersion: "4", HasUpdate: true, HeldBy: "too young"},
		{Package: "a/queued", CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true},
		{Package: "a/same", CurrentVersion: "1", UpstreamVersion: "1", Hold: true},
		{Package: "a/commit", CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true, Hold: true},
		{Package: "a/nourl", CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true, Hold: true},
		{Package: "a/down", CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true, Hold: true},
		{Package: "a/unknown", CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true, Hold: true},
	}
	finder := &askedFinder{failing: "u/down"}
	fixesChecker().MarkHeldFixes(t.Context(), finder, results)

	if want := map[string][2]string{"u/hold": {"1", "2"}, "u/young": {"3", "4"}, "u/down": {"1", "2"}, "u/unknown": {"1", "2"}}; !reflect.DeepEqual(finder.asked, want) {
		t.Errorf("asked %v, want %v", finder.asked, want)
	}
	for _, r := range results {
		var fixes, unfixed []string
		if r.Package == "a/hold" || r.Package == "a/young" {
			fixes, unfixed = []string{"CVE-1"}, []string{"CVE-2"}
		}
		if !reflect.DeepEqual(r.Fixes, fixes) || !reflect.DeepEqual(r.Unfixed, unfixed) || r.NoAdvisorySource != (r.Package == "a/unknown") {
			t.Errorf("%s: Fixes = %v, Unfixed = %v, NoAdvisorySource = %v", r.Package, r.Fixes, r.Unfixed, r.NoAdvisorySource)
		}
	}
}

// TestMarkReviveFixes: a candidate is compared with ::gentoo's version, the one
// its users get. A nil finder (lookup turned off) marks nothing.
func TestMarkReviveFixes(t *testing.T) {
	candidates := []ReviveCandidate{
		{Package: "a/commit", GentooVersion: "1", UpstreamVersion: "2"},
		{Package: "a/hold", GentooVersion: "29.10.1", UpstreamVersion: "29.10.2", Retired: true},
	}
	c := fixesChecker()
	c.MarkReviveFixes(t.Context(), nil, candidates)
	if candidates[1].Fixes != nil {
		t.Fatalf("a nil finder marked %v", candidates[1].Fixes)
	}
	finder := &askedFinder{}
	c.MarkReviveFixes(t.Context(), finder, candidates)
	if got := finder.asked["u/hold"]; got != [2]string{"29.10.1", "29.10.2"} {
		t.Errorf("asked about %v", got)
	}
	if candidates[0].Fixes != nil || !reflect.DeepEqual(candidates[1].Fixes, []string{"CVE-1"}) || !reflect.DeepEqual(candidates[1].Unfixed, []string{"CVE-2"}) {
		t.Errorf("candidates = %+v", candidates)
	}
}
