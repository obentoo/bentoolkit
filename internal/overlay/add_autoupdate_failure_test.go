package overlay_test

// Authored for story 106, sub-task 3.1 — R2.9, R2.12.
//
// A record that cannot be trusted stages nothing; a git or record failure
// part-way reports what was staged and the failure. Shares the fixture
// (aaOverlay, aaWriteRecord, aaIndex, …) with add_autoupdate_test.go.
//
// Red on arrival: AddAutoupdate does not exist.

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// R2.9: every case carries the valid bump beside one bad entry, so a reader
// that drops the bad entry and stages the rest is caught.
func TestAddAutoupdateRefusesAHostileRecord(t *testing.T) {
	validJSON := `{"path":"dev-util/foo/foo-1.1.ebuild","package":"dev-util/foo","sha256":"` + aaEbuild11H + `","deleted":false,"dirty_before":false}`
	withBad := func(path, pkg string) string {
		return `{"schema":1,"entries":[` + validJSON + `,{"path":"` + path + `","package":"` + pkg + `","sha256":"` + aaManifestH + `","deleted":false,"dirty_before":false}]}`
	}
	cases := map[string]string{
		"unparseable":                     `{"schema":1,"entries":[` + validJSON,
		"schema 2":                        `{"schema":2,"entries":[` + validJSON + `]}`,
		"absolute path":                   withBad("/etc/passwd", aaPkg),
		"dotdot path":                     withBad("dev-util/foo/../../scripts/validate.sh", aaPkg),
		"path outside every scope":        withBad("scripts/validate.sh", aaPkg),
		"path in another package's scope": withBad("dev-util/bar/bar-1.0.ebuild", aaPkg),
		"tampered package":                withBad("scripts/validate.sh", "scripts/.."),
		"package that is not cat/name":    withBad("scripts/validate.sh", "scripts"),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir, cfg := aaOverlay(t)
			recPath := aaWriteRecordRaw(t, dir, content)

			res, err := aaRun(t, cfg)
			if err == nil || !strings.Contains(err.Error(), "autoupdate-written.json") {
				t.Errorf("AddAutoupdate error = %v, want one naming the record file", err)
			}
			if got := aaIndex(t, dir); len(got) != 0 {
				t.Errorf("index = %q, want nothing staged from an untrusted record", got)
			}
			if res != nil && len(res.Staged) != 0 {
				t.Errorf("Staged = %q, want nothing", res.Staged)
			}
			if after, _ := os.ReadFile(recPath); string(after) != content {
				t.Errorf("the untrusted record was changed:\n%s", after)
			}
		})
	}
}

// aaShimGit puts a git first on PATH that fails every `add` naming failPath
// and runs the real git otherwise.
func aaShimGit(t *testing.T, failPath string) {
	t.Helper()
	real := aaRealGit(t)
	t.Setenv("S106_REAL_GIT", real)
	shimDir := t.TempDir()
	script := `#!/bin/sh
isadd=
for a in "$@"; do [ "$a" = add ] && isadd=1; done
if [ -n "$isadd" ]; then
  for a in "$@"; do
    if [ "$a" = "` + failPath + `" ]; then echo "fatal: simulated failure adding $a" >&2; exit 128; fi
  done
fi
exec "` + real + `" "$@"
`
	if err := os.WriteFile(filepath.Join(shimDir, "git"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", shimDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if p, err := exec.LookPath("git"); err != nil || filepath.Dir(p) != shimDir {
		t.Fatalf("the git shim is not first on PATH: %s, %v", p, err)
	}
}

// R2.12, git half: whatever was staged before the failure is reported and
// consumed from the record; the path that failed stays recorded; the result
// and the error both come back.
func TestAddAutoupdateReportsWhatWasStagedWhenGitAddFails(t *testing.T) {
	dir, cfg := aaOverlay(t)
	aaWriteRecord(t, dir, aaBumpEntries())
	const failing = "dev-util/foo/Manifest"
	aaShimGit(t, failing)

	res, err := aaRun(t, cfg)
	if err == nil {
		t.Fatal("AddAutoupdate returned no error although git add failed")
	}
	if !strings.Contains(err.Error(), failing) {
		t.Errorf("error %q does not name the path git could not stage", err)
	}
	if res == nil {
		t.Fatal("AddAutoupdate returned no result alongside the error: what was staged is lost")
	}
	if slices.Contains(res.Staged, failing) {
		t.Errorf("Staged names %s, which git refused", failing)
	}
	index := aaIndex(t, dir)
	recorded := aaRecordedPaths(t, dir)
	for _, p := range res.Staged {
		if !slices.ContainsFunc(index, func(l string) bool { return strings.HasSuffix(l, "\t"+p) }) {
			t.Errorf("Staged names %s, which is not in the index %q", p, index)
		}
		if slices.Contains(recorded, p) {
			t.Errorf("the staged %s is still in the record", p)
		}
	}
	if !slices.Contains(recorded, failing) {
		t.Errorf("the record %q lost %s, which was never staged", recorded, failing)
	}
}

// R2.12, record half: staging succeeded, the record update did not. The
// staged paths stay staged and reported, and the failure is returned.
func TestAddAutoupdateReportsARecordUpdateFailure(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	dir, cfg := aaOverlay(t)
	recPath := aaWriteRecord(t, dir, aaBumpEntries())
	recDir := filepath.Dir(recPath)
	// The lock file exists, as any earlier Merge leaves it; the directory then
	// refuses the temporary file a rewrite needs.
	if err := os.WriteFile(filepath.Join(recDir, "autoupdate-written.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(recDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(recDir, 0o700) })

	res, err := aaRun(t, cfg)
	if err == nil {
		t.Fatal("AddAutoupdate returned no error although the record could not be updated")
	}
	if res == nil {
		t.Fatal("AddAutoupdate returned no result alongside the error")
	}
	if got := aaSorted(res.Staged); !slices.Equal(got, aaBumpPaths) {
		t.Errorf("Staged = %q, want the whole bump %q", got, aaBumpPaths)
	}
	if got := aaIndex(t, dir); !slices.Equal(got, aaBumpIndex) {
		t.Errorf("index = %q, want %q", got, aaBumpIndex)
	}
}
