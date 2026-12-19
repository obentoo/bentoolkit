package advisory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
)

// fakeUpstreams stands in for api.github.com, a GitLab instance,
// download.gnome.org and api.osv.dev on one local server, keyed by path.
func fakeUpstreams(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/repos/acme/tool/security-advisories", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[
			{"ghsa_id":"GHSA-aaaa-bbbb-cccc","cve_id":"CVE-2026-1111","vulnerabilities":[{"patched_versions":"1.5.0"}]},
			{"ghsa_id":"GHSA-pppp-qqqq-rrrr","cve_id":null,"vulnerabilities":[{"patched_versions":"1.4.2, 2.0.1"}]},
			{"ghsa_id":"GHSA-xxxx-xxxx-xxxx","cve_id":"CVE-2025-9999","vulnerabilities":[{"patched_versions":"1.2.0"}]}
		]`)
	})
	mux.HandleFunc("/repos/acme/tool/releases", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[
			{"tag_name":"v1.5.0","body":"Fixes CVE-2026-2222 and a crash."},
			{"tag_name":"v1.4.0","body":"Fixes CVE-2020-0001."}
		]`)
	})
	mux.HandleFunc("/repos/acme/quiet/security-advisories", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[]`)
	})
	mux.HandleFunc("/repos/acme/quiet/releases", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[{"tag_name":"2.0","body":"Performance work."}]`)
	})
	mux.HandleFunc("/repos/acme/broken/security-advisories", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	mux.HandleFunc("/repos/acme/broken/releases", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[{"tag_name":"release-3_1_0","body":"Security: GHSA-2345-6789-cfgh"}]`)
	})
	mux.HandleFunc("/api/v4/projects/grp%2Fproj/releases", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `[{"tag_name":"proj-0.9.1","description":"CVE-2026-3333 fixed"}]`)
	})
	mux.HandleFunc("/sources/glib/2.90/glib-2.90.3.news", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "Overview of changes in GLib 2.90.3\n  - #4044 (CVE-2026-86469) TOCTOU\n  - #4109 (CVE-2026-140063) GDBusWorker\n")
	})
	mux.HandleFunc("/v1/query", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			Version string `json:"version"`
			Package struct {
				Name, Ecosystem string
			} `json:"package"`
		}
		_ = json.NewDecoder(r.Body).Decode(&q)
		if q.Package.Ecosystem != "PyPI" || q.Package.Name != "requests" {
			_, _ = io.WriteString(w, `{}`)
			return
		}
		switch q.Version {
		case "2.31.0":
			_, _ = io.WriteString(w, `{"vulns":[{"id":"GHSA-9wx4-h78v-vm56","aliases":["CVE-2024-35195"]},{"id":"PYSEC-2099-1","aliases":[]}]}`)
		default:
			_, _ = io.WriteString(w, `{"vulns":[{"id":"PYSEC-2099-1","aliases":[]}]}`)
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func newTestFinder(srv *httptest.Server) *Finder {
	return New(srv.Client(), WithGitHubAPI(srv.URL), WithOSVAPI(srv.URL))
}

func TestFixedGitHubAdvisoriesAndReleaseNotes(t *testing.T) {
	srv := fakeUpstreams(t)
	f := newTestFinder(srv)
	ids, err := f.Fixed(context.Background(), "https://api.github.com/repos/acme/tool/releases/latest", "1.4.0", "1.5.0")
	if err != nil {
		t.Fatalf("Fixed: %v", err)
	}
	// CVE-2026-1111: patched 1.5.0 in (1.4.0, 1.5.0]; GHSA-pppp…: 1.4.2 crossed
	// by the jump; CVE-2025-9999 (patched 1.2.0) predates current; the 1.4.0
	// release notes are not the candidate's.
	want := []string{"CVE-2026-1111", "CVE-2026-2222", "GHSA-pppp-qqqq-rrrr"}
	if !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
}

func TestFixedNoEvidence(t *testing.T) {
	srv := fakeUpstreams(t)
	f := newTestFinder(srv)
	ids, err := f.Fixed(context.Background(), "https://github.com/acme/quiet/releases/latest", "1.9", "2.0")
	if err != nil || len(ids) != 0 {
		t.Errorf("Fixed = %v, %v; want no ids, no error", ids, err)
	}
	ids, err = f.Fixed(context.Background(), "https://example.org/files/", "1", "2")
	if err != nil || len(ids) != 0 {
		t.Errorf("unknown upstream: Fixed = %v, %v; want no ids, no error", ids, err)
	}
}

// One unreadable source is an error, but what another source proved is still
// returned with it.
func TestFixedKeepsIDsBesideAnError(t *testing.T) {
	srv := fakeUpstreams(t)
	f := newTestFinder(srv)
	ids, err := f.Fixed(context.Background(), "https://api.github.com/repos/acme/broken/tags", "3.0.0", "3.1.0")
	if err == nil || !strings.Contains(err.Error(), "HTTP 401") {
		t.Errorf("err = %v, want the advisories endpoint's HTTP 401", err)
	}
	if !slices.Equal(ids, []string{"GHSA-2345-6789-cfgh"}) {
		t.Errorf("ids = %v, want the release-notes GHSA", ids)
	}
}

func TestFixedGitLabReleaseNotes(t *testing.T) {
	srv := fakeUpstreams(t)
	f := newTestFinder(srv)
	ids, err := f.Fixed(context.Background(), srv.URL+"/api/v4/projects/grp%2Fproj/repository/tags", "0.9.0", "0.9.1")
	if err != nil || !slices.Equal(ids, []string{"CVE-2026-3333"}) {
		t.Errorf("Fixed = %v, %v; want [CVE-2026-3333]", ids, err)
	}
}

func TestGNOMENews(t *testing.T) {
	srv := fakeUpstreams(t)
	f := newTestFinder(srv)
	u, _ := url.Parse(srv.URL + "/sources/glib/cache.json")
	ids, err := f.gnomeNews(context.Background(), u, "2.90.2", "2.90.3")
	if err != nil || !slices.Equal(ids, []string{"CVE-2026-140063", "CVE-2026-86469"}) {
		t.Errorf("gnomeNews = %v, %v; want glib 2.90.3's two CVEs", ids, err)
	}
	// No .news for this release: no evidence, not an error.
	ids, err = f.gnomeNews(context.Background(), u, "2.90.3", "2.90.4")
	if err != nil || len(ids) != 0 {
		t.Errorf("missing .news: gnomeNews = %v, %v; want nothing", ids, err)
	}
}

func TestFixedOSV(t *testing.T) {
	srv := fakeUpstreams(t)
	f := newTestFinder(srv)
	ids, err := f.Fixed(context.Background(), "https://pypi.org/pypi/requests/json", "2.31.0", "2.32.0")
	// PYSEC-2099-1 still affects the candidate, so only the fixed one counts,
	// shown by its CVE alias.
	if err != nil || !slices.Equal(ids, []string{"CVE-2024-35195"}) {
		t.Errorf("Fixed = %v, %v; want [CVE-2024-35195]", ids, err)
	}
}

func TestOSVPackage(t *testing.T) {
	for raw, want := range map[string]string{
		"https://pypi.org/pypi/requests/json":                  "PyPI requests",
		"https://registry.npmjs.org/@anthropic-ai/claude-code": "npm @anthropic-ai/claude-code",
		"https://registry.npmjs.org/playwright/latest":         "npm playwright",
		"https://crates.io/api/v1/crates/ripgrep":              "crates.io ripgrep",
		"https://crates.io/api/v1/summary":                     "",
		"https://pypi.org/simple/requests/":                    "",
	} {
		u, _ := url.Parse(raw)
		eco, name, ok := osvPackage(u)
		got := ""
		if ok {
			got = eco + " " + name
		}
		if got != want {
			t.Errorf("osvPackage(%s) = %q, want %q", raw, got, want)
		}
	}
}

func TestScanIDsAndTagMatches(t *testing.T) {
	ids := ScanIDs("CVE-2026-1 is too short; CVE-2026-12345, GHSA-like prose, GHSA-2345-6789-cfgh, CVE-2026-12345 again")
	if !slices.Equal(ids, []string{"CVE-2026-12345", "GHSA-2345-6789-cfgh"}) {
		t.Errorf("ScanIDs = %v", ids)
	}
	for _, c := range []struct {
		tag, version string
		want         bool
	}{
		{"v1.2.3", "1.2.3", true},
		{"glib-2.90.3", "2.90.3", true},
		{"release-3_1_0", "3.1.0", true},
		{"v1.2.30", "1.2.3", false},
		{"latest", "1.0", false},
	} {
		if got := tagMatches(c.tag, c.version); got != c.want {
			t.Errorf("tagMatches(%q, %q) = %v, want %v", c.tag, c.version, got, c.want)
		}
	}
}

func TestPatchedWithinWithoutCurrent(t *testing.T) {
	if !patchedWithin(">= 1.5.0", "", "1.5.0") || patchedWithin("1.4.0", "", "1.5.0") {
		t.Error("without a current version only the candidate itself should count")
	}
}
