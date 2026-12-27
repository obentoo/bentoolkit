package autoupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

const twoEntriesPkg = "app-misc/cooldown-fast"

// lineEntry is one masked version of line as the block writes it, masked days
// before cooldownNow.
func lineEntry(pkg, line, version string, days int) string {
	since := cooldownNow.AddDate(0, 0, -days).Format(time.RFC3339)
	return "# cooldown since=" + since + " origin=autoupdate line=" + line + "\n=" + pkg + "-" + version + "\n"
}

// treeOf returns the versions of candidates pkg has an ebuild for.
func (f *cooldownFixture) treeOf(pkg string, candidates ...string) string {
	var have []string
	for _, v := range candidates {
		if f.ebuildExists(pkg, v) {
			have = append(have, v)
		}
	}
	return strings.Join(have, " ")
}

// masked returns pkg's masked versions, in block order.
func (f *cooldownFixture) masked(t *testing.T, pkg string) string {
	t.Helper()
	var vers []string
	for _, e := range f.block(t).Entries {
		if e.Package == pkg {
			vers = append(vers, e.Version)
		}
	}
	return strings.Join(vers, " ")
}

// A fast upstream, day by day, through what every --apply runs: the sweep, then
// the bump. The oldest masked version stays in the tree and in both files until
// its days are over, each newer bump replaces only the latest, and --clean
// prunes the installable version only once a newer one was released.
func TestCooldownApply_AFastLineMaturesOneVersionWhileTheLatestMoves(t *testing.T) {
	const pkg = twoEntriesPkg
	now := cooldownNow
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.1"}}, nil,
		map[string]registry.PackageConfig{pkg: {Version: "1.0"}}, cooldownEmptyBlock,
		WithApplierClean(true), WithApplierNowFunc(func() time.Time { return now }))
	all := []string{"1.0", "1.1", "1.2", "1.3", "1.4", "1.5"}

	for _, step := range []struct {
		day                    int
		bump                   string
		lifted, masked, inTree string
	}{
		{0, "1.1", "", "1.1", "1.0 1.1"},
		{3, "1.2", "", "1.1 1.2", "1.0 1.1 1.2"},
		{5, "1.3", "", "1.1 1.3", "1.0 1.1 1.3"},
		{6, "1.4", "", "1.1 1.4", "1.0 1.1 1.4"},
		{7, "1.5", "1.1", "1.4 1.5", "1.1 1.4 1.5"},
		{13, "", "1.4", "1.5", "1.1 1.4 1.5"},
	} {
		now = cooldownNow.AddDate(0, 0, step.day)
		block := f.block(t)
		lifts, _ := cooldown.Sweep(block, now, nil, f.ebuildExists)
		if err := block.Save(f.overlay); err != nil {
			t.Fatal(err)
		}
		var lifted []string
		for _, l := range lifts {
			lifted = append(lifted, l.Version)
		}
		if got := strings.Join(lifted, " "); got != step.lifted {
			t.Errorf("day %d: lifted %q, want %q", step.day, got, step.lifted)
		}
		if step.bump != "" {
			f.a.cooldown = &cooldownState{} // the next run reads the block again
			if err := f.pending.Add(PendingUpdate{Package: pkg, NewVersion: step.bump, Status: StatusPending}); err != nil {
				t.Fatal(err)
			}
			if r := applyOne(t, f, pkg); !r.Success {
				t.Fatalf("day %d: the apply of %s failed: %v", step.day, step.bump, r.Error)
			}
			f.a.configs[pkg] = registry.PackageConfig{Version: step.bump}
		}
		if got := f.masked(t, pkg); got != step.masked {
			t.Errorf("day %d: masked %q, want %q", step.day, got, step.masked)
		}
		if got := f.treeOf(pkg, all...); got != step.inTree {
			t.Errorf("day %d: the tree holds %q, want %q", step.day, got, step.inTree)
		}
		var want []string
		for _, v := range strings.Fields(step.masked) {
			want = append(want, "="+pkg+"-"+v)
		}
		if got := strings.Join(f.unmaskList(t), " "); got != strings.Join(want, " ") {
			t.Errorf("day %d: cooldown.unmask lists %q, want %q", step.day, got, strings.Join(want, " "))
		}
	}
}

