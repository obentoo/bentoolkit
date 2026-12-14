package autoupdate

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// The apply half of the 2026-12-13 libreoffice-l10n fix: a patches pass does
// not publish a bump whose option gate could not choose its archive.
func TestRefuseUndetermined(t *testing.T) {
	reason := "cannot tell which of 180 distfiles in /d belongs to version 27.2.0.0_beta1: a, b"
	gates := []validate.GateResult{
		{Gate: validate.GateOptions, Outcome: validate.OutcomeSkipped, Reason: reason, Undetermined: true},
		{Gate: validate.GatePatches, Outcome: validate.OutcomePass},
	}
	err := refuseUndetermined(gates, "app-office/libreoffice-l10n@testing", "27.2.0.0_beta1")
	if err == nil {
		t.Fatal("an undetermined option gate was promoted")
	}
	for _, want := range []string{"not promoted", "options gate", "27.2.0.0_beta1", reason} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("refusal %q lacks %q", err, want)
		}
	}

	if stage, failure := checkFailure(gates, false); stage != "gate:options" || failure != reason {
		t.Errorf("checkFailure = %q, %q; want the option gate and its reason for the repair bundle", stage, failure)
	}

	gates[0].Undetermined = false
	if err := refuseUndetermined(gates, "app-office/libreoffice-l10n@testing", "27.2.0.0_beta1"); err != nil {
		t.Errorf("an ordinary SKIPPED was refused: %v", err)
	}
}
