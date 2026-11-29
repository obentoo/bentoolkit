package autoupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/fileutil"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// ErrRemirrorRefused is a re-mirror that needs a person: our copy diverges from
// ::gentoo in more than PYTHON_COMPAT, KEYWORDS and comments, ::gentoo's new
// ebuild needs files/ ours lacks, or ::gentoo's ebuild cannot be read. It wraps
// mirror.ErrRefused when the divergence is the cause.
var ErrRemirrorRefused = errors.New("re-mirror refused")

// candidateVersion is the version a pending update is staged and published
// at: the upstream PV with the slot's declared revision, or, for a re-mirror,
// ::gentoo's version exactly as ::gentoo names it.
func (a *Applier) candidateVersion(pkg, version string, update *PendingUpdate) string {
	if update != nil && update.Remirror {
		return version
	}
	return ebuilds.ApplyRevision(version, a.configs[pkg].Revision)
}

// remirrorBody builds the candidate of a re-mirror: ::gentoo's ebuild of
// newVersion with our PYTHON_COMPAT additions and comments re-applied
// (mirror.Remirror). Every refusal names ::gentoo's ebuild, so the HUMAN
// verdict it becomes says where to start.
func (a *Applier) remirrorBody(pkg, currentVersion, newVersion string) ([]byte, error) {
	category, pn, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil, fmt.Errorf("invalid package name format: %s", pkg)
	}
	if a.gentooPath == "" {
		return nil, fmt.Errorf("%w: %s: no ::gentoo tree is configured (BENTOO_GENTOO_REPO), so there is no ebuild to re-mirror from", ErrRemirrorRefused, pkg)
	}
	oursPath := a.EbuildPath(pkg, currentVersion)
	ours, err := os.ReadFile(oursPath) //nolint:gosec // G304: the current ebuild of a registry key, under the overlay
	if err != nil {
		return nil, fmt.Errorf("reading our mirror %s: %w", oursPath, err)
	}
	gentooDir := filepath.Join(a.gentooPath, category, pn)
	theirsPath := filepath.Join(gentooDir, pn+"-"+newVersion+".ebuild")
	theirs, err := os.ReadFile(theirsPath) //nolint:gosec // G304: ::gentoo's ebuild of the pending version, inside the configured tree
	if err != nil {
		return nil, fmt.Errorf("%w: %s: ::gentoo's %s cannot be read, so there is nothing to re-mirror from: %w", ErrRemirrorRefused, pkg, theirsPath, err)
	}
	in := mirror.Input{Ours: ours, OursPath: oursPath, Theirs: theirs, TheirsPath: theirsPath}
	basePath := filepath.Join(gentooDir, pn+"-"+currentVersion+".ebuild")
	if base, err := os.ReadFile(basePath); err == nil { //nolint:gosec // G304: ::gentoo's copy of our current version, inside the configured tree
		in.Base, in.BasePath = base, basePath
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("reading ::gentoo's %s to compare our mirror with it: %w", basePath, err)
	}
	if in.Others, err = gentooEbuildBodies(gentooDir); err != nil {
		return nil, err
	}
	body, err := mirror.Remirror(in)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrRemirrorRefused, pkg, err)
	}
	needed, err := mirror.FilesNeeded(theirs, pn, newVersion,
		filepath.Join(a.overlayPath, category, pn, "files"), filepath.Join(gentooDir, "files"))
	if err != nil {
		return nil, fmt.Errorf("comparing the files/ of %s with ::gentoo's: %w", pkg, err)
	}
	if len(needed) > 0 {
		return nil, fmt.Errorf("%w: %s: ::gentoo's %s uses files/%s, which the overlay lacks or holds with other bytes: copy them from %s, then re-run the check",
			ErrRemirrorRefused, pkg, theirsPath, strings.Join(needed, ", files/"), filepath.Join(gentooDir, "files"))
	}
	return body, nil
}

// gentooEbuildBodies reads every ebuild of a ::gentoo package directory.
func gentooEbuildBodies(dir string) ([][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("listing ::gentoo's %s: %w", dir, err)
	}
	var out [][]byte
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ebuild") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: an entry of the ::gentoo package directory just listed
		if err != nil {
			return nil, fmt.Errorf("reading ::gentoo's %s: %w", filepath.Join(dir, e.Name()), err)
		}
		out = append(out, body)
	}
	return out, nil
}

// publishRemirror writes the re-mirror candidate into the published overlay,
// for an applier with no staging root. Like copyEbuild it never writes over an
// existing file and keeps our ebuild's mode.
func (a *Applier) publishRemirror(pkg, currentVersion, newVersion string) error {
	body, err := a.remirrorBody(pkg, currentVersion, newVersion)
	if err != nil {
		return err
	}
	src := a.EbuildPath(pkg, currentVersion)
	info, err := os.Stat(src)
	if err != nil {
		return fmt.Errorf("failed to stat source ebuild %s: %w", src, err)
	}
	dst := a.EbuildPath(pkg, newVersion)
	if err := fileutil.PublishNewFile(dst, body, info.Mode().Perm()); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %s (refusing to overwrite)", ErrEbuildExists, dst)
		}
		return fmt.Errorf("failed to publish destination ebuild %s: %w", dst, err)
	}
	return nil
}

// noteMirrorGuard records on a published re-mirror's result the guard lines
// that still mask its SLOT below the new version (mirror.StaleGuardFor). The
// guard is the overlay's stopgap; the apply never edits it, so the summary has
// to say which line to move. Best-effort: a guard it cannot read is logged.
func (a *Applier) noteMirrorGuard(pkg string, result *ApplyResult) {
	if !result.Remirrored || !result.Success {
		return
	}
	atom, _ := ebuilds.SplitPkgSlot(pkg)
	category, pn, ok := ebuilds.SplitPkgAtom(atom)
	if !ok {
		return
	}
	slot, ok := mirror.SlotOf(a.overlayPath, category, pn, result.NewVersion)
	if !ok {
		a.logger().Warn("mirror guard: the SLOT of the re-mirror could not be read", "package", pkg, "version", result.NewVersion)
		return
	}
	issues, err := mirror.StaleGuardFor(a.overlayPath, atom, slot)
	if err != nil {
		a.logger().Warn("mirror guard: profiles/package.mask could not be read", "package", pkg, "err", err)
		return
	}
	for _, g := range issues {
		a.logger().Warn("mirror guard: the re-mirror leaves a guard line to move", "package", pkg, "line", g.Line, "entry", g.Text, "reason", g.Reason)
	}
	result.MirrorGuard = issues
}
