package cooldown_test

// The two sets of a cooldown_with group (Block.Place): which one a masked version
// joins is decided when it is masked, never from version numbers.

import (
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

const (
	audio, lib, shot = "media-libs/libopenshot-audio", "media-libs/libopenshot", "media-video/openshot"
	groupShot        = lib + "," + audio + "," + shot
	pkgA, pkgB       = "media-libs/a", "media-libs/b"
)

// member is a version of a group's package, masked days after queueT0.
func member(group, pkg, version string, days int) cooldown.Entry {
	e := lined(pkg, version, pkg, queueT0.Add(day(days)))
	e.Group = group
	return e
}

func pairAt(pkg, version string, days int) cooldown.Entry { return member(pairAB, pkg, version, days) }

// sweptOn sweeps b on a day and returns what left, space separated.
func sweptOn(b *cooldown.Block, d int) string {
	lifts, _ := cooldown.Sweep(b, queueT0.Add(day(d)), nil, everyEbuildExists)
	return liftedOf(lifts)
}

func liftedOf(lifts []cooldown.Lift) string {
	var out []string
	for _, l := range lifts {
		out = append(out, l.Package[strings.Index(l.Package, "/")+1:]+"-"+l.Version)
	}
	return strings.Join(out, " ")
}

// A run that brings a member the maturing set lacks makes one set of the newest
// version of each member, whatever order it masks them in.
func TestCooldownGroup_ARunThatBringsAMissingMemberCompletesTheSet(t *testing.T) {
	a3, b1 := pairAt(pkgA, "3", 4), pairAt(pkgB, "1", 4)
	b1.Since = b1.Since.Add(time.Second)
	for name, run := range map[string][]cooldown.Entry{"known member first": {a3, b1}, "missing member first": {b1, a3}} {
		t.Run(name, func(t *testing.T) {
			b := &cooldown.Block{Days: 7}
			bump(b, pairAt(pkgA, "1", 0))
			bump(b, pairAt(pkgA, "2", 2))
			bumpRun(b, run...)
			if a := versionsOf(b, pkgA); a != "3" {
				t.Errorf("a: masked %q, want 3 alone", a)
			}
			if gone := bump(b, pairAt(pkgA, "4", 5)); len(gone) != 0 {
				t.Errorf("a-4 replaced %v; the completed set is frozen", gone)
			}
			if got := sweptOn(b, 11); got != "" {
				t.Errorf("lifted %q before b-1 was 7 days old", got)
			}
			if got := sweptOn(b, 12); got != "a-3 b-1 a-4" && got != "a-3 a-4 b-1" {
				t.Errorf("lifted %q, want the set and, being due too, a-4", got)
			}
		})
	}
}

// The missing member comes alone: the newest version its partner has masked is the
// one it completes the set with, and the partner's older one only awaits its bump.
func TestCooldownGroup_AMissingMemberJoinsTheNewestVersions(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bump(b, pairAt(pkgA, "1", 0))
	bump(b, pairAt(pkgA, "2", 2))
	bump(b, pairAt(pkgB, "1", 4))
	if gone := bump(b, pairAt(pkgA, "3", 5)); strings.Join(gone, " ") != "1" {
		t.Errorf("a-3 replaced %v, want a-1 and a-2 kept for b-1", gone)
	}
	if got := sweptOn(b, 9) + "|" + sweptOn(b, 11); got != "|a-2 b-1" {
		t.Errorf("days 9 and 11: lifted %q, want a-2 b-1 on day 11", got)
	}
}

// The latest set never leaves before the older one, whose version waits longer.
func TestCooldownGroup_TheLatestSetWaitsForTheOlderOne(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	slow := pairAt(pkgA, "1", 0)
	slow.Days = 10
	bumpRun(b, slow, pairAt(pkgB, "1", 0))
	bump(b, pairAt(pkgB, "2", 1))
	if got := sweptOn(b, 9) + "|" + sweptOn(b, 10); got != "|a-1 b-1 b-2" {
		t.Errorf("days 9 and 10: lifted %q, want everything on day 10", got)
	}
}

// A set leaves as it was masked. One run masked a-3.2 with b-3.1, which lagged:
// b-3.2 came a day later, so it is of the next set and keeps its own date.
func TestCooldownGroup_ASetLeavesAsItWasMasked(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bumpRun(b, pairAt(pkgA, "3.2", 0), pairAt(pkgB, "3.1", 0))
	if gone := bump(b, pairAt(pkgB, "3.2", 1)); len(gone) != 0 {
		t.Errorf("b-3.2 replaced %v", gone)
	}
	if gone := bump(b, pairAt(pkgB, "3.3", 3)); strings.Join(gone, " ") != "3.2" {
		t.Errorf("b-3.3 replaced %v, want 3.2 of the latest set", gone)
	}
	if got := sweptOn(b, 7); got != "a-3.2 b-3.1" {
		t.Errorf("day 7: lifted %q, want a-3.2 b-3.1", got)
	}
	if got := sweptOn(b, 9) + "|" + sweptOn(b, 10); got != "|b-3.3" {
		t.Errorf("days 9 and 10: lifted %q, want b-3.3 on day 10", got)
	}
}

// A member masked alone, then its partner in a run that bumps both: the run's
// versions are the maturing set, and the bump after it leaves them there.
func TestCooldownGroup_ACatchUpRunIsTheMaturingSet(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bump(b, pairAt(pkgA, "3.2", 0))
	if gone := bumpRun(b, pairAt(pkgB, "3.2", 1), pairAt(pkgA, "3.3", 1)); strings.Join(gone, " ") != "3.2" {
		t.Errorf("the catch-up run replaced %v, want a-3.2", gone)
	}
	bump(b, pairAt(pkgA, "3.4", 3))
	if got := sweptOn(b, 7) + "|" + sweptOn(b, 8); got != "|a-3.3 b-3.2" {
		t.Errorf("days 7 and 8: lifted %q, want a-3.3 b-3.2 on day 8", got)
	}
	if got := versionsOf(b, pkgA); got != "3.4" {
		t.Errorf("a: masked %q, want 3.4", got)
	}
}

// openShot is a group with numbers of its own: a full set on day 0, openshot 4.5
// alone on day 2 and its partners on day 3.
func openShot() *cooldown.Block {
	b := &cooldown.Block{Days: 7}
	bumpRun(b, member(groupShot, shot, "4.4", 0), member(groupShot, lib, "1.4", 0), member(groupShot, audio, "1.3", 0))
	bump(b, member(groupShot, shot, "4.5", 2))
	bumpRun(b, member(groupShot, lib, "1.5", 3), member(groupShot, audio, "1.4", 3))
	return b
}

// What leaves together does not depend on how often the block is swept, nor on
// whether time or a confirm releases it.
func TestCooldownGroup_AVersionMaskedAloneLeavesWithItsSet(t *testing.T) {
	const first, second = "libopenshot-1.4 libopenshot-audio-1.3 openshot-4.4", "libopenshot-1.5 libopenshot-audio-1.4 openshot-4.5"
	for name, days := range map[string][]int{"every day": {3, 4, 5, 6, 7, 8, 9, 10}, "after a pause": {9, 10}} {
		t.Run(name, func(t *testing.T) {
			b := openShot()
			var got []string
			for _, d := range days {
				if s := sweptOn(b, d); s != "" {
					got = append(got, s)
				}
			}
			if len(got) != 2 || got[0] != first || got[1] != second {
				t.Errorf("lifted %q, want %q then %q", got, first, second)
			}
		})
	}
	for _, tc := range []struct {
		pkg, version string
		left         int
	}{{shot, "4.5", 0}, {audio, "1.3", 3}} {
		b := openShot()
		if _, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf(tc.pkg, tc.version)}); err != nil || len(b.Entries) != tc.left {
			t.Errorf("confirming %s-%s left %v (%v), want %d entries", tc.pkg, tc.version, b.Entries, err, tc.left)
		}
		b = openShot()
		if b.Release(tc.pkg, tc.version, "why"); len(b.Entries) != tc.left {
			t.Errorf("an advisory on %s-%s left %v, want %d entries", tc.pkg, tc.version, b.Entries, tc.left)
		}
	}
}

