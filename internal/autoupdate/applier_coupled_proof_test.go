package autoupdate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

const (
	clcCPV       = "dev-util/mesa_clc-27.0.0_pre20261126"
	siblingEntry = clcCPV + " (a candidate of this run)"
)

// Only a list made of nothing but coupled candidates of this run lets the build
// start: one dependency of any other kind keeps it declined.
func TestMissingCoupledPartners(t *testing.T) {
	partners := []string{"dev-util/mesa_clc"}
	for name, tc := range map[string]struct {
		partners, missing, siblings []string
		want                        []string
	}{
		"the coupled sibling alone":       {partners, []string{siblingEntry}, nil, []string{clcCPV}},
		"listed twice":                    {partners, []string{siblingEntry, siblingEntry}, nil, []string{clcCPV}},
		"beside a package to install":     {partners, []string{siblingEntry, "dev-libs/libfoo-1.0"}, nil, nil},
		"published, only not installed":   {partners, []string{clcCPV}, nil, nil},
		"a sibling that is not coupled":   {partners, []string{"dev-python/openai-3.66.0 (a candidate of this run)"}, nil, nil},
		"a partner's name as a prefix":    {partners, []string{"dev-util/mesa_clc-tools-1.0 (a candidate of this run)"}, nil, nil},
		"no cooldown_with on the record":  {nil, []string{siblingEntry}, nil, nil},
		"nothing missing":                 {partners, nil, nil, nil},
		"a blocker among them":            {partners, []string{siblingEntry, "sys-libs/old-1 (blocks the candidate)"}, nil, nil},
		"held by the cooldown among them": {partners, []string{siblingEntry, "dev-libs/x-1 (held by the cooldown)"}, nil, nil},
		// gst-plugins-va 1.28.10 on 2026-12-12: the host held ::gentoo's
		// gst-plugins-bad 1.28.10, which blocks the split va package, while
		// the overlay's bad 1.28.10 (no such blocker) was the coupled
		// candidate of the same run. Publishing that candidate is what lifts
		// the block, so it is a coupled partner not yet published.
		"an installed partner blocks, its candidate is in the run": {
			partners, []string{"dev-util/mesa_clc (blocks the candidate)"}, []string{"dev-libs/a-1", clcCPV}, []string{clcCPV},
		},
		"a blocking partner beside its own candidate": {
			partners, []string{siblingEntry, "dev-util/mesa_clc (blocks the candidate)"}, []string{clcCPV}, []string{clcCPV},
		},
		"an installed partner blocks, no candidate of it in the run": {
			partners, []string{"dev-util/mesa_clc (blocks the candidate)"}, []string{"dev-libs/a-1"}, nil,
		},
		"a blocker named by a versioned atom": {
			partners, []string{">=dev-util/mesa_clc-28 (blocks the candidate)"}, []string{clcCPV}, nil,
		},
		"a partner's name as a prefix of the blocker's candidate": {
			partners, []string{"dev-util/mesa_clc (blocks the candidate)"}, []string{"dev-util/mesa_clc-tools-1.0"}, nil,
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := missingCoupledPartners(tc.partners, tc.missing, tc.siblings)
			if tc.want == nil {
				if got != nil {
					t.Fatalf("got %v, want the build kept declined", got.cpvs)
				}
				return
			}
			if got == nil || !slices.Equal(got.cpvs, tc.want) {
				t.Fatalf("got %+v, want %v", got, tc.want)
			}
		})
	}
}

