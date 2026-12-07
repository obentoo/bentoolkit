package overlay_test

// Authored for story 106, sub-task 3.1 — R2.1–R2.6, R2.8, R2.11 (R2.9 and
// R2.12 in add_autoupdate_failure_test.go).
//
// Written from the contract (design C3 and Data Models), never from an
// implementation:
//
//	AddAutoupdate(ctx, cfg) (*AutoupdateAddResult, error)
//	AutoupdateAddResult{Staged []string; Refused []Refusal{Path, Reason};
//	                    Foreign []string; ForeignStaged []string}
//	reasons "dirty-before-apply", "changed-since-apply"
//	record <git-dir>/bentoo/autoupdate-written.json,
//	       {"schema":1,"entries":[{path, package, sha256, deleted, dirty_before}]}
//
// The record is written here as the literal JSON the data model fixes, not
// through written.Merge, so these tests pin the file format AddAutoupdate
// reads; the Merge → AddAutoupdate round trip is sub-task 4.1's. The overlay is
// a real temporary git repository and every assertion on staging reads the
// index back with git.
//
// Red on arrival: AddAutoupdate does not exist.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// Fixture contents and their sha256, from `printf '<content>' | sha256sum`.
const (
	aaEbuild10   = "EAPI=8\n# foo-1.0\n"
	aaEbuild11   = "EAPI=8\n# foo-1.1\n"
	aaEbuild11H  = "17a40d2468af5d1195e7afc2228e2ad2d26ee21786e2eb07d39ae6e6b408f2fd"
	aaManifest10 = "DIST foo-1.0.tar.gz 10 BLAKE2B aa SHA512 bb\n"
	aaManifest11 = "DIST foo-1.1.tar.gz 10 BLAKE2B aa SHA512 bb\n"
	aaManifestH  = "0099515e22dc5c86f100cce5002c3e7fa7e6cac52c223f2562b26fe33b6e1605"
	aaManifest12 = "DIST foo-1.2.tar.gz 12 BLAKE2B cc SHA512 dd\n"
	aaCache11    = "EAPI=8\nDESCRIPTION=foo 1.1\n"
	aaCache11H   = "a4c5b261e600126cc700eb4f9e1cc733fcb8f24756c6baa52e023cfe2edc4b04"
	aaPatch      = "EAPI=8\n# foo-1.0 edited\n"
	aaPatchH     = "0b696ac217e9148358a045e7f79dd840bc4c87e65dc0990b426dd315014cc4c8"
	aaForeign    = "local edit by another session\n"

	aaPkg = "dev-util/foo"
)

// The paths of the bump aaBump leaves in the tree, as the index must show them.
var aaBumpIndex = []string{
	"A\tdev-util/foo/files/with space.patch",
	"A\tdev-util/foo/foo-1.1.ebuild",
	"A\tmetadata/md5-cache/dev-util/foo-1.1",
	"D\tdev-util/foo/foo-1.0.ebuild",
	"M\tdev-util/foo/Manifest",
}

var aaBumpPaths = []string{
	"dev-util/foo/Manifest",
	"dev-util/foo/files/with space.patch",
	"dev-util/foo/foo-1.0.ebuild",
	"dev-util/foo/foo-1.1.ebuild",
	"metadata/md5-cache/dev-util/foo-1.1",
}

func aaGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=S106", "-c", "user.email=s106@example.invalid", "-c", "commit.gpgsign=false", "-c", "core.quotePath=false"}, args...)
	cmd := exec.Command(aaRealGit(t), full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

// aaRealGit is the git binary the fixtures use. A test that shims PATH to
// make AddAutoupdate's git fail sets S106_REAL_GIT first, so the fixtures and
// assertions keep running the real one.
func aaRealGit(t *testing.T) string {
	t.Helper()
	if real := os.Getenv("S106_REAL_GIT"); real != "" {
		return real
	}
	p, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not available")
	}
	return p
}

func aaWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func aaRemove(t *testing.T, dir, rel string) {
	t.Helper()
	if err := os.Remove(filepath.Join(dir, filepath.FromSlash(rel))); err != nil {
		t.Fatal(err)
	}
}

