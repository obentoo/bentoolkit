package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/sony/gobreaker"
)

// breakerOpenErr is the failure CheckPackage reports while a host's circuit
// breaker is open, wrapped the way fetchFailure wraps it.
func breakerOpenErr(host string) error {
	return fetchFailure(fmt.Errorf("HTTP request to %s failed: circuit breaker open for %s: %w", host, host, gobreaker.ErrOpenState))
}

func newBreakerRetryRun(failures map[string]error) *checkAllRun {
	return &checkAllRun{failures: failures, total: uint64(len(failures))}
}

// On 2026-12-12 a --concurrency 40 check lost dev-cpp/eigen, both inkscape
// lines and sane-backends to gitlab.com's breaker: once it opened, every later
// request to the host failed fast, and the run reported them as errors although
// gitlab.com answered again seconds later.
func TestRetryBreakerTripped_RecoversAfterCoolOff(t *testing.T) {
	c := &Checker{breakerCoolOff: time.Millisecond}
	run := newBreakerRetryRun(map[string]error{
		"dev-cpp/eigen@3.4":       breakerOpenErr("gitlab.com"),
		"media-gfx/sane-backends": breakerOpenErr("gitlab.com"),
		"dev-libs/other":          errors.New("parse failed"),
	})
	var checked []string
	c.retryBreakerTripped(context.Background(), run, func(_ context.Context, name string) (*CheckResult, error) {
		checked = append(checked, name)
		return &CheckResult{Package: name, CurrentVersion: "1"}, nil
	})

	if want := []string{"dev-cpp/eigen@3.4", "media-gfx/sane-backends"}; !slices.Equal(checked, want) {
		t.Fatalf("re-checked %v, want only the breaker-tripped packages in order %v", checked, want)
	}
	if _, still := run.failures["dev-cpp/eigen@3.4"]; still {
		t.Errorf("eigen is still a failure after its re-check succeeded")
	}
	if _, kept := run.failures["dev-libs/other"]; !kept {
		t.Errorf("a failure that is not the breaker's was dropped; only breaker trips are retried")
	}
	if len(run.results) != 2 {
		t.Errorf("got %d results, want the 2 recovered packages", len(run.results))
	}
}

func TestRetryBreakerTripped_StillFailingKeepsTheLatestError(t *testing.T) {
	c := &Checker{breakerCoolOff: time.Millisecond}
	run := newBreakerRetryRun(map[string]error{"media-gfx/inkscape@stable": breakerOpenErr("gitlab.com")})
	second := breakerOpenErr("gitlab.com (second)")
	c.retryBreakerTripped(context.Background(), run, func(context.Context, string) (*CheckResult, error) {
		return nil, second
	})
	if got := run.failures["media-gfx/inkscape@stable"]; !errors.Is(got, second) {
		t.Fatalf("failure = %v, want the re-check's own error", got)
	}
	if len(run.results) != 0 {
		t.Errorf("a failed re-check produced a result")
	}
}

func TestRetryBreakerTripped_CancelledWaitRetriesNothing(t *testing.T) {
	c := &Checker{breakerCoolOff: time.Hour}
	run := newBreakerRetryRun(map[string]error{"dev-cpp/eigen@3.4": breakerOpenErr("gitlab.com")})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	c.retryBreakerTripped(ctx, run, func(context.Context, string) (*CheckResult, error) {
		t.Fatal("a package was re-checked although the run was cancelled during the cool-off")
		return nil, nil
	})
	if _, kept := run.failures["dev-cpp/eigen@3.4"]; !kept {
		t.Errorf("the original failure was dropped on cancel")
	}
}

func TestRetryBreakerTripped_NothingTrippedWaitsNot(t *testing.T) {
	c := &Checker{breakerCoolOff: time.Hour}
	run := newBreakerRetryRun(map[string]error{"dev-libs/other": errors.New("parse failed")})
	done := make(chan struct{})
	go func() {
		c.retryBreakerTripped(context.Background(), run, func(context.Context, string) (*CheckResult, error) {
			t.Error("re-checked a package whose failure is not the breaker's")
			return nil, nil
		})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("waited out the cool-off although no failure was the breaker's")
	}
}
