package validate

import (
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

// mainArchive picks the release's own archive among several that carry its
// version: the bundles a package ships beside it (vendored modules, crates,
// dependency tarballs) are set aside, and of per-architecture builds the one
// for goarch is kept. ok is false when that still leaves more than one, or
// none: the caller then declines by name rather than guess.
//
// Between those two steps, a name with no archive extension is set aside when
// another has one (scrcpy-server-v5.1 is a prebuilt binary, 2026-12-13), and
// one plain <pn>-<version>.<ext> wins over names with a suffix part after the
// version (wireplumber-0.5.21-docs.tar.xz, -submodules.zip). When several
// plain names remain, the one named after the package itself, pn, wins:
// app-office/libreoffice 27.2.0.0_beta1 ships libreoffice-27.2.0.0.beta1.tar.xz
// beside libreoffice-help-27.2.0.0.beta1.tar.xz, and both are plain (2026-12-13).
// version is the spelling the names were matched with; an empty pn skips that
// step.
func mainArchive(names []string, version, pn, goarch string) (string, bool) {
	var primary []string
	for _, name := range names {
		if !isBundledDistfile(name) {
			primary = append(primary, name)
		}
	}
	if len(primary) == 1 {
		return primary[0], true
	}
	var archives, plain []string
	for _, name := range primary {
		if hasArchiveExtension(name) {
			archives = append(archives, name)
		}
	}
	if len(archives) == 1 {
		return archives[0], true
	}
	if len(archives) > 1 {
		primary = archives
	}
	for _, name := range primary {
		if isPlainReleaseName(name, version) {
			plain = append(plain, name)
		}
	}
	if len(plain) == 1 {
		return plain[0], true
	}
	if own, ok := namedAfterPackage(plain, version, pn); ok {
		return own, true
	}
	var forHost []string
	for _, name := range primary {
		if arch, found := archOfDistfile(name); found && arch == goarch {
			forHost = append(forHost, name)
		}
	}
	if len(forHost) == 1 {
		return forHost[0], true
	}
	return "", false
}

// sourceArchiveSuffixes are the extensions of a source archive this package
// can read: every tar compression GNU tar detects on its own, and zip (read
// with archive/zip). A bare .gz or .xz is one compressed file, not a tree.
var sourceArchiveSuffixes = []string{
	".tar", ".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tbz", ".tar.xz", ".txz",
	".tar.zst", ".tzst", ".tar.lz", ".tar.lzma", ".tlz", ".tar.lz4", ".zip",
}

// archiveSuffix returns the archive or prebuilt-package extension name ends
// with, in name's own case, or "" when it has none.
func archiveSuffix(name string) string {
	lower := strings.ToLower(name)
	for _, suffix := range sourceArchiveSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return name[len(name)-len(suffix):]
		}
	}
	for _, b := range binaryPackageSuffixes {
		if strings.HasSuffix(lower, b.suffix) {
			return name[len(name)-len(b.suffix):]
		}
	}
	return ""
}

// hasArchiveExtension reports whether name is an archive at all: release
// pages also carry bare executables named after the version.
func hasArchiveExtension(name string) bool { return archiveSuffix(name) != "" }

// isPlainReleaseName reports whether name is <pn>-<version>.<ext>: nothing
// between the version and the archive extension, and the version starting a
// token (after '-', '_' or a 'v' that follows one).
func isPlainReleaseName(name, version string) bool {
	suffix := archiveSuffix(name)
	if suffix == "" || version == "" {
		return false
	}
	before, ok := strings.CutSuffix(strings.TrimSuffix(name, suffix), version)
	if !ok {
		return false
	}
	before = strings.TrimSuffix(before, "v")
	return before == "" || strings.HasSuffix(before, "-") || strings.HasSuffix(before, "_")
}

// namedAfterPackage returns the one plain release name whose part before the
// version is the package name pn, compared without case: <pn>-<version>.<ext>,
// <pn>_<version>.<ext> or <pn>-v<version>.<ext>. ok is false when pn is empty
// or when not exactly one name qualifies.
func namedAfterPackage(plain []string, version, pn string) (string, bool) {
	if pn == "" {
		return "", false
	}
	var own []string
	for _, name := range plain {
		before, ok := strings.CutSuffix(strings.TrimSuffix(name, archiveSuffix(name)), version)
		if !ok {
			continue
		}
		before = strings.TrimSuffix(before, "v")
		before = strings.TrimRight(before, "-_")
		if strings.EqualFold(before, pn) {
			own = append(own, name)
		}
	}
	if len(own) == 1 {
		return own[0], true
	}
	return "", false
}

