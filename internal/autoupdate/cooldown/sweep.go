package cooldown

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// Lift reasons, in the order Sweep applies its rules.
const (
	ReasonStale   = "stale"
	ReasonManual  = "manual"
	ReasonElapsed = "elapsed"
	// ReasonSuperseded is an older masked version of a line whose newer one
	// Release let out ahead of its time: users get the newer one.
	ReasonSuperseded = "superseded"
)

// Lift is one entry leaving the block.
type Lift struct {
	Package, Version string
	// Reason is ReasonElapsed, ReasonManual, ReasonStale, ReasonRegistry,
	// ReasonSuperseded, or the advisory that released the version.
	Reason string
}

// Atom returns the lifted "=cat/pkg-PVR".
func (l Lift) Atom() string { return "=" + l.Package + "-" + l.Version }

// Confirm is one manual confirmation, parsed from "=cat/pkg-N".
type Confirm struct {
	Package, Version string
}

// ParseConfirm reads "=cat/pkg-N".
func ParseConfirm(atom string) (Confirm, error) {
	pkg, ver, err := ParseAtom(atom)
	if err != nil {
		return Confirm{}, err
	}
	return Confirm{Package: pkg, Version: ver}, nil
}

// members returns the packages released together with pkg: the transitive
// union of every group that lists it, or pkg alone. Entries queued before a
// cooldown_with change keep the old group string; the union keeps such a
// group whole instead of letting one member go alone.
func (b *Block) members(pkg string) []string {
	set := map[string]bool{pkg: true}
	for grew := true; grew; {
		grew = false
		for _, e := range b.Entries {
			if e.Group == "" || !set[e.Package] && !anyMember(e.Group, set) {
				continue
			}
			for _, m := range strings.Split(e.Group, ",") {
				if !set[m] {
					set[m], grew = true, true
				}
			}
		}
	}
	out := make([]string, 0, len(set))
	for m := range set {
		out = append(out, m)
	}
	slices.Sort(out)
	return out
}

func anyMember(group string, set map[string]bool) bool {
	for _, m := range strings.Split(group, ",") {
		if set[m] {
			return true
		}
	}
	return false
}

// liftSet records one reason per entry index; the first rule to claim an
// entry names it.
type liftSet map[int]string

func (s liftSet) claim(i int, reason string) {
	if _, done := s[i]; !done {
		s[i] = reason
	}
}

// leaving returns the entries that go when named is released ahead of its time:
// the versions of its release line up to it, or for a grouped version its set and
// the older one.
func (b *Block) leaving(named Entry) []int {
	if b.grouped(named.Package) {
		set, older := b.setOf(named.Package, named.Version)
		return slices.Concat(older, set)
	}
	if i := b.index(named.Package, named.Version); i >= 0 {
		named = b.Entries[i]
	}
	var out []int
	for i, e := range b.Entries {
		if b.sameLine(e, named) && ebuild.CompareVersions(e.Version, named.Version) <= 0 {
			out = append(out, i)
		}
	}
	return out
}

// manualRule lifts, for each confirm, the entries leaving with it.
func (b *Block) manualRule(s liftSet, confirms []Confirm) {
	for _, c := range confirms {
		for _, i := range b.leaving(Entry{Package: c.Package, Version: c.Version}) {
			s.claim(i, ReasonManual)
		}
	}
}

// index is the position of the entry =pkg-version, -1 when there is none.
func (b *Block) index(pkg, version string) int {
	return slices.IndexFunc(b.Entries, func(e Entry) bool { return e.Package == pkg && e.Version == version })
}

// Sweep decides every lift and removes the lifted entries from b, which it
// returns as rest (keeping the load-time hash Save checks). Each entry is
// lifted once, by the first rule that applies:
//
//   - stale: exists(pkg, ver) reports the ebuild gone;
//   - manual: a confirm of =pkg-N lifts the entries <= N of its release line,
//     and a grouped package's confirm lifts N's set and the older one;
//   - elapsed: now >= EntryEligible lifts the entry; the versions of one set
//     share that time.
//
// A Since after now counts as now. What this host has installed decides
// nothing: every user of the overlay reads the block, and the host that writes
// it links cooldown.unmask, so it may run a version the day it is masked.
func Sweep(b *Block, now time.Time, confirms []Confirm, exists func(pkg, ver string) bool) (lifts []Lift, rest *Block) {
	s := liftSet{}
	for i, e := range b.Entries {
		if !exists(e.Package, e.Version) {
			s.claim(i, ReasonStale)
		}
	}
	b.manualRule(s, confirms)
	for i, e := range b.Entries {
		if due := b.dueAt(e, now); !now.Before(due) {
			s.claim(i, ReasonElapsed)
		}
	}
	return b.apply(s), b
}

// apply removes the claimed entries and returns their lifts in entry order.
func (b *Block) apply(s liftSet) []Lift {
	var lifts []Lift
	kept := b.Entries[:0:0]
	for i, e := range b.Entries {
		if reason, ok := s[i]; ok {
			lifts = append(lifts, Lift{Package: e.Package, Version: e.Version, Reason: reason})
			continue
		}
		kept = append(kept, e)
	}
	b.Entries = kept
	return lifts
}

// ConfirmLift applies only the manual rule, for `bentoo overlay cooldown
// confirm`. Every confirmed atom must be in the block: the first that is not
// is an error naming it, and nothing is lifted.
func ConfirmLift(b *Block, confirms []Confirm) ([]Lift, error) {
	for _, c := range confirms {
		if b.index(c.Package, c.Version) < 0 {
			return nil, fmt.Errorf("=%s-%s is not in the cooldown block", c.Package, c.Version)
		}
	}
	s := liftSet{}
	b.manualRule(s, confirms)
	return b.apply(s), nil
}

// Release lifts the entry =pkg-version for reason, ahead of its time, and what
// leaves with it: the older versions of its release line, or for a grouped package
// its set and the older one. A version users get a newer one than leaves as
// ReasonSuperseded. Newer masked versions keep waiting. An entry that is not in
// the block lifts nothing.
func (b *Block) Release(pkg, version, reason string) []Lift {
	if b.index(pkg, version) < 0 {
		return nil
	}
	leaving := b.leaving(Entry{Package: pkg, Version: version})
	s := liftSet{}
	for _, i := range leaving {
		e, why := b.Entries[i], reason
		if slices.ContainsFunc(leaving, func(j int) bool {
			return b.sameLine(b.Entries[j], e) && ebuild.CompareVersions(b.Entries[j].Version, e.Version) > 0
		}) {
			why = ReasonSuperseded
		}
		s.claim(i, why)
	}
	return b.apply(s)
}
