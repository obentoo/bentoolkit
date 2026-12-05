package autoupdate

import (
	"context"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// A build fixer that could not log in never attempted a repair, so the
// package's reason must say the LLM was unavailable, not that a fix failed.
func TestBuildGatesReasonSaysTheFixerWasUnavailableWithoutALogin(t *testing.T) {
	tmp := t.TempDir()
	authErr := llm.NotAuthenticatedError("Failed to authenticate: OAuth session expired and could not be refreshed")
	spy := &buildFixSpy{err: authErr}
	a, err := NewApplier(filepath.Join(tmp, "overlay"), filepath.Join(tmp, "config"),
		WithExecCommand(func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "true")
		}),
		WithApplierDistdir(t.TempDir(), ""),
		WithApplierBuildFixer(spy),
		WithApplierReporter(&recordingReporter{}),
	)
	if err != nil {
		t.Fatal(err)
	}
	const pkg, version = "net-analyzer/wireshark", "4.6.2"
	staged := filepath.Join(tmp, "staged")
	cand := candidatePaths{
		staged:     true,
		repoRoot:   staged,
		pkgDir:     filepath.Join(staged, pkg),
		ebuildPath: filepath.Join(staged, pkg, "wireshark-4.6.2.ebuild"),
	}
	firstErr := errors.New("exit status 1")
	first := buildAttempt{transcript: preparedThenConfigureFails, err: firstErr}
	_, err = a.repairBuildGatesAndRerun(t.Context(), cand, pkg, version,
		validate.BuildRequest{Depth: validate.DepthConfigure}, validate.BuildDeps{}, first, &ApplyResult{})
	if err == nil {
		t.Fatal("fixture: the fixer was scripted to fail")
	}
	msg := err.Error()
	if !strings.Contains(msg, "the LLM build fixer was unavailable, so no repair was attempted") {
		t.Errorf("reason %q does not say the fixer was unavailable", msg)
	}
	if strings.Contains(msg, "build fix attempt failed") {
		t.Errorf("reason %q still claims a repair was attempted", msg)
	}
	if !errors.Is(err, firstErr) || !errors.Is(err, llm.ErrClaudeNotAuthenticated) {
		t.Errorf("reason %v lost the build failure or the login sentinel", err)
	}
}

func TestManifestFixReasonSaysTheFixerWasUnavailableWithoutALogin(t *testing.T) {
	prev := fixSandboxRoot
	root := t.TempDir()
	fixSandboxRoot = func(context.Context) string { return root }
	t.Cleanup(func() { fixSandboxRoot = prev })

	pkg := "dev-games/godot"
	applier, fixer, _ := newGateApplier(t, pkgdevFailsPrinting(s064ManifestOutput), gatePkg{pkg, "4.7_rc3", "4.7"})
	fixer.err = llm.NotAuthenticatedError("Not logged in · Please run /login")

	_, err := applier.Apply(t.Context(), pkg)
	if err == nil {
		t.Fatal("expected the apply to fail")
	}
	msg := err.Error()
	if !strings.Contains(msg, "the LLM fixer was unavailable, so no repair was attempted") || strings.Contains(msg, "LLM fix attempt failed") {
		t.Errorf("reason %q does not say the fixer was unavailable", msg)
	}
	if !errors.Is(err, ErrManifestFailed) {
		t.Errorf("reason %v lost the manifest failure as its cause", err)
	}
}
