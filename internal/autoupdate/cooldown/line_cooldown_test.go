package cooldown_test

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

func lined(pkg, version, line string, since time.Time) cooldown.Entry {
	e := entry(pkg, version, since)
	e.Line = line
	return e
}

// installs answers version for every line.
func installs(version string) cooldown.Installable {
	return func(string, string) string { return version }
}

// bump masks version as the newest of its line, as an apply does: the entry is
// added, then what it replaces is dropped.
func bump(b *cooldown.Block, e cooldown.Entry) []string {
	superseded := b.Superseded(e.Package, e.Line, e.Version, installs(""))
	b.Add(e)
	var gone []string
	for _, s := range superseded {
		b.Remove(s.Package, s.Version)
		gone = append(gone, s.Version)
	}
	return gone
}

func versionsOf(b *cooldown.Block, pkg string) string {
	var vers []string
	for _, e := range b.Entries {
		if e.Package == pkg {
			vers = append(vers, e.Version)
		}
	}
	return strings.Join(vers, " ")
}

// A release line holds two versions: the oldest keeps its clock whatever is
// bumped after it, and each new version replaces only the latest.
func TestCooldownLine_TheOldestMaturesWhileTheLatestIsReplaced(t *testing.T) {
	const pkg, line = "app-editors/zed", "app-editors/zed@preview"
	b := &cooldown.Block{Days: 7}
	for _, step := range []struct {
		version  string
		day      int
		gone     string
		remained string
	}{
		{"1.28.0_pre", 0, "", "1.28.0_pre"},
		{"1.28.1_pre", 2, "", "1.28.0_pre 1.28.1_pre"},
		{"1.28.2_pre", 4, "1.28.1_pre", "1.28.0_pre 1.28.2_pre"},
		{"1.28.3_pre", 5, "1.28.2_pre", "1.28.0_pre 1.28.3_pre"},
	} {
		gone := bump(b, lined(pkg, step.version, line, queueT0.Add(day(step.day))))
		if strings.Join(gone, " ") != step.gone || versionsOf(b, pkg) != step.remained {
			t.Fatalf("day %d: replaced %v, masked %q; want %q and %q", step.day, gone, versionsOf(b, pkg), step.gone, step.remained)
		}
	}
	lifts, rest := cooldown.Sweep(b, queueT0.Add(day(7)), nil, everyEbuildExists)
	if len(lifts) != 1 || lifts[0].Version != "1.28.0_pre" || lifts[0].Reason != "elapsed" {
		t.Fatalf("lifts at day 7 = %v, want 1.28.0_pre alone, elapsed", lifts)
	}
	// The latest took its place with the time it was masked at.
	last, _ := findEntry(rest, pkg, "1.28.3_pre")
	if due := rest.EntryEligible(last); !due.Equal(queueT0.Add(day(12))) {
		t.Errorf("1.28.3_pre eligible %s, want its own 7 days after day 5", due)
	}
}

// An upstream that releases every day, for sixty days: no version leaves before
// its own days, the line never holds more than two, and users never wait twice
// the days for the next version.
func TestCooldownLine_ADailyUpstreamNeitherStarvesNorReleasesEarly(t *testing.T) {
	const pkg = "media-video/foo"
	b := &cooldown.Block{Days: 7}
	since := map[string]time.Time{}
	lastRelease, released := queueT0, 0
	for d := range 60 {
		now := queueT0.Add(day(d))
		lifts, _ := cooldown.Sweep(b, now, nil, everyEbuildExists)
		for _, l := range lifts {
			if age := now.Sub(since[l.Version]); age < day(7) {
				t.Errorf("day %d: %s released after %s", d, l.Version, age)
			}
			if wait := now.Sub(lastRelease); wait > day(14) {
				t.Errorf("day %d: %s since the last release", d, wait)
			}
			lastRelease = now
			released++
		}
		v := "1." + strconv.Itoa(d)
		since[v] = now
		bump(b, lined(pkg, v, pkg, now))
		if n := len(b.Entries); n > 2 {
			t.Fatalf("day %d: %d masked versions, want at most 2", d, n)
		}
	}
	// Day 7 releases day 0's; the one masked on day 6 takes over: every 6 days.
	if released != 9 {
		t.Errorf("%d versions released in 60 days, want 9", released)
	}
}

