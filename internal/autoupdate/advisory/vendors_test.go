package advisory

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// vendorSite serves the trimmed markup of each vendor page, as seen on
// 2026-12-18.
func vendorSite(t *testing.T, pages map[string]string) (*Finder, *url.URL) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := pages[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return New(srv.Client(), WithVendorSites(srv.URL)), u
}

func checkIDs(t *testing.T, what string, ids []string, err error, want ...string) {
	t.Helper()
	slices.Sort(ids)
	if err != nil || !slices.Equal(ids, want) {
		t.Errorf("%s = %v, %v; want %v", what, ids, err, want)
	}
}

func TestPHPChangelog(t *testing.T) {
	f, u := vendorSite(t, map[string]string{"/ChangeLog-8.php": `
		<section class="version" id="8.6.2"><li>CVE-2026-90002</li></section>
		<section class="version" id="8.6.1"><li>CVE-2026-90001</li></section>
		<section class="version" id="8.6.0"><li>CVE-2026-90000</li></section>
		<section class="version" id="8.5.14"><li>CVE-2026-80014</li></section>`})
	ctx := context.Background()
	ids, err := f.phpChangelog(ctx, u, "8.6.0", "8.6.1")
	checkIDs(t, "8.6.0 -> 8.6.1", ids, err, "CVE-2026-90001")
	ids, err = f.phpChangelog(ctx, u, "8.6.0", "8.6.2")
	checkIDs(t, "8.6.0 -> 8.6.2", ids, err, "CVE-2026-90001", "CVE-2026-90002")
	// A new series is not credited with the old series' fixes.
	ids, err = f.phpChangelog(ctx, u, "8.5.13", "8.6.0")
	checkIDs(t, "8.5.13 -> 8.6.0", ids, err, "CVE-2026-90000")
}

func TestWiresharkNotes(t *testing.T) {
	f, u := vendorSite(t, map[string]string{"/docs/relnotes/wireshark-5.0.1.html": `wnpa-sec-2026-150 <a>CVE-2026-152845</a>`})
	ids, err := f.wiresharkNotes(context.Background(), u, "5.0.0", "5.0.1")
	checkIDs(t, "5.0.1", ids, err, "CVE-2026-152845")
	if _, err := f.wiresharkNotes(context.Background(), u, "5.0.1", "5.0.2"); err == nil {
		t.Error("missing release notes: want an error, so the mask comes with a warning")
	}
}

func TestChromeReleases(t *testing.T) {
	f, u := vendorSite(t, map[string]string{"/feeds/posts/default/-/Stable updates": `{"feed":{"entry":[
		{"title":{"$t":"Stable Channel Update for Desktop"},"content":{"$t":"159.0.8154.112/.113 for Mac, 159.0.8154.112 to Linux, 159.0.8154.113 CVE-2026-70112"}},
		{"title":{"$t":"Chrome for Android Update"},"content":{"$t":"159.0.8154.112 CVE-2026-79999"}},
		{"title":{"$t":"Stable Channel Update for Desktop"},"content":{"$t":"159.0.8154.58 (Linux) 159.0.8154.59 Mac CVE-2026-70058"}}]}}`})
	ctx := context.Background()
	ids, err := f.chromeReleases(ctx, u, "159.0.8154.58", "159.0.8154.112")
	checkIDs(t, ".58 -> .112", ids, err, "CVE-2026-70112")
	// .59 is the Mac build of the release already installed.
	ids, err = f.chromeReleases(ctx, u, "159.0.8154.58", "159.0.8154.60")
	checkIDs(t, ".58 -> .60", ids, err)
}

func TestFirefoxAdvisories(t *testing.T) {
	f, u := vendorSite(t, map[string]string{
		"/en-US/security/known-vulnerabilities/firefox/": `
			<h3 id="firefox162.0.1"><a href="/en-US/security/advisories/mfsa2026-142/">x</a>
			<h3 id="firefox162"><a href="/en-US/security/advisories/mfsa2026-136/">x</a>`,
		"/en-US/security/advisories/mfsa2026-142/": "CVE-2026-151049",
		"/en-US/security/advisories/mfsa2026-136/": "CVE-2026-60136",
	})
	ctx := context.Background()
	ids, err := f.firefoxAdvisories(ctx, u, "162.0_p1", "162.0.1_p1")
	checkIDs(t, "162.0_p1 -> 162.0.1_p1", ids, err, "CVE-2026-151049")
	ids, err = f.firefoxAdvisories(ctx, u, "161.0.1_p1", "162.0_p1")
	checkIDs(t, "161.0.1_p1 -> 162.0_p1", ids, err, "CVE-2026-60136")
	// A LibreWolf rebuild of the same Firefox fixes nothing upstream.
	ids, err = f.firefoxAdvisories(ctx, u, "162.0.1_p1", "162.0.1_p2")
	checkIDs(t, "162.0.1_p1 -> _p2", ids, err)
}

