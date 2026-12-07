package autoupdate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// The mesa pair this behaviour exists for: media-libs/mesa pins
// ~dev-util/mesa_clc-${PV}, and on 2026-12-05/06/07 mesa_clc was published
// while mesa stayed WAIT.
const (
	coupledMesa    = "media-libs/mesa"
	coupledMesaClc = "dev-util/mesa_clc"
	coupledOther   = "app-misc/uncoupled"
	coupledOld     = "27.0.0_pre20261204"
	coupledNew     = "27.0.0_pre20261206"
	coupledHostile = `x"; touch /tmp/pwned; "`
)

const coupledEbuild = "EAPI=8\nDESCRIPTION=\"test\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\n" +
	"MY_BUILD=\"esr-bb23\"\n"

// coupledRecord is a record whose aux value lets a case make its apply fail
// before promotion (a hostile value is refused in preflight).
func coupledRecord(partners ...string) registry.PackageConfig {
	return registry.PackageConfig{
		Parser:       "regex",
		URL:          "https://example.invalid/coupled",
		Pattern:      `v([0-9.]+)`,
		AuxVar:       "MY_BUILD",
		AuxPattern:   `v[0-9.]+(esr-bb[0-9]+)`,
		CooldownWith: partners,
	}
}

type coupledFixture struct {
	overlay string
	applier *Applier
	pending *PendingList
	updates []PendingUpdate
}

// newCoupledFixture places the mesa pair and an uncoupled package at
// coupledOld, queues a bump to coupledNew for each package in aux (its aux
// value), and builds an Applier on the pre-staging path whose manifest step
// always succeeds.
func newCoupledFixture(t *testing.T, aux map[string]string) *coupledFixture {
	t.Helper()
	tmp := t.TempDir()
	f := &coupledFixture{overlay: filepath.Join(tmp, "overlay")}
	pending, err := NewPendingList(filepath.Join(tmp, "config"))
	if err != nil {
		t.Fatalf("NewPendingList: %v", err)
	}
	f.pending = pending
	cfg := &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
		coupledMesa:    coupledRecord(coupledMesaClc),
		coupledMesaClc: coupledRecord(coupledMesa),
		coupledOther:   coupledRecord(),
	}}
	for _, pkg := range []string{coupledMesa, coupledMesaClc, coupledOther} {
		createTestEbuildFileWithContent(t, f.overlay, pkg, coupledOld, coupledEbuild)
		value, queued := aux[pkg]
		if !queued {
			continue
		}
		u := PendingUpdate{Package: pkg, CurrentVersion: coupledOld, NewVersion: coupledNew, AuxValue: value}
		if err := pending.Add(u); err != nil {
			t.Fatalf("pending.Add %s: %v", pkg, err)
		}
		f.updates = append(f.updates, u)
	}
	f.applier, err = NewApplier(f.overlay, filepath.Join(tmp, "config"),
		WithApplierPendingList(pending),
		WithApplierPackagesConfig(cfg),
		WithExecCommand(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "true")
		}),
		WithApplierDistdir(t.TempDir(), ""),
	)
	if err != nil {
		t.Fatalf("NewApplier: %v", err)
	}
	return f
}

func (f *coupledFixture) published(pkg string) bool {
	category, name, _ := strings.Cut(pkg, "/")
	_, err := os.Stat(filepath.Join(f.overlay, category, name, name+"-"+coupledNew+".ebuild"))
	return err == nil
}

