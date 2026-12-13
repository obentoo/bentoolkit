package autoupdate

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// The rpm 6.1.1 release answer, trimmed to what the check reads.
const rpmReleaseJSON = `{"tag_name":"rpm-6.1.1-release","assets":[
 {"name":"rpm-6.1.1.tar.bz2.asc","browser_download_url":"https://github.com/rpm-software-management/rpm/releases/download/rpm-6.1.1-release/rpm-6.1.1.tar.bz2.asc"},
 {"name":"rpm-6.1.1.tar.bz2","browser_download_url":"https://github.com/rpm-software-management/rpm/releases/download/rpm-6.1.1-release/rpm-6.1.1.tar.bz2"}]}`

func TestIsGitHubReleasesAPI(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://api.github.com/repos/rpm-software-management/rpm/releases/latest": true,
		"https://api.github.com/repos/o/r/releases":                                true,
		"https://api.github.com/repos/o/r/releases/tags/v1":                        true,
		"https://api.github.com/repos/o/r/tags":                                    false,
		"http://api.github.com/repos/o/r/releases":                                 false,
		"https://github.com/o/r/releases":                                          false,
		"https://ftp.osuosl.org/pub/rpm/releases/":                                 false,
	} {
		if got := isGitHubReleasesAPI(raw); got != want {
			t.Errorf("isGitHubReleasesAPI(%q) = %v, want %v", raw, got, want)
		}
	}
}

func TestGitHubAssetURL(t *testing.T) {
	const want = "https://github.com/rpm-software-management/rpm/releases/download/rpm-6.1.1-release/rpm-6.1.1.tar.bz2"
	if got, ok := gitHubAssetURL([]byte(rpmReleaseJSON), "rpm-6.1.1.tar.bz2"); !ok || got != want {
		t.Errorf("object answer: got %q, %v", got, ok)
	}
	if got, ok := gitHubAssetURL([]byte("["+rpmReleaseJSON+"]"), "rpm-6.1.1.tar.bz2"); !ok || got != want {
		t.Errorf("list answer: got %q, %v", got, ok)
	}
	if _, ok := gitHubAssetURL([]byte(rpmReleaseJSON), "rpm-6.1.2.tar.bz2"); ok {
		t.Error("found an asset the release does not carry")
	}
	if _, ok := gitHubAssetURL([]byte(`{"assets":[{"name":"x","browser_download_url":"http://evil/x"}]}`), "x"); ok {
		t.Error("accepted a non-https download URL")
	}
	if _, ok := gitHubAssetURL([]byte("not json"), "x"); ok {
		t.Error("accepted a malformed answer")
	}
}

func TestReleaseAssetURLOverHTTP(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/rpm-software-management/rpm/releases/latest" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(rpmReleaseJSON))
	}))
	t.Cleanup(srv.Close)
	client := fetch.NewRetryableHTTPClient().WithCircuitBreaker(false)
	client.SetHTTPClient(srv.Client())
	api := srv.URL + "/repos/rpm-software-management/rpm/releases/latest"

	got, err := releaseAssetURL(t.Context(), client, api, "rpm-6.1.1.tar.bz2")
	if err != nil || !strings.HasSuffix(got, "/rpm-6.1.1-release/rpm-6.1.1.tar.bz2") {
		t.Errorf("releaseAssetURL = %q, %v", got, err)
	}
	if got, err := releaseAssetURL(t.Context(), client, api, "absent.tar.gz"); err != nil || got != "" {
		t.Errorf("absent asset: %q, %v", got, err)
	}
	if _, err := releaseAssetURL(t.Context(), client, srv.URL+"/elsewhere", "rpm-6.1.1.tar.bz2"); err == nil {
		t.Error("a 404 answer was not an error")
	}
}

// app-arch/rpm 6.1.1 (2026-12-12): SRC_URI's mirror answered 404 while the
// GitHub release the record probes carried the file. The verdict says where
// the file is, still waits, and never reaches the fixer.
func TestUnpublishedFilePublishedAsGitHubAsset(t *testing.T) {
	const (
		oldURI = "https://ftp.example.org/pub/govulncheck/govulncheck-1.8.0.tar.gz"
		newURI = "https://ftp.example.org/pub/govulncheck/govulncheck-1.9.0.tar.gz"
		apiURL = "https://api.github.com/repos/golang/vuln/releases/latest"
		asset  = "https://github.com/golang/vuln/releases/download/v1.9.0/govulncheck-1.9.0.tar.gz"
	)
	f := unpublishedFixture(t, newURI, oldURI)
	f.tr.set(http.MethodHead, newURI, s090Resp{status: http.StatusNotFound})
	f.tr.set(http.MethodHead, oldURI, s090Resp{status: http.StatusOK})
	f.tr.set(http.MethodGet, apiURL, s090Resp{status: http.StatusOK,
		body: `{"assets":[{"name":"govulncheck-1.9.0.tar.gz","browser_download_url":"` + asset + `"}]}`})
	fx := &fakeFixer{summary: "should not run"}
	a := f.applier(t, fx)
	a.configs = map[string]registry.PackageConfig{s090Pkg: {URL: apiURL}}

	distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if fx.called != 0 {
		t.Errorf("the LLM fixer ran %d time(s)", fx.called)
	}
	if !errors.Is(err, ErrPublishedElsewhere) || !errors.Is(err, ErrManifestEnvironment) || errors.Is(err, ErrUpstreamUnpublished) {
		t.Fatalf("error %v: want ErrPublishedElsewhere + ErrManifestEnvironment, not ErrUpstreamUnpublished", err)
	}
	for _, want := range []string{"HAS published govulncheck-1.9.0.tar.gz", asset, newURI, "SRC_URI"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
}
