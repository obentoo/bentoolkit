package autoupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

const requiredUsePolicy = "[required]\npython_single_target = [\"python3_15\"]\n"

func writeRequiredUseFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// requiredUseFixture builds a published overlay holding vim at oldCompat and a
// staged candidate at newCompat, and returns the applier and the candidate.
func requiredUseFixture(t *testing.T, policy, oldCompat, newCompat string) (*Applier, candidatePaths) {
	t.Helper()
	overlay, staged := t.TempDir(), t.TempDir()
	if policy != "" {
		writeRequiredUseFile(t, filepath.Join(overlay, ".autoupdate", "targets.toml"), policy)
	}
	ebuild := func(compat string) string {
		return "EAPI=8\nPYTHON_COMPAT=( " + compat + " )\ninherit python-single-r1\n"
	}
	writeRequiredUseFile(t, filepath.Join(overlay, "app-editors/vim/vim-9.2.1275.ebuild"), ebuild(oldCompat))
	candPath := filepath.Join(staged, "app-editors/vim/vim-9.2.1302.ebuild")
	writeRequiredUseFile(t, candPath, ebuild(newCompat))
	return &Applier{overlayPath: overlay}, candidatePaths{staged: true, repoRoot: staged, pkgDir: filepath.Dir(candPath), ebuildPath: candPath}
}

func TestRequiredUseGateFailsOnRegression(t *testing.T) {
	a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_{12..15}", "python3_{12..14}")
	res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
	if !ok || res.Gate != validate.GateRequiredUse || res.Outcome != validate.OutcomeFailed || res.Declined != validate.DeclineCandidate {
		t.Fatalf("gate = %+v, want a FAILED required-use stamped on the candidate", res)
	}
	if len(res.Findings) != 1 || res.Findings[0].Severity != validate.SeverityError {
		t.Fatalf("findings = %+v, want one error", res.Findings)
	}
	if promoted, _ := validate.PromotionDecision([]validate.GateResult{res}, nil); promoted {
		t.Fatal("PromotionDecision promoted a candidate the required-use gate failed")
	}
}

func TestRequiredUseGateWarnsOnPreexistingGap(t *testing.T) {
	a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_{12..14}", "python3_{12..14}")
	res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
	if !ok || res.Outcome != validate.OutcomePass || len(res.Findings) != 1 || res.Findings[0].Severity != validate.SeverityWarning {
		t.Fatalf("gate = %+v, want PASS with one warning", res)
	}
}

func TestRequiredUseGatePasses(t *testing.T) {
	a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_{12..14}", "python3_{12..15}")
	res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
	if !ok || res.Outcome != validate.OutcomePass || len(res.Findings) != 0 {
		t.Fatalf("gate = %+v, want a clean PASS", res)
	}
}

func TestRequiredUseGateAbsentWithoutPolicy(t *testing.T) {
	a, cand := requiredUseFixture(t, "", "python3_15", "python3_12")
	if res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302"); ok {
		t.Fatalf("gate = %+v, want none without a policy", res)
	}
}

func TestRequiredUseGateSkips(t *testing.T) {
	t.Run("broken policy", func(t *testing.T) {
		a, cand := requiredUseFixture(t, "[required\n", "python3_15", "python3_15")
		res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
		if !ok || res.Outcome != validate.OutcomeSkipped || res.Reason == "" {
			t.Fatalf("gate = %+v, want a SKIPPED with a reason", res)
		}
	})
	t.Run("unreadable compat", func(t *testing.T) {
		a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_15", "${X}")
		res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
		if !ok || res.Outcome != validate.OutcomeSkipped {
			t.Fatalf("gate = %+v, want SKIPPED", res)
		}
	})
	t.Run("missing candidate", func(t *testing.T) {
		a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_15", "python3_15")
		cand.ebuildPath = filepath.Join(cand.repoRoot, "nope.ebuild")
		res, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
		if !ok || res.Outcome != validate.OutcomeSkipped {
			t.Fatalf("gate = %+v, want SKIPPED", res)
		}
	})
}

// requiredUseRefusal is the error a pretend resolve returns when emerge
// refuses REQUIRED_USE.
func requiredUseRefusal(constraints ...string) error {
	return fmt.Errorf("%w: %w", validate.ErrDependenciesUndetermined, &validate.RequiredUseError{Constraints: constraints})
}

const refusedSingleTarget = "python? ( exactly-one-of ( python_single_target_python3_12 python_single_target_python3_13 python_single_target_python3_14 ) )"

// requiredUseGates returns the static gate and the resolve answer together, as
// a check records them, with the State the report derives from both.
func requiredUseGates(t *testing.T, a *Applier, cand candidatePaths, err error) ([]validate.GateResult, report.State) {
	t.Helper()
	static, ok := a.requiredUseGate(cand, "app-editors/vim", "9.2.1302")
	if !ok {
		t.Fatal("no static required-use gate")
	}
	resolved, ok := a.requiredUseResolveFailure(cand, "app-editors/vim", "9.2.1302", validate.DepthCompile, err)
	if !ok {
		t.Fatal("the refusal was not read as REQUIRED_USE")
	}
	gates := append([]validate.GateResult{static}, resolved...)
	facts := validate.ReportGateFacts(gates, validate.DepthCompile.String())
	return gates, report.StateOf(report.Classify(false, facts), facts)
}