// Lines are independent, and an entry with no line (a manual add) replaces
// nothing and is never replaced.
func TestCooldownLine_OtherLinesAndManualEntriesStay(t *testing.T) {
	const pkg = "net-libs/nodejs"
	b := &cooldown.Block{Days: 7}
	b.Add(entry(pkg, "22.1.0", queueT0))
	bump(b, lined(pkg, "24.1.0", pkg+":24", queueT0))
	bump(b, lined(pkg, "24.2.0", pkg+":24", queueT0.Add(day(1))))
	bump(b, lined(pkg, "26.1.0", pkg+":26", queueT0))
	bump(b, lined(pkg, "26.2.0", pkg+":26", queueT0.Add(day(1))))
	if gone := bump(b, lined(pkg, "26.3.0", pkg+":26", queueT0.Add(day(2)))); strings.Join(gone, " ") != "26.2.0" {
		t.Errorf("replaced %v, want 26.2.0 alone", gone)
	}
	if got := versionsOf(b, pkg); got != "22.1.0 24.1.0 24.2.0 26.1.0 26.3.0" {
		t.Errorf("masked %q", got)
	}
	if got := b.Superseded(pkg, "", "27", installs("")); got != nil {
		t.Errorf("a version of no line replaces %v, want nothing", got)
	}
}

// Applying again a version that is already masked replaces nothing, whichever
// of the two it is.
func TestCooldownLine_MaskingAMaskedVersionAgainReplacesNothing(t *testing.T) {
	const pkg = "dev-libs/foo"
	for _, again := range []string{"1.0", "1.1"} {
		b := blockOf(7, lined(pkg, "1.0", pkg, queueT0), lined(pkg, "1.1", pkg, queueT0.Add(day(1))))
		if gone := bump(b, lined(pkg, again, pkg, queueT0.Add(day(3)))); len(gone) != 0 {
			t.Errorf("masking %s again replaced %v", again, gone)
		}
		if e, _ := findEntry(b, pkg, "1.0"); !e.Since.Equal(queueT0) {
			t.Errorf("masking %s again moved 1.0 to %s", again, e.Since)
		}
	}
}

// A replaced version whose ebuild could not be removed stays masked, and the
// next bump takes it out with the one it replaces.
func TestCooldownLine_ALeftoverGoesWithTheNextBump(t *testing.T) {
	const pkg = "dev-libs/foo"
	b := blockOf(7, lined(pkg, "1.0", pkg, queueT0), lined(pkg, "1.1", pkg, queueT0.Add(day(1))), lined(pkg, "1.2", pkg, queueT0.Add(day(2))))
	if gone := bump(b, lined(pkg, "1.3", pkg, queueT0.Add(day(3)))); strings.Join(gone, " ") != "1.1 1.2" {
		t.Errorf("replaced %v, want 1.1 and 1.2", gone)
	}
}

const pairAB = "media-libs/a,media-libs/b"

func pairLined(pkg, version string, since time.Time) cooldown.Entry {
	e := lined(pkg, version, pkg, since)
	e.Group = pairAB
	return e
}

// twoGenerations is a coupled pair bumped twice, on day 0 and on day 3.
func twoGenerations() *cooldown.Block {
	return blockOf(7,
		pairLined("media-libs/a", "1", queueT0), pairLined("media-libs/a", "2", queueT0.Add(day(3))),
		pairLined("media-libs/b", "1", queueT0.Add(time.Minute)), pairLined("media-libs/b", "2", queueT0.Add(day(3))),
	)
}

