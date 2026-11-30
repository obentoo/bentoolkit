package autoupdate

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// scanRecorder is a tui.Reporter that keeps what CheckAll told it.
type scanRecorder struct {
	mu      sync.Mutex
	total   int
	batches int
	started map[string]int
	done    map[string]string
	ok      map[string]bool
	order   []string
}

func newScanRecorder() *scanRecorder {
	return &scanRecorder{started: map[string]int{}, done: map[string]string{}, ok: map[string]bool{}}
}

func (r *scanRecorder) BatchStart(total int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.batches++
	r.total = total
}

func (r *scanRecorder) TaskStart(id, _ string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.started[id]++
	r.order = append(r.order, "start "+id)
}

func (r *scanRecorder) TaskDone(id string, ok bool, summary, _ string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.done[id] = summary
	r.ok[id] = ok
	r.order = append(r.order, "done "+id)
}

func (r *scanRecorder) TaskStage(string, string)                  {}
func (r *scanRecorder) TaskProgress(string, float64)              {}
func (r *scanRecorder) TaskLine(string, tui.Stream, string, bool) {}
func (r *scanRecorder) Log(string, string)                        {}
func (r *scanRecorder) BatchDone(string)                          {}

// TestCheckAllReportsEveryPackage pins the contract a live scan region is
// built on: one batch carrying the package count, and for every package one
// task opened before it is closed, closed with its outcome.
func TestCheckAllReportsEveryPackage(t *testing.T) {
	const numPkgs = 12

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "1.0.0"})
	}))
	defer server.Close()

	rep := newScanRecorder()
	checker, names := buildParallelChecker(t, numPkgs, server.URL,
		WithRateLimiter(unlimitedRateLimiter()),
		WithConcurrency(4),
		WithCheckReporter(rep),
	)

	checker.CheckAll(t.Context(), true)

	rep.mu.Lock()
	defer rep.mu.Unlock()
	if rep.batches != 1 || rep.total != numPkgs {
		t.Fatalf("BatchStart called %d time(s) with total %d; want once with %d", rep.batches, rep.total, numPkgs)
	}
	for _, n := range names {
		if rep.started[n] != 1 {
			t.Errorf("%s: TaskStart called %d time(s), want 1", n, rep.started[n])
		}
		if got, want := rep.done[n], "0.9.0 → 1.0.0"; got != want {
			t.Errorf("%s: TaskDone summary = %q, want %q", n, got, want)
		}
		if !rep.ok[n] {
			t.Errorf("%s: TaskDone ok = false, want true", n)
		}
	}
	seen := map[string]bool{}
	for _, ev := range rep.order {
		var verb, id string
		_, _ = fmt.Sscanf(ev, "%s %s", &verb, &id)
		if verb == "done" && !seen[id] {
			t.Errorf("%s was closed before it was opened", id)
		}
		seen[id] = true
	}
}

// TestCheckAllWithoutReporter guards the nil default: a checker built without
// WithCheckReporter checks as before.
func TestCheckAllWithoutReporter(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]string{"version": "1.0.0"})
	}))
	defer server.Close()

	checker, _ := buildParallelChecker(t, 3, server.URL, WithRateLimiter(unlimitedRateLimiter()))
	if got := len(checker.CheckAll(t.Context(), true).Items); got != 3 {
		t.Fatalf("CheckAll returned %d items, want 3", got)
	}
}

func TestCheckRowOutcome(t *testing.T) {
	boom := errors.New("boom")
	cases := []struct {
		name    string
		result  *CheckResult
		err     error
		ok      bool
		summary string
	}{
		{"absent ebuild", nil, fmt.Errorf("x: %w", ebuilds.ErrNoEbuildFound), true, "no ebuild in the overlay"},
		{"check error", nil, boom, false, "boom"},
		{"no result", nil, nil, false, errNoCheckResult.Error()},
		{"result error", &CheckResult{Error: boom}, nil, false, "boom"},
		{"skipped", &CheckResult{Skipped: "held"}, nil, true, "skipped: held"},
		{"update", &CheckResult{CurrentVersion: "1", UpstreamVersion: "2", HasUpdate: true}, nil, true, "1 → 2"},
		{"not comparable", &CheckResult{CurrentVersion: "1", UpstreamVersion: "x", NotComparable: true}, nil, true, "1 and x cannot be compared"},
		{"up to date", &CheckResult{CurrentVersion: "1", UpstreamVersion: "1"}, nil, true, "up to date (1)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ok, summary := checkRowOutcome(tc.result, tc.err)
			if ok != tc.ok || summary != tc.summary {
				t.Errorf("checkRowOutcome = (%v, %q), want (%v, %q)", ok, summary, tc.ok, tc.summary)
			}
		})
	}
}
