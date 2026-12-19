package written_test

// Authored for story 106, sub-task 1.1 — R1.1, R1.2, R1.3, R1.10.
//
// Written from the contract (design C1), never from an implementation:
//
//	Scope(pkg string) []string
//	InScope(pkg, path string) bool
//	Snapshot(ctx, git Git, scope []string) (State, error)
//	Diff(before, after State, prior Record, pkg string) []Entry
//	Git = interface{ Run(ctx, args ...string) ([]byte, error) }
//
// State is opaque, so Diff is only ever fed what Snapshot returned. Entry's Go
// field names are not part of the contract; its persisted names are (path,
// package, sha256, deleted, dirty_before), so entries are read back through
// JSON and matched by those names (snapFields).
//
// Every snapshot runs against a real temporary repository through snapRepoGit,
// so the test holds whatever git commands Snapshot chooses to run. Expected
// hashes are literals computed by hand with sha256sum, never recomputed here.
//
// Red on arrival: the package does not exist.

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/written"
)

// Fixture contents and their sha256, from `printf '<content>' | sha256sum`.
const (
	snapEbuild10   = "EAPI=8\n# foo-1.0\n"
	snapEbuild10H  = "cebea96142a3a35f29d5876628b542f30a78bcee95caca84a085d8de9af2e2a2"
	snapEbuild11   = "EAPI=8\n# foo-1.1\n"
	snapEbuild11H  = "17a40d2468af5d1195e7afc2228e2ad2d26ee21786e2eb07d39ae6e6b408f2fd"
	snapManifest10 = "DIST foo-1.0.tar.gz 10 BLAKE2B aa SHA512 bb\n"
	snapManifest1H = "0e5eb683fded1dfe95f9398efc6245b8b7ddb705345e59e87ded86f9f38f287b"
	snapManifest11 = "DIST foo-1.1.tar.gz 10 BLAKE2B aa SHA512 bb\n"
	snapManifestH  = "0099515e22dc5c86f100cce5002c3e7fa7e6cac52c223f2562b26fe33b6e1605"
	snapManifest12 = "DIST foo-1.2.tar.gz 12 BLAKE2B cc SHA512 dd\n"
	snapManifestH2 = "9cbaa971787472c40ea3aa501ccb9553b8cefad71f7f4ca5e2bc250d0bf503bb"
	snapCache10    = "EAPI=8\nDESCRIPTION=foo 1.0\n"
	snapCache11    = "EAPI=8\nDESCRIPTION=foo 1.1\n"
	snapCache11H   = "a4c5b261e600126cc700eb4f9e1cc733fcb8f24756c6baa52e023cfe2edc4b04"
	snapPkgs10     = "[dev-util.foo]\nversion = \"1.0\"\n"
	snapPkgs11     = "[dev-util.foo]\nversion = \"1.1\"\n"
	snapPkgs11H    = "0668de18525aed3c11e6b68573e3f896da7714cd54ea46f0dc9161f040982da6"
	snapPkgsBar    = "[dev-util.bar]\nversion = \"2.1\"\n"
	snapPkgsBarH   = "9542b7d5a8ddc0a79a6ee4f157877f9adecd1c59c3927f9e987317a9eb1eca93"
	snapEdited     = "EAPI=8\n# foo-1.0 edited\n"
	snapEditedH    = "0b696ac217e9148358a045e7f79dd840bc4c87e65dc0990b426dd315014cc4c8"
	snapForeign    = "local edit by another session\n"
)

const snapPkg = "dev-util/foo"

// snapRepoGit stands in for the overlay's GitRunner: it runs the real git
// binary in one repository, with no system or global configuration.
type snapRepoGit struct{ dir string }

func (g snapRepoGit) Run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", g.dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, errors.Join(err, errors.New(stderr.String()))
	}
	return out, nil
}

// brokenGitBinary stands in for a git that fails every command.
type brokenGitBinary struct{ err error }

func (g brokenGitBinary) Run(context.Context, ...string) ([]byte, error) { return nil, g.err }

func snapGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=S106", "-c", "user.email=s106@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return string(out)
}

func snapWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func snapRemove(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// snapOverlay commits an overlay holding dev-util/foo and the neighbours a
// scope must not reach: a package whose name extends foo's, one that only
// shares its prefix, one with the same name in another category, and files
// outside every package.
func snapOverlay(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	snapGit(t, dir, "init", "-q")
	files := map[string]string{
		"profiles/repo_name":                         "bentoo\n",
		"profiles/package.mask":                      "\n",
		"profiles/package.use.mask":                  "\n",
		".autoupdate/cooldown.unmask":                "\n",
		"metadata/layout.conf":                       "masters = gentoo\n",
		"scripts/validate.sh":                        "#!/bin/sh\n",
		".autoupdate/packages.toml":                  snapPkgs10,
		"dev-util/foo/foo-1.0.ebuild":                snapEbuild10,
		"dev-util/foo/Manifest":                      snapManifest10,
		"dev-util/foo/metadata.xml":                  "<pkgmetadata/>\n",
		"metadata/md5-cache/dev-util/foo-1.0":        snapCache10,
		"dev-util/foo-bar/foo-bar-1.0.ebuild":        "EAPI=8\n",
		"metadata/md5-cache/dev-util/foo-bar-1.0":    "EAPI=8\n",
		"dev-util/foobar/foobar-1.0.ebuild":          "EAPI=8\n",
		"metadata/md5-cache/dev-util/foobar-1.0":     "EAPI=8\n",
		"app-misc/foo/foo-2.0.ebuild":                "EAPI=8\n",
		"metadata/md5-cache/app-misc/foo-2.0":        "EAPI=8\n",
		"dev-util/foo-2fa/foo-2fa-1.0.ebuild":        "EAPI=8\n",
		"metadata/md5-cache/dev-util/foo-2fa-1.0":    "EAPI=8\n",
		"dev-util/foo/files/foo-1.0-build.patch":     "--- a\n+++ b\n",
		"metadata/md5-cache/dev-util/foo-1.0-r1":     snapCache10,
		".autoupdate/packages.toml.d/readme":         "\n",
		"dev-util/foo/files/untouched-dirty.patch":   "--- a\n",
		"dev-util/foo/files/already-dirty.patch":     "--- a\n",
		"dev-util/foo/files/restored-by-apply.patch": snapManifest10,
	}
	for rel, content := range files {
		snapWrite(t, dir, rel, content)
	}
	snapGit(t, dir, "add", "-A")
	snapGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

func snapNorm(key string) string { return strings.ToLower(strings.ReplaceAll(key, "_", "")) }

// snapFields reads entries back by their persisted names, whatever the Go
// field names are.
func snapFields(t *testing.T, entries []written.Entry) map[string]map[string]any {
	t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	byPath := map[string]map[string]any{}
	for _, r := range raw {
		norm := map[string]any{}
		for k, v := range r {
			norm[snapNorm(k)] = v
		}
		p, _ := norm["path"].(string)
		if _, dup := byPath[p]; dup {
			t.Errorf("Diff returned %q twice — one file must be one entry", p)
		}
		byPath[p] = norm
	}
	return byPath
}

func snapPaths(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for p := range m {
		out = append(out, p)
	}
	slices.Sort(out)
	return out
}

func snapSnapshot(t *testing.T, dir string) written.State {
	t.Helper()
	s, err := written.Snapshot(context.Background(), snapRepoGit{dir}, written.Scope(snapPkg))
	if err != nil {
		t.Fatalf("Snapshot: %v", err)
	}
	return s
}

func snapWant(t *testing.T, got map[string]map[string]any, path, sha string, deleted, dirtyBefore bool) {
	t.Helper()
	e, ok := got[path]
	if !ok {
		t.Errorf("no entry for %q; entries: %q", path, snapPaths(got))
		return
	}
	// An omitted key (omitempty) reads as its zero value.
	gotSHA, _ := e["sha256"].(string)
	gotDeleted, _ := e["deleted"].(bool)
	gotDirty, _ := e["dirtybefore"].(bool)
	if gotSHA != sha {
		t.Errorf("%s: sha256 = %q, want %q", path, gotSHA, sha)
	}
	if gotDeleted != deleted {
		t.Errorf("%s: deleted = %v, want %v", path, gotDeleted, deleted)
	}
	if gotDirty != dirtyBefore {
		t.Errorf("%s: dirty_before = %v, want %v", path, gotDirty, dirtyBefore)
	}
	if e["package"] != snapPkg {
		t.Errorf("%s: package = %v, want %q", path, e["package"], snapPkg)
	}
}

// The bump an Apply makes: a new ebuild, a rewritten Manifest, a new cache
// entry, the old version removed and the registry pin moved — all entered,
// with their hashes or the deletion mark.
func TestDiffRecordsEveryScopePathTheApplyWrote(t *testing.T) {
	dir := snapOverlay(t)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", snapEbuild11)
	snapWrite(t, dir, "dev-util/foo/Manifest", snapManifest11)
	snapWrite(t, dir, "metadata/md5-cache/dev-util/foo-1.1", snapCache11)
	snapWrite(t, dir, ".autoupdate/packages.toml", snapPkgs11)
	snapRemove(t, dir, "dev-util/foo/foo-1.0.ebuild")

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))

	want := []string{
		".autoupdate/packages.toml",
		"dev-util/foo/Manifest",
		"dev-util/foo/foo-1.0.ebuild",
		"dev-util/foo/foo-1.1.ebuild",
		"metadata/md5-cache/dev-util/foo-1.1",
	}
	if !slices.Equal(snapPaths(got), want) {
		t.Errorf("Diff paths = %q, want exactly %q", snapPaths(got), want)
	}
	snapWant(t, got, "dev-util/foo/foo-1.1.ebuild", snapEbuild11H, false, false)
	snapWant(t, got, "dev-util/foo/Manifest", snapManifestH, false, false)
	snapWant(t, got, "metadata/md5-cache/dev-util/foo-1.1", snapCache11H, false, false)
	snapWant(t, got, ".autoupdate/packages.toml", snapPkgs11H, false, false)
	snapWant(t, got, "dev-util/foo/foo-1.0.ebuild", "", true, false)
}

