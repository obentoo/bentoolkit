package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// The plan is the price the operator confirms, so a patch bump whose patches
// take it to configure is listed, counted and explained there.
func TestPlanValidation_ABuildFilePatchTakesTheBumpToConfigure(t *testing.T) {
	updates := []autoupdate.PendingUpdate{
		{Package: "media-plugins/gst-plugins-opencv", CurrentVersion: "1.28.9", NewVersion: "1.28.10"},
		{Package: "dev-libs/quiet", CurrentVersion: "1.28.5", NewVersion: "1.28.6"},
	}
	plan := planValidation(updates, validate.DefaultDepthPolicy(), nil, nil, func(update autoupdate.PendingUpdate) []string {
		if update.Package == "dev-libs/quiet" {
			return nil
		}
		return []string{"only-" + update.CurrentVersion + ".patch"}
	})

	patched, plain := plan.Entries[0], plan.Entries[1]
	if patched.Depth != "configure" || !strings.Contains(patched.Reason, "only-1.28.9.patch edits a build file") {
		t.Errorf("planned %s %q, want configure because of the patch of the current version", patched.Depth, patched.Reason)
	}
	if plain.Depth != "patches" {
		t.Errorf("a bump without such a patch planned at %s, want patches", plain.Depth)
	}
	if plan.DepthDistribution["configure"] != 1 || plan.DepthDistribution["patches"] != 1 {
		t.Errorf("distribution %v does not count the depths that will run", plan.DepthDistribution)
	}
}

// The check reads those patches from the overlay it was given, not only when
// something hands them over. The run stops at the confirmation: a plan above
// options is not started from a terminal nobody answers.
func TestPendingValidation_ReadsTheBuildFilePatchesOfTheOverlay(t *testing.T) {
	const pkg = "media-plugins/gst-plugins-opencv"
	overlay, configDir := t.TempDir(), t.TempDir()
	for name, body := range map[string]string{
		"gst-plugins-opencv-1.28.9.ebuild": "EAPI=8\nPATCHES=( \"${FILESDIR}\"/${P}-only.patch )\n",
		"files/gst-plugins-opencv-1.28.9-only.patch": "--- a/ext/gtk/meson.build\n+++ b/ext/gtk/meson.build\n" +
			"@@ -1 +1 @@\n-a\n+b\n",
	} {
		path := filepath.Join(overlay, pkg, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	pending, err := autoupdate.NewPendingList(configDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := pending.Add(autoupdate.PendingUpdate{
		Package: pkg, CurrentVersion: "1.28.9", NewVersion: "1.28.10", Status: autoupdate.StatusPending,
	}); err != nil {
		t.Fatal(err)
	}

	auOpts := testAutoupdateOptions()
	auOpts.llm = true
	run := testAutoupdateRun(auOpts)
	run.validate.Policy = validate.DefaultDepthPolicy()
	stdout := captureStdout(t, func() {
		run.runPendingValidation(t.Context(), overlay, configDir,
			[]autoupdate.CheckResult{{Package: pkg, CurrentVersion: "1.28.9", UpstreamVersion: "1.28.10", HasUpdate: true}},
			config.LLMConfig{})
	})
	if !strings.Contains(stdout, "1.28.9 → 1.28.10 at depth configure") {
		t.Errorf("the plan does not take the bump to configure:\n%s", stdout)
	}
}

// A row answers for the depth the runner asked for last. The plan cannot know
// that a coupled partner is missing, nor what a reviewer will propose, and the
// stage record --apply reads is written from the runner's answer. The option
// gate declines in most runs, so it is the asked depth that decides.
func TestValidationRow_IsGradedAgainstTheDepthTheRunnerAskedFor(t *testing.T) {
	options := validate.GateResult{Gate: validate.GateOptions, Outcome: validate.OutcomeSkipped, Reason: "not Meson"}
	patches := validate.GateResult{Gate: validate.GatePatches, Outcome: validate.OutcomePass}
	declined := validate.GateResult{Gate: validate.GateConfigure, Outcome: validate.OutcomeSkipped, Reason: "no sandbox"}
	for name, tc := range map[string]struct {
		planned, asked string
		gates          []validate.GateResult
		want           report.Outcome
	}{
		"a coupled bump gave up the planned configure":    {"configure", "patches", []validate.GateResult{options, patches}, report.Proved},
		"a reviewer raised the plan and the host refused": {"patches", "configure", []validate.GateResult{options, patches, declined}, report.Inconclusive},
		"the runner says nothing, so the plan is graded":  {"configure", "", []validate.GateResult{options, patches}, report.Inconclusive},
	} {
		t.Run(name, func(t *testing.T) {
			row := validationRowFacts(validationPlanEntry{Package: "media-libs/mesa", Depth: tc.planned},
				validate.EbuildResult{DepthRequested: tc.asked, Gates: tc.gates})
			if row.Outcome != tc.want {
				t.Errorf("Outcome = %v, want %v", row.Outcome, tc.want)
			}
		})
	}
}
