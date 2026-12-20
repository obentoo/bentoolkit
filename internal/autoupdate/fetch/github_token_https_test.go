package fetch

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Story 052, sub-task 1.4 — S052-R5.1 (and the kept half, S052-R9.3): the
// automatic GitHub token is attached over https only.

// tokenTransport records the Authorization header of every request that
// reaches it and answers 200 without touching the network, so hostnames that
// cannot be served locally (api.github.com) can be exercised.
type tokenTransport struct {
	mu   sync.Mutex
	auth map[string][]string // URL -> Authorization values seen
}

func (tt *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	tt.mu.Lock()
	if tt.auth == nil {
		tt.auth = map[string][]string{}
	}
	tt.auth[req.URL.String()] = append(tt.auth[req.URL.String()], req.Header.Get("Authorization"))
	tt.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("{}")),
		Request:    req,
	}, nil
}

func (tt *tokenTransport) seen(u string) []string {
	tt.mu.Lock()
	defer tt.mu.Unlock()
	return append([]string(nil), tt.auth[u]...)
}

func TestIsGitHubAPIURL_HTTPSOnly(t *testing.T) {
	const token = "ghp_automatic"

	cases := []struct {
		name     string
		url      string
		wantAuth string
	}{
		// Hostile first: the cleartext URL on the right host.
		{"http api.github.com gets no token", "http://api.github.com/repos/o/r/releases", ""},
		{"lookalike suffix host gets no token", "https://api.github.com.evil.example/repos/o/r", ""},
		{"lookalike prefix host gets no token", "https://notapi.github.com/repos/o/r", ""},
		// Benign: https on the API host keeps the token (S052-R9.3).
		{"https api.github.com gets the bearer token", "https://api.github.com/repos/o/r/releases", "Bearer " + token},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt := &tokenTransport{}
			client := NewRetryableHTTPClient()
			client.SetHTTPClient(&http.Client{Transport: tt})
			client.SetDelayFunc(func(time.Duration) {})
			client.SetGitHubToken(token)

			resp, err := client.GetWithHeadersContext(context.Background(), tc.url, nil)
			if err != nil {
				t.Fatalf("GetWithHeadersContext(%s): %v", tc.url, err)
			}
			_ = resp.Body.Close()

			got := tt.seen(tc.url)
			if len(got) != 1 {
				t.Fatalf("transport saw %d requests for %s, want 1", len(got), tc.url)
			}
			if got[0] != tc.wantAuth {
				t.Errorf("Authorization sent to %s = %q, want %q", tc.url, got[0], tc.wantAuth)
			}
		})
	}
}

// TestDoAttachesGitHubToken covers the callers that build their own request.
// The advisory lookup is one: its client had the token and every request still
// went out anonymously, so a run with 25 masked versions spent the 60 req/h
// quota and answered HTTP 403 for the rest (2026-12-20).
func TestDoAttachesGitHubToken(t *testing.T) {
	const token = "ghp_automatic"
	cases := []struct {
		name, url, preset, wantAuth string
	}{
		{"http gets no token", "http://api.github.com/repos/o/r", "", ""},
		{"another host gets no token", "https://api.osv.dev/v1/query", "", ""},
		{"lookalike host gets no token", "https://api.github.com.evil.example/repos/o/r", "", ""},
		{"the API host gets the token", "https://api.github.com/repos/o/r/security-advisories", "", "Bearer " + token},
		{"the caller's own header wins", "https://api.github.com/repos/o/r", "Bearer own", "Bearer own"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tt := &tokenTransport{}
			client := NewRetryableHTTPClient()
			client.SetHTTPClient(&http.Client{Transport: tt})
			client.SetGitHubToken(token)

			req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, tc.url, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.preset != "" {
				req.Header.Set("Authorization", tc.preset)
			}
			resp, err := client.Do(req)
			if err != nil {
				t.Fatalf("Do(%s): %v", tc.url, err)
			}
			_ = resp.Body.Close()

			if got := tt.seen(tc.url); len(got) != 1 || got[0] != tc.wantAuth {
				t.Errorf("Authorization sent to %s = %q, want %q", tc.url, got, tc.wantAuth)
			}
			if got := req.Header.Get("Authorization"); got != tc.preset {
				t.Errorf("the caller's request was changed: Authorization = %q, want %q", got, tc.preset)
			}
		})
	}
}
