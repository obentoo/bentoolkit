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
// UTC, truncated to the second the block format records. Add never supersedes
// anything; Superseded says what a new version of a release line replaces.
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

// Superseded returns the masked versions of pkg's release line that masking
// version replaces: those nobody waits for any more (outdated), and of the others
// all but the maturing one. That one stays until its own days are over, so an
// upstream that releases every day still reaches users with a version that
// waited, instead of restarting the wait at every release. A version masked by
// hand is never replaced by a newer one: the maintainer asked for it.
//
// It changes nothing: the caller drops the entries once the new version is
// published.
func (b *Block) Superseded(pkg, line, version string, installable Installable) []Entry {
	if line == "" {
		return nil
	}
	have := installable(pkg, line)
	var gone, waiting []Entry
	for _, e := range b.Entries {
		if l, _ := b.lineOf(e); e.Package != pkg || l != line || e.Version == version {
			continue
		}
		if b.outdated(e, have, installable) {
			gone = append(gone, e)
		} else {
			waiting = append(waiting, e)
		}
	}
	if len(waiting) > 1 {
		keep := b.maturing(pkg, waiting)
		gone = append(gone, slices.DeleteFunc(waiting, func(e Entry) bool { return e.Version == keep })...)
	}
	return slices.DeleteFunc(gone, func(e Entry) bool { return e.Origin == OriginManual })
}

// outdated reports whether nobody waits for e: users can install have, a newer
// version of its line, and a newer one than each partner's version paired with
// e. While one partner's users still wait, e is what they get it with.
func (b *Block) outdated(e Entry, have string, installable Installable) bool {
	older := func(version, than string) bool { return than != "" && ebuild.CompareVersions(version, than) < 0 }
	if !older(e.Version, have) {
		return false
	}
	pairs, _ := b.pairs(e.Package)
	for _, pair := range pairs {
		if !slices.Contains(pair, b.index(e.Package, e.Version)) {
			continue
		}
		for _, i := range pair {
			partner := b.Entries[i]
			if partner.Package == e.Package {
				continue
			}
			if line, known := b.lineOf(partner); !known || !older(partner.Version, installable(partner.Package, line)) {
				return false
			}
		}
	}
	return true
}

// maturing picks, from the masked versions of one release line of pkg, the one
// that keeps its clock: the one masked first. For a coupled package it is the
// newest one in the first set the group is released in (generations): an older
// version there waits for the same date and has no partner to go with.
func (b *Block) maturing(pkg string, waiting []Entry) string {
	if len(b.members(pkg)) > 1 {
		for _, set := range b.generations(pkg) {
			newest := ""
			for _, i := range set {
				e := b.Entries[i]
				if slices.ContainsFunc(waiting, func(w Entry) bool { return w.Package == e.Package && w.Version == e.Version }) &&
					(newest == "" || ebuild.CompareVersions(e.Version, newest) > 0) {
					newest = e.Version
				}
			}
			if newest != "" {
				return newest
			}
		}
	}
	return slices.MinFunc(waiting, func(a, c Entry) int {
		if d := a.Since.Compare(c.Since); d != 0 {
			return d
		}
		return ebuild.CompareVersions(a.Version, c.Version)
	}).Version
}

