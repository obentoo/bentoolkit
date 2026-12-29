package autoupdate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

func TestVersionedFileName(t *testing.T) {
	for _, tc := range []struct{ base, want string }{
		{"netdata-2.13.0-system-libs.patch", "netdata-2.13.2-system-libs.patch"},
		{"netdata-2.13.0.patch", "netdata-2.13.2.patch"},
		{"netdata-2.13.0_rc1-r2-x.patch", "netdata-2.13.2-x.patch"},
		{"netdata-system-libs.patch", "netdata-system-libs-2.13.2.patch"},
		{"netdata-qt6.5-fix.patch", "netdata-qt6.5-fix-2.13.2.patch"},
		{"glibc-2.40.patch", "glibc-2.40-2.13.2.patch"},
		{"README.gentoo", "README-2.13.2.gentoo"},
		{"netdata.confd", "netdata-2.13.2.confd"},
		{"initd", "initd-2.13.2"},
	} {
		if got := versionedFileName(tc.base, "netdata", "2.13.2"); got != tc.want {
			t.Errorf("versionedFileName(%q) = %q, want %q", tc.base, got, tc.want)
		}
	}
}

func TestRenameInEbuild(t *testing.T) {
	const base = "netdata-2.13.0-x.patch"
	for _, tc := range []struct{ in, want string }{
		{`"${FILESDIR}"/${PN}-2.13.0-x.patch`, `"${FILESDIR}"/${PN}-2.13.2-x.patch`},
		{`"${FILESDIR}/netdata-2.13.0-x.patch"`, `"${FILESDIR}/netdata-2.13.2-x.patch"`},
		{`eapply "${FILESDIR}"/$PN-2.13.0-x.patch; true`, `eapply "${FILESDIR}"/$PN-2.13.2-x.patch; true`},
		{"a/netdata-2.13.0-x.patch netdata-2.13.0-x.patch", "a/netdata-2.13.2-x.patch netdata-2.13.2-x.patch"},
		{`"${FILESDIR}"/netdata-2.13.0-x.patch.d`, `"${FILESDIR}"/netdata-2.13.0-x.patch.d`},
		{`"${FILESDIR}"/my-netdata-2.13.0-x.patch`, `"${FILESDIR}"/my-netdata-2.13.0-x.patch`},
		{`"${FILESDIR}"/${MY_PN}-2.13.0-x.patch`, `"${FILESDIR}"/${MY_PN}-2.13.0-x.patch`},
	} {
		if got := string(renameInEbuild([]byte(tc.in), base, "netdata", "2.13.2")); got != tc.want {
			t.Errorf("renameInEbuild(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// editingFixer is a build fixer that edits the staged tree as an agent does.
type editingFixer struct {
	edit func(req fixer.BuildFixRequest) error
}

func (f editingFixer) FixBuild(_ context.Context, req fixer.BuildFixRequest) (fixer.BuildFixResult, error) {
	return fixer.BuildFixResult{Summary: "rebased the patch"}, f.edit(req)
}

const (
	sharedPatch    = "files/gst-plugins-qt6-1.28.0-fix.patch"
	separatedPatch = "files/gst-plugins-qt6-1.29.2-fix.patch"
)

// repairedSharedPatch runs a check of a bump whose fixer edits the patch the
// published ebuild uses too, and returns the published and staged package
// directories.
func repairedSharedPatch(t *testing.T) (h *buildFixHarness, published, staged string) {
	t.Helper()
	h = buildFixFixture(t, &buildFixSpy{},
		buildRun{output: preparedThenConfigureFails, err: errors.New("exit status 1")},
		buildRun{output: cleanCompile})
	h.applier.buildFixer = editingFixer{edit: func(req fixer.BuildFixRequest) error {
		return os.WriteFile(filepath.Join(filepath.Dir(req.EbuildPath), sharedPatch), []byte("rebased"), 0o644)
	}}
	published = filepath.Join(h.applier.overlayPath, "media-plugins", "gst-plugins-qt6")
	source := filepath.Join(published, "gst-plugins-qt6-1.28.6.ebuild")
	body, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	writePackageFiles(t, published, map[string]string{
		"gst-plugins-qt6-1.28.6.ebuild": string(body) + "\nPATCHES=( \"${FILESDIR}\"/${PN}-1.28.0-fix.patch )\n",
		sharedPatch:                     "original",
	})

	h.applier.Validate(t.Context(), h.pkg, validate.DepthNone)

	root, err := validate.StagedTreePath(h.applier.StagingRoot(), h.pkg, "1.29.2")
	if err != nil {
		t.Fatal(err)
	}
	return h, published, filepath.Join(root, "media-plugins", "gst-plugins-qt6")
}

// TestBuildFix_ASharedPatchGetsItsOwnName: netdata 2.13.2 (2026-12-29). The
// repair is proved under a new name, the reviewed apply publishes that file, and
// the older ebuild keeps the patch it was made with.
func TestBuildFix_ASharedPatchGetsItsOwnName(t *testing.T) {
	h, published, staged := repairedSharedPatch(t)
	assertFile(t, filepath.Join(staged, sharedPatch), "original")
	assertFile(t, filepath.Join(staged, separatedPatch), "rebased")

	h.applier.validateUnproven = false
	h.applier.repairsReviewed = true
	result, err := h.applier.Apply(t.Context(), h.pkg)
	if err != nil || !result.Success {
		t.Fatalf("Apply: success=%v err=%v unproven=%q", result.Success, err, result.UnprovenReason)
	}

	assertFile(t, filepath.Join(published, sharedPatch), "original")
	assertFile(t, filepath.Join(published, separatedPatch), "rebased")
	body, err := os.ReadFile(filepath.Join(published, "gst-plugins-qt6-1.29.2.ebuild"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "${PN}-1.29.2-fix.patch") {
		t.Errorf("the published ebuild does not name the new patch:\n%s", body)
	}
	if !strings.Contains(result.FixSummary, separatedPatch) {
		t.Errorf("the repair summary does not name the new file: %q", result.FixSummary)
	}
}

// TestApply_RefusesANewFileEditedAfterTheProof: the promotion publishes a new
// file only with the bytes the gates read, and leaves nothing behind.
func TestApply_RefusesANewFileEditedAfterTheProof(t *testing.T) {
	h, published, staged := repairedSharedPatch(t)
	writePackageFiles(t, staged, map[string]string{separatedPatch: "edited later"})

	h.applier.validateUnproven = false
	h.applier.repairsReviewed = true
	result, err := h.applier.Apply(t.Context(), h.pkg)

	if !errors.Is(err, ErrPackageFilesUnpublished) || result.Success {
		t.Fatalf("Apply: success=%v err=%v, want a refusal", result.Success, err)
	}
	for _, rel := range []string{separatedPatch, "gst-plugins-qt6-1.29.2.ebuild"} {
		if _, err := os.Lstat(filepath.Join(published, rel)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("%s was left in the overlay (stat: %v)", rel, err)
		}
	}
}

// TestPromotionUndoRemovesWhatItAdded: files and the directories made for them.
func TestPromotionUndoRemovesWhatItAdded(t *testing.T) {
	staged, published := t.TempDir(), t.TempDir()
	const uses = `PATCHES=( "${FILESDIR}"/2 )`
	writePackageFiles(t, staged, map[string]string{"files/2/a.patch": "a", "files/2/b.patch": "b"})
	plan, err := packageFilesToPublish(staged, published, []byte(uses), "app-misc/foo", "2")
	if err != nil {
		t.Fatal(err)
	}
	p := &promotion{pkg: "app-misc/foo", version: "2"}
	if err := p.publishPackageFiles(plan, published, nil); err != nil {
		t.Fatal(err)
	}
	assertFile(t, filepath.Join(published, "files/2/b.patch"), "b")

	p.undo(errors.New("a later step failed"))

	left, err := os.ReadDir(published)
	if err != nil || len(left) != 0 {
		t.Errorf("undo left %v (err %v)", left, err)
	}
}

// TestBuildFix_ManifestFollowsTheRepairedEbuild: a repair that changes the
// ebuild gets a new Manifest before the gates run again, and one that does not
// costs no second manifest run.
func TestBuildFix_ManifestFollowsTheRepairedEbuild(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit string
		want int
	}{
		{name: "the ebuild changed", edit: "\nSQLITE_VER=\"3540100\"\n", want: 2},
		{name: "only a patch changed", want: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := buildFixFixture(t, &buildFixSpy{},
				buildRun{output: preparedThenConfigureFails, err: errors.New("exit status 1")},
				buildRun{output: cleanCompile})
			h.applier.buildFixer = editingFixer{edit: func(req fixer.BuildFixRequest) error {
				body, err := os.ReadFile(req.EbuildPath)
				if err != nil {
					return err
				}
				return os.WriteFile(req.EbuildPath, append(body, tc.edit...), 0o644)
			}}
			manifests := 0
			inner := h.applier.execCommand
			h.applier.execCommand = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
				if name == "pkgdev" || containsArg(arg, "pkgdev") {
					manifests++
				}
				return inner(ctx, name, arg...)
			}

			h.applier.Validate(t.Context(), h.pkg, validate.DepthNone)

			if h.runs != 2 {
				t.Fatalf("the gates ran %d times, want the failure and the re-run", h.runs)
			}
			if manifests != tc.want {
				t.Errorf("pkgdev manifest ran %d times, want %d", manifests, tc.want)
			}
		})
	}
}

func assertFile(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.ReadFile(path)
	if err != nil || string(got) != want {
		t.Errorf("%s holds %q (err %v), want %q", path, got, err, want)
	}
}
