package llm

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// authExpiredEnvelope is what claude printed on 2026-12-03 once its OAuth login
// had expired: exit 1, subtype "success", the cause only in result.
const authExpiredEnvelope = `{"type":"result","subtype":"success","is_error":true,"result":"Failed to authenticate: OAuth session expired and could not be refreshed"}`

func TestClaudeAuthFailure_RecognisesTheCLIsLoginFailures(t *testing.T) {
	cases := []struct {
		name   string
		env    ClaudeCodeEnvelope
		stderr string
		want   bool
	}{
		{"expired OAuth session in result", ClaudeCodeEnvelope{Subtype: "success", IsError: true,
			Result: "Failed to authenticate: OAuth session expired and could not be refreshed"}, "", true},
		{"never logged in", ClaudeCodeEnvelope{Result: "Not logged in · Please run /login"}, "", true},
		{"login expired (2026-12-12 wording)", ClaudeCodeEnvelope{Result: "Login expired · Please run /login"}, "", true},
		{"rejected API key", ClaudeCodeEnvelope{Result: "Invalid API key · Please run /login"}, "", true},
		{"in the errors list", ClaudeCodeEnvelope{Errors: []string{"OAuth token has expired. Please obtain a new token"}}, "", true},
		{"only on stderr", ClaudeCodeEnvelope{}, "  Not logged in\n", true},
		{"a 401 from the API", ClaudeCodeEnvelope{Result: `API Error: 401 {"type":"error","error":{"type":"authentication_error"}}`}, "", true},
		// Hostile: a model that talks about logins mid-sentence is not a login failure.
		{"model prose mentioning a login", ClaudeCodeEnvelope{Subtype: "error_max_turns", IsError: true,
			Result: "Patched the ebuild; the upstream test says not logged in when /login is unreachable"}, "", false},
		{"an unrelated failure", ClaudeCodeEnvelope{Subtype: "error_during_execution", IsError: true,
			Result: "stopped", Errors: []string{"ran out of turns"}}, "boom", false},
		{"nothing at all", ClaudeCodeEnvelope{}, "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reason, got := ClaudeAuthFailure(tc.env, tc.stderr)
			if got != tc.want {
				t.Fatalf("ClaudeAuthFailure = %v (%q), want %v", got, reason, tc.want)
			}
			if got && (reason == "" || strings.Contains(reason, "\n")) {
				t.Errorf("reason %q must be one non-empty line", reason)
			}
		})
	}
}

func TestClaudeAuthFailure_BoundsTheQuotedReason(t *testing.T) {
	reason, ok := ClaudeAuthFailure(ClaudeCodeEnvelope{Result: "Failed to authenticate: " + strings.Repeat("x", 1000)}, "")
	if !ok {
		t.Fatal("a long login failure was not recognised")
	}
	if n := len([]rune(reason)); n > claudeAuthReasonMax+1 {
		t.Errorf("reason is %d runes, want at most %d", n, claudeAuthReasonMax+1)
	}
}

func TestNotAuthenticatedError_MatchesBothSentinelsAndNamesTheRemedy(t *testing.T) {
	err := NotAuthenticatedError("Failed to authenticate: OAuth session expired")
	if !errors.Is(err, ErrClaudeNotAuthenticated) || !errors.Is(err, ErrLLMRequestFailed) {
		t.Fatalf("%q does not match both ErrClaudeNotAuthenticated and ErrLLMRequestFailed", err)
	}
	want := "LLM API request failed: claude is not authenticated (Failed to authenticate: OAuth session expired): " +
		"log in by running `claude` (or check the configured Anthropic API key), then re-run"
	if err.Error() != want {
		t.Errorf("message = %q\nwant      %q", err.Error(), want)
	}
}

