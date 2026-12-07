package autoupdate

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sync"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// Coupled packages are the members of one cooldown_with group in
// packages.toml: packages that cannot be installed apart, such as
// media-libs/mesa, which pins ~dev-util/mesa_clc-${PV}. Publishing one member
// alone leaves the overlay with a version its partner's ebuild cannot be
// installed with, so an apply publishes a group's bumps together or not at
// all:
//
//   - a member whose partner has a pending candidate this run does not apply
//     waits (awaitCoupledOutsideRun);
//   - members applied in one wave meet at a barrier right before promotion,
//     and every member is held unless every other member reached it too
//     (coupledRun).

// coupledPartners returns the atoms pkg's packages.toml record names in
// cooldown_with. A key with a slot or a label falls back to the record of its
// bare atom.
func (a *Applier) coupledPartners(pkg string) []string {
	if cfg, ok := a.configs[pkg]; ok {
		return cfg.CooldownWith
	}
	atom := PackageAtom(pkg)
	for _, key := range slices.Sorted(maps.Keys(a.configs)) {
		if PackageAtom(key) == atom && len(a.configs[key].CooldownWith) > 0 {
			return a.configs[key].CooldownWith
		}
	}
	return nil
}

// coupledRunFor returns the run's coupled-publication state, or nil when this
// Applier must not take part in it: a single apply has no batch, and a
// graduation view runs nested inside its own candidate's apply.
func (a *Applier) coupledRunFor() *coupledRun {
	if a.graduating {
		return nil
	}
	return a.coupled
}

// partnersOutsideRun returns "<key>-<version>" for each pending candidate of a
// coupled partner of pkg that this run does not apply, sorted.
func (a *Applier) partnersOutsideRun(pkg string) []string {
	if a.graduating {
		return nil
	}
	partners := a.coupledPartners(pkg)
	if len(partners) == 0 {
		return nil
	}
	run := a.coupledRunFor()
	var missing []string
	for _, u := range a.pending.List() {
		if u.Package == pkg || !slices.Contains(partners, PackageAtom(u.Package)) || run.inRun(u.Package) {
			continue
		}
		missing = append(missing, u.Package+"-"+u.NewVersion)
	}
	slices.Sort(missing)
	return missing
}

// awaitCoupledOutsideRun ends the apply, leaving the bump waiting, when a
// coupled partner has a pending candidate this run does not apply. Nothing has
// been written yet.
func (r *applyRun) awaitCoupledOutsideRun() *ApplyResult {
	missing := r.a.partnersOutsideRun(r.pkg)
	if len(missing) == 0 {
		return nil
	}
	for _, m := range missing {
		r.result.Waiting = append(r.result.Waiting, fmt.Sprintf(
			"%s (coupled by cooldown_with and pending, but not applied in this run; "+
				"coupled bumps are published together: apply them with --apply all)", m))
	}
	r.a.logger().Warn("apply: coupled bump held; a partner's pending candidate is not applied in this run",
		"package", r.pkg, "version", r.newVersion, "missing_partners", missing, "relation", "cooldown_with")
	return r.result
}

// holdForCoupled meets the run's coupled partners of the bump right before it
// is published. It reports true, with the bump left waiting and anything this
// apply placed in the published overlay taken back, when a partner applied in
// this wave ended without reaching promotion. A done ctx is returned as the
// apply's failure.
func (r *applyRun) holdForCoupled(ctx context.Context) (bool, error) {
	missing, err := r.a.coupledRunFor().arrive(ctx, r.pkg)
	if err != nil {
		return false, fmt.Errorf("waiting for the coupled partners of %s-%s: %w", r.pkg, r.newVersion, err)
	}
	if len(missing) == 0 {
		return false, nil
	}
	for _, m := range missing {
		r.result.Waiting = append(r.result.Waiting, fmt.Sprintf(
			"%s (coupled by cooldown_with and not published in this run; coupled bumps are published together)", m))
	}
	r.a.logger().Warn("apply: coupled bump held; a partner in this run was not published",
		"package", r.pkg, "version", r.newVersion, "missing_partners", missing, "relation", "cooldown_with")
	if r.rollbackPublished != nil {
		r.rollbackPublished(fmt.Errorf("%s-%s held for its coupled partners", r.pkg, r.newVersion))
		r.rollbackPublished = nil
	}
	return true, nil
}

