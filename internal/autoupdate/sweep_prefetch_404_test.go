package autoupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
)

// statusServer answers every request with status and counts the requests.
func statusServer(t *testing.T, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
	}))
	t.Cleanup(ts.Close)
	return ts, &hits
}

// net-im/telegram-desktop-bin 7.5.3 on 2026-12-13: one distfile answered 404
// while the other (32 MB) downloaded. A 404 is definite, so the prefetch asks
// once and moves on; the summary names the file and the status, and the URL is
// kept for the classification that follows.
func TestPrefetchA404FailsFastWithoutRetry(t *testing.T) {
	ts, hits := statusServer(t, http.StatusNotFound)
	uri := ts.URL + "/td-setup-linux-x64-7.5.3.tar.xz"
	s := newPrefetchSweeper(t, ManifestLimits{})

	start := time.Now()
	stats := s.prefetchDistfiles(t.Context(), "net-im/telegram-desktop-bin", t.TempDir(),
		[]prefetchItem{{Name: "td-setup-linux-x64-7.5.3.tar.xz", URIs: []string{uri}}})
	took := time.Since(start)

	if took > 500*time.Millisecond {
		t.Errorf("a 404 took %s to fail, want well under a second", took)
	}
	if n := hits.Load(); n != 1 {
		t.Errorf("the server got %d request(s) for a 404, want exactly 1 (no retry)", n)
	}
	if stats.Failed != 1 || stats.Fetched != 0 {
		t.Errorf("stats = %+v, want 1 failed, 0 fetched", stats)
	}
	if len(stats.Failures) != 1 || stats.Failures[0] != "td-setup-linux-x64-7.5.3.tar.xz: HTTP 404" {
		t.Errorf("failures = %q, want the file named with HTTP 404", stats.Failures)
	}
	if !s.notFound.has(uri) {
		t.Errorf("the 404 of %s was not kept for the classification", uri)
	}
}

// A 5xx is not a verdict on the file, so it is not kept as known-missing; the
// prefetch is best effort and leaves the file to pkgdev, whose own fetch
// retries it.
func TestPrefetchA5xxIsNotKeptAsMissing(t *testing.T) {
	ts, _ := statusServer(t, http.StatusBadGateway)
	uri := ts.URL + "/a.tar"
	s := newPrefetchSweeper(t, ManifestLimits{})

	stats := s.prefetchDistfiles(t.Context(), "dev-util/x", t.TempDir(), []prefetchItem{{Name: "a.tar", URIs: []string{uri}}})
	if stats.Failed != 1 || len(stats.Failures) != 1 || !strings.HasSuffix(stats.Failures[0], "HTTP 502") {
		t.Errorf("stats = %+v, want one failure naming HTTP 502", stats)
	}
	if s.notFound.has(uri) {
		t.Errorf("a 502 from %s was kept as a definite 404", uri)
	}
}

// The probe the classification sends goes through the retrying client: a 404
// returns on the first answer, while a 5xx is retried with backoff until the
// retries run out.
func TestHeadStatusRetriesOnlyTransientStatuses(t *testing.T) {
	newSweeperFor := func(t *testing.T) *sweeper {
		c := fetch.NewRetryableHTTPClient().WithCircuitBreaker(false)
		c.SetDelayFunc(func(time.Duration) {})
		return newSweeper(t.TempDir(), withSweeperHTTPClient(c))
	}

	t.Run("404", func(t *testing.T) {
		ts, hits := statusServer(t, http.StatusNotFound)
		start := time.Now()
		status, err := newSweeperFor(t).headStatus(t.Context(), ts.URL+"/missing")
		if err != nil || status != http.StatusNotFound {
			t.Fatalf("headStatus = %d, %v; want 404, nil", status, err)
		}
		if took := time.Since(start); took > 500*time.Millisecond {
			t.Errorf("a 404 took %s, want well under a second", took)
		}
		if n := hits.Load(); n != 1 {
			t.Errorf("a 404 was requested %d time(s), want 1", n)
		}
	})

	t.Run("503", func(t *testing.T) {
		ts, hits := statusServer(t, http.StatusServiceUnavailable)
		_, err := newSweeperFor(t).headStatus(t.Context(), ts.URL+"/flaky")
		if err == nil {
			t.Fatal("headStatus succeeded on a server that only answers 503")
		}
		if want := int32(fetch.DefaultMaxRetries + 1); hits.Load() != want {
			t.Errorf("a 503 was requested %d time(s), want %d (the first try plus every retry)", hits.Load(), want)
		}
	})
}

// The classification reuses the prefetch's 404: the URL the prefetch was told
// is missing is not probed again, and only the published counterpart is.
func TestUnpublishedClassificationReusesThePrefetch404(t *testing.T) {
	const (
		oldURI = "https://github.com/golang/vuln/releases/download/v1.8.0/govulncheck-linux-amd64.tar.gz"
		newURI = "https://github.com/golang/vuln/releases/download/v1.9.0/govulncheck-linux-amd64.tar.gz"
	)
	f := unpublishedFixture(t, newURI, oldURI)
	f.tr.set(http.MethodGet, newURI, s090Resp{status: http.StatusNotFound})
	f.tr.set(http.MethodHead, newURI, s090Resp{status: http.StatusNotFound})
	f.tr.set(http.MethodHead, oldURI, s090Resp{status: http.StatusOK})
	a := f.applier(t, &fakeFixer{summary: "should not run"})

	distdir, err := a.runManifestWithFix(context.WithoutCancel(t.Context()), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if err == nil {
		t.Fatal("runManifestWithFix succeeded although pkgdev failed")
	}

	var gets, heads, oldHeads int
	for _, r := range f.tr.requests() {
		switch {
		case r.url == newURI && r.method == http.MethodGet:
			gets++
		case r.url == newURI && r.method == http.MethodHead:
			heads++
		case r.url == oldURI && r.method == http.MethodHead:
			oldHeads++
		}
	}
	if gets != 1 {
		t.Errorf("the prefetch sent %d GET(s) for %s, want 1", gets, newURI)
	}
	if heads != 0 {
		t.Errorf("the classification probed %s %d time(s) after the prefetch's 404, want 0", newURI, heads)
	}
	if oldHeads != 1 {
		t.Errorf("the published counterpart was probed %d time(s), want 1", oldHeads)
	}
}
