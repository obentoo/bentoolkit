package mirror

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// stableUsersRe matches the reason a registry `patched` text gives for a copy
// ::gentoo already passed in ~arch: it is there for the users who accept stable
// keywords only, and what they get from ::gentoo is older.
var stableUsersRe = regexp.MustCompile(`\bfor users of stable keywords\b`)

// StableCopy is a copy the registry keeps for users of stable keywords, measured
// against ::gentoo's versions in our SLOT.
type StableCopy struct {
	// Ours is our version, stable for Arch, and Slot its main SLOT.
	Ours, Slot string
	// Stable is ::gentoo's best stable version, the one those users install
	// without our copy; "" when it has none.
	Stable string
	// Best is ::gentoo's best version, stable or testing.
	Best string
}

// CheckStableCopy measures the copy overlay/category/pn-ours when patched says
// it is kept for users of stable keywords. It returns nil when the text says no
// such thing, and when the claim cannot be true or be read: our ebuild is not
// stable, a SLOT does not resolve, or ::gentoo has no version in ours.
func CheckStableCopy(overlay, gentoo, category, pn, ours, patched string) (*StableCopy, error) {
	if !stableUsersRe.MatchString(strings.Join(strings.Fields(patched), " ")) {
		return nil, nil
	}
	meta, ok := ReadMeta(filepath.Join(overlay, category, pn), pn, ours)
	if !ok || !meta.Stable(Arch) {
		return nil, nil
	}
	slot, _, ok := meta.Slot(ours)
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
	c := &StableCopy{Ours: ours, Slot: slot, Best: best(visible).pvr}
	var stable []version
	for _, v := range visible {
		if v.stable {
			stable = append(stable, v)
		}
	}
	if len(stable) > 0 {
		c.Stable = best(stable).pvr
	}
	return c, nil
}

// Needed reports whether the reason still holds: without our copy, users of
// stable keywords would get an older version, or none.
func (c StableCopy) Needed() bool {
	return c.Stable == "" || ebuild.CompareVersions(c.Stable, c.Ours) < 0
}

// Detail is the finding in one English sentence.
func (c StableCopy) Detail(atom string) string {
	if !c.Needed() {
		return fmt.Sprintf("exit condition met: the registry keeps this copy for users of stable keywords, and ::gentoo now has %s-%s stable (SLOT %s, ours is %s); compare the two and retire the copy unless something of ours remains",
			atom, c.Stable, c.Slot, c.Ours)
	}
	instead := c.Stable
	if instead == "" {
		instead = "no version at all"
	}
	return fmt.Sprintf("kept for users of stable keywords: ::gentoo's %s-%s (SLOT %s) is only ~%s, and without our %s they would get %s",
		atom, c.Best, c.Slot, Arch, c.Ours, instead)
}
