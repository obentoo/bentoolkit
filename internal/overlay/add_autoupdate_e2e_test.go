package overlay_test

// Authored for story 106, sub-task 4.1 — R1.1, R1.10, R2.1, R2.2, R2.4, R2.11.
//
// The 2026-10-24 scenario on a real repository, through the production
// pieces only: the overlay's own GitRunner as written.Git (design C1: it
// gains Run and satisfies Git directly), the record written by written.Merge,
// read by AddAutoupdate. The Apply itself is simulated by the files a bump
// writes, between the two snapshots, in the order applyRecorded runs them
// (Dir → Load → Snapshot → Apply → Snapshot → Diff → Merge).
//
// Shares the fixture helpers (aaOverlay's aaGit, aaWrite, aaIndex, …) with
// add_autoupdate_test.go. Test names match the validation filter
// 'AutoupdateEndToEnd'.
//
// Red on arrival: the written package, GitRunner.Run and AddAutoupdate do not
// exist.

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/git"
	"github.com/obentoo/bentoolkit/internal/common/written"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// e2eOverlay commits foo-1.0 and bar-2.0 and returns the checkout and its
// config; nothing is dirty yet.
func e2eOverlay(t *testing.T) (string, *config.Config) {
	t.Helper()
	dir := t.TempDir()
	aaGit(t, dir, "init", "-q")
	for rel, content := range map[string]string{
		"profiles/repo_name":                  "bentoo\n",
		"metadata/layout.conf":                "masters = gentoo\n",
		"scripts/validate.sh":                 "#!/bin/sh\n",
		".autoupdate/packages.toml":           "[dev-util.foo]\nversion = \"1.0\"\n[dev-util.bar]\nversion = \"2.0\"\n",
		"dev-util/foo/foo-1.0.ebuild":         aaEbuild10,
		"dev-util/foo/Manifest":               aaManifest10,
		"dev-util/foo/metadata.xml":           "<pkgmetadata/>\n",
		"metadata/md5-cache/dev-util/foo-1.0": "EAPI=8\nDESCRIPTION=foo 1.0\n",
		"dev-util/bar/bar-2.0.ebuild":         "EAPI=8\n# bar-2.0\n",
		"dev-util/bar/Manifest":               "DIST bar-2.0.tar.gz 20 BLAKE2B ee SHA512 ff\n",
	} {
		aaWrite(t, dir, rel, content)
	}
	aaGit(t, dir, "add", "-A")
	aaGit(t, dir, "commit", "-q", "-m", "init")
	return dir, &config.Config{Overlay: config.OverlayConfig{Path: dir, Remote: "origin"}}
}

