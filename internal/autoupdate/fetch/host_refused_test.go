package fetch

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/sony/gobreaker"
)

type failingRT struct{ err error }

func (f failingRT) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

func TestHostRefused_NamesTheRealCauseWithoutTheURL(t *testing.T) {
	c := newPerHostClient(failingRT{errors.New("connection reset by peer")})
	for range DefaultBreakerMaxFailures {
		_ = perHostGet(c, "http://dead.test/pkg?token=s3cret")
	}
	err := perHostGet(c, "http://dead.test/other")
	var refused *HostRefusedError
	if !errors.As(err, &refused) || refused.Host != "dead.test" || !errors.Is(err, gobreaker.ErrOpenState) {
		t.Fatalf("got %v, want a refusal of dead.test", err)
	}
	if refused.Cause != "connection reset by peer" {
		t.Errorf("cause = %q", refused.Cause)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("the refusal repeats another request's URL: %v", err)
	}
}

func TestHostRefused_CancelledRequestIsNoCause(t *testing.T) {
	c := newPerHostClient(nil)
	c.noteFailure("h.test", context.Canceled)
	if got := c.lastFailure("h.test"); got != "" {
		t.Errorf("cause = %q, want none", got)
	}
}
