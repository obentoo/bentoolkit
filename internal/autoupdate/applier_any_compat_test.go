package autoupdate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

const anyCompatGst = "media-plugins/gst-plugins-qt6"

// anyCompatFixture is media-plugins/gst-plugins-qt6 (python-any-r1) published
// at oldCompat with a staged 1.28.10 at newCompat, under a python3_15 policy.
func anyCompatFixture(t *testing.T, oldCompat, newCompat string) (*Applier, candidatePaths) {
	t.Helper()
	overlay, staged := t.TempDir(), t.TempDir()
	writeRequiredUseFile(t, filepath.Join(overlay, ".autoupdate", "targets.toml"),
		"[required]\npython_targets = [\"python3_15\"]\npython_single_target = [\"python3_15\"]\n")
	ebuild := func(compat string) string {
		return "EAPI=8\nPYTHON_COMPAT=( " + compat + " )\ninherit meson python-any-r1 xdg-utils\nBDEPEND=\"${PYTHON_DEPS}\"\n"
	}
	writeRequiredUseFile(t, filepath.Join(overlay, anyCompatGst, "gst-plugins-qt6-1.28.9.ebuild"), ebuild(oldCompat))
	candPath := filepath.Join(staged, anyCompatGst, "gst-plugins-qt6-1.28.10.ebuild")
	writeRequiredUseFile(t, candPath, ebuild(newCompat))
	return &Applier{overlayPath: overlay}, candidatePaths{staged: true, repoRoot: staged, pkgDir: filepath.Dir(candPath), ebuildPath: candPath}
}

// anyCompatState is the report State of the static gate plus gates, as a check
// records them.
func anyCompatState(t *testing.T, a *Applier, cand candidatePaths, gates []validate.GateResult) report.State {
	t.Helper()
	static, ok := a.requiredUseGate(cand, anyCompatGst, "1.28.10")
	if !ok {
		t.Fatal("no static required-use gate")
	}
	facts := validate.ReportGateFacts(append([]validate.GateResult{static}, gates...), validate.DepthPatches.String())
	return report.StateOf(report.Classify(false, facts), facts)
}

var anyCompatMissing = []string{"dev-lang/python-3.13.18_p1"}

// The 2026-12-13 report: a python-any-r1 PYTHON_COMPAT without python3_15
// read as "install dev-lang/python-3.13.18_p1". The gap the published version
// shares waits like the conda REQUIRED_USE case, and names the ebuild edit.
func TestAnyCompatGapGatesToleratedWaits(t *testing.T) {
	a, cand := anyCompatFixture(t, "python3_{11..13}", "python3_{11..13}")
	gates, ok := a.anyCompatGapGates(cand, anyCompatGst, "1.28.10", validate.DepthPatches, anyCompatMissing)
	if !ok {
		t.Fatal("the PYTHON_COMPAT gap was not recognised")
	}
	if state := anyCompatState(t, a, cand, gates); state != report.Wait {
		t.Fatalf("state = %s, want %s; gates = %+v", state, report.Wait, gates)
	}
	for _, g := range gates {
		if g.Outcome != validate.OutcomeSkipped || g.Declined != validate.DeclineHost {
			t.Fatalf("gate = %+v, want SKIPPED declined by the host", g)
		}
		if !strings.Contains(g.Reason, "widen PYTHON_COMPAT in the ebuild to include python3_15") ||
			!strings.Contains(g.Reason, "python3_11 python3_12 python3_13") {
			t.Errorf("reason %q does not name the ebuild's PYTHON_COMPAT and its fix", g.Reason)
		}
		if strings.Contains(g.Reason, "install dev-lang/python") {
			t.Errorf("reason %q still tells the operator to install an old Python", g.Reason)
		}
	}
}

// A published version that offers python3_15 makes the gap a regression.
func TestAnyCompatGapGatesRegressionFails(t *testing.T) {
	a, cand := anyCompatFixture(t, "python3_{11..15}", "python3_{11..13}")
	gates, ok := a.anyCompatGapGates(cand, anyCompatGst, "1.28.10", validate.DepthPatches, anyCompatMissing)
	if !ok {
		t.Fatal("the PYTHON_COMPAT regression was not recognised")
	}
	last := gates[len(gates)-1]
	if last.Gate != validate.GateRequiredUse || last.Outcome != validate.OutcomeFailed || last.Declined != validate.DeclineCandidate {
		t.Fatalf("last gate = %+v, want a FAILED required-use stamped on the candidate", last)
	}
	if !strings.Contains(last.Reason, "widen PYTHON_COMPAT") {
		t.Errorf("reason %q does not name the fix", last.Reason)
	}
	if state := anyCompatState(t, a, cand, gates); state != report.Human {
		t.Fatalf("state = %s, want %s", state, report.Human)
	}
}

func TestAnyCompatGapGatesLeavesOtherMissingAlone(t *testing.T) {
	a, cand := anyCompatFixture(t, "python3_{11..13}", "python3_{11..13}")
	if gates, ok := a.anyCompatGapGates(cand, anyCompatGst, "1.28.10", validate.DepthPatches, []string{"dev-qt/qtbase-6.12.1"}); ok {
		t.Fatalf("a missing non-interpreter dependency was blamed on PYTHON_COMPAT: %+v", gates)
	}
	noPolicy := &Applier{overlayPath: t.TempDir()}
	if _, ok := noPolicy.anyCompatGapGates(cand, anyCompatGst, "1.28.10", validate.DepthPatches, anyCompatMissing); ok {
		t.Error("an overlay without a policy reworded a missing interpreter")
	}
	cand.ebuildPath = filepath.Join(cand.repoRoot, "nope.ebuild")
	if _, ok := a.anyCompatGapGates(cand, anyCompatGst, "1.28.10", validate.DepthPatches, anyCompatMissing); ok {
		t.Error("an unreadable candidate was reworded")
	}
}
