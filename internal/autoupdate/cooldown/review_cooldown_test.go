package cooldown_test

// Regression tests for the Task 1 tech review of bentoo story 003
// (.draft/reports/1-tech-review.md): I1 days overflow, I2 Save writing an
// unvalidated entry, I3 a group not holding its own package, I4 a group
// split by an ungrouped member entry.

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

func TestCooldownReview_DaysBeyondTheBoundAreRefused(t *testing.T) {
	root := writeOverlayMask(t, "# BEGIN bentoo-cooldown format=1 days=106752\n# END bentoo-cooldown\n")
	if _, err := cooldown.Load(root); err == nil {
		t.Error("days=106752 loaded; the release date would overflow into the past")
	}
}

func TestCooldownReview_SaveRefusesAnUnsafeEntryAndWritesNothing(t *testing.T) {
	root := writeOverlayMask(t, "# BEGIN bentoo-cooldown format=1 days=7\n# END bentoo-cooldown\n")
	b := loadOrFatal(t, root)
	b.Add(cooldown.Entry{Package: "sys-apps/a", Version: "1.0\n=sys-libs/glibc-2.40", Since: time.Now(), Origin: "manual"})
	before := readMask(t, root)
	if err := b.Save(root); err == nil {
		t.Error("Save wrote a version carrying a second atom line")
	}
	if string(readMask(t, root)) != string(before) {
		t.Error("Save changed package.mask although it refused")
	}
	if _, err := os.Stat(filepath.Join(root, ".autoupdate", "cooldown.unmask")); err == nil {
		t.Error("Save wrote the unmask list although it refused")
	}
}

func TestCooldownReview_AGroupWithoutTheEntrysPackageIsMalformed(t *testing.T) {
	root := writeOverlayMask(t, "# BEGIN bentoo-cooldown format=1 days=7\n"+
		"# cooldown since=2026-11-01T00:00:00Z origin=manual group=sys-apps/x,sys-apps/y\n"+
		"=sys-apps/a-2.0\n# END bentoo-cooldown\n")
	if _, err := cooldown.Load(root); err == nil {
		t.Error("a group that does not list the entry's own package loaded")
	}
}

func TestCooldownReview_AnUngroupedMemberEntryDoesNotSplitTheGroup(t *testing.T) {
	b := blockOf(7,
		grouped("sys-apps/a", "1.0", mustTime(t, "2026-11-04T00:00:00Z"), "sys-apps/a,sys-apps/b"),
		entry("sys-apps/b", "1.0", mustTime(t, "2026-11-01T00:00:00Z")),
	)
	if a, bb := eligible(b, "sys-apps/a"), eligible(b, "sys-apps/b"); !a.Equal(bb) {
		t.Errorf("Eligible(a) = %s, Eligible(b) = %s; one group, one clock", a, bb)
	}
	// The group waits for its newest member (a, masked 2026-11-04).
	if lifts, _ := cooldown.Sweep(b, mustTime(t, "2026-11-10T00:00:00Z"), nil, everyEbuildExists); len(lifts) != 0 {
		t.Errorf("lifts = %v before the newest member aged, want none", lifts)
	}
	lifts, _ := cooldown.Sweep(b, mustTime(t, "2026-11-11T00:00:00Z"), nil, everyEbuildExists)
	if len(lifts) != 2 {
		t.Errorf("lifts = %v, want both members", lifts)
	}
}

// R1 of the re-review: entries queued before a cooldown_with change carry the
// old group string; the group must still lift whole.
func TestCooldownReview_GroupsWithDifferentStringsStayWhole(t *testing.T) {
	b := blockOf(7,
		grouped("c-x/a", "1", mustTime(t, "2026-11-04T00:00:00Z"), "c-x/a,c-x/b"),
		grouped("c-x/b", "1", mustTime(t, "2026-11-04T00:00:00Z"), "c-x/a,c-x/b"),
		grouped("c-x/c", "1", mustTime(t, "2026-11-01T00:00:00Z"), "c-x/a,c-x/b,c-x/c"),
	)
	if lifts, _ := cooldown.Sweep(b, mustTime(t, "2026-11-11T00:00:00Z"), nil, everyEbuildExists); len(lifts) != 3 {
		t.Errorf("elapsed lifts = %v, want the whole group of 3", lifts)
	}
	b = blockOf(7,
		grouped("c-x/a", "1", mustTime(t, "2026-11-04T00:00:00Z"), "c-x/a,c-x/b"),
		grouped("c-x/b", "1", mustTime(t, "2026-11-04T00:00:00Z"), "c-x/a,c-x/b"),
		grouped("c-x/c", "1", mustTime(t, "2026-11-04T00:00:00Z"), "c-x/a,c-x/b,c-x/c"),
	)
	if lifts, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf("c-x/a", "1")}); err != nil || len(lifts) != 3 {
		t.Errorf("ConfirmLift(=c-x/a-1) = %v, %v; want the whole group of 3", lifts, err)
	}
}