// coupledRun is one ApplyAll's coupled-publication state. Every method is safe
// on a nil receiver, which stands for "no batch": nothing is in the run and
// no barrier holds anything.
type coupledRun struct {
	mu sync.Mutex
	// run holds the key of every update of the batch.
	run map[string]bool
	// groups maps each key of the current wave that has a barrier to it.
	groups map[string]*coupledGroup
}

// coupledGroup is the barrier the members of one group applied in the same
// wave meet at. It is settled once every member arrived or left.
type coupledGroup struct {
	members []string
	arrived map[string]bool
	// dropped maps a member that ended without reaching promotion to why.
	dropped map[string]string
	settled chan struct{}
}

func newCoupledRun(updates []PendingUpdate) *coupledRun {
	c := &coupledRun{run: make(map[string]bool, len(updates)), groups: map[string]*coupledGroup{}}
	for _, u := range updates {
		c.run[u.Package] = true
	}
	return c
}

// inRun reports whether pkg is one of the batch's updates.
func (c *coupledRun) inRun(pkg string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.run[pkg]
}

// beginWave replaces the barriers with one per group of keys; a group of
// fewer than two keys gets none.
func (c *coupledRun) beginWave(groups [][]string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.groups = map[string]*coupledGroup{}
	for _, members := range groups {
		if len(members) < 2 {
			continue
		}
		g := &coupledGroup{
			members: members,
			arrived: map[string]bool{},
			dropped: map[string]string{},
			settled: make(chan struct{}),
		}
		for _, m := range members {
			c.groups[m] = g
		}
	}
}

// arrive records that pkg is about to be published and blocks until every
// member of its group arrived or left. It returns "<key> (<why>)" for each
// member that left, sorted; empty means publish. A package with no barrier
// returns at once.
func (c *coupledRun) arrive(ctx context.Context, pkg string) ([]string, error) {
	if c == nil {
		return nil, nil
	}
	c.mu.Lock()
	g := c.groups[pkg]
	if g == nil {
		c.mu.Unlock()
		return nil, nil
	}
	g.arrived[pkg] = true
	g.settleLocked()
	c.mu.Unlock()

	select {
	case <-g.settled:
	case <-ctx.Done():
		return nil, fmt.Errorf("coupled publication interrupted: %w", ctx.Err())
	}

	c.mu.Lock()
	defer c.mu.Unlock()
	missing := make([]string, 0, len(g.dropped))
	for _, m := range slices.Sorted(maps.Keys(g.dropped)) {
		missing = append(missing, m+" ("+g.dropped[m]+")")
	}
	return missing, nil
}

// leave records how pkg's apply ended. It does nothing for a member that
// already arrived. An obsolete entry, whose target the overlay already holds,
// counts as arrived: it blocks no partner.
func (c *coupledRun) leave(pkg string, result *ApplyResult) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	g := c.groups[pkg]
	if g == nil || g.arrived[pkg] {
		return
	}
	if _, done := g.dropped[pkg]; done {
		return
	}
	if result != nil && result.Obsolete {
		g.arrived[pkg] = true
	} else {
		g.dropped[pkg] = coupledDropReason(result)
	}
	g.settleLocked()
}

// settleLocked closes settled once every member arrived or left; c.mu is held.
func (g *coupledGroup) settleLocked() {
	if len(g.arrived)+len(g.dropped) != len(g.members) {
		return
	}
	select {
	case <-g.settled:
	default:
		close(g.settled)
	}
}

// coupledDropReason says, briefly, why an apply ended without publishing.
func coupledDropReason(result *ApplyResult) string {
	switch {
	case result == nil:
		return "not applied"
	case result.Unproven:
		return "not proven"
	case len(result.Waiting) > 0:
		return "waiting"
	case result.Held:
		return "held: " + result.HoldReason
	case result.Error != nil:
		if result.FailedStage != "" {
			return "failed in " + result.FailedStage
		}
		return "failed"
	}
	return "not published"
}

