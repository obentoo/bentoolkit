package mirror

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// Arch is the keyword a ::gentoo version must carry, stable or testing, to be
// one a user of the overlay could install instead of ours.
const Arch = "amd64"

// State is what ::gentoo's best version in one SLOT means for our mirror.
type State int

const (
	// StateCurrent means our mirror is what Portage picks, and it is needed.
	StateCurrent State = iota
	// StateOvertaken means ::gentoo carries a higher version or revision in
	// the same SLOT without python3_15: Portage picks it, and a python3_15
	// profile loses the package.
	StateOvertaken
	// StateRedundant means ::gentoo already lists python3_15 at our version
	// or above and our ebuild carries nothing else of its own: the mirror can
	// be retired.
	StateRedundant
	// StateKept means ::gentoo already lists python3_15 at our version or
	// above, but our ebuild or the files/ it uses still diverge from
	// ::gentoo's (Assessment.Kept): the mirror stays, and only its header and
	// tags are stale.
	StateKept
)

// String is the state's word in logs and reports.
func (s State) String() string {
	switch s {
	case StateOvertaken:
		return "overtaken"
	case StateRedundant:
		return "redundant"
	case StateKept:
		return "kept"
	case StateCurrent:
		return "current"
	}
	return "current"
}

// Assessment is one SLOT of one mirrored package, measured against ::gentoo.
type Assessment struct {
	// Package is category/package.
	Package string
	// Slot is the main SLOT both sides were read in.
	Slot string
	// Ours is our best version in the slot, revision included, and OursEbuild
	// its path.
	Ours, OursEbuild string
	// Gentoo is ::gentoo's best amd64-keyworded, unmasked version in the slot,
	// and GentooEbuild its path.
	Gentoo, GentooEbuild string
	// GentooLists reports whether ::gentoo's best lists python3_15.
	GentooLists bool
	// Declared reports whether our ebuild's header or the registry's patched
	// text calls it a ::gentoo mirror.
	Declared bool
	State    State
	// Kept is, for StateKept, what our copy carries that ::gentoo's does not,
	// in one English phrase.
	Kept string
}

// Detail is the assessment in one English sentence, for logs and reports.
func (a Assessment) Detail() string {
	switch a.State {
	case StateOvertaken:
		return fmt.Sprintf("overtaken by ::gentoo: %s-%s (SLOT %s) has no %s and is above our mirror %s, so Portage picks it and a %s profile loses the package",
			a.Package, a.Gentoo, a.Slot, Target, a.Ours, Target)
	case StateRedundant:
		return fmt.Sprintf("redundant: ::gentoo's %s-%s (SLOT %s) already lists %s at or above our mirror %s, so the mirror can be retired",
			a.Package, a.Gentoo, a.Slot, Target, a.Ours)
	case StateKept:
		return fmt.Sprintf("kept: %s now in ::gentoo (%s-%s, SLOT %s, at or above our %s); the mirror is kept for: %s; update its header and BENTOO-DIVERGENCE tags",
			Target, a.Package, a.Gentoo, a.Slot, a.Ours, a.Kept)
	case StateCurrent:
	}
	return fmt.Sprintf("current: our mirror %s-%s (SLOT %s) is ahead of ::gentoo's %s", a.Package, a.Ours, a.Slot, a.Gentoo)
}

// version is one ebuild of a package directory with its resolved main SLOT.
type version struct {
	pvr, path, slot, sub string
	body                 string
	slotOK               bool
	keyworded            bool
}

// readVersions lists the non-live ebuilds of tree/category/pn with their SLOT.
// A missing directory is no versions, not an error.
func readVersions(tree, category, pn string) ([]version, error) {
	dir := filepath.Join(tree, category, pn)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", dir, err)
	}
	var out []version
	for _, e := range entries {
		v, ok := strings.CutPrefix(e.Name(), pn+"-")
		if !ok || e.IsDir() {
			continue
		}
		if v, ok = strings.CutSuffix(v, ".ebuild"); !ok || !ebuild.IsValidVersion(v) || strings.Contains(v, "9999") {
			continue
		}
		meta, ok := ReadMeta(dir, pn, v)
		if !ok {
			continue
		}
		slot, sub, slotOK := meta.Slot(v)
		out = append(out, version{
			pvr: v, path: filepath.Join(dir, e.Name()), slot: slot, sub: sub, slotOK: slotOK,
			body: meta.Body, keyworded: meta.Keyworded(Arch),
		})
	}
	return out, nil
}

// best returns the highest version of vs, which must not be empty.
func best(vs []version) version {
	return slices.MaxFunc(vs, func(a, b version) int { return ebuild.CompareVersions(a.pvr, b.pvr) })
}

