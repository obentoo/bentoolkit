package written_test

// Authored for story 106, sub-task 1.1 — R1.1, R1.2 (the scope half).
//
// Scope(pkg) []string and InScope(pkg, path) bool, design C1: an Apply of
// cat/name may write <cat>/<name>/, the md5-cache entries
// metadata/md5-cache/<cat>/<name>-<version> (a version starts with a digit),
// and .autoupdate/packages.toml — nothing else. Shares its fixture helpers
// (snapOverlay, snapGit) with snapshot_test.go.
//
// Red on arrival: the package does not exist.

import (
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/written"
)

// lsScope lists the committed files the package's own pathspecs select.
func lsScope(t *testing.T, dir string) []string {
	t.Helper()
	scope := written.Scope(snapPkg)
	if len(scope) == 0 {
		t.Fatalf("Scope(%q) returned no pathspec", snapPkg)
	}
	out := snapGit(t, dir, append([]string{"ls-files", "-z", "--"}, scope...)...)
	var files []string
	for _, f := range strings.Split(out, "\x00") {
		if f != "" {
			files = append(files, f)
		}
	}
	return files
}

// A pathspec that wrongly reaches a neighbour is checked before the files it
// must reach: a scope that selects everything passes the second half alone.
func TestScopeSelectsTheOwnFilesAndNoNeighbour(t *testing.T) {
	dir := snapOverlay(t)
	got := lsScope(t, dir)

	for _, foreign := range []string{
		"dev-util/foo-bar/foo-bar-1.0.ebuild",
		"metadata/md5-cache/dev-util/foo-bar-1.0",
		"dev-util/foobar/foobar-1.0.ebuild",
		"metadata/md5-cache/dev-util/foobar-1.0",
		"app-misc/foo/foo-2.0.ebuild",
		"metadata/md5-cache/app-misc/foo-2.0",
		"scripts/validate.sh",
		"profiles/package.use.mask",
		".autoupdate/packages.toml.d/readme",
	} {
		if slices.Contains(got, foreign) {
			t.Errorf("Scope(%q) selects %q, which belongs to no Apply of it", snapPkg, foreign)
		}
	}
	for _, own := range []string{
		"dev-util/foo/foo-1.0.ebuild",
		"dev-util/foo/Manifest",
		"dev-util/foo/files/foo-1.0-build.patch",
		"metadata/md5-cache/dev-util/foo-1.0",
		"metadata/md5-cache/dev-util/foo-1.0-r1",
		".autoupdate/packages.toml",
		// The cooldown block: an apply under --cooldown rewrites both.
		"profiles/package.mask",
		".autoupdate/cooldown.unmask",
	} {
		if !slices.Contains(got, own) {
			t.Errorf("Scope(%q) misses %q; selected: %q", snapPkg, own, got)
		}
	}
}

// InScope is the same rule as a predicate: the wrong accepts first, then the
// right ones.
func TestInScopeMatchesScope(t *testing.T) {
	for _, p := range []string{
		"metadata/md5-cache/dev-util/foo-bar-1.0",
		"metadata/md5-cache/dev-util/foobar-1.0",
		"dev-util/foo-bar/foo-bar-1.0.ebuild",
		"dev-util/foobar/x",
		"app-misc/foo/foo-2.0.ebuild",
		"metadata/md5-cache/app-misc/foo-2.0",
		"scripts/validate.sh",
		".autoupdate/packages.toml.bak",
		"dev-util/foo",
	} {
		if written.InScope(snapPkg, p) {
			t.Errorf("InScope(%q, %q) = true, want false", snapPkg, p)
		}
	}
	for _, p := range []string{
		"dev-util/foo/foo-1.1.ebuild",
		"dev-util/foo/files/a b.patch",
		"metadata/md5-cache/dev-util/foo-1.1",
		"metadata/md5-cache/dev-util/foo-1.1-r1",
		".autoupdate/packages.toml",
	} {
		if !written.InScope(snapPkg, p) {
			t.Errorf("InScope(%q, %q) = false, want true", snapPkg, p)
		}
	}
}

// ⚠ Derived value. The glob `<name>-[0-9]*` the design names still collides
// with a third package: `foo-2fa` is a legal Gentoo name ("2fa" is not a
// version), and its cache entry `foo-2fa-1.0` starts with a digit after
// `foo-`. Kept as its own test so the decision to tighten the rule to "the rest
// is a version" can be taken, or this test dropped, on its own.
func TestInScopeRefusesASiblingWhoseNameContinuesWithADigit(t *testing.T) {
	const p = "metadata/md5-cache/dev-util/foo-2fa-1.0"
	if written.InScope(snapPkg, p) {
		t.Errorf("InScope(%q, %q) = true: the cache entry of dev-util/foo-2fa counted as foo's", snapPkg, p)
	}
	if !written.InScope(snapPkg, "metadata/md5-cache/dev-util/foo-2.0_rc1-r3") {
		t.Errorf("InScope refuses foo's own cache entry of version 2.0_rc1-r3")
	}
}

// The cooldown block's files are in every package's scope, and SharedScope
// alone selects them for a record begun before any package is known.
func TestSharedScopeHoldsTheCooldownFiles(t *testing.T) {
	for _, p := range []string{".autoupdate/packages.toml", "profiles/package.mask", ".autoupdate/cooldown.unmask"} {
		if !written.InScope(snapPkg, p) {
			t.Errorf("InScope(%q, %q) = false, want every package to own the shared file", snapPkg, p)
		}
		if !slices.Contains(written.SharedScope(), p) {
			t.Errorf("SharedScope() misses %q", p)
		}
	}
	if written.InScope(snapPkg, "profiles/package.use.mask") {
		t.Error("profiles/package.use.mask is no autoupdate write")
	}
}