// aaOverlay commits an overlay with dev-util/foo-1.0, applies the bump to the
// working tree, and leaves another session's work beside it: an edited script,
// an edit inside the package directory that the bump never made, an untracked
// file whose name extends a recorded one, and an untracked file in a new
// directory.
func aaOverlay(t *testing.T) (string, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	aaGit(t, dir, "init", "-q")
	for rel, content := range map[string]string{
		"profiles/repo_name":                  "bentoo\n",
		"metadata/layout.conf":                "masters = gentoo\n",
		"scripts/validate.sh":                 "#!/bin/sh\n",
		".autoupdate/packages.toml":           "[dev-util.foo]\nversion = \"1.0\"\n",
		"dev-util/foo/foo-1.0.ebuild":         aaEbuild10,
		"dev-util/foo/Manifest":               aaManifest10,
		"dev-util/foo/metadata.xml":           "<pkgmetadata/>\n",
		"metadata/md5-cache/dev-util/foo-1.0": "EAPI=8\nDESCRIPTION=foo 1.0\n",
	} {
		aaWrite(t, dir, rel, content)
	}
	aaGit(t, dir, "add", "-A")
	aaGit(t, dir, "commit", "-q", "-m", "init")

	// The bump.
	aaWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", aaEbuild11)
	aaWrite(t, dir, "dev-util/foo/Manifest", aaManifest11)
	aaWrite(t, dir, "metadata/md5-cache/dev-util/foo-1.1", aaCache11)
	aaWrite(t, dir, "dev-util/foo/files/with space.patch", aaPatch)
	aaRemove(t, dir, "dev-util/foo/foo-1.0.ebuild")

	// Another session's work.
	aaWrite(t, dir, "scripts/validate.sh", aaForeign)
	aaWrite(t, dir, "dev-util/foo/metadata.xml", aaForeign)
	aaWrite(t, dir, "dev-util/foo/Manifest.orig", aaForeign)
	aaWrite(t, dir, "scripts/new/check.sh", aaForeign)

	return dir, &config.Config{Overlay: config.OverlayConfig{Path: dir, Remote: "origin"}}
}

var aaForeignPaths = []string{
	"dev-util/foo/Manifest.orig",
	"dev-util/foo/metadata.xml",
	"scripts/new/check.sh",
	"scripts/validate.sh",
}

// aaEntry is one record entry in the persisted format.
type aaEntry struct {
	Path        string `json:"path"`
	Package     string `json:"package"`
	SHA256      string `json:"sha256"`
	Deleted     bool   `json:"deleted"`
	DirtyBefore bool   `json:"dirty_before"`
}

// aaBumpEntries is the record an Apply of the bump in aaOverlay would leave.
func aaBumpEntries() []aaEntry {
	return []aaEntry{
		{Path: "dev-util/foo/Manifest", Package: aaPkg, SHA256: aaManifestH},
		{Path: "dev-util/foo/files/with space.patch", Package: aaPkg, SHA256: aaPatchH},
		{Path: "dev-util/foo/foo-1.0.ebuild", Package: aaPkg, Deleted: true},
		{Path: "dev-util/foo/foo-1.1.ebuild", Package: aaPkg, SHA256: aaEbuild11H},
		{Path: "metadata/md5-cache/dev-util/foo-1.1", Package: aaPkg, SHA256: aaCache11H},
	}
}

func aaRecordPath(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(aaGit(t, dir, "rev-parse", "--absolute-git-dir"), "bentoo", "autoupdate-written.json")
}

