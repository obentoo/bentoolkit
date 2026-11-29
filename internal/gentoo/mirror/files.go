package mirror

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// filesdirRefRe is a ${FILESDIR} path: "${FILESDIR}"/${PN}-1.0-fix.patch,
// $FILESDIR/foo.conf, "${FILESDIR}/${P}-x.patch".
var filesdirRefRe = regexp.MustCompile(`\$\{?FILESDIR\}?"?/([^"'\s;|&)]+)`)

// FilesNeeded lists the files under ::gentoo's files/ that the ebuild at
// version pvr references and our files/ lacks or holds with other bytes. A
// rebuilt mirror would die in src_prepare on the first, and silently apply our
// stale copy of the second. A reference that expands to something only bash
// can resolve, or to a file ::gentoo does not have either, is not reported:
// the gates read those.
func FilesNeeded(body []byte, pn, pvr, oursFiles, gentooFiles string) ([]string, error) {
	pv := StripRevision(pvr)
	pr := "r0"
	if pv != pvr {
		pr = strings.TrimPrefix(pvr[len(pv):], "-")
	}
	vars := strings.NewReplacer(
		"${PN}", pn, "$PN", pn,
		"${PVR}", pvr, "${PV}", pv, "$PV", pv,
		"${PF}", pn+"-"+pvr, "${P}", pn+"-"+pv, "$P", pn+"-"+pv,
		"${PR}", pr,
	)
	var out []string
	for _, m := range filesdirRefRe.FindAllSubmatch(body, -1) {
		rel := filepath.Clean(vars.Replace(strings.Trim(string(m[1]), `"'`)))
		if strings.ContainsAny(rel, "$`*?[") || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || slices.Contains(out, rel) {
			continue
		}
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
