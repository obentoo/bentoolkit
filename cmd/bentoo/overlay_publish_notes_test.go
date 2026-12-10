package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
)

// TestNoMessageClaimsAnAutomaticCommitOrPush reads every user-facing message
// (the gettext template) and fails on one saying the overlay commits or
// publishes by itself. No bentoo command but `overlay commit` and `overlay
// push` does either: on 2026-12-10 `autoupdate --clean` said "the overlay
// auto-commits and publishes" and left 71 files uncommitted.
func TestNoMessageClaimsAnAutomaticCommitOrPush(t *testing.T) {
	pot, err := os.ReadFile(filepath.Join("..", "..", "po", "bentoolkit.pot"))
	if err != nil {
		t.Fatal(err)
	}
	// msgids wrap across lines as adjacent string literals; join them so a
	// phrase split by the wrap is still found.
	text := strings.ToLower(strings.ReplaceAll(string(pot), "\"\n\"", ""))
	for _, claim := range []string{
		"auto-commits", "commits and publishes", "publishes automatically",
		"before it is published", "is published: this overlay",
	} {
		if strings.Contains(text, claim) {
			t.Errorf("a user-facing message still says %q; say what the command did (it commits and pushes nothing) and how to publish", claim)
		}
	}
}

// TestPublishNotes_SayNothingWasCommittedAndHowToPublish pins the wording
// every write ends with.
func TestPublishNotes_SayNothingWasCommittedAndHowToPublish(t *testing.T) {
	for name, note := range map[string]string{
		"after a write":      noteNotPublished(),
		"after an apply":     noteApplyNotPublished(),
		"before a deletion":  noteDeletionNotPublished(),
		"before a pin write": noteRegistryNotPublished(),
	} {
		if !strings.Contains(note, "commit") || !strings.Contains(note, "push") {
			t.Errorf("%s: %q does not name both the commit and the push", name, note)
		}
		for _, cmd := range []string{"'bentoo overlay commit'", "'bentoo overlay push'"} {
			if !strings.Contains(note, cmd) {
				t.Errorf("%s: %q does not name %s", name, note, cmd)
			}
		}
	}
	if !strings.Contains(noteApplyNotPublished(), "'bentoo overlay add --autoupdate'") {
		t.Errorf("the apply note %q does not name the staging command that takes only what the apply wrote", noteApplyNotPublished())
	}
}

// TestSweepReport_EndsWithWhatWasNotDone: a standalone --clean that removed
// ebuilds says they were not committed or pushed, and how to publish them.
func TestSweepReport_EndsWithWhatWasNotDone(t *testing.T) {
	out := captureStdout(t, func() {
		displaySweepReport(autoupdate.SweepReport{
			Results: []autoupdate.SweepDirResult{{Atom: "app-misc/foo", Removed: []string{"1.0"}}},
			Removed: 1, Swept: 1,
		})
	})
	if !strings.Contains(out, noteNotPublished()) {
		t.Errorf("the sweep report does not end with the publish note:\n%s", out)
	}
	if strings.Contains(out, "before it is published") {
		t.Errorf("the sweep report still implies a publication on its way:\n%s", out)
	}
}
