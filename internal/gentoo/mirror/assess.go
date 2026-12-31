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
	// profile loses the package, unless the guard masks it (Assessment.Guarded).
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
	// StateUnattributed means ::gentoo lists python3_15 above our version and
	// no longer carries the version we mirrored, and our copy has a line or a
	// files/ entry none of ::gentoo's ebuilds has. Without the base nobody can
	// tell our divergence from ::gentoo's own later edit, so neither "kept"
	// nor "redundant" is claimed (Assessment.Unattributed).
	StateUnattributed
	// StateStale means both sides carry the same version, ::gentoo's without
	// python3_15, and ::gentoo edited its ebuild after we copied it
	// (Assessment.Stale): the mirror is needed, and it lacks that edit.
	StateStale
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
	case StateUnattributed:
		return "unattributed"
	case StateStale:
		return "stale"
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
	// Guarded is, for StateOvertaken, whether the overlay's mirror guard masks
	// ::gentoo's version, so Portage stays on ours until it is re-derived.
	Guarded bool
	// Kept is, for StateKept, what our copy carries that ::gentoo's does not,
	// in one English phrase.
	Kept string
	// Unattributed is, for StateUnattributed, what our copy has that no
	// ::gentoo ebuild has, in one English phrase: evidence, not a divergence.
	Unattributed string
	// Stale is, for StateStale, how ::gentoo's ebuild and the files/ entries
	// ours uses differ from our copy, in one English phrase.
	Stale string
	// PythonOnlyTags reports whether the ebuild's BENTOO-DIVERGENCE tags
	// exist and declare nothing beyond the python target. With
	// StateUnattributed it makes the mirror a retire candidate, and with
	// StateStale it makes the difference ::gentoo's.
	PythonOnlyTags bool
	// Acknowledged is, for StateKept, whether the ebuild's header and tags
	// already say python3_15 is no longer its reason (Acknowledges): the
	// notice then informs and asks for no edit.
	Acknowledged bool
}

// Detail is the assessment in one English sentence, for logs and reports.
func (a Assessment) Detail() string {
	switch a.State {
	case StateOvertaken:
		if a.Guarded {
			return fmt.Sprintf("overtaken by ::gentoo: %s-%s (SLOT %s) has no %s and is above our mirror %s; the mirror guard masks it, so users stay on ours and miss ::gentoo's changes, security fixes included, until the mirror is redone",
				a.Package, a.Gentoo, a.Slot, Target, a.Ours)
		}
		return fmt.Sprintf("overtaken by ::gentoo: %s-%s (SLOT %s) has no %s and is above our mirror %s, so Portage picks it and a %s profile loses the package",
			a.Package, a.Gentoo, a.Slot, Target, a.Ours, Target)
	case StateRedundant:
		return fmt.Sprintf("redundant: ::gentoo's %s-%s (SLOT %s) already lists %s at or above our mirror %s, so the mirror can be retired",
			a.Package, a.Gentoo, a.Slot, Target, a.Ours)
	case StateKept:
		if a.Acknowledged {
			return fmt.Sprintf("kept: %s now in ::gentoo (%s-%s, SLOT %s, at or above our %s); the mirror is kept for: %s; its header and BENTOO-DIVERGENCE tags already say so",
				Target, a.Package, a.Gentoo, a.Slot, a.Ours, a.Kept)
		}
		return fmt.Sprintf("kept: %s now in ::gentoo (%s-%s, SLOT %s, at or above our %s); the mirror is kept for: %s; update its header and BENTOO-DIVERGENCE tags",
			Target, a.Package, a.Gentoo, a.Slot, a.Ours, a.Kept)
	case StateUnattributed:
		advice := "cannot tell whose change that is: compare our copy with that ebuild, then retire the mirror if nothing of ours remains or re-derive it from that ebuild"
		if a.PythonOnlyTags {
			advice = "our BENTOO-DIVERGENCE tags declare only the " + Target + " change, so the difference is ::gentoo's own later edit unless the tags are wrong: retire candidate, compare our copy with that ebuild before retiring the mirror"
		}
		return fmt.Sprintf("unattributed: %s now in ::gentoo (%s-%s, SLOT %s, above our %s), and ::gentoo no longer carries %s-%s, the version we mirrored: %s; %s",
			Target, a.Package, a.Gentoo, a.Slot, a.Ours, a.Package[strings.IndexByte(a.Package, '/')+1:], a.Ours, a.Unattributed, advice)
	case StateStale:
		return a.staleDetail()
	case StateCurrent:
	}
	return fmt.Sprintf("current: our mirror %s-%s (SLOT %s) is ahead of ::gentoo's %s", a.Package, a.Ours, a.Slot, a.Gentoo)
}

