package advisory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// The sources below read vendors that publish their fixes on a page of their
// own, not through the API the record's url points at.

// maxGStreamerPages bounds the advisory pages one lookup opens: GStreamer
// prints the fixed version on each advisory's page, not in the index.
const maxGStreamerPages = 20

// crosses reports whether version lies in (current, candidate]. Without a
// current version only the candidate itself counts.
func crosses(version, current, candidate string) bool {
	if current == "" {
		return ebuild.CompareVersions(version, candidate) == 0
	}
	return ebuild.CompareVersions(version, current) > 0 && ebuild.CompareVersions(version, candidate) <= 0
}

// isChromiumTarballs recognizes the repository the chromium ebuild tracks. Its
// releases carry only source tarballs; the fixes are on Chrome's own blog.
func isChromiumTarballs(u *url.URL) bool {
	owner, repo, ok := githubRepo(u)
	return ok && owner == "chromium-linux-tarballs" && repo == "chromium-tarballs"
}

// isBrave recognizes the repository Brave publishes its releases in.
func isBrave(u *url.URL) bool {
	owner, repo, ok := githubRepo(u)
	return ok && owner == "brave" && repo == "brave-browser"
}

// isLibreWolf recognizes LibreWolf's Codeberg repositories.
func isLibreWolf(u *url.URL) bool {
	return u.Host == "codeberg.org" && strings.HasPrefix(u.Path, "/api/v1/repos/librewolf/")
}

// isGStreamer recognizes the GStreamer monorepo, whose modules are released
// together under one version.
func isGStreamer(u *url.URL) bool {
	return strings.HasPrefix(u.EscapedPath(), "/api/v4/projects/gstreamer%2Fgstreamer/")
}

var phpSectionRe = regexp.MustCompile(`<section class="version" id="([0-9][0-9A-Za-z.]*)"`)

// phpChangelog scans the ChangeLog sections of every release the upgrade
// crosses. Only the candidate's own series counts: an 8.6 bump must not be
// credited with what 8.5.14 fixed.
func (f *Finder) phpChangelog(ctx context.Context, u *url.URL, current, candidate string) ([]string, error) {
	fields := strings.SplitN(candidate, ".", 3)
	if len(fields) < 3 {
		return nil, nil
	}
	series := fields[0] + "." + fields[1] + "."
	endpoint := fmt.Sprintf("%s://%s/ChangeLog-%s.php", u.Scheme, u.Host, fields[0])
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	if err != nil {
		return nil, err
	}
	page := string(data)
	marks := phpSectionRe.FindAllStringSubmatchIndex(page, -1)
	if len(marks) == 0 {
		return nil, fmt.Errorf("advisory: %s: no release section found, its layout may have changed", endpoint)
	}
	var ids []string
	for i, m := range marks {
		version := page[m[2]:m[3]]
		if !strings.HasPrefix(version, series) || !crosses(version, current, candidate) {
			continue
		}
		end := len(page)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		ids = append(ids, ScanIDs(page[m[0]:end])...)
	}
	return ids, nil
}

// wiresharkNotes scans the candidate's release notes page.
func (f *Finder) wiresharkNotes(ctx context.Context, u *url.URL, _, candidate string) ([]string, error) {
	endpoint := fmt.Sprintf("%s://%s/docs/relnotes/wireshark-%s.html", u.Scheme, u.Host, candidate)
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	if err != nil {
		return nil, err
	}
	return ScanIDs(string(data)), nil
}

var chromeVersionRe = regexp.MustCompile(`\b[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\b`)

// chromeReleases scans the desktop posts of the Chrome Releases blog whose
// version the upgrade crosses. A post names one build per platform; the lowest
// is the one Linux gets, so a higher Mac or Windows build cannot credit an
// already installed release's fixes to the candidate.
func (f *Finder) chromeReleases(ctx context.Context, _ *url.URL, current, candidate string) ([]string, error) {
	endpoint := f.chromeBlog + "/feeds/posts/default/-/Stable%20updates?alt=json&max-results=20"
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	if err != nil {
		return nil, err
	}
	type text struct {
		T string `json:"$t"`
	}
	var blog struct {
		Feed struct {
			Entry []struct {
				Title   text `json:"title"`
				Content text `json:"content"`
			} `json:"entry"`
		} `json:"feed"`
	}
	if err := json.Unmarshal(data, &blog); err != nil {
		return nil, fmt.Errorf("advisory: decoding %s: %w", endpoint, err)
	}
	var ids []string
	for _, post := range blog.Feed.Entry {
		if !strings.Contains(post.Title.T, "Desktop") {
			continue
		}
		lowest := ""
		for _, v := range chromeVersionRe.FindAllString(post.Content.T, -1) {
			if lowest == "" || ebuild.CompareVersions(v, lowest) < 0 {
				lowest = v
			}
		}
		if lowest != "" && crosses(lowest, current, candidate) {
			ids = append(ids, ScanIDs(post.Content.T)...)
		}
	}
	return ids, nil
}

