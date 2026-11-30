package git

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
)

// Run returns git's standard output unchanged (NUL bytes included, which the
// -z parsers depend on) and wraps a failure with the command and directory.
func TestGitRunnerRunReturnsStdoutAndWrapsFailure(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	dir := t.TempDir()
	s056Git(t, dir, "init", "-q")
	r := NewGitRunner(dir)

	out, err := r.Run(context.Background(), "rev-parse", "--is-inside-work-tree")
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if string(out) != "true\n" {
		t.Errorf("Run stdout = %q, want %q", out, "true\n")
	}

	_, err = r.Run(context.Background(), "rev-parse", "--verify", "no-such-ref")
	if err == nil {
		t.Fatal("Run of a failing command returned no error")
	}
	if !errors.Is(err, ErrGitCommand) || !strings.Contains(err.Error(), "git rev-parse in "+dir) {
		t.Errorf("Run error = %v, want it to wrap ErrGitCommand and name the command and directory", err)
	}
}
