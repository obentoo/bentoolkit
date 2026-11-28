package overlay

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/config"
)

// runIndexGit runs git in dir and fails the test on any error.
func runIndexGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}

// GetStagedChanges reads the index: a version deleted with `git rm` and then
// unstaged with `git restore --staged` is not a change the commit records.
// The porcelain line of that file is " D", whose index column is blank; read
// with the worktree column, it became a staged deletion.
func TestGetStagedChangesIgnoresAnUnstagedDeletion(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"profiles", "metadata", "sys-apps/flatpak", "app-misc/kept"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write := func(rel string) {
		if err := os.WriteFile(filepath.Join(dir, rel), []byte("# x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	runIndexGit(t, dir, "init", "-q")
	runIndexGit(t, dir, "config", "user.name", "Test")
	runIndexGit(t, dir, "config", "user.email", "test@example.invalid")
	runIndexGit(t, dir, "config", "commit.gpgsign", "false")
	write("metadata/layout.conf")
	write("sys-apps/flatpak/flatpak-1.18.4.ebuild")
	runIndexGit(t, dir, "add", "--", ".")
	runIndexGit(t, dir, "commit", "-q", "-m", "init")

	runIndexGit(t, dir, "rm", "-q", "--", "sys-apps/flatpak/flatpak-1.18.4.ebuild")
	write("app-misc/kept/kept-1.0.ebuild")
	runIndexGit(t, dir, "add", "--", "app-misc/kept/kept-1.0.ebuild")
	runIndexGit(t, dir, "restore", "--staged", "--", "sys-apps/flatpak")

	cfg := &config.Config{Overlay: config.OverlayConfig{Path: dir}}
	changes, err := GetStagedChanges(context.Background(), cfg)
	if err != nil {
		t.Fatalf("GetStagedChanges: %v", err)
	}
	if got, want := GenerateMessage(changes), "add(app-misc/kept-1.0)"; got != want {
		t.Errorf("message from the staged changes = %q, want %q", got, want)
	}
}
