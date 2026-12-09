package main

import (
	"sync"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// validationJobs groups the plan's entries into the units the validation pool
// runs, as indices into entries. Every entry is a unit of its own except a
// graduation target, which joins the entry before it — its candidate, which
// withGraduations always places right ahead of it — and runs after it on the
// same worker. That keeps the one order the sequential loop guaranteed and
// the check relies on: a package's candidate and its graduation never stage
// at the same time.
func validationJobs(entries []validationPlanEntry) [][]int {
	jobs := make([][]int, 0, len(entries))
	for i, entry := range entries {
		if entry.Graduation && len(jobs) > 0 {
			last := len(jobs) - 1
			jobs[last] = append(jobs[last], i)
			continue
		}
		jobs = append(jobs, []int{i})
	}
	return jobs
}

// runValidationPool runs every entry through run on up to workers goroutines
// and returns the results positionally: results[i] answers entries[i], which
// is the contract buildReport reads.
//
// It exists because the loop it replaced validated one package at a time, so
// the next package's download waited for the previous package's whole build —
// 45 manifests of the 2026-12-09 run took 25 minutes in a strict line while
// each download lasted seconds. The pool lets downloads and static gates
// overlap; what must stay narrow is bounded inside the Applier, not here:
// manifest downloads by autoupdate.manifest.concurrency, builds by
// autoupdate.build.concurrency, LLM agents by their own slots.
func runValidationPool(entries []validationPlanEntry, workers int, run func(validationPlanEntry) validate.EbuildResult) []validate.EbuildResult {
	results := make([]validate.EbuildResult, len(entries))
	jobs := validationJobs(entries)
	workers = max(1, min(workers, len(jobs)))

	queue := make(chan []int, len(jobs))
	for _, job := range jobs {
		queue <- job
	}
	close(queue)

	// Each worker writes only the indices of the jobs it took, so the
	// results slice needs no lock.
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			for job := range queue {
				for _, i := range job {
					results[i] = run(entries[i])
				}
			}
		})
	}
	wg.Wait()
	return results
}
