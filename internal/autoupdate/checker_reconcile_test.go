package autoupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// hasItem reports whether the batch result contains a CheckResult for pkg.
func hasItem(res BatchResult[CheckResult], pkg string) bool {
	for _, it := range res.Items {
		if it.Package == pkg {
			return true
		}
	}
	return false
}

// TestCheckAllReconcilesReappearedEbuild covers the overlay-as-source-of-truth
// rule: a package auto-disabled whose ebuild is present in the overlay again is
// re-enabled by CheckAll — both on disk and in memory — and is included in the
// batch rather than skipped forever.
//
// The fixture gained `disabled_by = "auto"` in story 043 and the test's intent
// is unchanged: what changed is how "auto-disabled" is SPELLED. `enabled =
// false` alone no longer says the checker disabled the entry — it is exactly
// what a human writes to pin a package — so the reconciliation now clears only a
// disable carrying the checker's own origin (R1.2). The legacy shape this
// fixture used to have is covered by TestCheckAllLeavesALegacyDisableAlone,
// where it must NOT be revived.
func TestCheckAllReconcilesReappearedEbuild(t *testing.T) {
	pkg := "sci-ml/reappeared"
	srv := jsonVersionServer(t, "1.0.0") // equal to the ebuild: no pending churn

	content := `["sci-ml/reappeared"]
enabled = false
disabled_by = "auto"
url = "` + srv.URL + `"
parser = "json"
path = "version"
`
	overlay, configPath := writePackagesTOML(t, content)
	createTestEbuild(t, overlay, pkg, "1.0.0") // ebuild is back in the overlay

	checker, err := NewChecker(overlay,
		WithConfigDir(t.TempDir()),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	res := checker.CheckAll(t.Context(), false)

	// In-memory config reconciled to enabled.
	if pc := checker.Config().Packages[pkg]; !pc.IsEnabled() {
		t.Errorf("expected %s enabled in memory after reconcile", pkg)
	}
	// packages.toml reconciled on disk too (comment-preserving edit). Enabled is
	// spelled by the key's ABSENCE — writing `enabled = true` would state what
	// the default already says, and the redundant-enabled lint rule reports it.
	got, _ := os.ReadFile(configPath)
	if strings.Contains(string(got), "enabled") {
		t.Errorf("expected the enabled assignment to be gone, got:\n%s", got)
	}
	cfg, err := registry.LoadPackagesConfig(overlay)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	if pc := cfg.Packages[pkg]; !pc.IsEnabled() {
		t.Errorf("expected %s enabled on disk after reconcile", pkg)
	}
	// And the package is actually processed, not skipped.
	if !hasItem(res, pkg) {
		t.Errorf("expected %s in batch results after reconcile; failures=%v", pkg, res.Failures)
	}
}

// TestCheckAllChecksHeldPackageReportOnly guards the hold semantics: a held
// package (hold = true) whose ebuild is present is checked report-only — its
// newer upstream is in the results and nothing is queued — and its record is
// never touched by reconciliation: hold is a deliberate maintainer decision, not
// stale bookkeeping the overlay should override.
func TestCheckAllChecksHeldPackageReportOnly(t *testing.T) {
	pkg := "sci-ml/held"
	srv := jsonVersionServer(t, "2.0.0") // newer: would pend if it were checked

	content := `["sci-ml/held"]
hold = true
url = "` + srv.URL + `"
parser = "json"
path = "version"
`
	overlay, configPath := writePackagesTOML(t, content)
	createTestEbuild(t, overlay, pkg, "1.0.0")

	checker, err := NewChecker(overlay,
		WithConfigDir(t.TempDir()),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	res := checker.CheckAll(t.Context(), false)

	var got *CheckResult
	for i := range res.Items {
		if res.Items[i].Package == pkg {
			got = &res.Items[i]
		}
	}
	if got == nil || !got.Hold || !got.HasUpdate || got.UpstreamVersion != "2.0.0" {
		t.Errorf("held package %s: result %+v, want it checked report-only with upstream 2.0.0", pkg, got)
	}
	if entry, queued := checker.Pending().Get(pkg); queued {
		t.Errorf("held package %s was queued: %+v", pkg, *entry)
	}
	if _, failed := res.Failures[pkg]; failed {
		t.Errorf("held package %s must not appear as a failure: %v", pkg, res.Failures[pkg])
	}
	// The held flag must survive and reconciliation must not have churned an
	// `enabled = true` into the file.
	if pc := checker.Config().Packages[pkg]; !pc.IsHeld() {
		t.Errorf("expected %s to remain held", pkg)
	}
	after, _ := os.ReadFile(configPath)
	if string(after) != content {
		t.Errorf("a report-only check rewrote the held record:\n%s", after)
	}
}

// TestCheckAllKeepsOrphanDisabled guards the inverse of reconciliation: a
// disabled package whose ebuild is genuinely ABSENT from the overlay stays
// disabled and out of the batch.
func TestCheckAllKeepsOrphanDisabled(t *testing.T) {
	pkg := "sci-ml/orphan"
	srv := jsonVersionServer(t, "2.0.0")

	content := `["sci-ml/orphan"]
enabled = false
url = "` + srv.URL + `"
parser = "json"
path = "version"
`
	overlay, configPath := writePackagesTOML(t, content)
	// Deliberately do NOT create an ebuild: the package is a true orphan.

	checker, err := NewChecker(overlay,
		WithConfigDir(t.TempDir()),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	res := checker.CheckAll(t.Context(), false)

	if hasItem(res, pkg) {
		t.Errorf("absent orphan %s must stay out of the batch", pkg)
	}
	if pc := checker.Config().Packages[pkg]; pc.IsEnabled() {
		t.Errorf("absent orphan %s must remain disabled", pkg)
	}
	got, _ := os.ReadFile(configPath)
	if !strings.Contains(string(got), "enabled = false") {
		t.Errorf("packages.toml must keep enabled = false for an absent orphan, got:\n%s", filepath.Base(configPath))
	}
}
