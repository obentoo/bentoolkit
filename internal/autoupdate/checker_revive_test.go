package autoupdate

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/provider"
)

// fakeProvider is a minimal provider.Provider for the revive report tests. It
// returns a fixed gentoo version per package, or provider.ErrNotFound for
// packages absent from the map, so a test can model "::gentoo carries X" and
// "::gentoo does not carry this package" without any network/git access.
type fakeProvider struct {
	// versions maps "category/pkg" -> the gentoo versions to report.
	versions map[string][]string
}

func (f *fakeProvider) GetPackageVersions(_ context.Context, category, pkg string) ([]string, error) {
	key := category + "/" + pkg
	v, ok := f.versions[key]
	if !ok {
		return nil, provider.ErrNotFound
	}
	return v, nil
}

func (f *fakeProvider) GetName() string   { return "fake" }
func (f *fakeProvider) SupportsAPI() bool { return true }
func (f *fakeProvider) Close() error      { return nil }

// boolPtr returns a pointer to b, for setting PackageConfig.Enabled explicitly.
func boolPtr(b bool) *bool { return &b }

// newReviveChecker builds a Checker over the given packages config wired with a
// no-op rate limiter and isolated temp dirs, mirroring the cursor/buildid test
// setup. The overlay dir is returned so callers can drop ebuilds if needed.
func newReviveChecker(t *testing.T, pkgs map[string]registry.PackageConfig) *Checker {
	t.Helper()
	overlayDir := t.TempDir()
	configDir := t.TempDir()
	checker, err := NewChecker(overlayDir,
		WithConfigDir(configDir),
		WithPackagesConfig(&registry.PackagesConfig{Packages: pkgs}),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	return checker
}

// jsonVersionServer serves a single {"version":"<v>"} body so fetchUpstreamVersion
// (parser=json, path=version) resolves to v.
func jsonVersionServer(t *testing.T, version string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"version":"` + version + `"}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

// TestFindRevivableOrphans_UpstreamNewer covers case (a): a disabled package
// whose upstream (2.0.0) is strictly newer than the highest gentoo version
// (1.5.0) is reported as a revive candidate with both versions populated.
func TestFindRevivableOrphans_UpstreamNewer(t *testing.T) {
	pkg := "app-editors/orphan"
	srv := jsonVersionServer(t, "2.0.0")

	checker := newReviveChecker(t, map[string]registry.PackageConfig{
		pkg: {Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto},
	})
	prov := &fakeProvider{versions: map[string][]string{
		pkg: {"1.4.0", "1.5.0"},
	}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("expected 1 candidate, got %d: %+v", len(got), got)
	}
	c := got[0]
	if c.Package != pkg {
		t.Errorf("Package = %q, want %q", c.Package, pkg)
	}
	if c.GentooVersion != "1.5.0" {
		t.Errorf("GentooVersion = %q, want 1.5.0", c.GentooVersion)
	}
	if c.UpstreamVersion != "2.0.0" {
		t.Errorf("UpstreamVersion = %q, want 2.0.0", c.UpstreamVersion)
	}
}

// TestFindRevivableOrphans_OnlyTheAutomaticOriginIsAnOrphan pins #338 item 4:
// `--revive all` revived dev-libs/simdjson, retired with disabled_by = "::gentoo
// reached 5.1.1 …". A disable naming a person's reason, or naming no origin at
// all, is a decision: it is listed, but marked Retired with its reason, so
// `--revive all` leaves it; only the checker's own "auto" is an orphan.
func TestFindRevivableOrphans_OnlyTheAutomaticOriginIsAnOrphan(t *testing.T) {
	srv := jsonVersionServer(t, "2.0.0")
	record := func(origin string) registry.PackageConfig {
		return registry.PackageConfig{Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(false), DisabledBy: origin}
	}
	checker := newReviveChecker(t, map[string]registry.PackageConfig{
		"dev-libs/auto":    record(registry.DisabledByAuto),
		"dev-libs/retired": record("::gentoo reached 1.5.0 with a byte-identical ebuild"),
		"dev-libs/unknown": record(""),
	})
	prov := &fakeProvider{versions: map[string][]string{
		"dev-libs/auto": {"1.5.0"}, "dev-libs/retired": {"1.5.0"}, "dev-libs/unknown": {"1.5.0"},
	}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: %v", err)
	}
	want := []ReviveCandidate{
		{Package: "dev-libs/auto", GentooVersion: "1.5.0", UpstreamVersion: "2.0.0"},
		{Package: "dev-libs/retired", GentooVersion: "1.5.0", UpstreamVersion: "2.0.0", Retired: true,
			Reason: "::gentoo reached 1.5.0 with a byte-identical ebuild"},
		{Package: "dev-libs/unknown", GentooVersion: "1.5.0", UpstreamVersion: "2.0.0", Retired: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("candidates = %+v\nwant %+v", got, want)
	}
}

// TestFindRevivableOrphans_PresentSkipped guards the smoke-test finding: a
// disabled entry whose ebuild is STILL PRESENT in the overlay (e.g. a manually
// disabled package) must NOT be reported, even when upstream is newer than
// ::gentoo. Reviving it would seed an older ::gentoo base over the newer overlay
// ebuild. Only genuinely-removed (ErrNoEbuildFound) packages are revivable.
func TestFindRevivableOrphans_PresentSkipped(t *testing.T) {
	pkg := "dev-util/present"
	srv := jsonVersionServer(t, "2.0.0") // upstream newer than both gentoo and overlay

	overlayDir := t.TempDir()
	checker, err := NewChecker(overlayDir,
		WithConfigDir(t.TempDir()),
		WithPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
			pkg: {Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto},
		}}),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	// Disabled, but the ebuild is still in the overlay (and ahead of gentoo).
	createTestEbuild(t, overlayDir, pkg, "1.6.0")
	prov := &fakeProvider{versions: map[string][]string{pkg: {"1.5.0"}}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 candidates (disabled but present), got %d: %+v", len(got), got)
	}
}

