package validate

import (
	"strings"
	"testing"
)

func TestTargetEnvNote(t *testing.T) {
	if got := TargetEnvNote(nil); got != "" {
		t.Fatalf("note = %q, want none without assignments", got)
	}
	got := TargetEnvNote([]string{"PYTHON_SINGLE_TARGET=python3_14"})
	if !strings.Contains(got, "built with PYTHON_SINGLE_TARGET=python3_14") || !strings.HasPrefix(got, "; ") {
		t.Fatalf("note = %q, want it to name the assignment as a trailing clause", got)
	}
}

// Only a PASS carries the note, like the signing note beside it.
func TestGateForAddsTheTargetNoteToAPassOnly(t *testing.T) {
	r := buildRun{targetNote: TargetEnvNote([]string{"PYTHON_SINGLE_TARGET=python3_14"})}
	pass := r.gateFor(GatePatches, phasePrepare)
	if pass.Outcome == OutcomePass && !strings.Contains(pass.Reason, "python3_14") {
		t.Fatalf("PASS reason = %q, want the target note", pass.Reason)
	}
	if pass.Outcome != OutcomePass && strings.Contains(pass.Reason, "python3_14") {
		t.Fatalf("%s reason = %q, want no target note", pass.Outcome, pass.Reason)
	}
}
