package llm

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
)

// ErrClaudeNotAuthenticated marks a `claude` invocation that failed because the
// CLI has no usable login: an expired OAuth session, no login at all, or a
// rejected API key. It is orthogonal to the outcome sentinels (a failed login
// still exits non-zero), so a caller asks errors.Is for it first: the remedy is
// a login, not a retry, a larger budget or a different prompt.
var ErrClaudeNotAuthenticated = errors.New("claude is not authenticated")

// claudeAuthRemedy is the one action that clears ErrClaudeNotAuthenticated.
const claudeAuthRemedy = "log in by running `claude` (or check the configured Anthropic API key), then re-run"

// claudeAuthReasonMax bounds the CLI's own words quoted in the error.
const claudeAuthReasonMax = 200

// claudeAuthPrefixes are the lowercase openings of the CLI's authentication
// failures, as observed in its result text (2026-12-03: "Failed to authenticate:
// OAuth session expired and could not be refreshed"; earlier builds print
// "Not logged in · Please run /login" or "Invalid API key · Please run /login";
// 2026-12-12: "Login expired · Please run /login").
// The match is anchored at the start of the text on purpose: the result of a
// failed agent run can be the model's own prose, which may mention a login page
// while repairing a package, and that must not read as an expired login.
func claudeAuthPrefixes() []string {
	return []string{
		"failed to authenticate",
		"login expired",
		"not logged in",
		"invalid api key",
		"oauth token has expired",
		"oauth session expired",
		"api error: 401",
	}
}

// ClaudeAuthFailure reports whether a FAILED `claude` invocation failed to
// authenticate, and returns the CLI's own first line saying so, bounded. It
// reads the envelope's result and errors and the stderr; the caller only asks
// on a failure path (non-zero exit or is_error), never on a successful answer.
func ClaudeAuthFailure(env ClaudeCodeEnvelope, stderr string) (string, bool) {
	candidates := make([]string, 0, len(env.Errors)+2)
	candidates = append(candidates, env.Result)
	candidates = append(candidates, env.Errors...)
	candidates = append(candidates, stderr)
	for _, text := range candidates {
		line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
		line = strings.TrimSpace(line)
		lower := strings.ToLower(line)
		for _, p := range claudeAuthPrefixes() {
			if strings.HasPrefix(lower, p) {
				if r := []rune(line); len(r) > claudeAuthReasonMax {
					line = string(r[:claudeAuthReasonMax]) + "…"
				}
				return line, true
			}
		}
	}
	return "", false
}

// NotAuthenticatedError builds the error for an authentication failure the CLI
// reported in reason. It matches both ErrLLMRequestFailed and
// ErrClaudeNotAuthenticated, and names the remedy.
func NotAuthenticatedError(reason string) error {
	return fmt.Errorf("%w: %w (%s): %s", ErrLLMRequestFailed, ErrClaudeNotAuthenticated, reason, claudeAuthRemedy)
}

// ClaudeAuthLatch remembers, for the lifetime of one agent object, that the
// `claude` CLI is not authenticated, so the calls after the first one fail fast
// with the same cause instead of each spawning the CLI and each being reported
// as a failed repair or review. The zero value is ready; it is safe for
// concurrent use and must not be copied after first use.
type ClaudeAuthLatch struct {
	tripped atomic.Bool
}

// Observe trips the latch when err is an authentication failure, and returns
// err unchanged so a return statement can pass through it.
func (l *ClaudeAuthLatch) Observe(err error) error {
	if errors.Is(err, ErrClaudeNotAuthenticated) {
		l.tripped.Store(true)
	}
	return err
}

// Err returns nil until the latch has tripped, and from then on an error that
// matches ErrLLMRequestFailed and ErrClaudeNotAuthenticated without the CLI
// being started again.
func (l *ClaudeAuthLatch) Err() error {
	if !l.tripped.Load() {
		return nil
	}
	return fmt.Errorf("%w: %w (an earlier call in this run failed to authenticate, so this one was skipped): %s",
		ErrLLMRequestFailed, ErrClaudeNotAuthenticated, claudeAuthRemedy)
}
