package autoupdate

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// The 2026-12-13 run: dev-python/openai 3.66.0 -> 3.68.0, and two dependents
// that need the new openai, sci-ml/amd-gaia 0.27.2 -> 0.28.0 and
// app-misc/hermes-agent 1.0.0 -> 1.0.3.
const (
	openaiCPV    = "dev-python/openai-3.68.0"
	openaiReason = "this host does not hold the build dependencies of dev-python/openai-3.68.0, so no build phase was run; " +
		"install dev-python/anyio-4.16.0, dev-python/httpx-0.29.0 to validate it here"
	gaiaReason = "this host does not hold the build dependencies of sci-ml/amd-gaia-0.28.0, so no build phase was run; " +
		"install dev-python/anyio-4.16.0, dev-python/httpx-0.29.0, dev-python/tavily-python-0.8.5 and publish and install " +
		openaiCPV + " (a candidate of this same run, so not published yet) first to validate it here"
	hermesReason = "this host does not hold the build dependencies of app-misc/hermes-agent-1.0.3, so no build phase was run; " +
		"publish and install " + openaiCPV + " (a candidate of this same run, so not published yet) first to validate it here"
)

var openaiRun = []PendingUpdate{
	{Package: "dev-python/openai", NewVersion: "3.68.0"},
	{Package: "sci-ml/amd-gaia", NewVersion: "0.28.0"},
	{Package: "app-misc/hermes-agent", NewVersion: "1.0.3"},
}

