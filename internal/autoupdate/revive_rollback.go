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

	"github.com/obentoo/bentoolkit/internal/common/fileutil"
)

// reviveUndo puts back what one revive wrote before its bump failed. Left
// alone, the seeded ::gentoo ebuild (no Manifest, no md5-cache entry) and the
// re-enabled record are residue the next commit publishes: that is what the
// failed revive of app-containers/runc-1.6.1 did on 2026-12-19.
type reviveUndo struct {
	pkgDir string
	// hadDir says the package directory existed before the seed.
	hadDir bool
	// before holds every file of pkgDir as it was; seeded, every path of it
	// right after the seed.
	before map[string][]byte
	seeded []string

	registryPath string
	// registryBefore and registryAfter are packages.toml around the re-enable.
	registryBefore, registryAfter []byte
}

// newReviveUndo records pkgDir before anything is seeded into it.
func newReviveUndo(overlayPath, category, name string) (*reviveUndo, error) {
	u := &reviveUndo{
		pkgDir:       filepath.Join(overlayPath, category, name),
		registryPath: filepath.Join(overlayPath, ".autoupdate", "packages.toml"),
		before:       map[string][]byte{},
	}
	paths, err := filesUnder(u.pkgDir)
	if errors.Is(err, fs.ErrNotExist) {
		return u, nil
	}
	if err != nil {
		return nil, err
	}
	u.hadDir = true
	for _, path := range paths {
		body, err := os.ReadFile(path) //nolint:gosec // G304: a file walked under the overlay directory of a confined package key
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		u.before[path] = body
	}
	return u, nil
}

// markSeeded records what the seed left in the directory, also when it failed
// half way.
func (u *reviveUndo) markSeeded() error {
	paths, err := filesUnder(u.pkgDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	u.seeded = paths
	return err
}

// reenable runs enable between two readings of packages.toml.
func (u *reviveUndo) reenable(enable func() error) error {
	before, readErr := os.ReadFile(u.registryPath)
	if err := enable(); err != nil {
		return err
	}
	if readErr != nil {
		return fmt.Errorf("reading %s: %w", u.registryPath, readErr)
	}
	after, err := os.ReadFile(u.registryPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", u.registryPath, err)
	}
	u.registryBefore, u.registryAfter = before, after
	return nil
}

// run undoes the revive. It touches nothing once the directory holds an ebuild
// the seed did not write: the bump was published, and a later step failed.
func (u *reviveUndo) run() error {
	now, err := filesUnder(u.pkgDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	for _, path := range now {
		if strings.HasSuffix(path, ".ebuild") && !slices.Contains(u.seeded, path) {
			return nil
		}
	}
	return errors.Join(u.restoreFiles(now), u.restoreRegistry())
}

// dropBase removes the ::gentoo ebuild of version the revive bumped from, once
// the bump is published, with its md5-cache entry. The bump's Manifest has no
// digest for it, so it cannot be installed from here, and ::gentoo ships the
// same file. An ebuild the overlay already had stays.
func (u *reviveUndo) dropBase(version string) error {
	category, name := filepath.Base(filepath.Dir(u.pkgDir)), filepath.Base(u.pkgDir)
	base := filepath.Join(u.pkgDir, name+"-"+version+".ebuild")
	if _, existed := u.before[base]; existed {
		return nil
	}
	overlay := filepath.Dir(filepath.Dir(u.pkgDir))
	for _, path := range []string{base, filepath.Join(overlay, "metadata", "md5-cache", category, name+"-"+version)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing the seeded base: %w", err)
		}
	}
	return nil
}

func (u *reviveUndo) restoreFiles(now []string) error {
	if !u.hadDir {
		if err := os.RemoveAll(u.pkgDir); err != nil {
			return fmt.Errorf("removing the seeded %s: %w", u.pkgDir, err)
		}
		// Drops the category only when the seed created it: a directory with
		// other packages in it is not empty, and Remove refuses it.
		_ = os.Remove(filepath.Dir(u.pkgDir))
		return nil
	}
	var errs []error
	for _, path := range now {
		body, existed := u.before[path]
		if !existed {
			errs = append(errs, os.Remove(path))
			continue
		}
		info, err := os.Stat(path)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if current, err := os.ReadFile(path); err == nil && bytes.Equal(current, body) { //nolint:gosec // G304: walked under the same package directory
			continue
		}
		errs = append(errs, fileutil.WriteFileAtomic(path, body, info.Mode().Perm()))
	}
	return errors.Join(errs...)
}

// restoreRegistry writes packages.toml back byte for byte, so the record gets
// its own disabled_by again. A file someone else wrote since is left alone.
func (u *reviveUndo) restoreRegistry() error {
	if u.registryAfter == nil || bytes.Equal(u.registryBefore, u.registryAfter) {
		return nil
	}
	current, err := os.ReadFile(u.registryPath)
	if err != nil {
		return fmt.Errorf("reading %s: %w", u.registryPath, err)
	}
	if !bytes.Equal(current, u.registryAfter) {
		return fmt.Errorf("%s changed since the re-enable, so the record stays enabled", u.registryPath)
	}
	info, err := os.Stat(u.registryPath)
	if err != nil {
		return err
	}
	return fileutil.WriteFileAtomic(u.registryPath, u.registryBefore, info.Mode().Perm())
}

// filesUnder lists the regular files below dir, sorted.
func filesUnder(dir string) ([]string, error) {
	var paths []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type().IsRegular() {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", dir, err)
	}
	return paths, nil
}
