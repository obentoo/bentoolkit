package autoupdate

import (
	"bytes"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
)

// syncBuffer is a bytes.Buffer safe for the concurrent writes a logger may get.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestFetchUpstreamVersionRaw_FallbackAnswerIsLogged pins the WARN a check
// emits when the primary url fails and the fallback_url answers: without it a
// primary that died for good (gitweb.gentoo.org, 502 for days in December
// 2026) hides behind a green check. The line names both URLs and the primary's
// error, and never a header value.
func TestFetchUpstreamVersionRaw_FallbackAnswerIsLogged(t *testing.T) {
	t.Setenv("BENTOO_FB_SECRET", "fb-secret-value")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/primary" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte("2.0.0"))
	}))
	defer srv.Close()

	client := fetch.NewRetryableHTTPClient()
	client.SetDelayFunc(func(time.Duration) {})
	var logs syncBuffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	checker := newRateLimitTestChecker(t, "https://unused.example/",
		WithHTTPClient(client), WithRateLimiter(&recordingRateLimiter{}), WithLogger(logger))

	cfg := withFallback(regexPkg(srv.URL+"/primary",
		map[string]string{"X-Api-Key": "${BENTOO_FB_SECRET}"}), srv.URL+"/fallback")

	v, err := checker.fetchUpstreamVersionRaw(t.Context(), &cfg)
	if err != nil || v != "2.0.0" {
		t.Fatalf("fetchUpstreamVersionRaw = (%q, %v); want (2.0.0, nil) from the fallback", v, err)
	}
	var line string
	for l := range strings.SplitSeq(logs.String(), "\n") {
		if strings.Contains(l, "fallback_url answered") {
			line = l
		}
	}
	if line == "" {
		t.Fatalf("no fallback WARN logged; logs:\n%s", logs.String())
	}
	for _, want := range []string{"level=WARN", srv.URL + "/primary", srv.URL + "/fallback", "version=2.0.0", "502"} {
		if !strings.Contains(line, want) {
			t.Errorf("fallback line %q does not contain %q", line, want)
		}
	}
	if strings.Contains(logs.String(), "fb-secret-value") {
		t.Errorf("logs contain the header value:\n%s", logs.String())
	}

	t.Run("a primary that answers logs nothing about the fallback", func(t *testing.T) {
		var quiet syncBuffer
		c2 := newRateLimitTestChecker(t, "https://unused.example/", WithHTTPClient(client),
			WithRateLimiter(&recordingRateLimiter{}),
			WithLogger(slog.New(slog.NewTextHandler(&quiet, &slog.HandlerOptions{Level: slog.LevelDebug}))))
		ok := withFallback(regexPkg(srv.URL+"/fine", nil), srv.URL+"/fallback")
		if _, err := c2.fetchUpstreamVersionRaw(t.Context(), &ok); err != nil {
			t.Fatalf("fetchUpstreamVersionRaw: %v", err)
		}
		if strings.Contains(quiet.String(), "fallback_url answered") {
			t.Errorf("fallback WARN logged although the primary answered:\n%s", quiet.String())
		}
	})
}
