package autoupdate

// A cooldown_with group through the applier: what one run masks belongs together,
// and --clean leaves the users a set they can install.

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

const (
	cdMesa = "media-libs/cd-mesa"
	cdClc  = "dev-util/cd-clc"
)

// groupEntry is lineEntry for a member of the group of pkgs.
func groupEntry(pkgs []string, pkg, version string, days int) string {
	group := strings.Join(slices.Sorted(slices.Values(pkgs)), ",")
	return strings.Replace(lineEntry(pkg, pkg, version, days), " line=", " group="+group+" line=", 1)
}

func pairEntry(pkg, version string, days int) string {
	return groupEntry([]string{cdMesa, cdClc}, pkg, version, days)
}

// groupFixture holds tree, the versions present per member with the newest pinned,
// and the block of entries. It sweeps with --clean.
func groupFixture(t *testing.T, tree map[string]string, entries []string, opts ...ApplierOption) *cooldownFixture {
	t.Helper()
	versions, cfgs := map[string][]string{}, map[string]registry.PackageConfig{}
	for pkg, list := range tree {
		versions[pkg] = strings.Fields(list)
		var partners []string
		for other := range tree {
			if other != pkg {
				partners = append(partners, other)
			}
		}
		slices.Sort(partners)
		cfgs[pkg] = registry.PackageConfig{Version: newestOf(versions[pkg]), CooldownWith: partners}
	}
	return newCooldownFixture(t, nil, versions, cfgs, blockWith(entries...), append([]ApplierOption{WithApplierClean(true)}, opts...)...)
}

// nextRun applies bumps (pkg -> version) as one new `--apply all`, days after
// cooldownNow: it sweeps the block first and pins what it published.
func (f *cooldownFixture) nextRun(t *testing.T, days int, bumps map[string]string, opts ...ApplierOption) (lifted []string) {
	t.Helper()
	now := cooldownNow.AddDate(0, 0, days)
	block := f.block(t)
	lifts, _ := cooldown.Sweep(block, now, nil, f.ebuildExists)
	for _, l := range lifts {
		lifted = append(lifted, l.Atom())
	}
	if err := block.Save(f.overlay); err != nil {
		t.Fatal(err)
	}
	f.a.cooldown, f.a.urgent = &cooldownState{}, nil
	f.a.nowFn = func() time.Time { return now }
	for _, opt := range opts {
		opt(f.a)
	}
	for pkg, v := range bumps {
		if err := f.pending.Add(PendingUpdate{Package: pkg, NewVersion: v, Status: StatusPending}); err != nil {
			t.Fatal(err)
		}
	}
	for pkg, r := range applyAll(t, f) {
		if r.Success {
			cfg := f.a.configs[pkg]
			cfg.Version = r.NewVersion
			f.a.configs[pkg] = cfg
		}
	}
	return lifted
}

func (f *cooldownFixture) want(t *testing.T, pkg, masked, tree string) {
	t.Helper()
	if got := f.masked(t, pkg); got != masked {
		t.Errorf("%s: masked %q, want %q", pkg, got, masked)
	}
	entries, err := os.ReadDir(filepath.Join(f.overlay, filepath.FromSlash(pkg)))
	if err != nil {
		t.Fatal(err)
	}
	var have []string
	for _, e := range entries {
		if v, ok := strings.CutSuffix(strings.TrimPrefix(e.Name(), filepath.Base(pkg)+"-"), ".ebuild"); ok {
			have = append(have, v)
		}
	}
	if got := strings.Join(have, " "); got != tree {
		t.Errorf("%s: the tree holds %q, want %q", pkg, got, tree)
	}
}

