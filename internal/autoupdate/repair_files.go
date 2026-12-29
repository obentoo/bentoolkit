package autoupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/fileutil"
)

// This file makes the staged tree publishable after the build fixer edited it
// and before the gates run again. The fixer has Read and Edit and nothing else:
// it cannot give a rebased patch a new name, and it cannot fetch a source it
// changed the version of. netdata 2.13.2 needed both on 2026-12-29: the repair
// was right and the re-run still failed, on a sqlite archive no Manifest named.

// separateSharedFiles gives every file under files/ the fixer edited while a
// published ebuild still uses it a name of its own, points the candidate at that
// name and puts the original back. Without it the promotion refuses the bump,
// because overwriting the file would hand the edit to the older ebuild.
//
// It returns one sentence per file it moved, for the repair's summary. A file it
// cannot move safely stays as the fixer left it, and the promotion says why.
func (a *Applier) separateSharedFiles(cand candidatePaths, pkg, version string) []string {
	if !cand.staged {
		return nil
	}
	warn := func(why string, err error) {
		a.logger().Warn("build fix: an edited package file may keep the name a published ebuild uses",
			"package", pkg, "version", version, "reason", why, "err", err)
	}
	published, err := publishedCandidate(a.overlayPath, pkg, version)
	if err != nil {
		warn("the published package directory could not be named", err)
		return nil
	}
	body, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		warn("the repaired ebuild could not be read", err)
		return nil
	}
	reaches := filesDirReach(body)
	diffs, err := packageFileDifferences(cand.pkgDir, published.pkgDir, reaches)
	if err != nil {
		warn("the package files could not be compared with the published ones", err)
		return nil
	}
	diffs = slices.DeleteFunc(diffs, func(rel string) bool { return !reaches(rel) })
	shared, err := publishedUsers(published.pkgDir, diffs)
	if err != nil {
		warn("the published ebuilds that use the edited files could not be read", err)
		return nil
	}

	var notes []string
	for _, rel := range diffs {
		if len(shared[rel]) == 0 {
			continue
		}
		renamed, err := separateSharedFile(cand, published.pkgDir, pkg, version, rel)
		if err != nil {
			warn(rel+" could not be renamed", err)
			continue
		}
		a.logger().Info("build fix: saved an edited package file under a new name, a published ebuild uses the original",
			"package", pkg, "version", version, "from", rel, "to", renamed, "used_by", strings.Join(shared[rel], ","))
		notes = append(notes, fmt.Sprintf("bentoo saved the edited %s as %s, since %s uses the original",
			rel, renamed, strings.Join(shared[rel], ", ")))
	}
	return notes
}

// separateSharedFile moves the staged rel to its versioned name and returns it.
// The ebuild is written between the copy and the restore, so a failure at any
// step leaves an ebuild whose files are all there.
func separateSharedFile(cand candidatePaths, publishedPkgDir, pkg, version, rel string) (string, error) {
	_, name, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return "", fmt.Errorf("invalid package name format: %s", pkg)
	}
	edited := filepath.Join(cand.pkgDir, filepath.FromSlash(rel))
	original := filepath.Join(publishedPkgDir, filepath.FromSlash(rel))
	for _, p := range []string{edited, original} {
		if info, err := os.Lstat(p); err != nil {
			return "", err
		} else if !info.Mode().IsRegular() {
			return "", fmt.Errorf("%s is not a regular file", p)
		}
	}

	body, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return "", err
	}
	base := path.Base(rel)
	renamed := path.Join(path.Dir(rel), versionedFileName(base, name, version))
	rewritten := renameInEbuild(body, base, name, version)
	reaches := filesDirReach(rewritten)
	switch {
	case renamed == rel:
		return "", fmt.Errorf("%s already carries the version %s", rel, version)
	case bytes.Equal(rewritten, body):
		return "", fmt.Errorf("the ebuild does not spell the name %s", base)
	case reaches(rel):
		return "", fmt.Errorf("the ebuild would still reach %s", rel)
	case !reaches(renamed):
		return "", fmt.Errorf("the ebuild would not reach %s", renamed)
	}
	if _, err := os.Lstat(filepath.Join(publishedPkgDir, filepath.FromSlash(renamed))); !errors.Is(err, fs.ErrNotExist) {
		return "", fmt.Errorf("%s is already published", renamed)
	}

	data, err := os.ReadFile(edited) //nolint:gosec // G304: the same file in the staged tree
	if err != nil {
		return "", err
	}
	originalData, err := os.ReadFile(original) //nolint:gosec // G304: a file packageFileDifferences listed under the published package directory
	if err != nil {
		return "", err
	}
	target := filepath.Join(cand.pkgDir, filepath.FromSlash(renamed))
	if err := fileutil.PublishNewFile(target, data, publishedFileMode); err != nil {
		return "", err
	}
	if err := fileutil.WriteFileAtomic(cand.ebuildPath, rewritten, publishedFileMode); err != nil {
		return "", errors.Join(err, os.Remove(target))
	}
	if err := fileutil.WriteFileAtomic(edited, originalData, publishedFileMode); err != nil {
		return "", fmt.Errorf("putting the original %s back: %w", rel, err)
	}
	return renamed, nil
}