// TestApplyAllCoupledPairIsAtomic is the 2026-12-05..07 regression: when one
// member of a cooldown_with group is not published, no member is. Each case
// runs on a one-worker pool, where a barrier occupying the only worker would
// deadlock, and on a wider one.
func TestApplyAllCoupledPairIsAtomic(t *testing.T) {
	ok := "esr-bb24"
	tests := []struct {
		name          string
		aux           map[string]string
		wantPublished []string
		wantWaiting   map[string]string // package -> substring of its Waiting line
		wantFailures  int
	}{
		{
			name:          "both members pass: both published",
			aux:           map[string]string{coupledMesa: ok, coupledMesaClc: ok, coupledOther: ok},
			wantPublished: []string{coupledMesa, coupledMesaClc, coupledOther},
		},
		{
			name:          "mesa fails: mesa_clc held, naming mesa",
			aux:           map[string]string{coupledMesa: coupledHostile, coupledMesaClc: ok, coupledOther: ok},
			wantPublished: []string{coupledOther},
			wantWaiting:   map[string]string{coupledMesaClc: coupledMesa + " (failed"},
			wantFailures:  1,
		},
		{
			name:          "mesa_clc fails: mesa held, naming mesa_clc",
			aux:           map[string]string{coupledMesa: ok, coupledMesaClc: coupledHostile},
			wantPublished: nil,
			wantWaiting:   map[string]string{coupledMesa: coupledMesaClc + " (failed"},
			wantFailures:  1,
		},
		{
			name:          "an uncoupled failure holds nothing",
			aux:           map[string]string{coupledMesa: ok, coupledMesaClc: ok, coupledOther: coupledHostile},
			wantPublished: []string{coupledMesa, coupledMesaClc},
			wantFailures:  1,
		},
	}
	for _, tc := range tests {
		for _, concurrency := range []int{1, 4} {
			t.Run(fmt.Sprintf("%s/concurrency=%d", tc.name, concurrency), func(t *testing.T) {
				f := newCoupledFixture(t, tc.aux)
				ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
				defer cancel()

				results, failures := f.applier.ApplyAll(ctx, f.updates, concurrency)

				if ctx.Err() != nil {
					t.Fatalf("ApplyAll ran into its deadline: the barrier deadlocked")
				}
				if failures != tc.wantFailures {
					t.Errorf("failures = %d, want %d", failures, tc.wantFailures)
				}
				for _, pkg := range []string{coupledMesa, coupledMesaClc, coupledOther} {
					want := slices.Contains(tc.wantPublished, pkg)
					if got := f.published(pkg); got != want {
						t.Errorf("%s-%s published = %v, want %v", pkg, coupledNew, got, want)
					}
				}
				for i, u := range f.updates {
					r := results[i]
					if r == nil {
						t.Fatalf("results[%d] (%s) is nil", i, u.Package)
					}
					want, held := tc.wantWaiting[u.Package]
					if !held {
						continue
					}
					if r.Success || r.Error != nil {
						t.Errorf("%s: Success = %v, Error = %v; want a hold, not a publish or a failure", u.Package, r.Success, r.Error)
					}
					if joined := strings.Join(r.Waiting, "; "); !strings.Contains(joined, want) || !strings.Contains(joined, "cooldown_with") {
						t.Errorf("%s: Waiting = %q, want it to name %q and cooldown_with", u.Package, joined, want)
					}
					if !f.pending.Has(u.Package) {
						t.Errorf("%s: the held bump left pending", u.Package)
					}
				}
			})
		}
	}
}

// TestApplyCoupledPartnerPendingOutsideRun: a single apply of mesa_clc while
// mesa has a pending candidate publishes nothing and names mesa's candidate;
// with no pending partner it publishes as before.
func TestApplyCoupledPartnerPendingOutsideRun(t *testing.T) {
	tests := []struct {
		name        string
		aux         map[string]string
		wantPublish bool
	}{
		{"partner pending: held", map[string]string{coupledMesa: "esr-bb24", coupledMesaClc: "esr-bb24"}, false},
		{"partner not pending: published", map[string]string{coupledMesaClc: "esr-bb24"}, true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f := newCoupledFixture(t, tc.aux)

			r, err := f.applier.Apply(t.Context(), coupledMesaClc)
			if err != nil {
				t.Fatalf("Apply: %v", err)
			}
			if got := f.published(coupledMesaClc); got != tc.wantPublish {
				t.Errorf("mesa_clc published = %v, want %v", got, tc.wantPublish)
			}
			if tc.wantPublish {
				if !r.Success {
					t.Errorf("Success = false, Waiting = %v", r.Waiting)
				}
				return
			}
			want := coupledMesa + "-" + coupledNew
			if len(r.Waiting) != 1 || !strings.Contains(r.Waiting[0], want) {
				t.Errorf("Waiting = %q, want one line naming %s", r.Waiting, want)
			}
			if !f.pending.Has(coupledMesaClc) {
				t.Error("the held bump left pending")
			}
		})
	}
}