// The versions one run masks share their set, whatever order and second they were
// masked in. The lead waited alone for its partner: the run completes its set.
func TestCooldownApply_CoupledBumpsOfOneRunShareTheirSet(t *testing.T) {
	for name, order := range map[string][]string{"known member first": {cdMesa, cdClc}, "missing member first": {cdClc, cdMesa}} {
		t.Run(name, func(t *testing.T) {
			f := groupFixture(t, map[string]string{cdMesa: "1.0 1.1", cdClc: "7.0"}, []string{pairEntry(cdMesa, "1.1", 4)})
			clock := cooldownNow
			f.a.nowFn = func() time.Time { return clock }
			for _, pkg := range order {
				var res ApplyResult
				if err := f.a.cooldownMask(t.Context(), pkg, "", map[string]string{cdMesa: "1.2", cdClc: "7.2"}[pkg], "", &res); err != nil {
					t.Fatal(err)
				}
				clock = clock.Add(5 * time.Second)
			}
			b := f.block(t)
			l, _ := entryFor(b, cdMesa, "1.2")
			m, _ := entryFor(b, cdClc, "7.2")
			if !l.First.Equal(cooldownNow) || !m.First.Equal(cooldownNow) {
				t.Errorf("sets opened %s and %s, want both when the run masked its first version", l.First, m.First)
			}
			if got := f.a.superseded(cdMesa, "1.2", ""); strings.Join(got, " ") != "1.1" {
				t.Errorf("mesa 1.2 replaces %v, want 1.1", got)
			}
			any := func(string, string) bool { return true }
			if lifts, _ := cooldown.Sweep(b, cooldownNow.AddDate(0, 0, 7), nil, any); len(lifts) != 0 {
				t.Errorf("lifted %v before the later member was 7 days old", lifts)
			}
			if lifts, _ := cooldown.Sweep(b, cooldownNow.AddDate(0, 0, 7).Add(5*time.Second), nil, any); len(lifts) != 3 {
				t.Errorf("lifted %v, want all three", lifts)
			}
		})
	}
}

// Six runs of a group with numbers of its own, five days apart: a set leaves on
// the run after its days are over, and it is the one a run masked.
func TestCooldownApply_AGroupWithItsOwnNumbersIsReleasedRunByRun(t *testing.T) {
	const shot, lib, audio = "media-video/cd-shot", "media-libs/cd-lib", "media-libs/cd-audio"
	f := groupFixture(t, map[string]string{shot: "4.3", lib: "1.3", audio: "1.2"}, nil)
	var got []string
	for i, v := range []string{"4", "5", "6", "7", "8", "9"} {
		audioVersion := string(rune('3' + i))
		if lifted := f.nextRun(t, 5*i, map[string]string{shot: "4." + v, lib: "1." + v, audio: "1." + audioVersion}); len(lifted) > 0 {
			got = append(got, strings.Join(lifted, " "))
		}
	}
	want := []string{
		"=" + audio + "-1.3 =" + lib + "-1.4 =" + shot + "-4.4",
		"=" + audio + "-1.4 =" + lib + "-1.5 =" + shot + "-4.5",
	}
	if len(got) < 2 || got[0] != want[0] {
		t.Errorf("released %q, want %q first and one more set", got, want[0])
	}
	f.want(t, shot, "4.8 4.9", f.treeOf(shot, "4.4", "4.5", "4.6", "4.7", "4.8", "4.9"))
}

// --urgent on one member whose partner was masked in another run: the versions the
// partner still waits with stay, and leave with it.
func TestCooldownApply_AnUrgentMemberLeavesThePartnersSetWhole(t *testing.T) {
	const shot, lib = "media-video/cd-shot", "media-libs/cd-lib"
	pkgs := []string{shot, lib}
	for name, libDays := range map[string]int{"one run": 4, "a day later": 3} {
		t.Run(name, func(t *testing.T) {
			f := groupFixture(t, map[string]string{shot: "4.3 4.4", lib: "1.3 1.4"},
				[]string{groupEntry(pkgs, shot, "4.4", 4), groupEntry(pkgs, lib, "1.4", libDays)})
			f.nextRun(t, 0, map[string]string{shot: "4.5"}, WithApplierUrgent([]string{shot}))
			f.want(t, shot, "4.4", "4.3 4.4 4.5")
			if lifted := f.nextRun(t, 4, nil); strings.Join(lifted, " ") != "="+lib+"-1.4 ="+shot+"-4.4" {
				t.Errorf("lifted %v, want shot 4.4 with lib 1.4", lifted)
			}
		})
	}
}

// --urgent on both members: neither leaves anything to wait for, in that run.
func TestCooldownApply_AReleaseOfTheWholeGroupRetiresTheOlderSets(t *testing.T) {
	f := groupFixture(t, map[string]string{cdMesa: "1.0 1.2 1.3", cdClc: "1.0 1.2"},
		[]string{pairEntry(cdClc, "1.2", 5), pairEntry(cdMesa, "1.2", 5), pairEntry(cdMesa, "1.3", 2)})
	f.nextRun(t, 0, map[string]string{cdMesa: "1.5", cdClc: "1.5"}, WithApplierUrgent([]string{cdMesa, cdClc}))
	for _, pkg := range []string{cdMesa, cdClc} {
		if got := f.masked(t, pkg); got != "" || !f.ebuildExists(pkg, "1.5") || f.ebuildExists(pkg, "1.2") {
			t.Errorf("%s: masked %q, 1.2 in the tree %v; want nothing masked and 1.2 gone", pkg, got, f.ebuildExists(pkg, "1.2"))
		}
	}
}

