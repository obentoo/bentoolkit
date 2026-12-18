package autoupdate

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// libvirtPythonGates is what a check of dev-python/libvirt-python-12.10.0 at
// depth configure reports when the dependency probe answers with out (exit 1
// when refused): the static gate that passed on 2026-12-02 plus whatever
// hostDependencyGates returns, or nil and false when it lets the build run.
func libvirtPythonGates(t *testing.T, a *Applier, out string, refused bool) ([]validate.GateResult, bool) {
	t.Helper()
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	deps := fakeEmerge(out)
	if refused {
		deps.ExecCommand = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "sh", "-c", `printf %s "$1"; exit 1`, "sh", out)
		}
	}
	declined, stop, _, _ := a.hostDependencyGates(context.Background(),
		stagedCandidateTree(t, "bentoolkit-staging-libvirt-python-12_10_0"),
		"dev-python/libvirt-python", "12.10.0", validate.DepthConfigure, deps)
	gates := []validate.GateResult{{Gate: validate.GateRequiredUse, Outcome: validate.OutcomePass, Reason: "offers every implementation"}}
	return append(gates, declined...), stop
}

func readValidateFixture(t *testing.T, name string) string {
	t.Helper()
	body, err := os.ReadFile("validate/testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// TestHostDependencyGates_ASiblingOnlyDependencyWaits is the 2026-12-02 run:
// libvirt 12.10.0 resolved only from the run's siblings and the probe read
// Portage's `[ebuild  r  U ]` as a reinstall, so the build ran, passed, and the
// bump was published. It must stop the build and wait for its partner.
func TestHostDependencyGates_ASiblingOnlyDependencyWaits(t *testing.T) {
	a := siblingsApplier(t)
	a.siblings.repo = validate.Siblings{CPVs: []string{"app-emulation/libvirt-12.10.0", "dev-python/libvirt-python-12.10.0"}}

	gates, stop := libvirtPythonGates(t, a, readValidateFixture(t, "emerge-sibling-subslot-update.txt"), false)
	if !stop {
		t.Fatal("the build gates were allowed to run although libvirt 12.10.0 is only a candidate of this run")
	}
	if state := proofState(gates, validate.DepthConfigure); state == string(report.Ready) {
		t.Fatalf("state = %s; a bump whose dependency nothing published satisfies is not READY", state)
	}
	if reason := gates[1].Reason; !strings.Contains(reason, "publish and install app-emulation/libvirt-12.10.0 (a candidate of this same run") {
		t.Errorf("reason = %q, want the partner named", reason)
	}
}

// TestHostDependencyGates_NoEbuildForAnOwnDependencyFails: with no sibling
// either, the dependency matches nothing anywhere. That is the candidate's
// defect: a FAILED dependencies gate naming the atom, HUMAN, never promoted.
func TestHostDependencyGates_NoEbuildForAnOwnDependencyFails(t *testing.T) {
	a := siblingsApplier(t)

	gates, stop := libvirtPythonGates(t, a, readValidateFixture(t, "emerge-no-ebuilds-to-satisfy.txt"), true)
	if !stop {
		t.Fatal("the build gates were allowed to run on an unsatisfiable dependency")
	}
	var failed *validate.GateResult
	for i := range gates {
		if gates[i].Gate == validate.GateDependencies {
			failed = &gates[i]
		}
	}
	if failed == nil || failed.Outcome != validate.OutcomeFailed || failed.Declined != validate.DeclineCandidate {
		t.Fatalf("gates = %+v, want a FAILED dependencies gate declined over the candidate", gates)
	}
	for _, want := range []string{"app-emulation/libvirt:0/12.10.0", "app-emulation/libvirt has no such version yet"} {
		if !strings.Contains(failed.Reason, want) {
			t.Errorf("reason = %q, want it to contain %q", failed.Reason, want)
		}
	}
	if ok, why := validate.PromotionDecision(gates, nil); ok {
		t.Errorf("promoted: %s", why)
	}
	if state := proofState(gates, validate.DepthConfigure); state != string(report.Human) {
		t.Errorf("state = %s, want %s", state, report.Human)
	}
}

// TestUnsatisfiableDependencyFailure_IgnoresOtherErrors: any other resolve
// failure keeps its old, undetermined answer.
func TestUnsatisfiableDependencyFailure_IgnoresOtherErrors(t *testing.T) {
	if _, ok := unsatisfiableDependencyFailure("a/b", "1", validate.ErrDependenciesUndetermined); ok {
		t.Error("a plain undetermined resolve was turned into a failure")
	}
}
