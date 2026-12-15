package main

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

// The shared files written.Scope hard-codes are the cooldown block's own.
func TestRecordedSharedPathsMatchTheCooldownBlock(t *testing.T) {
	scope := packagesScope(nil)
	for _, p := range []string{cooldown.MaskRel, cooldown.UnmaskRel, ".autoupdate/packages.toml"} {
		if !slices.Contains(scope, p) {
			t.Errorf("packagesScope(nil) = %q, misses %q", scope, p)
		}
	}
}

// A session begun before the cooldown sweep records the block's files with the
// bump, instead of leaving them unstaged (2026-12-15).
func TestApplyAllRecordedInKeepsTheCooldownWritesMadeBeforeTheBatch(t *testing.T) {
	dir := awOverlay(t)
	awWrite(t, dir, "profiles/package.mask", "\n")
	awWrite(t, dir, ".autoupdate/cooldown.unmask", "\n")
	awGit(t, dir, "add", "-A")
	awGit(t, dir, "commit", "-q", "-m", "cooldown files")

	ctx, logs := awLogger()
	g := awRepoGit{dir}
	updates := []autoupdate.PendingUpdate{{Package: awPkg}}
	session, startErr := startRecord(ctx, g, batchScope(updates))
	if startErr != nil {
		t.Fatal(startErr)
	}
	// The cooldown sweep, before any apply.
	awWrite(t, dir, "profiles/package.mask", "# cooldown\n=dev-util/foo-1.1\n")
	awWrite(t, dir, ".autoupdate/cooldown.unmask", "=dev-util/foo-1.1\n")

	applier := &batchApplierStandIn{write: awBump(t, dir), results: []*autoupdate.ApplyResult{awPublished()}}
	applyAllRecordedIn(ctx, session, startErr, applier, g, updates, 1)

	want := []string{".autoupdate/cooldown.unmask", "dev-util/foo/Manifest", "dev-util/foo/foo-1.1.ebuild", "profiles/package.mask"}
	if got := awRecorded(t, dir); !slices.Equal(got, want) {
		t.Errorf("recorded paths = %q, want exactly %q", got, want)
	}
	if w := awWarnings(t, logs); len(w) != 0 {
		t.Errorf("logged WARN: %q", w)
	}
}

// recordOwners records a non-bump writer's changes (a standalone --clean): the
// removed ebuild and its md5-cache entry, and the regenerated Manifest.
func TestRecordOwnersRecordsASweep(t *testing.T) {
	dir := awOverlay(t)
	awWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", "EAPI=8\n# foo-1.1\n")
	awGit(t, dir, "add", "-A")
	awGit(t, dir, "commit", "-q", "-m", "foo 1.1")

	ctx, logs := awLogger()
	g := awRepoGit{dir}
	owners := []string{awPkg}
	session, startErr := startRecord(ctx, g, packagesScope(owners))
	for _, rel := range []string{"dev-util/foo/foo-1.0.ebuild", "metadata/md5-cache/dev-util/foo-1.0"} {
		if err := os.Remove(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
	}
	awWrite(t, dir, "dev-util/foo/Manifest", "\n")
	recordOwners(ctx, session, startErr, g, owners)

	want := []string{"dev-util/foo/Manifest", "dev-util/foo/foo-1.0.ebuild", "metadata/md5-cache/dev-util/foo-1.0"}
	if got := awRecorded(t, dir); !slices.Equal(got, want) {
		t.Errorf("recorded paths = %q, want exactly %q", got, want)
	}
	if w := awWarnings(t, logs); len(w) != 0 {
		t.Errorf("logged WARN: %q", w)
	}
	// No owner, nothing to do and nothing logged.
	recordOwners(ctx, session, startErr, g, nil)
}
