package autoupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrPackageFilesUnpublished means the validated ebuild uses files the
// published package directory lacks or holds with other bytes.
var ErrPackageFilesUnpublished = errors.New("the validated ebuild uses package files that are not the published ones")

// refuseUnpublishedFiles refuses to promote a candidate that uses a file under
// files/ whose staged copy is not the published one.
//
// Promotion writes the ebuild and its Manifest and nothing else, so such an
// ebuild would reach users with files no gate read. The build fixer rebased a
// patch of app-forensics/aflplusplus 5.05c in the staged tree, every gate
// passed, and the ebuild was published beside the old patch, which does not
// apply (2026-12-27).
//
// A file the candidate cannot use is ignored: other ebuilds of the package may
// gain or lose one between the proof and the promotion.
func refuseUnpublishedFiles(stagedPkgDir, publishedPkgDir string, candidate []byte, pkg, version string) error {
	reaches := filesDirReach(candidate)
	diffs, err := packageFileDifferences(stagedPkgDir, publishedPkgDir, reaches)
	if err != nil {
		return fmt.Errorf("comparing the package files of %s-%s with the published ones: %w", pkg, version, err)
	}
	diffs = slices.DeleteFunc(diffs, func(rel string) bool { return !reaches(rel) })
	if len(diffs) == 0 {
		return nil
	}

	advice := "copy the change into the published package directory by hand (" + copyInstructions(stagedPkgDir, publishedPkgDir, diffs) + "), then apply again"
	shared, err := publishedUsers(publishedPkgDir, diffs)
	if err != nil {
		return fmt.Errorf("looking for the published ebuilds that use the changed files of %s-%s: %w", pkg, version, err)
	}
	if len(shared) > 0 {
		// Copying over it would hand this change to an ebuild it was not made for.
		advice = fmt.Sprintf("a published ebuild may use the current copy too (%s), so do not overwrite it: "+
			"publish the change under a new name and point the new ebuild at it", strings.Join(shared, "; "))
	}
	return fmt.Errorf("%w: not promoting %s-%s: %s from %s; %s",
		ErrPackageFilesUnpublished, pkg, version, describeDifferences(diffs), publishedPkgDir, advice)
}

// publishedUsers names, for each path of rels the published package directory
// holds, the published ebuilds that may use it: "files/x.patch: foo-1.ebuild".
func publishedUsers(publishedPkgDir string, rels []string) ([]string, error) {
	entries, err := os.ReadDir(publishedPkgDir)
	if err != nil {
		return nil, err
	}
	reach := make(map[string]func(string) bool)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ebuild") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(publishedPkgDir, e.Name())) //nolint:gosec // G304: an ebuild ReadDir listed in the published package directory
		if err != nil {
			return nil, err
		}
		reach[e.Name()] = filesDirReach(body)
	}

	var users []string
	for _, rel := range rels {
		if _, err := os.Lstat(filepath.Join(publishedPkgDir, filepath.FromSlash(rel))); err != nil {
			continue // a new file: nothing published uses it yet
		}
		var names []string
		for name, reaches := range reach {
			if reaches(rel) {
				names = append(names, name)
			}
		}
		if len(names) > 0 {
			slices.Sort(names)
			users = append(users, rel+": "+strings.Join(names, ", "))
		}
	}
	return users, nil
}
