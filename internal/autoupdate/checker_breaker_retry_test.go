package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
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

// tripBreaker returns the error a real client gives once host's breaker opened
// after status 503 answers.
func tripBreaker(t *testing.T, host string) error {
	t.Helper()
	client := fetch.NewRetryableHTTPClientWithConfig(fetch.RetryConfig{MaxRetries: 0, Timeout: time.Second})
	client.SetHTTPClient(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusServiceUnavailable, Body: http.NoBody, Header: http.Header{}, Request: r}, nil
	})})
	var err error
	for range fetch.DefaultBreakerMaxFailures + 1 {
		_, err = client.Get(context.Background(), "https://"+host+"/x") //nolint:bodyclose // every answer is an error
	}
	if !breakerTripped(err) || refusedHost(err) != host {
		t.Fatalf("setup: got %v, want a refusal of %s", err, host)
	}
	return fetchFailure(err)
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// On 2026-12-28 download.gnome.org was still failing at the single re-check, 32
// seconds later, and 21 packages were lost although the host came back.
func TestRetryBreakerTripped_HostThatRecoversInALaterRound(t *testing.T) {
	c := &Checker{breakerCoolOff: time.Millisecond}
	refused := tripBreaker(t, "gnome.test")
	run := newBreakerRetryRun(map[string]error{"a/a": refused, "a/b": refused, "a/c": refused})
	var checked []string
	c.retryBreakerTripped(context.Background(), run, func(_ context.Context, name string) (*CheckResult, error) {
		checked = append(checked, name)
		if len(checked) <= 2 {
			return nil, refused
		}
		return &CheckResult{Package: name}, nil
	})
	// One probe per round while the host refuses, a different package each time.
	if want := []string{"a/a", "a/b", "a/c", "a/a", "a/b"}; !slices.Equal(checked, want) {
		t.Errorf("checked %v, want %v", checked, want)
	}
	if len(run.failures) != 0 || len(run.results) != 3 {
		t.Errorf("failures %v, %d results; want none and 3", run.failures, len(run.results))
	}
}

// One host that stays down must not keep another host's packages waiting, and a
// second scan of the same run must not wait for it again.
func TestRecheckTripped_SilentHostIsRemembered(t *testing.T) {
	c := &Checker{breakerCoolOff: time.Millisecond}
	down, up := tripBreaker(t, "down.test"), tripBreaker(t, "up.test")
	calls := map[string]int{}
	check := func(_ context.Context, name string) error {
		calls[name]++
		if name == "a/up" {
			return nil
		}
		return down
	}
	c.recheckTripped(context.Background(), map[string]error{"a/down": down, "a/up": up}, check)
	if calls["a/down"] != len(breakerRounds) || calls["a/up"] != 1 {
		t.Errorf("calls %v, want %d for the host that is down and 1 for the other", calls, len(breakerRounds))
	}
	clear(calls)
	c.recheckTripped(context.Background(), map[string]error{"b/down": down, "a/up": up}, check)
	if calls["b/down"] != 0 || calls["a/up"] != 1 {
		t.Errorf("second scan: calls %v, want only a/up", calls)
	}
}

func TestFormatFailures_GathersTheHostThatRefusedSeveral(t *testing.T) {
	gnome, lone := tripBreaker(t, "gnome.test"), tripBreaker(t, "lone.test")
	b := BatchResult[CheckResult]{Failures: map[string]error{
		"x/vte": gnome, "a/meld": gnome, "m/lone": lone, "n/parse": errors.New("bad\njson"),
	}}
	var out strings.Builder
	b.FormatFailures(&out)
	want := "ERROR m/lone: " + lone.Error() + "\n" +
		"ERROR n/parse: bad\n  json\n" +
		"ERROR gnome.test: 2 packages not checked, the host kept failing (last failure: server error: status 503): a/meld, x/vte\n"
	if out.String() != want {
		t.Errorf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}