// e2eApply records one simulated Apply of pkg exactly as the wiring does.
func e2eApply(t *testing.T, dir, pkg string, apply func()) {
	t.Helper()
	ctx := context.Background()
	var g written.Git = git.NewGitRunner(dir)
	recDir, err := written.Dir(ctx, g)
	if err != nil {
		t.Fatalf("Dir: %v", err)
	}
	prior, err := written.Load(recDir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	before, err := written.Snapshot(ctx, g, written.Scope(pkg))
	if err != nil {
		t.Fatalf("Snapshot before %s: %v", pkg, err)
	}
	apply()
	after, err := written.Snapshot(ctx, g, written.Scope(pkg))
	if err != nil {
		t.Fatalf("Snapshot after %s: %v", pkg, err)
	}
	if err := written.Merge(recDir, written.Diff(before, after, prior, pkg)); err != nil {
		t.Fatalf("Merge %s: %v", pkg, err)
	}
}

func e2eBumpFoo(t *testing.T, dir string) func() {
	return func() {
		aaWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", aaEbuild11)
		aaWrite(t, dir, "dev-util/foo/Manifest", aaManifest11)
		aaWrite(t, dir, "metadata/md5-cache/dev-util/foo-1.1", aaCache11)
		aaWrite(t, dir, ".autoupdate/packages.toml", "[dev-util.foo]\nversion = \"1.1\"\n[dev-util.bar]\nversion = \"2.0\"\n")
		aaRemove(t, dir, "dev-util/foo/foo-1.0.ebuild")
	}
}

// The leak, reproduced and closed. Another session's script edit is there
// before the Apply; after it, that session edits a file inside the package
// directory and the maintainer touches a recorded file again. The index ends
// up with exactly the recorded, unchanged paths; the re-edited file is
// refused; both foreign edits are named and left alone.
func TestAutoupdateEndToEndStagesOnlyTheBump(t *testing.T) {
	dir, cfg := e2eOverlay(t)
	aaWrite(t, dir, "scripts/validate.sh", aaForeign)

	e2eApply(t, dir, aaPkg, e2eBumpFoo(t, dir))
	e2eAssertRecordShape(t, dir)

	aaWrite(t, dir, "dev-util/foo/metadata.xml", aaForeign)
	aaWrite(t, dir, "dev-util/foo/Manifest", aaManifest12)

	res, _ := e2eAddAutoupdate(t, cfg)
	want := []string{
		"A\tdev-util/foo/foo-1.1.ebuild",
		"A\tmetadata/md5-cache/dev-util/foo-1.1",
		"D\tdev-util/foo/foo-1.0.ebuild",
		"M\t.autoupdate/packages.toml",
	}
	slices.Sort(want)
	if got := aaIndex(t, dir); !slices.Equal(got, want) {
		t.Errorf("index = %q, want exactly %q", got, want)
	}
	if got := aaRefusals(res); got["dev-util/foo/Manifest"] != "changed-since-apply" || len(got) != 1 {
		t.Errorf("Refused = %v, want only dev-util/foo/Manifest: changed-since-apply", got)
	}
	if got := aaSorted(res.Foreign); !slices.Equal(got, []string{"dev-util/foo/metadata.xml", "scripts/validate.sh"}) {
		t.Errorf("Foreign = %q, want the two foreign edits", got)
	}
}

// R1.10 across runs, before anything is consumed: foo, then bar — both rewrite
// the shared packages.toml — then foo again, which also removes the 1.1 ebuild
// the first run created and never committed. Each later run finds the earlier
// runs' own writes dirty; none of that is dirt from another session, so
// nothing is refused and the whole series is staged.
func TestAutoupdateEndToEndChainedAppliesStageWithoutRefusal(t *testing.T) {
	dir, cfg := e2eOverlay(t)

	e2eApply(t, dir, aaPkg, e2eBumpFoo(t, dir))
	e2eApply(t, dir, "dev-util/bar", func() {
		aaWrite(t, dir, "dev-util/bar/bar-2.1.ebuild", "EAPI=8\n# bar-2.1\n")
		aaWrite(t, dir, "dev-util/bar/Manifest", "DIST bar-2.1.tar.gz 21 BLAKE2B ee SHA512 ff\n")
		aaWrite(t, dir, ".autoupdate/packages.toml", "[dev-util.foo]\nversion = \"1.1\"\n[dev-util.bar]\nversion = \"2.1\"\n")
	})
	e2eApply(t, dir, aaPkg, func() {
		aaWrite(t, dir, "dev-util/foo/foo-1.2.ebuild", "EAPI=8\n# foo-1.2\n")
		aaWrite(t, dir, "dev-util/foo/Manifest", aaManifest12)
		aaWrite(t, dir, ".autoupdate/packages.toml", "[dev-util.foo]\nversion = \"1.2\"\n[dev-util.bar]\nversion = \"2.1\"\n")
		aaRemove(t, dir, "dev-util/foo/foo-1.1.ebuild")
	})

	res, err := e2eAddAutoupdate(t, cfg)
	if err != nil {
		t.Errorf("AddAutoupdate: %v", err)
	}
	if len(res.Refused) != 0 {
		t.Errorf("Refused = %v: an earlier recorded Apply's own write was taken for another session's", res.Refused)
	}
	want := []string{
		"A\tdev-util/bar/bar-2.1.ebuild",
		"A\tdev-util/foo/foo-1.2.ebuild",
		"A\tmetadata/md5-cache/dev-util/foo-1.1",
		"D\tdev-util/foo/foo-1.0.ebuild",
		"M\t.autoupdate/packages.toml",
		"M\tdev-util/bar/Manifest",
		"M\tdev-util/foo/Manifest",
	}
	slices.Sort(want)
	if got := aaIndex(t, dir); !slices.Equal(got, want) {
		t.Errorf("index = %q, want exactly %q", got, want)
	}
	if len(res.Foreign) != 0 {
		t.Errorf("Foreign = %q, want none: every dirty path is the series' own", res.Foreign)
	}
}

// R2.11 on the real flow: work another session staged blocks the whole run.
func TestAutoupdateEndToEndPreStagedForeignFileStagesNothing(t *testing.T) {
	dir, cfg := e2eOverlay(t)
	e2eApply(t, dir, aaPkg, e2eBumpFoo(t, dir))
	recPath := aaRecordPath(t, dir)
	before, err := os.ReadFile(recPath)
	if err != nil {
		t.Fatalf("the apply left no record: %v", err)
	}
	aaWrite(t, dir, "scripts/validate.sh", aaForeign)
	aaGit(t, dir, "add", "--", "scripts/validate.sh")

	res, _ := e2eAddAutoupdate(t, cfg)
	if got := res.ForeignStaged; !slices.Equal(got, []string{"scripts/validate.sh"}) {
		t.Errorf("ForeignStaged = %q, want [scripts/validate.sh]", got)
	}
	if got := aaIndex(t, dir); !slices.Equal(got, []string{"M\tscripts/validate.sh"}) {
		t.Errorf("index = %q, want only the other session's staged file", got)
	}
	if after, _ := os.ReadFile(recPath); string(after) != string(before) {
		t.Error("the record changed although nothing was staged")
	}
}

// e2eAssertRecordShape checks the data contract between Merge and
// AddAutoupdate on the file itself: every entry carries the fields the stager
// decides on — a path, a cat/name package, and a hash or a deletion mark.
func e2eAssertRecordShape(t *testing.T, dir string) {
	t.Helper()
	data, err := os.ReadFile(aaRecordPath(t, dir))
	if err != nil {
		t.Fatalf("the apply left no record: %v", err)
	}
	var rec struct {
		Schema  int              `json:"schema"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(data, &rec); err != nil {
		t.Fatalf("the record is not JSON: %v\n%s", err, data)
	}
	if rec.Schema != 1 || len(rec.Entries) == 0 {
		t.Fatalf("record schema %d with %d entries, want schema 1 and the bump", rec.Schema, len(rec.Entries))
	}
	for _, e := range rec.Entries {
		p, _ := e["path"].(string)
		sha, _ := e["sha256"].(string)
		deleted, _ := e["deleted"].(bool)
		if p == "" || e["package"] != aaPkg || (sha == "") == !deleted {
			t.Errorf("record entry %v lacks a path, the package %q, or exactly one of a hash and a deletion mark", e, aaPkg)
		}
	}
}

// e2eAddAutoupdate runs the stager and fails the test when it returns no
// result to inspect.
func e2eAddAutoupdate(t *testing.T, cfg *config.Config) (*overlay.AutoupdateAddResult, error) {
	t.Helper()
	res, err := aaRun(t, cfg)
	if res == nil {
		t.Fatalf("AddAutoupdate returned no result (err %v)", err)
	}
	return res, err
}