// TestCoupledRunBarrier drives the barrier alone: a member is told to publish
// only when every other member arrived, and an obsolete member blocks none.
func TestCoupledRunBarrier(t *testing.T) {
	members := []string{coupledMesaClc, coupledMesa}
	tests := []struct {
		name  string
		other *ApplyResult // nil: the other member arrives
		want  []string
	}{
		{"partner arrives: publish", nil, []string{}},
		{"partner unproven: held", &ApplyResult{Unproven: true}, []string{coupledMesa + " (not proven)"}},
		{"partner waiting: held", &ApplyResult{Waiting: []string{"x"}}, []string{coupledMesa + " (waiting)"}},
		{"partner held: held", &ApplyResult{Held: true, HoldReason: "hold = true"}, []string{coupledMesa + " (held: hold = true)"}},
		{"partner failed: held", &ApplyResult{Error: os.ErrInvalid, FailedStage: "manifest"}, []string{coupledMesa + " (failed in manifest)"}},
		{"partner obsolete: publish", &ApplyResult{Obsolete: true}, []string{}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := newCoupledRun([]PendingUpdate{{Package: coupledMesa}, {Package: coupledMesaClc}})
			c.beginWave([][]string{members})

			done := make(chan []string, 1)
			go func() {
				missing, err := c.arrive(t.Context(), coupledMesaClc)
				if err != nil {
					t.Errorf("arrive: %v", err)
				}
				done <- missing
			}()
			if tc.other == nil {
				if _, err := c.arrive(t.Context(), coupledMesa); err != nil {
					t.Fatalf("arrive: %v", err)
				}
			} else {
				c.leave(coupledMesa, tc.other)
			}
			select {
			case got := <-done:
				if !slices.Equal(got, tc.want) {
					t.Errorf("missing = %q, want %q", got, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("arrive never returned")
			}
			// A member that arrived leaves as a no-op.
			c.leave(coupledMesaClc, &ApplyResult{})
			if _, dropped := c.groups[coupledMesaClc].dropped[coupledMesaClc]; dropped {
				t.Error("leave after arrive recorded the member as dropped")
			}
		})
	}

	t.Run("nil run and ungrouped package pass at once", func(t *testing.T) {
		var nilRun *coupledRun
		if missing, err := nilRun.arrive(t.Context(), coupledMesa); err != nil || len(missing) != 0 {
			t.Errorf("nil run: missing = %q, err = %v", missing, err)
		}
		nilRun.leave(coupledMesa, nil)
		if nilRun.inRun(coupledMesa) {
			t.Error("nil run reports a package in the run")
		}
		c := newCoupledRun(nil)
		if missing, err := c.arrive(t.Context(), coupledOther); err != nil || len(missing) != 0 {
			t.Errorf("ungrouped: missing = %q, err = %v", missing, err)
		}
	})

	t.Run("a done context stops the wait", func(t *testing.T) {
		c := newCoupledRun(nil)
		c.beginWave([][]string{members})
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := c.arrive(ctx, coupledMesa); err == nil {
			t.Error("arrive on a done context returned no error")
		}
	})
}

// TestCoupledGroupsAndJobs: a wave's coupled members form one job; a partner
// in another wave is left out of the barrier rather than deadlocking it.
func TestCoupledGroupsAndJobs(t *testing.T) {
	a := &Applier{configs: map[string]registry.PackageConfig{
		coupledMesa:           coupledRecord(coupledMesaClc),
		coupledMesaClc:        coupledRecord(coupledMesa),
		"dev-util/mesa_clc:1": coupledRecord(coupledMesa),
	}}
	updates := []PendingUpdate{{Package: coupledMesaClc}, {Package: coupledOther}, {Package: coupledMesa}}
	tests := []struct {
		name       string
		wave       []int
		wantGroups [][]int
		wantJobs   [][]int
	}{
		{"pair in one wave", []int{0, 1, 2}, [][]int{{0, 2}}, [][]int{{0, 2}, {1}}},
		{"pair split across waves", []int{0, 1}, nil, [][]int{{0}, {1}}},
		{"no coupled entry", []int{1}, nil, [][]int{{1}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			groups := a.coupledGroups(updates, tc.wave)
			if !reflect.DeepEqual(groups, tc.wantGroups) {
				t.Errorf("groups = %v, want %v", groups, tc.wantGroups)
			}
			if jobs := waveJobs(tc.wave, groups); !reflect.DeepEqual(jobs, tc.wantJobs) {
				t.Errorf("jobs = %v, want %v", jobs, tc.wantJobs)
			}
		})
	}
	if got := a.coupledPartners("dev-util/mesa_clc:2"); !slices.Equal(got, []string{coupledMesa}) {
		t.Errorf("a slotted key falls back to its atom's record: partners = %v", got)
	}
	if got := groupKeys(updates, [][]int{{0, 2}}); !reflect.DeepEqual(got, [][]string{{coupledMesaClc, coupledMesa}}) {
		t.Errorf("groupKeys = %v", got)
	}
}

// TestPlanSweepKeepsVersionACoupledPartnerPins is the 2026-12-07 --clean
// case: mesa_clc-pre20261204 was removed while mesa-pre20261204, which pins
// it, stayed. A version the partner's newest ebuild shares is kept; once the
// partner moved on too, the old one goes.
func TestPlanSweepKeepsVersionACoupledPartnerPins(t *testing.T) {
	tests := []struct {
		name         string
		mesaVersions []string
		wantRemove   []string
	}{
		{"partner still at the old version: kept", []string{coupledOld}, nil},
		{"partner moved on: removed", []string{coupledOld, coupledNew}, []string{coupledOld}},
		{"no partner directory: removed", nil, []string{coupledOld}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			overlay := t.TempDir()
			for _, v := range []string{coupledOld, coupledNew} {
				createTestEbuildFileWithContent(t, overlay, coupledMesaClc, v, coupledEbuild)
			}
			for _, v := range tc.mesaVersions {
				createTestEbuildFileWithContent(t, overlay, coupledMesa, v, coupledEbuild)
			}
			clc := coupledRecord(coupledMesa)
			clc.Version = coupledNew
			cfgs := map[string]registry.PackageConfig{coupledMesaClc: clc, coupledMesa: coupledRecord(coupledMesaClc)}

			plan, err := planSweep(nil, overlay, cfgs, coupledMesaClc)
			if err != nil {
				t.Fatalf("planSweep: %v", err)
			}
			if !slices.Equal(plan.Remove, tc.wantRemove) {
				t.Errorf("Remove = %v, want %v", plan.Remove, tc.wantRemove)
			}
			if tc.wantRemove == nil {
				if got := plan.Keep[coupledOld]; got != coupledHolderPrefix+coupledMesa {
					t.Errorf("Keep[%s] = %q, want %q", coupledOld, got, coupledHolderPrefix+coupledMesa)
				}
			}
		})
	}
}