// What the phases run without the partner reported, as the gate list of the
// depth the bump was asked to prove.
func TestCoupledPartnersMissingGates(t *testing.T) {
	missing := &coupledPartnersMissing{cpvs: []string{clcCPV}}
	passed := []validate.GateResult{{Gate: validate.GatePatches, Outcome: validate.OutcomePass, Reason: "unverified isolation"}}

	t.Run("asked for patches: the pass stands and says what it ran without", func(t *testing.T) {
		gates := missing.gates(passed, nil, "media-libs/mesa", "27.0.0_pre20261126", validate.DepthPatches)
		if len(gates) != 1 || gates[0].Outcome != validate.OutcomePass {
			t.Fatalf("gates = %+v, want the one passing patches gate", gates)
		}
		for _, want := range []string{"unverified isolation", "run without " + clcCPV + " installed", "published together"} {
			if !strings.Contains(gates[0].Reason, want) {
				t.Errorf("reason = %q, want it to carry %q", gates[0].Reason, want)
			}
		}
		if passed[0].Reason != "unverified isolation" {
			t.Errorf("the reported gate was rewritten in place: %q", passed[0].Reason)
		}
	})

	t.Run("asked for compile: the rungs past patches are declined over the host", func(t *testing.T) {
		gates := missing.gates(passed, nil, "media-libs/mesa", "27.0.0_pre20261126", validate.DepthCompile)
		var names []string
		for _, g := range gates {
			names = append(names, g.Gate+" "+string(g.Outcome))
			if g.Outcome == validate.OutcomeSkipped {
				if g.Declined != validate.DeclineHost {
					t.Errorf("%s declined as %q, want the host: the bump must read WAIT, not HUMAN", g.Gate, g.Declined)
				}
				if !strings.Contains(g.Reason, "validated up to patches without "+clcCPV) {
					t.Errorf("%s reason = %q, want the depth reached and the partner named", g.Gate, g.Reason)
				}
			}
		}
		if want := []string{"patches PASS", "configure SKIPPED", "compile SKIPPED"}; !slices.Equal(names, want) {
			t.Errorf("gates = %v, want %v", names, want)
		}
	})

	t.Run("the run failed: every gate is declined over the host, naming the failure", func(t *testing.T) {
		failed := []validate.GateResult{{Gate: validate.GatePatches, Outcome: validate.OutcomeFailed, Reason: "src_prepare died: mesa_clc not found"}}
		gates := missing.gates(failed, errors.New("exit status 1"), "media-libs/mesa", "27.0.0_pre20261126", validate.DepthConfigure)
		if len(gates) != 2 {
			t.Fatalf("gates = %+v, want patches and configure", gates)
		}
		for _, g := range gates {
			if g.Outcome != validate.OutcomeSkipped || g.Declined != validate.DeclineHost {
				t.Errorf("%s = %s declined %q; a failure with a dependency missing is this host's, never the ebuild's", g.Gate, g.Outcome, g.Declined)
			}
			for _, want := range []string{"publish and install " + clcCPV, "attempted without it and failed", "mesa_clc not found"} {
				if !strings.Contains(g.Reason, want) {
					t.Errorf("%s reason = %q, want it to carry %q", g.Gate, g.Reason, want)
				}
			}
		}
	})
}

// The mesa case at the dependency probe: with the pair coupled by
// cooldown_with, a resolve that lacks only the sibling lets the build start.
// Without the coupling it is declined, as before.
func TestHostDependencyGates_ACoupledSiblingAloneDoesNotStopTheBuild(t *testing.T) {
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	a := siblingsApplier(t)
	a.configs = map[string]registry.PackageConfig{
		"media-libs/mesa":   {CooldownWith: []string{"dev-util/mesa_clc"}},
		"dev-util/mesa_clc": {CooldownWith: []string{"media-libs/mesa"}},
	}
	release := a.StageRunSiblings(mesaRun)
	defer release()
	repo := a.resolveScope().Siblings

	out := "[ebuild  N    ] " + clcCPV + "::" + repo.Name() + "\n" +
		"[ebuild  N    ] media-libs/mesa-27.0.0_pre20261126\n"
	cand := stagedCandidateTree(t, "bentoolkit-staging-mesa-27_0_0_pre20261126")
	gates, stop, partners, _ := a.hostDependencyGates(context.Background(), cand,
		"media-libs/mesa", "27.0.0_pre20261126", validate.DepthCompile, fakeEmerge(out))
	if stop || len(gates) != 0 || partners == nil || !slices.Equal(partners.cpvs, []string{clcCPV}) {
		t.Fatalf("stop=%v gates=%v partners=%+v, want the build allowed without %s", stop, gates, partners, clcCPV)
	}

	withOther := out + "[ebuild  N    ] dev-libs/libfoo-1.0::gentoo\n"
	gates, stop, partners, _ = a.hostDependencyGates(context.Background(), cand,
		"media-libs/mesa", "27.0.0_pre20261126", validate.DepthCompile, fakeEmerge(withOther))
	if !stop || len(gates) == 0 || partners != nil {
		t.Fatalf("stop=%v gates=%v partners=%+v, want the build declined: a dependency that is not the coupled sibling is missing", stop, gates, partners)
	}
}

