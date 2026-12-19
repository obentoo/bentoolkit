// Package cargocrates compares the crates an ebuild fetches with the crates a
// Cargo.lock requires.
//
// Portage builds without network, so every crate the lock names has to be a
// distfile of the ebuild: listed in CRATES, pinned in GIT_CRATES, or inside a
// prebuilt crates tarball. A bump that keeps the previous release's list dies
// in cargo. The package is pure: it reads text it is handed and does no I/O.
package cargocrates

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// GitCrate is one crate a lock takes from a git repository.
type GitCrate struct {
	Name    string
	Version string
	Commit  string
}

// Lock is what a Cargo.lock requires from outside its own source tree.
type Lock struct {
	// Registry holds the crates.io crates as "name-version", the spelling of
	// their distfile.
	Registry []string
	Git      []GitCrate
}

// ParseLock reads a Cargo.lock. Path and workspace members carry no source and
// are left out; so is a registry other than crates.io, which CRATES cannot name.
func ParseLock(body []byte) (Lock, error) {
	var doc struct {
		Package []struct {
			Name    string `toml:"name"`
			Version string `toml:"version"`
			Source  string `toml:"source"`
		} `toml:"package"`
	}
	if err := toml.Unmarshal(body, &doc); err != nil {
		return Lock{}, fmt.Errorf("parsing Cargo.lock: %w", err)
	}
	var lock Lock
	for _, p := range doc.Package {
		switch {
		case p.Source == "registry+https://github.com/rust-lang/crates.io-index",
			p.Source == "sparse+https://index.crates.io/":
			lock.Registry = append(lock.Registry, p.Name+"-"+p.Version)
		case strings.HasPrefix(p.Source, "git+"):
			_, commit, _ := strings.Cut(p.Source, "#")
			lock.Git = append(lock.Git, GitCrate{Name: p.Name, Version: p.Version, Commit: commit})
		}
	}
	return lock, nil
}

// Ebuild is the crate list an ebuild's text spells.
type Ebuild struct {
	// Crates holds the CRATES entries as "name-version".
	Crates []string
	// Git maps a GIT_CRATES key to its commit.
	Git map[string]string
	// Unresolved holds entries whose value this package cannot evaluate, such
	// as a command substitution. With any of them the list is incomplete.
	Unresolved []string

	text string
}

var (
	assignRe    = regexp.MustCompile(`(?m)^[ \t]*(?:local[ \t]+|declare[ \t]+|readonly[ \t]+)?([A-Za-z_][A-Za-z0-9_]*)=(?:"([^"\n]*)"|'([^'\n]*)'|([^\s"'()]*))[ \t]*$`)
	varRe       = regexp.MustCompile(`\$(?:\{([A-Za-z_][A-Za-z0-9_]*)\}|([A-Za-z_][A-Za-z0-9_]*))`)
	cratesRe    = regexp.MustCompile(`(?m)^[ \t]*CRATES\+?=(?:"([^"]*)"|'([^']*)')`)
	gitBlockRe  = regexp.MustCompile(`(?m)^[ \t]*(?:declare[ \t]+-[A-Za-z]+[ \t]+)?GIT_CRATES\+?=\(((?:[^)"']|"[^"]*"|'[^']*')*)\)`)
	gitEntryRe  = regexp.MustCompile(`\[["']?([^\]"']+)["']?\]=(?:"([^"]*)"|'([^']*)')`)
	commentRe   = regexp.MustCompile(`(?m)(^|[ \t])#.*$`)
	commitRe    = regexp.MustCompile(`^[0-9a-f]{40}$`)
	revisionRe  = regexp.MustCompile(`-r\d+$`)
	versionedRe = regexp.MustCompile(`-\d+\.\d+\.\d+`)
)

// ParseEbuild reads the crate lists of the ebuild of pn at pvr, the version
// with its revision, if any.
func ParseEbuild(body []byte, pn, pvr string) Ebuild {
	text := expand(commentRe.ReplaceAllString(string(body), "$1"), pn, pvr)
	e := Ebuild{Git: map[string]string{}, text: text}
	for _, m := range cratesRe.FindAllStringSubmatch(text, -1) {
		for _, tok := range strings.Fields(m[1] + m[2]) {
			if strings.ContainsAny(tok, "$`()") {
				e.Unresolved = append(e.Unresolved, tok)
				continue
			}
			e.Crates = append(e.Crates, strings.Replace(tok, "@", "-", 1))
		}
	}
	for _, block := range gitBlockRe.FindAllStringSubmatch(text, -1) {
		for _, m := range gitEntryRe.FindAllStringSubmatch(block[1], -1) {
			fields := strings.Split(m[2]+m[3], ";")
			if len(fields) < 2 || !commitRe.MatchString(fields[1]) {
				e.Unresolved = append(e.Unresolved, m[1])
				continue
			}
			e.Git[m[1]] = fields[1]
		}
	}
	return e
}