// OlderInLine returns the masked versions of pkg's release line that version,
// about to be installable, leaves outdated. An entry whose line is not known
// counts, as it does for a confirm.
func (b *Block) OlderInLine(pkg, line, version string, installable Installable) []Entry {
	var out []Entry
	for _, e := range b.Entries {
		if l, known := b.lineOf(e); e.Package == pkg && (!known || l == line) && b.outdated(e, version, installable) {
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

// Align moves the entries of run that are in the block to since, when they are
// older. Coupled versions masked in one run land seconds apart; one time for all
// of them is what pairs partners whose version numbers differ (generations).
// A group waits for its newest member anyway, so nothing is released later.
func (b *Block) Align(run []Entry, since time.Time) {
	since = since.UTC().Truncate(time.Second)
	for i, e := range b.Entries {
		if e.Since.Before(since) && slices.ContainsFunc(run, func(r Entry) bool { return r.Package == e.Package && r.Version == e.Version }) {
			b.Entries[i].Since = since
		}
	}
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

// generations splits the entries of pkg's group into the sets that are released
// together, oldest first, as indices into b.Entries. A group's versions are only
// installable together, and each release line may hold two of them, so the
// maturing versions of the members leave as one set and the latest ones as the
// next.
//
// Partners are paired first (pairs), and the pairs are read in the order they
// were masked. A set ends where users get a working group (closes); until then
// the next pair joins it, so a member masked alone waits for its partners
// instead of leaving without them. A package in no group is not asked about: its
// versions each leave on their own.
func (b *Block) generations(pkg string) [][]int {
	var gens [][]int
	var set []int
	newest := map[string]string{} // per package, the newest version released so far
	rest, numbered := b.pairs(pkg)
	for len(rest) > 0 {
		for _, i := range rest[0] {
			e := b.Entries[i]
			if have, ok := newest[e.Package]; !ok || ebuild.CompareVersions(e.Version, have) > 0 {
				newest[e.Package] = e.Version
			}
		}
		set = append(set, rest[0]...)
		rest = rest[1:]
		if b.closes(newest, rest, numbered) {
			gens = append(gens, set)
			set = nil
		}
	}
	return gens
}

// packagePair is two packages of a group, in either order.
type packagePair [2]string

// numberedAlike returns the pairs of packages whose versions match by number,
// revisions aside: mesa and mesa_clc do, openshot and libopenshot do not. A run
// that masked both is what tells: it gave them a common version, or it did not and
// one found elsewhere is an accident (libopenshot-audio 1.4 has the number
// libopenshot had a bump before). Without such a run any common version counts.
func (b *Block) numberedAlike(entries []int) map[packagePair]bool {
	alike, common := map[packagePair]bool{}, map[packagePair]bool{}
	sharedRun := map[packagePair]bool{}
	for _, i := range entries {
		for _, j := range entries {
			x, y := b.Entries[i], b.Entries[j]
			if x.Package == y.Package {
				continue
			}
			p := packagePair{x.Package, y.Package}
			sameRun := x.Since.Equal(y.Since)
			sharedRun[p] = sharedRun[p] || sameRun
			if upstreamVersion(x.Version) == upstreamVersion(y.Version) {
				common[p] = true
				alike[p] = alike[p] || sameRun
			}
		}
	}
	for p := range common {
		alike[p] = alike[p] || !sharedRun[p]
	}
	return alike
}

// pairs splits the entries of pkg's group into the versions that belong
// together: those of partners numbered alike by their version, the others by the
// time they were masked at, which one run shares (Align). They come in the order
// the first of each was masked in, with the packages numbered alike.
func (b *Block) pairs(pkg string) (out [][]int, numbered map[packagePair]bool) {
	members := b.members(pkg)
	var order []int
	for i, e := range b.Entries {
		if slices.Contains(members, e.Package) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int { return b.Entries[i].Since.Compare(b.Entries[j].Since) })
	numbered = b.numberedAlike(order)
	belong := func(x, y Entry) bool {
		switch {
		case x.Package == y.Package:
			return false
		case numbered[packagePair{x.Package, y.Package}]:
			return upstreamVersion(x.Version) == upstreamVersion(y.Version)
		}
		return x.Since.Equal(y.Since)
	}
	taken := map[int]bool{}
	for _, first := range order {
		if taken[first] {
			continue
		}
		taken[first] = true
		set := []int{first}
		for n := 0; n < len(set); n++ {
			for _, i := range order {
				if !taken[i] && belong(b.Entries[set[n]], b.Entries[i]) {
					taken[i] = true
					set = append(set, i)
				}
			}
		}
		out = append(out, set)
	}
	return out, numbered
}

// closes reports whether the group works for users once they have the versions
// in newest: every member that still waits in rest has one, and partners
// numbered alike are at the same version. When nothing waits after them there is
// no better set to come, so they leave as they are: a member is often bumped on
// its own, and holding it for a match could be for ever.
func (b *Block) closes(newest map[string]string, rest [][]int, numbered map[packagePair]bool) bool {
	if len(rest) == 0 {
		return true
	}
	for _, i := range slices.Concat(rest...) {
		if _, ok := newest[b.Entries[i].Package]; !ok {
			return false
		}
	}
	for p, alike := range numbered {
		x, okX := newest[p[0]]
		y, okY := newest[p[1]]
		if alike && okX && okY && upstreamVersion(x) != upstreamVersion(y) {
			return false
		}
	}
	return true
}

// upstreamVersion is version without its -rN: a partner pinned with ~ accepts
// any revision.
func upstreamVersion(version string) string {
	if i := strings.LastIndex(version, "-r"); i >= 0 {
		return version[:i]
	}
	return version
}

// releasedWith returns the indices of the entries that leave the block when the
// grouped version pkg-version does: its set, and the older sets of the release
// lines in it. nil when the block does not hold it.
func (b *Block) releasedWith(pkg, version string) []int {
	gens := b.generations(pkg)
	at := slices.IndexFunc(gens, func(set []int) bool {
		return slices.ContainsFunc(set, func(i int) bool { return b.Entries[i].Package == pkg && b.Entries[i].Version == version })
	})
	if at < 0 {
		return nil
	}
	out := slices.Clone(gens[at])
	for _, older := range slices.Backward(gens[:at]) {
		if slices.ContainsFunc(older, func(i int) bool {
			return slices.ContainsFunc(out, func(j int) bool { return b.sameLine(b.Entries[i], b.Entries[j]) })
		}) {
			out = append(out, older...)
		}
	}
	return out
}

// EntryEligible returns when e is released by time. A grouped entry waits for
// the versions it is released with (releasedWith): the latest due among them, so
// a pair that cannot be installed apart lifts together.
func (b *Block) EntryEligible(e Entry) time.Time {
	return b.dueAt(e, time.Time{})
}

// dueAt is EntryEligible with the clock-skew clamp of entryDue.
func (b *Block) dueAt(e Entry, now time.Time) time.Time {
	due := b.entryDue(e, now)
	if e.Group == "" && len(b.members(e.Package)) <= 1 {
		return due
	}
	for _, i := range b.releasedWith(e.Package, e.Version) {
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
