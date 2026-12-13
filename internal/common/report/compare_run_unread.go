package report

import (
	"fmt"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
)

// UnreadCauses splits CompareRun.Unread by why each comparison went unread.
//
// One total used to carry all of them, so the scope note had to name every
// cause on every run: a run that requested no review at all opened with "409
// comparisons were never read: … a review that was attempted and failed …"
// although nothing had failed (2026-12-13). Two of the causes are the run's
// design and two are shortfalls, and only a shortfall earns the warning.
//
// No omitempty: a zero is the good case and must still be published.
type UnreadCauses struct {
	// NotRequested: no reading was asked for — `--no-review`, no claude CLI,
	// or a pair that is not an undeclared difference.
	NotRequested int `json:"not_requested"`
	// VersionsDiffer: the content check refused the pair because the two
	// versions differ, which it never compares.
	VersionsDiffer int `json:"versions_differ"`
	// Refused: equal versions the content check could not read.
	Refused int `json:"refused"`
	// Failed: a review was attempted and did not come back.
	Failed int `json:"failed"`
}

func (u UnreadCauses) total() int {
	return u.NotRequested + u.VersionsDiffer + u.Refused + u.Failed
}

// compareUnreadNotes is the scope section's sentence about what nobody read:
// none when everything was read, the warning when something failed or was
// refused, and one neutral line when the only causes are the run's design.
//
// A payload with Unread but no split (a producer older than UnreadBy) gets the
// sentence naming all causes, because it cannot say which applied.
func compareUnreadNotes(r CompareRun, opts SectionOptions) []string {
	if r.Unread <= 0 {
		return nil
	}
	u := r.UnreadBy
	if u.total() == 0 {
		return []string{compareUnreadUnsplit(r, opts)}
	}
	if u.Failed == 0 && u.Refused == 0 {
		return []string{compareUnreadByDesign(u, opts)}
	}

	note := fmt.Sprintf(
		opts.agree(r.Unread,
			i18n.NPlural("%d comparison was never read: %d not requested, %d with differing versions, %d the content check could not read, %d whose review failed.",
				"%d comparisons were never read: %d not requested, %d with differing versions, %d the content check could not read, %d whose review failed."),
			"%d comparisons were never read: %d not requested, %d with differing versions, %d the content check could not read, %d whose review failed."),
		r.Unread, u.NotRequested, u.VersionsDiffer, u.Refused, u.Failed)
	if u.Failed > 0 {
		note += " " + fmt.Sprintf(opts.t(i18n.N("A row whose review failed is marked %s — the difference is real, the explanation is missing, and no row below was quietly downgraded to hide it.")),
			compareReadingFailedMark(opts))
	}
	if counts := compareFailureCounts(r.ReadingFailures, opts); counts != "" {
		note += " " + fmt.Sprintf(opts.t(i18n.N("The failed reviews, by cause: %s.")), counts)
	}
	return []string{note}
}

// compareUnreadByDesign is the neutral line for a run where nothing failed:
// what was not requested, with how to request it, and the pairs the content
// check never compares. The flag is the real one: review is on by default and
// `--no-review` is the only switch (cmd/bentoo/overlay_compare.go).
func compareUnreadByDesign(u UnreadCauses, opts SectionOptions) string {
	var note string
	if u.NotRequested > 0 {
		note = fmt.Sprintf(opts.count(i18n.NPlural(
			"Content review not requested for %d comparison(s): it reads only undeclared differences, and runs unless --no-review is passed or the claude CLI is missing from PATH.",
			"Content review not requested for %d comparison(s): it reads only undeclared differences, and runs unless --no-review is passed or the claude CLI is missing from PATH."), u.NotRequested), u.NotRequested)
	}
	if u.VersionsDiffer > 0 {
		differ := fmt.Sprintf(opts.count(i18n.NPlural(
			"%d comparison(s) have differing versions, which the content check never compares.",
			"%d comparison(s) have differing versions, which the content check never compares."), u.VersionsDiffer), u.VersionsDiffer)
		if note != "" {
			note += " "
		}
		note += differ
	}
	return note
}

// compareUnreadUnsplit is the sentence for a payload that carries only the
// total.
func compareUnreadUnsplit(r CompareRun, opts SectionOptions) string {
	note := fmt.Sprintf(
		opts.agree(r.Unread,
			i18n.NPlural("%d comparison(s) was never read: a review nobody requested, a review that was attempted and failed, or a version pair the content check refused. A row whose review failed is marked %s — the difference is real, the explanation is missing, and no row below was quietly downgraded to hide it.",
				"%d comparison(s) were never read: a review nobody requested, a review that was attempted and failed, or a version pair the content check refused. A row whose review failed is marked %s — the difference is real, the explanation is missing, and no row below was quietly downgraded to hide it."),
			"%d comparison(s) were never read: a review nobody requested, a review that was attempted and failed, or a version pair the content check refused. A row whose review failed is marked %s — the difference is real, the explanation is missing, and no row below was quietly downgraded to hide it."),
		r.Unread, compareReadingFailedMark(opts))
	if counts := compareFailureCounts(r.ReadingFailures, opts); counts != "" {
		note += " " + fmt.Sprintf(opts.t(i18n.N("The failed reviews, by cause: %s.")), counts)
	}
	return note
}