// The two versions of a coupled pair leave as two sets: the maturing pair does
// not wait for the latest one, and neither pair is split.
func TestCooldownGroup_TheMaturingVersionsLeaveTogether(t *testing.T) {
	b := twoGenerations()
	if lifts, _ := cooldown.Sweep(b, queueT0.Add(day(7)), nil, everyEbuildExists); len(lifts) != 0 {
		t.Errorf("lifts %v while b-1 has a minute to go, want none", lifts)
	}
	lifts, rest := cooldown.Sweep(b, queueT0.Add(day(7)+time.Minute), nil, everyEbuildExists)
	expectSweep(t, lifts, rest,
		map[liftKey]string{{"media-libs/a", "1"}: "elapsed", {"media-libs/b", "1"}: "elapsed"},
		[]liftKey{{"media-libs/a", "2"}, {"media-libs/b", "2"}})
	lifts, rest = cooldown.Sweep(rest, queueT0.Add(day(10)), nil, everyEbuildExists)
	expectSweep(t, lifts, rest,
		map[liftKey]string{{"media-libs/a", "2"}: "elapsed", {"media-libs/b", "2"}: "elapsed"}, nil)
}

// confirm releases a version, the partners' versions that go with it and what is
// older, and leaves the newer pair waiting.
func TestCooldownGroup_ConfirmStopsAtTheVersionNamed(t *testing.T) {
	b := twoGenerations()
	lifts, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf("media-libs/b", "1")})
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b,
		map[liftKey]string{{"media-libs/a", "1"}: "manual", {"media-libs/b", "1"}: "manual"},
		[]liftKey{{"media-libs/a", "2"}, {"media-libs/b", "2"}})

	b = twoGenerations()
	if lifts, err = cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf("media-libs/a", "2")}); err != nil || len(lifts) != 4 {
		t.Errorf("confirming the latest = %v, %v; want all four", lifts, err)
	}
}

// A version masked before its partner had one never leaves alone: it waits for
// the first set that holds every member.
func TestCooldownGroup_AVersionMaskedAloneWaitsForItsPartner(t *testing.T) {
	late := blockOf(7, pairLined("media-libs/a", "1", queueT0), pairLined("media-libs/b", "1", queueT0.Add(day(2))))
	if due := eligible(late, "media-libs/a"); !due.Equal(queueT0.Add(day(9))) {
		t.Errorf("a-1 eligible %s, want day 9: b-1 joined it", due)
	}
	beside := blockOf(7, pairLined("media-libs/a", "1", queueT0), pairLined("media-libs/a", "2", queueT0.Add(day(3))),
		pairLined("media-libs/b", "2", queueT0.Add(day(3))))
	if due := eligible(beside, "media-libs/a"); !due.Equal(queueT0.Add(day(10))) {
		t.Errorf("a-1 eligible %s, want day 10: there is no b-1 to go with it", due)
	}
	if due := eligible(beside, "media-libs/b"); !due.Equal(queueT0.Add(day(10))) {
		t.Errorf("b-2 eligible %s, want day 10", due)
	}
}

// A partner masked alone leaves the group with an unmatched version: the pair
// both members have is what matures, never the version without a partner, whose
// ebuild the other one may pin (~dev-util/mesa_clc-${PV}).
func TestCooldownGroup_TheMatchingPairMaturesNotTheOneMaskedAlone(t *testing.T) {
	b := blockOf(7, pairLined("media-libs/a", "1.1", queueT0),
		pairLined("media-libs/a", "1.2", queueT0.Add(day(3))), pairLined("media-libs/b", "1.2", queueT0.Add(day(3))))
	if gone := bump(b, pairLined("media-libs/a", "1.3", queueT0.Add(day(5)))); strings.Join(gone, " ") != "1.1" {
		t.Errorf("a: replaced %v, want 1.1, which b never had", gone)
	}
	if gone := bump(b, pairLined("media-libs/b", "1.3", queueT0.Add(day(5)))); len(gone) != 0 {
		t.Errorf("b: replaced %v, want nothing", gone)
	}
	lifts, rest := cooldown.Sweep(b, queueT0.Add(day(10)), nil, everyEbuildExists)
	expectSweep(t, lifts, rest,
		map[liftKey]string{{"media-libs/a", "1.2"}: "elapsed", {"media-libs/b", "1.2"}: "elapsed"},
		[]liftKey{{"media-libs/a", "1.3"}, {"media-libs/b", "1.3"}})
}

