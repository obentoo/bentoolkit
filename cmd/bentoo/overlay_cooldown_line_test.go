package main

// An installed version releases the masked versions of its own release line
// and of no other, in `cooldown sweep` (the apply-start sweep is the same
// function) and in the `installed` column of `cooldown status`.

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const twoLinesRegistry = `["dev-test/two@stable"]
url = "https://example.org/two/releases"
parser = "regex"
pattern = 'v([0-9.]+)'
series = '^26\.8\.'

["dev-test/two@testing"]
url = "https://example.org/two/releases"
parser = "regex"
pattern = 'v([0-9.]+)'
series = '^27\.2\.'
`

// plantTwoLines masks one version of each line and installs the testing one.
func plantTwoLines(t *testing.T, c *testCLI) (pkgdbRoot string) {
	t.Helper()
	plantCooldown(t, c,
		cooldownCmdEntry{"dev-test/two", "26.8.4", cooldownCmdRecent, "autoupdate", ""},
		cooldownCmdEntry{"dev-test/two", "27.2.0", cooldownCmdRecent, "autoupdate", ""},
	)
	mask := filepath.Join(c.Overlay(), "profiles", "package.mask")
	text := cooldownCmdFile(t, c, "profiles/package.mask")
	for version, line := range map[string]string{"26.8.4": "dev-test/two@stable", "27.2.0": "dev-test/two@testing"} {
		atom := "\n=dev-test/two-" + version
		text = strings.Replace(text, " origin=autoupdate"+atom, " origin=autoupdate line="+line+atom, 1)
	}
	pkgdbRoot = t.TempDir()
	installed := filepath.Join(pkgdbRoot, "var", "db", "pkg", "dev-test", "two-27.2.0")
	if err := os.MkdirAll(installed, 0o755); err != nil {
		t.Fatal(err)
	}
	for path, body := range map[string]string{
		mask: text,
		filepath.Join(c.Overlay(), ".autoupdate", "packages.toml"): twoLinesRegistry,
		filepath.Join(installed, "SLOT"):                           "0\n",
		filepath.Join(installed, "repository"):                     "bentoo\n",
	} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return pkgdbRoot
}

func TestCooldownSweepCmd_AnInstalledVersionReleasesItsOwnLineOnly(t *testing.T) {
	c := newTestCLI(t)
	root := plantTwoLines(t, c)

	stdout, stderr, code := c.Run("overlay", "cooldown", "sweep", "--pkgdb-root", root)
	if code != 0 {
		t.Fatalf("sweep exited %d\nstderr: %s", code, stderr)
	}
	if !strings.Contains(stdout, "dev-test/two-27.2.0 (installed)") {
		t.Errorf("the installed testing version was not released:\n%s", stdout)
	}
	expectAtoms(t, c, "=dev-test/two-26.8.4")
}

func TestCooldownStatus_InstalledAnswersForTheEntrysLine(t *testing.T) {
	c := newTestCLI(t)
	root := plantTwoLines(t, c)

	stdout, stderr, code := c.Run("overlay", "cooldown", "status", "--json", "--pkgdb-root", root)
	if code != 0 {
		t.Fatalf("status exited %d\nstderr: %s", code, stderr)
	}
	var rows []struct {
		Version   string `json:"version"`
		Installed *bool  `json:"installed"`
	}
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatalf("stdout is not a JSON array: %v\n%s", err, stdout)
	}
	got := map[string]bool{}
	for _, r := range rows {
		if r.Installed == nil {
			t.Fatalf("installed is null for %s", r.Version)
		}
		got[r.Version] = *r.Installed
	}
	if len(got) != 2 || got["26.8.4"] || !got["27.2.0"] {
		t.Errorf("installed = %v, want 27.2.0 only", got)
	}
}

func TestCooldownConfirm_LeavesTheOtherLineMasked(t *testing.T) {
	c := newTestCLI(t)
	plantTwoLines(t, c)

	if _, stderr, code := c.Run("overlay", "cooldown", "confirm", "=dev-test/two-27.2.0"); code != 0 {
		t.Fatalf("confirm exited %d\nstderr: %s", code, stderr)
	}
	expectAtoms(t, c, "=dev-test/two-26.8.4")
}
