package github

import (
	"log/slog"
	"net/http"
	"strings"
	"sync"

	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/common/secrets"
)

// Tokens is a list of GitHub tokens, best first, and the one in use. Concurrent
// requests share one, so mu guards next. A nil *Tokens holds none.
type Tokens struct {
	log    *slog.Logger
	tokens []secrets.Candidate

	mu sync.Mutex
	// next is the index of the token in use; len(tokens) once GitHub refused
	// them all.
	next int
}

// NewTokens returns the non-empty tokens as a list that reports each refusal to
// log.
func NewTokens(log *slog.Logger, tokens ...secrets.Candidate) *Tokens {
	t := &Tokens{log: logging.OrDiscard(log)}
	for _, c := range tokens {
		if c.Value != "" {
			t.tokens = append(t.tokens, c)
		}
	}
	return t
}

// Values are all the tokens, in order, for a caller that scrubs them.
func (t *Tokens) Values() []string {
	if t == nil {
		return nil
	}
	values := make([]string, 0, len(t.tokens))
	for _, c := range t.tokens {
		values = append(values, c.Value)
	}
	return values
}

// Current is the token in use, or "".
func (t *Tokens) Current() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.currentLocked()
}

func (t *Tokens) currentLocked() string {
	if t.next == len(t.tokens) {
		return ""
	}
	return t.tokens[t.next].Value
}

// Authorize sets the token in use on req, or removes its Authorization when
// there is none.
func (t *Tokens) Authorize(req *http.Request) {
	setBearer(req, t.Current())
}

func setBearer(req *http.Request, token string) {
	if token == "" {
		req.Header.Del("Authorization")
		return
	}
	req.Header.Set("Authorization", "Bearer "+token)
}

// Retry reports whether req, which GitHub answered with status, is worth
// sending again, and sets the token to send it with: the next one, or none once
// all were refused. GitHub answers 401 to a stale token even for public data.
//
// It is false for any other status, and for a request whose credential is not
// one of these tokens: there is nothing to replace.
//
// Requests that carried the same stale token all get here. The first moves on
// to the next token and logs it; the others only take what is in use by then.
func (t *Tokens) Retry(req *http.Request, status int) bool {
	sent, bearer := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
	if t == nil || status != http.StatusUnauthorized || !bearer {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for i, c := range t.tokens {
		if c.Value != sent {
			continue
		}
		if i == t.next {
			t.next++
			t.warnLocked(c.Source)
		}
		setBearer(req, t.currentLocked())
		return true
	}
	return false
}

// warnLocked says which token GitHub refused and what happens now.
func (t *Tokens) warnLocked(source string) {
	if t.next == len(t.tokens) {
		t.log.Warn("GitHub refused the token (HTTP 401): continuing without one, limited to 60 requests an hour",
			"refused", source)
		return
	}
	t.log.Warn("GitHub refused the token (HTTP 401): using the next one",
		"refused", source, "using", t.tokens[t.next].Source)
}
