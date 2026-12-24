package mirror

import (
	"crypto/md5" // #nosec G501 -- md5-cache's own _md5_ field, a freshness check, not security
	"encoding/hex"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// keywordsRe finds every uncommented KEYWORDS assignment; a quoted value may
// span lines. A "#KEYWORDS=" line — ::gentoo's way of unkeywording a revision —
// does not match, because only blanks may precede the name.
var keywordsRe = regexp.MustCompile(`(?m)^[ \t]*KEYWORDS=("[^"]*"|'[^']*'|\S*)`)

// KeywordedFor reports whether any KEYWORDS assignment names arch, stable or
// testing. An ebuild with no assignment at all is unkeyworded.
func KeywordedFor(body, arch string) bool {
	return hasKeyword(body, arch, "~"+arch)
}

// hasKeyword reports whether any KEYWORDS assignment names one of keywords.
func hasKeyword(body string, keywords ...string) bool {
	for _, m := range keywordsRe.FindAllStringSubmatch(body, -1) {
		for _, kw := range strings.Fields(strings.Trim(m[1], `"'`)) {
			if slices.Contains(keywords, kw) {
				return true
			}
		}
	}
	return false
}

var slotRe = regexp.MustCompile(`(?m)^[ \t]*SLOT=("[^"]*"|'[^']*'|\S*)`)

// Meta is what a version comparison needs from one ebuild: its text and, when
// the tree's md5-cache holds a fresh entry for it, the SLOT and KEYWORDS
// Portage computed. The cache is what covers a SLOT the text cannot resolve
// without bash — automake's SLOT="${MANGLED_SLOT}".
type Meta struct {
	Body string
	// cache holds the md5-cache entry's KEY=value lines; nil when there is no
	// entry or its _md5_ does not match the ebuild, so a stale entry never
	// outranks the text.
	cache map[string]string
}

// ReadMeta reads pkgDir/pkg-version.ebuild and its md5-cache entry at
// <tree>/metadata/md5-cache/<category>/<pkg>-<version>, pkgDir being
// <tree>/<category>/<pkg>.
func ReadMeta(pkgDir, pkg, version string) (Meta, bool) {
	text, err := os.ReadFile(filepath.Join(pkgDir, pkg+"-"+version+".ebuild")) //nolint:gosec // G304,G703: built from scanned directory names and the tree's own version list
	if err != nil {
		return Meta{}, false
	}
	meta := Meta{Body: string(text)}
	tree, category := filepath.Dir(filepath.Dir(pkgDir)), filepath.Base(filepath.Dir(pkgDir))
	entry, err := os.ReadFile(filepath.Join(tree, "metadata", "md5-cache", category, pkg+"-"+version)) //nolint:gosec // G304,G703: the tree's own metadata directory
	if err != nil {
		return meta, true
	}
	cache := map[string]string{}
	for line := range strings.SplitSeq(string(entry), "\n") {
		if k, v, found := strings.Cut(line, "="); found {
			cache[k] = v
		}
	}
	sum := md5.Sum(text) // #nosec G401 -- compared with md5-cache's _md5_, a freshness check
	if cache["_md5_"] == hex.EncodeToString(sum[:]) {
		meta.cache = cache
	}
	return meta, true
}

// Keyworded reports whether the ebuild carries arch, stable or testing.
func (m Meta) Keyworded(arch string) bool {
	return KeywordedFor(m.keywordsText(), arch)
}

// Stable reports whether the ebuild carries arch itself, without the "~".
func (m Meta) Stable(arch string) bool {
	return hasKeyword(m.keywordsText(), arch)
}

// keywordsText is the text that assigns KEYWORDS: the cached value when there
// is one, else the ebuild's own.
func (m Meta) keywordsText() string {
	if kw, ok := m.cache["KEYWORDS"]; ok {
		return "KEYWORDS=\"" + kw + "\""
	}
	return m.Body
}

// Keywords returns the KEYWORDS Portage computed for the ebuild; ok is false
// without a fresh md5-cache entry. The cache leaves the line out when the value
// is empty, so "" with ok true is an unkeyworded ebuild.
func (m Meta) Keywords() (value string, ok bool) {
	if m.cache == nil {
		return "", false
	}
	return m.cache["KEYWORDS"], true
}

// Slot prefers the cached SLOT, which Portage resolved with bash and eclasses,
// over expanding the text.
func (m Meta) Slot(version string) (main, sub string, ok bool) {
	if s := m.cache["SLOT"]; s != "" {
		main, sub, _ = strings.Cut(s, "/")
		return main, sub, true
	}
	return MainSlot(m.Body, version)
}

// MainSlot resolves an ebuild's SLOT into main slot and sub-slot, expanding
// only what needs no bash (see ebuild.ExpandVersionRefs): ${PV}, ${PVR},
// $(ver_cut ...) and one level of indirection through a top-level variable
// built from them. Anything else — a variable an eclass sets (gcc's
// ${GCCMAJOR}, llvm's ${LLVM_MAJOR}), a SLOT the ebuild never assigns — is
// unresolved.
func MainSlot(body, version string) (main, sub string, ok bool) {
	m := slotRe.FindStringSubmatch(body)
	if m == nil {
		return "", "", false
	}
	value, ok := ebuild.ExpandVersionRefs(strings.Trim(m[1], `"'`), body, version)
	if !ok {
		return "", "", false
	}
	main, sub, _ = strings.Cut(value, "/")
	return main, sub, true
}

// StripRevision turns "1.2-r3" into "1.2", the ${PV} of the ebuild.
func StripRevision(version string) string {
	if i := strings.LastIndex(version, "-r"); i > 0 {
		if _, err := strconv.Atoi(version[i+2:]); err == nil {
			return version[:i]
		}
	}
	return version
}

// MaskAtom is one package.mask line about one package. An empty Op masks
// every version; Slot and Sub are empty when the line names none.
type MaskAtom struct {
	Op, Version string
	Glob        bool
	Slot, Sub   string
}

// ReadPackageMask returns the lines of path (a file, or a directory of them)
// that name atom. A line it cannot parse is dropped: an unparsed mask masks
// nothing, which keeps the version a candidate.
func ReadPackageMask(path, atom string) []MaskAtom {
	var texts []string
	if entries, err := os.ReadDir(path); err == nil {
		for _, e := range entries {
			if b, err := os.ReadFile(filepath.Join(path, e.Name())); err == nil { // #nosec G304 -- the tree's own profiles directory
				texts = append(texts, string(b))
			}
		}
	} else if b, err := os.ReadFile(path); err == nil { // #nosec G304 -- the tree's own profiles directory
		texts = append(texts, string(b))
	}

	var out []MaskAtom
	for _, text := range texts {
		for line := range strings.SplitSeq(text, "\n") {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") || !strings.Contains(line, atom) {
				continue
			}
			if a, ok := ParseMaskAtom(line, atom); ok {
				out = append(out, a)
			}
		}
	}
	return out
}

