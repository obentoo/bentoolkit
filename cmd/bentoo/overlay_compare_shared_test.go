package main

import (
	"reflect"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/report"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// TestCompareSharedFindingsGroupsTheRepeatedMirrorReason pins that the
// mirror-ahead reason repeated across a stack is one group naming every
// version, not one sentence per row, and that the rows no longer carry it.
func TestCompareSharedFindingsGroupsTheRepeatedMirrorReason(t *testing.T) {
	results := []overlay.CompareResult{
		{Category: "media-libs", Package: "gstreamer", LocalVersion: "1.29.2", RemoteVersion: "1.26.11", Status: overlay.StatusNewer,
			MirrorAhead: []overlay.MirrorAhead{{Version: "1.29.2", Keywords: true}}},
		{Category: "gnome-base", Package: "gnome-shell", LocalVersion: "51.0", RemoteVersion: "49.4", Status: overlay.StatusNewer,
			MirrorAhead: []overlay.MirrorAhead{{Version: "51.0", Keywords: true}, {Version: "50.2", Header: true}}},
		{Category: "app-misc", Package: "plain", LocalVersion: "2.0", RemoteVersion: "1.0", Status: overlay.StatusNewer},
	}
	got := compareSharedFindings(results)
	want := []report.SharedFinding{
		{Reason: compareMirrorAheadReason(overlay.MirrorAhead{Keywords: true}), Members: []report.SharedMember{
			{Atom: "gnome-base/gnome-shell", Version: "51.0"},
			{Atom: "media-libs/gstreamer", Version: "1.29.2"},
		}},
		{Reason: compareMirrorAheadReason(overlay.MirrorAhead{Header: true}), Members: []report.SharedMember{{Atom: "gnome-base/gnome-shell", Version: "50.2"}}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("compareSharedFindings =\n %+v\nwant\n %+v", got, want)
	}
	if empty := compareSharedFindings(nil); empty == nil || len(empty) != 0 {
		t.Errorf("no mirror-ahead result yields %#v, want an empty non-nil slice", empty)
	}

	reasons, extra := comparePackageFindings([]overlay.Finding{
		{Kind: overlay.FindingMirrorAhead, Atom: "media-libs/gstreamer", Version: "1.29.2", Detail: "version 1.29.2 is ahead of ::gentoo but still shaped as a mirror"},
	})
	if reasons["media-libs/gstreamer"] != "" || len(extra["media-libs/gstreamer"]) != 0 {
		t.Errorf("the row still carries the shared reason: reason %q, further %q", reasons["media-libs/gstreamer"], extra["media-libs/gstreamer"])
	}
}

// TestCompareCountUnreadSplitsByCause pins the split behind the scope note.
func TestCompareCountUnreadSplitsByCause(t *testing.T) {
	var u report.UnreadCauses
	for _, r := range []overlay.CompareResult{
		{Reading: overlay.ReadingNotRequested, LocalVersion: "1", RemoteVersion: "1"},
		{Reading: overlay.ReadingNotComparable, LocalVersion: "2", RemoteVersion: "1"},
		{Reading: overlay.ReadingNotComparable, LocalVersion: "1", RemoteVersion: "1"},
		{Reading: overlay.ReadingNotComparable, LocalVersion: "1", Status: overlay.StatusError},
		{Reading: overlay.ReadingFailed},
		{Reading: overlay.ReadingDone},
	} {
		compareCountUnread(&u, r)
	}
	if want := (report.UnreadCauses{NotRequested: 1, VersionsDiffer: 1, Refused: 2, Failed: 1}); u != want {
		t.Errorf("split = %+v, want %+v", u, want)
	}
}
