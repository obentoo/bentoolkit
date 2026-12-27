package autoupdate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/advisory"
	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// advisoryTable answers by record URL and records every question.
type advisoryTable struct {
	ids     map[string][]string
	unfixed map[string][]string
	errs    map[string]error

	mu    sync.Mutex
	asked map[string]string // url -> "current>candidate"
}

func (f *advisoryTable) Lookup(_ context.Context, url, current, candidate string) (advisory.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.asked == nil {
		f.asked = map[string]string{}
	}
	f.asked[url] = current + ">" + candidate
	return advisory.Answer{Fixes: f.ids[url], Unfixed: f.unfixed[url]}, f.errs[url]
}

func plantEbuilds(t *testing.T, overlay, pkg string, versions ...string) {
	t.Helper()
	dir := filepath.Join(overlay, filepath.FromSlash(pkg))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range versions {
		if err := os.WriteFile(filepath.Join(dir, filepath.Base(pkg)+"-"+v+".ebuild"), []byte("EAPI=8\nSLOT=\"0\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRecheckAdvisories(t *testing.T) {
	overlay := t.TempDir()
	plantEbuilds(t, overlay, "a/fix", "1.0", "1.1")
	plantEbuilds(t, overlay, "a/plain", "1.0", "1.1")
	plantEbuilds(t, overlay, "a/down", "1.0", "1.1")
	plantEbuilds(t, overlay, "a/snap", "1.0", "1.1")
	plantEbuilds(t, overlay, "a/hand", "1.0", "1.1")
	plantEbuilds(t, overlay, "a/first", "1.1")
	plantEbuilds(t, overlay, "a/lead", "1.0", "1.1")
	plantEbuilds(t, overlay, "a/mate", "1.0", "1.1")

	entry := func(pkg, line, group string) cooldown.Entry {
		return cooldown.Entry{Package: pkg, Version: "1.1", Line: line, Group: group,
			Since: time.Now(), Origin: cooldown.OriginAutoupdate}
	}
	block := &cooldown.Block{Days: 7, Entries: []cooldown.Entry{
		entry("a/down", "a/down", ""), entry("a/first", "a/first", ""), entry("a/fix", "a/fix", ""),
		entry("a/hand", "", ""), entry("a/lead", "a/lead", "a/lead,a/mate"), entry("a/mate", "a/mate", "a/lead,a/mate"),
		entry("a/plain", "a/plain", ""), entry("a/snap", "a/snap", ""),
	}}
	cfgs := map[string]registry.PackageConfig{
		"a/fix": {URL: "fix"}, "a/plain": {URL: "plain"}, "a/down": {URL: "down"}, "a/hand": {URL: "hand"},
		"a/first": {URL: "first"}, "a/snap": {URL: "snap", Track: "commit"}, "a/lead": {URL: "lead"}, "a/mate": {URL: "mate"},
	}
	finder := &advisoryTable{
		ids: map[string][]string{"fix": {"CVE-2026-1", "GHSA-x"}, "hand": {"CVE-2026-2"}, "first": {"CVE-2026-3"},
			"snap": {"CVE-2026-4"}, "lead": {"CVE-2026-5"}},
		// Affected without a known fix is no evidence that 1.1 is the fix.
		unfixed: map[string][]string{"plain": {"CVE-2026-6"}},
		errs:    map[string]error{"down": errors.New("dial tcp: timeout")},
	}

	lifts := RecheckAdvisories(t.Context(), nil, overlay, block, cfgs, finder)

	want := []cooldown.Lift{
		{Package: "a/fix", Version: "1.1", Reason: "security advisory CVE-2026-1, GHSA-x"},
		{Package: "a/lead", Version: "1.1", Reason: "security advisory CVE-2026-5"},
		{Package: "a/mate", Version: "1.1", Reason: "security advisory CVE-2026-5"},
	}
	if !reflect.DeepEqual(lifts, want) {
		t.Errorf("lifts = %+v\nwant %+v", lifts, want)
	}
	var left []string
	for _, e := range block.Entries {
		left = append(left, e.Package)
	}
	if want := []string{"a/down", "a/first", "a/hand", "a/plain", "a/snap"}; !reflect.DeepEqual(left, want) {
		t.Errorf("still masked = %v, want %v", left, want)
	}
	asked := map[string]string{"fix": "1.0>1.1", "plain": "1.0>1.1", "down": "1.0>1.1", "lead": "1.0>1.1", "mate": "1.0>1.1"}
	if !reflect.DeepEqual(finder.asked, asked) {
		t.Errorf("asked %v, want %v", finder.asked, asked)
	}
}

func TestRecheckAdvisories_ACancelledRunLiftsNothing(t *testing.T) {
	overlay := t.TempDir()
	plantEbuilds(t, overlay, "a/fix", "1.0", "1.1")
	block := &cooldown.Block{Days: 7, Entries: []cooldown.Entry{{Package: "a/fix", Version: "1.1", Line: "a/fix"}}}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	lifts := RecheckAdvisories(ctx, nil, overlay, block, map[string]registry.PackageConfig{"a/fix": {URL: "fix"}},
		&advisoryTable{errs: map[string]error{"fix": context.Canceled}})
	if len(lifts) != 0 || len(block.Entries) != 1 {
		t.Errorf("lifts = %v, entries = %v; want the mask kept", lifts, block.Entries)
	}
	if got := RecheckAdvisories(t.Context(), nil, overlay, block, nil, nil); got != nil {
		t.Errorf("no finder lifted %v", got)
	}
}

// patchedIn is a finder that knows the version each advisory was fixed in: an
// upgrade fixes the ones patched after current and up to candidate.
type patchedIn struct {
	fixes map[string]string // id -> version
	mu    sync.Mutex
	asked []string
}

func (f *patchedIn) Lookup(_ context.Context, _, current, candidate string) (advisory.Answer, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, current+">"+candidate)
	var a advisory.Answer
	for id, v := range f.fixes {
		if ebuild.CompareVersions(v, current) > 0 && ebuild.CompareVersions(v, candidate) <= 0 {
			a.Fixes = append(a.Fixes, id)
		}
	}
	return a, nil
}

// The oldest masked version that carries the fix is released, and a newer one
// keeps waiting unless it fixes something of its own. A version that waits
// although a newer one has the fix is released as superseded.
func TestRecheckAdvisories_ReleasesNoMoreThanTheFixNeeds(t *testing.T) {
	const why = "security advisory CVE-2026-1"
	for name, tc := range map[string]struct {
		fixes map[string]string
		tree  []string
		want  map[string]string // version -> reason
		asked []string
	}{
		"the maturing one has it": {map[string]string{"CVE-2026-1": "1.1"}, []string{"1.0", "1.1", "1.2"}, map[string]string{"1.1": why}, []string{"1.0>1.1", "1.1>1.2"}},
		"only the latest has it":  {map[string]string{"CVE-2026-1": "1.2"}, []string{"1.0", "1.1", "1.2"}, map[string]string{"1.1": "superseded", "1.2": why}, []string{"1.0>1.1", "1.0>1.2"}},
		"each has its own": {map[string]string{"CVE-2026-1": "1.1", "CVE-2026-2": "1.2"}, []string{"1.0", "1.1", "1.2"},
			map[string]string{"1.1": why, "1.2": "security advisory CVE-2026-2"}, []string{"1.0>1.1", "1.1>1.2"}},
		"users are past the maturing one": {map[string]string{"CVE-2026-1": "1.1"}, []string{"1.0", "1.1", "1.1-r1", "1.2"}, map[string]string{}, []string{"1.1-r1>1.2"}},
	} {
		t.Run(name, func(t *testing.T) {
			overlay := t.TempDir()
			const group = "a/lead,a/mate"
			block := &cooldown.Block{Days: 7}
			cfgs := map[string]registry.PackageConfig{"a/solo": {URL: "solo"}, "a/lead": {URL: "lead"}, "a/mate": {}}
			for _, pkg := range []string{"a/solo", "a/lead", "a/mate"} {
				plantEbuilds(t, overlay, pkg, tc.tree...)
				for i, v := range []string{"1.1", "1.2"} {
					e := cooldown.Entry{Package: pkg, Version: v, Line: pkg, Since: cooldownNow.AddDate(0, 0, 4*i-5)}
					if pkg != "a/solo" {
						e.Group = group
					}
					block.Add(e)
				}
			}
			finder := &patchedIn{fixes: tc.fixes}
			got := map[string]map[string]string{"a/solo": {}, "a/lead": {}, "a/mate": {}}
			for _, l := range RecheckAdvisories(t.Context(), nil, overlay, block, cfgs, finder) {
				got[l.Package][l.Version] = l.Reason
			}
			for pkg, lifts := range got {
				if !reflect.DeepEqual(lifts, tc.want) {
					t.Errorf("%s: lifted %v, want %v", pkg, lifts, tc.want)
				}
			}
			if left := len(block.Entries); left != 6-3*len(tc.want) {
				t.Errorf("%d entries left: %+v", left, block.Entries)
			}
			slices.Sort(finder.asked)
			if asked := slices.Compact(finder.asked); !reflect.DeepEqual(asked, tc.asked) {
				t.Errorf("asked %v, want %v", asked, tc.asked)
			}
		})
	}
}