// version is one ebuild of a package directory with its resolved main SLOT.
type version struct {
	pvr, path, slot, sub string
	body                 string
	slotOK               bool
	// keyworded is Arch, stable or testing; stable is Arch without the "~".
	keyworded, stable bool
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
			body: meta.Body, keyworded: meta.Keyworded(Arch), stable: meta.Stable(Arch),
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
// OpenRC initd ::gentoo's lacks; retiring it would drop the service. The same
// content read makes a declared mirror of ::gentoo's very version, still without
// python3_15 there, StateStale (staleness).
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
		visible := visibleIn(theirs, masks, slot)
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
			if a.Guarded, err = guardMasks(overlay, atom, slot, g.pvr); err != nil {
				return nil, err
			}
		case cmp >= 0 && a.GentooLists && a.Declared:
			k, err := kept(overlay, gentoo, category, pn, top, theirs)
			if err != nil {
				return nil, err
			}
			classifyCaughtUp(&a, top, pn, k)
		case cmp == 0 && a.Declared:
			if a.Stale, err = staleness(overlay, gentoo, category, pn, top, g); err != nil {
				return nil, err
			}
			if a.Stale != "" {
				a.State = StateStale
				_, a.PythonOnlyTags = declaredBeyondTarget(top.body)
			}
		}
		out = append(out, a)
	}
	return out, nil
}

// classifyCaughtUp sets the state of a declared mirror ::gentoo caught up
// with, from what our top version still carries (k).
//
// Kept needs the difference to be ours: ::gentoo still carries our version to
// compare with, or a BENTOO-DIVERGENCE tag declares more than the python
// target. With the base gone and no such tag it is unattributed:
// sys-auth/polkit-128 was a pure mirror whose old lines ::gentoo's 128-r1
// rewrote, and calling them our divergence kept a mirror that had none.
func classifyCaughtUp(a *Assessment, top version, pn string, k keptDivergence) {
	declared, pythonOnly := declaredBeyondTarget(top.body)
	switch {
	case k.differs == "":
		a.State = StateRedundant
	case k.hasBase:
		a.State, a.Kept = StateKept, k.differs
	case declared != "":
		a.State = StateKept
		a.Kept = fmt.Sprintf("the ebuild declares a divergence beyond PYTHON_COMPAT (%q); %s", declared, k.differs)
	default:
		a.State, a.Unattributed, a.PythonOnlyTags = StateUnattributed, k.differs, pythonOnly
	}
	if a.State == StateKept {
		a.Acknowledged = Acknowledges(top.body, pn, top.pvr, k.line, k.files)
	}
}

// declaredBeyondTarget reads the ebuild's BENTOO-DIVERGENCE tags: beyond is
// the first one that declares more than the python target, "" when none does,
// and pythonOnly reports that tags exist and every one is about that target.
func declaredBeyondTarget(body string) (beyond string, pythonOnly bool) {
	tags := DivergenceTags(body)
	for _, tag := range tags {
		if !pythonOnlyTag(tag) {
			return tag, false
		}
	}
	return "", len(tags) > 0
}

// keptDivergence is what our top version carries that ::gentoo's ebuilds and
// files/ do not. differs phrases it, "" when nothing: the divergence line, then
// each files/ entry. line and files are the same divergence unphrased, for
// Acknowledges. hasBase reports whether ::gentoo still carries our exact
// version: only then is the difference known to be ours and not ::gentoo's
// edit of a later version.
type keptDivergence struct {
	differs, line string
	files         []string
	hasBase       bool
}

// kept measures top's keptDivergence.
func kept(overlay, gentoo, category, pn string, top version, theirs []version) (keptDivergence, error) {
	var parts []string
	var k keptDivergence
	var base []byte
	for _, v := range theirs {
		if v.pvr == top.pvr {
			base = []byte(v.body)
		}
	}
	others, err := EbuildBodies(filepath.Join(gentoo, category, pn))
	if err != nil {
		return k, err
	}
	if line := Divergence([]byte(top.body), base, others); line != "" {
		k.line = line
		if base != nil {
			parts = append(parts, fmt.Sprintf("the ebuild differs from ::gentoo's %s at %q", top.pvr, line))
		} else {
			parts = append(parts, fmt.Sprintf("the ebuild has a line no ::gentoo ebuild has: %q", line))
		}
	}
	files, err := FilesDiverging([]byte(top.body), pn, top.pvr,
		filepath.Join(overlay, category, pn, "files"), filepath.Join(gentoo, category, pn, "files"))
	if err != nil {
		return k, err
	}
	for _, f := range files {
		parts = append(parts, "files/"+f)
		rel, _, _ := strings.Cut(f, " (")
		k.files = append(k.files, rel)
	}
	k.differs, k.hasBase = strings.Join(parts, "; "), base != nil
	return k, nil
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
