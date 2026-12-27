package autoupdate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

func TestReusedDistfiles(t *testing.T) {
	const podsOld = "DIST pods-2.4.0.gh.tar.gz 1218079 BLAKE2B 79e9 SHA512 51fa\nDIST adler2-2.0.1.crate 13366 BLAKE2B 3b28 SHA512 77aa\n"
	cases := []struct {
		name, published, ours, version, made string
		want                                 []string
	}{
		{name: "pods: the old commit under the new version", published: podsOld, version: "3.0.0",
			ours: "DIST pods-3.0.0.gh.tar.gz 1218079 BLAKE2B 79e9 SHA512 51fa\nDIST adler2-2.0.1.crate 13366 BLAKE2B 3b28 SHA512 77aa\n",
			want: []string{"pods-3.0.0.gh.tar.gz = pods-2.4.0.gh.tar.gz"}},
		{name: "a new crate is not the new release", published: podsOld, version: "3.0.0",
			ours: "DIST pods-3.0.0.gh.tar.gz 1218079 BLAKE2B 79e9 SHA512 51fa\nDIST anyhow-1.0.1.crate 9 BLAKE2B aa SHA512 bb\n",
			want: []string{"pods-3.0.0.gh.tar.gz = pods-2.4.0.gh.tar.gz"}},
		{name: "nor is the vendor tarball made from the old source", published: "DIST t-1.0.tar.gz 5 BLAKE2B a SHA512 b\n", version: "1.1", made: "t-1.1-vendor.tar.xz",
			ours: "DIST t-1.1.tar.gz 5 BLAKE2B a SHA512 b\nDIST t-1.1-vendor.tar.xz 7 BLAKE2B c SHA512 d\n",
			want: []string{"t-1.1.tar.gz = t-1.0.tar.gz"}},
		{name: "a version upstream writes with other separators", published: "DIST boost_1_89_0.tar.bz2 5 BLAKE2B a SHA512 b\n", version: "1.90.0-r1",
			ours: "DIST boost_1_90_0.tar.bz2 5 BLAKE2B a SHA512 b\n", want: []string{"boost_1_90_0.tar.bz2 = boost_1_89_0.tar.bz2"}},

		{name: "a new archive", published: podsOld, version: "3.0.0", ours: "DIST pods-3.0.0.gh.tar.gz 1300000 BLAKE2B 1111 SHA512 2222\n"},
		{name: "an auxiliary archive repeats, the main one does not", published: "DIST podofo-1.1.2.tar.gz 5 BLAKE2B a SHA512 b\nDIST podofo-1.1.2-test-resources.tar.gz 6 BLAKE2B c SHA512 d\n", version: "1.1.3",
			ours: "DIST podofo-1.1.3.tar.gz 7 BLAKE2B e SHA512 f\nDIST podofo-1.1.3-test-resources.tar.gz 6 BLAKE2B c SHA512 d\n"},
		{name: "the main archive is named by commit", published: "DIST t-abc.tar.gz 5 BLAKE2B a SHA512 b\nDIST t-1.0-LICENSE 6 BLAKE2B c SHA512 d\n", version: "1.1",
			ours: "DIST t-def.tar.gz 7 BLAKE2B e SHA512 f\nDIST t-1.1-LICENSE 6 BLAKE2B c SHA512 d\n"},
		{name: "the main archive keeps its name and changes", published: "DIST linux-x64.deb 5 BLAKE2B a SHA512 b\nDIST t-1.0-LICENSE 6 BLAKE2B c SHA512 d\n", version: "1.1",
			ours: "DIST linux-x64.deb 7 BLAKE2B e SHA512 f\nDIST t-1.1-LICENSE 6 BLAKE2B c SHA512 d\n"},
		{name: "a revision that names its archive by PVR", published: "DIST zed-1.7.0.tar.gz 5 BLAKE2B a SHA512 b\n", version: "1.7.0-r1",
			ours: "DIST zed-1.7.0-r1.tar.gz 5 BLAKE2B a SHA512 b\n"},
		{name: "a pinned file shared by every version", published: "DIST data-7.tar.gz 5 BLAKE2B a SHA512 b\n", version: "1.1",
			ours: "DIST data-7.tar.gz 5 BLAKE2B a SHA512 b\n"},
		{name: "the same size alone proves nothing", published: "DIST t-1.0.tar.gz 5 SHA256 a\n", version: "1.1", ours: "DIST t-1.1.tar.gz 5 BLAKE2B a SHA512 b\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := reusedDistfiles(parseManifestDists([]byte(tc.ours)), parseManifestDists([]byte(tc.published)), tc.version, tc.made)
			if len(got) != len(tc.want) || (len(got) > 0 && !reflect.DeepEqual(got, tc.want)) {
				t.Errorf("reusedDistfiles = %q, want %q", got, tc.want)
			}
		})
	}
}