func aaWriteRecordRaw(t *testing.T, dir, content string) string {
	t.Helper()
	p := aaRecordPath(t, dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func aaWriteRecord(t *testing.T, dir string, entries []aaEntry) string {
	t.Helper()
	data, err := json.Marshal(struct {
		Schema  int       `json:"schema"`
		Entries []aaEntry `json:"entries"`
	}{1, entries})
	if err != nil {
		t.Fatal(err)
	}
	return aaWriteRecordRaw(t, dir, string(data))
}

// aaRecordedPaths reads the record file back; a missing file is no paths.
func aaRecordedPaths(t *testing.T, dir string) []string {
	t.Helper()
	data, err := os.ReadFile(aaRecordPath(t, dir))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var rec struct {
		Entries []aaEntry `json:"entries"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("the record is no longer JSON: %v\n%s", err, data)
	}
	var paths []string
	for _, e := range rec.Entries {
		paths = append(paths, e.Path)
	}
	slices.Sort(paths)
	return paths
}

// aaIndex is the index against HEAD, "<status>\t<path>" per line, sorted.
func aaIndex(t *testing.T, dir string) []string {
	t.Helper()
	out := aaGit(t, dir, "diff", "--cached", "--name-status", "--no-renames")
	if out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	slices.Sort(lines)
	return lines
}

func aaSorted(s []string) []string {
	out := slices.Clone(s)
	slices.Sort(out)
	return out
}

func aaRefusals(res *overlay.AutoupdateAddResult) map[string]string {
	out := map[string]string{}
	for _, r := range res.Refused {
		out[r.Path] = fmt.Sprint(r.Reason)
	}
	return out
}

func aaRun(t *testing.T, cfg *config.Config) (*overlay.AutoupdateAddResult, error) {
	t.Helper()
	return overlay.AddAutoupdate(context.Background(), cfg)
}

// The 2026-10-24 leak, closed: the index holds the bump and nothing of the
// other session — not its script, not its edit inside the package directory,
// not a file whose name extends a recorded one. Every one of those is named as
// left unstaged; the consumed record is deleted.
func TestAddAutoupdateStagesExactlyTheRecordedUnchangedPaths(t *testing.T) {
	dir, cfg := aaOverlay(t)
	aaWriteRecord(t, dir, aaBumpEntries())

	res, err := aaRun(t, cfg)
	if err != nil {
		t.Fatalf("AddAutoupdate: %v", err)
	}
	if res == nil {
		t.Fatal("AddAutoupdate returned neither a result nor an error")
	}
	if got := aaIndex(t, dir); !slices.Equal(got, aaBumpIndex) {
		t.Errorf("index = %q, want exactly %q", got, aaBumpIndex)
	}
	if got := aaSorted(res.Staged); !slices.Equal(got, aaBumpPaths) {
		t.Errorf("Staged = %q, want %q", got, aaBumpPaths)
	}
	if got := aaSorted(res.Foreign); !slices.Equal(got, aaForeignPaths) {
		t.Errorf("Foreign = %q, want every dirty path outside the record %q", got, aaForeignPaths)
	}
	if len(res.Refused) != 0 || len(res.ForeignStaged) != 0 {
		t.Errorf("Refused = %v, ForeignStaged = %q, want none", res.Refused, res.ForeignStaged)
	}
	if _, err := os.Stat(aaRecordPath(t, dir)); !os.IsNotExist(err) {
		t.Errorf("the fully consumed record was kept (stat: %v); it holds %q", err, aaRecordedPaths(t, dir))
	}
}

// The hostile split of R2.11: a recorded path the maintainer already staged by
// hand is the record's own path, not foreign work in the index.
func TestAddAutoupdateStagesARecordedPathTheUserAlreadyStaged(t *testing.T) {
	dir, cfg := aaOverlay(t)
	aaWriteRecord(t, dir, aaBumpEntries())
	aaGit(t, dir, "add", "--", "dev-util/foo/Manifest")

	res, err := aaRun(t, cfg)
	if err != nil {
		t.Fatalf("AddAutoupdate: %v", err)
	}
	if res == nil {
		t.Fatal("AddAutoupdate returned neither a result nor an error")
	}
	if len(res.ForeignStaged) != 0 {
		t.Errorf("ForeignStaged = %q: a recorded path already in the index was taken for foreign work", res.ForeignStaged)
	}
	if got := aaIndex(t, dir); !slices.Equal(got, aaBumpIndex) {
		t.Errorf("index = %q, want exactly %q", got, aaBumpIndex)
	}
	if !slices.Contains(res.Staged, "dev-util/foo/Manifest") {
		t.Errorf("Staged = %q, want it to include the pre-staged Manifest", res.Staged)
	}
}

// R2.11: another session's staged work would ride into the next commit, so
// nothing is staged, the record is left whole, and the path is named.
func TestAddAutoupdateRefusesAForeignPathAlreadyInTheIndex(t *testing.T) {
	dir, cfg := aaOverlay(t)
	recPath := aaWriteRecord(t, dir, aaBumpEntries())
	before, _ := os.ReadFile(recPath)
	aaGit(t, dir, "add", "--", "scripts/validate.sh")

	res, _ := aaRun(t, cfg)
	if res == nil {
		t.Fatal("AddAutoupdate returned no result naming the foreign staged path")
	}
	if got := aaSorted(res.ForeignStaged); !slices.Equal(got, []string{"scripts/validate.sh"}) {
		t.Errorf("ForeignStaged = %q, want [scripts/validate.sh]", got)
	}
	if got := aaIndex(t, dir); !slices.Equal(got, []string{"M\tscripts/validate.sh"}) {
		t.Errorf("index = %q, want only the foreign path the user staged", got)
	}
	if len(res.Staged) != 0 {
		t.Errorf("Staged = %q, want nothing", res.Staged)
	}
	if after, _ := os.ReadFile(recPath); string(after) != string(before) {
		t.Errorf("the record changed although nothing was staged:\n%s", after)
	}
}

// R2.2, R2.5, R2.6: content or existence that moved since the Apply is
// refused with changed-since-apply, left unstaged, kept in the record and
// named only there; the rest of the bump is still staged and consumed.
func TestAddAutoupdateRefusesPathsChangedSinceTheApply(t *testing.T) {
	cases := map[string]struct {
		path   string
		change func(t *testing.T, dir string)
	}{
		"content edited again": {"dev-util/foo/Manifest", func(t *testing.T, dir string) {
			aaWrite(t, dir, "dev-util/foo/Manifest", aaManifest12)
		}},
		"recorded deletion recreated": {"dev-util/foo/foo-1.0.ebuild", func(t *testing.T, dir string) {
			aaWrite(t, dir, "dev-util/foo/foo-1.0.ebuild", aaEbuild10)
		}},
		"recorded file removed": {"dev-util/foo/foo-1.1.ebuild", func(t *testing.T, dir string) {
			aaRemove(t, dir, "dev-util/foo/foo-1.1.ebuild")
		}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir, cfg := aaOverlay(t)
			aaWriteRecord(t, dir, aaBumpEntries())
			tc.change(t, dir)

			res, _ := aaRun(t, cfg)
			if res == nil {
				t.Fatal("AddAutoupdate returned no result naming the refusal")
			}
			if got := aaRefusals(res); got[tc.path] != "changed-since-apply" || len(got) != 1 {
				t.Errorf("Refused = %v, want only %s: changed-since-apply", got, tc.path)
			}
			for _, line := range aaIndex(t, dir) {
				if strings.HasSuffix(line, "\t"+tc.path) {
					t.Errorf("the refused path is in the index: %q", line)
				}
			}
			var wantStaged []string
			for _, p := range aaBumpPaths {
				if p != tc.path {
					wantStaged = append(wantStaged, p)
				}
			}
			if got := aaSorted(res.Staged); !slices.Equal(got, wantStaged) {
				t.Errorf("Staged = %q, want the rest of the bump %q", got, wantStaged)
			}
			if got := aaRecordedPaths(t, dir); !slices.Equal(got, []string{tc.path}) {
				t.Errorf("record after the run = %q, want only the refused %s", got, tc.path)
			}
			if slices.Contains(res.Foreign, tc.path) {
				t.Errorf("Foreign names the refused %s; a refused path is named in Refused only", tc.path)
			}
		})
	}
}

// R2.3, hostile: the hash still matches, and that is exactly why it must not
// be staged — the matching content may be another session's.
func TestAddAutoupdateRefusesADirtyBeforeApplyPath(t *testing.T) {
	dir, cfg := aaOverlay(t)
	entries := aaBumpEntries()
	entries[0].DirtyBefore = true // dev-util/foo/Manifest
	aaWriteRecord(t, dir, entries)

	res, _ := aaRun(t, cfg)
	if res == nil {
		t.Fatal("AddAutoupdate returned no result naming the refusal")
	}
	if got := aaRefusals(res); got["dev-util/foo/Manifest"] != "dirty-before-apply" || len(got) != 1 {
		t.Errorf("Refused = %v, want only dev-util/foo/Manifest: dirty-before-apply", got)
	}
	if slices.Contains(aaIndex(t, dir), "M\tdev-util/foo/Manifest") {
		t.Error("the dirty-before-apply Manifest was staged")
	}
	if got := aaRecordedPaths(t, dir); !slices.Equal(got, []string{"dev-util/foo/Manifest"}) {
		t.Errorf("record after the run = %q, want only the refused Manifest", got)
	}
}

// R2.8: no record, or one with no entry, stages nothing — never a fallback to
// a bare add.
func TestAddAutoupdateWithAMissingOrEmptyRecordStagesNothing(t *testing.T) {
	cases := map[string]func(t *testing.T, dir string){
		"missing": func(*testing.T, string) {},
		"empty":   func(t *testing.T, dir string) { aaWriteRecordRaw(t, dir, `{"schema":1,"entries":[]}`) },
	}
	for name, arrange := range cases {
		t.Run(name, func(t *testing.T) {
			dir, cfg := aaOverlay(t)
			arrange(t, dir)

			res, err := aaRun(t, cfg)
			if err == nil || !strings.Contains(err.Error(), "no autoupdate record") {
				t.Errorf("AddAutoupdate error = %v, want one saying there is no autoupdate record", err)
			}
			if got := aaIndex(t, dir); len(got) != 0 {
				t.Errorf("index = %q, want nothing staged", got)
			}
			if res != nil && len(res.Staged) != 0 {
				t.Errorf("Staged = %q, want nothing", res.Staged)
			}
		})
	}
}
