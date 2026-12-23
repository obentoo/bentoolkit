package autoupdate

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// orphanOverlay lays out test-cat/foo at 1.0 and 2.0, with a files/ directory in
// which every file is there for a different reason. keptBody is added to 2.0.
func orphanOverlay(t *testing.T, keptBody string) (string, map[string]registry.PackageConfig) {
	t.Helper()
	overlay := filepath.Join(t.TempDir(), "overlay")
	const pkg, head = "test-cat/foo", "EAPI=8\nSLOT=\"0\"\n"
	createTestEbuildFileWithContent(t, overlay, pkg, "1.0", head+
		"PATCHES=(\n\t\"${FILESDIR}/${P}-fix.patch\"\n\t\"${FILESDIR}\"/${PN}-shared.patch\n)\n"+
		"src_prepare() {\n\teapply \"${FILESDIR}\"/${PV}\n\teapply \"${FILESDIR}\"/foo-$(ver_cut 1)-cut.patch\n}\n"+
		"src_install() {\n\tnewinitd \"${FILESDIR}\"/foo.initd foo\n\tdoins \"${FILESDIR}\"/50foo-gentoo.el\n\tnewdoc \"${FILESDIR}\"/README.gentoo README\n}\n")
	createTestEbuildFileWithContent(t, overlay, pkg, "2.0", head+
		"inherit elisp readme.gentoo-r1\nSITEFILE=\"50foo-gentoo.el\"\n"+
		"PATCHES=( \"${FILESDIR}\"/foo-shared.patch )\n"+
		"src_install() {\n\tnewinitd \"${FILESDIR}\"/${PN}.initd foo\n}\n"+keptBody)
	for _, name := range []string{
		"foo-1.0-fix.patch", "1.0/0001-a.patch", // only 1.0's
		"foo-shared.patch", "foo.initd", // 2.0's as well
		"50foo-gentoo.el", "README.gentoo", // read by 2.0's eclasses
		"foo-1-cut.patch",                 // 1.0's, under a name only bash can tell
		"foo-3.0-next.patch", "notes.txt", // nobody's: a maintainer's own
	} {
		path := filepath.Join(overlay, "test-cat", "foo", "files", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return overlay, map[string]registry.PackageConfig{pkg: regEntry("2.0", "")}
}

// The --clean of 2026-12-23 deleted ebuilds and left their patches; 27 such
// files had piled up in the overlay.
func TestSweepRemovesTheFilesOnlyARemovedEbuildUsed(t *testing.T) {
	want := []string{"files/1.0/0001-a.patch", "files/foo-1.0-fix.patch"}
	overlay, cfgs := orphanOverlay(t, "")
	batch, err := PlanOverlaySweep(nil, overlay, cfgs, "")
	if err != nil {
		t.Fatalf("PlanOverlaySweep: %v", err)
	}
	if len(batch.Dirs) != 1 || !slices.Equal(batch.Dirs[0].Files, want) {
		t.Fatalf("planned %+v, want the files %q", batch.Dirs, want)
	}
	files := filepath.Join(overlay, "test-cat", "foo", "files")
	if _, err := os.Stat(filepath.Join(files, "foo-1.0-fix.patch")); err != nil {
		t.Fatalf("planning deleted a file: %v", err)
	}

	var runs atomic.Int64
	report := ExecuteOverlaySweep(context.Background(), overlay, batch, WithSweepExecCommand(countingManifestSeam(&runs)))
	if got := report.Results[0]; got.Err != nil || !slices.Equal(got.RemovedFiles, want) {
		t.Fatalf("result = %+v, want the files %q removed", got, want)
	}
	for _, gone := range []string{"foo-1.0-fix.patch", "1.0"} {
		if _, err := os.Lstat(filepath.Join(files, gone)); !os.IsNotExist(err) {
			t.Errorf("files/%s is still there (%v)", gone, err)
		}
	}
	for _, kept := range []string{"foo-shared.patch", "foo.initd", "50foo-gentoo.el", "README.gentoo", "foo-1-cut.patch", "foo-3.0-next.patch", "notes.txt"} {
		if _, err := os.Lstat(filepath.Join(files, kept)); err != nil {
			t.Errorf("files/%s was removed: %v", kept, err)
		}
	}
}

// A reference no one but bash can follow may reach any file.
func TestSweepKeepsFilesARemainingEbuildMightReach(t *testing.T) {
	for _, body := range []string{
		"src_prepare() {\n\tlocal d=\"${FILESDIR}\"\n\teapply \"${d}\"/foo-1.0-fix.patch\n}\n",
		"src_prepare() {\n\teapply \"${FILESDIR}\"/*.patch \"${FILESDIR}\"/1.0\n}\n",
	} {
		overlay, cfgs := orphanOverlay(t, body)
		batch, err := PlanOverlaySweep(nil, overlay, cfgs, "")
		if err != nil {
			t.Fatalf("PlanOverlaySweep: %v", err)
		}
		if files := batch.Dirs[0].Files; len(files) != 0 {
			t.Errorf("planned to delete %q although 2.0 says\n%s", files, body)
		}
	}
}

func TestApplyClean_RemovesTheOldVersionsFiles(t *testing.T) {
	overlay, _ := orphanOverlay(t, "")
	pkg, config := "test-cat/foo", t.TempDir()
	pending, err := NewPendingList(config)
	if err != nil {
		t.Fatal(err)
	}
	pending.Add(PendingUpdate{Package: pkg, CurrentVersion: "2.0", NewVersion: "2.1", Status: StatusPending})
	applier, err := NewApplier(overlay, config,
		WithApplierPendingList(pending),
		WithExecCommand(mockExecCommandSuccess),
		WithApplierClean(true),
		WithApplierPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{pkg: regEntry("2.0", "")}}),
	)
	if err != nil {
		t.Fatal(err)
	}
	result, err := applier.Apply(t.Context(), pkg)
	if err != nil || !result.Success {
		t.Fatalf("Apply: %v, %+v", err, result)
	}
	if want := []string{"files/1.0/0001-a.patch", "files/foo-1.0-fix.patch"}; !slices.Equal(result.CleanRemovedFiles, want) {
		t.Errorf("CleanRemovedFiles = %q, want %q", result.CleanRemovedFiles, want)
	}
}
