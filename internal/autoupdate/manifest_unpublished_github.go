package autoupdate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
)

// ErrPublishedElsewhere reports that a distfile SRC_URI cannot fetch is
// published all the same, as an asset of the GitHub release the package's
// registry record probes. It is wrapped beside ErrManifestEnvironment, so the
// bump waits and the LLM fixer is not invoked: app-arch/rpm 6.1.1 (2026-12-12)
// was reported as "not published, retry later" while its GitHub release
// carried the file, so no retry could ever succeed; only a maintainer can tell
// whether the asset is the same artefact the mirror used to serve.
var ErrPublishedElsewhere = errors.New("upstream published the distfile at another URL than SRC_URI")

// isGitHubReleasesAPI reports whether raw is a GitHub REST releases endpoint
// (/repos/<owner>/<repo>/releases, /releases/latest, /releases/tags/<tag>):
// the only record URL whose answer lists a release's downloadable assets.
func isGitHubReleasesAPI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || !strings.EqualFold(u.Hostname(), "api.github.com") {
		return false
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	return len(parts) >= 4 && parts[0] == "repos" && parts[1] != "" && parts[2] != "" && parts[3] == "releases"
}

// gitHubReleaseAssets is the part of a GitHub release object this check reads.
type gitHubReleaseAssets struct {
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// gitHubAssetURL finds name among the assets of a releases answer, which is
// one release object (/latest, /tags/<tag>) or a list of them (/releases).
// Only an https download URL counts, so a crafted answer cannot point the
// maintainer at another scheme.
func gitHubAssetURL(body []byte, name string) (string, bool) {
	var releases []gitHubReleaseAssets
	if err := json.Unmarshal(body, &releases); err != nil {
		var one gitHubReleaseAssets
		if err := json.Unmarshal(body, &one); err != nil {
			return "", false
		}
		releases = []gitHubReleaseAssets{one}
	}
	for _, r := range releases {
		for _, a := range r.Assets {
			if a.Name == name && strings.HasPrefix(a.URL, "https://") {
				return a.URL, true
			}
		}
	}
	return "", false
}

// releaseAssetURL GETs the record's releases endpoint and looks for an asset
// called name, answering "" when the release has none. On an error the caller
// keeps the plain "not published" verdict, what the run reported before this
// check. The body is capped by GetWithContext and the request bounded like a
// probe.
func releaseAssetURL(ctx context.Context, client *fetch.RetryableHTTPClient, apiURL, name string) (string, error) {
	gctx, cancel := context.WithTimeout(ctx, unpublishedProbeTimeout)
	defer cancel()
	resp, err := client.GetWithContext(gctx, apiURL)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", apiURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GET %s: HTTP %d", apiURL, resp.StatusCode)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("GET %s: %w", apiURL, fetch.ClassifyBodyReadError(err))
	}
	asset, _ := gitHubAssetURL(body, name)
	return asset, nil
}

// publishedElsewhereError builds the verdict for a distfile SRC_URI misses
// but the record's GitHub release carries, or returns nil when the record
// does not probe a GitHub releases endpoint or the release has no such asset.
func (a *Applier) publishedElsewhereError(ctx context.Context, sw *sweeper, pkg, version string,
	found unpublishedDistfile, firstErr error) error {
	apiURL := a.configs[pkg].URL
	if !isGitHubReleasesAPI(apiURL) {
		return nil
	}
	asset, err := releaseAssetURL(ctx, sw.httpClient, apiURL, found.Name)
	if err != nil {
		a.logger().Debug("unpublished check: cannot read the record's GitHub release", "package", pkg,
			"version", version, "url", apiURL, "error", err)
		return nil
	}
	if asset == "" {
		return nil
	}
	err = fmt.Errorf("%s-%s: upstream HAS published %s, at %s (an asset of the release %s lists), but SRC_URI fetches %s, which answers HTTP 404; "+
		"point the ebuild's SRC_URI at the release asset by hand (%w; %w; the LLM fixer was not invoked): %w",
		pkg, version, found.Name, asset, apiURL, found.URI,
		ErrPublishedElsewhere, ErrManifestEnvironment, firstErr)
	a.logger().Warn("manifest failed on a distfile SRC_URI misses but the GitHub release carries; the LLM fixer was not invoked",
		"package", pkg, "version", version, "distfile", found.Name, "uri", found.URI, "asset_url", asset, "release_url", apiURL)
	a.reporter.Log("warn", err.Error())
	return err
}
