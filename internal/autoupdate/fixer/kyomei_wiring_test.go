package fixer

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
)

// fakeKyomeiScript answers `deliver` with success, or with kyomei's needs-login
// contract (exit 3) when KYOMEI_FAKE_MODE=needs-login; every argv goes to
// $KYOMEI_FAKE_LOG, one line per call.
const fakeKyomeiScript = `#!/bin/sh
printf '%s\n' "$*" >> "$KYOMEI_FAKE_LOG"
if [ "$KYOMEI_FAKE_MODE" = needs-login ]; then
	printf '{"error":{"code":"needs-login","account":7}}'
	exit 3
fi
printf '{"schemaVersion":1,"delivered":{"account":1}}'
`

// installFakeKyomei puts the fake kyomei first on PATH and returns the log of
// its calls and the config dir the tests hand to the spawners.
func installFakeKyomei(t *testing.T, mode string) (logPath, configDir string) {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "kyomei"), []byte(fakeKyomeiScript), 0o755); err != nil {
		t.Fatalf("writing fake kyomei: %v", err)
	}
	logPath = filepath.Join(t.TempDir(), "kyomei.log")
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("KYOMEI_FAKE_LOG", logPath)
	t.Setenv("KYOMEI_FAKE_MODE", mode)
	return logPath, filepath.Join(t.TempDir(), "claude")
}

// kyomeiSpawner runs one spawner once under cfg and reports the error it
// returned, plus whether it reported a skip (the bump reviewer's way of failing).
type kyomeiSpawner struct {
	name     string
	envelope string
	run      func(t *testing.T, cfg llm.LLMConfig, seam func(context.Context, string, ...string) *exec.Cmd) (skipReason string, err error)
}

func kyomeiSpawners() []kyomeiSpawner {
	return []kyomeiSpawner{
		{"manifest fixer", okEnvelope, func(t *testing.T, cfg llm.LLMConfig, seam func(context.Context, string, ...string) *exec.Cmd) (string, error) {
			f := newTestFixer(t, cfg, WithFixerExecCommand(seam))
			_, err := f.FixManifest(context.Background(), sampleFixRequest(t))
			return "", err
		}},
		{"registry fixer", okEnvelope, func(t *testing.T, cfg llm.LLMConfig, seam func(context.Context, string, ...string) *exec.Cmd) (string, error) {
			f, err := NewClaudeCodeRegistryFixer(cfg, WithRegistryFixerExecCommand(seam))
			if err != nil {
				t.Fatalf("NewClaudeCodeRegistryFixer: %v", err)
			}
			_, err = f.FixRegistry(context.Background(), sampleRegistryFixRequest(t))
			return "", err
		}},
		{"build fixer", okEnvelope, func(t *testing.T, cfg llm.LLMConfig, seam func(context.Context, string, ...string) *exec.Cmd) (string, error) {
			f, err := NewClaudeCodeBuildFixer(cfg, WithBuildFixerExecCommand(seam))
			if err != nil {
				t.Fatalf("NewClaudeCodeBuildFixer: %v", err)
			}
			_, err = f.FixBuild(context.Background(), sampleBuildFixRequest(t))
			return "", err
		}},
		{"bump reviewer", reviewEnvelope, func(t *testing.T, cfg llm.LLMConfig, seam func(context.Context, string, ...string) *exec.Cmd) (string, error) {
			r, err := NewClaudeCodeBumpReviewer(cfg, WithBumpReviewerExecCommand(seam))
			if err != nil {
				t.Fatalf("NewClaudeCodeBumpReviewer: %v", err)
			}
			report, err := r.ReviewBump(context.Background(), sampleBumpReviewRequest())
			return report.SkipReason, err
		}},
	}
}

func TestKyomei_EverySpawnerStartsClaudeInTheDeliveredDir(t *testing.T) {
	for _, s := range kyomeiSpawners() {
		t.Run(s.name, func(t *testing.T) {
			setHostileParentEnv(t)
			stubLookPathFound(t)
			logPath, dir := installFakeKyomei(t, "")
			seam, spy := agentSeam(printEnvelopeScript(s.envelope))
			cfg := llm.LLMConfig{Provider: "claude-code", Kyomei: llm.KyomeiConfig{Enabled: true, Account: "work", ConfigDir: dir}}
			if skip, err := s.run(t, cfg, seam); err != nil || skip != "" {
				t.Fatalf("run: err=%v skip=%q", err, skip)
			}
			if got := envValuesOf(spy.last().Env, "CLAUDE_CONFIG_DIR"); len(got) != 1 || got[0] != dir {
				t.Fatalf("CLAUDE_CONFIG_DIR entries = %q, want exactly [%q]", got, dir)
			}
			calls, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatalf("kyomei was never run: %v", err)
			}
			if want := "deliver work --config-dir " + dir + " --json\n"; string(calls) != want {
				t.Fatalf("kyomei calls = %q, want %q", calls, want)
			}
			if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
				t.Fatalf("config dir not created 0700: %v %v", st, err)
			}
		})
	}
}

func TestKyomei_NeedsLoginStartsNoAgent(t *testing.T) {
	for _, s := range kyomeiSpawners() {
		t.Run(s.name, func(t *testing.T) {
			stubLookPathFound(t)
			_, dir := installFakeKyomei(t, "needs-login")
			seam, spy := agentSeam(printEnvelopeScript(s.envelope))
			cfg := llm.LLMConfig{Provider: "claude-code", Kyomei: llm.KyomeiConfig{Enabled: true, Account: "work", ConfigDir: dir}}
			skip, err := s.run(t, cfg, seam)
			switch {
			case skip != "":
				if !strings.Contains(skip, "kyomei add") {
					t.Fatalf("skip reason %q does not name `kyomei add`", skip)
				}
			case !errors.Is(err, llm.ErrClaudeNotAuthenticated):
				t.Fatalf("err = %v, want ErrClaudeNotAuthenticated", err)
			}
			if spy.spawns() != 0 {
				t.Fatalf("claude was spawned %d times on an account that needs a login", spy.spawns())
			}
		})
	}
}