func TestClaudeAuthLatch(t *testing.T) {
	var l ClaudeAuthLatch
	if l.Err() != nil {
		t.Fatal("a fresh latch reports an error")
	}
	other := errors.New("boom")
	if got := l.Observe(other); got != other { //nolint:errorlint // identity: Observe must return its argument unchanged
		t.Errorf("Observe changed its argument: %v", got)
	}
	if l.Err() != nil {
		t.Fatal("an unrelated error tripped the latch")
	}
	l.Observe(NotAuthenticatedError("Not logged in"))
	err := l.Err()
	if !errors.Is(err, ErrClaudeNotAuthenticated) || !errors.Is(err, ErrLLMRequestFailed) {
		t.Fatalf("tripped latch error %q does not match both sentinels", err)
	}
	if !strings.Contains(err.Error(), "skipped") {
		t.Errorf("tripped latch error %q does not say the call was skipped", err)
	}
}

// countingSeam runs script for every spawn and counts the spawns.
func countingSeam(script string) (func(ctx context.Context, name string, arg ...string) *exec.Cmd, *atomic.Int32) {
	var n atomic.Int32
	return func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		n.Add(1)
		return exec.CommandContext(ctx, "sh", "-c", script)
	}, &n
}

func TestRun_AnExpiredLoginIsNamedAndNotRetried(t *testing.T) {
	seam, spawns := countingSeam("printf '%s' '" + authExpiredEnvelope + "'; exit 1")
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam), WithClaudeCodeTimeout(30*time.Second))

	_, err := c.run(t.Context(), "instr", []byte("content"), "")
	if !errors.Is(err, ErrClaudeNotAuthenticated) || !errors.Is(err, ErrLLMRequestFailed) || !errors.Is(err, ErrClaudeExitedNonZero) {
		t.Fatalf("first call: %v; want ErrClaudeNotAuthenticated, ErrLLMRequestFailed and ErrClaudeExitedNonZero", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "OAuth session expired") || !strings.Contains(msg, "log in") {
		t.Errorf("first call: %q does not name the cause and the remedy", msg)
	}
	if strings.Contains(msg, "(success)") {
		t.Errorf("first call: %q still frames a login failure as a success", msg)
	}

	_, err = c.run(t.Context(), "instr", []byte("content"), "")
	if !errors.Is(err, ErrClaudeNotAuthenticated) || !errors.Is(err, ErrClaudeCouldNotStart) {
		t.Fatalf("second call: %v; want ErrClaudeNotAuthenticated and ErrClaudeCouldNotStart", err)
	}
	if n := spawns.Load(); n != 1 {
		t.Errorf("claude was spawned %d times; after a login failure it must not be started again", n)
	}
}

func TestRun_AZeroExitLoginEnvelopeIsNamedToo(t *testing.T) {
	seam, _ := countingSeam("printf '%s' '" + authExpiredEnvelope + "'")
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam), WithClaudeCodeTimeout(30*time.Second))
	_, err := c.run(t.Context(), "instr", []byte("content"), "")
	if !errors.Is(err, ErrClaudeNotAuthenticated) || !errors.Is(err, ErrClaudeUnusableOutput) {
		t.Fatalf("got %v; want ErrClaudeNotAuthenticated and ErrClaudeUnusableOutput", err)
	}
}

func TestRun_AnUnrelatedFailureLeavesTheLatchOpen(t *testing.T) {
	seam, spawns := countingSeam(`printf '%s' '{"type":"result","subtype":"error_during_execution","is_error":true,"errors":["boom"]}'; exit 3`)
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam), WithClaudeCodeTimeout(30*time.Second))
	for i := range 2 {
		_, err := c.run(t.Context(), "instr", []byte("content"), "")
		if errors.Is(err, ErrClaudeNotAuthenticated) {
			t.Fatalf("call %d: an unrelated failure %q was classified as a login failure", i+1, err)
		}
		if want := "LLM API request failed: claude CLI failed (error_during_execution): exit status 3: boom"; err == nil || err.Error() != want {
			t.Errorf("call %d: %v; want the unchanged %q", i+1, err, want)
		}
	}
	if n := spawns.Load(); n != 2 {
		t.Errorf("claude was spawned %d times, want 2: an unrelated failure must not stop later calls", n)
	}
}
