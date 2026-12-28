package autoupdate

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// The revive scan of 2026-12-28 lost 37 packages to one host without a single
// re-check, and reported them in one line of 10 000 characters.
func TestFindRevivable_ARefusingHostIsRecheckedAndReportedOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(srv.Close)

	const refused = 4
	pkgs, versions := map[string]registry.PackageConfig{}, map[string][]string{}
	for i := range fetch.DefaultBreakerMaxFailures + refused {
		pkg := fmt.Sprintf("dev-libs/p%d", i)
		pkgs[pkg] = registry.PackageConfig{Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto}
		versions[pkg] = []string{"1.0"}
	}
	checker := newReviveChecker(t, pkgs)
	checker.concurrency = 1
	checker.breakerCoolOff = time.Millisecond
	checker.httpClient = fetch.NewRetryableHTTPClientWithConfig(fetch.RetryConfig{MaxRetries: 0, Timeout: 5 * time.Second})

	_, err := checker.FindRevivable(t.Context(), &fakeProvider{versions: versions})
	var soft *ReviveSoftErrors
	if !errors.As(err, &soft) || len(soft.Failures) != len(pkgs) {
		t.Fatalf("got %v, want a *ReviveSoftErrors naming all %d packages", err, len(pkgs))
	}
	lines := soft.Lines()
	if len(lines) != fetch.DefaultBreakerMaxFailures+1 {
		t.Fatalf("%d lines, want one per real failure and one for the host:\n%s", len(lines), strings.Join(lines, "\n"))
	}
	if last := lines[len(lines)-1]; !strings.Contains(last, fmt.Sprintf("%d packages not checked", refused)) || !strings.Contains(last, "status 503") {
		t.Errorf("host line = %q", last)
	}
	if !checker.silentHosts[strings.TrimPrefix(srv.URL, "http://")] {
		t.Error("the scan did not re-check the host through every round")
	}
}