// Partners with numbers of their own, whose version of one is the one the other
// had a bump before. Every set users get comes from one run, and a fast upstream
// delays none.
func TestCooldownGroup_SharedNumbersMeanNothing(t *testing.T) {
	for _, every := range []int{1, 2, 3, 5} {
		t.Run(fmt.Sprintf("a run every %d days", every), func(t *testing.T) {
			b := &cooldown.Block{Days: 7}
			run := map[string]int{} // the run that masked each atom
			last := 0
			for d := range 90 {
				lifts, _ := cooldown.Sweep(b, queueT0.Add(day(d)), nil, everyEbuildExists)
				if len(lifts) > 0 {
					last = d
				}
				if len(lifts)%3 != 0 || len(lifts) == 3 && (run[lifts[0].Atom()] != run[lifts[1].Atom()] || run[lifts[0].Atom()] != run[lifts[2].Atom()]) {
					t.Fatalf("day %d: lifted %v, which no run masked together", d, lifts)
				}
				if d-last > 14 {
					t.Fatalf("day %d: nothing released since day %d, masked %v", d, last, b.Entries)
				}
				if d%every != 0 {
					continue
				}
				n := d / every
				entries := []cooldown.Entry{
					member(groupShot, audio, "1."+strconv.Itoa(3+n), d), member(groupShot, lib, "1."+strconv.Itoa(4+n), d), member(groupShot, shot, "4."+strconv.Itoa(4+n), d),
				}
				for _, e := range entries {
					run[e.Atom()] = d
				}
				bumpRun(b, entries...)
			}
		})
	}
}

