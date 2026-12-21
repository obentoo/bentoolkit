package mirror

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// exitRe matches the exit condition a registry `patched` text records, up to
// the end of its sentence. Anything between the condition and the full stop
// ("with Signalsmith handled", ", unless …") is a term only a person can
// judge, and makes the whole condition unreadable here.
var exitRe = regexp.MustCompile(`\bonce (?:::gentoo|it) (?:ships|carries|lists|has) ` +
	`(?:>=\s*(\d+(?:\.\d+)*[a-z]?(?:_(?:alpha|beta|pre|rc|p)\d*)*(?:-r\d+)?)|the version carried here|the current version|this version)` +
	`( (?:with|listing) ` + Target + `)?(?:\.(?:\s|$)|$)`)

// ExitCondition is what a registry `patched` text says ::gentoo must ship
// before our copy goes away.
type ExitCondition struct {
	// AtLeast is the version named, "" for "the version carried here".
	AtLeast string
	// NeedsTarget reports whether ::gentoo must also list python3_15.
	NeedsTarget bool
	// Text is the condition as written, for the report.
	Text string
}

// ParseExitCondition reads the first exit condition in patched that names a
// version and nothing a program cannot check. ok is false when there is none.
// "once ::gentoo lists python3_15" alone is not one: Assess measures it.
func ParseExitCondition(patched string) (ExitCondition, bool) {
	m := exitRe.FindStringSubmatch(strings.Join(strings.Fields(patched), " "))
	if m == nil {
		return ExitCondition{}, false
	}
	return ExitCondition{
		AtLeast: m[1], NeedsTarget: m[2] != "",
		Text: strings.TrimSuffix(strings.TrimSpace(m[0]), "."),
	}, true
}

// ExitMet is a recorded exit condition ::gentoo now meets.
type ExitMet struct {
	Condition ExitCondition
	// Ours is the version the condition was read for, Gentoo the ::gentoo
	// version that meets it, and Slot the main SLOT both are in.
	Ours, Gentoo, Slot string
}

// Detail is the finding in one English sentence.
func (e ExitMet) Detail(atom string) string {
	return fmt.Sprintf("exit condition met: the registry keeps this copy until %q, and ::gentoo now ships %s-%s (SLOT %s, ours is %s); compare the two and retire the copy unless something of ours remains",
		strings.TrimPrefix(e.Condition.Text, "once "), atom, e.Gentoo, e.Slot, e.Ours)
}

// CheckExit reports whether ::gentoo meets the exit condition patched records
// for overlay/category/pn-ours; nil when it does not or nothing can be said.
//
// ::gentoo meets it with its best amd64-keyworded, unmasked version in our
// SLOT, which must also not be below ours: retiring a copy that is ahead would
// downgrade its users.
func CheckExit(overlay, gentoo, category, pn, ours, patched string) (*ExitMet, error) {
	cond, ok := ParseExitCondition(patched)
	if !ok {
		return nil, nil
	}
	slot, ok := SlotOf(overlay, category, pn, ours)
	if !ok {
		return nil, nil
	}
	theirs, err := readVersions(gentoo, category, pn)
	if err != nil {
		return nil, err
	}
	masks := ReadPackageMask(filepath.Join(gentoo, "profiles", "package.mask"), category+"/"+pn)
	visible := visibleIn(theirs, masks, slot)
	if len(visible) == 0 {
		return nil, nil
	}
	g := best(visible)
	if ebuild.CompareVersions(g.pvr, ours) < 0 ||
		(cond.AtLeast != "" && ebuild.CompareVersions(g.pvr, cond.AtLeast) < 0) ||
		(cond.NeedsTarget && !ListsTarget(g.body, Target)) {
		return nil, nil
	}
	return &ExitMet{Condition: cond, Ours: ours, Gentoo: g.pvr, Slot: slot}, nil
}

// visibleIn returns the versions of vs in slot a user could install: keyworded
// for Arch and not masked.
func visibleIn(vs []version, masks []MaskAtom, slot string) []version {
	var out []version
	for _, v := range vs {
		if v.slotOK && v.slot == slot && v.keyworded && !MaskedBy(masks, v.pvr, v.slot, v.sub, true) {
			out = append(out, v)
		}
	}
	return out
}
