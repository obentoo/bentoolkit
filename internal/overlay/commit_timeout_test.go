//go:build linux

package overlay

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/config"
)

// overlay.commit_timeout reaches the commit, and when it fires the error names
// the key that raises it.
func TestCommitTimeoutNamesTheConfigKey(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"profiles", "metadata"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
	run("init", "-q")
	run("config", "user.name", "Test")
	run("config", "user.email", "test@example.invalid")
	run("config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(dir, "metadata", "layout.conf"), []byte("masters = gentoo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "--", "metadata/layout.conf")
	hook := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	cfg := &config.Config{Overlay: config.OverlayConfig{Path: dir, CommitTimeout: 1}}
	err := Commit(context.Background(), cfg, "m")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Commit = %v, want a timeout", err)
	}
	for _, want := range []string{"git commit timed out after 1s", "overlay.commit_timeout"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error = %q, want it to contain %q", err, want)
		}
	}
}

// A cancel is not the bound: the error carries no hint to raise it.
func TestCommitCancelDoesNotBlameTheTimeout(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"profiles", "metadata"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cfg := &config.Config{Overlay: config.OverlayConfig{Path: dir}}
	err := Commit(ctx, cfg, "m")
	if err == nil || strings.Contains(err.Error(), "overlay.commit_timeout") {
		t.Errorf("Commit under a cancelled context = %v, want an error without the timeout hint", err)
	}
}