// A version added by hand names no line, yet it is the next version of its
// package: the maturing pair keeps its date and is released without it.
func TestCooldownGroup_AManualVersionFormsTheNextSet(t *testing.T) {
	block := func() *cooldown.Block {
		manual := grouped("media-libs/a", "2", queueT0.Add(day(5)), pairAB)
		manual.Origin = cooldown.OriginManual
		return blockOf(7, pairLined("media-libs/a", "1", queueT0), pairLined("media-libs/b", "1", queueT0), manual)
	}
	first := map[liftKey]string{{"media-libs/a", "1"}: "elapsed", {"media-libs/b", "1"}: "elapsed"}
	left := []liftKey{{"media-libs/a", "2"}}
	lifts, rest := cooldown.Sweep(block(), queueT0.Add(day(7)), nil, everyEbuildExists)
	expectSweep(t, lifts, rest, first, left)

	b := block()
	lifts, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf("media-libs/a", "1")})
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b, map[liftKey]string{{"media-libs/a", "1"}: "manual", {"media-libs/b", "1"}: "manual"}, left)

	b = block()
	expectSweep(t, b.Release("media-libs/b", "1", "why"), b, map[liftKey]string{{"media-libs/a", "1"}: "why", {"media-libs/b", "1"}: "why"}, left)
}

// A pair whose members do not always come out together, over 120 days: users
// never get two versions that do not match, nothing leaves early, and the wait
// for the next pair stays bounded. The cases are the ways a partner trails.
func TestCooldownGroup_APairThatTrailsNeitherSplitsNorStarves(t *testing.T) {
	for name, tc := range map[string]struct {
		trails func(d int) bool // b is one version behind a that day
		longer int              // the longest wait allowed between releases
	}{
		"together":           {func(int) bool { return false }, 14},
		"always one behind":  {func(int) bool { return true }, 15},
		"every other day":    {func(d int) bool { return d%2 == 0 }, 15},
		"one week in two":    {func(d int) bool { return d/7%2 == 0 }, 15},
		"misses a day in 10": {func(d int) bool { return d%10 == 3 }, 15},
	} {
		t.Run(name, func(t *testing.T) {
			b := &cooldown.Block{Days: 7}
			since := map[string]time.Time{}
			users := map[string]int{}
			last, released := 0, 0
			for d := range 120 {
				now := queueT0.Add(day(d))
				lifts, _ := cooldown.Sweep(b, now, nil, everyEbuildExists)
				for _, l := range lifts {
					if age := now.Sub(since[l.Atom()]); age < day(7) {
						t.Errorf("day %d: %s released after %s", d, l.Atom(), age)
					}
					v, err := strconv.Atoi(l.Version)
					if err != nil {
						t.Fatal(err)
					}
					users[l.Package] = max(users[l.Package], v)
				}
				if users["media-libs/a"] != users["media-libs/b"] {
					t.Fatalf("day %d: users got a-%d with b-%d", d, users["media-libs/a"], users["media-libs/b"])
				}
				if len(lifts) > 0 {
					last, released = d, released+1
				}
				if d-last > tc.longer {
					t.Fatalf("day %d: nothing released since day %d", d, last)
				}
				for _, pkg := range []string{"media-libs/a", "media-libs/b"} {
					v, at := d+1, now
					if pkg == "media-libs/b" && tc.trails(d) {
						v, at = d, now.Add(time.Hour) // the older version, in a run of its own
					}
					if v == 0 {
						continue
					}
					e := pairLined(pkg, strconv.Itoa(v), at)
					if _, have := since[e.Atom()]; have {
						continue
					}
					since[e.Atom()] = at
					bump(b, e)
					if n := len(strings.Fields(versionsOf(b, pkg))); n > 2 {
						t.Fatalf("day %d: %s holds %d masked versions", d, pkg, n)
					}
				}
			}
			if released < 8 {
				t.Errorf("%d releases in 120 days", released)
			}
		})
	}
}