// No bump takes out a version of a group masked by hand, masked or released at once.
func TestCooldownGroup_AVersionMaskedByHandStays(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bumpRun(b, pairAt(pkgA, "1", 0), pairAt(pkgB, "1", 0))
	hand := pairAt(pkgA, "2", 1)
	hand.Origin = cooldown.OriginManual
	b.Add(hand)
	b.Place([]cooldown.Entry{hand})
	bump(b, pairAt(pkgA, "3", 2))
	if gone := bump(b, pairAt(pkgA, "4", 3)); strings.Join(gone, " ") != "3" {
		t.Errorf("a-4 replaced %v, want 3 alone", gone)
	}
	var gone []string
	for _, e := range b.OlderInLine(pkgA, pkgA, "9", installs("9")) {
		gone = append(gone, e.Version)
	}
	if strings.Join(gone, " ") != "1 4" {
		t.Errorf("releasing 9 in both members leaves %v outdated, want 1 and 4", gone)
	}
}

// A revision bump is one more version of the latest set: the maturing one keeps
// its date however many follow.
func TestCooldownGroup_RevisionsDoNotRestartTheWait(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bumpRun(b, pairAt(pkgA, "3.4.1", 0), pairAt(pkgB, "3.4.1", 0))
	for r := 1; r <= 2; r++ {
		bump(b, pairAt(pkgA, "3.4.1-r"+strconv.Itoa(r), 3*r))
	}
	if got := sweptOn(b, 7); got != "a-3.4.1 b-3.4.1" {
		t.Errorf("day 7: lifted %q, want both 3.4.1", got)
	}
}