// Assess measures every SLOT of overlay/category/pn whose best version lists
// python3_15 against ::gentoo's best visible version in the same SLOT. patched
// is the registry's `patched` text for the package, "" when none.
//
// Overtaken needs no declaration: whatever our copy says about itself, a
// higher ::gentoo version without python3_15 is what Portage installs.
// Redundant does, since only a declared mirror has nothing of its own to lose,
// and so does the content: a declared mirror whose ebuild differs from
// ::gentoo's beyond PYTHON_COMPAT, KEYWORDS and comments (Divergence: against
// ::gentoo's same version when it has one, else against all its ebuilds), or
// whose files/ entries the ebuild uses are not ::gentoo's bytes
// (FilesDiverging), is StateKept, never redundant. dev-debug/rr-5.10.0 adds an
// OpenRC initd ::gentoo's lacks; retiring it would drop the service.
//
// It claims nothing without evidence: a slot it cannot resolve on either side,
// a ::gentoo version without an amd64 keyword or masked by ::gentoo's
// profiles/package.mask, and a slot ::gentoo does not carry are left out.
func Assess(overlay, gentoo, category, pn, patched string) ([]Assessment, error) {
	ours, err := readVersions(overlay, category, pn)
	if err != nil || len(ours) == 0 {
		return nil, err
	}
	theirs, err := readVersions(gentoo, category, pn)
	if err != nil || len(theirs) == 0 {
		return nil, err
	}
	atom := category + "/" + pn
	masks := ReadPackageMask(filepath.Join(gentoo, "profiles", "package.mask"), atom)

	bySlot := map[string][]version{}
	for _, v := range ours {
		if v.slotOK {
			bySlot[v.slot] = append(bySlot[v.slot], v)
		}
	}
	slots := make([]string, 0, len(bySlot))
	for s := range bySlot {
		slots = append(slots, s)
	}
	slices.Sort(slots)

	var out []Assessment
	for _, slot := range slots {
		top := best(bySlot[slot])
		if !ListsTarget(top.body, Target) {
			continue
		}
		var visible []version
		for _, v := range theirs {
			if v.slotOK && v.slot == slot && v.keyworded && !MaskedBy(masks, v.pvr, v.slot, v.sub, true) {
				visible = append(visible, v)
			}
		}
		if len(visible) == 0 {
			continue
		}
		g := best(visible)
		a := Assessment{
			Package: atom, Slot: slot,
			Ours: top.pvr, OursEbuild: top.path,
			Gentoo: g.pvr, GentooEbuild: g.path,
			GentooLists: ListsTarget(g.body, Target),
			Declared:    Declared(top.body, patched),
		}
		cmp := ebuild.CompareVersions(g.pvr, top.pvr)
		switch {
		case cmp > 0 && !a.GentooLists:
			a.State = StateOvertaken
		case cmp >= 0 && a.GentooLists && a.Declared:
			if a.Kept, err = kept(overlay, gentoo, category, pn, top, theirs); err != nil {
				return nil, err
			}
			a.State = StateRedundant
			if a.Kept != "" {
				a.State = StateKept
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// kept is what our top version carries that ::gentoo's ebuilds and files/ do
// not, "" when nothing: the divergence line, then each files/ entry.
func kept(overlay, gentoo, category, pn string, top version, theirs []version) (string, error) {
	var parts []string
	var base []byte
	for _, v := range theirs {
		if v.pvr == top.pvr {
			base = []byte(v.body)
		}
	}
	others, err := EbuildBodies(filepath.Join(gentoo, category, pn))
	if err != nil {
		return "", err
	}
	if line := Divergence([]byte(top.body), base, others); line != "" {
		if base != nil {
			parts = append(parts, fmt.Sprintf("the ebuild differs from ::gentoo's %s at %q", top.pvr, line))
		} else {
			parts = append(parts, fmt.Sprintf("the ebuild has a line no ::gentoo ebuild has: %q", line))
		}
	}
	files, err := FilesDiverging([]byte(top.body), pn, top.pvr,
		filepath.Join(overlay, category, pn, "files"), filepath.Join(gentoo, category, pn, "files"))
	if err != nil {
		return "", err
	}
	for _, f := range files {
		parts = append(parts, "files/"+f)
	}
	return strings.Join(parts, "; "), nil
}

// SlotOf returns the main SLOT of tree/category/pn/pn-pvr.ebuild.
func SlotOf(tree, category, pn, pvr string) (string, bool) {
	meta, ok := ReadMeta(filepath.Join(tree, category, pn), pn, pvr)
	if !ok {
		return "", false
	}
	slot, _, ok := meta.Slot(pvr)
	return slot, ok
}