// Partners with version numbers of their own cannot be matched by them; one run
// masks them at one time, and a member masked alone still waits.
func TestCooldownGroup_PartnersNumberedApartPairByTime(t *testing.T) {
	b := blockOf(7, pairLined("media-libs/a", "0.6", queueT0), pairLined("media-libs/b", "3.4", queueT0),
		pairLined("media-libs/a", "0.7", queueT0.Add(day(4))), pairLined("media-libs/b", "3.5", queueT0.Add(day(4))))
	lifts, rest := cooldown.Sweep(b, queueT0.Add(day(7)), nil, everyEbuildExists)
	expectSweep(t, lifts, rest,
		map[liftKey]string{{"media-libs/a", "0.6"}: "elapsed", {"media-libs/b", "3.4"}: "elapsed"},
		[]liftKey{{"media-libs/a", "0.7"}, {"media-libs/b", "3.5"}})

	b = blockOf(7, pairLined("media-libs/a", "0.6", queueT0), pairLined("media-libs/a", "0.7", queueT0.Add(day(2))),
		pairLined("media-libs/b", "3.5", queueT0.Add(day(3))))
	if lifts, _ := cooldown.Sweep(b, queueT0.Add(day(9)), nil, everyEbuildExists); len(lifts) != 0 {
		t.Errorf("lifted %v before the partner's 7 days", lifts)
	}
}

// Two release lines of one coupled pair: confirming a version of one line leaves
// the other line's pair waiting, although that one was masked first.
func TestCooldownGroup_ConfirmStaysInItsLines(t *testing.T) {
	at := func(pkg, version, label string, d int) cooldown.Entry {
		e := pairLined(pkg, version, queueT0.Add(day(d)))
		e.Line = pkg + label
		return e
	}
	b := blockOf(7, at("media-libs/a", "1.28.1", "@stable", 0), at("media-libs/b", "1.28.1", "@stable", 0),
		at("media-libs/a", "1.29.3", "@dev", 2), at("media-libs/b", "1.29.3", "@dev", 2))
	lifts, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf("media-libs/a", "1.29.3")})
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b,
		map[liftKey]string{{"media-libs/a", "1.29.3"}: "manual", {"media-libs/b", "1.29.3"}: "manual"},
		[]liftKey{{"media-libs/a", "1.28.1"}, {"media-libs/b", "1.28.1"}})
}

// An entry that names no line is of the one ResolveLines finds: it matures, and
// a release or a confirm of its line takes it along, but a bump never replaces a
// version masked by hand. An entry found to be of another line stays.
func TestCooldownLine_AnEntryWithoutALineFollowsTheOneFoundForIt(t *testing.T) {
	const pkg, line = "net-libs/nodejs", "net-libs/nodejs:26"
	hand := func(version string, d int) cooldown.Entry {
		e := entry(pkg, version, queueT0.Add(day(d)))
		e.Origin = cooldown.OriginManual
		return e
	}
	block := func(es ...cooldown.Entry) *cooldown.Block {
		b := blockOf(7, append(es, hand("24.1", 0))...)
		b.ResolveLines(func(e cooldown.Entry) (string, bool) { return pkg + ":" + e.Version[:2], true })
		return b
	}
	b := block(hand("26.1", 0), lined(pkg, "26.2", line, queueT0.Add(day(1))))
	if gone := bump(b, lined(pkg, "26.3", line, queueT0.Add(day(2)))); strings.Join(gone, " ") != "26.2" {
		t.Errorf("replaced %v, want 26.2: the version masked by hand matures", gone)
	}
	b = block(lined(pkg, "26.1", line, queueT0), hand("26.2", 1))
	if gone := bump(b, lined(pkg, "26.3", line, queueT0.Add(day(2)))); len(gone) != 0 {
		t.Errorf("replaced %v, want the version masked by hand kept", gone)
	}
	want := map[liftKey]string{{pkg, "26.1"}: "superseded", {pkg, "26.2"}: "why"}
	b = block(hand("26.1", 0), lined(pkg, "26.2", line, queueT0.Add(day(1))))
	expectSweep(t, b.Release(pkg, "26.2", "why"), b, want, []liftKey{{pkg, "24.1"}})

	b = block(hand("26.1", 0), lined(pkg, "26.2", line, queueT0.Add(day(1))))
	lifts, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf(pkg, "26.2")})
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b, map[liftKey]string{{pkg, "26.1"}: "manual", {pkg, "26.2"}: "manual"}, []liftKey{{pkg, "24.1"}})
}

