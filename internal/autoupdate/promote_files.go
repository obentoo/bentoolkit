package autoupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/fileutil"
	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// ErrPackageFilesUnpublished means the validated ebuild uses files the
// published package directory holds with other bytes, or that are not the ones
// the gates read.
var ErrPackageFilesUnpublished = errors.New("the validated ebuild uses package files that are not the published ones")

// packageFilesToPublish returns the files under files/ promotion publishes with
// the candidate: the ones it uses that only the staged tree has, as an LLM
// repair or the operator left them. No published ebuild can depend on a file
// that is not there, so adding one changes nothing for them.
//
// A candidate that uses a file whose staged copy differs from the published one
// is refused: overwriting it is the maintainer's decision. The build fixer
// rebased a patch of app-forensics/aflplusplus 5.05c in the staged tree, every
// gate passed, and the ebuild was published beside the old patch, which does not
// apply (2026-12-27).
//
// A file the candidate cannot use is ignored: other ebuilds of the package may
// gain or lose one between the proof and the promotion.
func packageFilesToPublish(stagedPkgDir, publishedPkgDir string, candidate []byte, pkg, version string) ([]StagedFileCopy, error) {
	reaches := filesDirReach(candidate)
	diffs, err := packageFileDifferences(stagedPkgDir, publishedPkgDir, reaches)
	if err != nil {
		return nil, fmt.Errorf("comparing the package files of %s-%s with the published ones: %w", pkg, version, err)
	}
	diffs = slices.DeleteFunc(diffs, func(rel string) bool { return !reaches(rel) })
	if len(diffs) == 0 {
		return nil, nil
	}

	shared, err := publishedUsers(publishedPkgDir, diffs)
	if err != nil {
		return nil, fmt.Errorf("looking for the published ebuilds that use the changed files of %s-%s: %w", pkg, version, err)
	}
	plan := planFileCopies(stagedPkgDir, publishedPkgDir, diffs, shared)
	if !slices.ContainsFunc(plan, func(c StagedFileCopy) bool { return !c.addsToOverlay() }) {
		return plan, nil
	}
	advice := "copy the change into the published package directory by hand (" +
		copyInstructions(plan) + "), then apply again"
	if len(shared) > 0 {
		// Copying over it would hand this change to an ebuild it was not made for.
		advice = fmt.Sprintf("a published ebuild may use the current copy too (%s), so do not overwrite it: "+
			"publish the change under a new name and point the new ebuild at it", describeUsers(shared))
	}
	return nil, fmt.Errorf("%w: not promoting %s-%s: %s from %s; %s",
		ErrPackageFilesUnpublished, pkg, version, describeDifferences(diffs), publishedPkgDir, advice)
}

// publishedUsers maps each path of rels the published package directory holds
// to the published ebuilds that may use it, sorted. A path none uses is absent.
func publishedUsers(publishedPkgDir string, rels []string) (map[string][]string, error) {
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

	users := make(map[string][]string)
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
			users[rel] = names
		}
	}
	return users, nil
}

// describeUsers words publishedUsers' answer: "files/x.patch: foo-1.ebuild".
func describeUsers(users map[string][]string) string {
	parts := make([]string, 0, len(users))
	for _, rel := range slices.Sorted(maps.Keys(users)) {
		parts = append(parts, rel+": "+strings.Join(users[rel], ", "))
	}
	return strings.Join(parts, "; ")
}

// addsToOverlay reports whether c only adds a name the published package
// directory does not have.
func (c StagedFileCopy) addsToOverlay() bool {
	if c.Action != CopyFile && c.Action != MakeDir {
		return false
	}
	_, err := os.Lstat(c.Dst)
	return errors.Is(err, fs.ErrNotExist)
}

// newPackageFiles digests the files promotion would publish beside the
// candidate in the staged tree at root, for the proof to name what the gates
// read. Nil when there is none, or when the candidate would be refused.
func (a *Applier) newPackageFiles(root, pkg, version string) map[string]string {
	cand, err := stagedCandidate(root, pkg, version)
	if err != nil {
		return nil
	}
	published, err := publishedCandidate(a.overlayPath, pkg, version)
	if err != nil {
		return nil
	}
	body, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return nil
	}
	plan, err := packageFilesToPublish(cand.pkgDir, published.pkgDir, body, pkg, version)
	if err != nil {
		return nil
	}
	digests := make(map[string]string, len(plan))
	for _, c := range plan {
		if c.Action != CopyFile {
			continue
		}
		data, err := os.ReadFile(c.Src)
		if err != nil {
			a.logger().Warn("could not read a new package file to record its digest; the bump will not be promoted from this proof",
				"package", pkg, "version", version, "path", c.Src, "err", err)
			continue
		}
		digests[c.Rel] = validate.DigestBytes(data)
	}
	if len(digests) == 0 {
		return nil
	}
	return digests
}

// publishPackageFiles writes plan into the published package directory without
// replacing anything. proven holds the digest each file had when the gates read
// it, nil when they ran in this same apply; a file it does not vouch for is
// refused. What was written is recorded for undo as it is written.
func (p *promotion) publishPackageFiles(plan []StagedFileCopy, publishedPkgDir string, proven map[string]string) error {
	for _, c := range plan {
		dir := c.Dst
		if c.Action == CopyFile {
			dir = filepath.Dir(c.Dst)
		}
		if err := p.makeDirs(publishedPkgDir, dir); err != nil {
			return fmt.Errorf("publishing %s for %s-%s: %w", c.Rel, p.pkg, p.version, err)
		}
		if c.Action != CopyFile {
			continue
		}
		data, err := os.ReadFile(c.Src)
		if err != nil {
			return fmt.Errorf("reading %s for %s-%s: %w", c.Src, p.pkg, p.version, err)
		}
		if proven != nil && proven[c.Rel] != validate.DigestBytes(data) {
			return fmt.Errorf("%w: not promoting %s-%s: %s was added or edited after the gates ran, so nothing proved it; "+
				"run --check --llm %s again", ErrPackageFilesUnpublished, p.pkg, p.version, c.Src, p.pkg)
		}
		if err := fileutil.PublishNewFile(c.Dst, data, publishedFileMode); err != nil {
			return fmt.Errorf("publishing %s for %s-%s: %w", c.Dst, p.pkg, p.version, err)
		}
		p.added = append(p.added, c.Dst)
		logging.OrDiscard(p.log).Info("promotion: published a new package file",
			"package", p.pkg, "version", p.version, "path", c.Dst)
	}
	return nil
}

// makeDirs creates dir and the parents it lacks below root, one by one so that
// undo removes exactly those.
func (p *promotion) makeDirs(root, dir string) error {
	rel, err := filepath.Rel(root, dir)
	if err != nil {
		return err
	}
	at := root
	for part := range strings.SplitSeq(filepath.ToSlash(rel), "/") {
		at = filepath.Join(at, part)
		switch err := os.Mkdir(at, 0o750); {
		case err == nil:
			p.added = append(p.added, at)
		case !errors.Is(err, fs.ErrExist):
			return fmt.Errorf("creating %s: %w", at, err)
		}
	}
	return nil
}
