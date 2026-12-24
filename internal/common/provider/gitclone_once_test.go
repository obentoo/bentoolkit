//go:build unix

package provider

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// cloneScript stands in for "git clone": it creates .git first and the tree a
// moment later, as git does, so a lookup that does not wait finds a repository
// that is there and incomplete.
const cloneScript = `mkdir "$1" "$1/.git" && sleep 0.1 && mkdir -p "$1/app-misc/foo" &&
: > "$1/app-misc/foo/foo-1.0.ebuild" && : > "$1/.git/FETCH_HEAD"`

// countGit replaces "git clone" with script, run by sh with the clone's directory
// as $1, and returns the counter of git runs. Any other operation fails: no test
// here has a repository to update.
func countGit(t *testing.T, script string) *atomic.Int32 {
	t.Helper()
	var runs atomic.Int32
	swapExecCommand(t, func(ctx context.Context, _ string, arg ...string) *exec.Cmd {
		runs.Add(1)
		if gitOp(arg) != "clone" {
			return exec.CommandContext(ctx, "false")
		}
		return exec.CommandContext(ctx, "sh", "-c", script, "sh", arg[len(arg)-1])
	})
	return &runs
}

func newCloneProvider(t *testing.T) *GitCloneProvider {
	t.Helper()
	return &GitCloneProvider{
		LocalPath:      filepath.Join(t.TempDir(), "repo"),
		RepoURL:        "https://example.invalid/r.git",
		Branch:         "master",
		UpdateInterval: time.Hour,
	}
}

// compare looks its packages up in parallel, so the first run against a remote
// has many lookups finding no clone at the same moment. One of them clones, and
// all of them read the finished tree.
func TestParallelLookupsShareOneClone(t *testing.T) {
	runs := countGit(t, cloneScript)
	prov := newCloneProvider(t)

	const lookups = 20
	errs := make([]error, lookups)
	var wg sync.WaitGroup
	for i := range lookups {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 1 {
				_, errs[i] = prov.LocalPackagePath("app-misc", "foo")
				return
			}
			versions, err := prov.GetPackageVersions(t.Context(), "app-misc", "foo")
			if err == nil && (len(versions) != 1 || versions[0] != "1.0") {
				t.Errorf("lookup %d = %v, want [1.0]", i, versions)
			}
			errs[i] = err
		}()
	}
	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("lookup %d error = %v, want nil", i, err)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("git ran %d times for %d lookups, want 1", n, lookups)
	}
}

// A remote that refuses the clone refuses it for every package of the run.
func TestFailedCloneIsNotRepeated(t *testing.T) {
	runs := countGit(t, "echo 'fatal: repository not found' >&2; exit 128")
	prov := newCloneProvider(t)

	for range 5 {
		if _, err := prov.GetPackageVersions(t.Context(), "app-misc", "foo"); !errors.Is(err, ErrCloneFailed) {
			t.Errorf("GetPackageVersions error = %v, want one wrapping ErrCloneFailed", err)
		}
		if _, err := prov.LocalPackagePath("app-misc", "foo"); !errors.Is(err, ErrCloneFailed) {
			t.Errorf("LocalPackagePath error = %v, want one wrapping ErrCloneFailed", err)
		}
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("git ran %d times, want 1", n)
	}
}

// LocalPackagePath has no context. After a cancelled clone it must not start one
// of its own: nothing could stop that, and an interrupted command would stay up
// until the bound.
func TestCancelledCloneStartsNoOther(t *testing.T) {
	runs := countGit(t, "exec sleep 30")
	prov := newCloneProvider(t)

	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := prov.GetPackageVersions(ctx, "app-misc", "foo"); !errors.Is(err, context.Canceled) {
		t.Fatalf("GetPackageVersions error = %v, want one wrapping context.Canceled", err)
	}

	start := time.Now()
	if _, err := prov.LocalPackagePath("app-misc", "foo"); !errors.Is(err, context.Canceled) {
		t.Errorf("LocalPackagePath error = %v, want one wrapping context.Canceled", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Errorf("LocalPackagePath took %v after the cancel, want no wait", took)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("git ran %d times, want 1", n)
	}
}

// RemoveCache and ForceUpdate change what is on disk, so neither may leave
// lookups with the outcome of the run before it.
func TestCacheOperationsRenewTheOutcome(t *testing.T) {
	countGit(t, "exit 128")
	prov := newCloneProvider(t)
	if _, err := prov.GetPackageVersions(t.Context(), "app-misc", "foo"); err == nil {
		t.Fatal("GetPackageVersions = nil error, want the clone's failure")
	}

	runs := countGit(t, cloneScript)
	if err := prov.ForceUpdate(); err != nil {
		t.Fatalf("ForceUpdate: %v", err)
	}
	if _, err := prov.GetPackageVersions(t.Context(), "app-misc", "foo"); err != nil {
		t.Errorf("GetPackageVersions after ForceUpdate: %v", err)
	}
	if n := runs.Load(); n != 1 {
		t.Errorf("git ran %d times up to the lookup after ForceUpdate, want 1", n)
	}

	if err := prov.RemoveCache(); err != nil {
		t.Fatalf("RemoveCache: %v", err)
	}
	if _, err := os.Stat(prov.LocalPath); !os.IsNotExist(err) {
		t.Fatalf("stat %s after RemoveCache: %v, want it gone", prov.LocalPath, err)
	}
	if _, err := prov.GetPackageVersions(t.Context(), "app-misc", "foo"); err != nil {
		t.Errorf("GetPackageVersions after RemoveCache: %v", err)
	}
	if n := runs.Load(); n != 2 {
		t.Errorf("git ran %d times, want 2: the lookup after RemoveCache clones again", n)
	}
}
