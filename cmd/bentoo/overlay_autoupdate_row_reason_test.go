package main

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// TestRowReason_NamesTheGateThatStoppedTheBump reproduces the 2026-11-13
// report, where every row read as the `options` gate's skip although the bump
// was stopped further on. A failed gate with no findings, and a skip at a
// deeper gate, must reach the row, each named by its gate.
func TestRowReason_NamesTheGateThatStoppedTheBump(t *testing.T) {
	entry := validationPlanEntry{Package: "app-misc/demo", Version: "2.0", Depth: "configure", Reason: "minor bump"}
	optionsSkip := validate.GateResult{Gate: validate.GateOptions, Outcome: validate.OutcomeSkipped, Reason: "no meson_options.txt to compare"}

	failed := validate.EbuildResult{Gates: []validate.GateResult{
		optionsSkip,
		{Gate: validate.GateConfigure, Outcome: validate.OutcomeFailed, Reason: "configure died: dependency 'qt6' not found"},
	}}
	if got := rowReason(report.Errored, failed, entry); !strings.Contains(got, "qt6") {
		t.Errorf("an errored row reads %q; the failed gate's reason is missing", got)
	}

	skipped := validate.EbuildResult{Gates: []validate.GateResult{
		optionsSkip,
		{Gate: validate.GateConfigure, Outcome: validate.OutcomeSkipped, Reason: "this host does not hold the build dependencies"},
	}}
	got := rowReason(report.Inconclusive, skipped, entry)
	for _, want := range []string{"meson_options", "build dependencies"} {
		if !strings.Contains(got, want) {
			t.Errorf("a skipped row reads %q; it does not carry %q", got, want)
		}
	}
}

// The 2026-12-10 report opened every row of a cargo or prebuilt package with
// two sentences about Meson, and the reason the bump waited came third. A gate
// that does not apply to the package says nothing in the row unless nothing
// else explains it, and the gate that stopped the bump comes first.
func TestRowReason_LeavesOutGatesThatDoNotApply(t *testing.T) {
	entry := validationPlanEntry{Package: "dev-util/goose", Version: "1.63.0", Depth: "patches", Reason: "minor bump"}
	optionsNA := validate.GateResult{Gate: validate.GateOptions, Outcome: validate.OutcomeSkipped, NotApplicable: true,
		Reason: "goose-1.63.0.tar.gz: build system undetermined, but cargo was found"}
	reviewNA := validate.GateResult{Gate: validate.GateReview, Outcome: validate.OutcomeSkipped, NotApplicable: true,
		Reason: "the candidate archive goose-1.63.0.tar.gz is built with cargo, not Meson"}
	const hostReason = "this host does not hold the build dependencies of dev-util/goose-1.63.0"
	patchesSkip := validate.GateResult{Gate: validate.GatePatches, Outcome: validate.OutcomeSkipped, Reason: hostReason}

	t.Run("a waiting row states only the gate that stopped it", func(t *testing.T) {
		result := validate.EbuildResult{Gates: []validate.GateResult{optionsNA, reviewNA, patchesSkip}}
		if got := rowReason(report.Inconclusive, result, entry); got != hostReason {
			t.Errorf("rowReason() = %q, want %q alone", got, hostReason)
		}
	})

	t.Run("a proved row never falls back to them", func(t *testing.T) {
		result := validate.EbuildResult{Gates: []validate.GateResult{
			optionsNA, reviewNA, {Gate: validate.GatePatches, Outcome: validate.OutcomePass},
		}}
		if got := rowReason(report.Proved, result, entry); got != entry.Reason {
			t.Errorf("rowReason() = %q, want the plan's reason %q", got, entry.Reason)
		}
	})

	t.Run("a row nothing else explains still states them", func(t *testing.T) {
		result := validate.EbuildResult{Gates: []validate.GateResult{optionsNA, reviewNA}}
		got := rowReason(report.Inconclusive, result, entry)
		for _, want := range []string{"options: goose-1.63.0.tar.gz", "review: the candidate archive"} {
			if !strings.Contains(got, want) {
				t.Errorf("rowReason() = %q; it does not carry %q", got, want)
			}
		}
	})

	t.Run("a gate that ran and has something to say comes after the actionable one", func(t *testing.T) {
		same := validate.GateResult{Gate: validate.GateReview, Outcome: validate.OutcomeSkipped,
			Reason: "versions 1.0 and 2.0 declare the same build options"}
		result := validate.EbuildResult{Gates: []validate.GateResult{optionsNA, same, patchesSkip}}
		want := "patches: " + hostReason + "; review: " + same.Reason
		if got := rowReason(report.Inconclusive, result, entry); got != want {
			t.Errorf("rowReason() = %q, want %q", got, want)
		}
	})
}