// openaiApplier is an applier over an overlay holding the three packages at
// their current versions, with a staging root, as the run's applier was.
func openaiApplier(t *testing.T) *Applier {
	t.Helper()
	overlay := t.TempDir()
	for path, body := range map[string]string{
		"profiles/repo_name":                              "bentoo\n",
		"eclass/x.eclass":                                 "# eclass\n",
		"dev-python/openai/openai-3.66.0.ebuild":          "EAPI=8\n",
		"sci-ml/amd-gaia/amd-gaia-0.27.2.ebuild":          "EAPI=8\nRDEPEND=\">=dev-python/openai-3.66.0\"\n",
		"app-misc/hermes-agent/hermes-agent-1.0.0.ebuild": "EAPI=8\nRDEPEND=\">=dev-python/openai-3.66.0\"\n",
	} {
		full := filepath.Join(overlay, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return &Applier{overlayPath: overlay, stagingRoot: t.TempDir(), siblings: &siblingsState{}}
}

// TestSameRunDependencyGate_ALowDepthBumpWaitsOnAnUnpublishedSibling: a bump
// whose depth runs no build gate still resolves, and a dependency on another
// candidate of this run declines it over the host, naming that candidate. The
// runtime dependency this host merely lacks (anyio) is not a reason to wait.
func TestSameRunDependencyGate_ALowDepthBumpWaitsOnAnUnpublishedSibling(t *testing.T) {
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	a := openaiApplier(t)
	release := a.StageRunSiblings(openaiRun)
	defer release()
	repo := a.resolveScope().Siblings

	out := "[ebuild  N    ] dev-python/anyio-4.16.0::gentoo\n" +
		"[ebuild  N    ] " + openaiCPV + "::" + repo.Name() + "\n" +
		"[ebuild  N    ] sci-ml/amd-gaia-0.28.0\n"
	gate, waits := a.sameRunDependencyGate(context.Background(), stagedCandidateTree(t, "bentoolkit-staging-amd-gaia-0_28_0"),
		"sci-ml/amd-gaia", "0.28.0", fakeEmerge(out))
	if !waits {
		t.Fatal("the bump was not held for the unpublished same-run openai")
	}
	if gate.Gate != validate.GateDependencies || gate.Outcome != validate.OutcomeSkipped || gate.Declined != validate.DeclineHost || !gate.Undetermined {
		t.Errorf("gate = %+v, want a host-declined, undetermined dependencies skip", gate)
	}
	if !strings.Contains(gate.Reason, "depends on "+openaiCPV+" (a candidate of this same run") || strings.Contains(gate.Reason, "anyio") {
		t.Errorf("reason = %q, want openai named as a same-run candidate and anyio left out", gate.Reason)
	}

	// The fetch (depth none) or option (depth options) pass beside it no longer
	// proves the bump: it waits, so --apply refuses its record.
	for _, tc := range []struct {
		depth validate.Depth
		pass  string
	}{{validate.DepthNone, validate.GateFetch}, {validate.DepthOptions, validate.GateOptions}} {
		gates := []validate.GateResult{{Gate: tc.pass, Outcome: validate.OutcomePass}, gate}
		if got := proofState(gates, tc.depth); got != string(report.Wait) {
			t.Errorf("depth %s: state = %s, want WAIT", tc.depth, got)
		}
		if got := proofState(gates[:1], tc.depth); got != string(report.Ready) {
			t.Errorf("depth %s without the gate: state = %s, want READY (the control)", tc.depth, got)
		}
	}
}

// TestSameRunDependencyGate_NothingToSay: a coupled partner (published with the
// bump by the coupled barrier), a dependency the host only lacks, an
// unanswered resolve and a run with no siblings add no gate.
func TestSameRunDependencyGate_NothingToSay(t *testing.T) {
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	tree := func(t *testing.T) candidatePaths {
		return stagedCandidateTree(t, "bentoolkit-staging-hermes-agent-1_0_3")
	}

	t.Run("coupled partner", func(t *testing.T) {
		a := openaiApplier(t)
		a.configs = map[string]registry.PackageConfig{
			"app-misc/hermes-agent": {CooldownWith: []string{"dev-python/openai"}},
			"dev-python/openai":     {CooldownWith: []string{"app-misc/hermes-agent"}},
		}
		release := a.StageRunSiblings(openaiRun)
		defer release()
		out := "[ebuild  N    ] " + openaiCPV + "::" + a.resolveScope().Siblings.Name() + "\n"
		if gate, waits := a.sameRunDependencyGate(context.Background(), tree(t), "app-misc/hermes-agent", "1.0.3", fakeEmerge(out)); waits {
			t.Errorf("a coupled partner held the bump: %+v", gate)
		}
	})
	t.Run("host lacks it", func(t *testing.T) {
		a := openaiApplier(t)
		release := a.StageRunSiblings(openaiRun)
		defer release()
		out := "[ebuild  N    ] dev-python/openai-3.66.0::bentoo\n"
		if gate, waits := a.sameRunDependencyGate(context.Background(), tree(t), "app-misc/hermes-agent", "1.0.3", fakeEmerge(out)); waits {
			t.Errorf("a published dependency the host lacks held the bump: %+v", gate)
		}
	})
	t.Run("resolve fails", func(t *testing.T) {
		a := openaiApplier(t)
		release := a.StageRunSiblings(openaiRun)
		defer release()
		if gate, waits := a.sameRunDependencyGate(context.Background(), candidatePaths{staged: true, repoRoot: filepath.Join(t.TempDir(), "gone")},
			"app-misc/hermes-agent", "1.0.3", fakeEmerge("")); waits {
			t.Errorf("an unanswered resolve held the bump: %+v", gate)
		}
	})
	t.Run("no siblings", func(t *testing.T) {
		a := openaiApplier(t)
		if gate, waits := a.sameRunDependencyGate(context.Background(), tree(t), "app-misc/hermes-agent", "1.0.3", fakeEmerge("")); waits {
			t.Errorf("a run without siblings held the bump: %+v", gate)
		}
	})
}

// waitResult is a check result whose build gates were declined over the host
// with reason, at depth patches.
func waitResult(pkg, version, reason string) validate.EbuildResult {
	return validate.EbuildResult{Package: pkg, Version: version, DepthRequested: validate.DepthPatches.String(),
		Gates: hostDeclinedGates(validate.DepthPatches, reason)}
}

// TestChainSameRunWaits_TheDependentNamesWhyItsDependencyWaits is the
// 2026-12-13 table: openai WAIT on its own build dependencies, and both
// dependents naming openai as a same-run candidate now say it is WAIT too, and
// why, so nobody expects the apply to publish it.
func TestChainSameRunWaits_TheDependentNamesWhyItsDependencyWaits(t *testing.T) {
	results := []validate.EbuildResult{
		waitResult("dev-python/openai", "3.68.0", openaiReason),
		waitResult("sci-ml/amd-gaia", "0.28.0", gaiaReason),
		waitResult("app-misc/hermes-agent", "1.0.3", hermesReason),
	}
	got := ChainSameRunWaits(results)

	if reason := got[0].Gates[0].Reason; reason != openaiReason {
		t.Errorf("openai names no same-run candidate, yet its reason changed: %q", reason)
	}
	want := openaiCPV + " is itself WAIT in this run, so --apply does not publish it either: " + openaiReason
	for _, i := range []int{1, 2} {
		for _, gate := range got[i].Gates {
			if !strings.Contains(gate.Reason, want) {
				t.Errorf("%s: reason = %q, want the chain %q", got[i].Package, gate.Reason, want)
			}
		}
	}
	if strings.Contains(results[1].Gates[0].Reason, "is itself") {
		t.Error("the input results were modified")
	}
}

// TestChainSameRunWaits_AReadyDependencyPointsAtTheNextStep: openai proven in
// the same run is published by --apply; the dependent still waits for it to be
// installed, and says so.
func TestChainSameRunWaits_AReadyDependencyPointsAtTheNextStep(t *testing.T) {
	ready := validate.EbuildResult{Package: "dev-python/openai", Version: "3.68.0", DepthRequested: validate.DepthPatches.String(),
		Gates: []validate.GateResult{{Gate: validate.GatePatches, Outcome: validate.OutcomePass}}}
	got := ChainSameRunWaits([]validate.EbuildResult{ready, waitResult("app-misc/hermes-agent", "1.0.3", hermesReason)})
	if reason := got[1].Gates[0].Reason; !strings.Contains(reason, openaiCPV+" is READY in this run: --apply publishes it, then install it and check this bump again") {
		t.Errorf("reason = %q, want the READY dependency's next step", reason)
	}
}

// TestNamesCandidate_WholeVersionsOnly: a longer version of the same package
// is not the candidate.
func TestNamesCandidate_WholeVersionsOnly(t *testing.T) {
	for reason, want := range map[string]bool{
		"publish and install dev-python/openai-3.68.0 (a candidate":             true,
		"publish and install dev-python/openai-3.68.0, sci-ml/x-1 (a candidate": true,
		"depends on dev-python/openai-3.68.0":                                   true,
		"publish and install dev-python/openai-3.68.0_rc1 (a candidate":         false,
		"publish and install dev-python/openai-3.68.0-r1 (a candidate":          false,
		"publish and install xdev-python/openai-3.68.0 (a candidate":            false,
	} {
		if got := namesCandidate(reason, openaiCPV); got != want {
			t.Errorf("namesCandidate(%q) = %v, want %v", reason, got, want)
		}
	}
}
