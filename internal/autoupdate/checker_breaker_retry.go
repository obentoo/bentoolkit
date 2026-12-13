package autoupdate

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/sony/gobreaker"
)

// breakerCoolOffMargin is added to the breaker's own open interval before the
// re-check, so the first request lands after the breaker went half-open rather
// than racing its timer.
const breakerCoolOffMargin = 2 * time.Second

// breakerTripped reports whether err is a host's circuit breaker refusing the
// request, rather than the request itself failing.
func breakerTripped(err error) bool {
	return errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests)
}

// retryBreakerTripped re-checks, once and one at a time, every package of the
// run whose failure was a circuit breaker refusing the request, after waiting
// for the breakers to go half-open.
//
// A breaker trips on a host, but every package of that host then fails fast
// for the rest of the pass: on 2026-12-12 a --concurrency 40 check reported
// dev-cpp/eigen, both inkscape lines and sane-backends as errors because
// gitlab.com briefly failed, and gitlab.com answered seconds later. Sequential
// re-checks keep the second attempt from tripping the breaker again the way
// the parallel pass did. check is CheckPackage in CheckAll; a test passes a
// fake.
func (c *Checker) retryBreakerTripped(ctx context.Context, run *checkAllRun, check func(context.Context, string) (*CheckResult, error)) {
	run.mu.Lock()
	var names []string
	for name, err := range run.failures {
		if breakerTripped(err) {
			names = append(names, name)
		}
	}
	run.mu.Unlock()
	if len(names) == 0 {
		return
	}
	sort.Strings(names)

	coolOff := c.breakerCoolOff
	if coolOff <= 0 {
		coolOff = fetch.DefaultBreakerTimeout + breakerCoolOffMargin
	}
	c.logger().Info("check: re-checking packages a circuit breaker refused, after the breaker cool-off",
		"count", len(names), "packages", names, "cool_off", coolOff)
	timer := time.NewTimer(coolOff)
	select {
	case <-ctx.Done():
		timer.Stop()
		return
	case <-timer.C:
	}

	for _, name := range names {
		if ctx.Err() != nil {
			return
		}
		result, err := check(ctx, name)
		if err == nil {
			c.logger().Info("check: package recovered on the breaker re-check", "package", name)
		}
		run.mu.Lock()
		delete(run.failures, name)
		run.mu.Unlock()
		run.record(name, result, err)
	}
}
