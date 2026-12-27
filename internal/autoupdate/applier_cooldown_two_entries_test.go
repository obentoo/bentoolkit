package autoupdate

import (
	"os"
	"path/filepath"
	"slices"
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
// keeps maturing; one that passes it leaves nothing to wait for, so that version
// goes with the candidate's apply and the next one matures in its place.
func TestCooldownApply_AGraduationAndTheMaturingSnapshot(t *testing.T) {
	for name, tc := range map[string]struct{ maturing, masked string }{
		"below the maturing version": {"1.0_p20261103", "1.0_p20261103 1.0_p20261107"},
		"past the maturing version":  {"1.0_p20261025", "1.0_p20261106 1.0_p20261107"},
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
// masked in: that is what pairs partners whose version numbers differ. The
// lead's older version was masked while its partner had none, so it waits for the
// first pair instead of leaving alone.
func TestCooldownApply_CoupledBumpsOfOneRunShareTheirTime(t *testing.T) {
	const lead, mate = "dev-lang/cd-lead", "dev-lang/cd-mate"
	const group = lead + "," + mate
	clock := cooldownNow
	old := "# cooldown since=" + cooldownNow.AddDate(0, 0, -4).Format(time.RFC3339) + " origin=autoupdate group=" + group + " line=" + lead + "\n=" + lead + "-1.1\n"
	f := newCooldownFixture(t, []cooldownBump{{lead, "1.1", "1.2"}, {mate, "7.0", "7.2"}},
		map[string][]string{lead: {"1.0"}},
		map[string]registry.PackageConfig{lead: {CooldownWith: []string{mate}}, mate: {CooldownWith: []string{lead}}},
		blockWith(old))
	for _, bump := range []cooldownBump{{mate, "7.0", "7.2"}, {lead, "1.1", "1.2"}} { // the mate is masked first
		var res ApplyResult
		if err := f.a.cooldownMask(t.Context(), bump.pkg, bump.from, bump.to, "", &res); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(5 * time.Second)
		f.a.nowFn = func() time.Time { return clock }
	}
	b := f.block(t)
	l, _ := entryFor(b, lead, "1.2")
	m, _ := entryFor(b, mate, "7.2")
	if !l.Since.Equal(m.Since) || l.Since.Before(cooldownNow) {
		t.Fatalf("since: %s for the lead, %s for the mate; want one time, never earlier than the masking", l.Since, m.Since)
	}
	if lifts, _ := cooldown.Sweep(b, cooldownNow.AddDate(0, 0, 3), nil, f.anyEbuild); len(lifts) != 0 {
		t.Errorf("lifted %v at the lead's 7 days, want nothing before its partner is due", lifts)
	}
	if lifts, _ := cooldown.Sweep(b, l.Since.AddDate(0, 0, 7), nil, f.anyEbuild); len(lifts) != 3 {
		t.Errorf("lifted %v at the pair's 7 days, want all three", lifts)
	}
}

func (f *cooldownFixture) anyEbuild(string, string) bool { return true }

// nextBump queues version and applies it as the next run of autoupdate would:
// the block is read again and the registry pins the last version applied.
func (f *cooldownFixture) nextBump(t *testing.T, pkg, version string, opts ...ApplierOption) *ApplyResult {
	t.Helper()
	f.a.cooldown, f.a.urgent = &cooldownState{}, nil
	for _, opt := range opts {
		opt(f.a)
	}
	if err := f.pending.Add(PendingUpdate{Package: pkg, NewVersion: version, Status: StatusPending}); err != nil {
		t.Fatal(err)
	}
	r := applyOne(t, f, pkg)
	if !r.Success {
		t.Fatalf("the apply of %s-%s failed: %v", pkg, version, r.Error)
	}
	cfg := f.a.configs[pkg]
	cfg.Version = version
	f.a.configs[pkg] = cfg
	return r
}

// --clean never takes away the version users have installed: 1.2 was committed
// by hand without a mask while 1.1 matured. The maturing version below it waits
// for nobody and goes. A version masked by hand is not what users have.
func TestCooldownClean_KeepsTheVersionUsersHaveAboveTheMaturingOne(t *testing.T) {
	const pkg = twoEntriesPkg
	for name, tc := range map[string]struct{ handMask, masked, inTree string }{
		"installable":    {"", "1.3", "1.2 1.3"},
		"masked by hand": {"=" + pkg + "-1.2\n\n", "1.1 1.3", "1.0 1.1 1.3"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}},
				map[string]registry.PackageConfig{pkg: {Version: "1.1"}},
				tc.handMask+blockWith(lineEntry(pkg, pkg, "1.1", 3)), WithApplierClean(true))
			if held := f.held(t, pkg); tc.handMask == "" && !slices.Contains(held, "1.2") {
				t.Errorf("held %v before the bump, want 1.2 in it", held)
			}
			f.nextBump(t, pkg, "1.3")
			if got := f.masked(t, pkg); got != tc.masked {
				t.Errorf("masked %q, want %q", got, tc.masked)
			}
			if got := f.treeOf(pkg, "1.0", "1.1", "1.2", "1.3"); got != tc.inTree {
				t.Errorf("the tree holds %q, want %q", got, tc.inTree)
			}
		})
	}
}

