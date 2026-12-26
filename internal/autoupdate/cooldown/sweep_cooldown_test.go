package cooldown_test

// Authored for bentoo story 003 (autoupdate cooldown), sub-task 1.3 —
// R3.2, R3.5, R3.7, R4.1, R4.2.
//
// Contract: design.md "Sweep", with the refined signature
//
//	Sweep(b *Block, now time.Time, confirms []Confirm,
//	      exists func(pkg, ver string) bool) (lifts []Lift, rest *Block)
//
// ASSUMPTION (not fixed by the contract excerpt): Confirm is a struct with the
// fields Package ("cat/pkg") and Version (the PVR), mirroring Lift. If the
// implementation names them otherwise, only confirmOf below changes.
//
// Lift reasons: elapsed, manual, stale.
//
// Hostile halves first: the same version in two packages, `pkg` vs `pkg-bin`,
// and a group of THREE (a pair cannot show "every member" vs "any member").

import (
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

var sweepNow = time.Date(2026, 11, 20, 12, 0, 0, 0, time.UTC)

func everyEbuildExists(string, string) bool { return true }

func confirmOf(pkg, version string) cooldown.Confirm {
	return cooldown.Confirm{Package: pkg, Version: version}
}

type liftKey struct{ pkg, version string }

// liftsByAtom indexes lifts by atom and fails on a duplicate: an entry is
// lifted once, whatever number of rules would lift it.
func liftsByAtom(t *testing.T, lifts []cooldown.Lift) map[liftKey]string {
	t.Helper()
	m := map[liftKey]string{}
	for _, l := range lifts {
		k := liftKey{l.Package, l.Version}
		if _, dup := m[k]; dup {
			t.Errorf("%s-%s lifted twice", l.Package, l.Version)
		}
		m[k] = l.Reason
	}
	return m
}

func restAtoms(t *testing.T, rest *cooldown.Block) map[liftKey]bool {
	t.Helper()
	if rest == nil {
		t.Fatal("Sweep returned a nil remaining block")
	}
	m := map[liftKey]bool{}
	for _, e := range rest.Entries {
		m[liftKey{e.Package, e.Version}] = true
	}
	return m
}

// expectSweep asserts the exact lifted set (with reasons; "" = any reason)
// and the exact remaining set.
func expectSweep(t *testing.T, lifts []cooldown.Lift, rest *cooldown.Block, lifted map[liftKey]string, kept []liftKey) {
	t.Helper()
	got := liftsByAtom(t, lifts)
	for k, reason := range lifted {
		r, ok := got[k]
		if !ok {
			t.Errorf("%s-%s was not lifted, want reason %q", k.pkg, k.version, reason)
			continue
		}
		if reason != "" && r != reason {
			t.Errorf("%s-%s lifted with reason %q, want %q", k.pkg, k.version, r, reason)
		}
	}
	for k := range got {
		if _, want := lifted[k]; !want {
			t.Errorf("%s-%s was lifted (%s) and should have stayed masked", k.pkg, k.version, got[k])
		}
	}
	remaining := restAtoms(t, rest)
	for _, k := range kept {
		if !remaining[k] {
			t.Errorf("%s-%s is missing from the remaining block", k.pkg, k.version)
		}
	}
	if len(remaining) != len(kept) {
		t.Errorf("remaining block holds %d entries, want %d: %+v", len(remaining), len(kept), rest.Entries)
	}
}

func blockOf(days int, entries ...cooldown.Entry) *cooldown.Block {
	return &cooldown.Block{Days: days, Entries: entries}
}

// TestCooldownSweep_ElapsedLiftsTheWholeQueueAtTheOldestClock: R3.2. The
// whole queue of a package goes when its OLDEST since is Days old, the
// boundary is inclusive, and a package one second short stays.
func TestCooldownSweep_ElapsedLiftsEachVersionOnItsOwnClock(t *testing.T) {
	b := blockOf(7,
		entry("sys-apps/foo", "1.0", sweepNow.Add(-day(8))),
		entry("sys-apps/foo", "1.1", sweepNow.Add(-day(1))), // its own clock: 6 days to go
		entry("sys-apps/bar", "1.0", sweepNow.Add(-day(7))), // exactly due
		entry("sys-apps/baz", "1.0", sweepNow.Add(-day(7)+time.Second)),
		entry("sys-apps/qux", "1.0", sweepNow.Add(time.Hour)), // clock skew: in the future
	)
	lifts, rest := cooldown.Sweep(b, sweepNow, nil, everyEbuildExists)

	expectSweep(t, lifts, rest,
		map[liftKey]string{
			{"sys-apps/foo", "1.0"}: "elapsed",
			{"sys-apps/bar", "1.0"}: "elapsed",
		},
		[]liftKey{{"sys-apps/foo", "1.1"}, {"sys-apps/baz", "1.0"}, {"sys-apps/qux", "1.0"}})
	if rest != nil && rest.Days != 7 {
		t.Errorf("remaining block Days = %d, want 7", rest.Days)
	}
}

// TestCooldownSweep_ManualConfirmLiftsThatVersionAndOlder: R3.5 / D3.
// Hostile first: the same version of a prefix-named package and of an
// unrelated package stay masked.
func TestCooldownSweep_ManualConfirmLiftsThatVersionAndOlder(t *testing.T) {
	recent := sweepNow.Add(-day(1))
	b := blockOf(7,
		entry("sys-apps/foo", "1.0", recent),
		entry("sys-apps/foo", "1.1", recent),
		entry("sys-apps/foo", "1.2", recent),
		entry("sys-apps/foo-bin", "1.1", recent),
		entry("sys-apps/bar", "1.1", recent),
	)
	lifts, rest := cooldown.Sweep(b, sweepNow,
		[]cooldown.Confirm{confirmOf("sys-apps/foo", "1.1")}, everyEbuildExists)

	expectSweep(t, lifts, rest,
		map[liftKey]string{
			{"sys-apps/foo", "1.0"}: "manual",
			{"sys-apps/foo", "1.1"}: "manual",
		},
		[]liftKey{{"sys-apps/foo", "1.2"}, {"sys-apps/foo-bin", "1.1"}, {"sys-apps/bar", "1.1"}})
}

const groupABC = "dev-lang/a,dev-lang/b,dev-lang/c"

func groupOfThree(sinceA, sinceB, sinceC time.Time) *cooldown.Block {
	return blockOf(7,
		grouped("dev-lang/a", "1.0", sinceA, groupABC),
		grouped("dev-lang/b", "2.0", sinceB, groupABC),
		grouped("dev-lang/c", "3.0", sinceC, groupABC),
		// Not a member: same version as a, name prefixed by a.
		entry("dev-lang/a-bin", "1.0", sinceA),
	)
}

// TestCooldownSweep_AGroupOfThreeLiftsTogether: R4.1 and R4.2. A manual
// confirm of ANY one member lifts every member; the group's clock is its
// oldest member's. The prefix-named non-member stays in both cases.
func TestCooldownSweep_AGroupOfThreeLiftsTogether(t *testing.T) {
	recent := sweepNow.Add(-day(1))

	t.Run("manual confirm of the middle member", func(t *testing.T) {
		lifts, rest := cooldown.Sweep(groupOfThree(recent, recent, recent), sweepNow,
			[]cooldown.Confirm{confirmOf("dev-lang/b", "2.0")}, everyEbuildExists)
		expectSweep(t, lifts, rest,
			map[liftKey]string{
				{"dev-lang/a", "1.0"}: "manual",
				{"dev-lang/b", "2.0"}: "manual",
				{"dev-lang/c", "3.0"}: "manual",
			},
			[]liftKey{{"dev-lang/a-bin", "1.0"}})
	})

	t.Run("not elapsed while a member is still young", func(t *testing.T) {
		lifts, rest := cooldown.Sweep(groupOfThree(recent, recent, sweepNow.Add(-day(8))), sweepNow, nil, everyEbuildExists)
		expectSweep(t, lifts, rest, map[liftKey]string{},
			[]liftKey{{"dev-lang/a", "1.0"}, {"dev-lang/a-bin", "1.0"}, {"dev-lang/b", "2.0"}, {"dev-lang/c", "3.0"}})
	})

	t.Run("elapsed on the newest member", func(t *testing.T) {
		lifts, rest := cooldown.Sweep(groupOfThree(sweepNow.Add(-day(7)), sweepNow.Add(-day(9)), sweepNow.Add(-day(8))), sweepNow, nil, everyEbuildExists)
		expectSweep(t, lifts, rest,
			map[liftKey]string{
				{"dev-lang/a", "1.0"}: "elapsed",
				{"dev-lang/b", "2.0"}: "elapsed",
				{"dev-lang/c", "3.0"}: "elapsed",
				// Not a member: lifted on its own clock (it shares sinceA).
				{"dev-lang/a-bin", "1.0"}: "elapsed",
			},
			nil)
	})
}

// TestCooldownSweep_AnEntryWhoseEbuildIsGoneIsLiftedStale: R3.7. Only the
// missing version goes; its queue-mate whose ebuild exists stays.
func TestCooldownSweep_AnEntryWhoseEbuildIsGoneIsLiftedStale(t *testing.T) {
	recent := sweepNow.Add(-day(1))
	b := blockOf(7, entry("sys-apps/foo", "1.0", recent), entry("sys-apps/foo", "1.1", recent))
	exists := func(pkg, ver string) bool { return pkg != "sys-apps/foo" || ver != "1.1" }

	lifts, rest := cooldown.Sweep(b, sweepNow, nil, exists)

	expectSweep(t, lifts, rest,
		map[liftKey]string{{"sys-apps/foo", "1.1"}: "stale"},
		[]liftKey{{"sys-apps/foo", "1.0"}})
}

// TestCooldownSweep_EachEntryGoesByTheRuleThatApplies: one sweep lifts by time
// and by hand, and leaves an entry neither reaches.
func TestCooldownSweep_EachEntryGoesByTheRuleThatApplies(t *testing.T) {
	b := blockOf(7,
		entry("sys-apps/old", "1.0", sweepNow.Add(-day(9))),
		entry("sys-apps/confirmed", "1.0", sweepNow.Add(-day(1))),
		entry("sys-apps/recent", "1.0", sweepNow.Add(-day(1))),
	)
	lifts, rest := cooldown.Sweep(b, sweepNow,
		[]cooldown.Confirm{confirmOf("sys-apps/confirmed", "1.0")}, everyEbuildExists)

	expectSweep(t, lifts, rest,
		map[liftKey]string{
			{"sys-apps/old", "1.0"}:       "elapsed",
			{"sys-apps/confirmed", "1.0"}: "manual",
		},
		[]liftKey{{"sys-apps/recent", "1.0"}})
}

// TestCooldownSweep_AnEntryEveryRuleWouldLiftIsLiftedOnce: elapsed and
// confirmed at the same time still produce one Lift, and the remaining entries
// keep every field.
func TestCooldownSweep_AnEntryEveryRuleWouldLiftIsLiftedOnce(t *testing.T) {
	keep := grouped("sys-apps/other", "4.0", sweepNow.Add(-day(1)), "")
	keep.Origin = "manual"
	b := blockOf(7, entry("sys-apps/foo", "1.0", sweepNow.Add(-day(9))), keep)

	lifts, rest := cooldown.Sweep(b, sweepNow, []cooldown.Confirm{confirmOf("sys-apps/foo", "1.0")}, everyEbuildExists)

	expectSweep(t, lifts, rest, map[liftKey]string{{"sys-apps/foo", "1.0"}: ""}, []liftKey{{"sys-apps/other", "4.0"}})
	if rest != nil && len(rest.Entries) == 1 {
		if got := rest.Entries[0]; !got.Since.Equal(keep.Since) || got.Origin != "manual" {
			t.Errorf("the remaining entry lost a field: %+v, want %+v", got, keep)
		}
	}
}
