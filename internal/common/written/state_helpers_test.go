package written_test

import (
	"context"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/written"
)

// A staged rename is one status record carrying two paths; both are dirty
// (the source no longer exists where it was), and an untracked file in a new
// directory is listed file by file.
func TestDirtyPathsListsBothSidesOfARenameAndNewDirectoryFiles(t *testing.T) {
	dir := snapOverlay(t)
	snapGit(t, dir, "mv", "scripts/validate.sh", "scripts/check.sh")
	snapWrite(t, dir, "newdir/sub/a.txt", "a\n")

	got, err := written.DirtyPaths(context.Background(), snapRepoGit{dir})
	if err != nil {
		t.Fatalf("DirtyPaths: %v", err)
	}
	slices.Sort(got)
	want := []string{"newdir/sub/a.txt", "scripts/check.sh", "scripts/validate.sh"}
	if !slices.Equal(got, want) {
		t.Errorf("DirtyPaths = %q, want %q", got, want)
	}
}

// A rename inside the scope enters both paths: the new one at its content,
// the old one as deleted.
func TestDiffEntersBothPathsOfARenameInScope(t *testing.T) {
	dir := snapOverlay(t)
	before := snapSnapshot(t, dir)
	snapGit(t, dir, "mv", "dev-util/foo/foo-1.0.ebuild", "dev-util/foo/foo-1.1.ebuild")

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	snapWant(t, got, "dev-util/foo/foo-1.1.ebuild", snapEbuild10H, false, false)
	snapWant(t, got, "dev-util/foo/foo-1.0.ebuild", "", true, false)
}

// Restrict keeps one package's part of a batch snapshot: the shared registry
// and its own files, never a neighbour's.
func TestRestrictKeepsOnlyThePackagesOwnPaths(t *testing.T) {
	dir := snapOverlay(t)
	scope := append(written.Scope(snapPkg), written.Scope("dev-util/foo-bar")...)
	before, err := written.Snapshot(context.Background(), snapRepoGit{dir}, scope)
	if err != nil {
		t.Fatal(err)
	}
	snapWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", snapEbuild11)
	snapWrite(t, dir, "dev-util/foo-bar/foo-bar-1.1.ebuild", snapEbuild11)
	snapWrite(t, dir, ".autoupdate/packages.toml", snapPkgs11)
	after, err := written.Snapshot(context.Background(), snapRepoGit{dir}, scope)
	if err != nil {
		t.Fatal(err)
	}

	got := snapFields(t, written.Diff(before.Restrict(snapPkg), after.Restrict(snapPkg), written.Record{Schema: 1}, snapPkg))
	if want := []string{".autoupdate/packages.toml", "dev-util/foo/foo-1.1.ebuild"}; !slices.Equal(snapPaths(got), want) {
		t.Errorf("Diff of foo's part = %q, want %q", snapPaths(got), want)
	}
}

// CurrentState hashes like a snapshot does, and reports a missing file as
// deleted.
func TestCurrentStateHashesOrReportsDeleted(t *testing.T) {
	dir := snapOverlay(t)
	sha, deleted, err := written.CurrentState(dir, "dev-util/foo/foo-1.0.ebuild")
	if err != nil || deleted || sha != snapEbuild10H {
		t.Errorf("CurrentState(existing) = %q, %v, %v; want %s, false, nil", sha, deleted, err, snapEbuild10H)
	}
	sha, deleted, err = written.CurrentState(dir, "dev-util/foo/missing.ebuild")
	if err != nil || !deleted || sha != "" {
		t.Errorf("CurrentState(missing) = %q, %v, %v; want \"\", true, nil", sha, deleted, err)
	}
}
