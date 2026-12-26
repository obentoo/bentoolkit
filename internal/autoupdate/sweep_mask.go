package autoupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// maskHolderPrefix starts the Keep value of a version the sweep keeps because
// the overlay's profiles/package.mask masks a version it keeps: the masked
// atom's line follows it. A registry key never starts with it.
const maskHolderPrefix = "package.mask "

// MaskHolderAtom reports whether holder, a value of a sweep plan's Keep map,
// names the profiles/package.mask line that made the sweep keep a version,
// and returns that line (">=dev-util/mdds-4").
func MaskHolderAtom(holder string) (string, bool) {
	return strings.CutPrefix(holder, maskHolderPrefix)
}

// overlayMask is one line of the overlay's own profiles/package.mask about one
// package: the text, for the report, and its parsed form.
type overlayMask struct {
	text string
	atom mirror.MaskAtom
}

// readOverlayMasks returns the lines of overlayPath's profiles/package.mask
// that mask a version of atom in this overlay (see overlayMaskEntries and
// masksAbout for the two kinds of line that never do).
func readOverlayMasks(overlayPath, atom string) ([]overlayMask, error) {
	entries, err := overlayMaskEntries(overlayPath)
	if err != nil {
		return nil, err
	}
	var out []overlayMask
	for _, entry := range entries {
		out = append(out, masksAbout(overlayPath, entry, atom)...)
	}
	return out, nil
}

// overlayMaskEntries returns the atoms of overlayPath's profiles/package.mask
// (a file, or a directory of them) by entry: what a maintainer masks together
// stands together, up to the next blank line.
//
// The cooldown block's lines are left out on purpose: its versions and their
// predecessors are held by heldVersions, under the cooldown's own attribution.
// A missing file masks nothing; any other read error is returned, so the caller
// removes nothing rather than guess.
func overlayMaskEntries(overlayPath string) ([][]string, error) {
	texts, err := readMaskTexts(filepath.Join(overlayPath, cooldown.MaskRel))
	if err != nil {
		return nil, err
	}
	var entries [][]string
	for _, text := range texts {
		var atoms []string
		for _, line := range append(cooldown.OutsideBlock(text), "") {
			line = strings.TrimSpace(line)
			switch {
			case line == "" && len(atoms) > 0:
				entries, atoms = append(entries, atoms), nil
			case line != "" && !strings.HasPrefix(line, "#"):
				atoms = append(atoms, line)
			}
		}
	}
	return entries, nil
}

// masksAbout returns the lines of entry that mask a version of atom in the
// overlay at overlayPath. A line qualified with ANOTHER repository (the mirror
// guard's `>cat/pkg-PVR:SLOT::gentoo`) is not one: it masks ::gentoo's copy, not
// this overlay's ebuilds.
func masksAbout(overlayPath string, entry []string, atom string) []overlayMask {
	var out []overlayMask
	for _, line := range entry {
		if !strings.Contains(line, atom) {
			continue
		}
		if _, qual, found := strings.Cut(line, "::"); found && qual != overlayRepoName(overlayPath) {
			continue
		}
		if a, ok := mirror.ParseMaskAtom(line, atom); ok {
			out = append(out, overlayMask{text: line, atom: a})
		}
	}
	return out
}

// overlayRepoName is the name of the repository at overlayPath, or "" when its
// profiles/repo_name cannot be read.
func overlayRepoName(overlayPath string) string {
	name, err := targets.RepoName(overlayPath)
	if err != nil {
		return ""
	}
	return name
}

// readMaskTexts reads path, or every regular file of the directory path the
// way Portage does (sorted, skipping hidden and backup files).
func readMaskTexts(path string) ([]string, error) {
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if !info.IsDir() {
		b, err := os.ReadFile(path) // #nosec G304 -- the overlay's own profiles/package.mask
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", path, err)
		}
		return []string{string(b)}, nil
	}
	entries, err := os.ReadDir(path)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var texts []string
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(path, name)) // #nosec G304 -- the overlay's own profiles/package.mask
		if err != nil {
			return nil, fmt.Errorf("reading %s: %w", filepath.Join(path, name), err)
		}
		texts = append(texts, string(b))
	}
	return texts, nil
}