// Events of every shape over a year: versions masked in one run or apart, with
// partners that lag, are bumped alone or come back. Nothing leaves before its own
// days, no line holds more than two versions, what one run masked is never split
// between a set that left and one that waits, and a line never waits longer than
// its set can be completed: once per other member, plus the wait of the set before.
// The block is written and read between the events, as real runs do.
func TestCooldownGroup_NoOrderOfEventsStarvesOrReleasesEarly(t *testing.T) {
	members := []string{lib, audio, shot}
	const limit = 7 * 4
	for seed := range uint64(150) {
		rng := rand.New(rand.NewPCG(seed, 1))
		root := writeOverlayMask(t, saveEmptyBlock)
		since := map[string]time.Time{}
		run := map[string]int{}
		waiting := map[string]time.Time{} // per package, since when something is masked
		events := 0
		for d := range 120 {
			now := queueT0.Add(day(d))
			b := loadOrFatal(t, root)
			lifts, _ := cooldown.Sweep(b, now, nil, everyEbuildExists)
			for _, l := range lifts {
				if age := now.Sub(since[l.Atom()]); age < day(7) {
					t.Fatalf("seed %d, day %d: %s released after %s", seed, d, l.Atom(), age)
				}
				for _, e := range b.Entries {
					if run[e.Atom()] == run[l.Atom()] {
						t.Fatalf("seed %d, day %d: %s left and %s, of the same run, did not", seed, d, l.Atom(), e.Atom())
					}
				}
				delete(waiting, l.Package)
			}
			for _, pkg := range members {
				if at, ok := waiting[pkg]; ok && now.Sub(at) > day(limit) {
					t.Fatalf("seed %d, day %d: %s got nothing since %s: %+v", seed, d, pkg, at, b.Entries)
				}
			}
			for range rng.IntN(3) {
				events++
				var entries []cooldown.Entry
				for _, i := range rng.Perm(len(members)) {
					if rng.IntN(3) == 0 {
						continue
					}
					e := member(groupShot, members[i], "1."+strconv.Itoa(events), d)
					e.Since = now.Add(time.Duration(events%3) * time.Second) // events may share a second
					entries = append(entries, e)
					since[e.Atom()], run[e.Atom()] = e.Since, events
					if _, ok := waiting[e.Package]; !ok {
						waiting[e.Package] = now
					}
				}
				bumpRun(b, entries...)
			}
			for _, e := range b.Entries {
				if _, ok := waiting[e.Package]; !ok {
					waiting[e.Package] = now
				}
			}
			for _, pkg := range members {
				if n := len(strings.Fields(versionsOf(b, pkg))); n > 2 {
					t.Fatalf("seed %d, day %d: %s holds %d masked versions: %+v", seed, d, pkg, n, b.Entries)
				}
			}
			if err := b.Save(root); err != nil {
				t.Fatalf("seed %d, day %d: %v", seed, d, err)
			}
		}
	}
}

// A run takes back a version it could not publish (Remove, then Place with what is
// left): the partner it had completed the set for keeps the clock it had.
func TestCooldownGroup_ATakenBackVersionLeavesTheSetsAsTheyWere(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bump(b, pairAt(pkgA, "1", 0))
	bump(b, pairAt(pkgA, "2", 2))
	a3, b1 := pairAt(pkgA, "3", 4), pairAt(pkgB, "1", 4)
	b.Add(a3)
	b.Add(b1)
	b.Place([]cooldown.Entry{a3, b1})
	b.Remove(pkgB, "1")
	b.Place([]cooldown.Entry{a3})
	if gone := b.Superseded(pkgA, pkgA, "3", installs("")); len(gone) != 1 || gone[0].Version != "2" {
		t.Errorf("a-3 replaces %v, want a-2 alone", gone)
	}
	if got := sweptOn(b, 7); got != "a-1" {
		t.Errorf("day 7: lifted %q, want a-1", got)
	}
}

// Two events in one second, or after the clock was set back, are still two sets.
func TestCooldownGroup_EventsOfOneSecondStayApart(t *testing.T) {
	for name, shift := range map[string]time.Duration{"the same second": 0, "an hour earlier": -time.Hour} {
		t.Run(name, func(t *testing.T) {
			b := &cooldown.Block{Days: 7}
			bumpRun(b, pairAt(pkgA, "1", 0), pairAt(pkgB, "1", 0))
			for _, v := range []string{"2", "3"} {
				e := pairAt(pkgA, v, 0)
				e.Since = e.Since.Add(shift)
				bump(b, e)
			}
			if got := versionsOf(b, pkgA); got != "1 3" {
				t.Errorf("a: masked %q, want 1 3", got)
			}
			if _, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf(pkgB, "1")}); err != nil || len(b.Entries) != 1 {
				t.Errorf("confirming the maturing pair left %+v (%v), want a-3", b.Entries, err)
			}
		})
	}
}

// A release line is a member: a run that brings the second line of a package both
// members have completes the set, and what one run masked in both leaves together.
func TestCooldownGroup_EachReleaseLineIsAMember(t *testing.T) {
	at := func(pkg, version, label string, d int) cooldown.Entry {
		e := pairAt(pkg, version, d)
		e.Line = pkg + label
		return e
	}
	b := &cooldown.Block{Days: 7}
	bumpRun(b, at(pkgA, "1.28.11", "@stable", 0), at(pkgB, "1.29.3", "@dev", 0))
	if gone := bump(b, at(pkgB, "1.28.11", "@stable", 1)); len(gone) != 0 {
		t.Errorf("b-1.28.11 replaced %v, a version of another line", gone)
	}
	if got := sweptOn(b, 7) + "|" + sweptOn(b, 8); got != "|a-1.28.11 b-1.28.11 b-1.29.3" {
		t.Errorf("days 7 and 8: lifted %q, want all three on day 8", got)
	}
}

