package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/sony/gobreaker"
)

// breakerCoolOffMargin is added to the breaker's own open interval before the
// re-check, so the first request lands after the breaker went half-open rather
// than racing its timer.
const breakerCoolOffMargin = 2 * time.Second

// breakerRounds are the waits before each re-check round, in cool-offs. One
// round was not enough on 2026-12-28: download.gnome.org was still failing 32
// seconds later, and 21 packages plus 37 of the revive scan were lost to it.
var breakerRounds = []time.Duration{1, 2, 4}

// breakerTripped reports whether err is a host's circuit breaker refusing the
// request, rather than the request itself failing.
func breakerTripped(err error) bool {
	return errors.Is(err, gobreaker.ErrOpenState) || errors.Is(err, gobreaker.ErrTooManyRequests)
}

// refusedHost is the host whose breaker refused the request behind err, or "".
func refusedHost(err error) string {
	var refused *fetch.HostRefusedError
	if errors.As(err, &refused) {
		return refused.Host
	}
	return ""
}

// retryBreakerTripped re-checks every package of the run whose failure was a
// circuit breaker refusing the request (see recheckTripped). check is
// CheckPackage in CheckAll; a test passes a fake.
func (c *Checker) retryBreakerTripped(ctx context.Context, run *checkAllRun, check func(context.Context, string) (*CheckResult, error)) {
	run.mu.Lock()
	tripped := make(map[string]error)
	for name, err := range run.failures {
		if breakerTripped(err) {
			tripped[name] = err
		}
	}
	run.mu.Unlock()
	c.recheckTripped(ctx, tripped, func(ctx context.Context, name string) error {
		result, err := check(ctx, name)
		run.mu.Lock()
		delete(run.failures, name)
		run.mu.Unlock()
		run.record(name, result, err)
		return err
	})
}

// recheckTripped runs check again for the packages of tripped, one at a time,
// in rounds that wait for the breakers to go half-open.
//
// A breaker trips on a host, but every package of that host then fails fast
// for the rest of the pass: on 2026-12-12 a --concurrency 40 check reported
// dev-cpp/eigen, both inkscape lines and sane-backends as errors because
// gitlab.com briefly failed, and gitlab.com answered seconds later. Sequential
// re-checks keep the second attempt from tripping the breaker again the way
// the parallel pass did.
//
// Within a round, a host that refuses again is left alone until the next one.
// The package that found it refusing goes last then, so one URL that always
// fails cannot speak for its whole host. A host that outlasts every round is
// remembered: a later scan of this Checker does not wait for it again.
func (c *Checker) recheckTripped(ctx context.Context, tripped map[string]error, check func(context.Context, string) error) {
	var queue []string
	for name, err := range tripped {
		if !c.silentHosts[refusedHost(err)] {
			queue = append(queue, name)
		}
	}
	sort.Strings(queue)

	coolOff := c.breakerCoolOff
	if coolOff <= 0 {
		coolOff = fetch.DefaultBreakerTimeout + breakerCoolOffMargin
	}
	hosts := make(map[string]string, len(queue))
	for _, name := range queue {
		hosts[name] = refusedHost(tripped[name])
	}
	for round, factor := range breakerRounds {
		if len(queue) == 0 {
			return
		}
		c.logger().Info("check: re-checking packages a circuit breaker refused, after the breaker cool-off",
			"count", len(queue), "packages", queue, "cool_off", coolOff*factor, "round", round+1, "rounds", len(breakerRounds))
		if !sleepContext(ctx, coolOff*factor) {
			return
		}
		if queue = c.recheckRound(ctx, queue, hosts, check); ctx.Err() != nil {
			return
		}
	}
	for _, name := range queue {
		if host := hosts[name]; host != "" {
			if c.silentHosts == nil {
				c.silentHosts = make(map[string]bool)
			}
			c.silentHosts[host] = true
		}
	}
}

// recheckRound runs check once for each package of queue whose host does not
// refuse again, and returns the ones left for the next round, those that were
// refused last. It keeps hosts, the refusing host of each package, up to date.
func (c *Checker) recheckRound(ctx context.Context, queue []string, hosts map[string]string, check func(context.Context, string) error) []string {
	var skipped, refused []string
	refusing := make(map[string]bool)
	for _, name := range queue {
		if ctx.Err() != nil {
			return nil
		}
		if refusing[hosts[name]] {
			skipped = append(skipped, name)
			continue
		}
		err := check(ctx, name)
		if breakerTripped(err) {
			refused = append(refused, name)
			hosts[name] = refusedHost(err)
			refusing[hosts[name]] = hosts[name] != ""
			continue
		}
		if err == nil {
			c.logger().Info("check: package recovered on the breaker re-check", "package", name)
		}
	}
	return slices.Concat(skipped, refused)
}

// sleepContext waits for d and reports whether it passed before ctx ended.
func sleepContext(ctx context.Context, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

// failureLines renders per-package failures sorted by package, with the ones a
// single host refused gathered in one line at the end: they share one cause,
// and repeating it per package hid how few things had gone wrong.
func failureLines(failures map[string]error) []string {
	pkgs := make([]string, 0, len(failures))
	byHost := make(map[string][]string)
	for pkg, err := range failures {
		pkgs = append(pkgs, pkg)
		if host := refusedHost(err); host != "" {
			byHost[host] = append(byHost[host], pkg)
		}
	}
	sort.Strings(pkgs)

	var lines, hosts []string
	for _, pkg := range pkgs {
		err := failures[pkg]
		if host := refusedHost(err); len(byHost[host]) > 1 {
			if !slices.Contains(hosts, host) {
				hosts = append(hosts, host)
			}
			continue
		}
		msg := ""
		if err != nil {
			msg = err.Error()
		}
		lines = append(lines, pkg+": "+msg)
	}
	sort.Strings(hosts)
	for _, host := range hosts {
		refused := byHost[host]
		sort.Strings(refused)
		var last *fetch.HostRefusedError
		errors.As(failures[refused[0]], &last)
		lines = append(lines, fmt.Sprintf("%s: %d packages not checked, the host kept failing (last failure: %s): %s",
			host, len(refused), last.Cause, strings.Join(refused, ", ")))
	}
	return lines
}

// ReviveSoftErrors are the lookups of a revive scan that failed, by package.
// The candidates returned beside it are complete for every other package.
type ReviveSoftErrors struct {
	Failures map[string]error
}

func (e *ReviveSoftErrors) Error() string {
	return fmt.Sprintf("revive scan had %d soft error(s): %s", len(e.Failures), strings.Join(e.Lines(), "; "))
}

// Lines is one line per cause: per package, or per host that refused several.
func (e *ReviveSoftErrors) Lines() []string { return failureLines(e.Failures) }
