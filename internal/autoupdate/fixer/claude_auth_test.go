package fixer

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
)

// authExpiredEnvelope is what claude printed on 2026-12-03 once its OAuth login
// had expired: exit 1, subtype "success", the cause only in result.
const authExpiredEnvelope = `{"type":"result","subtype":"success","is_error":true,"result":"Failed to authenticate: OAuth session expired and could not be refreshed"}`

func TestFormatFixerError_ALoginFailureIsNamedNotFramedAsAnExit(t *testing.T) {
	exitErr := exec.Command("false").Run()
	if exitErr == nil {
		t.Fatal("instrument: `false` exited zero")
	}
	env := llm.ClaudeCodeEnvelope{Subtype: "success", IsError: true,
		Result: "Failed to authenticate: OAuth session expired and could not be refreshed"}

	err := formatFixerError(nil, exitErr, env, nil, "", "")
	if !errors.Is(err, llm.ErrClaudeNotAuthenticated) || !errors.Is(err, llm.ErrLLMRequestFailed) {
		t.Fatalf("%v does not match ErrClaudeNotAuthenticated and ErrLLMRequestFailed", err)
	}
	msg := err.Error()
	for _, banned := range []string{"exit 1", "subtype=success", "\nresult:"} {
		if strings.Contains(msg, banned) {
			t.Errorf("%q still carries the misleading %q", msg, banned)
		}
	}
	for _, want := range []string{"claude is not authenticated", "OAuth session expired", "log in by running `claude`"} {
		if !strings.Contains(msg, want) {
			t.Errorf("%q does not say %q", msg, want)
		}
	}
}

func TestFormatFixerError_ACutShortRunIsNotALoginFailure(t *testing.T) {
	env := llm.ClaudeCodeEnvelope{IsError: true, Result: "Not logged in · Please run /login"}
	err := formatFixerError(context.DeadlineExceeded, errors.New("signal: killed"), env, nil, "", "")
	if errors.Is(err, llm.ErrClaudeNotAuthenticated) {
		t.Errorf("a run cut short by its deadline was reported as a login failure: %v", err)
	}
	if !strings.Contains(err.Error(), "claude fixer aborted") {
		t.Errorf("a run cut short lost its framing: %v", err)
	}
}

func TestFormatFixerError_AnUnrelatedFailureIsUnchanged(t *testing.T) {
	exitErr := exec.Command("false").Run()
	env := llm.ClaudeCodeEnvelope{Subtype: "error_max_turns", IsError: true, Result: "stopped mid-edit", Errors: []string{"ran out of turns"}}
	err := formatFixerError(nil, exitErr, env, nil, "", "")
	if errors.Is(err, llm.ErrClaudeNotAuthenticated) {
		t.Fatalf("an unrelated failure was classified as a login failure: %v", err)
	}
	want := "LLM API request failed: claude fixer failed: exit 1 (subtype=error_max_turns); errors: ran out of turns\nresult: stopped mid-edit"
	if err.Error() != want {
		t.Errorf("message = %q\nwant      %q", err.Error(), want)
	}
}

// TestFixers_StopSpawningAfterALoginFailure drives each error-returning fixer
// twice through a CLI that has no login: both calls name the login, and only
// the first one spawns.
func TestFixers_StopSpawningAfterALoginFailure(t *testing.T) {
	script := printEnvelopeScript(authExpiredEnvelope) + "; exit 1"
	cfg := llm.LLMConfig{Provider: "claude-code", Bare: "false"}

	seam, spy := agentSeam(script)
	mf := newTestFixer(t, cfg, WithFixerExecCommand(seam))
	seamR, spyR := agentSeam(script)
	rf, err := NewClaudeCodeRegistryFixer(cfg, WithRegistryFixerExecCommand(seamR))
	if err != nil {
		t.Fatalf("NewClaudeCodeRegistryFixer: %v", err)
	}
	seamB, spyB := agentSeam(script)
	bf, err := NewClaudeCodeBuildFixer(cfg, WithBuildFixerExecCommand(seamB))
	if err != nil {
		t.Fatalf("NewClaudeCodeBuildFixer: %v", err)
	}

	fixers := []struct {
		name string
		call func() error
		spy  *agentSpawn
	}{
		{"manifest fixer", func() error { _, err := mf.FixManifest(context.Background(), sampleFixRequest(t)); return err }, spy},
		{"registry fixer", func() error {
			_, err := rf.FixRegistry(context.Background(), sampleRegistryFixRequest(t))
			return err
		}, spyR},
		{"build fixer", func() error { _, err := bf.FixBuild(context.Background(), sampleBuildFixRequest(t)); return err }, spyB},
	}
	for _, f := range fixers {
		for i := range 2 {
			if err := f.call(); !errors.Is(err, llm.ErrClaudeNotAuthenticated) {
				t.Errorf("%s call %d: %v; want ErrClaudeNotAuthenticated", f.name, i+1, err)
			}
		}
		if n := f.spy.spawns(); n != 1 {
			t.Errorf("%s: claude spawned %d times, want 1", f.name, n)
		}
	}
}