// The set survives a Save and a Load as first=, equal for the versions of one
// set, and an entry without a group writes none.
func TestCooldownSave_TheSetRoundTrips(t *testing.T) {
	root := writeOverlayMask(t, saveEmptyBlock)
	b := loadOrFatal(t, root)
	late := pairAt(pkgB, "1", 0)
	late.Since = late.Since.Add(3 * time.Second)
	bumpRun(b, pairAt(pkgA, "1", 0), late)
	bump(b, pairAt(pkgA, "2", 2))
	bump(b, pairAt(pkgB, "2", 3))
	bump(b, lined("app-misc/solo", "1", "app-misc/solo", queueT0))
	if err := b.Save(root); err != nil {
		t.Fatal(err)
	}
	text := string(readMask(t, root))
	for first, want := range map[string]int{" first=2026-11-07T07:10:00Z\n": 2, " first=2026-11-09T07:10:00Z\n": 2, " first=": 4} {
		if got := strings.Count(text, first); got != want {
			t.Errorf("%q written %d times, want %d:\n%s", strings.TrimSpace(first), got, want, text)
		}
	}
	back := loadOrFatal(t, root)
	if got := sweptOn(back, 8); got != "solo-1 a-1 b-1" {
		t.Errorf("day 8 after the reload: lifted %q", got)
	}
}

// Blocks bentoolkit 0.66 and 0.67 wrote: one version per member, each with a
// first= of its own or none. They are one set, and the next bump opens the second.
func TestCooldownLoad_AnOlderGroupIsOneSet(t *testing.T) {
	root := writeOverlayMask(t, "# BEGIN bentoo-cooldown format=1 days=7\n"+cooldownHeaderLineNL+
		"# cooldown since=2026-11-07T07:10:00Z origin=autoupdate group="+pairAB+" line=media-libs/a first=2026-11-01T07:10:00Z\n=media-libs/a-1\n"+
		"# cooldown since=2026-11-07T07:10:02Z origin=autoupdate group="+pairAB+" line=media-libs/b\n=media-libs/b-1\n# END bentoo-cooldown\n")
	b := loadOrFatal(t, root)
	if gone := bumpRun(b, pairAt(pkgA, "2", 3), pairAt(pkgB, "2", 3)); len(gone) != 0 {
		t.Errorf("the next run replaced %v", gone)
	}
	if got := sweptOn(b, 7) + "|" + sweptOn(b, 8) + "|" + sweptOn(b, 10); got != "|a-1 b-1|a-2 b-2" {
		t.Errorf("days 7, 8 and 10: lifted %q", got)
	}

	// Two versions of one member and a partner masked after both: one set too.
	b = blockOf(7, pairAt(pkgA, "1", 0), pairAt(pkgA, "2", 2), pairAt(pkgB, "1", 3))
	if got := sweptOn(b, 9) + "|" + sweptOn(b, 10); got != "|a-1 a-2 b-1" {
		t.Errorf("days 9 and 10: lifted %q, want all three on day 10", got)
	}
}

// A run with the clock ahead dates the set in the future. The next bump replaces it,
// as it does for a package in no group; otherwise nothing of the group would leave
// before that date.
func TestCooldownGroup_ASetDatedInTheFutureIsNotFrozen(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	bumpRun(b, pairAt(pkgA, "1", 365), pairAt(pkgB, "1", 365))
	bumpRun(b, pairAt(pkgA, "2", 8), pairAt(pkgB, "2", 8))
	bumpRun(b, pairAt(pkgA, "3", 10), pairAt(pkgB, "3", 10))
	if a, m := versionsOf(b, pkgA), versionsOf(b, pkgB); a != "2 3" || m != "2 3" {
		t.Errorf("masked a %q, b %q; want 2 3 of both", a, m)
	}
	if got := sweptOn(b, 14); got != "" {
		t.Errorf("lifted %q before its 7 days", got)
	}
	if got := sweptOn(b, 15); got != "a-2 b-2" {
		t.Errorf("lifted %q on day 15, want a-2 b-2", got)
	}
}