// Writes outside the scope — another package, a neighbour whose name extends
// foo's, the overlay's own scripts — stay out; the one in-scope write proves
// the diff is not simply empty.
func TestDiffLeavesOutWritesOutsideTheScope(t *testing.T) {
	dir := snapOverlay(t)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "scripts/validate.sh", snapForeign)
	snapWrite(t, dir, "profiles/package.use.mask", snapForeign)
	snapWrite(t, dir, "dev-util/foo-bar/foo-bar-1.1.ebuild", snapForeign)
	snapWrite(t, dir, "metadata/md5-cache/dev-util/foo-bar-1.1", snapForeign)
	snapWrite(t, dir, "app-misc/foo/foo-2.0.ebuild", snapForeign)
	snapWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", snapEbuild11)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	if want := []string{"dev-util/foo/foo-1.1.ebuild"}; !slices.Equal(snapPaths(got), want) {
		t.Errorf("Diff paths = %q, want exactly %q", snapPaths(got), want)
	}
}

// Hostile collapse: the new version is a byte-for-byte copy of the old one,
// which is then removed. Two paths with one hash are still two entries.
func TestDiffKeepsTwoFilesWithTheSameContentApart(t *testing.T) {
	dir := snapOverlay(t)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", snapEbuild10)
	snapRemove(t, dir, "dev-util/foo/foo-1.0.ebuild")

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	snapWant(t, got, "dev-util/foo/foo-1.1.ebuild", snapEbuild10H, false, false)
	snapWant(t, got, "dev-util/foo/foo-1.0.ebuild", "", true, false)
}