// leadingFileVersion is the version a "<name>-<version>-<what>.patch" file name
// carries right after the package's name.
var leadingFileVersion = regexp.MustCompile(`^-[0-9]+(?:\.[0-9]+)*[a-z]?(?:_[a-z]+[0-9]*)*(?:-r[0-9]+)?([-_.]|$)`)

// versionedFileName is base with the version it carries after the package's
// name replaced by version, or with version put before its extension when it
// carries none: a version anywhere else is not known to be the package's.
func versionedFileName(base, name, version string) string {
	prefix, rest := splitFileName(base, name)
	return prefix + versionedRest(rest, version)
}

// splitFileName cuts the package's name off base; prefix is "" when base does
// not start with it.
func splitFileName(base, name string) (prefix, rest string) {
	if rest, ok := strings.CutPrefix(base, name); ok && strings.HasPrefix(rest, "-") {
		return name, rest
	}
	return "", base
}

func versionedRest(rest, version string) string {
	if m := leadingFileVersion.FindStringSubmatchIndex(rest); m != nil {
		return "-" + version + rest[m[2]:]
	}
	ext := path.Ext(rest)
	return strings.TrimSuffix(rest, ext) + "-" + version + ext
}

// renameInEbuild rewrites every whole mention of the file base in ebuild to its
// versioned name, keeping how the package's name is spelled there (literal,
// ${PN} or $PN). A name spelled any other way is left alone.
func renameInEbuild(ebuild []byte, base, name, version string) []byte {
	prefix, rest := splitFileName(base, name)
	spelled := regexp.QuoteMeta(rest)
	if prefix != "" {
		spelled = `(?:` + regexp.QuoteMeta(prefix) + `|\$\{PN\}|\$PN)` + spelled
	}
	// The characters around it are the ones that end a path component in shell.
	mention := regexp.MustCompile(`(^|[\s/"'{,])(` + spelled + `)([\s"'},;)]|$)`)
	rewrite := func(m []byte) []byte {
		at := mention.FindSubmatchIndex(m)
		word := strings.TrimSuffix(string(m[at[4]:at[5]]), rest) + versionedRest(rest, version)
		return slices.Concat(m[:at[4]], []byte(word), m[at[5]:])
	}
	// Twice: two mentions one blank apart share it, so one pass skips the second.
	return mention.ReplaceAllFunc(mention.ReplaceAllFunc(ebuild, rewrite), rewrite)
}

// remanifestRepaired regenerates the staged Manifest when the build fixer
// changed the ebuild, whose SRC_URI may now name other files: the re-run reads
// a source only through the Manifest, and refuses one it does not list.
//
// It works in the distdir the first pass read, so nothing already fetched is
// fetched again. When the first pass had none, the directory made here becomes
// cand's, and the caller runs the returned release once the gates are done.
func (a *Applier) remanifestRepaired(ctx context.Context, cand *candidatePaths, pkg, version string, before []byte, result *ApplyResult) (release func(), err error) {
	release = func() {}
	if !cand.staged {
		return release, nil
	}
	after, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return release, fmt.Errorf("reading the repaired ebuild: %w", err)
	}
	if bytes.Equal(before, after) {
		return release, nil
	}
	a.logger().Info("build fix: regenerating the Manifest of the repaired ebuild", "package", pkg, "version", version)
	distdir, err := a.runManifestForIn(ctx, a.sweeperFor(result), cand.fetchedDistdir, *cand, pkg, version)
	if distdir != cand.fetchedDistdir {
		cand.fetchedDistdir = distdir
		release = func() { removeStagedDistdir(a.logger(), distdir) }
	}
	if err != nil {
		return release, err
	}
	// The checks every other Manifest of this run went through.
	if err := a.crossCheckGentooDigests(cand.pkgDir, pkg); err != nil {
		return release, err
	}
	if err := a.refuseReusedDistfiles(*cand, pkg, version, result); err != nil {
		return release, err
	}
	return release, a.checkManifestCoverage(ctx, cand.pkgDir, pkg, version)
}
