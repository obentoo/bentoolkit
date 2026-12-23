package ebuild

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// filesdirRefRe is a ${FILESDIR} path: "${FILESDIR}"/${PN}-1.0-fix.patch,
// $FILESDIR/foo.conf, "${FILESDIR}/${P}-x.patch".
var filesdirRefRe = regexp.MustCompile(`\$\{?FILESDIR\}?"?/([^"'\s;|&)]+)`)

// distdirRefRe is the same for a ${DISTDIR} path.
var distdirRefRe = regexp.MustCompile(`\$\{?DISTDIR\}?"?/([^"'\s;|&)]+)`)

// FilesRefs lists, once each and in order, the names under files/ that body
// references at version pvr of pn, leaving out a reference only bash could
// expand and one that would leave files/.
func FilesRefs(body []byte, pn, pvr string) []string { return pathRefs(filesdirRefRe, body, pn, pvr) }

// DistRefs is FilesRefs for the distfiles body names under ${DISTDIR}.
func DistRefs(body []byte, pn, pvr string) []string { return pathRefs(distdirRefRe, body, pn, pvr) }

func pathRefs(ref *regexp.Regexp, body []byte, pn, pvr string) []string {
	pv := stripRevisionSuffix(pvr)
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
	for _, m := range ref.FindAllSubmatch(body, -1) {
		rel := filepath.Clean(vars.Replace(strings.Trim(string(m[1]), `"'`)))
		if strings.ContainsAny(rel, "$`*?[") || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) || slices.Contains(out, rel) {
			continue
		}
		out = append(out, rel)
	}
	return out
}