// Hostile split: a file both staged and modified again reports two status
// columns ("MM"); it is one path and one entry, at its working-tree content.
func TestDiffGivesAStagedAndModifiedFileOneEntry(t *testing.T) {
	dir := snapOverlay(t)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/Manifest", snapManifest12)
	snapGit(t, dir, "add", "--", "dev-util/foo/Manifest")
	snapWrite(t, dir, "dev-util/foo/Manifest", snapManifest11)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	if want := []string{"dev-util/foo/Manifest"}; !slices.Equal(snapPaths(got), want) {
		t.Errorf("Diff paths = %q, want exactly %q", snapPaths(got), want)
	}
	snapWant(t, got, "dev-util/foo/Manifest", snapManifestH, false, false)
}

// R1.3 against its converse: dirt another session left on a path the Apply
// then rewrote is marked; a path the Apply wrote from clean is not; dirt the
// Apply never touched is not an entry at all.
func TestDiffMarksOnlyThePathsThatWereDirtyBefore(t *testing.T) {
	dir := snapOverlay(t)
	snapWrite(t, dir, "dev-util/foo/files/already-dirty.patch", snapForeign)
	snapWrite(t, dir, "dev-util/foo/files/untouched-dirty.patch", snapForeign)
	snapWrite(t, dir, "dev-util/foo/files/untracked-before.patch", snapForeign)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/files/already-dirty.patch", snapEdited)
	snapWrite(t, dir, "dev-util/foo/files/untracked-before.patch", snapEdited)
	snapWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", snapEbuild11)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	if _, ok := got["dev-util/foo/files/untouched-dirty.patch"]; ok {
		t.Error("a path dirty before and unchanged by the Apply was entered")
	}
	snapWant(t, got, "dev-util/foo/foo-1.1.ebuild", snapEbuild11H, false, false)
	snapWant(t, got, "dev-util/foo/files/already-dirty.patch", snapEditedH, false, true)
	snapWant(t, got, "dev-util/foo/files/untracked-before.patch", snapEditedH, false, true)
}

// md5-cache regeneration rewrites entries byte-identically; identical content
// is no change, for a clean file and for a dirty one alike.
func TestDiffIgnoresAnIdenticalRewrite(t *testing.T) {
	dir := snapOverlay(t)
	snapWrite(t, dir, "dev-util/foo/files/already-dirty.patch", snapForeign)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "metadata/md5-cache/dev-util/foo-1.0", snapCache10)
	snapWrite(t, dir, "dev-util/foo/files/already-dirty.patch", snapForeign)
	snapWrite(t, dir, "metadata/md5-cache/dev-util/foo-1.1", snapCache11)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	if want := []string{"metadata/md5-cache/dev-util/foo-1.1"}; !slices.Equal(snapPaths(got), want) {
		t.Errorf("Diff paths = %q, want exactly %q", snapPaths(got), want)
	}
}

// A new directory is entered file by file, never as the directory git would
// collapse it to without --untracked-files=all; names with a space or a
// non-ASCII letter come back as written, not quoted or split.
func TestSnapshotEntersEachFileByItsExactName(t *testing.T) {
	dir := snapOverlay(t)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/files/new/a.patch", snapEbuild11)
	snapWrite(t, dir, "dev-util/foo/files/new/b.patch", snapEbuild11)
	snapWrite(t, dir, "dev-util/foo/files/with space.patch", snapEbuild11)
	snapWrite(t, dir, "dev-util/foo/files/ação.patch", snapEbuild11)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	want := []string{
		"dev-util/foo/files/ação.patch",
		"dev-util/foo/files/new/a.patch",
		"dev-util/foo/files/new/b.patch",
		"dev-util/foo/files/with space.patch",
	}
	slices.Sort(want)
	if !slices.Equal(snapPaths(got), want) {
		t.Errorf("Diff paths = %q, want exactly %q", snapPaths(got), want)
	}
	for _, p := range want {
		snapWant(t, got, p, snapEbuild11H, false, false)
	}
}

