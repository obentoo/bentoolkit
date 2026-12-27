package main

import (
	"fmt"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/output"
)

// reportMasterMasks warns, after a check's report, about the overlay's ebuilds
// that a package.mask entry of ::gentoo hides from every host. only narrows it
// to one registry key's package, "" reports the whole overlay. It is
// best-effort like reportMirrors: a scan that fails is logged, and the check's
// exit code is never touched.
func (ar *autoupdateRun) reportMasterMasks(overlayPath, only string) {
	found, err := autoupdate.FindMasterMasks(overlayPath, gentooRepoPath())
	if err != nil {
		ar.log().Warn("the overlay's ebuilds could not be compared with ::gentoo's package.mask", "err", err)
		return
	}
	found = autoupdate.MasterMasksOf(found, only)
	for _, m := range found {
		ar.log().Warn("an ebuild of the overlay is hidden by a mask of ::gentoo",
			"package", m.Package, "versions", m.Versions, "mask", m.Mask, "file", m.File)
	}
	if quiet || len(found) == 0 {
		return
	}
	fmt.Println()
	output.Warning.Printf(i18n.TCount("%d mask(s) of ::gentoo hide ebuilds of this overlay, because its package.mask applies here too: nobody can install these versions. To keep shipping one, add its atom to profiles/package.unmask; to follow ::gentoo, mask or drop it", len(found))+"\n", len(found))
	for _, m := range found {
		output.Warning.Printf("  "+i18n.T("%s %s — masked by %s (%s)")+"\n", m.Package, strings.Join(m.Versions, ", "), m.Mask, m.File)
	}
}
