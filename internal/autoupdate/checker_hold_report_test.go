package autoupdate

// hold = true means "present, but never auto-bump". The check used to skip a
// held record's fetch altogether, so on 2026-12-09 upstream's
// net-im/telegram-desktop 7.5.2 appeared in no report at all. A held, enabled
// record is now checked report-only: its newer upstream is reported, and
// nothing is queued, validated or written.

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// heldServer serves {"tag_name":"<version>"} and counts the requests.
func heldServer(t *testing.T, version string, status int) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"tag_name":"` + version + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv, &hits
}

func heldRecord(url string) registry.PackageConfig {
	return registry.PackageConfig{Hold: true, URL: url, Parser: "json", Path: "tag_name"}
}

// TestCheckPackage_HeldIsFetchedReportedNotQueued: a newer upstream on a held
// record is fetched and reported (HasUpdate, Hold) and never reaches pending.
func TestCheckPackage_HeldIsFetchedReportedNotQueued(t *testing.T) {
	srv, hits := heldServer(t, "7.5.2", http.StatusOK)
	overlayDir, configDir := t.TempDir(), t.TempDir()
	pkg := "net-im/held-pkg"
	createTestEbuild(t, overlayDir, pkg, "7.5.1")
	c := holdChecker(t, overlayDir, configDir, pkg, heldRecord(srv.URL))

	result, err := c.CheckPackage(t.Context(), pkg, true)
	if err != nil {
		t.Fatalf("CheckPackage: %v", err)
	}
	if hits.Load() != 1 {
		t.Errorf("upstream fetched %d time(s), want 1", hits.Load())
	}
	if result.Skipped != "" || !result.Hold || !result.HasUpdate || result.UpstreamVersion != "7.5.2" || result.Error != nil {
		t.Errorf("result = %+v, want a report-only update to 7.5.2", result)
	}
	if entry, ok := c.pending.Get(pkg); ok {
		t.Errorf("a held update was queued: %+v", *entry)
	}

	// The cached answer is report-only too.
	cached, err := c.CheckPackage(t.Context(), pkg, false)
	if err != nil {
		t.Fatalf("CheckPackage (cached): %v", err)
	}
	if !cached.FromCache || !cached.Hold || !cached.HasUpdate {
		t.Errorf("cached result = %+v, want a cached report-only update", cached)
	}
	if _, ok := c.pending.Get(pkg); ok {
		t.Error("a held update was queued from the cache")
	}
	if outcome, summary := checkRowOutcome(result, nil); !outcome || summary != "on hold: 7.5.1 → 7.5.2" {
		t.Errorf("live row = %v %q, want the on-hold summary", outcome, summary)
	}
}

// TestCheckPackage_HeldDropsAnEntryOlderThanTheHold: a bump queued before the
// hold was set leaves pending at the next check, and the re-mirror a hold
// allows stays.
func TestCheckPackage_HeldDropsAnEntryOlderThanTheHold(t *testing.T) {
	srv, _ := heldServer(t, "9.13", http.StatusOK)
	overlayDir, configDir := t.TempDir(), t.TempDir()
	pkg := "sys-apps/held-pkg"
	createTestEbuild(t, overlayDir, pkg, "9.12")
	c := holdChecker(t, overlayDir, configDir, pkg, heldRecord(srv.URL))

	for _, tt := range []struct {
		name  string
		entry PendingUpdate
		kept  bool
	}{
		{"upstream bump", PendingUpdate{Package: pkg, CurrentVersion: "9.12", NewVersion: "9.13", Status: StatusPending}, false},
		{"failed upstream bump", PendingUpdate{Package: pkg, CurrentVersion: "9.12", NewVersion: "9.13", Status: StatusFailed}, false},
		{"re-mirror at a new version", PendingUpdate{Package: pkg, CurrentVersion: "9.12", NewVersion: "9.13", Remirror: true}, false},
		{"re-mirror at a new revision", PendingUpdate{Package: pkg, CurrentVersion: "9.12", NewVersion: "9.12-r1", Remirror: true}, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := c.pending.Add(tt.entry); err != nil {
				t.Fatal(err)
			}
			if _, err := c.CheckPackage(t.Context(), pkg, true); err != nil {
				t.Fatalf("CheckPackage: %v", err)
			}
			if _, ok := c.pending.Get(pkg); ok != tt.kept {
				t.Errorf("entry kept = %v, want %v", ok, tt.kept)
			}
		})
	}
}

