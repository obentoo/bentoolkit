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
)

// Lift is one entry leaving the block.
type Lift struct {
	Package, Version string
	// Reason is ReasonElapsed, ReasonManual, ReasonStale, ReasonRegistry, or
	// the advisory that released the version.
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

func isMember(members []string, pkg string) bool {
	for _, m := range members {
		if m == pkg {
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

// manualRule lifts, for each confirm =pkg-N, every entry of N's release line
// at version N or older; for a grouped package, every entry of every member.
func (b *Block) manualRule(s liftSet, confirms []Confirm) {
	for _, c := range confirms {
		members := b.members(c.Package)
		grouped := len(members) > 1
		line := b.lineOf(c)
		for i, e := range b.Entries {
			switch {
			case grouped && isMember(members, e.Package):
				s.claim(i, ReasonManual)
			case !grouped && e.Package == c.Package && sameLine(e.Line, line) && ebuild.CompareVersions(e.Version, c.Version) <= 0:
				s.claim(i, ReasonManual)
			}
		}
	}
}

// lineOf is the release line of the entry c names, "" when no entry does.
func (b *Block) lineOf(c Confirm) string {
	for _, e := range b.Entries {
		if e.Package == c.Package && e.Version == c.Version {
			return e.Line
		}
	}
	return ""
}

// sameLine reports whether two entries of one package may share a release
// line: they name the same one, or one of them names none (a manual add).
func sameLine(a, b string) bool { return a == "" || b == "" || a == b }

// Sweep decides every lift and removes the lifted entries from b, which it
// returns as rest (keeping the load-time hash Save checks). Each entry is
// lifted once, by the first rule that applies:
//
//   - stale: exists(pkg, ver) reports the ebuild gone;
//   - manual: a confirm of =pkg-N lifts the entries <= N of its release line,
//     and a grouped package's confirm lifts every entry of every member;
//   - elapsed: now >= Eligible lifts the package — or group — whole.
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
		found := false
		for _, e := range b.Entries {
			if e.Package == c.Package && e.Version == c.Version {
				found = true
				break
			}
		}
		if !found {
			return nil, fmt.Errorf("=%s-%s is not in the cooldown block", c.Package, c.Version)
		}
	}
	s := liftSet{}
	b.manualRule(s, confirms)
	return b.apply(s), nil
}

// Release lifts the entry =pkg-version for reason — and, for a grouped
// package, every entry of every member, since a group's versions are only
// installable together. Unlike a confirm it leaves the package's other masked
// versions alone. An entry that is not in the block lifts nothing.
func (b *Block) Release(pkg, version, reason string) []Lift {
	if !slices.ContainsFunc(b.Entries, func(e Entry) bool { return e.Package == pkg && e.Version == version }) {
		return nil
	}
	members := b.members(pkg)
	s := liftSet{}
	for i, e := range b.Entries {
		if len(members) > 1 && isMember(members, e.Package) || e.Package == pkg && e.Version == version {
			s.claim(i, reason)
		}
	}
	return b.apply(s)
}