// Removing the replaced version drops its md5-cache entry and nobody else's.
func TestCooldownApply_TheMaturingVersionKeepsItsMetadata(t *testing.T) {
	const pkg = twoEntriesPkg
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}}, nil,
		blockWith(lineEntry(pkg, pkg, "1.1", 5), lineEntry(pkg, pkg, "1.2", 2)))
	cache := filepath.Join(f.overlay, "metadata", "md5-cache", "app-misc")
	if err := os.MkdirAll(cache, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, v := range []string{"1.0", "1.1", "1.2"} {
		if err := os.WriteFile(filepath.Join(cache, "cooldown-fast-"+v), []byte("EAPI=8\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	r := applyOne(t, f, pkg)
	if !r.Success || strings.Join(r.CooldownRetired, " ") != "1.2" {
		t.Fatalf("success=%v retired=%v err=%v, want only 1.2 retired", r.Success, r.CooldownRetired, r.Error)
	}
	for v, want := range map[string]bool{"1.0": true, "1.1": true, "1.2": false} {
		if _, err := os.Stat(filepath.Join(cache, "cooldown-fast-"+v)); (err == nil) != want {
			t.Errorf("md5-cache entry of %s: present=%v, want %v", v, err == nil, want)
		}
	}
}

// A bump that is not published leaves the line exactly as it was.
func TestCooldownApply_AFailedBumpKeepsBothMaskedVersions(t *testing.T) {
	const pkg = twoEntriesPkg
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}}, nil,
		blockWith(lineEntry(pkg, pkg, "1.1", 5), lineEntry(pkg, pkg, "1.2", 2)))
	before := f.mask(t)
	dir := filepath.Join(f.overlay, filepath.FromSlash(pkg))
	if err := os.MkdirAll(filepath.Join(dir, "cooldown-fast-1.3.ebuild", "squatter"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := applyOne(t, f, pkg); r.Success {
		t.Fatal("the bump was published over a directory squatting on its ebuild")
	}
	if err := os.RemoveAll(filepath.Join(dir, "cooldown-fast-1.3.ebuild")); err != nil {
		t.Fatal(err)
	}
	if got := f.treeOf(pkg, "1.0", "1.1", "1.2", "1.3"); got != "1.0 1.1 1.2" {
		t.Errorf("the tree holds %q, want it unchanged", got)
	}
	// The squatter keeps the withdrawn entry; what the line held must survive.
	if got := f.masked(t, pkg); !strings.HasPrefix(got, "1.1 1.2") {
		t.Errorf("masked %q, want 1.1 and 1.2 still there\nbefore:\n%s", got, before)
	}
}

// Lines of one package mature apart: a bump of the :26 line replaces only that
// line's latest version.
func TestCooldownApply_EachSlotLineHoldsItsOwnTwoVersions(t *testing.T) {
	const pkg = "net-libs/cooldown-node"
	f := newCooldownFixture(t, []cooldownBump{{pkg, "26.2", "26.3"}},
		map[string][]string{pkg: {"24.0", "24.1", "24.2", "26.0", "26.1"}}, nil,
		blockWith(lineEntry(pkg, pkg+":24", "24.1", 5), lineEntry(pkg, pkg+":24", "24.2", 1),
			lineEntry(pkg, pkg+":26", "26.1", 6), lineEntry(pkg, pkg+":26", "26.2", 3)))
	for _, v := range []string{"24.0", "24.1", "24.2", "26.0", "26.1", "26.2"} {
		createTestEbuildFileWithContent(t, f.overlay, pkg, v,
			"EAPI=8\nDESCRIPTION=\"x\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\""+v[:2]+"\"\nKEYWORDS=\"~amd64\"\n")
	}
	if err := f.pending.Add(PendingUpdate{Package: pkg + ":26", CurrentVersion: "26.2", NewVersion: "26.3", Status: StatusPending}); err != nil {
		t.Fatal(err)
	}
	if r := applyOne(t, f, pkg+":26"); !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if got := f.masked(t, pkg); got != "24.1 24.2 26.1 26.3" {
		t.Errorf("masked %q, want 24.1 24.2 26.1 26.3", got)
	}
	if got := f.treeOf(pkg, "24.0", "24.1", "24.2", "26.0", "26.1", "26.2", "26.3"); got != "24.0 24.1 24.2 26.0 26.1 26.3" {
		t.Errorf("the tree holds %q, want only 26.2 gone", got)
	}
}

// A version promoted unmasked is what users install, so the older masked
// versions of its line go with it, ebuild and entry. An ebuild without KEYWORDS
// is not installable and replaces nothing.
func TestCooldownApply_AnUnmaskedReleaseRetiresTheOlderMaskedVersions(t *testing.T) {
	const pkg = twoEntriesPkg
	advised := &advisoryTable{ids: map[string][]string{"https://example.invalid/fast": {"CVE-2026-1"}}}
	for name, tc := range map[string]struct {
		opts           []ApplierOption
		unkeyworded    bool
		masked, inTree string
	}{
		"urgent":            {opts: []ApplierOption{WithApplierUrgent([]string{pkg})}, inTree: "1.0 1.3"},
		"security advisory": {opts: []ApplierOption{WithApplierAdvisories(advised)}, inTree: "1.0 1.3"},
		"unkeyworded":       {unkeyworded: true, masked: "1.1 1.2", inTree: "1.0 1.1 1.2 1.3"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}},
				map[string]registry.PackageConfig{pkg: {URL: "https://example.invalid/fast"}},
				blockWith(lineEntry(pkg, pkg, "1.1", 5), lineEntry(pkg, pkg, "1.2", 2)), tc.opts...)
			if tc.unkeyworded {
				createTestEbuildFileWithContent(t, f.overlay, pkg, "1.2", "EAPI=8\nDESCRIPTION=\"x\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\n")
			}
			r := applyOne(t, f, pkg)
			if !r.Success || r.CooldownSkipped == "" {
				t.Fatalf("success=%v skipped=%q err=%v, want an unmasked promotion", r.Success, r.CooldownSkipped, r.Error)
			}
			if got := f.masked(t, pkg); got != tc.masked {
				t.Errorf("masked %q, want %q", got, tc.masked)
			}
			if got := f.treeOf(pkg, "1.0", "1.1", "1.2", "1.3"); got != tc.inTree {
				t.Errorf("the tree holds %q, want %q", got, tc.inTree)
			}
		})
	}
}

