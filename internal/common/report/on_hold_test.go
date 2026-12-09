package report

import (
	"strings"
	"testing"
)

// TestVersionCheckOnHold pins how a record carrying hold = true reads when
// upstream moved: its own "on hold" state with the bump-by-hand hint, not
// counted as a pending update (nothing was queued), counted in a note of its
// own — and, once upstream equals the current version, plain up to date.
func TestVersionCheckOnHold(t *testing.T) {
	r := AutoupdateCheck{Scanned: []PackageResult{
		{Package: "net-im/telegram-desktop@stable", Type: "source", CurrentVersion: "7.5.1", CandidateVersion: "7.5.2", HasUpdate: true, Hold: true},
		{Package: "dev-lang/rust", Type: "source", CurrentVersion: "1.100.1", CandidateVersion: "1.100.1", Hold: true},
		{Package: "dev-util/other", Type: "bin", CurrentVersion: "1.0", CandidateVersion: "1.1", HasUpdate: true},
	}}
	s := versionCheckSection(r, false)

	if want := "3 package(s) checked, 1 with a pending update."; len(s.Lead) == 0 || s.Lead[0] != want {
		t.Errorf("lead = %q, want %q", s.Lead, want)
	}
	rows := map[string]Row{}
	for _, row := range s.Rows.Rows {
		rows[row.Cells[0]] = row
	}
	held, ok := rows["net-im/telegram-desktop@stable"]
	if !ok {
		t.Fatalf("the held package is not listed: %+v", s.Rows.Rows)
	}
	if held.Cells[4] != "on hold" || held.Detail != "hold = true: bump by hand" {
		t.Errorf("row = %q / %q, want the on-hold state and hint", held.Cells[4], held.Detail)
	}
	if _, listed := rows["dev-lang/rust"]; listed {
		t.Error("a held package with no newer upstream is listed; it is up to date")
	}
	notes := strings.Join(s.Notes, "\n")
	for _, want := range []string{
		"1 package(s) carry hold = true and have a newer upstream; bump them by hand.",
		"1 package(s) are up to date and are not listed; pass --all to list them.",
	} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes %q lack %q", notes, want)
		}
	}
}
