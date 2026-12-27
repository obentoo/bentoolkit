package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/advisory"
	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// advisesURL answers that every version of one upstream fixes an advisory.
type advisesURL string

func (f advisesURL) Lookup(_ context.Context, url, _, _ string) (advisory.Answer, error) {
	if url == string(f) {
		return advisory.Answer{Fixes: []string{"CVE-2026-1234"}}, nil
	}
	return advisory.Answer{}, nil
}

// releaseCLI plants rel-fix-1.1 and rel-wait-1.1, masked an hour ago over their
// 1.0, and answers that only rel-fix fixes an advisory. The sweep records what
// it was asked to remove and removes nothing.
func releaseCLI(t *testing.T, swept *[]string) *testCLI {
	t.Helper()
	t.Setenv(advisoryLookupEnv, "")
	c := newTestCLI(t, withDeps(func(d *deps) {
		d.newAdvisoryFinder = func(*slog.Logger, time.Duration) autoupdate.AdvisoryFinder {
			return advisesURL("https://example.org/rel-fix")
		}
		d.sweepExecutor = func(_ context.Context, _ string, batch autoupdate.SweepBatch, _ ...autoupdate.SweepOption) autoupdate.SweepReport {
			for _, dir := range batch.Dirs {
				for _, v := range dir.Remove {
					*swept = append(*swept, dir.Atom+"-"+v)
				}
			}
			return autoupdate.SweepReport{}
		}
	}))
	plantCooldown(t, c,
		cooldownCmdEntry{"dev-test/rel-fix", "1.1", cooldownCmdRecent, "autoupdate", ""},
		cooldownCmdEntry{"dev-test/rel-wait", "1.1", cooldownCmdRecent, "autoupdate", ""},
	)
	mask := filepath.Join(c.Overlay(), "profiles", "package.mask")
	data, err := os.ReadFile(mask)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	var registryText strings.Builder
	for _, name := range []string{"rel-fix", "rel-wait"} {
		pkg := "dev-test/" + name
		text = strings.Replace(text, " origin=autoupdate\n="+pkg+"-", " origin=autoupdate line="+pkg+"\n="+pkg+"-", 1)
		registryText.WriteString(`["` + pkg + `"]
url = "https://example.org/` + name + `"
parser = "regex"
pattern = 'v([0-9.]+)'
version = "1.1"

`)
		cooldownCmdEbuild(t, c, pkg, "1.0")
	}
	if err := os.WriteFile(mask, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(c.Overlay(), ".autoupdate", "packages.toml"), []byte(registryText.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	return c
}

// An advisory published after the version was masked releases it at the next
// apply, and --clean then removes the version only the mask was keeping.
func TestApplyAll_AnAdvisoryReleasesAMaskedVersion(t *testing.T) {
	cases := []struct {
		name  string
		args  []string
		swept []string
	}{
		{"without --clean", nil, nil},
		{"with --clean", []string{"--clean"}, []string{"dev-test/rel-fix-1.0"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var swept []string
			c := releaseCLI(t, &swept)
			seedCooldownPending(t, c)

			stdout, stderr, code := c.Run(append([]string{"overlay", "autoupdate", "--apply", "all"}, tc.args...)...)
			if code != 0 {
				t.Fatalf("exited %d\nstdout:\n%s\nstderr:\n%s", code, stdout, stderr)
			}
			if !strings.Contains(stdout, "=dev-test/rel-fix-1.1 (security advisory CVE-2026-1234)") {
				t.Errorf("the summary does not name the release and its advisory:\n%s", stdout)
			}
			expectAtoms(t, c, "=dev-test/rel-wait-1.1")
			if !reflect.DeepEqual(swept, tc.swept) {
				t.Errorf("swept %v, want %v", swept, tc.swept)
			}
		})
	}
}

// The real planner still refuses a held package, and a package whose plan fails
// does not stop the others.
func TestApplyAll_CleanLeavesAHeldReleasedPackage(t *testing.T) {
	var swept []string
	c := releaseCLI(t, &swept)
	seedCooldownPending(t, c)
	reg := filepath.Join(c.Overlay(), ".autoupdate", "packages.toml")
	data, err := os.ReadFile(reg)
	if err != nil {
		t.Fatal(err)
	}
	held := strings.Replace(string(data), "version = \"1.1\"\n", "version = \"1.1\"\nhold = true\n", 1)
	if err := os.WriteFile(reg, []byte(held), 0o644); err != nil {
		t.Fatal(err)
	}
	if stdout, stderr, code := c.Run("overlay", "autoupdate", "--apply", "all", "--clean"); code != 0 {
		t.Fatalf("exited %d\n%s\n%s", code, stdout, stderr)
	}
	expectAtoms(t, c, "=dev-test/rel-wait-1.1")
	if len(swept) != 0 {
		t.Errorf("swept %v from a held package", swept)
	}
}

// A package with no newer ebuild left (a stale lift) and one this run already
// bumped are not planned at all.
func TestSweepReleased_SkipsStaleAndAppliedPackages(t *testing.T) {
	overlay := t.TempDir()
	if err := os.MkdirAll(filepath.Join(overlay, ".autoupdate"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overlay, ".autoupdate", "packages.toml"),
		[]byte("[\"a/due\"]\nurl = \"https://example.org\"\nparser = \"regex\"\npattern = 'v(.*)'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var planned []string
	d := defaultDeps()
	d.sweepPlanner = func(_ *slog.Logger, _ string, _ map[string]registry.PackageConfig, target string) (autoupdate.SweepBatch, error) {
		planned = append(planned, target)
		return autoupdate.SweepBatch{}, exec.ErrNotFound
	}
	ar := &autoupdateRun{deps: d}
	ar.sweepReleased(t.Context(), overlay, cooldownRun{lifts: []cooldown.Lift{
		{Package: "a/gone", Version: "2", Reason: cooldown.ReasonStale},
		{Package: "a/bumped", Version: "2", Reason: cooldown.ReasonElapsed},
		{Package: "a/due", Version: "2", Reason: cooldown.ReasonElapsed},
		{Package: "a/due", Version: "1", Reason: cooldown.ReasonElapsed},
	}}, []*autoupdate.ApplyResult{
		nil, {Package: "a/bumped:2", Success: true}, {Package: "a/due", Success: false},
	})
	if want := []string{"a/due"}; !reflect.DeepEqual(planned, want) {
		t.Errorf("planned %v, want %v", planned, want)
	}
}
