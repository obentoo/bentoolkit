package cargocrates

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

const (
	// maxCrateToml caps the Cargo.toml read from a crate, which is untrusted.
	maxCrateToml = 1 << 20
	// maxCrateBytes caps how much of a crate is unpacked to reach it.
	maxCrateBytes = 256 << 20
)

var (
	rustMinLineRe = regexp.MustCompile(`(?m)^[ \t]*(?:export[ \t]+)?RUST_MIN_VER=(.*)$`)
	rustVersionRe = regexp.MustCompile(`^(\d+)\.(\d+)(?:\.(\d+))?$`)
	eclassMinRe   = regexp.MustCompile(`(?m)^_CARGO_ECLASS_RUST_MIN_VER="([0-9.]+)"`)
)

// RustVersion is a Rust release, major.minor.patch.
type RustVersion [3]int

// ParseRustVersion reads "1.95" or "1.95.0".
func ParseRustVersion(s string) (RustVersion, bool) {
	m := rustVersionRe.FindStringSubmatch(s)
	if m == nil {
		return RustVersion{}, false
	}
	var v RustVersion
	for i := range v {
		if m[i+1] == "" {
			continue
		}
		n, err := strconv.Atoi(m[i+1])
		if err != nil {
			return RustVersion{}, false
		}
		v[i] = n
	}
	return v, true
}

// Less reports whether v is older than w.
func (v RustVersion) Less(w RustVersion) bool {
	for i := range v {
		if v[i] != w[i] {
			return v[i] < w[i]
		}
	}
	return false
}

func (v RustVersion) String() string { return fmt.Sprintf("%d.%d.%d", v[0], v[1], v[2]) }

// EbuildRustMin returns the RUST_MIN_VER of an ebuild. declared is false when
// it sets none and cargo.eclass's default holds; ok is false when it sets one
// this cannot evaluate, or sets it more than once.
func EbuildRustMin(ebuild []byte) (v RustVersion, declared, ok bool) {
	lines := rustMinLineRe.FindAllStringSubmatch(string(ebuild), -1)
	switch len(lines) {
	case 0:
		return RustVersion{}, false, true
	case 1:
		value, _, _ := strings.Cut(lines[0][1], " #")
		v, ok = ParseRustVersion(strings.Trim(strings.TrimSpace(value), `"'`))
		return v, true, ok
	}
	return RustVersion{}, true, false
}

// EclassRustMin returns the default minimum a cargo.eclass declares.
func EclassRustMin(eclass []byte) (RustVersion, bool) {
	m := eclassMinRe.FindSubmatch(eclass)
	if m == nil {
		return RustVersion{}, false
	}
	return ParseRustVersion(string(m[1]))
}

// CrateRustVersion reads the rust-version a crate archive declares. ok is false
// when it declares none. crate is its "name-version", the archive's top
// directory.
func CrateRustVersion(r io.Reader, crate string) (v RustVersion, ok bool, err error) {
	zr, err := gzip.NewReader(r)
	if err != nil {
		return RustVersion{}, false, fmt.Errorf("reading crate %s: %w", crate, err)
	}
	defer func() { _ = zr.Close() }()
	tr := tar.NewReader(io.LimitReader(zr, maxCrateBytes))
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return RustVersion{}, false, fmt.Errorf("crate %s holds no Cargo.toml", crate)
		}
		if err != nil {
			return RustVersion{}, false, fmt.Errorf("reading crate %s: %w", crate, err)
		}
		if h.Name != crate+"/Cargo.toml" {
			continue
		}
		var doc struct {
			Package struct {
				// Typed any: an inherited value is a table, not a string.
				RustVersion any `toml:"rust-version"`
			} `toml:"package"`
		}
		if _, err := toml.NewDecoder(io.LimitReader(tr, maxCrateToml)).Decode(&doc); err != nil {
			return RustVersion{}, false, fmt.Errorf("parsing Cargo.toml of crate %s: %w", crate, err)
		}
		s, _ := doc.Package.RustVersion.(string)
		v, ok = ParseRustVersion(s)
		return v, ok, nil
	}
}

// foreignRe names crates that are only ever built for another platform. It is
// narrow on purpose: a crate wrongly left out hides a real minimum, one wrongly
// kept only raises it.
var foreignRe = regexp.MustCompile(`^(?:windows(?:[-_].*)?|winapi(?:-.*)?|wasi|wasip\d.*|wit-bindgen(?:-.*)?|objc2?(?:-.*)?|android[-_].*|redox_.*|r-efi|hermit-abi|jni(?:-.*)?)$`)

// BuiltOnLinux reports whether a "name-version" crate may be compiled in a
// Linux build. A Cargo.lock lists the crates of every platform.
func BuiltOnLinux(crate string) bool { return !foreignRe.MatchString(crateName(crate)) }

// Line is the crate's name with the part of its version that Cargo treats as
// compatible: "syn-2", "rand-0.8".
func Line(crate string) string {
	name := crateName(crate)
	parts := strings.SplitN(strings.TrimPrefix(crate, name+"-"), ".", 3)
	if len(parts) < 2 || parts[0] != "0" {
		return name + "-" + parts[0]
	}
	return name + "-0." + parts[1]
}

// Orphans returns the crates of e that lock has no compatible version of while
// one of others does. Such a crate was listed for a second Cargo.lock, so a
// list rewritten from lock alone would lose it.
func Orphans(e Ebuild, lock Lock, others []Lock) []string {
	lines := func(l Lock) map[string]bool {
		set := map[string]bool{}
		for _, c := range l.Registry {
			set[Line(c)] = true
		}
		return set
	}
	mine := lines(lock)
	theirs := map[string]bool{}
	for _, o := range others {
		for line := range lines(o) {
			theirs[line] = true
		}
	}
	var orphans []string
	for _, c := range e.Crates {
		if line := Line(c); !mine[line] && theirs[line] {
			orphans = append(orphans, c)
		}
	}
	return orphans
}
