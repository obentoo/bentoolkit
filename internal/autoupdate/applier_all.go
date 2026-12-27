package autoupdate

import (
	"context"
	"sync"
	"sync/atomic"
)

// ApplyAll applies every pending update through the shared Applier and
// returns the per-package results in input order plus the number of hard
// failures (an Apply returning a non-nil error). It is the concurrency seam of
// `bentoo overlay autoupdate --apply all` (cmd/bentoo runApplyAll).
//
// Every batch runs on a worker pool of concurrency workers, clamped to
// [1, len(updates)], whatever the flags or the validation depths. The expensive
// stages are bounded inside Apply instead (apply_slots.go): build gates by
// build slots, the privileged --compile step one at a time so its prompt and
// sudo invocation never interleave, and the LLM agents by LLM slots. The pool
// is safe because the Applier's pending list and reporter are mutex-guarded,
// two records of one package publish into its directory one at a time
// (packageDirs), and workers write distinct result indices.
//
// Every Apply receives ctx and returns a failed result at once on a done ctx,
// so after a cancel each unstarted package still gets a non-nil, failed result
// in input order; an early break would leave nil results instead. A bump that
// requires another pending bump runs in a later wave (applyWaves), so its
// requirement gate sees what the earlier one published.
func (a *Applier) ApplyAll(ctx context.Context, updates []PendingUpdate, concurrency int) ([]*ApplyResult, int) {
	results := make([]*ApplyResult, len(updates))
	// Before the first wave, so every candidate's resolve sees every other one
	// regardless of which worker reaches it first.
	release := a.StageRunSiblings(updates)
	defer release()
	// Read by every Apply of the batch; reset only after the last returned.
	a.coupled = newCoupledRun(updates)
	defer func() { a.coupled = nil }()

	pins := func(pkg, atom string) string {
		pin, ok := a.RequirePin(pkg, atom)
		if !ok {
			a.logger().Warn("package no longer requires the atom in packages.toml; not ordering it after that package",
				"package", pkg, "atom", atom)
		}
		return pin
	}
	failures := 0
	for _, wave := range applyWaves(updates, pins) {
		failures += a.applyWave(ctx, updates, wave, results, concurrency)
	}
	// Known only now: which members of each group were published. A cancelled run
	// leaves its older versions masked for the next bump.
	for _, r := range results {
		if ctx.Err() == nil && r != nil && r.Success && len(a.configs[r.Package].CooldownWith) > 0 {
			a.retireSuperseded(ctx, r.Package, r.NewVersion, r)
		}
	}
	return results, failures
}

// applyWave applies the entries of updates named by wave on a bounded worker
// pool, writing each result at its original index in results, and returns how
// many failed.
func (a *Applier) applyWave(ctx context.Context, updates []PendingUpdate, wave []int, results []*ApplyResult, concurrency int) int {
	// Workers write results[i] at distinct indices (no lock) and tally failures
	// atomically.
	jobs := concurrency
	if jobs < 1 {
		jobs = 1
	}
	if jobs > len(wave) {
		jobs = len(wave)
	}

	// Coupled members meet at a barrier before promotion, so each group is one
	// job whose members run at once (applyJob): a pool smaller than the group
	// would otherwise leave an arrived member waiting for one never started.
	groups := a.coupledGroups(updates, wave)
	a.coupled.beginWave(groupKeys(updates, groups))
	pool := waveJobs(wave, groups)
	if jobs > len(pool) {
		jobs = len(pool)
	}

	var failures int64
	queue := make(chan []int, len(pool))
	for _, job := range pool {
		queue <- job
	}
	close(queue)

	var wg sync.WaitGroup
	for w := 0; w < jobs; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range queue {
				atomic.AddInt64(&failures, int64(a.applyJob(ctx, updates, job, results)))
			}
		}()
	}
	wg.Wait()
	return int(failures)
}

// applyJob applies the entries of updates named by job, all at once when there
// are several, writing each result at its index, and returns how many failed.
// The extra goroutines are bounded by the group's size; the expensive stages
// stay bounded by the slots inside Apply.
func (a *Applier) applyJob(ctx context.Context, updates []PendingUpdate, job []int, results []*ApplyResult) int {
	var failures int64
	var wg sync.WaitGroup
	for _, i := range job {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := a.Apply(ctx, updates[i].Package)
			results[i] = result
			if err != nil {
				atomic.AddInt64(&failures, 1)
			}
		}()
	}
	wg.Wait()
	return int(failures)
}

// applyWaves orders a batch into waves of indices into updates, each wave to
// complete before the next starts. Entry B depends on entry A when A's atom is a
// key of B.Requires and A's new version satisfies the pin B's record declares
// for it (pins answers that operator; "" adds no edge). Kahn's algorithm, in
// input order; entries left in a cycle form one final wave, where the
// requirement gate refuses whatever is still unmet.
func applyWaves(updates []PendingUpdate, pins func(pkg, atom string) string) [][]int {
	n := len(updates)
	dependents, indegree := waveGraph(updates, pins)

	done := make([]bool, n)
	var waves [][]int
	for remaining := n; remaining > 0; {
		wave := nextWave(done, indegree)
		for _, i := range wave {
			done[i] = true
			for _, d := range dependents[i] {
				indegree[d]--
			}
		}
		remaining -= len(wave)
		waves = append(waves, wave)
	}
	return waves
}

// waveGraph returns, for each entry of updates, the entries that depend on it
// and the number of entries it depends on, under applyWaves' edge rule.
func waveGraph(updates []PendingUpdate, pins func(pkg, atom string) string) (dependents [][]int, indegree []int) {
	n := len(updates)
	dependents = make([][]int, n)
	indegree = make([]int, n)
	for b, ub := range updates {
		for atom, want := range ub.Requires {
			pin := pins(ub.Package, atom)
			if pin == "" {
				continue
			}
			for a, ua := range updates {
				if a != b && PackageAtom(ua.Package) == atom && VersionSatisfies(pin, ua.NewVersion, want) {
					dependents[a] = append(dependents[a], b)
					indegree[b]++
				}
			}
		}
	}
	return dependents, indegree
}

// nextWave returns, in input order, every entry not yet done whose
// dependencies are all done — or, when a cycle leaves none, every entry not
// yet done.
func nextWave(done []bool, indegree []int) []int {
	var wave []int
	for i := range done {
		if !done[i] && indegree[i] == 0 {
			wave = append(wave, i)
		}
	}
	if len(wave) == 0 { // a cycle: everything left runs last, together
		for i := range done {
			if !done[i] {
				wave = append(wave, i)
			}
		}
	}
	return wave
}
