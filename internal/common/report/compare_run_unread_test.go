package report

import (
	"strings"
	"testing"
)

// TestCompareUnreadNotesSplitByCause reproduces the 2026-12-13 header: 409
// comparisons, no review requested and nothing failed, opened with the
// failure wording. The note now depends on which causes applied.
func TestCompareUnreadNotesSplitByCause(t *testing.T) {
	en := SectionOptions{English: true}
	for _, tc := range []struct {
		name       string
		run        CompareRun
		want, deny []string
	}{
		{
			name: "nothing requested: one neutral line naming the real flag",
			run:  CompareRun{Unread: 409, UnreadBy: UnreadCauses{NotRequested: 409}},
			want: []string{"409 comparison(s) were not sent to content review", "--no-review"},
			deny: []string{"never read", "failed", "refused", "[reading failed]"},
		},
		{
			name: "not requested plus pairs whose versions differ: still neutral",
			run:  CompareRun{Unread: 409, UnreadBy: UnreadCauses{NotRequested: 180, VersionsDiffer: 229}},
			want: []string{"180 comparison(s) were not sent to content review", "229 comparison(s) have differing versions"},
			deny: []string{"never read", "failed", "[reading failed]"},
		},
		{
			name: "a refused pair and no failure: the warning, without the marker legend",
			run:  CompareRun{Unread: 3, UnreadBy: UnreadCauses{NotRequested: 2, Refused: 1}},
			want: []string{"3 comparisons were never read: 2 not requested, 0 with differing versions, 1 the content check could not read, 0 whose review failed."},
			deny: []string{"[reading failed]"},
		},
		{
			name: "a failed review: the warning, the marker legend and the causes",
			run: CompareRun{
				Unread: 1, UnreadBy: UnreadCauses{Failed: 1},
				ReadingFailures: []CauseCount{{Cause: "timed out", Count: 1}},
			},
			want: []string{"1 comparison was never read:", "1 whose review failed.", "[reading failed]", "1 timed out"},
		},
		{
			name: "a payload with no split keeps the sentence naming every cause",
			run:  CompareRun{Unread: 2},
			want: []string{"2 comparison(s) were never read: a review nobody requested"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			notes := compareUnreadNotes(tc.run, en)
			if len(notes) != 1 {
				t.Fatalf("got %d notes %q, want exactly one", len(notes), notes)
			}
			for _, w := range tc.want {
				if !strings.Contains(notes[0], w) {
					t.Errorf("note %q lacks %q", notes[0], w)
				}
			}
			for _, d := range tc.deny {
				if strings.Contains(notes[0], d) {
					t.Errorf("note %q says %q, which this run did not establish", notes[0], d)
				}
			}
		})
	}
	if got := compareUnreadNotes(CompareRun{}, en); got != nil {
		t.Errorf("a run with everything read printed %q", got)
	}
}

// TestCompareSharedSectionStatesEachReasonOnce pins that a shared finding is
// printed once with its count and every version, and that a run with none
// adds no section.
func TestCompareSharedSectionStatesEachReasonOnce(t *testing.T) {
	en := SectionOptions{English: true}
	if s := compareSharedSection(CompareRun{SharedFindings: []SharedFinding{}}, en); s.Title != "" {
		t.Errorf("a run with no shared finding got a section %q", s.Title)
	}
	run := CompareRun{SharedFindings: []SharedFinding{{
		Reason: "ahead of ::gentoo but still shaped as a mirror",
		Members: []SharedMember{
			{Atom: "gnome-base/gnome-shell", Version: "51.0"},
			{Atom: "media-libs/gstreamer", Version: "1.29.2"},
		},
	}}}
	s := compareSharedSection(run, en)
	if len(s.Notes) != 1 {
		t.Fatalf("notes = %q, want one line per reason", s.Notes)
	}
	want := "ahead of ::gentoo but still shaped as a mirror — 2 version(s): gnome-base/gnome-shell-51.0, media-libs/gstreamer-1.29.2"
	if s.Notes[0] != want {
		t.Errorf("note = %q, want %q", s.Notes[0], want)
	}
}
