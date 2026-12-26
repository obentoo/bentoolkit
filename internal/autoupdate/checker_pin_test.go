package autoupdate

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

const (
	owtPkg    = "media-libs/tg_owt"
	owtPinned = "b0f60203a4348eb4062346a18276170a499f9234"
	owtPin    = `tg_owt\.git\n\s+cd tg_owt\n\s+git checkout ([0-9a-f]{40})`
)

// checkPinned checks a held tg_owt whose branch has a newer commit than the
// ebuild's, against a consumer that serves prepare.
func checkPinned(t *testing.T, prepare string) (*Checker, *CheckResult, error) {
	t.Helper()
	pin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(prepare))
	}))
	t.Cleanup(pin.Close)
	cfg := baseCommitCfg()
	cfg.Hold, cfg.PinURL, cfg.PinPattern = true, pin.URL, owtPin
	const current = "0_pre20261209"
	c := newCommitChecker(t, owtPkg, current, cfg, makeGHCommits(
		struct{ sha, date, msg string }{testSHA40, "2026-12-24T00:23:15Z", "newer"}))
	path := filepath.Join(c.overlayPath, "media-libs", "tg_owt", "tg_owt-"+current+".ebuild")
	// TG_OWT_COMMIT is not a name pinnedToTrackedCommit knows.
	if err := os.WriteFile(path, []byte("EAPI=8\nTG_OWT_COMMIT=\""+owtPinned+"\"\nKEYWORDS=\"~amd64\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err := c.CheckPackage(t.Context(), owtPkg, true)
	return c, res, err
}

func prepareAt(commit string) string {
	return "    git clone https://github.com/desktop-app/tg_owt.git\n    cd tg_owt\n    git checkout " + commit + "\n"
}

// On 2026-12-26 five libraries of telegram-desktop were reported as outdated
// although the ebuilds held exactly the commits it builds with.
func TestCheckPackagePin_TheConsumersCommitIsUpToDate(t *testing.T) {
	_, res, err := checkPinned(t, prepareAt(owtPinned))
	if err != nil || res.HasUpdate {
		t.Errorf("HasUpdate = %v, err = %v; the ebuild holds the pinned commit", res.HasUpdate, err)
	}
}

func TestCheckPackagePin_AMovedPinIsReportedAndNotQueued(t *testing.T) {
	c, res, err := checkPinned(t, prepareAt(testSHA40b))
	if err != nil || !res.HasUpdate || !res.Hold {
		t.Errorf("HasUpdate = %v, Hold = %v, err = %v; the pin moved", res.HasUpdate, res.Hold, err)
	}
	if _, queued := c.pending.Get(owtPkg); queued {
		t.Error("a held record was queued")
	}
}

func TestCheckPackagePin_AnUnreadablePinIsAnError(t *testing.T) {
	for _, prepare := range []string{"the stage was renamed", prepareAt("62321fd")} {
		if _, _, err := checkPinned(t, prepare); !errors.Is(err, ErrPinUnresolved) {
			t.Errorf("%q: err = %v, want ErrPinUnresolved", prepare, err)
		}
	}
}

func TestValidatePin(t *testing.T) {
	for name, tc := range map[string]struct {
		mutate func(*registry.PackageConfig)
		want   string
	}{
		"complete":       {func(*registry.PackageConfig) {}, ""},
		"no pattern":     {func(c *registry.PackageConfig) { c.PinPattern = "" }, "require each other"},
		"no url":         {func(c *registry.PackageConfig) { c.PinURL = "" }, "require each other"},
		"not held":       {func(c *registry.PackageConfig) { c.Hold = false }, "hold=true"},
		"bad regex":      {func(c *registry.PackageConfig) { c.PinPattern = "(" }, "invalid pin_pattern"},
		"no group":       {func(c *registry.PackageConfig) { c.PinPattern = "x" }, "exactly one capture group"},
		"not by commits": {func(c *registry.PackageConfig) { c.Track, c.CommitSHAPath = "", "" }, `track="commit"`},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := baseCommitCfg()
			cfg.URL, cfg.Hold = "https://example.invalid/commits", true
			cfg.PinURL, cfg.PinPattern = "https://example.invalid/prepare.py", owtPin
			tc.mutate(&cfg)
			err := registry.ValidatePackageConfig(nil, owtPkg, &cfg)
			if (err == nil) != (tc.want == "") || (err != nil && !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("err = %v, want %q", err, tc.want)
			}
		})
	}
}
