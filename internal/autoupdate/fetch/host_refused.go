package fetch

import (
	"context"
	"errors"
	"fmt"
	"net/url"

	"github.com/sony/gobreaker"
)

// HostRefusedError is a request that was never sent: the circuit breaker of its
// host is open after repeated failures. It unwraps to the breaker's own error.
type HostRefusedError struct {
	// Host is the host:port the breaker guards.
	Host string
	// Cause is why the last request that did reach out failed, "" when unknown.
	// It is text: it belongs to another request, so nothing may match on it.
	Cause string
	state error
}

func (e *HostRefusedError) Error() string {
	cause := e.Cause
	if cause == "" {
		cause = "unknown"
	}
	if errors.Is(e.state, gobreaker.ErrTooManyRequests) {
		return fmt.Sprintf("circuit breaker open for %s (last failure: %s; probes already in flight): %v", e.Host, cause, e.state)
	}
	return fmt.Sprintf("circuit breaker open for %s (last failure: %s; next probe within %v): %v", e.Host, cause, DefaultBreakerTimeout, e.state)
}

func (e *HostRefusedError) Unwrap() error { return e.state }

// noteFailure remembers why an attempt on host failed. The url.Error around a
// transport failure is dropped: it repeats the whole URL, query included, and
// this text is shown for other packages' requests. A cancelled run says nothing
// about the host.
func (c *RetryableHTTPClient) noteFailure(host string, err error) {
	if errors.Is(err, context.Canceled) {
		return
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		err = urlErr.Err
	}
	c.breakerMu.Lock()
	defer c.breakerMu.Unlock()
	if c.lastFailures == nil {
		c.lastFailures = make(map[string]string)
	}
	c.lastFailures[host] = err.Error()
}

func (c *RetryableHTTPClient) lastFailure(host string) string {
	c.breakerMu.Lock()
	defer c.breakerMu.Unlock()
	return c.lastFailures[host]
}