// A masked version below the one users can install matures for nobody: the next
// bump takes it out, and the newest one that still matters keeps its clock.
func TestCooldownLine_AVersionBelowTheInstallableOneIsReplaced(t *testing.T) {
	const pkg = "dev-libs/foo"
	b := blockOf(7, lined(pkg, "1.1", pkg, queueT0), lined(pkg, "1.3", pkg, queueT0.Add(day(2))))
	got := b.Superseded(pkg, pkg, "1.4", installs("1.2"))
	if len(got) != 1 || got[0].Version != "1.1" {
		t.Errorf("replaced %v, want 1.1 alone", got)
	}
}

// Align gives coupled versions masked seconds apart one time, never an earlier
// one, and leaves everything else alone.
func TestCooldownGroup_AlignOnlyMovesTheRunForward(t *testing.T) {
	b := twoGenerations()
	run := []cooldown.Entry{{Package: "media-libs/a", Version: "2"}, {Package: "media-libs/b", Version: "2"}, {Package: "media-libs/a", Version: "9"}}
	b.Align(run, queueT0.Add(day(3)+5*time.Second))
	b.Align(run, queueT0)
	for _, e := range b.Entries {
		want := queueT0
		switch {
		case e.Version == "2":
			want = queueT0.Add(day(3) + 5*time.Second)
		case e.Package == "media-libs/b":
			want = queueT0.Add(time.Minute)
		}
		if !e.Since.Equal(want) {
			t.Errorf("%s since %s, want %s", e.Atom(), e.Since, want)
		}
	}
}

// Both versions of a line follow the registry: a changed cooldown_days reaches
// each, and 0 lets both out.
func TestCooldownLine_ReconcileReachesBothVersions(t *testing.T) {
	const pkg = "dev-libs/foo"
	b := blockOf(7, lined(pkg, "1.0", pkg, queueT0), lined(pkg, "1.1", pkg, queueT0.Add(day(1))))
	if lifts, retimed := b.Reconcile(map[string]cooldown.LinePolicy{pkg: {Days: 3}}); len(lifts) != 0 || len(retimed) != 2 {
		t.Errorf("days=3: lifts %v retimed %v, want both retimed", lifts, retimed)
	}
	if due := eligible(b, pkg); !due.Equal(queueT0.Add(day(3))) {
		t.Errorf("eligible %s, want day 3", due)
	}
	if lifts, _ := b.Reconcile(map[string]cooldown.LinePolicy{pkg: {Off: true}}); len(lifts) != 2 || len(b.Entries) != 0 {
		t.Errorf("cooldown_days = 0: lifts %v, left %v; want both released", lifts, b.Entries)
	}
}

// days= on an entry (a record's cooldown_days) overrides the block's.
func TestCooldownEntryDays_OverridesTheBlock(t *testing.T) {
	b := &cooldown.Block{Days: 7}
	e := entry("dev-libs/foo", "1.0", queueT0)
	e.Days = 2
	b.Add(e)
	if due := b.EntryEligible(b.Entries[0]); !due.Equal(queueT0.Add(day(2))) {
		t.Errorf("EntryEligible = %s, want T0+2d", due)
	}
}