var braveChromiumRe = regexp.MustCompile(`\(Chromium ([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)\)`)

// braveChromium credits a Brave release with the Chrome fixes its Chromium
// brings. Brave's own notes name the Chromium version and no CVE: 1.101.67
// (2026-12-19) moved 159.0.8154.107 to .113, 16 CVEs, and stayed masked.
// An equal Chromium on both sides fixes nothing there.
func (f *Finder) braveChromium(ctx context.Context, u *url.URL, current, candidate string) ([]string, error) {
	if current == "" {
		return nil, nil
	}
	var builds [2]string
	for i, version := range []string{current, candidate} {
		release, err := f.githubReleaseOf(ctx, u, version)
		if err != nil {
			return nil, err
		}
		if release == nil {
			return nil, fmt.Errorf("advisory: Brave %s has no GitHub release to read its Chromium version from", version)
		}
		m := braveChromiumRe.FindStringSubmatch(release.Name + "\n" + release.Body)
		if m == nil {
			return nil, fmt.Errorf("advisory: the notes of Brave %s name no Chromium version, their layout may have changed", version)
		}
		builds[i] = m[1]
	}
	return f.chromeReleases(ctx, u, builds[0], builds[1])
}

var (
	firefoxHeadingRe = regexp.MustCompile(`<h3 id="firefox([0-9][0-9.]*)"`)
	mfsaRe           = regexp.MustCompile(`/security/advisories/(mfsa[0-9]{4}-[0-9]+)/`)
)

// firefoxAdvisories reads Mozilla's advisories for the Firefox release a
// LibreWolf version is built from: 162.0.1_p1 is Firefox 162.0.1.
func (f *Finder) firefoxAdvisories(ctx context.Context, _ *url.URL, current, candidate string) ([]string, error) {
	current, _, _ = strings.Cut(current, "_p")
	candidate, _, _ = strings.Cut(candidate, "_p")
	endpoint := f.mozilla + "/en-US/security/known-vulnerabilities/firefox/"
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	if err != nil {
		return nil, err
	}
	page := string(data)
	marks := firefoxHeadingRe.FindAllStringSubmatchIndex(page, -1)
	if len(marks) == 0 {
		return nil, fmt.Errorf("advisory: %s: no release heading found, its layout may have changed", endpoint)
	}
	var ids []string
	for i, m := range marks {
		if !crosses(page[m[2]:m[3]], current, candidate) {
			continue
		}
		end := len(page)
		if i+1 < len(marks) {
			end = marks[i+1][0]
		}
		for _, adv := range mfsaRe.FindAllStringSubmatch(page[m[0]:end], -1) {
			body, err := f.getJSON(ctx, http.MethodGet, f.mozilla+"/en-US/security/advisories/"+adv[1]+"/", nil, nil)
			if err != nil {
				return ids, err
			}
			ids = append(ids, ScanIDs(string(body))...)
		}
	}
	return ids, nil
}

var (
	gstPageRe  = regexp.MustCompile(`/security/(sa-[0-9]{4}-[0-9]+\.html)`)
	gstFixedRe = regexp.MustCompile(`(?:<|&lt;)\s*([0-9]+(?:\.[0-9]+)+)`)
)

// gstreamerAdvisories opens the newest advisories until one names a fixed
// version the upgrade crosses. One is enough evidence, and stopping there
// keeps the lookup to a request or two for a security release. The modules
// share one version, so an advisory for any of them counts.
func (f *Finder) gstreamerAdvisories(ctx context.Context, _ *url.URL, current, candidate string) ([]string, error) {
	index, err := f.getJSON(ctx, http.MethodGet, f.gstreamer+"/security/", nil, nil)
	if err != nil {
		return nil, err
	}
	pages := gstPageRe.FindAllStringSubmatch(string(index), -1)
	if len(pages) == 0 {
		return nil, fmt.Errorf("advisory: %s/security/: no advisory found, its layout may have changed", f.gstreamer)
	}
	seen := make(map[string]bool, maxGStreamerPages)
	for _, p := range pages {
		if seen[p[1]] {
			continue
		}
		if len(seen) == maxGStreamerPages {
			break
		}
		seen[p[1]] = true
		data, err := f.getJSON(ctx, http.MethodGet, f.gstreamer+"/security/"+p[1], nil, nil)
		if err != nil {
			return nil, err
		}
		_, affected, ok := strings.Cut(string(data), "Affected Versions")
		if !ok {
			continue
		}
		affected, details, _ := strings.Cut(affected, "IDs")
		for _, m := range gstFixedRe.FindAllStringSubmatch(affected, -1) {
			if crosses(m[1], current, candidate) {
				own, _, _ := strings.Cut(details, "Details")
				return ScanIDs(own), nil
			}
		}
	}
	return nil, nil
}
