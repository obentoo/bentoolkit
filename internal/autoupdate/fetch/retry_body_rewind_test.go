package fetch

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestRetryResendsRequestBody pins that a retried POST carries its body again.
// The retry loop sends req.Clone, which shares the Body the first attempt
// drained; net/http's transport rewinds it through GetBody. The advisory
// lookup's OSV query (a POST) relies on that, so a change to the retry loop
// that loses the rewind fails here rather than as an empty OSV query.
func TestRetryResendsRequestBody(t *testing.T) {
	var mu sync.Mutex
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		bodies = append(bodies, string(b))
		first := len(bodies) == 1
		mu.Unlock()
		if first {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer srv.Close()

	client := NewRetryableHTTPClient().WithCircuitBreaker(false)
	client.SetDelayFunc(func(time.Duration) {})
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, strings.NewReader(`{"q":1}`))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	_ = resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if len(bodies) != 2 {
		t.Fatalf("attempts = %d, want 2 (one 503, one retry)", len(bodies))
	}
	for i, b := range bodies {
		if b != `{"q":1}` {
			t.Errorf("attempt %d body = %q, want the original body", i+1, b)
		}
	}
}
