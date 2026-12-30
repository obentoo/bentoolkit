package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// TestScanFoundPendingUpdate_IgnoresHeld: a held record's newer upstream is
// reported, never queued, so it alone must not point the operator at --list.
func TestScanFoundPendingUpdate_IgnoresHeld(t *testing.T) {
	held := report.PackageResult{Package: "net-im/telegram-desktop@stable", HasUpdate: true, Hold: true}
	if scanFoundPendingUpdate([]report.PackageResult{held}) {
		t.Error("a held update alone reported a pending update")
	}
	if !scanFoundPendingUpdate([]report.PackageResult{held, {Package: "app-misc/jq", HasUpdate: true}}) {
		t.Error("a real update beside a held one was not reported")
	}
}

// TestDisplayReviveCandidates_SplitsRetirements: orphans and retirements get
// their own tables, and each retirement carries the reason a revive reverses.
func TestDisplayReviveCandidates_SplitsRetirements(t *testing.T) {
	stdout := captureStdout(t, func() {
		displayReviveCandidates([]autoupdate.ReviveCandidate{
			{Package: "dev-libs/orphan", GentooVersion: "1.0", UpstreamVersion: "2.0"},
			{Package: "net-im/telegram-desktop@stable", GentooVersion: "7.3.5", UpstreamVersion: "7.4.1", Retired: true,
				Reason: "removed 2026-11-07: ::gentoo caught up"},
			{Package: "dev-libs/legacy", GentooVersion: "1.0", UpstreamVersion: "1.1", Retired: true,
				Fixes: []string{"CVE-2026-1", "GHSA-x"}, Unfixed: []string{"CVE-2026-2"}},
			{Package: "dev-libs/unasked", GentooVersion: "1.0", UpstreamVersion: "1.1", Retired: true, NoAdvisorySource: true},
		}, 0)
	})
	for _, want := range []string{
		"Revivable Orphans",
		"Found 1 revivable orphan(s)",
		"Retired, Upstream Ahead of ::gentoo",
		"Found 3 retired package(s) whose upstream is ahead of ::gentoo",
		"retired: removed 2026-11-07: ::gentoo caught up",
		"retired: no reason recorded\n    security: fixes CVE-2026-1, GHSA-x\n    security: 1.0 is listed as affected, no fix known: CVE-2026-2\n",
		"retired: no reason recorded\n    security: no advisory source\n",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	if orphans, retired := strings.Index(stdout, "dev-libs/orphan"), strings.Index(stdout, "Retired, Upstream"); orphans > retired {
		t.Errorf("the orphan is listed under the retirements:\n%s", stdout)
	}
}

// TestRunReviveAll_LeavesRetirementsAndPrintsTheCommand: `--revive all` with a
// retirement whose upstream is ahead of ::gentoo revives nothing — no seeded
// ebuild, packages.toml byte-identical — and prints the exact command that
// would revive it, with its reason.
func TestRunReviveAll_LeavesRetirementsAndPrintsTheCommand(t *testing.T) {
	td := defaultDeps()
	auOpts := testAutoupdateOptions()
	pinReviveConcurrency(t, auOpts)
	auOpts.only, auOpts.compile, auOpts.clean = "", false, false

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("version 2.0.0\n"))
	}))
	defer server.Close()

	overlay := setupTestOverlay(t)
	regPath := filepath.Join(overlay, ".autoupdate", "packages.toml")
	if err := os.MkdirAll(filepath.Dir(regPath), 0o755); err != nil {
		t.Fatal(err)
	}
	registry := "[\"dev-test/foo\"]\n" +
		"enabled = false\n" +
		"disabled_by = \"removed 2026-11-07: ::gentoo caught up\"\n" +
		"url = \"" + server.URL + "\"\n" +
		"parser = \"regex\"\n" +
		"pattern = 'version ([0-9.]+)'\n"
	if err := os.WriteFile(regPath, []byte(registry), 0o644); err != nil {
		t.Fatal(err)
	}
	srcDir := filepath.Join(t.TempDir(), "src")
	writeReviveSrcEbuild(t, srcDir, "foo", "1.0.0")
	withFakeGentoo(td, &fakeReviveProvider{versions: map[string][]string{"dev-test/foo": {"1.0.0"}}, dir: srcDir})

	var code int
	stdout := captureStdout(t, func() {
		code = exitCodeFor(testAutoupdateRunWith(auOpts, td).runRevive(context.Background(), overlay, t.TempDir(), "all", 0,
			&config.Config{}, config.LLMConfig{}))
	})
	if code != 0 {
		t.Fatalf("runRevive all exit code = %d, want 0", code)
	}
	for _, want := range []string{
		"Nothing to revive — no orphaned package has an upstream newer than ::gentoo",
		"1 retired package(s) have an upstream ahead of ::gentoo and were not revived",
		"  bentoo overlay autoupdate --revive dev-test/foo\n",
		"retired: removed 2026-11-07: ::gentoo caught up",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "Reviving dev-test/foo") {
		t.Errorf("--revive all revived a retirement:\n%s", stdout)
	}
	if _, err := os.Stat(filepath.Join(overlay, "dev-test", "foo")); err == nil {
		t.Error("a retirement was seeded into the overlay")
	}
	if got, _ := os.ReadFile(regPath); string(got) != registry {
		t.Errorf("packages.toml changed:\n%s", got)
	}
}
