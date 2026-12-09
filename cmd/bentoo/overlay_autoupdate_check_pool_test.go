package main

// The validation pool replaced a loop that validated one package at a time,
// so the next package's download waited for the previous one's whole build.
// What it must keep from that loop: one result per entry, in plan order, and a
// graduation target after its own candidate.

import (
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

func poolEntries(n int) []validationPlanEntry {
	entries := make([]validationPlanEntry, n)
	for i := range entries {
		entries[i] = validationPlanEntry{Package: fmt.Sprintf("cat/pkg%d", i)}
	}
	return entries
}

func TestValidationPoolKeepsPlanOrder(t *testing.T) {
	entries := poolEntries(12)
	results := runValidationPool(entries, 4, func(e validationPlanEntry) validate.EbuildResult {
		// Later entries finish first, so an append-order result would be reversed.
		var i int
		if _, err := fmt.Sscanf(e.Package, "cat/pkg%d", &i); err != nil {
			t.Errorf("parsing %q: %v", e.Package, err)
		}
		time.Sleep(time.Duration(len(entries)-i) * 2 * time.Millisecond)
		return validate.EbuildResult{Package: e.Package}
	})
	if len(results) != len(entries) {
		t.Fatalf("got %d results for %d entries", len(results), len(entries))
	}
	for i, r := range results {
		if r.Package != entries[i].Package {
			t.Errorf("results[%d] answers %q, want %q", i, r.Package, entries[i].Package)
		}
	}
}

func TestValidationPoolRunsEntriesConcurrentlyWithinTheBound(t *testing.T) {
	const workers = 3
	entries := poolEntries(9)
	var inFlight, peak, starts atomic.Int64
	release := make(chan struct{})
	var started sync.WaitGroup
	started.Add(workers)

	done := make(chan []validate.EbuildResult)
	go func() {
		done <- runValidationPool(entries, workers, func(e validationPlanEntry) validate.EbuildResult {
			n := inFlight.Add(1)
			for {
				p := peak.Load()
				if n <= p || peak.CompareAndSwap(p, n) {
					break
				}
			}
			if starts.Add(1) <= workers {
				started.Done()
			}
			<-release
			inFlight.Add(-1)
			return validate.EbuildResult{Package: e.Package}
		})
	}()

	// The sequential loop would block here forever: only one entry would start.
	waited := make(chan struct{})
	go func() { started.Wait(); close(waited) }()
	select {
	case <-waited:
	case <-time.After(5 * time.Second):
		t.Fatal("fewer than 3 entries ran at once; the pool is still sequential")
	}
	close(release)
	<-done
	if got := peak.Load(); got != workers {
		t.Errorf("peak concurrency %d, want exactly %d", got, workers)
	}
}

func TestValidationPoolRunsGraduationAfterItsCandidate(t *testing.T) {
	entries := []validationPlanEntry{
		{Package: "cat/a"},
		{Package: "cat/a", Graduation: true},
		{Package: "cat/b"},
		{Package: "cat/c"},
		{Package: "cat/c", Graduation: true},
	}
	jobs := validationJobs(entries)
	want := [][]int{{0, 1}, {2}, {3, 4}}
	if !slices.EqualFunc(jobs, want, slices.Equal[[]int]) {
		t.Fatalf("validationJobs = %v, want %v", jobs, want)
	}

	var mu sync.Mutex
	var order []string
	runValidationPool(entries, 8, func(e validationPlanEntry) validate.EbuildResult {
		label := e.Package
		if e.Graduation {
			label += "@graduation"
		}
		mu.Lock()
		order = append(order, label)
		mu.Unlock()
		return validate.EbuildResult{Package: e.Package}
	})
	for _, pkg := range []string{"cat/a", "cat/c"} {
		if slices.Index(order, pkg) > slices.Index(order, pkg+"@graduation") {
			t.Errorf("%s's graduation ran before its candidate: %v", pkg, order)
		}
	}
}

func TestValidationPoolClampsWorkers(t *testing.T) {
	for _, workers := range []int{0, -1, 100} {
		results := runValidationPool(poolEntries(2), workers, func(e validationPlanEntry) validate.EbuildResult {
			return validate.EbuildResult{Package: e.Package}
		})
		if len(results) != 2 || results[1].Package != "cat/pkg1" {
			t.Errorf("workers=%d: got %v", workers, results)
		}
	}
	if got := runValidationPool(nil, 4, nil); len(got) != 0 {
		t.Errorf("an empty plan returned %d results", len(got))
	}
}
