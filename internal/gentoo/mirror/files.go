package mirror

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// FilesNeeded lists the files under ::gentoo's files/ that the ebuild at
// version pvr references and our files/ lacks or holds with other bytes. A
// rebuilt mirror would die in src_prepare on the first, and silently apply our
// stale copy of the second. A reference that expands to something only bash
// can resolve, or to a file ::gentoo does not have either, is not reported:
// the gates read those.
func FilesNeeded(body []byte, pn, pvr, oursFiles, gentooFiles string) ([]string, error) {
	var out []string
	for _, rel := range ebuild.FilesRefs(body, pn, pvr) {
		theirs, err := os.ReadFile(filepath.Join(gentooFiles, rel)) //nolint:gosec // G304: a relative name confined under ::gentoo's files/ (no "..", not absolute)
		if err != nil {
			continue
		}
		ours, err := os.ReadFile(filepath.Join(oursFiles, rel)) //nolint:gosec // G304: the same confined name under our files/
		switch {
		case os.IsNotExist(err):
			out = append(out, rel)
		case err != nil:
			return nil, fmt.Errorf("reading our files/%s to compare it with ::gentoo's: %w", rel, err)
		case !bytes.Equal(ours, theirs):
			out = append(out, rel)
		}
	}
	return out, nil
}

// FilesDiverging is the other direction: the files under our files/ that our
// ebuild at version pvr references and ::gentoo's files/ lacks or holds with
// other bytes, each named with which ("rr-zen_workaround.initd (::gentoo has
// none)"). Retiring the mirror would lose them. A reference our own files/
// cannot satisfy is not reported: the gates read those.
func FilesDiverging(body []byte, pn, pvr, oursFiles, gentooFiles string) ([]string, error) {
	var out []string
	for _, rel := range ebuild.FilesRefs(body, pn, pvr) {
		ours, err := os.ReadFile(filepath.Join(oursFiles, rel)) //nolint:gosec // G304: a relative name confined under our files/ (no "..", not absolute)
		if err != nil {
			continue
		}
		theirs, err := os.ReadFile(filepath.Join(gentooFiles, rel)) //nolint:gosec // G304: the same confined name under ::gentoo's files/
		switch {
		case os.IsNotExist(err):
			out = append(out, rel+" (::gentoo has none)")
		case err != nil:
			return nil, fmt.Errorf("reading ::gentoo's files/%s to compare it with ours: %w", rel, err)
		case !bytes.Equal(ours, theirs):
			out = append(out, rel+" (::gentoo's has other bytes)")
		}
	}
	return out, nil
}
