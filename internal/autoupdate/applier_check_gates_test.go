package autoupdate

import (
	"errors"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// TestABuildFailureTheGatesAttributedIsReportedOnce: qemu 11.2.0's repair
// re-validation on 2026-12-18 printed "patches FAILED", "configure SKIPPED"
// and a synthetic "configure FAILED" for the same broken patch. The gates
// already said where the build stopped, so nothing is appended.
func TestABuildFailureTheGatesAttributedIsReportedOnce(t *testing.T) {
	buildGates := []validate.GateResult{
		{Gate: validate.GatePatches, Outcome: validate.OutcomeFailed, Reason: "hunk 1 FAILED"},
		{Gate: validate.GateConfigure, Outcome: validate.OutcomeSkipped, Reason: "not reached"},
	}
	gates := appendBuildGates(nil, buildGates, errors.New("exit status 1"), "app-emulation/qemu", "11.2.0", validate.DepthConfigure)
	if len(gates) != 2 {
		t.Fatalf("got %d gates, want the 2 the build reported: %+v", len(gates), gates)
	}
	if gates[1].Gate != validate.GateConfigure || gates[1].Outcome != validate.OutcomeSkipped {
		t.Errorf("configure = %s, want it left SKIPPED behind the failed patches", gates[1].Outcome)
	}
}

// TestAnUnattributedBuildFailureReplacesTheSkippedGate: when no gate failed,
// the synthetic FAILED takes the place of the SKIPPED entry for its own gate
// instead of being listed beside it.
func TestAnUnattributedBuildFailureReplacesTheSkippedGate(t *testing.T) {
	earlier := []validate.GateResult{{Gate: "fetch", Outcome: validate.OutcomePass}}
	buildGates := []validate.GateResult{
		{Gate: validate.GatePatches, Outcome: validate.OutcomePass},
		{Gate: validate.GateConfigure, Outcome: validate.OutcomeSkipped, Reason: "not reached"},
	}
	gates := appendBuildGates(earlier, buildGates, errors.New("exit status 1"), "app-emulation/qemu", "11.2.0", validate.DepthConfigure)
	if len(gates) != 3 {
		t.Fatalf("got %d gates, want 3: %+v", len(gates), gates)
	}
	if gates[2].Gate != validate.GateConfigure || gates[2].Outcome != validate.OutcomeFailed {
		t.Errorf("last gate = %s %s, want configure FAILED", gates[2].Gate, gates[2].Outcome)
	}
}

// TestABuildFailureWithoutGatesStillFails: no gate reported at all, the
// synthetic FAILED is the whole story.
func TestABuildFailureWithoutGatesStillFails(t *testing.T) {
	gates := appendBuildGates(nil, nil, errors.New("exit status 1"), "app-emulation/qemu", "11.2.0", validate.DepthConfigure)
	if len(gates) != 1 || gates[0].Outcome != validate.OutcomeFailed {
		t.Fatalf("got %+v, want one FAILED gate", gates)
	}
}