// --urgent on one line leaves the other line of the package waiting.
func TestCooldownApply_AnUrgentReleaseStaysInItsLine(t *testing.T) {
	const pkg = twoEntriesPkg
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}}, nil,
		blockWith(lineEntry(pkg, pkg+"@lts", "1.1", 5), lineEntry(pkg, pkg, "1.2", 2)), WithApplierUrgent([]string{pkg}))
	if r := applyOne(t, f, pkg); !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if got := f.masked(t, pkg); got != "1.1" {
		t.Errorf("masked %q, want the other line's 1.1 alone", got)
	}
	if got := f.treeOf(pkg, "1.0", "1.1", "1.2", "1.3"); got != "1.0 1.1 1.3" {
		t.Errorf("the tree holds %q, want 1.2 alone gone", got)
	}
}

// A graduation moves the installable snapshot below the maturing one, which
// keeps maturing; one that passes it leaves nothing to wait for, so the
// maturing version goes with the candidate's apply.
func TestCooldownApply_AGraduationAndTheMaturingSnapshot(t *testing.T) {
	for name, tc := range map[string]struct{ maturing, masked string }{
		"below the maturing version": {"1.0_p20261103", "1.0_p20261103 1.0_p20261107"},
		"past the maturing version":  {"1.0_p20261025", "1.0_p20261107"},
	} {
		t.Run(name, func(t *testing.T) {
			f, pkg := graduationFixture(t, true)
			body, err := os.ReadFile(filepath.Join(f.overlay, "media-libs", "cooldown-snap", "cooldown-snap-1.0_p20261020.ebuild"))
			if err != nil {
				t.Fatal(err)
			}
			createTestEbuildFileWithContent(t, f.overlay, pkg, tc.maturing, string(body))
			mask := blockWith(lineEntry(pkg, pkg, tc.maturing, 4), lineEntry(pkg, pkg, "1.0_p20261106", 1))
			if err := os.WriteFile(filepath.Join(f.overlay, "profiles", "package.mask"), []byte(mask), 0o644); err != nil {
				t.Fatal(err)
			}
			f.a.cooldown = &cooldownState{}
			checkBoth(t, f, pkg)
			r := applyOne(t, f, pkg)
			if !r.Success || r.Graduated == nil || !r.Graduated.Success {
				t.Fatalf("success=%v graduated=%+v err=%v, want both published", r.Success, r.Graduated, r.Error)
			}
			if got := f.masked(t, pkg); got != tc.masked {
				t.Errorf("masked %q, want %q", got, tc.masked)
			}
			want := "1.0_p20261020 1.0_p20261031 " + tc.masked
			if got := f.treeOf(pkg, "1.0_p20261020", "1.0_p20261025", "1.0_p20261031", "1.0_p20261103", "1.0_p20261106", "1.0_p20261107"); got != want {
				t.Errorf("the tree holds %q, want %q", got, want)
			}
		})
	}
}

