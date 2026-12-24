package autoupdate

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/buildenv"
	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

const (
	envPartner    = "media-plugins/gst-plugins-good"
	envPartnerCPV = envPartner + "-1.29.2"
)

// partnerEnv is a build environment that reports the partners it had to leave
// out, one answer per Prepare, the last one repeated.
type partnerEnv struct {
	*buildenv.Session
	missing [][]string
	asked   []buildenv.PrepareRequest
}

func newPartnerEnv(missing ...[]string) *partnerEnv {
	return &partnerEnv{Session: buildenv.NewSession(&envTransport{isolated: true}), missing: missing}
}

func (p *partnerEnv) Prepare(ctx context.Context, req buildenv.PrepareRequest) ([]string, error) {
	p.asked = append(p.asked, req)
	if _, err := p.Session.Prepare(ctx, req); err != nil {
		return nil, err
	}
	return p.missing[min(len(p.asked), len(p.missing))-1], nil
}

// coupleInRun has a's run hold a candidate of pkg's coupled partner, beside one
// pkg is not coupled with.
func coupleInRun(t *testing.T, a *Applier, pkg string) validate.Siblings {
	t.Helper()
	a.configs = map[string]registry.PackageConfig{pkg: {CooldownWith: []string{envPartner}}}
	repo := validate.Siblings{
		Root: filepath.Join(t.TempDir(), "bentoolkit-staging-siblings-1-run"),
		CPVs: []string{"dev-libs/uncoupled-2", envPartnerCPV},
	}
	a.siblings = &siblingsState{repo: repo}
	return repo
}

// media-libs/mesa on 2026-12-24, on the vm backend: the environment holds one
// candidate, so a bump that builds against its coupled partner waited for ever.
// It is proved up to patches without the partner, as on this host, and the
// proof says what it must be published with.
func TestBuildEnvironment_ACoupledPartnerDoesNotStopThePatchesDepth(t *testing.T) {
	builds := 0
	a, pkg := scriptedBuildApplier(t, buildRun{output: cleanCompile}, &builds)
	repo := coupleInRun(t, a, pkg)
	a.execCommand = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		if filepath.Base(name) == "ebuild" {
			return exec.CommandContext(ctx, name, arg...)
		}
		return exec.CommandContext(ctx, "true")
	}
	var ran []string
	a.runCaptured = func(cmd *exec.Cmd) error {
		ran = append(ran, cmd.Args...)
		_, err := cmd.Stdout.Write([]byte(cleanCompile))
		return err
	}
	env := newPartnerEnv([]string{envPartnerCPV})
	WithApplierBuildBackend(env)(a)

	res := a.Validate(t.Context(), pkg, validate.DepthConfigure)

	if len(env.asked) != 1 || !slices.Equal(env.asked[0].Partners, []string{envPartnerCPV}) || env.asked[0].Siblings.Root != repo.Root {
		t.Fatalf("the environment was asked %+v, want the coupled candidate alone and the run's siblings", env.asked)
	}
	if !slices.Contains(ran, "prepare") || slices.Contains(ran, "configure") || slices.Contains(ran, "compile") {
		t.Errorf("the environment ran %q, want no phase past prepare", ran)
	}
	byGate := map[string]validate.GateResult{}
	for _, g := range res.Gates {
		byGate[g.Gate] = g
	}
	if g := byGate[validate.GatePatches]; g.Outcome != validate.OutcomePass || !strings.Contains(g.Reason, "run without "+envPartnerCPV) {
		t.Errorf("patches = %+v, want a PASS naming what it ran without", g)
	}
	if g := byGate[validate.GateConfigure]; g.Outcome != validate.OutcomeSkipped || g.Declined != validate.DeclineHost ||
		!strings.Contains(g.Reason, "not run on the fakeenv build environment") {
		t.Errorf("configure = %+v, want it declined, naming the environment", g)
	}
	if !slices.ContainsFunc(res.Notes, func(n string) bool { return strings.Contains(n, "without "+envPartnerCPV+" installed") }) {
		t.Errorf("notes = %q, want the partner named", res.Notes)
	}
	staged, err := validate.StagedTreePath(a.StagingRoot(), pkg, "1.29.2")
	if err != nil {
		t.Fatal(err)
	}
	rec, err := validate.ReadStageRecord(staged)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(rec.PublishedWith, []string{envPartnerCPV}) {
		t.Errorf("published_with = %q, want [%s]", rec.PublishedWith, envPartnerCPV)
	}
}

// A partner the environment left out only at run time is missing from no build
// phase (gui-libs/vte on gui-libs/vte-common): the depth asked for is proved.
func TestBuildEnvironment_APartnerNeededAtRunTimeCostsNoDepth(t *testing.T) {
	builds := 0
	a, pkg := scriptedBuildApplier(t, buildRun{output: cleanCompile}, &builds)
	coupleInRun(t, a, pkg)
	WithApplierBuildBackend(newPartnerEnv(nil))(a)

	res := a.Validate(t.Context(), pkg, validate.DepthCompile)

	for _, g := range res.Gates {
		if (g.Gate == validate.GateConfigure || g.Gate == validate.GateCompile) && g.Outcome != validate.OutcomePass {
			t.Errorf("%s = %s: %s; want the whole depth proved", g.Gate, g.Outcome, g.Reason)
		}
	}
	if len(res.Notes) != 0 {
		t.Errorf("notes = %q on a proof that built with everything", res.Notes)
	}
}

// An LLM edit may make the build need a partner the first pass did not. The
// re-run cannot install it either, so no build says whether the edit works.
func TestBuildEnvironment_AnEditThatNeedsAPartnerIsNotRebuilt(t *testing.T) {
	spy := &buildFixSpy{result: fixer.BuildFixResult{Summary: "added a dependency"}}
	h := buildFixFixture(t, spy, buildRun{output: preparedThenConfigureFails, err: errors.New("exit status 1")})
	coupleInRun(t, h.applier, h.pkg)
	env := newPartnerEnv(nil, []string{envPartnerCPV})
	WithApplierBuildBackend(env)(h.applier)

	res := h.applier.Validate(t.Context(), h.pkg, validate.DepthCompile)

	if len(spy.calls) != 1 || len(env.asked) != 2 || h.runs != 1 {
		t.Fatalf("repairs=%d prepares=%d builds=%d, want the repair, its environment and no second build", len(spy.calls), len(env.asked), h.runs)
	}
	declined := 0
	for _, g := range res.Gates {
		if g.Gate == validate.GateOptions || g.Gate == validate.GateQA {
			continue
		}
		declined++
		if g.Outcome != validate.OutcomeSkipped || g.Declined != validate.DeclineHost || !strings.Contains(g.Reason, "needs "+envPartnerCPV+" to build") {
			t.Errorf("%s = %+v, want it declined over the host, naming the partner", g.Gate, g)
		}
	}
	if declined == 0 {
		t.Errorf("no build gate was reported: %+v", res.Gates)
	}
}

func TestCoupledCandidates(t *testing.T) {
	siblings := []string{"dev-libs/a-1", "media-libs/bad-1.28.11", "media-libs/bad-1.29.3", "media-libs/bad-extra-1.0"}
	got := coupledCandidates([]string{"media-libs/bad"}, siblings)
	if want := []string{"media-libs/bad-1.28.11", "media-libs/bad-1.29.3"}; !slices.Equal(got, want) {
		t.Errorf("coupled = %q, want both lines of the partner and no package that only starts like it: %q", got, want)
	}
	if got := coupledCandidates(nil, siblings); got != nil {
		t.Errorf("a record that couples nothing got %q", got)
	}
}