// bundledDistfileMarkers are the name parts of archives that travel beside a
// release rather than being it. A marker counts when the name goes on with
// its extension (`-vendor.tar.xz`) or with a version of the bundle's own
// (`-node_modules-5.1.0.tar.xz`): sci-ml/localai names its UI tree after the
// release that last changed the lockfile, and reading that tree as a second
// release archive made the options gate decline on 2026-11-30.
var bundledDistfileMarkers = []string{"-vendor", "-crates", "-deps", "-node_modules", "-go-mod"}

// signatureSuffixes are the extensions of detached signatures, checksums and
// attestations published beside a release archive: PyPI's PEP 740
// `.provenance` (amd_debug_tools-0.3.1.tar.gz.provenance, 2026-11-29),
// Sigstore bundles and in-toto statements. Checksum lists published as text
// count by their full suffix, not by `.txt`: net-analyzer/wireshark-5.0.0's
// clear-signed wireshark-5.0.0-signatures.txt made the pick "cannot tell
// which of 2 distfiles" on 2026-12-03, yet a bare `.txt` can be the release
// itself (a word list, a data file), and dropping it would hide the only
// distfile present.
var signatureSuffixes = []string{
	".sig", ".asc", ".sign", ".minisig", ".sha256", ".sha512", ".sha256sum", ".sha512sum",
	".provenance", ".sigstore", ".sigstore.json", ".intoto.jsonl",
	"-signatures.txt", "-checksums.txt", "SHA256SUMS", "SHA512SUMS",
}

// certificateSuffixes are the extensions of a signing certificate (cosign's
// `<archive>.pem`). Unlike a signature, a certificate can be a release of its
// own (a CA bundle's cacert.pem), so it counts only when it follows another
// extension that is not a version part: m-1.0.tar.gz.pem is set aside,
// cacert.pem and cacert-2026.11.01.pem are not.
var certificateSuffixes = []string{".pem", ".crt"}

func isSignatureDistfile(name string) bool {
	for _, suffix := range signatureSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	for _, suffix := range certificateSuffixes {
		base, found := strings.CutSuffix(name, suffix)
		if ext := filepath.Ext(base); found && len(ext) > 1 && unicode.IsLetter(rune(ext[1])) {
			return true
		}
	}
	return false
}

func withoutSignatures(names []string) []string {
	kept := names[:0:0]
	for _, name := range names {
		if !isSignatureDistfile(name) {
			kept = append(kept, name)
		}
	}
	return kept
}

func isBundledDistfile(name string) bool {
	if strings.HasSuffix(name, ".crate") {
		return true
	}
	for _, marker := range bundledDistfileMarkers {
		for rest := name; ; {
			i := strings.Index(rest, marker)
			if i < 0 {
				break
			}
			rest = rest[i+len(marker):]
			if strings.HasPrefix(rest, ".") || (len(rest) > 1 && rest[0] == '-' && unicode.IsDigit(rune(rest[1]))) {
				return true
			}
		}
	}
	return false
}

// distfileArchTokens maps the architecture spellings found in release names to
// Go's GOARCH.
var distfileArchTokens = map[string]string{
	"amd64": "amd64", "x86_64": "amd64", "x64": "amd64",
	"arm64": "arm64", "aarch64": "arm64",
	"i386": "386", "i686": "386", "x86": "386",
	"armv7": "arm", "armhf": "arm",
	"riscv64": "riscv64", "ppc64le": "ppc64le", "s390x": "s390x", "loong64": "loong64",
}

// archOfDistfile reads the architecture a release name was built for, as a
// whole token between separators.
func archOfDistfile(name string) (string, bool) {
	for _, token := range strings.FieldsFunc(name, func(r rune) bool { return r == '-' || r == '_' || r == '.' }) {
		if arch, ok := distfileArchTokens[strings.ToLower(token)]; ok {
			return arch, true
		}
	}
	return "", false
}

var (
	// revisionSuffix is Gentoo's -rN package revision.
	revisionSuffix = regexp.MustCompile(`-r[0-9]+$`)

	// versionInDistfileName matches a version-looking token in a distfile name:
	// a numeric run, optionally dotted and optionally v-prefixed, bounded by a
	// separator or the name's edge on BOTH sides.
	//
	// Both boundaries earn their place, and a commit-hash snapshot shows why.
	// Without the left one, `deadbeefcafe1234.tar.gz` reads as versioned because
	// the hash ends in digits followed by a dot. Without the right one,
	// `pkg-1a2b3c4d.tar.gz` reads as versioned or not depending on whether the
	// hash happens to start with a digit — an answer no operator could predict.
	versionInDistfileName = regexp.MustCompile(`(^|[-_])v?[0-9]+(\.[0-9]+)*([._-]|$)`)
)