// line= and days= survive a Save and a Load, two versions of one line render in
// version order, and an entry without the keys renders as before.
func TestCooldownSave_LineAndDaysRoundTrip(t *testing.T) {
	root := writeOverlayMask(t, saveEmptyBlock)
	b := loadOrFatal(t, root)
	for i, v := range []string{"1.28.0_pre", "1.28.1_pre"} {
		e := lined("app-editors/zed", v, "app-editors/zed@preview", queueT0.Add(day(2*i)))
		e.Days = 3
		b.Add(e)
	}
	b.Add(entry("dev-libs/plain", "1.0", queueT0))
	if err := b.Save(root); err != nil {
		t.Fatalf("Save: %v", err)
	}
	const want = "# cooldown since=2026-11-07T07:10:00Z origin=autoupdate line=app-editors/zed@preview days=3\n=app-editors/zed-1.28.0_pre\n" +
		"# cooldown since=2026-11-09T07:10:00Z origin=autoupdate line=app-editors/zed@preview days=3\n=app-editors/zed-1.28.1_pre\n" +
		"# cooldown since=2026-11-07T07:10:00Z origin=autoupdate\n=dev-libs/plain-1.0\n# END bentoo-cooldown\n"
	if text := string(readMask(t, root)); !strings.HasSuffix(text, want) {
		t.Errorf("rendered:\n%s\nwant it to end in:\n%s", text, want)
	}
	back := loadOrFatal(t, root)
	if got, ok := findEntry(back, "app-editors/zed", "1.28.1_pre"); !ok || got.Line != "app-editors/zed@preview" || got.Days != 3 {
		t.Errorf("read back %+v, want line and days preserved", got)
	}
}

// A block written by bentoolkit up to 0.67 is read as it is. Its first= no
// longer releases anything: the version waits its own days, and the next Save
// writes it without the key.
func TestCooldownLoad_AnOlderBlocksFirstReleasesNothing(t *testing.T) {
	root := writeOverlayMask(t, "# BEGIN bentoo-cooldown format=1 days=7\n"+cooldownHeaderLineNL+
		"# cooldown since=2026-11-27T07:10:00Z origin=autoupdate line=dev-util/fast first=2026-11-07T07:10:00Z\n=dev-util/fast-1.20\n# END bentoo-cooldown\n")
	b := loadOrFatal(t, root)
	if due := eligible(b, "dev-util/fast"); !due.Equal(queueT0.Add(day(27))) {
		t.Errorf("eligible %s, want 7 days after since; first= + 21 days would release a day-old version", due)
	}
	if err := b.Save(root); err != nil {
		t.Fatal(err)
	}
	if text := string(readMask(t, root)); strings.Contains(text, "first=") || !strings.Contains(text, " line=dev-util/fast\n=dev-util/fast-1.20\n") {
		t.Errorf("saved:\n%s", text)
	}
}

// first= after since, and days= out of range, are malformed.
func TestCooldownLoad_RejectsBadLineFields(t *testing.T) {
	for name, comment := range map[string]string{
		"first after since": "# cooldown since=2026-11-07T00:00:00Z origin=autoupdate first=2026-11-08T00:00:00Z",
		"days zero":         "# cooldown since=2026-11-07T00:00:00Z origin=autoupdate days=0",
		"days not a number": "# cooldown since=2026-11-07T00:00:00Z origin=autoupdate days=x",
		"first not a time":  "# cooldown since=2026-11-07T00:00:00Z origin=autoupdate first=yesterday",
	} {
		t.Run(name, func(t *testing.T) {
			root := writeOverlayMask(t, "# BEGIN bentoo-cooldown format=1 days=7\n"+cooldownHeaderLineNL+comment+"\n=dev-libs/foo-1.0\n# END bentoo-cooldown\n")
			if _, err := cooldown.Load(root); err == nil {
				t.Errorf("Load accepted %q", comment)
			}
		})
	}
}