// R1.10 and its converse, per path: dirt that is exactly what the prior record
// holds is an earlier recorded Apply's own write (the same package applied
// twice; two packages sharing packages.toml under --apply-all), so no mark;
// dirt that differs from the record is someone else's, so the mark stays.
func TestDiffTrustsDirtThePriorRecordAccountsFor(t *testing.T) {
	prior := written.Record{Schema: 1, Entries: []written.Entry{
		snapEntry(t, map[string]any{"path": "dev-util/foo/Manifest", "package": snapPkg, "sha256": snapManifestH}),
		snapEntry(t, map[string]any{"path": ".autoupdate/packages.toml", "package": "dev-util/bar", "sha256": snapPkgsBarH}),
		snapEntry(t, map[string]any{"path": "dev-util/foo/foo-1.0.ebuild", "package": snapPkg, "deleted": true}),
		snapEntry(t, map[string]any{"path": "dev-util/foo/metadata.xml", "package": snapPkg, "sha256": snapManifestH}),
	}}

	dir := snapOverlay(t)
	snapWrite(t, dir, "dev-util/foo/Manifest", snapManifest11)  // what the prior run left
	snapWrite(t, dir, ".autoupdate/packages.toml", snapPkgsBar) // what bar's Apply left
	snapRemove(t, dir, "dev-util/foo/foo-1.0.ebuild")           // what the prior run deleted
	snapWrite(t, dir, "dev-util/foo/metadata.xml", snapForeign) // differs from the record
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/Manifest", snapManifest12)
	snapWrite(t, dir, ".autoupdate/packages.toml", snapPkgs11)
	snapWrite(t, dir, "dev-util/foo/foo-1.0.ebuild", snapEdited)
	snapWrite(t, dir, "dev-util/foo/metadata.xml", snapEdited)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), prior, snapPkg))
	snapWant(t, got, "dev-util/foo/metadata.xml", snapEditedH, false, true)
	snapWant(t, got, "dev-util/foo/Manifest", snapManifestH2, false, false)
	snapWant(t, got, ".autoupdate/packages.toml", snapPkgs11H, false, false)
	snapWant(t, got, "dev-util/foo/foo-1.0.ebuild", snapEditedH, false, false)
}

// A path only in `before` is one the Apply returned to HEAD: entered with the
// current file's hash, and still marked, since nothing recorded its dirt.
func TestDiffEntersAPathTheApplyReturnedToHead(t *testing.T) {
	dir := snapOverlay(t)
	snapWrite(t, dir, "dev-util/foo/files/restored-by-apply.patch", snapForeign)
	before := snapSnapshot(t, dir)

	snapWrite(t, dir, "dev-util/foo/files/restored-by-apply.patch", snapManifest10)

	got := snapFields(t, written.Diff(before, snapSnapshot(t, dir), written.Record{Schema: 1}, snapPkg))
	snapWant(t, got, "dev-util/foo/files/restored-by-apply.patch", snapManifest1H, false, true)
}

func TestSnapshotWrapsAGitFailure(t *testing.T) {
	sentinel := errors.New("git: exec format error")
	_, err := written.Snapshot(context.Background(), brokenGitBinary{sentinel}, written.Scope(snapPkg))
	if !errors.Is(err, sentinel) {
		t.Errorf("Snapshot over a failing git returned %v, want an error wrapping %v", err, sentinel)
	}
}

// snapEntry builds an Entry from its persisted field names, so the test pins
// the data model and not the Go spelling of each field: a key matches a field
// by its json tag or by its name, case and underscores aside.
func snapEntry(t *testing.T, fields map[string]any) written.Entry {
	t.Helper()
	var e written.Entry
	v := reflect.ValueOf(&e).Elem()
	for key, val := range fields {
		set := false
		for i := range v.NumField() {
			sf := v.Type().Field(i)
			tag, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
			if !sf.IsExported() || (tag != key && snapNorm(sf.Name) != snapNorm(key)) {
				continue
			}
			raw, err := json.Marshal(val)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, v.Field(i).Addr().Interface()); err != nil {
				t.Fatalf("setting Entry.%s from %q: %v", sf.Name, key, err)
			}
			set = true
			break
		}
		if !set {
			t.Fatalf("written.Entry has no field for %q (data model: path, package, sha256, deleted, dirty_before)", key)
		}
	}
	return e
}
