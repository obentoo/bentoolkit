package main

// Authored for story 047, sub-task 8.2 — S047-R5.1, S047-R5.2, S047-R5.3,
// S047-R3.3.
//
// The ENVELOPE, on a machine with no reviewer: what reaches `complete` and
// `not_evaluated`, the pair of fields a machine reads to decide whether the
// document may be acted on.
//
// Both directions are here on purpose. A pair refused because its versions
// differ is the content check's design, so it is named as not compared and
// leaves the run complete; and `--no-review` is the operator narrowing the
// run, and a choice is not a shortfall either (S047-R5.3).
//
// Reused rather than restated: reviewDirProvider and writeReviewEbuild come
// from overlay_compare_review_test.go.

import (
	"path/filepath"
	"testing"

	"github.com/obentoo/bentoolkit/internal/gentoo/repo"

	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/common/report"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// refusalFixture compares the packages named by locals against an upstream that
// carries versions, and returns the finished report with the provider and
// options it came from — the same three values runCompare holds.
//
// Every package is written on both sides with the version each side declares,
// so a pair whose two versions differ is refused by the content check for the
// reason S047-R3.3 names and not because a file is missing.
func refusalFixture(t *testing.T, locals map[string]string, upstream map[string]string) (*overlay.CompareReport, provider.Provider, overlay.CompareOptions) {
	t.Helper()
	t.Setenv("HOME", t.TempDir())

	const body = "EAPI=8\ninherit ecm\n"
	overlayRoot, upstreamRoot := t.TempDir(), t.TempDir()
	versions := map[string][]string{}
	var packages []repo.PackageInfo
	divergence := map[string]overlay.Divergence{}

	for atom, local := range locals {
		category, pkg := filepath.Split(atom)
		category = filepath.Clean(category)
		writeReviewEbuild(t, overlayRoot, category, pkg, local, body)
		writeReviewEbuild(t, upstreamRoot, category, pkg, upstream[atom], body)
		versions[atom] = []string{upstream[atom]}
		packages = append(packages, repo.PackageInfo{Category: category, Package: pkg, LatestVersion: local})
		divergence[atom] = overlay.Divergence{}
	}

	prov := &reviewDirProvider{root: upstreamRoot, versions: versions}
	opts := overlay.CompareOptions{IncludeSynced: true, OverlayPath: overlayRoot, Divergence: divergence}

	report, err := overlay.CompareWithProvider(t.Context(), packages, prov, opts)
	if err != nil {
		t.Fatalf("CompareWithProvider returned %v, want nil", err)
	}
	return report, prov, opts
}

// TestCompareRefusedPairIsNotComparedWithoutAReviewer: a pair the content
// check refused because its versions differ, on a run that never had a
// reviewer to return early from. The refusal is the check's design, so the run
// names the pair as not compared and is not reported incomplete for it, with
// or without a reviewer.
func TestCompareRefusedPairIsNotComparedWithoutAReviewer(t *testing.T) {
	rep, prov, opts := refusalFixture(t,
		map[string]string{"net-libs/nodejs": "1.0", "dev-libs/libixion": "1.0"},
		map[string]string{"net-libs/nodejs": "2.0", "dev-libs/libixion": "1.0"})

	// The nil reviewer IS the case. runCompare calls this pass with whatever
	// compareDivergenceReviewer returned, and it returns nil both for
	// `--no-review` and for a machine with no `claude` on PATH.
	overlay.AnnotateReviews(t.Context(), rep, nil, prov, opts)

	run := buildCompareReport(rep, "gentoo", nil)
	if run.NotEvaluated != 0 || !run.Complete {
		t.Errorf("NotEvaluated = %d, Complete = %v; want 0 and true: net-libs/nodejs-1.0 against 2.0 is refused by design, "+
			"which is an answer and not a gap", run.NotEvaluated, run.Complete)
	}
	payload, ok := run.Payload.(report.CompareRun)
	if !ok {
		t.Fatalf("payload is %T, want report.CompareRun", run.Payload)
	}
	if len(payload.Unanswered) != 0 {
		t.Errorf("Unanswered = %+v, want none", payload.Unanswered)
	}
	if len(payload.NotCompared) != 1 || payload.NotCompared[0].Package != "net-libs/nodejs" ||
		payload.NotCompared[0].Local != "1.0" || payload.NotCompared[0].Remote != "2.0" {
		t.Errorf("NotCompared = %+v, want net-libs/nodejs 1.0 against 2.0: a refused pair must still be named", payload.NotCompared)
	}
}

// TestCompareNoReviewOverACleanRunStaysComplete is the other side, and it is the
// one that fails if the hole above is closed in the adapter by reading a nil
// reviewer as an incompleteness.
//
// Nothing here was refused: one package, present on both sides at the same
// version, compared byte for byte. The operator asked for no review, and asking
// for no review is not a gap in what the run established (S047-R5.3).
func TestCompareNoReviewOverACleanRunStaysComplete(t *testing.T) {
	report, prov, opts := refusalFixture(t,
		map[string]string{"dev-libs/libixion": "1.0"},
		map[string]string{"dev-libs/libixion": "1.0"})

	overlay.AnnotateReviews(t.Context(), report, nil, prov, opts)

	run := buildCompareReport(report, "gentoo", nil)
	if run.NotEvaluated != 0 {
		t.Errorf("NotEvaluated = %d, want 0: every package was compared and nothing was refused, so `--no-review` has left "+
			"nothing unestablished — counting the reading nobody asked for would report a narrowed run as a holed one (S047-R5.3)",
			run.NotEvaluated)
	}
	if !run.Complete {
		t.Errorf("Complete = false on a run that compared every package it dispatched and refused none; the only thing missing " +
			"is the commentary the operator declined (S047-R5.3)")
	}
}

// TestCompareNewerRefusedPairStaysComplete is the live run's false interrupt:
// a package the overlay carries AHEAD of upstream is kept on its versions
// alone, so the content check refusing to diff two different versions leaves
// no recommendation standing on missing evidence. Counting it painted a
// finished run as cut short.
func TestCompareNewerRefusedPairStaysComplete(t *testing.T) {
	report, prov, opts := refusalFixture(t,
		map[string]string{"dev-libs/glib": "2.0"},
		map[string]string{"dev-libs/glib": "1.0"})

	overlay.AnnotateReviews(t.Context(), report, nil, prov, opts)

	if got := report.Results[0].Status; got != overlay.StatusNewer {
		t.Fatalf("fixture status = %v, want StatusNewer: the case under test is a package ahead of upstream", got)
	}

	run := buildCompareReport(report, "gentoo", nil)
	if run.NotEvaluated != 0 {
		t.Errorf("NotEvaluated = %d, want 0: dev-libs/glib-2.0 is kept because it is newer than 1.0, and no content "+
			"comparison could change that verdict", run.NotEvaluated)
	}
	if !run.Complete {
		t.Errorf("Complete = false on a run that finished and whose only refused pair backs a version-derived keep")
	}
}

// TestCompareNewerFailedReviewStillCounts keeps the exemption narrow: a review
// that was attempted and died is a shortfall whatever the version relationship.
func TestCompareNewerFailedReviewStillCounts(t *testing.T) {
	result := compareFixtureResultStatus("dev-libs", "glib", overlay.StatusNewer)
	result.Reading = overlay.ReadingFailed
	rep := &overlay.CompareReport{TotalPackages: 1, ComparedPackages: 1, Results: []overlay.CompareResult{result}}

	if run := buildCompareReport(rep, "gentoo", nil); run.NotEvaluated != 1 {
		t.Errorf("NotEvaluated = %d, want 1: a failed review is a shortfall on a newer package too", run.NotEvaluated)
	}
}
