package main

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// A graduation target is planned right after its candidate, flagged so the
// runner validates it through ValidateGraduation, and its reason says what it
// is. Updates without one plan exactly as before.
func TestPlanValidation_GraduationFollowsItsCandidate(t *testing.T) {
	updates := []autoupdate.PendingUpdate{
		{Package: "dev-libs/plain", CurrentVersion: "1.0", NewVersion: "1.1"},
		{Package: "media-libs/mesa", CurrentVersion: "27.0.0_pre20261204", NewVersion: "27.0.0_pre20261205",
			GraduateVersion: "27.0.0_pre20261128"},
	}
	graduations := []autoupdate.PendingUpdate{
		{Package: "media-libs/mesa", CurrentVersion: "27.0.0_pre20261120", NewVersion: "27.0.0_pre20261128"},
	}

	planned, marks := withGraduations(updates, graduations)
	plan := planValidation(planned, validate.DepthPolicy{}, nil, nil, nil)
	plan.markGraduations(marks)

	if len(plan.Entries) != 3 {
		t.Fatalf("entries = %+v, want the two candidates and one graduation", plan.Entries)
	}
	for i, want := range []struct {
		pkg, version string
		graduation   bool
	}{
		{"dev-libs/plain", "1.1", false},
		{"media-libs/mesa", "27.0.0_pre20261205", false},
		{"media-libs/mesa", "27.0.0_pre20261128", true},
	} {
		e := plan.Entries[i]
		if e.Package != want.pkg || e.Version != want.version || e.Graduation != want.graduation {
			t.Errorf("entry %d = %s %s graduation=%v, want %s %s graduation=%v", i, e.Package, e.Version, e.Graduation,
				want.pkg, want.version, want.graduation)
		}
		if got := strings.HasPrefix(e.Reason, "graduation target of the cooldown"); got != want.graduation {
			t.Errorf("entry %d reason = %q", i, e.Reason)
		}
	}
	if plan.Entries[2].From != "27.0.0_pre20261120" {
		t.Errorf("the graduation starts from %q, want the line's unmasked version", plan.Entries[2].From)
	}

	if same, marks := withGraduations(updates, nil); len(same) != len(updates) || marks != nil {
		t.Errorf("without graduations the plan input changed: %+v %v", same, marks)
	}
}
