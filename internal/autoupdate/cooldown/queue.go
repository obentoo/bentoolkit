package cooldown

import (
	"slices"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// sortEntries orders entries by package, then Gentoo version.
func sortEntries(es []Entry) {
	slices.SortStableFunc(es, func(a, b Entry) int {
		if c := strings.Compare(a.Package, b.Package); c != 0 {
			return c
		}
		return ebuild.CompareVersions(a.Version, b.Version)
	})
}

// Add masks e. It is a no-op returning false when the same Package+Version is
// already present, so a re-apply keeps the original Since. Since is stored in
// UTC, truncated to the second the block format records. A version of a
// cooldown_with group also needs Place. Add never supersedes anything; Superseded
// says what a new version of a release line replaces.
func (b *Block) Add(e Entry) (added bool) {
	for _, have := range b.Entries {
		if have.Package == e.Package && have.Version == e.Version {
			return false
		}
	}
	e.Since = e.Since.UTC().Truncate(time.Second)
	b.Entries = append(b.Entries, e)
	sortEntries(b.Entries)
	return true
}

// Installable returns the newest version of pkg's release line users can install,
// or "" when there is none or nothing says.
type Installable func(pkg, line string) string

// Superseded returns the masked versions of pkg's release line that version,
// already in the block, replaces: those nobody waits for any more (outdated), and
// of the others all but the maturing one. That one stays until its own days are
// over, so an upstream that releases every day still reaches users with a version
// that waited, instead of restarting the wait at every release. A version masked
// by hand is never replaced by a newer one: the maintainer asked for it.
//
// It changes nothing: the caller drops the entries once the new version is
// published.
func (b *Block) Superseded(pkg, line, version string, installable Installable) []Entry {
	if line == "" {
		return nil
	}
	have := installable(pkg, line)
	keep := b.maturing(pkg, line, version, have, installable)
	var gone []Entry
	for _, e := range b.inLine(pkg, line) {
		if e.Version != version && e.Origin != OriginManual && (e.Version != keep || b.outdated(e, have, installable)) {
			gone = append(gone, e)
		}
	}
	return gone
}

// inLine returns the entries known to be of pkg's release line.
func (b *Block) inLine(pkg, line string) []Entry {
	return slices.DeleteFunc(slices.Clone(b.Entries), func(e Entry) bool {
		l, _ := b.lineOf(e)
		return e.Package != pkg || l != line
	})
}

// maturing returns the version of pkg's release line that keeps its clock while
// version is masked beside it: for a grouped package the newest one of the
// maturing set, version included, otherwise the one masked first of those
// somebody waits for.
func (b *Block) maturing(pkg, line, version, have string, installable Installable) string {
	first, _ := b.sets(pkg, nil)
	var keep *Entry
	for _, e := range b.inLine(pkg, line) {
		switch {
		case b.grouped(pkg):
			if slices.Contains(first, b.index(e.Package, e.Version)) {
				keep = &e // the entries come by version
			}
		case e.Version != version && (keep == nil || e.Since.Before(keep.Since)) && !b.outdated(e, have, installable):
			keep = &e
		}
	}
	if keep == nil {
		return ""
	}
	return keep.Version
}

// outdated reports whether nobody waits for e: users can install have, a newer
// version of its line, and no other member of its group still waits in its set.
// While one does, e leaves with that set.
func (b *Block) outdated(e Entry, have string, installable Installable) bool {
	older := func(version, than string) bool { return than != "" && ebuild.CompareVersions(version, than) < 0 }
	if !older(e.Version, have) {
		return false
	}
	set, _ := b.setOf(e.Package, e.Version)
	return !slices.ContainsFunc(set, func(i int) bool {
		x := b.Entries[i]
		line, known := b.lineOf(x)
		return !b.sameLine(x, e) && (!known || !older(x.Version, installable(x.Package, line)))
	})
}

// OlderInLine returns the masked versions of pkg's release line that version, which
// users can install now, leaves outdated. An entry whose line is not known
// counts, as it does for a confirm. A version of a group masked by hand does not: it
// waits with its set.
func (b *Block) OlderInLine(pkg, line, version string, installable Installable) []Entry {
	var out []Entry
	for _, e := range b.Entries {
		l, known := b.lineOf(e)
		if e.Package != pkg || known && l != line || e.Origin == OriginManual && b.grouped(pkg) {
			continue
		}
		if b.outdated(e, version, installable) {
			out = append(out, e)
		}
	}
	return out
}

// ResolveLines asks lineOf for the release line of every entry that names none
// (a `cooldown add`, or an entry older than the line= key), which the block
// cannot tell from the version alone. lineOf returns the registry record key,
// or "" for a version of none of the package's records; known is false when
// nothing says, and such an entry is taken for one of any line. The answers
// live in memory: the entry is written back without a line, so what the
// registry owns by line= (Reconcile) stays the same.
func (b *Block) ResolveLines(lineOf func(Entry) (line string, known bool)) {
	b.lines = map[string]string{}
	for _, e := range b.Entries {
		if e.Line != "" {
			continue
		}
		if line, known := lineOf(e); known {
			b.lines[e.Atom()] = line
		}
	}
}

// lineOf returns e's release line: the one it names, or the one ResolveLines
// found. known is false when neither says.
func (b *Block) lineOf(e Entry) (line string, known bool) {
	if e.Line != "" {
		return e.Line, true
	}
	line, known = b.lines[e.Atom()]
	return line, known
}

// sameLine reports whether two entries may share a release line: versions of
// one package, of the same line or with one of the lines unknown.
func (b *Block) sameLine(x, y Entry) bool {
	lx, knownX := b.lineOf(x)
	ly, knownY := b.lineOf(y)
	return x.Package == y.Package && (!knownX || !knownY || lx == ly)
}

// Remove drops the entry for pkg-version and reports whether there was one.
func (b *Block) Remove(pkg, version string) bool {
	for i, e := range b.Entries {
		if e.Package == pkg && e.Version == version {
			b.Entries = append(b.Entries[:i:i], b.Entries[i+1:]...)
			return true
		}
	}
	return false
}

// days is the entry's release delay: its own override, or the block's.
func (b *Block) days(e Entry) int {
	if e.Days > 0 {
		return e.Days
	}
	return b.Days
}

// entryDue is when e alone is released by time: its own Since plus its days. A
// Since after now is read as now (clock skew); a zero now applies no clamp.
func (b *Block) entryDue(e Entry, now time.Time) time.Time {
	since := e.Since
	if !now.IsZero() && since.After(now) {
		since = now
	}
	return since.AddDate(0, 0, b.days(e))
}

// groupHas reports whether the comma-joined group lists pkg as a whole member.
func groupHas(group, pkg string) bool {
	if group == "" {
		return false
	}
	return slices.Contains(strings.Split(group, ","), pkg)
}

// grouped reports whether pkg shares its release with other packages.
func (b *Block) grouped(pkg string) bool { return len(b.members(pkg)) > 1 }

// sets returns the versions of pkg's cooldown_with group as indices into
// b.Entries: the MATURING set, which is released first, and the LATEST one. A
// package in no group has none. The entries skip lists are left out.
//
// Which set a version is in was decided when it was masked (Place) and is read
// from the time its set was opened, never from version numbers. The members of a
// set are release lines. A newer set that holds a line the older one lacks
// completes it, and both are one set: a version masked without its partners waits
// for them. So does a block written before the sets were recorded, whose lines
// hold one version each.
func (b *Block) sets(pkg string, skip []int) (maturing, latest []int) {
	members := b.members(pkg)
	if len(members) < 2 {
		return nil, nil
	}
	var rest []int
	for i, e := range b.Entries {
		if slices.Contains(members, e.Package) && !slices.Contains(skip, i) {
			rest = append(rest, i)
		}
	}
	slices.SortStableFunc(rest, func(i, j int) int { return b.Entries[i].opened().Compare(b.Entries[j].opened()) })
	for len(rest) > 0 {
		n := 1
		for n < len(rest) && b.Entries[rest[n]].opened().Equal(b.Entries[rest[0]].opened()) {
			n++
		}
		if b.completes(rest[:n], maturing) {
			maturing, latest = slices.Concat(maturing, latest, rest[:n]), nil
		} else {
			latest = append(latest, rest[:n]...)
		}
		rest = rest[n:]
	}
	return maturing, latest
}

// opened is when the set of e was opened: First, or Since for an entry that
// records none.
func (e Entry) opened() time.Time {
	if e.First.IsZero() {
		return e.Since
	}
	return e.First
}

// completes reports whether more holds a release line that set does not.
func (b *Block) completes(more, set []int) bool {
	return slices.ContainsFunc(more, func(i int) bool {
		return !slices.ContainsFunc(set, func(j int) bool { return b.sameLine(b.Entries[i], b.Entries[j]) })
	})
}

// setOf returns the set of the grouped version pkg-version, and the older set
// that is released with it. Both are nil for a version in no group.
func (b *Block) setOf(pkg, version string) (set, older []int) {
	at := b.index(pkg, version)
	switch maturing, latest := b.sets(pkg, nil); {
	case slices.Contains(maturing, at):
		return maturing, nil
	case slices.Contains(latest, at):
		return latest, maturing
	}
	return nil, nil
}

// Place records which set of their cooldown_with group the versions in run belong
// to. run is every version of the group that one event masked so far, each
// already added: an apply run, or one `cooldown add`. They stay together,
// whatever the order or the second they were masked in, so Place is called again
// with all of them whenever the event masks one more or takes one back.
//
//   - With no set in the block they open the maturing set.
//   - When they bring a release line the maturing set lacks, everything masked
//     becomes that set, of which only the newest version per line matters
//     (Superseded). That happens at most once per line and set, so the wait it
//     extends has a limit.
//   - Otherwise the maturing set is left as it is, and they go to the latest one,
//     where they replace the versions of the same lines (Superseded).
//   - A maturing set dated more than a day ahead, by a run with a wrong clock, is
//     not left as it is: it would hold the whole group until that date. All become
//     one set, as when a line was missing.
func (b *Block) Place(run []Entry) {
	var placed []int
	for _, e := range run {
		if i := b.index(e.Package, e.Version); i >= 0 {
			placed = append(placed, i)
		}
	}
	if len(placed) == 0 || !b.grouped(b.Entries[placed[0]].Package) {
		return
	}
	now := b.Entries[slices.MinFunc(placed, func(i, j int) int { return b.Entries[i].Since.Compare(b.Entries[j].Since) })].Since
	maturing, latest := b.sets(b.Entries[placed[0]].Package, placed)
	if slices.ContainsFunc(maturing, func(i int) bool { return b.Entries[i].Since.After(now.AddDate(0, 0, 1)) }) {
		all := slices.Concat(maturing, latest, placed)
		open := now
		for _, i := range all {
			if since := b.Entries[i].Since; since.Before(open) {
				open = since
			}
		}
		for _, i := range all {
			b.Entries[i].First = open
		}
		return
	}
	// The time a set was opened at tells it from an older one, so one recorded at
	// or after now (the same second, or a clock set back) moves before it.
	b.openedBy(latest, now)
	b.openedBy(maturing, now.Add(-time.Second))
	// Joining the latest set also completes the maturing one, when they bring what
	// it lacks: sets then reads both as one.
	open := now
	if len(latest) > 0 {
		open = b.Entries[latest[0]].opened()
	}
	for _, i := range placed {
		b.Entries[i].First = open
	}
}

// openedBy moves the opening time of the entries in set back to limit, when it is
// later.
func (b *Block) openedBy(set []int, limit time.Time) {
	for _, i := range set {
		if b.Entries[i].opened().After(limit) {
			b.Entries[i].First = limit
		}
	}
}

// EntryEligible returns when e is released by time: when its own days are over,
// and for a grouped version when those of its whole set and of the older one are.
func (b *Block) EntryEligible(e Entry) time.Time {
	return b.dueAt(e, time.Time{})
}

// dueAt is EntryEligible with the clock-skew clamp of entryDue.
func (b *Block) dueAt(e Entry, now time.Time) time.Time {
	due := b.entryDue(e, now)
	set, older := b.setOf(e.Package, e.Version)
	for _, i := range slices.Concat(set, older) {
		if d := b.entryDue(b.Entries[i], now); d.After(due) {
			due = d
		}
	}
	return due
}

// Future returns the entries whose Since lies after now. Sweep reads such a
// Since as now; callers log one Warn per entry.
func (b *Block) Future(now time.Time) []Entry {
	var out []Entry
	for _, e := range b.Entries {
		if e.Since.After(now) {
			out = append(out, e)
		}
	}
	return out
}

// Held returns, per package with an entry, the versions that must stay in
// the overlay tree: every masked version, plus the highest unmasked version tree
// lists below the newest masked one, which is what users install while they
// wait. It is usually below every masked version, but one released ahead of its
// time or bumped by hand can stand above a version that still matures. tree
// lists the versions present for a package, in any order.
func (b *Block) Held(tree func(pkg string) []string) map[string][]string {
	masked := map[string][]string{}
	for _, e := range b.Entries {
		masked[e.Package] = append(masked[e.Package], e.Version)
	}
	held := make(map[string][]string, len(masked))
	for pkg, vers := range masked {
		newest := slices.MaxFunc(vers, ebuild.CompareVersions)
		pred := ""
		for _, v := range tree(pkg) {
			if slices.Contains(vers, v) || ebuild.CompareVersions(v, newest) >= 0 {
				continue
			}
			if pred == "" || ebuild.CompareVersions(v, pred) > 0 {
				pred = v
			}
		}
		out := slices.Clone(vers)
		if pred != "" {
			out = append(out, pred)
		}
		slices.SortFunc(out, ebuild.CompareVersions)
		held[pkg] = out
	}
	return held
}
