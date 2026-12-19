// Package written records which overlay paths an autoupdate Apply changed, so
// that `bentoo overlay add --autoupdate` can stage exactly those paths and
// nothing another session left in the same checkout.
//
// The record is derived from git state rather than from the writers: a
// snapshot of the package's scope is taken before and after the Apply, and the
// difference is merged into a per-worktree JSON file inside the git directory.
// A list kept by each writer would silently miss the next writer added.
package written

import (
	"regexp"
	"strings"
)

// registryPath is the autoupdate registry every Apply rewrites, whatever the
// package.
const registryPath = ".autoupdate/packages.toml"

// The cooldown block's two files (internal/autoupdate/cooldown MaskRel and
// UnmaskRel, which this package cannot import). An apply under --cooldown
// rewrites them for whichever package it masks or releases, so, like the
// registry, they belong to the scope of every package.
const (
	cooldownMaskPath   = "profiles/package.mask"
	cooldownUnmaskPath = ".autoupdate/cooldown.unmask"
)

// sharedPaths are the files every package's scope contains.
var sharedPaths = []string{registryPath, cooldownMaskPath, cooldownUnmaskPath}

// SharedScope returns the pathspecs of the files shared by every package's
// scope, for a record taken before it is known which packages will write.
func SharedScope() []string {
	return append([]string(nil), sharedPaths...)
}

// isShared reports whether path is one of sharedPaths.
func isShared(path string) bool {
	for _, p := range sharedPaths {
		if p == path {
			return true
		}
	}
	return false
}

// md5CacheDir holds the metadata cache entries Apply regenerates, one file per
// package version named "<name>-<version>".
const md5CacheDir = "metadata/md5-cache/"

// gentooVersion is the PMS version syntax (with the -rN revision). The
// md5-cache pathspec only filters on "<name>-<digit>", which also selects a
// sibling such as foo-2fa; requiring the rest of the name to parse as a version
// is what tells the two apart.
var gentooVersion = regexp.MustCompile(`^[0-9]+(\.[0-9]+)*[a-z]?(_(alpha|beta|pre|rc|p)[0-9]*)*(-r[0-9]+)?$`)

// packageAtom is a "category/name" with the characters Gentoo allows in both
// halves; a leading dash, a dot or a plus is refused so that "..", "-x" and
// option-shaped names never reach git.
var packageAtom = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9+_.-]*/[A-Za-z0-9][A-Za-z0-9+_.-]*$`)

// validPackage reports whether pkg is a safe "category/name".
func validPackage(pkg string) bool {
	return packageAtom.MatchString(pkg) && !strings.Contains(pkg, "..")
}

// Scope returns the git pathspecs an Apply of pkg ("category/name") may write:
// the package directory, its md5-cache entries and the autoupdate registry.
// The md5-cache pathspec is a coarse pre-filter; InScope is the exact rule.
func Scope(pkg string) []string {
	if !validPackage(pkg) {
		return nil
	}
	return append([]string{
		pkg + "/",
		":(glob)" + md5CacheDir + pkg + "-[0-9]*",
	}, sharedPaths...)
}

// InScope reports whether path (repository-relative, forward slashes) is one
// an Apply of pkg may write.
func InScope(pkg, path string) bool {
	if !validPackage(pkg) {
		return false
	}
	if isShared(path) {
		return true
	}
	if rest, ok := strings.CutPrefix(path, pkg+"/"); ok {
		return rest != ""
	}
	rest, ok := strings.CutPrefix(path, md5CacheDir+pkg+"-")
	return ok && !strings.Contains(rest, "/") && gentooVersion.MatchString(rest)
}

// isScratch reports whether path names one of bentoo's own scratch files
// (".<name>.bentoo-<suffix>"), which a killed writer can leave behind and which
// must never be recorded or staged.
func isScratch(path string) bool {
	base := path[strings.LastIndex(path, "/")+1:]
	return strings.HasPrefix(base, ".") && strings.Contains(base, ".bentoo-")
}
