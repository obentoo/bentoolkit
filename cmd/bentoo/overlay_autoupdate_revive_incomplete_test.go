package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/config"
)

// TestRevive_FailedLookupsAreNotNothingToRevive: on 2026-12-30 GitHub refused a
// stale token, 31 lookups failed, and the scan still ended in "Nothing to
// revive". A scan that could not look says it is incomplete.
func TestRevive_FailedLookupsAreNotNothingToRevive(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "Bad credentials", http.StatusUnauthorized)
	}))
	defer server.Close()

	for _, mode := range []string{"list", "all"} {
		t.Run(mode, func(t *testing.T) {
			td := defaultDeps()
			auOpts := testAutoupdateOptions()
			pinReviveConcurrency(t, auOpts)
			auOpts.only, auOpts.compile, auOpts.clean = "", false, false
			overlay := setupTestOverlay(t)
			writeReviveRegexConfig(t, overlay, "dev-test/foo", server.URL)
			withFakeGentoo(td, &fakeReviveProvider{versions: map[string][]string{"dev-test/foo": {"1.0.0"}}, dir: t.TempDir()})

			run := testAutoupdateRunWith(auOpts, td)
			var err error
			stdout := captureStdout(t, func() {
				if mode == "list" {
					err = run.runReviveList(context.Background(), overlay, t.TempDir(), 0, &config.Config{}, config.LLMConfig{})
				} else {
					err = run.runRevive(context.Background(), overlay, t.TempDir(), "all", 0, &config.Config{}, config.LLMConfig{})
				}
			})
			if err != nil {
				t.Errorf("err = %v, want nil: a soft error does not fail the scan", err)
			}
			if strings.Contains(stdout, "Nothing to revive") {
				t.Errorf("a scan whose lookup failed claimed a result:\n%s", stdout)
			}
			if want := "The scan is incomplete: 1 package(s) could not be looked up"; !strings.Contains(stdout, want) {
				t.Errorf("output lacks %q:\n%s", want, stdout)
			}
		})
	}
}
