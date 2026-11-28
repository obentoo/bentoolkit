//go:build linux

package git

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// hookRepo creates a git repository with one staged file and the given
// pre-commit hook body, and returns its path.
func hookRepo(t *testing.T, hook string) string {
	t.Helper()
	dir := t.TempDir()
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
	if err := os.WriteFile(filepath.Join(dir, "f.txt"), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", "--", "f.txt")
	hookPath := filepath.Join(dir, ".git", "hooks", "pre-commit")
	if err := os.WriteFile(hookPath, []byte("#!/bin/sh\n"+hook+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// running reports whether pid is a live process, not a zombie.
func running(pid int) bool {
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return false
	}
	if i := bytes.LastIndexByte(stat, ')'); i >= 0 && i+2 < len(stat) {
		return stat[i+2] != 'Z'
	}
	return true
}

// readPid waits for the hook's child to write its pid into path.
func readPid(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(path)
		if err == nil && bytes.HasSuffix(data, []byte("\n")) {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err != nil {
				t.Fatalf("pid file holds %q: %v", data, err)
			}
			return pid
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("the hook's child never wrote its pid")
	return 0
}

// assertStopped fails unless pid ends within a second.
func assertStopped(t *testing.T, pid int, what string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for running(pid) {
		if time.Now().After(deadline) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
			t.Errorf("%s (pid %d) still runs after Commit returned: it was orphaned", what, pid)
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// 2026-11-28: the overlay's pre-commit hook ran 75 s and the one-minute local
// bound killed the commit. The commit is bounded by its own timeout now, so a
// hook outlasting LocalTimeout completes.
func TestCommitOutlastsLocalTimeoutWhileItsHookRuns(t *testing.T) {
	saved := localTimeout
	localTimeout = 200 * time.Millisecond
	t.Cleanup(func() { localTimeout = saved })

	dir := hookRepo(t, "sleep 1")
	if err := NewGitRunner(dir).Commit(context.Background(), "m", "", ""); err != nil {
		t.Fatalf("Commit with a 1 s hook under a 200 ms local bound: %v", err)
	}
}

// When the commit bound does fire, the hook's children stop with git: the
// error names the bound, and neither a child that honours SIGTERM nor one that
// ignores it is left running.
func TestCommitTimeoutStopsTheHookTree(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, trap string
		max        time.Duration
	}{
		{"child honouring SIGTERM", "", 3 * time.Second},
		{"child ignoring SIGTERM", `trap "" TERM; `, 8 * time.Second},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			pidFile := filepath.Join(t.TempDir(), "child.pid")
			hook := "sh -c '" + tc.trap + "echo $$ > " + pidFile + "; exec sleep 60' &\nwait"
			dir := hookRepo(t, hook)

			const bound = 500 * time.Millisecond
			start := time.Now()
			err := NewGitRunner(dir, WithCommitTimeout(bound)).Commit(context.Background(), "m", "", "")
			took := time.Since(start)

			if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "git commit timed out after "+bound.String()) {
				t.Errorf("error = %v, want git commit timed out after %v", err, bound)
			}
			if took > tc.max {
				t.Errorf("Commit returned after %v, want within %v", took, tc.max)
			}
			assertStopped(t, readPid(t, pidFile), "the hook's child")
		})
	}
}

// The commit bound defaults to CommitTimeout, and a zero or negative value
// (an unset config key) keeps that default.
func TestCommitTimeoutDefaults(t *testing.T) {
	if got := CommitTimeout.String(); got != "30m0s" {
		t.Errorf("CommitTimeout prints %q, want 30m0s", got)
	}
	for _, d := range []time.Duration{0, -time.Second} {
		if got := NewGitRunner(".", WithCommitTimeout(d)).commitTimeout; got != CommitTimeout {
			t.Errorf("WithCommitTimeout(%v) gives %v, want the default %v", d, got, CommitTimeout)
		}
	}
	if got := NewGitRunner(".", WithCommitTimeout(2*time.Hour)).commitTimeout; got != 2*time.Hour {
		t.Errorf("WithCommitTimeout(2h) gives %v", got)
	}
}