// Partners with numbers of their own, whose version of one is the one the other
// had a bump before: libopenshot-audio 1.3, libopenshot 1.4 and openshot 4.4 in
// one run, then 1.4, 1.5 and 4.5. The shared numbers pair nothing, since what a
// run masked together is what belongs together: every set users get comes from
// one run, and a fast upstream delays none.
func TestCooldownGroup_AnAccidentalSharedNumberPairsNothing(t *testing.T) {
	audio, lib, app := "media-libs/libopenshot-audio", "media-libs/libopenshot", "media-video/openshot"
	for name, tc := range map[string]struct {
		members map[string]int // the first minor version of each
		every   int            // days between runs
	}{
		"three members, every 5 days": {map[string]int{audio: 3, lib: 4, app: 40}, 5},
		"three members, every day":    {map[string]int{audio: 3, lib: 4, app: 40}, 1},
		"two members, every 3 days":   {map[string]int{audio: 3, lib: 4}, 3},
		"two versions apart":          {map[string]int{audio: 3, lib: 5}, 2},
	} {
		t.Run(name, func(t *testing.T) {
			pkgs := slices.Sorted(maps.Keys(tc.members))
			b := &cooldown.Block{Days: 7}
			run := map[string]int{} // the run that masked each atom
			last := 0
			for d := range 90 {
				lifts, _ := cooldown.Sweep(b, queueT0.Add(day(d)), nil, everyEbuildExists)
				if len(lifts) > 0 {
					last = d
					if len(lifts) != len(pkgs) {
						t.Fatalf("day %d: lifted %v, want one version of each member", d, lifts)
					}
				}
				for _, l := range lifts {
					if run[l.Atom()] != run[lifts[0].Atom()] {
						t.Fatalf("day %d: lifted %v, which no run masked together", d, lifts)
					}
				}
				if d-last > 14 {
					t.Fatalf("day %d: nothing released since day %d, masked %v", d, last, b.Entries)
				}
				if d%tc.every != 0 {
					continue
				}
				for _, pkg := range pkgs {
					e := lined(pkg, "1."+strconv.Itoa(tc.members[pkg]+d/tc.every), pkg, queueT0.Add(day(d)))
					e.Group = strings.Join(pkgs, ",")
					run[e.Atom()] = d
					bump(b, e)
				}
			}
		})
	}
}

// One run bumps both release lines of a pair that shares its numbers. The run
// masked both lines at one time, and still each line's pair leaves on its own.
func TestCooldownGroup_OneRunOfTwoLinesStaysTwoPairs(t *testing.T) {
	at := func(pkg, version, label string) cooldown.Entry {
		e := pairLined(pkg, version, queueT0)
		e.Line = pkg + label
		return e
	}
	b := blockOf(7, at("media-libs/a", "1.28.1", "@stable"), at("media-libs/b", "1.28.1", "@stable"),
		at("media-libs/a", "1.29.3", "@dev"), at("media-libs/b", "1.29.3", "@dev"))
	lifts, err := cooldown.ConfirmLift(b, []cooldown.Confirm{confirmOf("media-libs/a", "1.28.1")})
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b,
		map[liftKey]string{{"media-libs/a", "1.28.1"}: "manual", {"media-libs/b", "1.28.1"}: "manual"},
		[]liftKey{{"media-libs/a", "1.29.3"}, {"media-libs/b", "1.29.3"}})
}

// Once the matching pair left, nothing says the versions still masked have a
// match to wait for, so they leave together when the newest is due: holding
// them could be for ever. A member bumped on its own is the usual case.
func TestCooldownGroup_TheLastVersionsLeaveEvenUnmatched(t *testing.T) {
	b := blockOf(7, pairLined("media-libs/a", "1.1", queueT0), pairLined("media-libs/b", "1.1", queueT0),
		pairLined("media-libs/b", "1.2", queueT0.Add(day(2))), pairLined("media-libs/a", "1.3", queueT0.Add(day(4))))
	lifts, rest := cooldown.Sweep(b, queueT0.Add(day(10)), nil, everyEbuildExists)
	expectSweep(t, lifts, rest,
		map[liftKey]string{{"media-libs/a", "1.1"}: "elapsed", {"media-libs/b", "1.1"}: "elapsed"},
		[]liftKey{{"media-libs/a", "1.3"}, {"media-libs/b", "1.2"}})
	lifts, rest = cooldown.Sweep(rest, queueT0.Add(day(11)), nil, everyEbuildExists)
	expectSweep(t, lifts, rest,
		map[liftKey]string{{"media-libs/a", "1.3"}: "elapsed", {"media-libs/b", "1.2"}: "elapsed"}, nil)
}