// coupledGroups partitions the wave's coupled members into groups of indices
// into updates, one per cooldown_with group with two or more members in the
// wave, in input order. A partner applied in another wave (the two are
// ordered by requires) cannot meet this one at a barrier without deadlocking
// the earlier wave, so it is logged and left out.
func (a *Applier) coupledGroups(updates []PendingUpdate, wave []int) [][]int {
	inWave := make(map[int]bool, len(wave))
	for _, i := range wave {
		inWave[i] = true
	}
	assigned := map[int]bool{}
	var groups [][]int
	for _, i := range wave {
		partners := a.coupledPartners(updates[i].Package)
		if len(partners) == 0 || assigned[i] {
			continue
		}
		atoms := append([]string{PackageAtom(updates[i].Package)}, partners...)
		group := []int{i}
		for j, u := range updates {
			if j == i || !slices.Contains(atoms, PackageAtom(u.Package)) {
				continue
			}
			if !inWave[j] {
				a.logger().Warn("apply: coupled partner applied in another wave; publication is not held for it",
					"package", updates[i].Package, "partner", u.Package, "relation", "cooldown_with")
				continue
			}
			if !assigned[j] {
				group = append(group, j)
			}
		}
		if len(group) < 2 {
			continue
		}
		slices.Sort(group)
		for _, j := range group {
			assigned[j] = true
		}
		groups = append(groups, group)
	}
	return groups
}

// waveJobs splits a wave into the jobs its worker pool runs: every coupled
// group is one job, so its members run at the same time and meet at their
// barrier whatever the pool's size; every other entry is a job of its own.
func waveJobs(wave []int, groups [][]int) [][]int {
	groupOf := map[int][]int{}
	for _, g := range groups {
		for _, i := range g {
			groupOf[i] = g
		}
	}
	queued := map[int]bool{}
	var jobs [][]int
	for _, i := range wave {
		if queued[i] {
			continue
		}
		job := groupOf[i]
		if job == nil {
			job = []int{i}
		}
		for _, j := range job {
			queued[j] = true
		}
		jobs = append(jobs, job)
	}
	return jobs
}

// groupKeys maps groups of indices to groups of update keys.
func groupKeys(updates []PendingUpdate, groups [][]int) [][]string {
	out := make([][]string, 0, len(groups))
	for _, g := range groups {
		keys := make([]string, 0, len(g))
		for _, i := range g {
			keys = append(keys, updates[i].Package)
		}
		out = append(out, keys)
	}
	return out
}

// partnerPinnedVersions maps each version in nonLive that is the newest
// non-live ebuild of a coupled partner of atom (cooldown_with in any record of
// atom in cfgs) to its holder. That partner ebuild is what its users install,
// and it pins this version, so a sweep keeps it. A partner directory that
// cannot be read keeps nothing extra.
func partnerPinnedVersions(overlayPath string, cfgs map[string]registry.PackageConfig, atom string, nonLive []string) map[string]string {
	var partners []string
	for _, key := range slices.Sorted(maps.Keys(cfgs)) {
		if PackageAtom(key) != atom {
			continue
		}
		for _, p := range cfgs[key].CooldownWith {
			if !slices.Contains(partners, p) {
				partners = append(partners, p)
			}
		}
	}
	keep := map[string]string{}
	for _, p := range partners {
		category, name, ok := ebuilds.SplitPkgAtom(p)
		if !ok {
			continue
		}
		paths, err := ebuilds.FindEbuilds(filepath.Join(overlayPath, category, name))
		if err != nil {
			continue
		}
		_, partnerNonLive := splitEbuildVersions(paths, category, name)
		if len(partnerNonLive) == 0 {
			continue
		}
		newest := slices.MaxFunc(partnerNonLive, ebuild.CompareVersions)
		if _, dup := keep[newest]; !dup && slices.Contains(nonLive, newest) {
			keep[newest] = coupledHolderPrefix + p
		}
	}
	return keep
}

// coupledHolderPrefix starts the holder a sweep plan's Keep map names for a
// version a coupled partner pins.
const coupledHolderPrefix = "cooldown_with "
