package autoupdate

import (
	"bytes"
	"os"
	"path/filepath"
	"sync"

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

// sameVersionMemo holds one sameVersionGentooBody verdict per
// package+current+new version. One check derives a candidate's body up to four
// times — the proof digest (stagedInputsFor), the staged tree
// (prepareInStagingTree), and once per batch member that stages it as a
// sibling — and each derivation re-read both trees, re-ran the re-mirror and
// logged the same INFO line again. The inputs cannot change inside a run: the
// overlay stays byte-identical while gates run, ::gentoo is a fixed snapshot,
// and a promotion changes the current version, hence the key.
type sameVersionMemo struct {
	mu   sync.Mutex
	seen map[string]sameVersionVerdict
}

type sameVersionVerdict struct {
	body []byte
	ok   bool
}

// sameVersionGentooBody rebuilds the candidate from ::gentoo's ebuild of
// newVersion, and reports false, logging why, when ::gentoo has no such
// ebuild or our copy carries more than remirrorBody can replay. Each verdict
// is derived and logged once per run; a caller gets its own copy of the body.
func (a *Applier) sameVersionGentooBody(pkg, currentVersion, newVersion string) ([]byte, bool) {
	m := a.sameVersion
	if m == nil {
		// An Applier built as a literal (tests) has no memo; derive every time.
		return a.deriveSameVersionGentooBody(pkg, currentVersion, newVersion)
	}
	key := pkg + "\x00" + currentVersion + "\x00" + newVersion
	m.mu.Lock()
	defer m.mu.Unlock()
	v, hit := m.seen[key]
	if !hit {
		v.body, v.ok = a.deriveSameVersionGentooBody(pkg, currentVersion, newVersion)
		if m.seen == nil {
			m.seen = map[string]sameVersionVerdict{}
		}
		m.seen[key] = v
	}
	return bytes.Clone(v.body), v.ok
}

// deriveSameVersionGentooBody is sameVersionGentooBody without the memo.
func (a *Applier) deriveSameVersionGentooBody(pkg, currentVersion, newVersion string) ([]byte, bool) {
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