// ParseMaskAtom parses one package.mask line about atom; ok is false for a
// line about another package or one it cannot read.
func ParseMaskAtom(line, atom string) (MaskAtom, bool) {
	var a MaskAtom
	line, _, _ = strings.Cut(line, "::")
	for _, op := range []string{">=", "<=", "=", "~", ">", "<"} {
		if strings.HasPrefix(line, op) {
			a.Op, line = op, line[len(op):]
			break
		}
	}
	line, slot, hasSlot := strings.Cut(line, ":")
	if hasSlot {
		a.Slot, a.Sub, _ = strings.Cut(slot, "/")
	}
	if a.Op == "" {
		return a, line == atom
	}
	if !strings.HasPrefix(line, atom+"-") {
		return a, false
	}
	a.Version = line[len(atom)+1:]
	if a.Op == "=" && strings.HasSuffix(a.Version, "*") {
		a.Glob, a.Version = true, strings.TrimSuffix(a.Version, "*")
	}
	if a.Version == "" || a.Version[0] < '0' || a.Version[0] > '9' {
		return a, false
	}
	return a, true
}

// MaskedBy reports whether any of masks covers version v in slot/sub. A line
// that names a slot the version's could not be resolved against covers nothing.
func MaskedBy(masks []MaskAtom, v, slot, sub string, slotOK bool) bool {
	for _, m := range masks {
		if m.Slot != "" && (!slotOK || m.Slot != slot || (m.Sub != "" && m.Sub != sub)) {
			continue
		}
		if maskVersionMatches(m, v) {
			return true
		}
	}
	return false
}

func maskVersionMatches(m MaskAtom, v string) bool {
	if m.Op == "" {
		return true
	}
	if m.Glob {
		return strings.HasPrefix(v, m.Version)
	}
	if m.Op == "~" {
		return ebuild.CompareVersions(StripRevision(v), m.Version) == 0
	}
	cmp := ebuild.CompareVersions(v, m.Version)
	switch m.Op {
	case "=":
		return cmp == 0
	case ">=":
		return cmp >= 0
	case "<=":
		return cmp <= 0
	case ">":
		return cmp > 0
	case "<":
		return cmp < 0
	}
	return false
}
