package main

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
)

// A sweep may not delete a file its plan and its report do not name.
func TestSweepNamesTheFilesItDeletes(t *testing.T) {
	files := []string{"files/1.0/0001-a.patch", "files/foo-1.0-fix.patch"}
	for name, show := range map[string]func(){
		"plan": func() {
			displaySweepPlan(autoupdate.SweepBatch{TotalRemove: 1, Dirs: []autoupdate.SweepDirPlan{
				{Atom: "dev-util/foo", Remove: []string{"1.0"}, Files: files},
			}})
		},
		"sweep report": func() {
			displaySweepReport(autoupdate.SweepReport{Swept: 1, Removed: 1, Results: []autoupdate.SweepDirResult{
				{Atom: "dev-util/foo", Removed: []string{"1.0"}, RemovedFiles: files},
			}})
		},
		"apply report": func() {
			displayCleanReport(&autoupdate.ApplyResult{
				Package: "dev-util/foo", CleanedOldVersion: "1.0", CleanRemoved: []string{"1.0"}, CleanRemovedFiles: files,
			})
		},
	} {
		out := captureStdout(t, show)
		for _, want := range append([]string{"foo-1.0.ebuild", "used by no other ebuild"}, files...) {
			if !strings.Contains(out, want) {
				t.Errorf("the %s does not say %q:\n%s", name, want, out)
			}
		}
	}
}

func TestSweepSaysNothingAboutFilesWhenItDeletedNone(t *testing.T) {
	out := captureStdout(t, func() {
		displaySweepReport(autoupdate.SweepReport{Swept: 1, Removed: 1, Results: []autoupdate.SweepDirResult{
			{Atom: "dev-util/foo", Removed: []string{"1.0"}},
		}})
		displayCleanReport(&autoupdate.ApplyResult{Package: "dev-util/foo", CleanedOldVersion: "1.0", CleanRemoved: []string{"1.0"}})
	})
	if strings.Contains(out, "used by no other ebuild") {
		t.Errorf("the report names files although none was deleted:\n%s", out)
	}
}
