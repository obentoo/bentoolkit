package autoupdate

import (
	"slices"

	"github.com/obentoo/bentoolkit/internal/autoupdate/buildenv"
	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
)

// environmentOverlay is this host's overlay, for a build environment whose own
// copy lacks a dependency. An overlay without a readable name is none: the
// environment could not register it in the place of its copy.
func (a *Applier) environmentOverlay() buildenv.Overlay {
	name, err := targets.RepoName(a.overlayPath)
	if err != nil {
		a.logger().Warn("the build environment gets no copy of this host's overlay", "overlay", a.overlayPath, "err", err)
		return buildenv.Overlay{}
	}
	return buildenv.Overlay{Name: name, Root: a.overlayPath}
}

// environmentUnmask lists what a build environment accepts although this host's
// overlay masks it, so a mask that asks users to wait does not stop the proof
// the wait is for:
//
//   - the atoms of every profiles/package.mask entry that masks the candidate.
//     The whole entry, because what is masked together is needed together (mdds
//     4, libixion 0.21, liborcus 0.22 and the LibreOffice that links them);
//   - the versions the cooldown holds, as on a host that links
//     .autoupdate/cooldown.unmask.
//
// A dependency masked by hand in an entry that does not name the candidate
// stays masked: no user could install the bump either.
func (a *Applier) environmentUnmask(cand candidatePaths, category, name, version string) ([]string, error) {
	entries, err := overlayMaskEntries(a.overlayPath)
	if err != nil {
		return nil, err
	}
	var atoms []string
	for _, entry := range entries {
		masks := masksAbout(a.overlayPath, entry, category+"/"+name)
		if len(maskedVersions(masks, cand.pkgDir, name, []string{version})) > 0 {
			atoms = append(atoms, entry...)
		}
	}
	var held []string
	for cpv := range a.cooldownHeld() {
		held = append(held, "="+cpv)
	}
	slices.Sort(held)
	return append(atoms, held...), nil
}