// maskedVersions maps each version of nonLive that masks cover to the text of
// the first line covering it. A mask naming a slot is matched against the
// ebuild's SLOT; an ebuild whose SLOT cannot be resolved is not covered by it.
func maskedVersions(masks []overlayMask, pkgDir, pkgName string, nonLive []string) map[string]string {
	masked := make(map[string]string)
	if len(masks) == 0 {
		return masked
	}
	for _, v := range nonLive {
		var slot, sub string
		slotOK := false
		for _, m := range masks {
			if m.atom.Slot != "" && !slotOK {
				if meta, ok := mirror.ReadMeta(pkgDir, pkgName, v); ok {
					slot, sub, slotOK = meta.Slot(v)
				}
			}
			if mirror.MaskedBy([]mirror.MaskAtom{m.atom}, v, slot, sub, slotOK) {
				masked[v] = m.text
				break
			}
		}
	}
	return masked
}

// maskProtected returns the versions of nonLive the sweep must keep because
// the overlay masks a version it keeps, each mapped to its Keep value
// (maskHolderPrefix + the masking line).
//
// Two rules, both about leaving the directory installable:
//
//  1. A kept version that is masked keeps the newest unmasked version below
//     it — in its own main SLOT when one there exists — so the line a
//     maintainer masked by hand (mdds 4 for LibreOffice, 2026-11-29) still has
//     the version every host installs instead.
//  2. If every kept version is masked and an unmasked one exists, the newest
//     unmasked one is kept: a sweep never leaves only masked ebuilds behind.
//
// kept lists the non-live versions the sweep keeps for any other reason,
// ascending.
func maskProtected(masks []overlayMask, pkgDir, pkgName string, nonLive, kept []string) map[string]string {
	protect := make(map[string]string)
	masked := maskedVersions(masks, pkgDir, pkgName, nonLive)
	if len(masked) == 0 {
		return protect
	}
	var unmasked []string
	for _, v := range nonLive {
		if _, m := masked[v]; !m {
			unmasked = append(unmasked, v)
		}
	}
	if len(unmasked) == 0 {
		return protect
	}
	sort.SliceStable(unmasked, func(i, j int) bool {
		return ebuild.CompareVersions(unmasked[i], unmasked[j]) < 0
	})

	keptUnmasked := false
	for _, v := range kept {
		line, isMasked := masked[v]
		if !isMasked {
			keptUnmasked = true
			continue
		}
		if pred := maskPredecessor(pkgDir, pkgName, v, unmasked); pred != "" && !slices.Contains(kept, pred) {
			if _, dup := protect[pred]; !dup {
				protect[pred] = maskHolderPrefix + line
			}
		}
	}
	if keptUnmasked || len(protect) > 0 || len(kept) == 0 {
		return protect
	}
	// Rule 2: every kept version is masked and none has an unmasked version
	// below it.
	protect[unmasked[len(unmasked)-1]] = maskHolderPrefix + masked[kept[0]]
	return protect
}

// maskPredecessor is the newest of unmasked (ascending) below v, preferring
// v's own main SLOT when both SLOTs resolve and a version of it qualifies.
func maskPredecessor(pkgDir, pkgName, v string, unmasked []string) string {
	var below []string
	for _, u := range unmasked {
		if ebuild.CompareVersions(u, v) < 0 {
			below = append(below, u)
		}
	}
	if len(below) == 0 {
		return ""
	}
	if slot, ok := mainSlot(pkgDir, pkgName, v); ok {
		for _, u := range slices.Backward(below) {
			if s, ok := mainSlot(pkgDir, pkgName, u); ok && s == slot {
				return u
			}
		}
	}
	return below[len(below)-1]
}

// mainSlot resolves the main SLOT of pkgDir/pkgName-version.ebuild.
func mainSlot(pkgDir, pkgName, version string) (string, bool) {
	meta, ok := mirror.ReadMeta(pkgDir, pkgName, version)
	if !ok {
		return "", false
	}
	slot, _, ok := meta.Slot(version)
	return slot, ok
}
