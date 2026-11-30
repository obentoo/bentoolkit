package main

// Authored for story 106, sub-task 3.2 — R2.7, R2.8, R2.10, R3.1, R4.3.
//
// `bentoo overlay add --autoupdate`, driven end to end through the testCLI
// harness (testcli_test.go): exit 0 when every recorded path was staged, 1
// when any was refused (after staging the rest) or no record exists, a usage
// error with paths, and bare `overlay add` unchanged. The record is the
// literal JSON of the data model, at <git-dir>/bentoo/autoupdate-written.json.
// Assertions on staging read the index back with git; assertions on output
// read stdout and stderr together, since the contract fixes what is named,
// not on which stream, and match a file's base name, since the existing
// status listing groups files under their package.
//
// The test names match the task's validation filter 'OverlayAdd'.
//
// Red on arrival: `overlay add` has no --autoupdate flag.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	oaManifestH = "0099515e22dc5c86f100cce5002c3e7fa7e6cac52c223f2562b26fe33b6e1605" // "DIST foo-1.1.tar.gz 10 BLAKE2B aa SHA512 bb\n"
	oaEbuild11H = "17a40d2468af5d1195e7afc2228e2ad2d26ee21786e2eb07d39ae6e6b408f2fd" // "EAPI=8\n# foo-1.1\n"
	oaRecord    = `{"schema":1,"entries":[` +
		`{"path":"dev-util/foo/Manifest","package":"dev-util/foo","sha256":"` + oaManifestH + `","deleted":false,"dirty_before":false},` +
		`{"path":"dev-util/foo/foo-1.0.ebuild","package":"dev-util/foo","sha256":"","deleted":true,"dirty_before":false},` +
		`{"path":"dev-util/foo/foo-1.1.ebuild","package":"dev-util/foo","sha256":"` + oaEbuild11H + `","deleted":false,"dirty_before":false}` +
		`]}`
)

var oaBumpIndex = []string{
	"A\tdev-util/foo/foo-1.1.ebuild",
	"D\tdev-util/foo/foo-1.0.ebuild",
	"M\tdev-util/foo/Manifest",
}

func oaGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=S106", "-c", "user.email=s106@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimRight(string(out), "\n")
}

func oaWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// oaOverlay turns the harness overlay into a repository holding foo-1.0, then
// leaves the bump to 1.1 in the working tree beside another session's edit of
// scripts/validate.sh. withRecord writes the bump's record.
func oaOverlay(t *testing.T, c *testCLI, withRecord bool) string {
	t.Helper()
	dir := c.Overlay()
	oaGit(t, dir, "init", "-q")
	oaWrite(t, dir, "profiles/repo_name", "bentoo\n")
	oaWrite(t, dir, "metadata/layout.conf", "masters = gentoo\n")
	oaWrite(t, dir, "scripts/validate.sh", "#!/bin/sh\n")
	oaWrite(t, dir, "dev-util/foo/foo-1.0.ebuild", "EAPI=8\n# foo-1.0\n")
	oaWrite(t, dir, "dev-util/foo/Manifest", "DIST foo-1.0.tar.gz 10 BLAKE2B aa SHA512 bb\n")
	oaGit(t, dir, "add", "-A")
	oaGit(t, dir, "commit", "-q", "-m", "init")

	oaWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", "EAPI=8\n# foo-1.1\n")
	oaWrite(t, dir, "dev-util/foo/Manifest", "DIST foo-1.1.tar.gz 10 BLAKE2B aa SHA512 bb\n")
	if err := os.Remove(filepath.Join(dir, "dev-util/foo/foo-1.0.ebuild")); err != nil {
		t.Fatal(err)
	}
	oaWrite(t, dir, "scripts/validate.sh", "local edit by another session\n")

	if withRecord {
		rec := oaRecordPath(t, dir)
		if err := os.MkdirAll(filepath.Dir(rec), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(rec, []byte(oaRecord), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func oaRecordPath(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(oaGit(t, dir, "rev-parse", "--absolute-git-dir"), "bentoo", "autoupdate-written.json")
}

func oaIndex(t *testing.T, dir string) []string {
	t.Helper()
	out := oaGit(t, dir, "diff", "--cached", "--name-status", "--no-renames")
	if out == "" {
		return nil
	}
	lines := strings.Split(out, "\n")
	slices.Sort(lines)
	return lines
}

func TestOverlayAddHelpDescribesAutoupdate(t *testing.T) {
	stdout, stderr, code := newTestCLI(t).Run("overlay", "add", "--help")
	if code != 0 {
		t.Fatalf("`overlay add --help` exited %d: %s", code, stderr)
	}
	// The flag's own help line must say what it stages: the files an
	// autoupdate apply recorded. Its presence alone describes nothing.
	var line string
	for _, l := range strings.Split(stdout, "\n") {
		if strings.Contains(l, "--autoupdate") {
			line = strings.ToLower(l)
		}
	}
	if line == "" {
		t.Fatalf("`overlay add --help` does not list --autoupdate:\n%s", stdout)
	}
	if !strings.Contains(line, "record") && !strings.Contains(line, "apply") {
		t.Errorf("the --autoupdate help line does not say it stages what an autoupdate apply recorded: %q", line)
	}
}

// Everything recorded is unchanged: exit 0, the index holds the bump only,
// and the other session's script is named as left unstaged.
func TestOverlayAddAutoupdateStagesTheBumpAndExitsZero(t *testing.T) {
	c := newTestCLI(t)
	dir := oaOverlay(t, c, true)

	stdout, stderr, code := c.Run("overlay", "add", "--autoupdate")
	if code != 0 {
		t.Fatalf("exit %d, want 0\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	if got := oaIndex(t, dir); !slices.Equal(got, oaBumpIndex) {
		t.Errorf("index = %q, want exactly %q", got, oaBumpIndex)
	}
	out := stdout + stderr
	if !strings.Contains(out, "validate.sh") {
		t.Errorf("the output does not name the foreign path left unstaged:\n%s", out)
	}
	if !strings.Contains(out, "foo-1.1.ebuild") {
		t.Errorf("the output does not name what was staged:\n%s", out)
	}
}

// R2.7: a refusal exits 1, after the others are staged, and names the path and
// its reason.
func TestOverlayAddAutoupdateRefusalExitsOneAfterStagingTheRest(t *testing.T) {
	c := newTestCLI(t)
	dir := oaOverlay(t, c, true)
	oaWrite(t, dir, "dev-util/foo/Manifest", "DIST foo-1.2.tar.gz 12 BLAKE2B cc SHA512 dd\n")

	stdout, stderr, code := c.Run("overlay", "add", "--autoupdate")
	if code != 1 {
		t.Errorf("exit %d, want 1\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
	}
	want := []string{"A\tdev-util/foo/foo-1.1.ebuild", "D\tdev-util/foo/foo-1.0.ebuild"}
	if got := oaIndex(t, dir); !slices.Equal(got, want) {
		t.Errorf("index = %q, want the unrefused paths %q", got, want)
	}
	out := stdout + stderr
	if !strings.Contains(out, "Manifest") || !strings.Contains(out, "changed-since-apply") {
		t.Errorf("the output does not name the refused Manifest and its reason:\n%s", out)
	}
}

// R2.8: no record is exit 1 with the message, and never a fallback to the
// bare `git add .` that leaked the other session's work.
func TestOverlayAddAutoupdateWithoutARecordExitsOne(t *testing.T) {
	c := newTestCLI(t)
	dir := oaOverlay(t, c, false)

	stdout, stderr, code := c.Run("overlay", "add", "--autoupdate")
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if out := stdout + stderr; !strings.Contains(out, "no autoupdate record") {
		t.Errorf("the output does not say there is no autoupdate record:\n%s", out)
	}
	if got := oaIndex(t, dir); len(got) != 0 {
		t.Errorf("index = %q, want nothing staged", got)
	}
}

// R2.10: the flag and explicit paths are exclusive; with a record and a bump
// present, a wrongly accepted combination would stage something.
func TestOverlayAddAutoupdateWithPathsIsAUsageError(t *testing.T) {
	c := newTestCLI(t)
	dir := oaOverlay(t, c, true)
	recPath := oaRecordPath(t, dir)

	for _, args := range [][]string{
		{"overlay", "add", "--autoupdate", "dev-util/foo"},
		{"overlay", "add", "scripts/validate.sh", "--autoupdate"},
	} {
		stdout, stderr, code := c.Run(args...)
		if code != 1 {
			t.Errorf("%q: exit %d, want 1 (usage error)\nstdout:\n%s\nstderr:\n%s", args, code, stdout, stderr)
		}
		if !strings.Contains(stderr, "--autoupdate") {
			t.Errorf("%q: the usage error does not name --autoupdate:\n%s", args, stderr)
		}
		if got := oaIndex(t, dir); len(got) != 0 {
			t.Errorf("%q: index = %q, want nothing staged", args, got)
		}
	}
	if data, err := os.ReadFile(recPath); err != nil || string(data) != oaRecord {
		t.Errorf("the record changed: %q, %v", data, err)
	}
}

// R3.1 — a characterization guard, green before and after the story: without
// the flag a record changes nothing. Bare add still stages every change (the
// unsafe behaviour the docs now warn about) and a path argument still stages
// just that path; the record is neither read nor consumed.
func TestOverlayAddWithoutAutoupdateKeepsBareAddBehaviour(t *testing.T) {
	c := newTestCLI(t)
	dir := oaOverlay(t, c, true)
	recPath := oaRecordPath(t, dir)

	if _, stderr, code := c.Run("overlay", "add", "scripts/validate.sh"); code != 0 {
		t.Fatalf("`overlay add scripts/validate.sh` exited %d: %s", code, stderr)
	}
	if got := oaIndex(t, dir); !slices.Equal(got, []string{"M\tscripts/validate.sh"}) {
		t.Errorf("after `overlay add <path>` index = %q, want only that path", got)
	}

	if _, stderr, code := c.Run("overlay", "add"); code != 0 {
		t.Fatalf("bare `overlay add` exited %d: %s", code, stderr)
	}
	want := append(slices.Clone(oaBumpIndex), "M\tscripts/validate.sh")
	slices.Sort(want)
	if got := oaIndex(t, dir); !slices.Equal(got, want) {
		t.Errorf("after bare `overlay add` index = %q, want every change %q", got, want)
	}
	if data, err := os.ReadFile(recPath); err != nil || string(data) != oaRecord {
		t.Errorf("bare add touched the record: %q, %v", data, err)
	}
}
