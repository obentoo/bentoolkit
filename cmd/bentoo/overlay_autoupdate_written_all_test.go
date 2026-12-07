package main

import (
	"context"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
)

// batchApplierStandIn stands in for *autoupdate.Applier under --apply all: it
// leaves every package's writes in the tree, then returns the scripted results.
type batchApplierStandIn struct {
	write   func()
	results []*autoupdate.ApplyResult
}

func (b *batchApplierStandIn) ApplyAll(_ context.Context, _ []autoupdate.PendingUpdate, _ int) ([]*autoupdate.ApplyResult, int) {
	b.write()
	return b.results, 0
}

// One snapshot pair covers the batch: the published package gets its own
// paths plus the shared registry, the refused one gets nothing even though it
// wrote into its own scope, and nothing is marked dirty-before.
func TestAutoupdateApplyAllRecordedAttributesEachPublishedPackage(t *testing.T) {
	dir := awOverlay(t)
	awWrite(t, dir, "dev-util/bar/bar-2.0.ebuild", "EAPI=8\n")
	awGit(t, dir, "add", "-A")
	awGit(t, dir, "commit", "-q", "-m", "bar")

	applier := &batchApplierStandIn{
		write: func() {
			awBump(t, dir)()
			awWrite(t, dir, ".autoupdate/packages.toml", "[dev-util.foo]\nversion = \"1.1\"\n")
			awWrite(t, dir, "dev-util/bar/bar-2.1.ebuild", "EAPI=8\n# held leftover\n")
		},
		results: []*autoupdate.ApplyResult{
			awPublished(),
			{Package: "dev-util/bar", Held: true, HoldReason: "hold"},
		},
	}
	ctx, logs := awLogger()
	updates := []autoupdate.PendingUpdate{{Package: awPkg}, {Package: "dev-util/bar"}}

	results, failures := applyAllRecorded(ctx, applier, awRepoGit{dir}, updates, 2)
	if failures != 0 || len(results) != 2 {
		t.Fatalf("applyAllRecorded = %d results, %d failures; want the applier's 2 and 0", len(results), failures)
	}
	want := []string{".autoupdate/packages.toml", "dev-util/foo/Manifest", "dev-util/foo/foo-1.1.ebuild"}
	if got := awRecorded(t, dir); !slices.Equal(got, want) {
		t.Errorf("recorded paths = %q, want exactly %q", got, want)
	}
	if w := awWarnings(t, logs); len(w) != 0 {
		t.Errorf("a recorded batch logged WARN: %q", w)
	}
	if results[0].RecordWarning != "" {
		t.Errorf("the published result carries RecordWarning %q", results[0].RecordWarning)
	}
}

// A batch whose record cannot be started still returns the applier's results,
// with every published one marked.
func TestAutoupdateApplyAllRecordedMarksEveryPublishedResultOnFailure(t *testing.T) {
	applier := &batchApplierStandIn{write: func() {}, results: []*autoupdate.ApplyResult{awPublished(), {Package: "dev-util/bar", Obsolete: true}}}
	ctx, _ := awLogger()
	results, _ := applyAllRecorded(ctx, applier, failingGitBinary{}, []autoupdate.PendingUpdate{{Package: awPkg}, {Package: "dev-util/bar"}}, 1)
	if results[0].RecordWarning == "" {
		t.Error("the published result has no RecordWarning although git could not run")
	}
	if results[1].RecordWarning != "" {
		t.Errorf("the obsolete result was marked: %q", results[1].RecordWarning)
	}
}