// held is what a standalone --clean keeps of pkg because of the cooldown.
func (f *cooldownFixture) held(t *testing.T, pkg string) []string {
	t.Helper()
	return heldVersions(f.a.logger(), f.overlay, f.block(t), f.a.configs)[pkg]
}

// An ebuild without KEYWORDS is not what users have either: the maturing
// version below it goes on waiting and the installable one below both stays.
func TestCooldownClean_AnUnkeywordedEbuildIsNotWhatUsersHave(t *testing.T) {
	const pkg = twoEntriesPkg
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}},
		map[string]registry.PackageConfig{pkg: {Version: "1.2"}}, blockWith(lineEntry(pkg, pkg, "1.1", 3)))
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.2", "EAPI=8\nDESCRIPTION=\"x\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\n")
	var res ApplyResult
	if err := f.a.cooldownMask(t.Context(), pkg, "1.2", "1.3", "", &res); err != nil {
		t.Fatal(err)
	}
	if len(res.CooldownSuperseded) != 0 {
		t.Errorf("superseded %v by a version nobody can install", res.CooldownSuperseded)
	}
	if held := f.held(t, pkg); strings.Join(held, " ") != "1.0 1.1 1.3" {
		t.Errorf("held %v, want 1.0, which users install, and both masked versions", held)
	}
}