// The partner that would complete the set is not published: the member that was
// bumped with it keeps the clock of the version it had maturing.
func TestCooldownApply_APartnerThatFailsDoesNotRestartTheWait(t *testing.T) {
	f := groupFixture(t, map[string]string{cdMesa: "1.0 1.1", cdClc: "1.0"}, []string{pairEntry(cdMesa, "1.1", 5)})
	if os.Geteuid() == 0 {
		t.Skip("root writes a read-only directory")
	}
	dir := filepath.Join(f.overlay, filepath.FromSlash(cdClc)) // read-only: the promotion fails
	if err := os.Chmod(dir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	f.nextRun(t, 0, map[string]string{cdMesa: "1.2", cdClc: "1.2"})
	if f.ebuildExists(cdClc, "1.2") || f.masked(t, cdClc) != "" {
		t.Fatalf("clc 1.2 was published (masked %q)", f.masked(t, cdClc))
	}
	f.want(t, cdMesa, "1.1 1.2", "1.0 1.1 1.2")
	if lifted := f.nextRun(t, 2, nil); strings.Join(lifted, " ") != "="+cdMesa+"-1.1" {
		t.Errorf("lifted %v, want mesa 1.1 on its own 7 days", lifted)
	}
}

// A pair pinned with ~ stays installable whatever --clean removes: after one
// member was released at once, and when a set left at two versions.
func TestCooldownClean_KeepsAnInstallablePair(t *testing.T) {
	const day3, day7 = 0, 4
	t.Run("after an urgent member", func(t *testing.T) {
		f := groupFixture(t, map[string]string{cdMesa: "1.0 1.1", cdClc: "1.0 1.1"}, []string{pairEntry(cdMesa, "1.1", 3), pairEntry(cdClc, "1.1", 3)})
		f.nextRun(t, day3, map[string]string{cdMesa: "1.2", cdClc: "1.2"}, WithApplierUrgent([]string{cdMesa}))
		f.want(t, cdMesa, "1.1", "1.0 1.1 1.2")
		f.want(t, cdClc, "1.1 1.2", "1.0 1.1 1.2")
		if lifted := f.nextRun(t, day7, nil); len(lifted) != 2 {
			t.Fatalf("lifted %v, want the pair 1.1", lifted)
		}
		f.sweep(t, cdMesa, "1.0")
		f.sweep(t, cdClc, "1.0")
	})
	t.Run("a revision of one", func(t *testing.T) {
		f := groupFixture(t, map[string]string{cdMesa: "1.0 1.1-r1 1.2", cdClc: "1.0 1.1 1.2"}, []string{pairEntry(cdClc, "1.2", 1)})
		f.sweep(t, cdMesa, "1.0")
		f.sweep(t, cdClc, "1.0")
	})
	t.Run("a set at two versions", func(t *testing.T) {
		f := groupFixture(t, map[string]string{cdMesa: "0.9 1.0 1.2", cdClc: "0.9 1.0 1.1"}, nil)
		f.sweep(t, cdMesa, "0.9")
		f.sweep(t, cdClc, "0.9")
	})
	t.Run("three members", func(t *testing.T) {
		const third = "x11-libs/cd-third"
		f := groupFixture(t, map[string]string{cdMesa: "0.9 1.0 1.1 1.2", cdClc: "0.9 1.0 1.1", third: "0.9 1.0 1.2"}, nil)
		f.sweep(t, cdMesa, "0.9")
		f.sweep(t, cdClc, "0.9")
		f.sweep(t, third, "0.9")
	})
}

// sweep fails unless a standalone --clean removes exactly the versions given.
func (f *cooldownFixture) sweep(t *testing.T, pkg, removed string) {
	t.Helper()
	batch, err := PlanOverlaySweep(nil, f.overlay, f.a.configs, pkg)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(planFor(t, batch, pkg).Remove, " "); got != removed {
		t.Errorf("%s: --clean removes %q, want %q", pkg, got, removed)
	}
}
