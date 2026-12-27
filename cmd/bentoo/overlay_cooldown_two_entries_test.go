package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

// plantLine masks two versions of one release line of pkg, days apart, over
// their installable 1.0, with a registry record pinned to the latest.
func plantLine(t *testing.T, c *testCLI, pkg string, maturingDays, latestDays int) {
	t.Helper()
	ago := func(days int) time.Time { return time.Now().UTC().AddDate(0, 0, -days).Truncate(time.Second) }
	plantCooldown(t, c,
		cooldownCmdEntry{pkg, "1.1", ago(maturingDays), "autoupdate", ""},
		cooldownCmdEntry{pkg, "1.2", ago(latestDays), "autoupdate", ""},
	)
	cooldownCmdEbuild(t, c, pkg, "1.0")
	mask := filepath.Join(c.Overlay(), "profiles", "package.mask")
	data, err := os.ReadFile(mask)
	if err != nil {
		t.Fatal(err)
	}
	text := strings.ReplaceAll(string(data), " origin=autoupdate\n", " origin=autoupdate line="+pkg+"\n")
	record := "[\"" + pkg + "\"]\nurl = \"https://example.org/rel-fix\"\nparser = \"regex\"\npattern = 'v([0-9.]+)'\nversion = \"1.2\"\n"
	for path, body := range map[string]string{mask: text, filepath.Join(c.Overlay(), ".autoupdate", "packages.toml"): record} {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// status lists both versions of a line, each with its own release date.
func TestCooldownStatus_BothVersionsOfALineHaveTheirOwnDate(t *testing.T) {
	c := newTestCLI(t)
	plantLine(t, c, "dev-test/fast", 5, 1)
	stdout, stderr, code := c.Run("overlay", "cooldown", "status", "--json")
	if code != 0 {
		t.Fatalf("status exited %d: %s", code, stderr)
	}
	var rows []struct{ Version, Since, Eligible string }
	if err := json.Unmarshal([]byte(stdout), &rows); err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 || rows[0].Version != "1.1" || rows[1].Version != "1.2" {
		t.Fatalf("rows = %+v, want 1.1 and 1.2", rows)
	}
	for _, r := range rows {
		since, _ := time.Parse(time.RFC3339, r.Since)
		if want := since.AddDate(0, 0, 7).Format(time.RFC3339); r.Eligible != want {
			t.Errorf("%s eligible %s, want %s", r.Version, r.Eligible, want)
		}
	}
}

// sweep releases the version whose days are over and leaves the latest waiting;
// confirm on the latest releases both.
func TestCooldownSweepAndConfirm_ALineWithTwoVersions(t *testing.T) {
	c := newTestCLI(t)
	plantLine(t, c, "dev-test/fast", 8, 1)
	if stdout, stderr, code := c.Run("overlay", "cooldown", "sweep"); code != 0 || !strings.Contains(stdout, "=dev-test/fast-1.1 (elapsed)") {
		t.Fatalf("sweep exited %d\n%s%s", code, stdout, stderr)
	}
	expectAtoms(t, c, "=dev-test/fast-1.2")

	for _, tc := range []struct {
		version string
		left    []string
	}{{"1.1", []string{"=dev-test/fast-1.2"}}, {"1.2", nil}} {
		plantLine(t, c, "dev-test/fast", 5, 1)
		if _, stderr, code := c.Run("overlay", "cooldown", "confirm", "=dev-test/fast-"+tc.version); code != 0 {
			t.Fatalf("confirm %s exited %d: %s", tc.version, code, stderr)
		}
		expectAtoms(t, c, tc.left...)
	}
}

// add prints when the version it masked is released, not when an older masked
// version of the package is.
func TestCooldownAdd_PrintsTheDateOfTheVersionAdded(t *testing.T) {
	c := newTestCLI(t)
	plantLine(t, c, "dev-test/fast", 5, 1)
	cooldownCmdEbuild(t, c, "dev-test/fast", "1.3")
	stdout, stderr, code := c.Run("overlay", "cooldown", "add", "=dev-test/fast-1.3")
	if code != 0 {
		t.Fatalf("add exited %d: %s", code, stderr)
	}
	if day := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02"); !strings.Contains(stdout, "eligible "+day) {
		t.Errorf("printed %q, want it eligible on %s", strings.TrimSpace(stdout), day)
	}
}

// An advisory on both masked versions, or an elapsed maturing one, leaves no
// masked leftover, and --clean prunes what the release made redundant.
func TestApplyAll_AReleasedLineLeavesNothingBehind(t *testing.T) {
	var swept []string
	c := releaseCLI(t, &swept)
	plantLine(t, c, "dev-test/fast", 5, 1)
	seedCooldownPending(t, c)
	stdout, stderr, code := c.Run("overlay", "autoupdate", "--apply", "all", "--clean")
	if code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, stdout, stderr)
	}
	expectAtoms(t, c)
	if want := []string{"dev-test/fast-1.0", "dev-test/fast-1.1"}; !reflect.DeepEqual(swept, want) {
		t.Errorf("swept %v, want %v", swept, want)
	}
}

// add masks a version of a cooldown_with group as an event of its own: it opens the
// next set, and confirming the pair masked before it leaves it waiting.
func TestCooldownAdd_AGroupedVersionOpensTheNextSet(t *testing.T) {
	const a, b = "dev-test/lead", "dev-test/mate"
	c := newTestCLI(t)
	old := time.Now().UTC().AddDate(0, 0, -5).Truncate(time.Second)
	plantCooldown(t, c, cooldownCmdEntry{a, "1.1", old, "autoupdate", a + "," + b}, cooldownCmdEntry{b, "1.1", old, "autoupdate", a + "," + b})
	cooldownCmdEbuild(t, c, a, "1.2")
	var records strings.Builder
	for pkg, partner := range map[string]string{a: b, b: a} {
		records.WriteString("[\"" + pkg + "\"]\nurl = \"https://example.org/rel\"\nparser = \"regex\"\npattern = 'v([0-9.]+)'\nversion = \"1.1\"\ncooldown_with = [\"" + partner + "\"]\n\n")
	}
	if err := os.WriteFile(filepath.Join(c.Overlay(), ".autoupdate", "packages.toml"), []byte(records.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, code := c.Run("overlay", "cooldown", "add", "="+a+"-1.2")
	if day := time.Now().UTC().AddDate(0, 0, 7).Format("2006-01-02"); code != 0 || !strings.Contains(stdout, "eligible "+day) {
		t.Fatalf("add exited %d, printed %q, want it eligible on %s\n%s", code, strings.TrimSpace(stdout), day, stderr)
	}
	mask, err := os.ReadFile(filepath.Join(c.Overlay(), "profiles", "package.mask"))
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(mask), " first="); n != 1 {
		t.Errorf("first= written %d times, want on the added version alone:\n%s", n, mask)
	}
	if _, stderr, code := c.Run("overlay", "cooldown", "confirm", "="+b+"-1.1"); code != 0 {
		t.Fatalf("confirm exited %d: %s", code, stderr)
	}
	expectAtoms(t, c, "="+a+"-1.2")
}
