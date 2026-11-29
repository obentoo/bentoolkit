package overlay

import (
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// compareArch is the keyword a ::gentoo version must carry, stable or testing,
// to count as something ::gentoo SHIPS. The overlay is amd64-only by policy
// (its KEYWORDS are "~amd64"), so a version that is not keyworded there is not
// one any user of the overlay could have installed from ::gentoo instead.
const compareArch = "amd64"

// comparableRemoteVersions narrows ::gentoo's version list to the versions the
// overlay's latest one can honestly be measured against. Before it existed the
// comparison took ::gentoo's newest version, full stop, and every one of these
// read as "::gentoo moved ahead" (2026-11-05, 18 of 19 "needs rebase" rows):
//
//   - a version with no amd64 keyword: unkeyworded snapshots (llvm 24 _pre,
//     gcc 17 _p), a revision ::gentoo has not keyworded yet (glibc -r5), a
//     live ebuild the "9999" filter misses (mirrorselect-9998);
//   - a version in ANOTHER main SLOT: atkmm 2.36 next to our atkmm:0 2.28 is a
//     second package, not a newer copy of ours;
//   - a version ::gentoo masks in profiles/package.mask (eigen:3/5.0).
//
// It reads both trees in place and never fails: anything it cannot read or
// resolve counts in the version's FAVOUR, so the narrowing can only remove a
// version it has positive evidence against. If nothing survives, the original
// list comes back unchanged — the old behaviour, never an invented "not in
// remote".
func comparableRemoteVersions(versions []string, localDir, pkg, localVersion, remoteDir string) []string {
	localSlot, localOK := ebuildMainSlot(localDir, pkg, localVersion)
	masks := mirror.ReadPackageMask(filepath.Join(filepath.Dir(filepath.Dir(remoteDir)), "profiles", "package.mask"),
		filepath.Base(filepath.Dir(remoteDir))+"/"+pkg)

	kept := make([]string, 0, len(versions))
	for _, v := range versions {
		meta, ok := mirror.ReadMeta(remoteDir, pkg, v)
		if !ok {
			kept = append(kept, v)
			continue
		}
		if !meta.Keyworded(compareArch) {
			continue
		}
		slot, sub, slotOK := meta.Slot(v)
		if localOK && slotOK && slot != localSlot {
			continue
		}
		if mirror.MaskedBy(masks, v, slot, sub, slotOK) {
			continue
		}
		kept = append(kept, v)
	}
	if len(kept) == 0 {
		return versions
	}
	return kept
}

// ebuildMainSlot resolves the main SLOT of pkgDir/pkg-version.ebuild.
func ebuildMainSlot(pkgDir, pkg, version string) (string, bool) {
	meta, ok := mirror.ReadMeta(pkgDir, pkg, version)
	if !ok {
		return "", false
	}
	slot, _, ok := meta.Slot(version)
	return slot, ok
}
