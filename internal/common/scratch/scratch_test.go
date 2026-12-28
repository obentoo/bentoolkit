package scratch

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

const prefix = "bentoo-test-"

// leave makes a directory with a file in it, last changed age ago.
func leave(t *testing.T, root, name string, age time.Duration) string {
	t.Helper()
	dir := filepath.Join(root, name)
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.tar.gz"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-age)
	if err := os.Chtimes(dir, then, then); err != nil {
		t.Fatal(err)
	}
	return dir
}

func exists(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	return err == nil
}

// TestMakeDeletesWhatADeadRunLeft: only an old, unlocked directory of the same
// prefix goes. A recent one may belong to a run that has not locked it yet.
func TestMakeDeletesWhatADeadRunLeft(t *testing.T) {
	root := t.TempDir()
	dead := leave(t, root, prefix+"1", 48*time.Hour)
	recent := leave(t, root, prefix+"2", time.Hour)
	other := leave(t, root, "someone-else", 48*time.Hour)
	target := leave(t, root, "target", 48*time.Hour)
	link := filepath.Join(root, prefix+"3")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	dir, err := Make(root, prefix, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = Remove(dir) })

	if exists(t, dead) {
		t.Errorf("%s survived; a dead run left it", dead)
	}
	for _, kept := range []string{recent, other, target, link, dir} {
		if !exists(t, kept) {
			t.Errorf("%s was deleted", kept)
		}
	}
}

// TestALiveRunKeepsItsDirectory: however old it looks, a directory whose
// process is alive is not deleted, and it is once that process is gone. The
// process is a real one: a lock held here would not prove the kernel drops it.
func TestALiveRunKeepsItsDirectory(t *testing.T) {
	flock, err := exec.LookPath("flock")
	if err != nil {
		t.Skip("no flock(1) on this machine")
	}
	root := t.TempDir()
	dir := leave(t, root, prefix+"live", 48*time.Hour)
	ready := filepath.Join(root, "ready")
	holder := exec.CommandContext(t.Context(), flock, "--no-fork", dir, "sh", "-c", `: > "$1"; exec sleep 60`, "sh", ready)
	if err := holder.Start(); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); !exists(t, ready); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the holder never took the lock")
		}
	}

	if removed, err := removeAbandoned(dir); removed || err != nil || !exists(t, dir) {
		t.Fatalf("a live run's directory: removed=%v err=%v, want it kept", removed, err)
	}
	if err := holder.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = holder.Wait() // killed on purpose
	if removed, err := removeAbandoned(dir); !removed || err != nil {
		t.Fatalf("a killed run's directory: removed=%v err=%v, want it deleted", removed, err)
	}
}

// TestMakeLocksUntilRemove: the directory of this very process is locked too,
// and Remove deletes it and forgets the lock.
func TestMakeLocksUntilRemove(t *testing.T) {
	root := t.TempDir()
	dir, err := Make(root, prefix, nil)
	if err != nil {
		t.Fatal(err)
	}
	then := time.Now().Add(-48 * time.Hour)
	if err := os.Chtimes(dir, then, then); err != nil {
		t.Fatal(err)
	}
	if removed, _ := removeAbandoned(dir); removed {
		t.Fatal("a directory in use was deleted")
	}
	if err := Remove(dir); err != nil {
		t.Fatal(err)
	}
	if exists(t, dir) || locks[dir] != nil {
		t.Errorf("after Remove: exists=%v lock=%v", exists(t, dir), locks[dir])
	}
}

func TestMakeReportsAnUnusableRoot(t *testing.T) {
	if _, err := Make(filepath.Join(t.TempDir(), "missing"), prefix, nil); err == nil {
		t.Fatal("a missing root made a directory")
	}
}