// runBuildGates end to end: the phases up to patches run without the coupled
// sibling, the deeper rungs are declined, and the result names what the proof
// must be published with.
func TestRunBuildGates_RunsUpToPatchesWithoutACoupledSibling(t *testing.T) {
	env := preconditionGateFixture(t)
	a := env.applier
	const partner = "media-plugins/gst-plugins-good"
	cpv := partner + "-1.29.2"
	a.configs = map[string]registry.PackageConfig{env.pkg: {CooldownWith: []string{partner}}}
	repoName := "bentoolkit-staging-siblings-1-run"
	a.siblings = &siblingsState{repo: validate.Siblings{Root: filepath.Join(t.TempDir(), repoName), CPVs: []string{cpv}}}
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")

	var built []string
	a.execCommand = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		if filepath.Base(name) == "emerge" {
			return exec.CommandContext(ctx, "printf", "%s",
				"[ebuild  N    ] "+cpv+"::"+repoName+"\n[ebuild  N    ] "+env.pkg+"-1.29.2\n")
		}
		built = append(built, name+" "+strings.Join(arg, " "))
		return exec.CommandContext(ctx, "printf", "%s", ">>> Source prepared.\n")
	}

	result := &ApplyResult{}
	gates, err := a.runBuildGates(t.Context(), env.cand, env.pkg, "1.29.2", validate.DepthDecision{Depth: validate.DepthConfigure}, result)
	if err != nil {
		t.Fatalf("runBuildGates: %v", err)
	}
	if len(built) == 0 {
		t.Fatalf("no build child ran; gates = %+v", gates)
	}
	for _, line := range built {
		if strings.Contains(line, " configure") || strings.Contains(line, " compile") {
			t.Errorf("a phase past patches was run without the partner installed: %s", line)
		}
	}
	byGate := map[string]validate.GateResult{}
	for _, g := range gates {
		byGate[g.Gate] = g
	}
	if g := byGate[validate.GatePatches]; g.Outcome != validate.OutcomePass || !strings.Contains(g.Reason, "run without "+cpv) {
		t.Errorf("patches = %+v, want a PASS that names the partner it ran without", g)
	}
	if g := byGate[validate.GateConfigure]; g.Outcome != validate.OutcomeSkipped || g.Declined != validate.DeclineHost {
		t.Errorf("configure = %+v, want it declined over the host", g)
	}
	if !slices.Equal(result.PublishedWith, []string{cpv}) {
		t.Errorf("PublishedWith = %v, want [%s]", result.PublishedWith, cpv)
	}
}

