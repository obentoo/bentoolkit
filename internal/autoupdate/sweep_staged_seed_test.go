package autoupdate

import (
	"os"
	"path/filepath"
	"testing"
)

// stagedSeedName is the new version's distfile the fixture's cache holds.
const stagedSeedName = "gst-plugins-good-1.29.2.tar.xz"

// runStagedSeed runs the staged manifest once and returns the private distdir,
// which the caller owns and the test removes.
func runStagedSeed(t *testing.T, env *stagedManifestEnv) string {
	t.Helper()
	got, err := env.sweeper.runStagedManifestIn(t.Context(), "", env.stagedPkg, "media-plugins/gst-plugins-qt6", "1.29.2")
	t.Cleanup(func() { _ = os.RemoveAll(got) })
	if err != nil {
		t.Fatalf("runStagedManifestIn: %v", err)
	}
	return got
}

// TestStagedManifestForcedSeedsRegularFiles: a forced run (an adopted --repair
// tree) must find the cached distfile as a regular file of the right size.
// pkgcore keeps the Manifest's size under --force and snakeoil measures it with
// lstat, so a symlink reads as the length of its target path and pkgdev fails
// with "failed fetching file" (dev-util/breakpad and sys-firmware/edk2,
// 2026-11-28). The cache itself must be left as it was.
func TestStagedManifestForcedSeedsRegularFiles(t *testing.T) {
	env := stagedManifestFixture(t, false)
	env.sweeper.forceManifest = true
	cacheBefore := hashDistdirTree(t, env.cacheDir)

	distdir := runStagedSeed(t, env)

	seeded := filepath.Join(distdir, stagedSeedName)
	info, err := os.Lstat(seeded)
	if err != nil {
		t.Fatalf("the cached distfile was not seeded into %s: %v", distdir, err)
	}
	if !info.Mode().IsRegular() {
		t.Fatalf("%s is %v, want a regular file: under --force pkgcore lstat()s it", seeded, info.Mode().Type())
	}
	want, err := os.ReadFile(filepath.Join(env.cacheDir, stagedSeedName))
	if err != nil {
		t.Fatalf("reading the cache entry: %v", err)
	}
	if info.Size() != int64(len(want)) {
		t.Errorf("seeded size = %d, want the cache entry's %d", info.Size(), len(want))
	}
	got, err := os.ReadFile(seeded)
	if err != nil {
		t.Fatalf("reading the seeded file: %v", err)
	}
	if string(got) != string(want) {
		t.Errorf("seeded bytes = %q, want the cache entry's %q (the cache outranks the host distdir)", got, want)
	}
	if after := hashDistdirTree(t, env.cacheDir); after != cacheBefore {
		t.Error("the distfiles cache changed during a forced staged manifest")
	}
}

// TestStagedManifestOrdinarySeedsSymlinks pins the other half of the decision:
// an ordinary run keeps the zero-cost symlink, which pkgcore only ever follows.
func TestStagedManifestOrdinarySeedsSymlinks(t *testing.T) {
	env := stagedManifestFixture(t, false)

	distdir := runStagedSeed(t, env)

	info, err := os.Lstat(filepath.Join(distdir, stagedSeedName))
	if err != nil {
		t.Fatalf("the cached distfile was not seeded into %s: %v", distdir, err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("seeded entry is %v, want a symlink on the ordinary path", info.Mode().Type())
	}
}

// TestStagedManifestForcedSeedCopyFailureIsNotFatal: a cache entry that cannot
// be read is left for pkgdev to download, not turned into a failed run, and no
// partial file is left under its name.
func TestStagedManifestForcedSeedCopyFailureIsNotFatal(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-0000 file")
	}
	env := stagedManifestFixture(t, false)
	env.sweeper.forceManifest = true
	for _, dir := range []string{env.cacheDir, env.hostDistdir} {
		p := filepath.Join(dir, stagedSeedName)
		if err := os.Chmod(p, 0); err != nil {
			t.Fatalf("chmod %s: %v", p, err)
		}
		t.Cleanup(func() { _ = os.Chmod(p, 0o600) })
	}

	distdir := runStagedSeed(t, env)

	if _, err := os.Lstat(filepath.Join(distdir, stagedSeedName)); !os.IsNotExist(err) {
		t.Errorf("an unreadable cache entry left %s in the distdir (lstat err %v)", stagedSeedName, err)
	}
	entries, err := os.ReadDir(distdir)
	if err != nil {
		t.Fatalf("reading %s: %v", distdir, err)
	}
	for _, e := range entries {
		t.Errorf("unexpected entry %q left in the distdir", e.Name())
	}
}
