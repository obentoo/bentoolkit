//go:build unix

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// compareCloneFixture is realignSetup with ::gentoo behind `provider: git`, and
// a `git` on PATH that records the operations it is asked for and refuses to
// clone.
func compareCloneFixture(t *testing.T, repository string) (gitLog string) {
	t.Helper()
	fx := realignSetup(t, true, true)
	realignFlags(t, false, true)

	configPath := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "bentoo", "config.yaml")
	cfg, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	local := "  gentoo:\n    provider: local\n    path: " + fx.gentooPath + "\n"
	if !strings.Contains(string(cfg), local) {
		t.Fatalf("config has no %q:\n%s", local, cfg)
	}
	if err := os.WriteFile(configPath, []byte(strings.Replace(string(cfg), local, repository, 1)), 0o600); err != nil {
		t.Fatal(err)
	}

	bin := t.TempDir()
	gitLog = filepath.Join(bin, "git.log")
	script := "#!/bin/sh\necho \"$1\" >> '" + gitLog + "'\necho 'fatal: repository not found' >&2\nexit 128\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	return gitLog
}

func compareCloneCount(t *testing.T, gitLog string) int {
	t.Helper()
	data, err := os.ReadFile(gitLog)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	return strings.Count(string(data), "clone\n")
}

func TestCompareCloneFailureIsOneError(t *testing.T) {
	gitLog := compareCloneFixture(t, "  gentoo:\n    provider: git\n    url: https://example.invalid/gentoo.git\n")

	stdout, code := realignRun(t, nil)
	if code != 1 {
		t.Errorf("exit code = %d, want 1: nothing was compared", code)
	}
	if strings.Contains(stdout, "Left Without an Answer") {
		t.Errorf("a report was printed over a repository that was never fetched:\n%s", stdout)
	}
	if n := compareCloneCount(t, gitLog); n != 1 {
		t.Errorf("git clone ran %d times, want 1", n)
	}
}

func TestCompareWithoutAURLRunsNoGit(t *testing.T) {
	gitLog := compareCloneFixture(t, "  gentoo:\n    provider: git\n")

	if _, code := realignRun(t, nil); code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if n := compareCloneCount(t, gitLog); n != 0 {
		t.Errorf("git clone ran %d times without a url, want 0", n)
	}
}