// A proof that ran without a coupled partner is promoted only when that
// partner is published already, or meets this bump at the barrier of the wave.
func TestPartnersNotPublishedWith(t *testing.T) {
	newApplier := func(t *testing.T) *Applier {
		t.Helper()
		a := siblingsApplier(t)
		a.configs = map[string]registry.PackageConfig{"media-libs/mesa": {CooldownWith: []string{"dev-util/mesa_clc"}}}
		pending, err := NewPendingList(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		a.pending = pending
		return a
	}
	with := []string{clcCPV}

	t.Run("a proof that assumed nothing is never refused", func(t *testing.T) {
		if why := newApplier(t).partnersNotPublishedWith("media-libs/mesa", nil); why != "" {
			t.Errorf("refused: %s", why)
		}
	})

	t.Run("neither published nor in the run: refused, naming the partner", func(t *testing.T) {
		a := newApplier(t)
		a.pending.Add(PendingUpdate{Package: "dev-util/mesa_clc", NewVersion: "27.0.0_pre20261126", Status: StatusPending})
		why := a.partnersNotPublishedWith("media-libs/mesa", with)
		if !strings.Contains(why, clcCPV) || !strings.Contains(why, "neither in the overlay nor published with it") {
			t.Errorf("reason = %q, want the unpublished partner named", why)
		}
	})

	t.Run("already in the overlay", func(t *testing.T) {
		a := newApplier(t)
		path := filepath.Join(a.overlayPath, "dev-util/mesa_clc/mesa_clc-27.0.0_pre20261126.ebuild")
		if err := os.WriteFile(path, []byte("EAPI=8\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		if why := a.partnersNotPublishedWith("media-libs/mesa", with); why != "" {
			t.Errorf("refused although the partner is published: %s", why)
		}
	})

	t.Run("meeting at the barrier of this wave, at that version", func(t *testing.T) {
		a := newApplier(t)
		a.pending.Add(PendingUpdate{Package: "dev-util/mesa_clc", NewVersion: "27.0.0_pre20261126", Status: StatusPending})
		a.coupled = newCoupledRun(mesaRun)
		a.coupled.beginWave([][]string{{"media-libs/mesa", "dev-util/mesa_clc"}})
		if why := a.partnersNotPublishedWith("media-libs/mesa", with); why != "" {
			t.Errorf("refused although the partner is published together in this wave: %s", why)
		}
	})

	t.Run("in the run at another version, or with no barrier: refused", func(t *testing.T) {
		a := newApplier(t)
		a.pending.Add(PendingUpdate{Package: "dev-util/mesa_clc", NewVersion: "27.0.0_pre20261127", Status: StatusPending})
		a.coupled = newCoupledRun(mesaRun)
		a.coupled.beginWave([][]string{{"media-libs/mesa", "dev-util/mesa_clc"}})
		if why := a.partnersNotPublishedWith("media-libs/mesa", with); why == "" {
			t.Error("promoted although the partner's candidate is another version")
		}

		b := newApplier(t)
		b.pending.Add(PendingUpdate{Package: "dev-util/mesa_clc", NewVersion: "27.0.0_pre20261126", Status: StatusPending})
		b.coupled = newCoupledRun(mesaRun)
		b.coupled.beginWave(nil)
		if why := b.partnersNotPublishedWith("media-libs/mesa", with); why == "" {
			t.Error("promoted although the partner is applied in another wave, where nothing holds this bump for it")
		}
	})

	t.Run("no longer coupled in packages.toml: refused", func(t *testing.T) {
		a := newApplier(t)
		a.configs = nil
		why := a.partnersNotPublishedWith("media-libs/mesa", with)
		if !strings.Contains(why, "no longer couples") {
			t.Errorf("reason = %q, want the dropped coupling named", why)
		}
	})
}

// The check's row carries a note when the gates ran without a coupled partner,
// so a READY reached that way is never read as an unconditional one.
func TestCheckResult_NotesAProofThatRanWithoutACoupledPartner(t *testing.T) {
	depth := validate.DepthDecision{Depth: validate.DepthPatches}
	plain := checkResult("media-libs/mesa", "27.0.0_pre20261126", &ApplyResult{}, depth, nil)
	if len(plain.Notes) != 0 {
		t.Errorf("notes = %v on a proof that assumed nothing", plain.Notes)
	}
	res := checkResult("media-libs/mesa", "27.0.0_pre20261126", &ApplyResult{PublishedWith: []string{clcCPV}}, depth, nil)
	if len(res.Notes) != 1 || !strings.Contains(res.Notes[0], "without "+clcCPV+" installed") ||
		!strings.Contains(res.Notes[0], "only together with it") {
		t.Errorf("notes = %v, want one naming the partner and the condition", res.Notes)
	}
}

// The reuse decision end to end: a proved tree whose proof ran without a
// coupled partner is not promoted while that partner is unpublished, and is
// promoted as it stands once the partner is in the overlay.
func TestApplierPromote_AProofWithoutItsCoupledPartnerWaitsForIt(t *testing.T) {
	const partner = "media-plugins/gst-plugins-good"
	stage := func(t *testing.T) (*Applier, string, string) {
		t.Helper()
		applier, overlayDir, pkg, _, _ := promoteFixture(t, WithExecCommand(mockExecCommandSuccess))
		applier.configs = map[string]registry.PackageConfig{pkg: {CooldownWith: []string{partner}}}
		stageProvedCandidateScoped(t, applier, overlayDir,
			"DIST gst-plugins-good-1.29.2.tar.xz 200 BLAKE2B 99 SHA512 99\n", "")
		writePublishedManifest(t, overlayDir, "")
		staged, err := validate.StagedTreePath(applier.StagingRoot(), pkg, "1.29.2")
		if err != nil {
			t.Fatal(err)
		}
		rec, err := validate.ReadStageRecord(staged)
		if err != nil {
			t.Fatalf("ReadStageRecord: %v", err)
		}
		rec.PublishedWith = []string{partner + "-1.29.2"}
		if err := validate.WriteStageRecord(staged, rec); err != nil {
			t.Fatalf("WriteStageRecord: %v", err)
		}
		return applier, overlayDir, pkg
	}

	t.Run("partner unpublished", func(t *testing.T) {
		applier, _, pkg := stage(t)
		reuse := applier.reusableStagedTree(pkg, "1.29.2", stagedInputs{}, validate.DepthDecision{Depth: validate.DepthConfigure})
		if reuse.promote || !strings.Contains(reuse.reason, partner+"-1.29.2") {
			t.Errorf("promote=%v reason=%q, want the tree held for its unpublished partner", reuse.promote, reuse.reason)
		}
		result, _ := applier.Apply(t.Context(), pkg)
		if result.Success && result.ValidationSource == ValidationSourceStaged {
			t.Error("the retained tree was promoted although the partner its proof ran without is not published")
		}
	})

	t.Run("partner published", func(t *testing.T) {
		applier, overlayDir, pkg := stage(t)
		createTestEbuildFile(t, overlayDir, partner, "1.29.2")
		result, err := applier.Apply(t.Context(), pkg)
		if err != nil {
			t.Fatalf("Apply: %v", err)
		}
		if !result.Success || result.ValidationSource != ValidationSourceStaged {
			t.Errorf("the proved tree was not promoted once its partner was published: success=%v source=%q err=%v",
				result.Success, result.ValidationSource, result.Error)
		}
	})
}
