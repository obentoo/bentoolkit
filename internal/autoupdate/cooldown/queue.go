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

// Superseded returns the masked versions of pkg's release line that masking
// version replaces: all of them but the one masked first. That one is maturing;
// it stays until its own days are over, so an upstream that releases every day
// still reaches users with a version that waited, instead of restarting the wait
// at every release. It changes nothing: the caller drops the entries once the
// new version is published.
func (b *Block) Superseded(pkg, line, version string) []Entry {
	others := b.lineEntries(pkg, line, func(e Entry) bool { return e.Version != version })
	if len(others) < 2 {
		return nil
	}
	maturing := slices.MinFunc(others, func(a, c Entry) int {
		if d := a.Since.Compare(c.Since); d != 0 {
			return d
		}
		return ebuild.CompareVersions(a.Version, c.Version)
	})
	return slices.DeleteFunc(others, func(e Entry) bool { return e.Version == maturing.Version })
}

// OlderInLine returns the masked versions of pkg's release line below version,
// which users can install: nobody needs to wait for them any more.
func (b *Block) OlderInLine(pkg, line, version string) []Entry {
	return b.lineEntries(pkg, line, func(e Entry) bool { return ebuild.CompareVersions(e.Version, version) < 0 })
}

// lineEntries returns the entries of pkg's release line (Line == line) that
// keep accepts, in block order. An empty line matches nothing: an entry with no
// line belongs to no line.
func (b *Block) lineEntries(pkg, line string, keep func(Entry) bool) []Entry {
	if line == "" {
		return nil
	}
	var out []Entry
	for _, e := range b.Entries {
		if e.Package == pkg && e.Line == line && keep(e) {
			out = append(out, e)
		}
	}
	return out
}

// Align moves the entries of run that are in the block to since, when they are
// older. Coupled versions masked in one run land seconds apart; one time for all
// of them is what tells their generation from the previous one (generations).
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
// Entries are read in the order they were masked; those masked at the same time
// belong together (Align). A new set starts when a release line shows up again,
// so a member bumped on its own joins the set its partners are waiting in. A
// package in no group is not asked about: its versions each leave on their own.
func (b *Block) generations(pkg string) [][]int {
	members := b.members(pkg)
	var order []int
	for i, e := range b.Entries {
		if slices.Contains(members, e.Package) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(i, j int) int { return b.Entries[i].Since.Compare(b.Entries[j].Since) })

	type lineKey struct{ pkg, line string }
	keyOf := func(i int) lineKey { return lineKey{b.Entries[i].Package, b.Entries[i].Line} }
	seen := map[lineKey]bool{}
	var gens [][]int
	for len(order) > 0 {
		n := 1
		for n < len(order) && b.Entries[order[n]].Since.Equal(b.Entries[order[0]].Since) {
			n++
		}
		batch := order[:n]
		order = order[n:]
		if len(gens) == 0 || slices.ContainsFunc(batch, func(i int) bool { return seen[keyOf(i)] }) {
			gens = append(gens, nil)
			clear(seen)
		}
		last := len(gens) - 1
		gens[last] = append(gens[last], batch...)
		for _, i := range batch {
			seen[keyOf(i)] = true
		}
	}
	return gens
}

// releasedWith returns the indices of the entries that leave the block when the
// grouped version pkg-version does: its generation and every older one. nil when
// the block does not hold it.
func (b *Block) releasedWith(pkg, version string) []int {
	var out []int
	for _, gen := range b.generations(pkg) {
		out = append(out, gen...)
		if slices.ContainsFunc(gen, func(i int) bool { return b.Entries[i].Package == pkg && b.Entries[i].Version == version }) {
			return out
		}
	}
	return nil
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
// the overlay tree: every masked version, plus the highest version tree lists
// below the oldest masked one — the installable predecessor. An unmasked
// version above the oldest masked one is never held. tree lists the versions
// present for a package, in any order.
func (b *Block) Held(tree func(pkg string) []string) map[string][]string {
	masked := map[string][]string{}
	for _, e := range b.Entries {
		masked[e.Package] = append(masked[e.Package], e.Version)
	}
	held := make(map[string][]string, len(masked))
	for pkg, vers := range masked {
		oldest := slices.MinFunc(vers, ebuild.CompareVersions)
		pred := ""
		for _, v := range tree(pkg) {
			if slices.Contains(vers, v) || ebuild.CompareVersions(v, oldest) >= 0 {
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
