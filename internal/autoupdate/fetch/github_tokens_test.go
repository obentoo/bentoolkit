package fetch

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/secrets"
)

// refusingGitHub answers 401 to every token but accepts, and 200 otherwise.
// Anonymous requests are answered 200, as GitHub does for public data.
type refusingGitHub struct {
	accepts string
	mu      sync.Mutex
	auth    []string
}

func (g *refusingGitHub) RoundTrip(req *http.Request) (*http.Response, error) {
	auth := req.Header.Get("Authorization")
	g.mu.Lock()
	g.auth = append(g.auth, auth)
	g.mu.Unlock()
	status := http.StatusUnauthorized
	if auth == "" || auth == "Bearer "+g.accepts {
		status = http.StatusOK
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader("{}")), Request: req}, nil
}

func TestGitHubTokens_ARefusedTokenGivesWayToTheNext(t *testing.T) {
	const api = "https://api.github.com/repos/o/r/releases"
	stale := secrets.Candidate{Value: "stale-value", Source: "GITHUB_TOKEN (environment)"}
	alsoStale := secrets.Candidate{Value: "other-stale-value", Source: "GH_TOKEN (environment)"}
	valid := secrets.Candidate{Value: "valid-value", Source: "GITHUB_TOKEN (/secrets)"}

	cases := []struct {
		name       string
		tokens     []secrets.Candidate
		url        string
		headers    map[string]string
		wantStatus int
		wantAuth   []string
		wantToken  string
		wantLog    []string
	}{
		{"the next token is used", []secrets.Candidate{stale, valid}, api, nil,
			http.StatusOK, []string{"Bearer stale-value", "Bearer valid-value"}, "valid-value",
			[]string{"using the next one", "GITHUB_TOKEN (environment)", "GITHUB_TOKEN (/secrets)"}},
		{"all refused: anonymous", []secrets.Candidate{stale, alsoStale}, api, nil,
			http.StatusOK, []string{"Bearer stale-value", "Bearer other-stale-value", ""}, "",
			[]string{"60 requests an hour"}},
		{"a valid token is sent once", []secrets.Candidate{valid, stale}, api, nil,
			http.StatusOK, []string{"Bearer valid-value"}, "valid-value", nil},
		{"the caller's own credential is not replaced", []secrets.Candidate{valid}, api, map[string]string{"Authorization": "Bearer own"},
			http.StatusUnauthorized, []string{"Bearer own"}, "valid-value", nil},
		{"another host gets no token", []secrets.Candidate{stale, valid}, "https://example.org/x", nil,
			http.StatusOK, []string{""}, "stale-value", nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gh := &refusingGitHub{accepts: valid.Value}
			var log bytes.Buffer
			client := NewRetryableHTTPClient()
			client.SetHTTPClient(&http.Client{Transport: gh})
			client.SetLogger(slog.New(slog.NewTextHandler(&log, nil)))
			client.SetGitHubTokens(tc.tokens...)

			resp, err := client.GetWithHeadersContext(context.Background(), tc.url, tc.headers)
			if err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != tc.wantStatus {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.wantStatus)
			}
			if got, want := strings.Join(gh.auth, "|"), strings.Join(tc.wantAuth, "|"); got != want {
				t.Errorf("Authorization sent = %q, want %q", got, want)
			}
			if got := client.GetGitHubToken(); got != tc.wantToken {
				t.Errorf("token in use = %q, want %q", got, tc.wantToken)
			}
			for _, want := range tc.wantLog {
				if !strings.Contains(log.String(), want) {
					t.Errorf("log lacks %q:\n%s", want, log.String())
				}
			}
			if tc.wantLog == nil && log.Len() > 0 {
				t.Errorf("unexpected log:\n%s", log.String())
			}
			if strings.Contains(log.String(), "-value") {
				t.Errorf("a token reached the log:\n%s", log.String())
			}
		})
	}
}

// TestGitHubTokens_ConcurrentRefusalsMoveOnce: workers sharing the client send
// the stale token together, and only the first refusal moves to the next one.
func TestGitHubTokens_ConcurrentRefusalsMoveOnce(t *testing.T) {
	gh := &refusingGitHub{accepts: "valid-value"}
	var log bytes.Buffer
	client := NewRetryableHTTPClient()
	client.SetHTTPClient(&http.Client{Transport: gh})
	client.SetLogger(slog.New(slog.NewTextHandler(&log, nil)))
	client.SetGitHubTokens(secrets.Candidate{Value: "stale-value", Source: "a"}, secrets.Candidate{Value: "valid-value", Source: "b"})

	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			resp, err := client.GetWithContext(context.Background(), "https://api.github.com/repos/o/r")
			if err != nil {
				t.Error(err)
				return
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Errorf("status = %d, want 200", resp.StatusCode)
			}
		})
	}
	wg.Wait()
	if got := client.GetGitHubToken(); got != "valid-value" {
		t.Errorf("token in use = %q, want the valid one", got)
	}
	if n := strings.Count(log.String(), "refused the token"); n != 1 {
		t.Errorf("%d warnings, want 1:\n%s", n, log.String())
	}
}
