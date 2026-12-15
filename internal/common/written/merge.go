package written

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/obentoo/bentoolkit/internal/common/fileutil"
)

// lockWait bounds how long Merge and Remove wait for another holder of the
// lock: an autoupdate run and a stager both hold it for milliseconds, so ten
// seconds only expires behind a hung process. lockPoll is the retry interval.
const (
	lockWait = 10 * time.Second
	lockPoll = 25 * time.Millisecond
)

// writeAtomic is the record's only write path: through a temporary file and a
// rename, so a reader never sees half a record.
func writeAtomic(file string, data []byte) error {
	if err := fileutil.WriteFileAtomic(file, data, 0o600); err != nil {
		return fmt.Errorf("writing autoupdate record %s: %w", file, err)
	}
	return nil
}

func sortEntries(entries []Entry) {
	slices.SortFunc(entries, func(x, y Entry) int { return strings.Compare(x.Path, y.Path) })
}

// Merge adds entries to the record in dir under the exclusive lock: the union
// by path, where a later entry for a path replaces the earlier one and
// DirtyBefore stays set once any run set it, unless the later entry found the
// path clean (CleanBefore): the earlier dirt is then gone from the tree. A record that Load refuses is left
// byte-identical and its error returned.
func Merge(dir string, entries []Entry) error {
	return withLock(dir, func() error {
		rec, err := Load(dir)
		if err != nil {
			return err
		}
		byPath := make(map[string]int, len(rec.Entries))
		for i, e := range rec.Entries {
			byPath[e.Path] = i
		}
		for _, e := range entries {
			if i, ok := byPath[e.Path]; ok {
				if !e.CleanBefore {
					e.DirtyBefore = e.DirtyBefore || rec.Entries[i].DirtyBefore
				}
				rec.Entries[i] = e
				continue
			}
			byPath[e.Path] = len(rec.Entries)
			rec.Entries = append(rec.Entries, e)
		}
		return writeRecord(dir, rec)
	})
}

// Remove deletes from the record in dir every entry staged lists (path to the
// hash that was staged, empty for a deletion), but only while the entry still
// holds that hash: an Apply that merged a newer write between the stager's Load
// and this call keeps its entry. The file is deleted when no entry remains.
func Remove(dir string, staged map[string]string) error {
	return withLock(dir, func() error {
		rec, err := Load(dir)
		if err != nil {
			return err
		}
		kept := rec.Entries[:0]
		for _, e := range rec.Entries {
			if sha, ok := staged[e.Path]; ok && sha == e.SHA256 {
				continue
			}
			kept = append(kept, e)
		}
		rec.Entries = kept
		return writeRecord(dir, rec)
	})
}

// withLock runs fn holding flock(LOCK_EX) on the lock file in dir, polling with
// LOCK_NB so the wait is bounded by lockWait.
func withLock(dir string, fn func() error) (err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("creating the autoupdate record directory %s: %w", dir, err)
	}
	name := filepath.Join(dir, lockFile)
	f, err := os.OpenFile(name, os.O_CREATE|os.O_RDWR, 0o600) //nolint:gosec // G304: name is the fixed lock file inside the checkout's own git directory
	if err != nil {
		return fmt.Errorf("opening the autoupdate record lock %s: %w", name, err)
	}
	defer func() {
		err = errors.Join(err, closeLock(f, name))
	}()
	deadline := time.Now().Add(lockWait)
	for {
		lerr := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB)
		if lerr == nil {
			break
		}
		if !errors.Is(lerr, unix.EWOULDBLOCK) && !errors.Is(lerr, unix.EINTR) {
			return fmt.Errorf("locking the autoupdate record lock %s: %w", name, lerr)
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("locking the autoupdate record lock %s: still held by another process after %s", name, lockWait)
		}
		time.Sleep(lockPoll)
	}
	return fn()
}

// closeLock releases the flock by closing the descriptor; the lock file itself
// stays, so every holder locks the same inode.
func closeLock(f *os.File, name string) error {
	if err := f.Close(); err != nil {
		return fmt.Errorf("releasing the autoupdate record lock %s: %w", name, err)
	}
	return nil
}
