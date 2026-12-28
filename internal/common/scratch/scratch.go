// Package scratch makes the throwaway directories a run downloads and unpacks
// into, and deletes the ones a dead run left behind.
//
// A run removes its own directories, but a crash of the machine, a SIGKILL or a
// second Ctrl+C ends it before it can: a host crash on 2026-12-27 left twelve
// directories of distfiles in /var/tmp. Each directory therefore carries a
// flock(2) held for as long as its process lives. The kernel drops it with the
// process, so a directory whose lock can be taken belongs to nobody.
package scratch

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// abandonedAfter is how long a directory must have been left alone before an
// unlocked one is deleted. It protects a directory another process has created
// and not locked yet, and one made by a release that took no lock. A variable
// so tests can shorten it.
var abandonedAfter = 24 * time.Hour

var (
	mu sync.Mutex
	// locks holds the open, flocked handle of every directory this process made.
	locks = make(map[string]*os.File)
	// swept records the root and prefix pairs already swept by this process.
	swept = make(map[string]bool)
)

// Make creates a private directory named prefix plus a random suffix under
// root ("" means os.TempDir()) and locks it until Remove or the end of the
// process. The first call for a root and prefix also deletes the directories a
// dead run left there. log may be nil.
//
// A directory that cannot be locked is still returned: the lock only decides
// whether a later run may delete it.
func Make(root, prefix string, log *slog.Logger) (string, error) {
	log = logging.OrDiscard(log)
	if root == "" {
		root = os.TempDir()
	}
	sweepOnce(root, prefix, log)

	dir, err := os.MkdirTemp(root, prefix)
	if err != nil {
		return "", err
	}
	handle, err := lock(dir)
	if err != nil {
		log.Debug("a scratch directory could not be locked", "path", dir, "err", err)
		return dir, nil
	}
	mu.Lock()
	locks[dir] = handle
	mu.Unlock()
	return dir, nil
}

// Remove deletes a directory Make returned and gives up its lock. The lock goes
// last, so no other run sees a half-deleted directory as abandoned.
func Remove(dir string) error {
	err := os.RemoveAll(dir)
	mu.Lock()
	handle := locks[dir]
	delete(locks, dir)
	mu.Unlock()
	if handle != nil {
		_ = handle.Close() // opened read-only; closing it only drops the lock
	}
	return err
}

// sweepOnce runs sweep the first time this process uses root with prefix.
func sweepOnce(root, prefix string, log *slog.Logger) {
	key := filepath.Join(root, prefix)
	mu.Lock()
	done := swept[key]
	swept[key] = true
	mu.Unlock()
	if !done {
		sweep(root, prefix, log)
	}
}

// sweep deletes every abandoned directory of root whose name starts with
// prefix. A failure is logged and costs only the disk space.
func sweep(root, prefix string, log *slog.Logger) {
	entries, err := os.ReadDir(root)
	if err != nil {
		log.Debug("the scratch root could not be listed", "path", root, "err", err)
		return
	}
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		dir := filepath.Join(root, e.Name())
		removed, err := removeAbandoned(dir)
		switch {
		case err != nil:
			log.Debug("a scratch directory of a dead run could not be deleted", "path", dir, "err", err)
		case removed:
			log.Info("deleted a scratch directory a dead run left behind", "path", dir)
		}
	}
}

// removeAbandoned deletes dir when this user owns it, it has not changed for
// abandonedAfter and no live process holds its lock.
func removeAbandoned(dir string) (bool, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		return false, err
	}
	owner, ok := info.Sys().(*syscall.Stat_t)
	if !ok || int(owner.Uid) != os.Getuid() || time.Since(info.ModTime()) < abandonedAfter {
		return false, nil
	}
	handle, err := lock(dir)
	if err != nil {
		return false, nil // a live run holds it, or it cannot be proven abandoned
	}
	defer func() { _ = handle.Close() }()
	if err := os.RemoveAll(dir); err != nil {
		return false, fmt.Errorf("deleting %s: %w", dir, err)
	}
	return true, nil
}

// lock opens dir, never through a symbolic link, and takes its flock without
// waiting. Closing the handle gives the lock up.
func lock(dir string) (*os.File, error) {
	handle, err := os.OpenFile(dir, os.O_RDONLY|syscall.O_DIRECTORY|syscall.O_NOFOLLOW, 0) //nolint:gosec // G304: dir is a directory this package made or found by its own prefix
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(handle.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = handle.Close()
		return nil, fmt.Errorf("locking %s: %w", dir, err)
	}
	return handle, nil
}
