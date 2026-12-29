package autoupdate

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// writePackageFiles writes each body below dir, creating directories.
func writePackageFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, body := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestPackageFilesToPublish(t *testing.T) {
	const uses = `PATCHES=( "${FILESDIR}"/fix.patch )`
	for _, tc := range []struct {
		name              string
		staged, published map[string]string
		// want are the parts of the refusal; none means the bump may go out.
		want []string
		// publishes are the new files that go out with it.
		publishes []string
	}{
		{name: "the same bytes",
			staged:    map[string]string{"files/fix.patch": "a"},
			published: map[string]string{"files/fix.patch": "a"}},
		{name: "a rebased patch no published ebuild uses",
			staged:    map[string]string{"files/fix.patch": "rebased"},
			published: map[string]string{"files/fix.patch": "a", "foo-1.ebuild": "EAPI=8"},
			want:      []string{"files/fix.patch differs", "cp "}},
		{name: "a rebased patch the published ebuild uses too",
			staged:    map[string]string{"files/fix.patch": "rebased"},
			published: map[string]string{"files/fix.patch": "a", "foo-1.ebuild": uses},
			want:      []string{"files/fix.patch: foo-1.ebuild", "do not overwrite", "new name"}},
		{name: "a shared patch and a new one",
			staged:    map[string]string{"files/fix.patch": "rebased", "files/fix.patch.d/new.patch": "n"},
			published: map[string]string{"files/fix.patch": "a", "foo-1.ebuild": uses},
			want:      []string{"files/fix.patch: foo-1.ebuild", "do not overwrite"}},
		{name: "a patch only the staged tree has",
			staged:    map[string]string{"files/fix.patch": "new"},
			published: map[string]string{"foo-1.ebuild": "EAPI=8"},
			publishes: []string{"files/fix.patch"}},
		{name: "a file the candidate does not use",
			staged:    map[string]string{"files/fix.patch": "a", "files/other.patch": "x", "metadata.xml": "old"},
			published: map[string]string{"files/fix.patch": "a", "files/later.patch": "y", "metadata.xml": "new"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			staged, published := t.TempDir(), t.TempDir()
			writePackageFiles(t, staged, tc.staged)
			writePackageFiles(t, published, tc.published)

			plan, err := packageFilesToPublish(staged, published, []byte(uses), "app-misc/foo", "2")

			if len(tc.want) == 0 {
				if err != nil {
					t.Fatalf("refused: %v", err)
				}
				var got []string
				for _, c := range plan {
					got = append(got, c.Rel)
				}
				if !slices.Equal(got, tc.publishes) {
					t.Fatalf("publishes %v, want %v", got, tc.publishes)
				}
				return
			}
			if !errors.Is(err, ErrPackageFilesUnpublished) {
				t.Fatalf("err = %v, want ErrPackageFilesUnpublished", err)
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Errorf("the refusal does not say %q: %v", part, err)
				}
			}
			if tc.want[0] != "files/fix.patch differs" && strings.Contains(err.Error(), "cp ") {
				t.Errorf("the refusal tells the operator to overwrite a shared file: %v", err)
			}
		})
	}
}

// TestApply_LeavesTheOverlayAloneWhenTheProofUsesAnotherPatch: the whole
// apply, on a proven tree whose patch was changed after staging.
func TestApply_LeavesTheOverlayAloneWhenTheProofUsesAnotherPatch(t *testing.T) {
	builds := 0
	a, pkg := scriptedBuildApplier(t, buildRun{output: cleanCompile}, &builds)
	a.validateUnproven = false
	pkgDir := filepath.Join(a.overlayPath, "media-plugins", "gst-plugins-qt6")
	source := filepath.Join(pkgDir, "gst-plugins-qt6-1.28.6.ebuild")
	body, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	writePackageFiles(t, pkgDir, map[string]string{
		"gst-plugins-qt6-1.28.6.ebuild": string(body) + "\nPATCHES=( \"${FILESDIR}\"/fix.patch )\n",
		"files/fix.patch":               "published",
	})
	a.Validate(t.Context(), pkg, validate.DepthCompile)
	staged, err := validate.StagedTreePath(a.StagingRoot(), pkg, "1.29.2")
	if err != nil {
		t.Fatal(err)
	}
	writePackageFiles(t, filepath.Join(staged, "media-plugins", "gst-plugins-qt6"), map[string]string{"files/fix.patch": "rebased"})

	result, err := a.Apply(t.Context(), pkg)

	if !errors.Is(err, ErrPackageFilesUnpublished) || result.Success {
		t.Fatalf("Apply: success=%v err=%v, want a refusal over files/fix.patch", result.Success, err)
	}
	if _, err := os.Stat(filepath.Join(pkgDir, "gst-plugins-qt6-1.29.2.ebuild")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the ebuild was published beside a patch no gate read (stat: %v)", err)
	}
}
