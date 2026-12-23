package overlay

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/gentoo/keywords"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// mirrorHeaderMarker is the header a ::gentoo mirror carries in this overlay.
const mirrorHeaderMarker = "Mirrored from ::gentoo"

// mirrorRevisionRe is a -rN revision suffix: versions are compared without
// it, so our 1.0-r1 is ::gentoo's 1.0 and ::gentoo's 1.1-r1 carries our 1.1.
var mirrorRevisionRe = regexp.MustCompile(`-r[0-9]+$`)

// MirrorAhead is an overlay version ::gentoo does not carry, of a package
// ::gentoo does carry, that is still shaped as a ::gentoo mirror: a bump past
// ::gentoo that kept ::gentoo's keywords or its mirror header.
type MirrorAhead struct {
	Version string
	// Keywords is true when KEYWORDS promises anything beyond ~amd64, the
	// overlay baseline; see baselineKeywords for a value the text leaves open.
	Keywords bool
	// Header is true when the ebuild text carries the mirror header.
	Header bool
}

// mirrorAheadVersions lists the versions of pkg that are ahead of ::gentoo
// but still shaped as mirrors. It needs ::gentoo's package directory on disk,
// so an API-only provider yields nothing; so does a package ::gentoo does not
// carry, which is overlay-only and was never a mirror.
func mirrorAheadVersions(pkg repo.PackageInfo, prov provider.Provider, overlayPath string) []MirrorAhead {
	dirProv, ok := prov.(provider.PackageDirProvider)
	if overlayPath == "" || !ok {
		return nil
	}
	upstreamDir, err := dirProv.LocalPackagePath(pkg.Category, pkg.Package)
	if err != nil {
		return nil
	}
	carried := carriedBaseVersions(upstreamDir, pkg.Package)
	if len(carried) == 0 {
		return nil
	}
	var out []MirrorAhead
	for _, v := range pkg.Versions {
		base := mirrorRevisionRe.ReplaceAllString(v, "")
		if carried[base] || strings.HasSuffix(base, "9999") {
			continue
		}
		meta, ok := mirror.ReadMeta(filepath.Join(overlayPath, pkg.Category, pkg.Package), pkg.Package, v)
		if !ok {
			continue
		}
		m := MirrorAhead{
			Version:  v,
			Keywords: !baselineKeywords(meta),
			Header:   strings.Contains(meta.Body, mirrorHeaderMarker),
		}
		if m.Keywords || m.Header {
			out = append(out, m)
		}
	}
	return out
}

// baselineKeywords reports whether an ebuild promises no more than ~amd64. The
// text answers when it assigns KEYWORDS once. One that assigns it in several
// branches, as espeak-ng does for a snapshot and a release, is judged by the
// value Portage cached; without a fresh cache entry it does not count as
// baseline. An ebuild with no assignment promises nothing.
func baselineKeywords(meta mirror.Meta) bool {
	value, singleLine, present := keywords.Read([]byte(meta.Body))
	if !present {
		return true
	}
	if !singleLine {
		cached, ok := meta.Keywords()
		if !ok {
			return false
		}
		value = cached
	}
	return keywords.IsAmd64TestingOnly(value)
}

// carriedBaseVersions reads the versions, without -rN, of the ebuilds in a
// ::gentoo package directory. A directory that cannot be read carries none.
func carriedBaseVersions(dir, pn string) map[string]bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	carried := make(map[string]bool, len(entries))
	for _, e := range entries {
		v, ok := strings.CutPrefix(e.Name(), pn+"-")
		if !ok || e.IsDir() {
			continue
		}
		v, ok = strings.CutSuffix(v, ".ebuild")
		if !ok || v == "" || v[0] < '0' || v[0] > '9' {
			continue
		}
		carried[mirrorRevisionRe.ReplaceAllString(v, "")] = true
	}
	return carried
}

// mirrorAheadFindings turns every result's MirrorAhead entries into findings.
// They are findings only: nothing that decides a verdict reads them.
//
// The finding for the version the row shows (LocalVersion) comes first: the
// report puts a package's first finding on its row and the rest under the
// table, and the overlay scan lists versions in directory order, so a row
// showing calibre 9.20.0 used to carry the 9.19.0 sentence.
func mirrorAheadFindings(results []CompareResult) []Finding {
	var out []Finding
	for _, r := range results {
		for _, m := range shownVersionFirst(r.MirrorAhead, r.LocalVersion) {
			var conds []string
			if m.Keywords {
				conds = append(conds, "its KEYWORDS is not the ~amd64 baseline")
			}
			if m.Header {
				conds = append(conds, "it still carries the \""+mirrorHeaderMarker+"\" header")
			}
			subject := "version " + m.Version
			if r.LocalVersion != "" && m.Version != r.LocalVersion {
				// The row's columns show the newest version; a sentence about
				// another one says so, or it reads as being about the one shown.
				subject = fmt.Sprintf("older version %s (newest: %s)", m.Version, r.LocalVersion)
			}
			out = append(out, Finding{
				Kind:    FindingMirrorAhead,
				Atom:    r.Category + "/" + r.Package,
				Version: m.Version,
				Detail: fmt.Sprintf("%s is ahead of ::gentoo but still shaped as a mirror: %s",
					subject, strings.Join(conds, ", and ")),
			})
		}
	}
	return out
}

// shownVersionFirst returns entries with the one for shown moved to the front,
// the others keeping their order. The input is never modified.
func shownVersionFirst(entries []MirrorAhead, shown string) []MirrorAhead {
	for i, m := range entries {
		if m.Version != shown || i == 0 {
			continue
		}
		out := make([]MirrorAhead, 0, len(entries))
		out = append(out, m)
		out = append(out, entries[:i]...)
		return append(out, entries[i+1:]...)
	}
	return entries
}