// A graduation passes the maturing snapshot, and the candidate of that run is
// not published. The graduated snapshot is what users have from then on: a
// standalone sweep and the next --apply --clean both keep it, and that apply
// retires the snapshot it passed while the newer one goes on maturing.
func TestCooldownClean_KeepsAGraduatedSnapshotWhoseCandidateFailed(t *testing.T) {
	f, pkg := graduationFixture(t, true)
	dir := filepath.Join(f.overlay, "media-libs", "cooldown-snap")
	body, err := os.ReadFile(filepath.Join(dir, "cooldown-snap-1.0_p20261020.ebuild"))
	if err != nil {
		t.Fatal(err)
	}
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261025", string(body))
	mask := blockWith(lineEntry(pkg, pkg, "1.0_p20261025", 4), lineEntry(pkg, pkg, "1.0_p20261106", 1))
	if err := os.WriteFile(filepath.Join(f.overlay, "profiles", "package.mask"), []byte(mask), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg := f.a.configs[pkg]
	cfg.Version = "1.0_p20261106"
	f.a.configs[pkg] = cfg
	f.a.cooldown = &cooldownState{}
	checkBoth(t, f, pkg)
	squatter := filepath.Join(dir, "cooldown-snap-1.0_p20261107.ebuild")
	if err := os.MkdirAll(filepath.Join(squatter, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if r := applyOne(t, f, pkg); r.Success || r.Graduated == nil || !r.Graduated.Success {
		t.Fatalf("success=%v graduated=%+v, want only the graduation published", r.Success, r.Graduated)
	}
	if err := os.RemoveAll(squatter); err != nil {
		t.Fatal(err)
	}
	// The squatter kept the failed candidate's entry; the sweep of the next run
	// drops it as stale.
	block := f.block(t)
	cooldown.Sweep(block, cooldownNow, nil, f.ebuildExists)
	if err := block.Save(f.overlay); err != nil {
		t.Fatal(err)
	}
	batch, err := PlanOverlaySweep(nil, f.overlay, f.a.configs, "")
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(planFor(t, batch, pkg).Remove, " "); got != "1.0_p20261020" {
		t.Errorf("a standalone sweep would remove %q, want 1.0_p20261020 alone", got)
	}

	f.a.validateUnproven, f.a.clean = true, true
	r := f.nextBump(t, pkg, "1.0_p20261107")
	if got := strings.Join(r.CooldownRetired, " "); got != "1.0_p20261025" {
		t.Errorf("retired %q, want 1.0_p20261025", got)
	}
	if got := f.masked(t, pkg); got != "1.0_p20261106 1.0_p20261107" {
		t.Errorf("masked %q", got)
	}
	if got := f.treeOf(pkg, "1.0_p20261020", "1.0_p20261025", "1.0_p20261031", "1.0_p20261106", "1.0_p20261107"); got != "1.0_p20261031 1.0_p20261106 1.0_p20261107" {
		t.Errorf("the tree holds %q, want the graduated snapshot and both masked ones", got)
	}
}

// One member was masked alone before the pair. The matching pair is what stays
// in the tree and matures, so no partner's ebuild goes missing.
func TestCooldownApply_ACoupledPairKeepsTheVersionsThatMatch(t *testing.T) {
	const mesa, clc = "media-libs/cd-mesa", "dev-util/cd-clc"
	const group = clc + "," + mesa
	coupled := func(pkg, version string, days int) string {
		return strings.Replace(lineEntry(pkg, pkg, version, days), " line=", " group="+group+" line=", 1)
	}
	f := newCooldownFixture(t, []cooldownBump{{clc, "1.2", "1.3"}, {mesa, "1.2", "1.3"}},
		map[string][]string{clc: {"1.0", "1.1"}, mesa: {"1.0"}},
		map[string]registry.PackageConfig{clc: {Version: "1.2", CooldownWith: []string{mesa}}, mesa: {Version: "1.2", CooldownWith: []string{clc}}},
		blockWith(coupled(clc, "1.1", 5), coupled(clc, "1.2", 2), coupled(mesa, "1.2", 2)), WithApplierClean(true))
	results, _ := f.a.ApplyAll(t.Context(), f.pending.List(), 1)
	if len(results) != 2 {
		t.Fatalf("%d results, want both members", len(results))
	}
	for _, r := range results {
		if !r.Success {
			t.Fatalf("%s failed: %v", r.Package, r.Error)
		}
	}
	for _, pkg := range []string{clc, mesa} {
		if got := f.masked(t, pkg); got != "1.2 1.3" {
			t.Errorf("%s: masked %q, want 1.2 1.3", pkg, got)
		}
		if got := f.treeOf(pkg, "1.0", "1.1", "1.2", "1.3"); got != "1.0 1.2 1.3" {
			t.Errorf("%s: the tree holds %q, want 1.0 1.2 1.3", pkg, got)
		}
	}
	lifts, _ := cooldown.Sweep(f.block(t), cooldownNow.AddDate(0, 0, 5), nil, f.ebuildExists)
	if len(lifts) != 2 || lifts[0].Atom() != "="+clc+"-1.2" || lifts[1].Atom() != "="+mesa+"-1.2" {
		t.Errorf("lifted %v, want both 1.2", lifts)
	}
}

// An entry that names no line (a `cooldown add`, or one older than the line=
// key) is no leftover either: an unmasked release of its line removes it, and
// the next bump keeps that release for the users. One of another slot stays.
func TestCooldownApply_AnUnmaskedReleaseRetiresEntriesWithoutALine(t *testing.T) {
	const pkg = twoEntriesPkg
	for name, tc := range map[string]struct {
		origin, slot   string // of 1.1, the entry without a line
		keys           []string
		masked, inTree string // after the release of 1.3
	}{
		"added by hand":         {"manual", "0", []string{pkg}, "", "1.0 1.3"},
		"older than line=":      {"autoupdate", "0", []string{pkg}, "", "1.0 1.3"},
		"of another slot":       {"manual", "9", []string{pkg + ":0", pkg + ":9"}, "1.1", "1.0 1.1 1.3"},
		"of no record's line":   {"manual", "9", []string{pkg + ":0"}, "1.1", "1.0 1.1 1.3"},
		"of more than one line": {"manual", "0", []string{pkg + ":0", pkg + "@any"}, "1.1", "1.0 1.1 1.3"},
	} {
		t.Run(name, func(t *testing.T) {
			cfgs := map[string]registry.PackageConfig{}
			for _, k := range tc.keys {
				cfgs[k] = registry.PackageConfig{Version: "1.2"}
			}
			noLine := strings.Replace(lineEntry(pkg, pkg, "1.1", 3), "origin=autoupdate line="+pkg, "origin="+tc.origin, 1)
			f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.3"}}, map[string][]string{pkg: {"1.1"}}, cfgs, blockWith(noLine))
			createTestEbuildFileWithContent(t, f.overlay, pkg, "1.1",
				"EAPI=8\nDESCRIPTION=\"x\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\""+tc.slot+"\"\nKEYWORDS=\"~amd64\"\n")
			key := tc.keys[0]
			f.nextBump(t, key, "1.3", WithApplierUrgent([]string{key}))
			if got := f.masked(t, pkg); got != tc.masked {
				t.Errorf("masked %q, want %q", got, tc.masked)
			}
			if got := f.treeOf(pkg, "1.0", "1.1", "1.3"); got != tc.inTree {
				t.Errorf("the tree holds %q, want %q", got, tc.inTree)
			}
			if len(tc.keys) > 1 {
				return
			}
			f.a.clean = true
			f.nextBump(t, key, "1.4")
			if !f.ebuildExists(pkg, "1.3") || f.ebuildExists(pkg, "1.0") {
				t.Errorf("the tree holds %q, want the urgent 1.3 kept and 1.0 pruned", f.treeOf(pkg, "1.0", "1.1", "1.3", "1.4"))
			}
		})
	}
}

// A version masked by hand stays although users can install a newer one: a bump
// removes only what bumps masked. It does not take the maturing place either.
func TestCooldownApply_ABumpNeverRemovesAVersionMaskedByHand(t *testing.T) {
	const pkg = twoEntriesPkg
	byHand := strings.Replace(lineEntry(pkg, pkg, "1.1", 5), "origin=autoupdate line="+pkg, "origin=manual", 1)
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.2", "1.3"}}, map[string][]string{pkg: {"1.0", "1.1"}},
		map[string]registry.PackageConfig{pkg: {Version: "1.2"}}, blockWith(byHand))
	for _, step := range []struct{ bump, masked, inTree string }{
		{"1.3", "1.1 1.3", "1.0 1.1 1.2 1.3"},
		{"1.4", "1.1 1.3 1.4", "1.0 1.1 1.2 1.3 1.4"},
		{"1.5", "1.1 1.3 1.5", "1.0 1.1 1.2 1.3 1.5"},
	} {
		f.nextBump(t, pkg, step.bump)
		if got := f.masked(t, pkg); got != step.masked {
			t.Errorf("after %s: masked %q, want %q", step.bump, got, step.masked)
		}
		if got := f.treeOf(pkg, "1.0", "1.1", "1.2", "1.3", "1.4", "1.5"); got != step.inTree {
			t.Errorf("after %s: the tree holds %q, want %q", step.bump, got, step.inTree)
		}
	}
}

// One member of a coupled pair is released at once and its partner is not. The
// partner's users still wait for the maturing pair, so it stays whole and leaves
// whole. What the released member had masked goes with a later bump, once no
// partner waits with it.
func TestCooldownApply_AnUnmaskedReleaseOfOneMemberKeepsTheMaturingPair(t *testing.T) {
	const mesa, clc = "media-libs/cd-mesa", "dev-util/cd-clc"
	const group = clc + "," + mesa
	coupled := func(pkg, version string, days int) string {
		return strings.Replace(lineEntry(pkg, pkg, version, days), " line=", " group="+group+" line=", 1)
	}
	advised := &advisoryTable{ids: map[string][]string{"https://example.invalid/mesa": {"CVE-2026-1"}}}
	all := []string{"1.0", "1.2", "1.4", "1.5", "1.6"}
	for name, opt := range map[string]ApplierOption{
		"urgent":            WithApplierUrgent([]string{mesa}),
		"security advisory": WithApplierAdvisories(advised),
	} {
		t.Run(name, func(t *testing.T) {
			f := newCooldownFixture(t, []cooldownBump{{clc, "1.4", "1.5"}, {mesa, "1.4", "1.5"}},
				map[string][]string{clc: {"1.0", "1.2"}, mesa: {"1.0", "1.2"}},
				map[string]registry.PackageConfig{
					clc:  {Version: "1.4", CooldownWith: []string{mesa}},
					mesa: {Version: "1.4", CooldownWith: []string{clc}, URL: "https://example.invalid/mesa"},
				},
				blockWith(coupled(clc, "1.2", 5), coupled(clc, "1.4", 2), coupled(mesa, "1.2", 5), coupled(mesa, "1.4", 2)), opt)
			results, _ := f.a.ApplyAll(t.Context(), f.pending.List(), 1)
			for _, r := range results {
				if !r.Success {
					t.Fatalf("%s failed: %v", r.Package, r.Error)
				}
			}
			if got := f.masked(t, clc); got != "1.2 1.5" {
				t.Errorf("%s: masked %q, want 1.2 1.5", clc, got)
			}
			if got := f.masked(t, mesa); !strings.HasPrefix(got, "1.2") || strings.Contains(got, "1.5") || !f.ebuildExists(mesa, "1.2") {
				t.Errorf("%s: masked %q, tree %q; want 1.2 still maturing and 1.5 installable", mesa, got, f.treeOf(mesa, all...))
			}
			lifts, _ := cooldown.Sweep(f.block(t), cooldownNow.AddDate(0, 0, 2), nil, f.ebuildExists)
			if len(lifts) != 2 || lifts[0].Atom() != "="+clc+"-1.2" || lifts[1].Atom() != "="+mesa+"-1.2" {
				t.Errorf("lifted %v, want both 1.2", lifts)
			}

			f.nextBump(t, mesa, "1.6", WithApplierAdvisories(nil))
			if got := f.masked(t, mesa); got != "1.2 1.6" {
				t.Errorf("%s after 1.6: masked %q, want 1.2 1.6", mesa, got)
			}
			if got := f.treeOf(mesa, all...); got != "1.0 1.2 1.5 1.6" {
				t.Errorf("%s after 1.6: the tree holds %q, want 1.0 1.2 1.5 1.6", mesa, got)
			}
		})
	}
}

// Both members released at once: the pair they leave behind waits for nobody.
// Neither may see the other's release while the run is under way, so the pair can
// outlive it; the next bump removes it, and it takes no maturing place from it.
func TestCooldownApply_TheBumpAfterAReleaseOfThePairRemovesTheOldOne(t *testing.T) {
	const mesa, clc = "media-libs/cd-mesa", "dev-util/cd-clc"
	const group = clc + "," + mesa
	coupled := func(pkg string) string {
		return strings.Replace(lineEntry(pkg, pkg, "1.2", 5), " line=", " group="+group+" line=", 1)
	}
	f := newCooldownFixture(t, []cooldownBump{{clc, "1.2", "1.5"}, {mesa, "1.2", "1.5"}},
		map[string][]string{clc: {"1.0"}, mesa: {"1.0"}},
		map[string]registry.PackageConfig{clc: {Version: "1.2", CooldownWith: []string{mesa}}, mesa: {Version: "1.2", CooldownWith: []string{clc}}},
		blockWith(coupled(clc), coupled(mesa)), WithApplierUrgent([]string{clc, mesa}))
	results, _ := f.a.ApplyAll(t.Context(), f.pending.List(), 1)
	for _, r := range results {
		if !r.Success {
			t.Fatalf("%s failed: %v", r.Package, r.Error)
		}
	}
	for _, pkg := range []string{clc, mesa} {
		if got := f.masked(t, pkg); strings.Contains(got, "1.5") || !f.ebuildExists(pkg, "1.5") {
			t.Errorf("%s: masked %q, want 1.5 installable", pkg, got)
		}
	}
	f.nextBump(t, clc, "1.6")
	f.nextBump(t, mesa, "1.6")
	for _, pkg := range []string{clc, mesa} {
		if got := f.masked(t, pkg); got != "1.6" {
			t.Errorf("%s: masked %q, want 1.6", pkg, got)
		}
		if got := f.treeOf(pkg, "1.0", "1.2", "1.5", "1.6"); got != "1.0 1.5 1.6" {
			t.Errorf("%s: the tree holds %q, want 1.0 1.5 1.6", pkg, got)
		}
	}
}
