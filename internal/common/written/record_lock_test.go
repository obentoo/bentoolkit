package written_test

// Authored for story 106, sub-task 1.2 — R1.7, Q12.
//
// Merge writes through a temporary file and a rename, under an exclusive flock
// on <dir>/autoupdate-written.lock — a file of its own, since the record is
// replaced by rename and a lock on it would lock a file nobody opens again.
// Shares recE, recMerge and recLoad with record_test.go.
//
// Red on arrival: the package does not exist.

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"github.com/obentoo/bentoolkit/internal/common/written"
)

const recLockFile = "autoupdate-written.lock"

func recInode(t *testing.T, path string) uint64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		t.Skip("no inode numbers on this platform")
	}
	return st.Ino
}

// A rename gives the record a new inode on every write; rewriting in place
// keeps the old one, and a reader could see half a file. Nothing but the record
// and its lock file is left behind.
func TestMergeIsAtomicByRename(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, recFile)
	recMerge(t, dir, recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA1))
	first := recInode(t, path)
	recMerge(t, dir, recE(t, "dev-util/foo/Manifest", recPkg, recSHA2))
	if recInode(t, path) == first {
		t.Error("the second Merge rewrote the record in place (same inode), not through a temporary file and a rename")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != recFile && e.Name() != recLockFile {
			t.Errorf("Merge left %q in %s", e.Name(), dir)
		}
	}
	if got := recLoad(t, dir); len(got) != 2 {
		t.Errorf("record holds %q, want both entries", recKeys(got))
	}
}

// While another holder has the lock file, Merge waits; once it is released,
// Merge completes. A Merge that locks the record itself, or nothing, finishes
// at once and fails here.
func TestMergeWaitsForTheSeparateLockFile(t *testing.T) {
	dir := t.TempDir()
	lock, err := os.OpenFile(filepath.Join(dir, recLockFile), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX); err != nil {
		t.Fatalf("taking the lock: %v", err)
	}

	done := make(chan error, 1)
	go func() {
		done <- written.Merge(dir, []written.Entry{recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA1)})
	}()

	select {
	case err := <-done:
		t.Fatalf("Merge finished (err %v) while another holder had %s", err, recLockFile)
	case <-time.After(400 * time.Millisecond):
	}
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_UN); err != nil {
		t.Fatalf("releasing the lock: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Merge after the lock was released: %v", err)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Merge did not finish within 8 s of the lock being released")
	}
	if _, ok := recLoad(t, dir)["dev-util/foo/foo-1.1.ebuild"]; !ok {
		t.Error("the entry merged after the wait is missing")
	}
}

// Read-merge-write under the lock: concurrent Merges lose no entry.
func TestConcurrentMergesKeepEveryEntry(t *testing.T) {
	dir := t.TempDir()
	const n = 8
	var wg sync.WaitGroup
	errs := make(chan error, n)
	for i := range n {
		e := recE(t, fmt.Sprintf("dev-util/foo/files/p%d.patch", i), recPkg, recSHA1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs <- written.Merge(dir, []written.Entry{e})
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("concurrent Merge: %v", err)
		}
	}
	if got := recLoad(t, dir); len(got) != n {
		t.Errorf("after %d concurrent Merges the record holds %d entries: %q", n, len(got), recKeys(got))
	}
}
