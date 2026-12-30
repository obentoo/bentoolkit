package provider

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/github"
	"github.com/obentoo/bentoolkit/internal/common/secrets"
)

// TestGitHubProvider_ARefusedTokenGivesWayToTheNext: with ::gentoo read through
// the API, one stale token failed all 243 lookups of a revive scan (2026-12-30).
func TestGitHubProvider_ARefusedTokenGivesWayToTheNext(t *testing.T) {
	var sent []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		sent = append(sent, auth)
		if auth == "Bearer stale" {
			http.Error(w, "Bad credentials", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(`[{"name":"foo-1.0.ebuild","type":"file"}]`))
	}))
	defer server.Close()

	stale := secrets.Candidate{Value: "stale", Source: "GITHUB_TOKEN (environment)"}
	valid := secrets.Candidate{Value: "valid", Source: "GITHUB_TOKEN (/secrets)"}
	var log bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&log, nil))

	for _, tc := range []struct {
		name string
		info RepositoryInfo
		want []string
		err  error
	}{
		{"the next token", RepositoryInfo{Token: "stale", GitHubTokens: github.NewTokens(logger, stale, valid)}, []string{"Bearer stale", "Bearer valid", "Bearer valid"}, nil},
		{"none left: anonymous", RepositoryInfo{Token: "stale", GitHubTokens: github.NewTokens(logger, stale)}, []string{"Bearer stale", "", ""}, nil},
		{"a repository's own token is not replaced", RepositoryInfo{Token: "stale"}, []string{"Bearer stale", "Bearer stale"}, ErrUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sent = nil
			tc.info.Name, tc.info.URL = "gentoo", "gentoo/gentoo"
			p, err := NewGitHubProvider(tc.info.Clone())
			if err != nil {
				t.Fatal(err)
			}
			p.BaseURL, p.CacheDir = server.URL, ""
			for range 2 {
				versions, err := p.GetPackageVersions(context.Background(), "dev-test", "foo")
				if !errors.Is(err, tc.err) {
					t.Fatalf("err = %v, want %v", err, tc.err)
				}
				if err == nil && (len(versions) != 1 || versions[0] != "1.0") {
					t.Errorf("versions = %v, want [1.0]", versions)
				}
			}
			if got, want := strings.Join(sent, "|"), strings.Join(tc.want, "|"); got != want {
				t.Errorf("Authorization sent = %q, want %q", got, want)
			}
		})
	}
	if n := strings.Count(log.String(), "refused the token"); n != 2 {
		t.Errorf("%d warnings, want one per list:\n%s", n, log.String())
	}
}