func TestGStreamerAdvisories(t *testing.T) {
	page := func(id, affected string) string {
		return "<td>Affected Versions</td><td>" + affected + "</td><td>IDs</td><td>" + id + "</td><h3>Details</h3> see CVE-2020-00001"
	}
	f, u := vendorSite(t, map[string]string{
		"/security/":                  `<a href=/security/sa-2026-0114.html>a</a><a href=/security/sa-2026-0114.html>b</a><a href=/security/sa-2026-0090.html>c</a>`,
		"/security/sa-2026-0114.html": page("CVE-2026-150139", "gst-plugins-good &gt;= 1.0 and &lt; 1.28.10"),
		"/security/sa-2026-0090.html": page("CVE-2026-50090", "gst-plugins-base < 1.28.9"),
	})
	ctx := context.Background()
	ids, err := f.gstreamerAdvisories(ctx, u, "1.28.9", "1.28.10")
	checkIDs(t, "1.28.9 -> 1.28.10", ids, err, "CVE-2026-150139")
	ids, err = f.gstreamerAdvisories(ctx, u, "1.28.8", "1.28.9")
	checkIDs(t, "1.28.8 -> 1.28.9", ids, err, "CVE-2026-50090")
	ids, err = f.gstreamerAdvisories(ctx, u, "1.28.10", "1.28.11")
	checkIDs(t, "1.28.10 -> 1.28.11", ids, err)
}

// A page that loads but no longer has the markup read must not pass for "no
// advisory": the error becomes the applier's warning.
func TestVendorLayoutChangeIsAnError(t *testing.T) {
	f, u := vendorSite(t, map[string]string{
		"/ChangeLog-8.php": "redesigned", "/security/": "redesigned",
		"/en-US/security/known-vulnerabilities/firefox/": "redesigned",
		"/feeds/posts/default/-/Stable updates":          "redesigned",
	})
	for name, src := range map[string]func(context.Context, *url.URL, string, string) ([]string, error){
		"php": f.phpChangelog, "gstreamer": f.gstreamerAdvisories, "firefox": f.firefoxAdvisories, "chrome": f.chromeReleases,
	} {
		if _, err := src(context.Background(), u, "8.6.0", "8.6.1"); err == nil {
			t.Errorf("%s: want an error on an unknown layout", name)
		}
	}
}

type hostRecorder struct{ first string }

func (h *hostRecorder) Do(r *http.Request) (*http.Response, error) {
	if h.first == "" {
		h.first = r.URL.Host
	}
	return &http.Response{StatusCode: http.StatusNotFound, Body: io.NopCloser(strings.NewReader(""))}, nil
}

// The overlay's records reach the vendor source, not the generic one.
func TestFixedRoutesVendorRecords(t *testing.T) {
	for raw, want := range map[string]string{
		"https://www.php.net/releases/index.php?json&version=8.6":                                          "www.php.net",
		"https://www.wireshark.org/download/src/all-versions/":                                             "www.wireshark.org",
		"https://api.github.com/repos/chromium-linux-tarballs/chromium-tarballs/releases/latest":           "chromereleases.googleblog.com",
		"https://codeberg.org/api/v1/repos/librewolf/bsys6/releases?page=1&limit=1":                        "www.mozilla.org",
		"https://gitlab.freedesktop.org/api/v4/projects/gstreamer%2Fgstreamer/repository/tags?per_page=20": "gstreamer.freedesktop.org",
		"https://gitlab.freedesktop.org/api/v4/projects/mesa%2Fmesa/repository/tags":                       "gitlab.freedesktop.org",
		"https://codeberg.org/api/v1/repos/other/thing/releases":                                           "",
	} {
		rec := &hostRecorder{}
		_, _ = New(rec).Lookup(context.Background(), raw, "8.6.0", "8.6.1")
		if rec.first != want {
			t.Errorf("Lookup(%s) asked %q first, want %q", raw, rec.first, want)
		}
	}
}

// TestVendorsLive checks the real pages; run it with BENTOO_LIVE_ADVISORY=1.
func TestVendorsLive(t *testing.T) {
	t.Parallel()
	if os.Getenv("BENTOO_LIVE_ADVISORY") != "1" {
		t.Skip("needs network: set BENTOO_LIVE_ADVISORY=1")
	}
	f := New(&http.Client{Timeout: 25 * time.Second})
	for _, c := range []struct{ name, url, current, candidate string }{
		{"php", "https://www.php.net/releases/index.php?json&version=8.6", "8.6.0", "8.6.1"},
		{"wireshark", "https://www.wireshark.org/download/src/all-versions/", "5.0.0", "5.0.1"},
		{"chromium", "https://api.github.com/repos/chromium-linux-tarballs/chromium-tarballs/releases/latest", "159.0.8154.58", "159.0.8154.112"},
		{"librewolf", "https://codeberg.org/api/v1/repos/librewolf/bsys6/releases?page=1&limit=1", "162.0_p1", "162.0.1_p1"},
		{"gstreamer", "https://gitlab.freedesktop.org/api/v4/projects/gstreamer%2Fgstreamer/repository/tags", "1.28.9", "1.28.10"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			ids, err := fixedIDs(context.Background(), f, c.url, c.current, c.candidate)
			if err != nil || len(ids) == 0 {
				t.Fatalf("Fixed = %v, %v; want at least one id", ids, err)
			}
			t.Logf("%d ids, e.g. %s", len(ids), ids[0])
		})
	}
}
