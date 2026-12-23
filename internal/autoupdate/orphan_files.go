package autoupdate

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// orphanedFiles lists, sorted, the "files/<name>" paths of pkgDir that only the
// ebuilds of the removed versions use, for a sweep to delete with them.
//
// The two sides are read with opposite bias. A file is a removed ebuild's only
// when that ebuild names it, or a directory above it, in full
// (ebuild.FilesRefs); any doubt about a remaining ebuild keeps it (stillUsed).
// A file nobody names is a maintainer's own and is never listed.
func orphanedFiles(pkgDir, pkgName string, removed []string) ([]string, error) {
	if len(removed) == 0 {
		return nil, nil
	}
	var named []string
	gone := make(map[string]bool, len(removed))
	for _, version := range removed {
		name := pkgName + "-" + version + ".ebuild"
		gone[name] = true
		body, err := os.ReadFile(filepath.Join(pkgDir, name)) //nolint:gosec // G304: an ebuild the sweep listed in this directory
		if err != nil {
			return nil, fmt.Errorf("reading which files %s uses: %w", name, err)
		}
		named = append(named, ebuild.FilesRefs(body, pkgName, version)...)
	}
	if len(named) == 0 {
		return nil, nil
	}

	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil, fmt.Errorf("listing the ebuilds that stay in %s: %w", pkgDir, err)
	}
	var staying []func(rel string) bool
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".ebuild") || gone[entry.Name()] {
			continue
		}
		body, err := os.ReadFile(filepath.Join(pkgDir, entry.Name())) //nolint:gosec // G304: an ebuild just listed in this directory
		if err != nil {
			return nil, fmt.Errorf("reading which files %s uses: %w", entry.Name(), err)
		}
		staying = append(staying, stillUsed(body))
	}

	var orphans []string
	err = filepath.WalkDir(filepath.Join(pkgDir, "files"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(pkgDir, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		mine := slices.ContainsFunc(named, func(ref string) bool {
			return rel == "files/"+ref || strings.HasPrefix(rel, "files/"+ref+"/")
		})
		if mine && !slices.ContainsFunc(staying, func(uses func(string) bool) bool { return uses(rel) }) {
			orphans = append(orphans, rel)
		}
		return nil
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("listing the files of %s: %w", pkgDir, err)
	}
	return orphans, nil
}

// stillUsed reports, for a path relative to the package directory, whether
// ebuild may need it: some ${FILESDIR} word could reach it (filesDirReach), its
// name appears anywhere (elisp.eclass installs what SITEFILE holds), or
// readme.gentoo-r1 finds it by itself.
func stillUsed(ebuild []byte) func(rel string) bool {
	reaches := filesDirReach(ebuild)
	readme := bytes.Contains(ebuild, []byte("readme.gentoo-r1"))
	return func(rel string) bool {
		base := filepath.Base(rel)
		return reaches(rel) || bytes.Contains(ebuild, []byte(base)) || readme && strings.HasPrefix(base, "README.gentoo")
	}
}

// removeOrphans deletes files, paths relative to pkgDir, and the directories
// that leaves empty up to files/ itself. It returns what went away.
func removeOrphans(pkgDir string, files []string) ([]string, error) {
	var removed []string
	for _, rel := range files {
		path := filepath.Join(pkgDir, rel)
		if err := os.Remove(path); err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return removed, err
		}
		removed = append(removed, rel)
		// os.Remove refuses a directory that still holds something.
		for dir := filepath.Dir(path); dir != pkgDir && os.Remove(dir) == nil; dir = filepath.Dir(dir) {
			continue
		}
	}
	return removed, nil
}
