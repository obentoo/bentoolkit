package advisory

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// releaseServer answers each path with its body, 403 for a "403" body, and
// records the requests.
func releaseServer(t *testing.T, pages map[string]string) (*Finder, string, *[]string) {
	t.Helper()
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.EscapedPath())
		body, ok := pages[r.URL.EscapedPath()]
		switch {
		case !ok:
			http.NotFound(w, r)
		case body == "403":
			w.WriteHeader(http.StatusForbidden)
		default:
			_, _ = io.WriteString(w, body)
		}
	}))
	t.Cleanup(srv.Close)
	return New(srv.Client(), WithGitHubAPI(srv.URL), WithVendorSites(srv.URL)), srv.URL, &seen
}

// The release is asked for by tag, so neither a 12 MB list nor 30 newer
// nightlies hide it.
func TestGitHubReleaseIsReadByTag(t *testing.T) {
	f, _, seen := releaseServer(t, map[string]string{
		"/repos/o/r/security-advisories": `[]`,
		"/repos/o/r/releases/tags/v1.1":  `{"tag_name":"v1.1","body":"CVE-2026-11111"}`,
	})
	ids, err := fixedIDs(context.Background(), f, "https://api.github.com/repos/o/r/releases/latest", "1.0", "1.1")
	checkIDs(t, "by tag", ids, err, "CVE-2026-11111")
	for _, path := range *seen {
		if path == "/repos/o/r/releases" {
			t.Error("the release list was fetched although the tag answered")
		}
	}
}

// A body over the limit is named as that, not as malformed JSON.
func TestOversizedAnswerIsNamed(t *testing.T) {
	f, _, _ := releaseServer(t, map[string]string{
		"/repos/o/r/security-advisories": `[]`,
		"/repos/o/r/releases/tags/v1.1":  strings.Repeat(" ", maxBody+1),
	})
	_, err := fixedIDs(context.Background(), f, "https://api.github.com/repos/o/r/releases/latest", "1.0", "1.1")
	if err == nil || !strings.Contains(err.Error(), "over the 32 MiB limit") {
		t.Errorf("err = %v, want the limit named", err)
	}
}

// TestBraveChromium replays 1.101.66 -> 1.101.67 (2026-12-19).
func TestBraveChromium(t *testing.T) {
	const tags = "/repos/brave/brave-browser/releases/tags/"
	f, _, _ := releaseServer(t, map[string]string{
		"/repos/brave/brave-browser/security-advisories": `[]`,
		tags + "v1.101.66": `{"tag_name":"v1.101.66","body":"Release v1.101.66 (Chromium 159.0.8154.107)"}`,
		tags + "v1.101.67": `{"tag_name":"v1.101.67","body":"Release v1.101.67 (Chromium 159.0.8154.113)"}`,
		tags + "v1.101.68": `{"tag_name":"v1.101.68","body":"Release v1.101.68 (Chromium 159.0.8154.113)"}`,
		tags + "v1.101.69": `{"tag_name":"v1.101.69","body":"no build named"}`,
		"/feeds/posts/default/-/Stable%20updates": `{"feed":{"entry":[{"title":{"$t":"Stable Channel Update for Desktop"},
			"content":{"$t":"159.0.8154.112/.113 for Mac, 159.0.8154.112 to Linux CVE-2026-70112"}}]}}`,
	})
	const record = "https://api.github.com/repos/brave/brave-browser/releases/latest"
	ctx := context.Background()
	ids, err := fixedIDs(ctx, f, record, "1.101.66", "1.101.67")
	checkIDs(t, "Chromium .107 -> .113", ids, err, "CVE-2026-70112")
	ids, err = fixedIDs(ctx, f, record, "1.101.67", "1.101.68")
	checkIDs(t, "same Chromium", ids, err)
	if _, err = fixedIDs(ctx, f, record, "1.101.68", "1.101.69"); err == nil {
		t.Error("notes without a Chromium version must be an error, not silence")
	}
	if _, err = fixedIDs(ctx, f, record, "1.101.69", "1.101.70"); err == nil {
		t.Error("a missing release must be an error, not silence")
	}
}

// gitlab.winehq.org refuses wine-staging's releases and serves its tags.
func TestGitLabTagMessageWhenReleasesAreOff(t *testing.T) {
	const project = "/api/v4/projects/wine%2Fwine-staging"
	pages := map[string]string{
		project + "/releases":        "403",
		project + "/repository/tags": `[{"name":"v12.0-rc4","message":"CVE-2026-44444"},{"name":"v12.0-rc3","message":"Release v12.0-rc3"}]`,
	}
	f, root, _ := releaseServer(t, pages)
	ctx := context.Background()
	ids, err := fixedIDs(ctx, f, root+project+"/repository/tags?per_page=30", "12.0-rc2", "12.0-rc3")
	checkIDs(t, "rc3", ids, err)
	ids, err = fixedIDs(ctx, f, root+project+"/repository/tags?per_page=30", "12.0-rc3", "12.0-rc4")
	checkIDs(t, "rc4", ids, err, "CVE-2026-44444")

	pages[project+"/repository/tags"] = "403"
	if _, err = fixedIDs(ctx, f, root+project+"/repository/tags?per_page=30", "12.0-rc3", "12.0-rc4"); err == nil {
		t.Error("a project that refuses its tags too must stay an error")
	}
}
