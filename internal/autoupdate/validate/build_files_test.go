package validate

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// A file header decides, on either side of the diff; the text of a hunk does
// not.
func TestEditsBuildFile(t *testing.T) {
	for name, tc := range map[string]struct {
		diff string
		want bool
	}{
		"meson, in a subdirectory":  {"--- a/ext/gtk/meson.build\n+++ b/ext/gtk/meson.build\n@@ -1 +1 @@\n-a\n+b\n", true},
		"meson options":             {"--- a/meson_options.txt\n+++ b/meson_options.txt\n", true},
		"cmake, after another file": {"--- a/src/x.c\n+++ b/src/x.c\n@@ -1 +1 @@\n-a\n+b\n--- a/CMakeLists.txt\n+++ b/CMakeLists.txt\n", true},
		"a cmake module, added":     {"--- /dev/null\n+++ b/cmake/FindFoo.cmake\n", true},
		"a build file, removed":     {"--- a/gst-libs/gst/wayland/meson.build\n+++ /dev/null\n", true},
		"timestamps":                {"--- configure.ac.orig\t2026-01-01 10:00:00 +0000\n+++ configure.ac\t2026-01-02 10:00:00 +0000\n", true},
		"automake":                  {"--- a/src/Makefile.am\n+++ b/src/Makefile.am\n", true},
		"autoconf macro":            {"--- a/m4/ssl.m4\n+++ b/m4/ssl.m4\n", true},
		"gn":                        {"--- a/chrome/BUILD.gn\n+++ b/chrome/BUILD.gn\n", true},
		"perl":                      {"--- a/Makefile.PL\n+++ b/Makefile.PL\n", true},

		"a source file":                      {"--- a/src/x.c\n+++ b/src/x.c\n", false},
		"a makefile only compile reads":      {"--- a/Makefile\n+++ b/Makefile\n", false},
		"cargo, which only compile reads":    {"--- a/Cargo.toml\n+++ b/Cargo.toml\n", false},
		"a name that only starts like one":   {"--- a/meson.build.md\n+++ b/meson.build.md\n", false},
		"a hunk line that looks like one":    {"--- a/README\n+++ b/README\n@@ -1,2 +1 @@\n--- meson.build\n text\n", false},
		"an added line that looks like one":  {"--- a/README\n+++ b/README\n@@ -1 +1,2 @@\n text\n+++ meson.build\n", false},
		"not a diff, though it names a file": {"See meson.build\n", false},
	} {
		t.Run(name, func(t *testing.T) {
			if got := editsBuildFile(tc.diff); got != tc.want {
				t.Errorf("editsBuildFile = %v, want %v for\n%s", got, tc.want, tc.diff)
			}
		})
	}
}

// The patches are the ones this version of the ebuild names, those of a
// directory included, and only the ones that edit a build file.
func TestBuildFilePatches(t *testing.T) {
	pkgDir := t.TempDir()
	const (
		build  = "--- a/meson.build\n+++ b/meson.build\n"
		source = "--- a/x.c\n+++ b/x.c\n"
	)
	for name, body := range map[string]string{
		"foo-1.2-wayland.patch": build,
		"foo-1.1-wayland.patch": build, // another version's
		"foo-gcc.patch":         source,
		"series/a.diff":         build,
		"series/b.patch":        source,
		"series/README":         build, // eapply takes *.patch and *.diff only
		"foo.conf":              build,
	} {
		path := filepath.Join(pkgDir, "files", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	const ebuild = `PATCHES=(
	"${FILESDIR}"/${P}-wayland.patch
	"${FILESDIR}"/${PN}-gcc.patch
	"${FILESDIR}"/${PN}-gone.patch
)
src_prepare() {
	use x && eapply "${FILESDIR}/${P}-wayland.patch"
	eapply "${FILESDIR}"/series
	default
}
src_install() { doins "${FILESDIR}"/foo.conf; }
`
	got := BuildFilePatches(pkgDir, []byte(ebuild), "foo", "1.2-r1")
	if want := []string{"foo-1.2-wayland.patch", "a.diff"}; !slices.Equal(got, want) {
		t.Errorf("BuildFilePatches = %v, want %v", got, want)
	}
	if got := BuildFilePatches(pkgDir, []byte(`PATCHES=( "${FILESDIR}"/${PN}-gcc.patch )`), "foo", "1.2"); got != nil {
		t.Errorf("BuildFilePatches = %v for a patch to a source file, want none", got)
	}
}
