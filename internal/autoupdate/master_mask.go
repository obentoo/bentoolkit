package autoupdate

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// unmaskRel is where a repository lifts masks it inherits from its masters.
const unmaskRel = "profiles/package.unmask"

// MasterMask is one package of the overlay with versions no host can install,
// because a line of a master repository's package.mask covers them.
type MasterMask struct {
	Package string
	// Versions are the hidden versions, ascending.
	Versions []string
	// Mask is the line as the master wrote it, and File where it stands.
	Mask, File string
}

// FindMasterMasks lists the ebuilds of overlay that ::gentoo's package.mask
// hides. Portage applies a master's masks to the ebuilds of every repository
// below it, so an entry ::gentoo adds for its own copy also takes ours away,
// and nothing said so: dev-python/seaborn, last-rited in ::gentoo, made
// sys-apps/amd-debug-tools uninstallable, and =virtual/dist-kernel-6.18.70 did
// the same to our kernel of that version (found 2026-12-26).
//
// What the overlay already answered is left out: a version its
// profiles/package.unmask lifts, a line its package.mask removes ("-atom"),
// and a version it masks by hand too. A version masked by the cooldown alone is
// reported, since ::gentoo's mask outlives it. Live ebuilds carry no KEYWORDS,
// so a mask takes nothing from them.
//
// gentoo is the ::gentoo tree. An overlay without it among its masters, or an
// empty gentoo, has nothing to report.
func FindMasterMasks(overlay, gentoo string) ([]MasterMask, error) {
	if gentoo == "" {
		return nil, nil
	}
	masters, err := layoutMasters(overlay)
	if err != nil {
		return nil, err
	}
	if !slices.Contains(masters, "gentoo") {
		return nil, nil
	}
	file := filepath.Join(gentoo, cooldown.MaskRel)
	inherited, err := maskLines(file)
	if err != nil {
		return nil, err
	}
	own, err := maskLines(filepath.Join(overlay, cooldown.MaskRel))
	if err != nil {
		return nil, err
	}
	inherited = slices.DeleteFunc(inherited, func(line string) bool { return slices.Contains(own, "-"+line) })
	unmasks, err := maskLines(filepath.Join(overlay, unmaskRel))
	if err != nil {
		return nil, err
	}
	byHand, err := overlayMaskEntries(overlay)
	if err != nil {
		return nil, err
	}
	// Both answer the same question here: did the overlay decide on this version?
	decided := slices.Concat(append(byHand, unmasks)...)

	scan, err := repo.ScanOverlay(overlay)
	if err != nil {
		return nil, fmt.Errorf("listing the overlay %s: %w", overlay, err)
	}
	var out []MasterMask
	for _, p := range scan.Packages {
		atom := p.FullName()
		masks := masksAbout(overlay, inherited, atom)
		if len(masks) == 0 {
			continue
		}
		pkgDir := filepath.Join(overlay, p.Category, p.Package)
		hidden := maskedVersions(masks, pkgDir, p.Package, releases(p.Versions))
		for v := range maskedVersions(masksAbout(overlay, decided, atom), pkgDir, p.Package, releases(p.Versions)) {
			delete(hidden, v)
		}
		out = append(out, groupMasterMasks(atom, file, hidden)...)
	}
	return out, nil
}

// MasterMasksOf narrows masks to the package of the registry key only; ""
// keeps them all.
func MasterMasksOf(masks []MasterMask, only string) []MasterMask {
	if only == "" {
		return masks
	}
	atom, _ := ebuilds.SplitPkgSlot(only)
	return slices.DeleteFunc(slices.Clone(masks), func(m MasterMask) bool { return m.Package != atom })
}

// groupMasterMasks turns version -> mask line into one entry per line, in the
// order of the lowest version each hides.
func groupMasterMasks(atom, file string, hidden map[string]string) []MasterMask {
	versions := make([]string, 0, len(hidden))
	for v := range hidden {
		versions = append(versions, v)
	}
	slices.SortFunc(versions, ebuild.CompareVersions)
	var out []MasterMask
	for _, v := range versions {
		i := slices.IndexFunc(out, func(m MasterMask) bool { return m.Mask == hidden[v] })
		if i < 0 {
			out = append(out, MasterMask{Package: atom, Mask: hidden[v], File: file})
			i = len(out) - 1
		}
		out[i].Versions = append(out[i].Versions, v)
	}
	return out
}

// releases returns versions without the live ones and the ones that do not
// parse, which no mask can be ordered against.
func releases(versions []string) []string {
	var out []string
	for _, v := range versions {
		if ebuild.IsValidVersion(v) && !repo.IsLiveVersion(v) {
			out = append(out, v)
		}
	}
	return out
}

// maskLines returns the atoms of a package.mask or package.unmask (a file, or a
// directory of them), comments and blank lines left out. A missing file has
// none.
func maskLines(path string) ([]string, error) {
	texts, err := readMaskTexts(path)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, text := range texts {
		for line := range strings.SplitSeq(text, "\n") {
			if fields := strings.Fields(line); len(fields) > 0 && !strings.HasPrefix(fields[0], "#") {
				out = append(out, fields[0])
			}
		}
	}
	return out, nil
}