// expand substitutes the plain variables an ebuild's URLs and pins are built
// from. Anything else bash would evaluate stays as written.
func expand(text, pn, pvr string) string {
	pv := revisionRe.ReplaceAllString(pvr, "")
	vars := map[string]string{"PN": pn, "PV": pv, "PVR": pvr, "P": pn + "-" + pv, "PF": pn + "-" + pvr}
	seen := map[string]bool{}
	for _, m := range assignRe.FindAllStringSubmatch(text, -1) {
		name := m[1]
		if seen[name] {
			// Assigned twice: which value holds is bash's to say.
			delete(vars, name)
			continue
		}
		seen[name] = true
		vars[name] = m[2] + m[3] + m[4]
	}
	// Three passes cover a variable built from variables (a tag from PV).
	for range 3 {
		text = varRe.ReplaceAllStringFunc(text, func(ref string) string {
			if v, ok := vars[strings.Trim(ref, "${}")]; ok {
				return v
			}
			return ref
		})
	}
	return text
}

// Mentions reports whether the ebuild's text, with its plain variables
// expanded and its comments removed, contains s.
func (e Ebuild) Mentions(s string) bool { return strings.Contains(e.text, s) }

// Stale is a GIT_CRATES entry whose commit is not the one the lock requires.
type Stale struct {
	Name string
	Have string
	Want string
}

// Diff is what a lock requires and the ebuild does not fetch.
type Diff struct {
	MissingCrates []string
	StaleGit      []Stale
	MissingGit    []GitCrate
}

// Empty reports whether the ebuild covers the lock.
func (d Diff) Empty() bool {
	return len(d.MissingCrates) == 0 && len(d.StaleGit) == 0 && len(d.MissingGit) == 0
}

// Compare returns what lock requires beyond e and the crates bundled holds
// ("name-version", from a crates tarball). Crates the ebuild fetches and the
// lock no longer names are not reported: they cost a download, not a build.
//
// A git crate absent from GIT_CRATES is covered when the ebuild names its
// commit elsewhere, because the crates of one repository share a checkout, or
// when the bundle carries it.
func Compare(lock Lock, e Ebuild, bundled []string) Diff {
	have := map[string]bool{}
	for _, c := range slices.Concat(e.Crates, bundled) {
		have[c] = true
	}
	var d Diff
	for _, c := range lock.Registry {
		if !have[c] {
			d.MissingCrates = append(d.MissingCrates, c)
		}
	}
	wanted := map[string][]string{}
	for _, g := range lock.Git {
		wanted[g.Name] = append(wanted[g.Name], g.Commit)
	}
	for _, g := range lock.Git {
		pinned, ok := e.Git[g.Name]
		switch {
		case ok && !slices.Contains(wanted[g.Name], pinned):
			d.StaleGit = append(d.StaleGit, Stale{Name: g.Name, Have: pinned, Want: g.Commit})
		case !ok && !e.Mentions(g.Commit) && !have[g.Name+"-"+g.Version]:
			d.MissingGit = append(d.MissingGit, g)
		}
	}
	slices.Sort(d.MissingCrates)
	return d
}

// minResemblance is how much of a lock and an ebuild must be the same crates,
// by name, before one is read as the other's. A real bump changes a few
// percent; another component's lock shares almost nothing.
const minResemblance = 0.5

// Closest returns the index of the lock the ebuild was written from: an archive
// can hold several (examples, bundled components), and neither the largest nor
// the shallowest is reliably the one built. Resemblance is measured on crate
// names, because versions are what a bump changes. It returns -1 when no lock
// resembles the ebuild.
//
// partial says the ebuild's list is known to be incomplete (its crates tarball
// could not be read); then only the share of the ebuild's names the lock holds
// counts, since the rest of the lock is expected to be unaccounted for.
func Closest(locks []Lock, e Ebuild, bundled []string, partial bool) int {
	have, exact := map[string]bool{}, map[string]bool{}
	for _, c := range slices.Concat(e.Crates, bundled) {
		have[crateName(c)] = true
		exact[c] = true
	}
	for name := range e.Git {
		have[name] = true
	}
	best, bestScore, bestExact := -1, 0.0, 0
	for i, lock := range locks {
		names := map[string]bool{}
		same := 0
		for _, c := range lock.Registry {
			names[crateName(c)] = true
			if exact[c] {
				same++
			}
		}
		for _, g := range lock.Git {
			names[g.Name] = true
		}
		shared := 0
		for n := range names {
			if have[n] {
				shared++
			}
		}
		whole := len(have)
		if !partial {
			whole += len(names) - shared
		}
		if shared == 0 {
			continue
		}
		score := float64(shared) / float64(whole)
		if score >= minResemblance && (score > bestScore || score == bestScore && same > bestExact) {
			best, bestScore, bestExact = i, score, same
		}
	}
	return best
}

// crateName strips the version off a "name-version" crate.
func crateName(c string) string {
	if at := versionedRe.FindStringIndex(c); at != nil {
		return c[:at[0]]
	}
	return c
}

// BundledCrate returns the "name-version" of the crate a crates tarball's
// member belongs to: "cargo_home/gentoo/serde-1.0.0/src/lib.rs" or
// "serde-1.0.0.crate". ok is false when the path names none.
func BundledCrate(member string) (crate string, ok bool) {
	parts := strings.Split(strings.TrimPrefix(member, "./"), "/")
	for _, part := range parts[:min(len(parts), 4)] {
		part = strings.TrimSuffix(part, ".crate")
		if at := versionedRe.FindStringIndex(part); at != nil && at[0] > 0 {
			crate = part
		}
	}
	return crate, crate != ""
}
