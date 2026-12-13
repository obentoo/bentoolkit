package autoupdate

import (
	"os"
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
)

// candidateBody returns the bytes a candidate is staged or published with.
//
//   - A re-mirror is ::gentoo's newer ebuild rebuilt (remirrorBody); a refusal
//     is returned, as it always was.
//   - When ::gentoo already carries newVersion and our copy diverges from it in
//     nothing beyond PYTHON_COMPAT, KEYWORDS and comments, the candidate is
//     ::gentoo's ebuild rebuilt the same way, and update.FromGentoo is set. On
//     2026-12-12 every gst-plugins-* 1.28.10 bump was our 1.28.9 renamed:
//     stable KEYWORDS carried forward, and gst-plugins-good missed the test fix
//     and orc floor ::gentoo had put into its own 1.28.10.
//   - Otherwise ours, our current ebuild, is carried forward as before.
func (a *Applier) candidateBody(pkg, currentVersion, newVersion string, update *PendingUpdate, ours []byte) ([]byte, error) {
	if update != nil && update.Remirror {
		return a.remirrorBody(pkg, currentVersion, newVersion)
	}
	if body, ok := a.sameVersionGentooBody(pkg, currentVersion, newVersion); ok {
		if update != nil {
			update.FromGentoo = true
		}
		return body, nil
	}
	return ours, nil
}

// sameVersionGentooBody rebuilds the candidate from ::gentoo's ebuild of
// newVersion, and reports false, logging why, when ::gentoo has no such
// ebuild or our copy carries more than remirrorBody can replay.
func (a *Applier) sameVersionGentooBody(pkg, currentVersion, newVersion string) ([]byte, bool) {
	if a.gentooPath == "" {
		return nil, false
	}
	category, pn, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil, false
	}
	theirs := filepath.Join(a.gentooPath, category, pn, pn+"-"+newVersion+".ebuild")
	if _, err := os.Stat(theirs); err != nil {
		return nil, false
	}
	body, err := a.remirrorBody(pkg, currentVersion, newVersion)
	if err != nil {
		a.logger().Info("candidate carried forward from our ebuild: ::gentoo ships the same version, but our copy cannot be rebuilt from it",
			"package", pkg, "version", newVersion, "gentoo_ebuild", theirs, "reason", err)
		return nil, false
	}
	a.logger().Info("candidate rebuilt from ::gentoo's ebuild of the same version",
		"package", pkg, "version", newVersion, "gentoo_ebuild", theirs)
	return body, true
}