func requiredUseOutcomes(gates []validate.GateResult) []validate.Outcome {
	var outcomes []validate.Outcome
	for _, g := range gates {
		if g.Gate == validate.GateRequiredUse {
			outcomes = append(outcomes, g.Outcome)
		}
	}
	return outcomes
}

// A gap the published versions share (torchcodec 1.0.0, 2026-12-03) is the
// host's to wait on, not the candidate's to repair: no FAILED, no candidate
// decline, one required-use gate, and the reason names the gap.
func TestRequiredUseResolveFailureToleratedGapWaits(t *testing.T) {
	a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_{12..14}", "python3_{12..14}")
	gates, state := requiredUseGates(t, a, cand, requiredUseRefusal(refusedSingleTarget))

	if state != report.Wait {
		t.Fatalf("state = %s, want %s; gates = %+v", state, report.Wait, gates)
	}
	if got := requiredUseOutcomes(gates); len(got) != 1 || got[0] != validate.OutcomePass {
		t.Fatalf("required-use outcomes = %v, want the static PASS alone", got)
	}
	for _, g := range gates[1:] {
		if g.Outcome != validate.OutcomeSkipped || g.Declined != validate.DeclineHost {
			t.Fatalf("gate = %+v, want SKIPPED declined by the host", g)
		}
		if !strings.Contains(g.Reason, "python_single_target: missing python3_15") {
			t.Fatalf("reason = %q, want it to name the tolerated gap", g.Reason)
		}
		if !strings.Contains(g.Reason, "add python3_15 to PYTHON_COMPAT in the ebuild") {
			t.Fatalf("reason = %q, want it to name the ebuild edit", g.Reason)
		}
	}
	if stage, _ := checkFailure(gates, false); stage != "check" {
		t.Fatalf("checkFailure stage = %q, want no gate a repair session could act on", stage)
	}
}

// A gap a published version fills is a regression: the refusal still fails the
// candidate.
func TestRequiredUseResolveFailureRegressionFails(t *testing.T) {
	a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_{12..15}", "python3_{12..14}")
	gates, state := requiredUseGates(t, a, cand, requiredUseRefusal(refusedSingleTarget))

	if state != report.Human {
		t.Fatalf("state = %s, want %s", state, report.Human)
	}
	last := gates[len(gates)-1]
	if last.Gate != validate.GateRequiredUse || last.Outcome != validate.OutcomeFailed || last.Declined != validate.DeclineCandidate {
		t.Fatalf("last gate = %+v, want a FAILED required-use stamped on the candidate", last)
	}
}

// A refusal on a required group the tolerated gaps do not cover is not
// explained by them, so it still fails.
func TestRequiredUseResolveFailureUnexplainedGroupFails(t *testing.T) {
	policy := requiredUsePolicy + "lua_single_target = [\"lua5-4\"]\n"
	a, cand := requiredUseFixture(t, policy, "python3_{12..14}", "python3_{12..14}")
	gates, _ := requiredUseGates(t, a, cand, requiredUseRefusal(refusedSingleTarget, "lua? ( exactly-one-of ( lua_single_target_lua5-1 ) )"))
	if got := requiredUseOutcomes(gates); len(got) != 2 || got[1] != validate.OutcomeFailed {
		t.Fatalf("required-use outcomes = %v, want the refusal FAILED", got)
	}
}

func TestRequiredUseResolveFailure(t *testing.T) {
	// No gap at all: the static check foresaw nothing, so the refusal is the
	// candidate's, as it always was.
	a, cand := requiredUseFixture(t, requiredUsePolicy, "python3_15", "python3_15")

	gates, ok := a.requiredUseResolveFailure(cand, "app-editors/vim", "9.2.1302", validate.DepthCompile,
		requiredUseRefusal("python? ( exactly-one-of ( python_single_target_python3_12 ) )", "images? ( !minimal )"))
	last := gates[len(gates)-1]
	if !ok || last.Outcome != validate.OutcomeFailed || len(last.Findings) != 1 {
		t.Fatalf("result = %+v, want FAILED naming only the policy's constraint", gates)
	}
	if _, ok := a.requiredUseResolveFailure(cand, "app-editors/vim", "9.2.1302", validate.DepthCompile, requiredUseRefusal("images? ( !minimal )")); ok {
		t.Error("a constraint outside the policy was blamed on the candidate")
	}
	if _, ok := a.requiredUseResolveFailure(cand, "app-editors/vim", "9.2.1302", validate.DepthCompile, errors.New("emerge: not found")); ok {
		t.Error("a resolve that merely failed was read as REQUIRED_USE")
	}
	noPolicy := &Applier{overlayPath: t.TempDir()}
	if _, ok := noPolicy.requiredUseResolveFailure(cand, "app-editors/vim", "9.2.1302", validate.DepthCompile, requiredUseRefusal("python_single_target_python3_12")); ok {
		t.Error("an overlay without a policy failed a candidate")
	}

	// An unreadable candidate tolerates nothing.
	cand.ebuildPath = filepath.Join(cand.repoRoot, "nope.ebuild")
	if got := a.toleratedGaps(nil, cand, "app-editors/vim"); got != nil {
		t.Errorf("toleratedGaps = %v, want nil for an unreadable candidate", got)
	}
}