// Coupled bumps masked in one run carry one time, whatever order they were
// masked in: that is what says which version of a partner matures with which.
// Here the partner masked first has no older masked version; without a shared
// time it would be read as the companion of the lead's maturing one.
func TestCooldownApply_CoupledBumpsOfOneRunShareTheirTime(t *testing.T) {
	const lead, mate = "dev-lang/cd-lead", "dev-lang/cd-mate"
	const group = lead + "," + mate
	clock := cooldownNow
	old := "# cooldown since=" + cooldownNow.AddDate(0, 0, -4).Format(time.RFC3339) + " origin=autoupdate group=" + group + " line=" + lead + "\n=" + lead + "-1.1\n"
	f := newCooldownFixture(t, []cooldownBump{{lead, "1.1", "1.2"}, {mate, "1.0", "1.2"}},
		map[string][]string{lead: {"1.0"}},
		map[string]registry.PackageConfig{lead: {CooldownWith: []string{mate}}, mate: {CooldownWith: []string{lead}}},
		blockWith(old))
	for _, pkg := range []string{mate, lead} { // the mate is masked first
		var res ApplyResult
		if err := f.a.cooldownMask(t.Context(), pkg, "1.1", "1.2", "", &res); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(5 * time.Second)
		f.a.nowFn = func() time.Time { return clock }
	}
	b := f.block(t)
	l, _ := entryFor(b, lead, "1.2")
	m, _ := entryFor(b, mate, "1.2")
	if !l.Since.Equal(m.Since) || l.Since.Before(cooldownNow) {
		t.Fatalf("since: %s for the lead, %s for the mate; want one time, never earlier than the masking", l.Since, m.Since)
	}
	lifts, _ := cooldown.Sweep(b, cooldownNow.AddDate(0, 0, 3), nil, f.anyEbuild)
	if len(lifts) != 1 || lifts[0].Atom() != "="+lead+"-1.1" {
		t.Errorf("lifted %v at the maturing version's 7 days, want =%s-1.1 alone", lifts, lead)
	}
}

func (f *cooldownFixture) anyEbuild(string, string) bool { return true }
