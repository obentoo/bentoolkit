package validate

import (
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// buildFileNames and buildFileSuffixes are the files a configure phase
// evaluates: those of meson, cmake, autotools, gn, qmake, waf and perl. What
// only the compile phase reads (a hand-written Makefile, Cargo.toml, go.mod,
// setup.py) is not listed: configure passes over it, whatever it says.
var (
	buildFileNames = []string{
		"meson.build", "meson.options", "meson_options.txt",
		"CMakeLists.txt",
		"configure", "configure.ac", "configure.in", "Makefile.am", "Makefile.in",
		"wscript",
		"Makefile.PL", "Build.PL",
	}
	buildFileSuffixes = []string{".cmake", ".cmake.in", ".m4", ".gn", ".gni", ".pro", ".pri", ".prf"}
)

// BuildFilePatches names the patches under files/ that body, the ebuild of pn
// at pvr in pkgDir, refers to and that edit a build file.
//
// The patches gate proves that such a patch applies; configure is the first
// phase to read what the build file then says. media-plugins/gst-plugins-opencv
// 1.28.10 was published on 2026-12-12 with a patch that applied and a
// meson.build that stopped at `Unknown variable name "use_wayland"`.
//
// A patch that cannot be read is left out: the patches gate answers for it.
func BuildFilePatches(pkgDir string, body []byte, pn, pvr string) []string {
	var names []string
	for _, ref := range ebuild.FilesRefs(body, pn, pvr) {
		for _, file := range patchesAt(filepath.Join(pkgDir, "files", ref)) {
			diff, err := os.ReadFile(file) //nolint:gosec // G304: a patch of the package being bumped
			if name := filepath.Base(file); err == nil && editsBuildFile(string(diff)) && !slices.Contains(names, name) {
				names = append(names, name)
			}
		}
	}
	return names
}

// patchesAt lists what eapply takes from file: file itself, or the patches
// directly under it when it is a directory.
func patchesAt(file string) []string {
	files := []string{file}
	if entries, err := os.ReadDir(file); err == nil {
		files = files[:0]
		for _, entry := range entries {
			files = append(files, filepath.Join(file, entry.Name()))
		}
	}
	return slices.DeleteFunc(files, func(name string) bool {
		ext := filepath.Ext(name)
		return ext != ".patch" && ext != ".diff"
	})
}

// editsBuildFile reports whether a file header of diff names a build file, on
// either side: one that is added or removed is named on one side only.
func editsBuildFile(diff string) bool {
	before := ""
	for line := range strings.Lines(diff) {
		if name, ok := strings.CutPrefix(line, "--- "); ok {
			before = name
			continue
		}
		if after, ok := strings.CutPrefix(line, "+++ "); ok && before != "" && (isBuildFile(before) || isBuildFile(after)) {
			return true
		}
		before = ""
	}
	return false
}

// isBuildFile reads the name out of a diff's file header, which a tab and a
// timestamp may follow.
func isBuildFile(header string) bool {
	name, _, _ := strings.Cut(header, "\t")
	name = path.Base(strings.TrimSpace(name))
	return slices.Contains(buildFileNames, name) ||
		slices.ContainsFunc(buildFileSuffixes, func(suffix string) bool { return strings.HasSuffix(name, suffix) })
}
