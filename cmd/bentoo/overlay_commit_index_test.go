package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// gitOut runs git in dir and returns its trimmed stdout, failing the test on
// any error.
func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// writeOverlayFile writes content to rel under dir, creating its parents.
func writeOverlayFile(t *testing.T, dir, rel, content string) {
	t.Helper()
	path := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// overlayWithUnstagedDeletion reproduces the 2026-11-28 state: a flatpak
// version and its md5-cache entry were removed with `git rm`, then unstaged
// with `git restore --staged`, so the deletion lives only in the working tree;
// one new ebuild is staged. The index holds exactly that new ebuild.
func overlayWithUnstagedDeletion(t *testing.T) string {
	t.Helper()
	dir := setupTestHomeWithGitRepo(t)
	gitOut(t, dir, "config", "commit.gpgsign", "false")
	const (
		flatpak = "sys-apps/flatpak/flatpak-1.18.4.ebuild"
		cache   = "metadata/md5-cache/sys-apps/flatpak-1.18.4"
		kept    = "app-misc/kept/kept-1.0.ebuild"
	)
	// layout.conf keeps metadata/ tracked: without it `git rm` of the only
	// md5-cache entry would remove the directory the overlay check requires.
	writeOverlayFile(t, dir, "metadata/layout.conf", "masters = gentoo\n")
	writeOverlayFile(t, dir, flatpak, "# ebuild\n")
	writeOverlayFile(t, dir, cache, "EAPI=8\n")
	gitOut(t, dir, "add", "--", "metadata/layout.conf", flatpak, cache)
	gitOut(t, dir, "commit", "-q", "-m", "init")

	gitOut(t, dir, "rm", "-q", "--", flatpak, cache)
	writeOverlayFile(t, dir, kept, "# ebuild\n")
	gitOut(t, dir, "add", "--", kept)
	gitOut(t, dir, "restore", "--staged", "--", "sys-apps/flatpak", cache)

	if got := gitOut(t, dir, "diff", "--cached", "--name-only"); got != kept {
		t.Fatalf("fixture: git diff --cached --name-only = %q, want only %q", got, kept)
	}
	if got := gitOut(t, dir, "diff", "--name-status"); !strings.Contains(got, "D\t"+flatpak) {
		t.Fatalf("fixture: the flatpak deletion should stay in the working tree, got %q", got)
	}
	return dir
}

// setCommitFlags sets the commit command's flags for one test and restores
// them afterwards.
func setCommitFlags(t *testing.T, dryRun, yes bool) {
	t.Helper()
	origDryRun, origMsg, origYes := commitDryRun, commitMessage, commitYes
	commitDryRun, commitMessage, commitYes = dryRun, "", yes
	t.Cleanup(func() { commitDryRun, commitMessage, commitYes = origDryRun, origMsg, origYes })
}

// The dry-run message and its staged-files listing describe the index, not
// the working tree: an unstaged deletion appears in neither.
func TestCommitDryRunDescribesTheIndexOnly(t *testing.T) {
	overlayWithUnstagedDeletion(t)
	setCommitFlags(t, true, false)

	var err error
	out := captureStdout(t, func() { err = runCommit(commitCmd, nil) })
	if err != nil {
		t.Fatalf("runCommit --dry-run: %v\n%s", err, out)
	}
	if !strings.Contains(out, "add(app-misc/kept-1.0)") {
		t.Errorf("dry-run output lacks the staged addition:\n%s", out)
	}
	for _, unstaged := range []string{"del(", "flatpak", "md5-cache"} {
		if strings.Contains(out, unstaged) {
			t.Errorf("dry-run output names %q, which is only in the working tree:\n%s", unstaged, out)
		}
	}
	if !strings.Contains(out, "app-misc/kept/kept-1.0.ebuild") {
		t.Errorf("staged-files listing lacks the staged ebuild:\n%s", out)
	}
}

// The real commit records the index and its message says exactly that; the
// unstaged deletion is still pending in the working tree afterwards.
func TestCommitMessageMatchesWhatIsCommitted(t *testing.T) {
	dir := overlayWithUnstagedDeletion(t)
	setCommitFlags(t, false, true)

	var err error
	out := captureStdout(t, func() { err = runCommit(commitCmd, nil) })
	if err != nil {
		t.Fatalf("runCommit -y: %v\n%s", err, out)
	}
	if got := gitOut(t, dir, "log", "-1", "--format=%s"); got != "add(app-misc/kept-1.0)" {
		t.Errorf("commit subject = %q, want %q", got, "add(app-misc/kept-1.0)")
	}
	if got := gitOut(t, dir, "show", "--name-status", "--format=", "HEAD"); got != "A\tapp-misc/kept/kept-1.0.ebuild" {
		t.Errorf("commit content = %q, want only the kept ebuild", got)
	}
	if got := gitOut(t, dir, "status", "--porcelain"); !strings.Contains(got, " D sys-apps/flatpak/flatpak-1.18.4.ebuild") {
		t.Errorf("the unstaged deletion should still be pending, git status = %q", got)
	}
}
