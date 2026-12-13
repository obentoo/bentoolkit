package main

import (
	"cmp"
	"slices"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/report"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// compareMirrorAheadReason is the shared reason for one MirrorAhead entry, or
// "" for an entry that meets neither condition (the producer never emits one).
// One fixed sentence per combination of the two conditions, marked for
// translation: the version is carried beside it as a SharedMember instead of
// inside the text, which is what makes it identical across versions and so
// groupable.
func compareMirrorAheadReason(m overlay.MirrorAhead) string {
	switch {
	case m.Keywords && m.Header:
		return i18n.N("ahead of ::gentoo but still shaped as a mirror: KEYWORDS is not the plain ~amd64 a version ::gentoo does not carry gets, and the ebuild keeps the \"Mirrored from ::gentoo\" header")
	case m.Keywords:
		return i18n.N("ahead of ::gentoo but still shaped as a mirror: KEYWORDS is not the plain ~amd64 a version ::gentoo does not carry gets")
	case m.Header:
		return i18n.N("ahead of ::gentoo but still shaped as a mirror: the ebuild keeps the \"Mirrored from ::gentoo\" header, which no longer describes it")
	default:
		return ""
	}
}

// compareSharedFindings groups the mirror-ahead findings of the shown rows by
// reason, so each reason is printed once with its versions instead of on
// every row; comparePackageFindings drops the per-row copies so nothing is
// said twice. Groups come largest first, ties in reason order, so the report
// reads the same on every run. Never nil: [] is a run with none.
//
// It walks results — the VIEW, like the rows — so a package a filter removed
// takes its sentence with it.
func compareSharedFindings(results []overlay.CompareResult) []report.SharedFinding {
	byReason := map[string][]report.SharedMember{}
	for _, r := range results {
		for _, m := range r.MirrorAhead {
			if reason := compareMirrorAheadReason(m); reason != "" {
				byReason[reason] = append(byReason[reason], report.SharedMember{Atom: r.Category + "/" + r.Package, Version: m.Version})
			}
		}
	}
	out := make([]report.SharedFinding, 0, len(byReason))
	for reason, members := range byReason {
		slices.SortStableFunc(members, func(a, b report.SharedMember) int { return cmp.Compare(a.Atom, b.Atom) })
		out = append(out, report.SharedFinding{Reason: reason, Members: members})
	}
	slices.SortFunc(out, func(a, b report.SharedFinding) int {
		if c := cmp.Compare(len(b.Members), len(a.Members)); c != 0 {
			return c
		}
		return cmp.Compare(a.Reason, b.Reason)
	})
	return out
}

// compareCountUnread adds one result to the unread split. ReadingDone adds
// nothing; a refused pair is split by whether its versions differ, since that
// refusal is the content check's design and an unreadable equal pair is not.
// A failed lookup has no remote version to differ from, so it is refused.
func compareCountUnread(u *report.UnreadCauses, result overlay.CompareResult) {
	switch result.Reading {
	case overlay.ReadingDone:
	case overlay.ReadingFailed:
		u.Failed++
	case overlay.ReadingNotComparable:
		if result.Status != overlay.StatusError && result.LocalVersion != result.RemoteVersion {
			u.VersionsDiffer++
		} else {
			u.Refused++
		}
	default:
		u.NotRequested++
	}
}