// TestFindRevivableOrphans_UpstreamNotNewer covers case (b): a disabled package
// whose upstream (1.5.0) equals the highest gentoo version is NOT a candidate
// (upstream must be strictly newer).
func TestFindRevivableOrphans_UpstreamNotNewer(t *testing.T) {
	pkg := "app-editors/orphan"
	srv := jsonVersionServer(t, "1.5.0")

	checker := newReviveChecker(t, map[string]registry.PackageConfig{
		pkg: {Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto},
	})
	prov := &fakeProvider{versions: map[string][]string{
		pkg: {"1.5.0"},
	}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 candidates, got %d: %+v", len(got), got)
	}
}

// TestFindRevivableOrphans_EnabledSkipped covers case (c): an ENABLED package is
// never considered, even when its upstream is newer than gentoo.
func TestFindRevivableOrphans_EnabledSkipped(t *testing.T) {
	pkg := "app-editors/enabled"
	// Server would 500 if hit; an enabled entry must be skipped before any fetch.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "should not be fetched", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)

	checker := newReviveChecker(t, map[string]registry.PackageConfig{
		pkg: {Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(true)},
	})
	prov := &fakeProvider{versions: map[string][]string{
		pkg: {"1.0.0"},
	}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 candidates for enabled package, got %d: %+v", len(got), got)
	}
}

// TestFindRevivableOrphans_NotInGentoo covers case (d): a disabled package the
// provider reports ErrNotFound for is skipped silently (no candidate, no error).
func TestFindRevivableOrphans_NotInGentoo(t *testing.T) {
	pkg := "app-editors/gone"
	srv := jsonVersionServer(t, "9.9.9")

	checker := newReviveChecker(t, map[string]registry.PackageConfig{
		pkg: {Parser: "json", Path: "version", URL: srv.URL, Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto},
	})
	// Empty version map => provider returns ErrNotFound for every package.
	prov := &fakeProvider{versions: map[string][]string{}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("FindRevivable: unexpected error for ErrNotFound: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 candidates, got %d: %+v", len(got), got)
	}
}

// TestFindRevivableOrphans_SeriesNoMatchSkipped guards the field finding behind
// app-office/libreoffice@testing: a disabled entry whose `series` matches no
// ebuild in the overlay is NOT an orphan (the package directory is there,
// holding another release line) and must be skipped in silence — no candidate,
// and crucially no soft error, which is what the scan used to emit.
//
// The URL points at a port nothing listens on: should the skip ever regress to
// AFTER the upstream fetch, the note comes back as "upstream fetch failed" and
// this test fails instead of silently passing.
func TestFindRevivableOrphans_SeriesNoMatchSkipped(t *testing.T) {
	pkg := "media-plugins/fakeplug"

	overlayDir := t.TempDir()
	checker, err := NewChecker(overlayDir,
		WithConfigDir(t.TempDir()),
		WithPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
			pkg: {
				Parser:  "json",
				Path:    "version",
				URL:     "http://127.0.0.1:1/", // must never be reached
				Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto,
				// Odd minors only: the 1.28.7 below belongs to the even line.
				Series: `^[0-9]+\.[0-9]*[13579]\.`,
			},
		}}),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	// The directory exists and is not empty: it carries the sibling line.
	createTestEbuild(t, overlayDir, pkg, "1.28.7")
	prov := &fakeProvider{versions: map[string][]string{pkg: {"1.28.7"}}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("a series matching nothing must not be a soft error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 candidates (filtered line, not an orphan), got %d: %+v", len(got), got)
	}
}

// TestFindRevivableOrphans_SlotNoMatchSkipped is the ":slot" half of the same
// rule: the key pins slot 26, the only ebuild present declares SLOT="24". The
// package is present, the entry's filter is what selects nothing, so the scan
// skips it silently rather than reporting a soft error.
func TestFindRevivableOrphans_SlotNoMatchSkipped(t *testing.T) {
	const (
		atom = "net-libs/fakenode"
		key  = atom + ":26"
	)

	overlayDir := t.TempDir()
	checker, err := NewChecker(overlayDir,
		WithConfigDir(t.TempDir()),
		WithPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
			key: {
				Parser:  "json",
				Path:    "version",
				URL:     "http://127.0.0.1:1/", // must never be reached
				Enabled: boolPtr(false), DisabledBy: registry.DisabledByAuto,
			},
		}}),
		WithRateLimiter(unlimitedRateLimiter()),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	createTestEbuildContent(t, overlayDir, atom, "24.9.0", `EAPI=8
DESCRIPTION="Test package"
SLOT="24"
KEYWORDS="~amd64"
`)
	prov := &fakeProvider{versions: map[string][]string{atom: {"24.9.0"}}}

	got, err := checker.FindRevivable(t.Context(), prov)
	if err != nil {
		t.Fatalf("a slot matching nothing must not be a soft error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected 0 candidates (filtered slot, not an orphan), got %d: %+v", len(got), got)
	}
}
