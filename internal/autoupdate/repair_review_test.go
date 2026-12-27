package autoupdate

import (
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/repair"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// repairedCheck runs a check whose build fails once and passes after the
// scripted LLM repair, on an applier that publishes only proofs.
func repairedCheck(t *testing.T) (*buildFixHarness, validate.EbuildResult, string) {
	t.Helper()
	h := buildFixFixture(t, &buildFixSpy{result: fixer.BuildFixResult{Summary: "dropped a dead option"}},
		buildRun{output: preparedThenConfigureFails, err: errors.New("exit status 1")},
		buildRun{output: cleanCompile},
	)
	h.applier.validateUnproven = false
	res := h.applier.Validate(t.Context(), h.pkg, validate.DepthCompile)
	staged, err := validate.StagedTreePath(h.applier.StagingRoot(), h.pkg, "1.29.2")
	if err != nil {
		t.Fatal(err)
	}
	return h, res, staged
}

func TestRepairReview_ACheckLeavesARepairedBumpToTheMaintainer(t *testing.T) {
	_, res, staged := repairedCheck(t)

	var review *validate.GateResult
	for i := range res.Gates {
		if res.Gates[i].Gate == validate.GateRepairReview {
			review = &res.Gates[i]
		}
	}
	if review == nil {
		t.Fatalf("no %s gate in %+v", validate.GateRepairReview, res.Gates)
	}
	for _, part := range []string{"dropped a dead option", "diff -ru ", "--apply media-plugins/gst-plugins-qt6"} {
		if !strings.Contains(review.Reason, part) {
			t.Errorf("the reason does not say %q: %s", part, review.Reason)
		}
	}
	if state := proofState(res.Gates, validate.DepthCompile); state != string(report.Human) {
		t.Errorf("the check reports %s, want %s", state, report.Human)
	}

	rec, err := validate.ReadStageRecord(staged)
	if err != nil {
		t.Fatal(err)
	}
	if rec.Repaired != "dropped a dead option" || rec.State != string(report.Ready) || rec.ValidatedDigest == "" {
		t.Errorf("record repaired=%q state=%s digest=%q, want the repair beside a READY proof", rec.Repaired, rec.State, rec.ValidatedDigest)
	}
	for _, g := range rec.Gates {
		if g.Gate == validate.GateRepairReview {
			t.Error("the record holds the review gate, which measures nothing")
		}
	}
	bundle, err := repair.ReadBundle(staged + "/" + repair.BundleFile)
	if err != nil || bundle.Stage != "gate:"+validate.GateRepairReview {
		t.Errorf("bundle stage=%q err=%v, want one --repair can work from", bundle.Stage, err)
	}
}

func TestRepairReview_OnlyAnApplyThatNamesThePackagePublishes(t *testing.T) {
	h, _, _ := repairedCheck(t)

	batch, err := h.applier.Apply(t.Context(), h.pkg)
	if err != nil || batch.Success || !batch.Unproven || !batch.NeedsReview {
		t.Fatalf("batch: success=%v unproven=%v review=%v err=%v, want it left for review", batch.Success, batch.Unproven, batch.NeedsReview, err)
	}
	if strings.Contains(batch.UnprovenReason, "--check") || !strings.Contains(batch.UnprovenReason, "--apply "+h.pkg) {
		t.Errorf("the refusal names the wrong next step: %s", batch.UnprovenReason)
	}
	published, err := publishedCandidate(h.applier.overlayPath, h.pkg, "1.29.2")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(published.ebuildPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("an unread repair was published (stat: %v)", err)
	}

	WithApplierRepairsReviewed()(h.applier)
	named, err := h.applier.Apply(t.Context(), h.pkg)
	if err != nil || !named.Success {
		t.Fatalf("named: success=%v err=%v reason=%s", named.Success, err, named.UnprovenReason)
	}
	if !named.Fixed || named.FixSummary != "dropped a dead option" {
		t.Errorf("the published result does not name the repair: fixed=%v summary=%q", named.Fixed, named.FixSummary)
	}
	if h.runs != 2 {
		t.Errorf("the build ran %d times, want the check's two and none in an apply", h.runs)
	}
}

func TestUnpublishedOutcome_ARepairToReviewWaits(t *testing.T) {
	out := unpublishedOutcome("app-misc/foo", validate.EbuildResult{},
		&ApplyResult{Unproven: true, NeedsReview: true, UnprovenReason: "read the repair"}, nil)
	if out == nil || out.Status != ReviveWaiting || out.Detail != "read the repair" {
		t.Errorf("outcome = %+v, want the revived bump waiting, not failed and undone", out)
	}
}