// TestCheckPackage_HeldUpToDate: upstream equal to the held record's version
// is up to date, like any other record.
func TestCheckPackage_HeldUpToDate(t *testing.T) {
	srv, _ := heldServer(t, "7.5.1", http.StatusOK)
	overlayDir, configDir := t.TempDir(), t.TempDir()
	pkg := "net-im/held-pkg"
	createTestEbuild(t, overlayDir, pkg, "7.5.1")
	c := holdChecker(t, overlayDir, configDir, pkg, heldRecord(srv.URL))

	result, err := c.CheckPackage(t.Context(), pkg, true)
	if err != nil {
		t.Fatalf("CheckPackage: %v", err)
	}
	if !result.Hold || result.HasUpdate || result.NotComparable || result.Error != nil {
		t.Errorf("result = %+v, want a held record up to date", result)
	}
	if _, ok := c.pending.Get(pkg); ok {
		t.Error("an up-to-date held record was queued")
	}
}

// TestCheckAll_HeldFetchFailureLeavesTheRecord: a held record whose fetch
// fails is a check failure like any other, and the registry file is left
// byte-identical.
func TestCheckAll_HeldFetchFailureLeavesTheRecord(t *testing.T) {
	srv, _ := heldServer(t, "", http.StatusNotFound)
	pkg := "net-im/held-pkg"
	content := `["net-im/held-pkg"]
hold = true
url = "` + srv.URL + `"
parser = "json"
path = "tag_name"
`
	overlay, configPath := writePackagesTOML(t, content)
	createTestEbuild(t, overlay, pkg, "7.5.1")
	checker, err := NewChecker(overlay, WithConfigDir(t.TempDir()), WithRateLimiter(unlimitedRateLimiter()))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	res := checker.CheckAll(t.Context(), true)

	ferr, failed := res.Failures[pkg]
	if !failed || !errors.Is(ferr, ErrFetchFailed) {
		t.Errorf("failures = %v, want %s failed with ErrFetchFailed", res.Failures, pkg)
	}
	if _, ok := checker.Pending().Get(pkg); ok {
		t.Error("a failed held check was queued")
	}
	if got, _ := os.ReadFile(configPath); string(got) != content {
		t.Errorf("a failed held check rewrote packages.toml:\n%s", got)
	}
	if pc := checker.Config().Packages[pkg]; !pc.IsHeld() || !pc.IsEnabled() {
		t.Errorf("record in memory = %+v, want held and enabled", pc)
	}
}

// TestCheckAll_HeldOrphanIsNotDisabled: a held record whose ebuild is gone is
// reported orphaned, and its record is not auto-disabled — the report-only
// check of a held record writes nothing.
func TestCheckAll_HeldOrphanIsNotDisabled(t *testing.T) {
	srv, hits := heldServer(t, "2.0.0", http.StatusOK)
	content := `["net-im/held-gone"]
hold = true
url = "` + srv.URL + `"
parser = "json"
path = "tag_name"
`
	overlay, configPath := writePackagesTOML(t, content)
	checker, err := NewChecker(overlay, WithConfigDir(t.TempDir()), WithRateLimiter(unlimitedRateLimiter()))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	res := checker.CheckAll(t.Context(), true)

	if len(res.Items) != 1 || !res.Items[0].Orphaned {
		t.Errorf("items = %+v, want the held package reported orphaned", res.Items)
	}
	if hits.Load() != 0 {
		t.Errorf("upstream fetched %d time(s) for a package with no ebuild", hits.Load())
	}
	if got, _ := os.ReadFile(configPath); string(got) != content {
		t.Errorf("the held orphan's record was rewritten:\n%s", got)
	}
	if pc := checker.Config().Packages["net-im/held-gone"]; !pc.IsEnabled() {
		t.Error("the held orphan was disabled in memory")
	}
}

// TestFindRevivable_RetiredListedOnlyWhenAhead: a retirement with a stated
// reason is listed, marked Retired with that reason, when upstream is ahead of
// ::gentoo, and not listed when ::gentoo caught up. A declined record (held
// and disabled) is never listed, whatever its reason or upstream.
func TestFindRevivable_RetiredListedOnlyWhenAhead(t *testing.T) {
	srv := jsonVersionServer(t, "7.5.2")
	const reason = "removed 2026-11-07: ::gentoo caught up"
	record := func(hold bool) registry.PackageConfig {
		return registry.PackageConfig{Parser: "json", Path: "version", URL: srv.URL,
			Enabled: boolPtr(false), DisabledBy: reason, Hold: hold}
	}
	checker := newReviveChecker(t, map[string]registry.PackageConfig{
		"net-im/ahead":    record(false),
		"net-im/caught":   record(false),
		"net-im/declined": record(true),
	})
	prov := &fakeProvider{versions: map[string][]string{
		"net-im/ahead": {"7.3.5"}, "net-im/caught": {"7.5.2"}, "net-im/declined": {"7.3.5"},
	}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("candidates = %+v, want only net-im/ahead", got)
	}
	want := ReviveCandidate{Package: "net-im/ahead", GentooVersion: "7.3.5", UpstreamVersion: "7.5.2", Retired: true, Reason: reason}
	if !reflect.DeepEqual(got[0], want) {
		t.Errorf("candidate = %+v, want %+v", got[0], want)
	}
}