// carriesVersion reports whether a distfile's name carries this ebuild's
// version.
//
// The revision is stripped first. `-rN` counts Gentoo-side rebuilds of the SAME
// upstream tarball, so it never appears in the distfile's name; requiring it
// would make every revbumped ebuild in the overlay decline to validate. That is
// a false SKIP, and a gate that skips silently is as useless as one that lies.
func carriesVersion(name, version string) bool {
	for _, spelling := range versionSpellings(revisionSuffix.ReplaceAllString(version, "")) {
		if matchesVersionToken(name, spelling) {
			return true
		}
	}
	return false
}

// versionSpellings is version as Gentoo writes it, then as upstreams write a
// Gentoo suffix in a release name: 27.0.0_pre20261112 is published as
// mesa-27.0.0-pre20261112.tar.gz, 1.0_rc1 as 1.0.rc1 or 1.0rc1. Last, every
// dot as an underscore: dev-libs/boost 1.93.0 is published as
// boost_1_93_0.tar.bz2, and without this spelling its repair's options gate
// declined its own archive on 2026-12-12. Last, _pN as -N (patchLevelSuffix).
func versionSpellings(version string) []string {
	spellings := []string{version}
	if strings.Contains(version, "_") {
		for _, sep := range []string{"-", ".", ""} {
			spellings = append(spellings, strings.ReplaceAll(version, "_", sep))
		}
	}
	if strings.Contains(version, ".") {
		spellings = append(spellings, strings.ReplaceAll(version, ".", "_"))
	}
	if m := patchLevelSuffix.FindStringSubmatch(version); m != nil {
		spellings = append(spellings, m[1]+"-"+m[2])
	}
	return spellings
}

// bareSuffix is a Gentoo version suffix without a number.
var bareSuffix = regexp.MustCompile(`_(?:alpha|beta|pre|rc|p)$`)

// archiveVersion is the version to look for among names. A suffix without a
// number can be Gentoo's alone: app-office/libreoffice 27.2.0.1_pre is built
// from libreoffice-27.2.0.1.tar.xz. It is dropped only when no name spells it
// out, so 1.5_alpha never settles for 1.5 while m-1.5alpha.tar.xz is listed.
func archiveVersion(names []string, version string) string {
	unrevised := revisionSuffix.ReplaceAllString(version, "")
	plain := bareSuffix.ReplaceAllString(unrevised, "")
	if plain == unrevised || slices.ContainsFunc(names, func(name string) bool { return carriesVersion(name, version) }) {
		return version
	}
	return plain
}

// patchLevelSuffix is Gentoo's _pN where upstream publishes a release number
// after a dash: www-client/librewolf 162.0.1_p1 is
// librewolf-162.0.1-1.source.tar.gz. Without this spelling the options gate
// of the 2026-12-16 librewolf bump declined its own archive, sitting on disk.
var patchLevelSuffix = regexp.MustCompile(`^(.+)_p([0-9]+)$`)

// namesMatchingVersion returns the names carrying version as a whole token.
func namesMatchingVersion(names []string, version string) []string {
	var matching []string
	for _, name := range names {
		if matchesVersionToken(name, version) {
			matching = append(matching, name)
		}
	}
	return matching
}

// matchesVersionToken reports whether name carries version as a whole version
// token rather than inside a longer one: `m-1.0.1.tar.gz`, `m-11.0.tar.gz` and
// `m-2.1.0.tar.gz` all contain "1.0", and none of them is version 1.0's
// archive. The occurrence must not be preceded by a digit or a dot, nor
// followed by a digit or by a dot or underscore that starts another number.
func matchesVersionToken(name, version string) bool {
	if version == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(name[from:], version)
		if i < 0 {
			return false
		}
		start := from + i
		end := start + len(version)
		if versionTokenBoundary(name, start, end) {
			return true
		}
		from = start + 1
	}
}

func versionTokenBoundary(name string, start, end int) bool {
	if start > 0 {
		if c := name[start-1]; isDigit(c) || c == '.' {
			return false
		}
	}
	if end < len(name) {
		c := name[end]
		if isDigit(c) {
			return false
		}
		if (c == '.' || c == '_') && end+1 < len(name) && isDigit(name[end+1]) {
			return false
		}
	}
	return true
}

func isDigit(c byte) bool { return c >= '0' && c <= '9' }

// anyNameCarriesAVersion reports whether the candidate names distinguish
// releases at all — whoever supplied them. When they do not, one present
// distfile is the only candidate there could be and the shortcut is safe; when
// they do, taking a name that is not this ebuild's is a guess.
func anyNameCarriesAVersion(names []string) bool {
	for _, name := range names {
		if versionInDistfileName.MatchString(name) {
			return true
		}
	}
	return false
}