// The manifest step of app-containers/pods-3.0.0 succeeded: the server sent
// what the ebuild's COMMIT names. Only the published Manifest shows it is the
// 2.4.0 archive. A record whose check resolves the commit is trusted, because
// upstream may tag the very snapshot the overlay already has.
func TestRunManifestWithFix_RefusesTheOldArchiveUnderANewName(t *testing.T) {
	const pkg = "app-containers/pods"
	cases := []struct {
		name   string
		record registry.PackageConfig
		refuse bool
	}{
		{"nothing moves the commit", registry.PackageConfig{}, true},
		{"the check resolved the commit", registry.PackageConfig{Track: "commit"}, false},
		{"the check resolved a build number", registry.PackageConfig{AuxVar: "BUILD_ID"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			overlay, repo := t.TempDir(), t.TempDir()
			pkgDir := filepath.Join(repo, pkg)
			for path, body := range map[string]string{
				filepath.Join(overlay, pkg, "Manifest"):    "DIST pods-2.4.0.gh.tar.gz 1218079 BLAKE2B 79e9 SHA512 51fa\n",
				filepath.Join(pkgDir, "pods-3.0.0.ebuild"): "EAPI=8\n",
			} {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			fx := &fakeFixer{summary: "should not run"}
			a, err := NewApplier(overlay, t.TempDir(),
				WithExecCommand(func(ctx context.Context, name string, _ ...string) *exec.Cmd {
					if name == "pkgdev" {
						if err := os.WriteFile(filepath.Join(pkgDir, "Manifest"), []byte("DIST pods-3.0.0.gh.tar.gz 1218079 BLAKE2B 79e9 SHA512 51fa\n"), 0o644); err != nil {
							t.Errorf("fake pkgdev: %v", err)
						}
					}
					return exec.CommandContext(ctx, "true")
				}),
				WithApplierFixer(fx),
				WithApplierPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{pkg: tc.record}}),
				WithApplierDistdir(t.TempDir(), ""),
			)
			if err != nil {
				t.Fatalf("NewApplier: %v", err)
			}
			cand := candidatePaths{staged: true, repoRoot: repo, pkgDir: pkgDir, ebuildPath: filepath.Join(pkgDir, "pods-3.0.0.ebuild")}

			distdir, err := a.runManifestWithFix(t.Context(), cand, pkg, "3.0.0", &ApplyResult{})
			t.Cleanup(func() { removeStagedDistdir(nil, distdir) })

			if errors.Is(err, ErrDistfileReused) != tc.refuse || (!tc.refuse && err != nil) {
				t.Fatalf("error = %v, want refused=%v", err, tc.refuse)
			}
			if tc.refuse && !strings.Contains(err.Error(), "pods-3.0.0.gh.tar.gz = pods-2.4.0.gh.tar.gz") {
				t.Errorf("the refusal does not name both files: %v", err)
			}
			if fx.called != 0 {
				t.Errorf("the LLM fixer ran %d time(s)", fx.called)
			}
		})
	}
}
