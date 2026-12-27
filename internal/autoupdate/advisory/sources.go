package advisory

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// githubAccept is the media type GitHub documents for its REST API.
var githubAccept = map[string]string{"Accept": "application/vnd.github+json"}

// githubRepo returns owner and repo from an api.github.com/repos/<o>/<r>/… or
// github.com/<o>/<r>/… url.
func githubRepo(u *url.URL) (string, string, bool) {
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if u.Host == "api.github.com" {
		if len(parts) < 3 || parts[0] != "repos" {
			return "", "", false
		}
		parts = parts[1:]
	}
	if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
		return "", "", false
	}
	return parts[0], parts[1], true
}

// githubAdvisories reads the repository's published security advisories. An
// advisory with a patched version in (current, candidate] is fixed: the upgrade
// crosses the fix even when it skips the exact patched release. One that names
// no patched version and whose range covers current is unfixed.
func (f *Finder) githubAdvisories(ctx context.Context, u *url.URL, current, candidate string) ([]string, []string, error) {
	owner, repo, ok := githubRepo(u)
	if !ok {
		return nil, nil, nil
	}
	endpoint := fmt.Sprintf("%s/repos/%s/%s/security-advisories?state=published&per_page=100", f.githubAPI, owner, repo)
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, githubAccept)
	if err != nil {
		return nil, nil, err
	}
	var advisories []struct {
		GHSA            string                `json:"ghsa_id"`
		CVE             string                `json:"cve_id"`
		Vulnerabilities []githubVulnerability `json:"vulnerabilities"`
	}
	if err := json.Unmarshal(data, &advisories); err != nil {
		return nil, nil, fmt.Errorf("advisory: decoding %s: %w", endpoint, err)
	}
	var ids, unfixed []string
	for _, adv := range advisories {
		id := cmp.Or(adv.CVE, adv.GHSA)
		if id == "" {
			continue
		}
		switch {
		case slices.ContainsFunc(adv.Vulnerabilities, func(v githubVulnerability) bool {
			return patchedWithin(v.Patched, current, candidate)
		}):
			ids = append(ids, id)
		case slices.ContainsFunc(adv.Vulnerabilities, func(v githubVulnerability) bool {
			return !strings.ContainsAny(v.Patched, "0123456789") && rangeCovers(v.Range, current)
		}):
			unfixed = append(unfixed, id)
		}
	}
	return ids, unfixed, nil
}

// githubVulnerability is one affected package of an advisory. Both fields are
// free text a maintainer types; "no fix" is written "", "None", "TBD" or
// "Not patched currently".
type githubVulnerability struct {
	Range   string `json:"vulnerable_version_range"`
	Patched string `json:"patched_versions"`
}

// rangeCovers reports whether a vulnerable range covers version. It reads the
// comparisons GitHub documents (">= 1.0, <= 1.4", all of which must hold), one
// bare version, and "all". Any other text (prose, a commit, "8.5.0- 10.0.1")
// covers nothing: a claim that users are affected needs a range that says so.
func rangeCovers(vulnerable, version string) bool {
	if !ebuild.IsValidVersion(version) {
		return false
	}
	if strings.EqualFold(strings.TrimSpace(vulnerable), "all") {
		return true
	}
	for _, part := range strings.Split(vulnerable, ",") {
		part = strings.TrimSpace(part)
		bound := strings.TrimLeft(part, "<>= ")
		op := strings.TrimSpace(part[:len(part)-len(bound)])
		bound = strings.TrimPrefix(bound, "v")
		if !ebuild.IsValidVersion(bound) {
			return false
		}
		order := ebuild.CompareVersions(version, bound)
		var holds bool
		switch op {
		case "<":
			holds = order < 0
		case "<=":
			holds = order <= 0
		case ">":
			holds = order > 0
		case ">=":
			holds = order >= 0
		case "", "=", "==":
			holds = order == 0
		}
		if !holds {
			return false
		}
	}
	return true
}

// patchedWithin reports whether one of the comma-separated patched versions
// ("1.2.3", ">= 1.2.3") lies in (current, candidate]. Without a current
// version only the candidate itself counts.
func patchedWithin(patched, current, candidate string) bool {
	for _, p := range strings.Split(patched, ",") {
		p = strings.TrimLeft(strings.TrimSpace(p), ">=v ")
		if p == "" {
			continue
		}
		if current == "" {
			if ebuild.CompareVersions(p, candidate) == 0 {
				return true
			}
			continue
		}
		if ebuild.CompareVersions(p, current) > 0 && ebuild.CompareVersions(p, candidate) <= 0 {
			return true
		}
	}
	return false
}

// githubRelease is the part of a GitHub release the lookups read.
type githubRelease struct {
	Tag  string `json:"tag_name"`
	Name string `json:"name"`
	Body string `json:"body"`
}

// githubReleaseNotes scans the notes of the release tagged with candidate.
func (f *Finder) githubReleaseNotes(ctx context.Context, u *url.URL, _, candidate string) ([]string, error) {
	release, err := f.githubReleaseOf(ctx, u, candidate)
	if err != nil || release == nil {
		return nil, err
	}
	return ScanIDs(release.Body), nil
}

// githubReleaseOf returns the release of version, or nil when there is none.
//
// It asks for the tag by name first, as "vX" and then "X": one small answer,
// and it finds a stable release however many nightlies came after it, where
// the list holds only the newest 30 and weighs megabytes (openai/codex: 12 MB).
// The list is read for the other tag spellings (tagMatches).
func (f *Finder) githubReleaseOf(ctx context.Context, u *url.URL, version string) (*githubRelease, error) {
	owner, repo, ok := githubRepo(u)
	if !ok || version == "" {
		return nil, nil
	}
	base := fmt.Sprintf("%s/repos/%s/%s/releases", f.githubAPI, owner, repo)
	for _, tag := range []string{"v" + version, version} {
		endpoint := base + "/tags/" + url.PathEscape(tag)
		data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, githubAccept)
		var status *statusError
		if errors.As(err, &status) && status.code == http.StatusNotFound {
			continue
		}
		if err != nil {
			return nil, err
		}
		var release githubRelease
		if err := json.Unmarshal(data, &release); err != nil {
			return nil, fmt.Errorf("advisory: decoding %s: %w", endpoint, err)
		}
		return &release, nil
	}

	endpoint := base + "?per_page=30"
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, githubAccept)
	if err != nil {
		return nil, err
	}
	var releases []githubRelease
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, fmt.Errorf("advisory: decoding %s: %w", endpoint, err)
	}
	for i := range releases {
		if tagMatches(releases[i].Tag, version) {
			return &releases[i], nil
		}
	}
	return nil, nil
}

// gitlabProject returns the escaped project a GitLab API url names, or "".
func gitlabProject(u *url.URL) string {
	_, rest, _ := strings.Cut(u.EscapedPath(), "/api/v4/projects/")
	project, _, _ := strings.Cut(rest, "/")
	return project
}

// gitlabReleaseNotes scans the description of the release tagged with
// candidate, on the GitLab instance and project the record's API url names.
func (f *Finder) gitlabReleaseNotes(ctx context.Context, u *url.URL, _, candidate string) ([]string, error) {
	root := fmt.Sprintf("%s://%s/api/v4/projects/%s", u.Scheme, u.Host, gitlabProject(u))
	endpoint := root + "/releases?per_page=30"
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	var status *statusError
	if errors.As(err, &status) && (status.code == http.StatusForbidden || status.code == http.StatusNotFound) {
		return f.gitlabTagMessage(ctx, root, candidate)
	}
	if err != nil {
		return nil, err
	}
	var releases []struct {
		Tag         string `json:"tag_name"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(data, &releases); err != nil {
		return nil, fmt.Errorf("advisory: decoding %s: %w", endpoint, err)
	}
	for _, r := range releases {
		if tagMatches(r.Tag, candidate) {
			return ScanIDs(r.Description), nil
		}
	}
	return nil, nil
}

// gitlabTagMessage scans the message of the tag naming candidate. GitLab
// answers 403 for the releases of a project that has the feature turned off,
// while its tags stay public (wine/wine-staging on gitlab.winehq.org,
// 2026-12-19). When the tags are refused too, that error is the answer.
func (f *Finder) gitlabTagMessage(ctx context.Context, root, candidate string) ([]string, error) {
	endpoint := root + "/repository/tags?per_page=30"
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	if err != nil {
		return nil, err
	}
	var tags []struct {
		Name    string `json:"name"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(data, &tags); err != nil {
		return nil, fmt.Errorf("advisory: decoding %s: %w", endpoint, err)
	}
	for _, t := range tags {
		if tagMatches(t.Name, candidate) {
			return ScanIDs(t.Message), nil
		}
	}
	return nil, nil
}

// gnomeModule returns the module a download.gnome.org/sources/<module>/ url
// names, or "".
func gnomeModule(u *url.URL) string {
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || parts[0] != "sources" {
		return ""
	}
	return parts[1]
}

// gnomeNews scans <name>-<candidate>.news, which download.gnome.org publishes
// beside each tarball with that release's NEWS section only (checked on
// glib-2.90.3.news, 2026-12-18). A missing file is no evidence, not an error:
// not every module ships one.
func (f *Finder) gnomeNews(ctx context.Context, u *url.URL, _, candidate string) ([]string, error) {
	name := gnomeModule(u)
	fields := strings.SplitN(candidate, ".", 3)
	if len(fields) < 2 {
		return nil, nil
	}
	series := fields[0] + "." + fields[1]
	endpoint := fmt.Sprintf("%s://%s/sources/%s/%s/%s-%s.news", u.Scheme, u.Host, name, series, name, candidate)
	data, err := f.getJSON(ctx, http.MethodGet, endpoint, nil, nil)
	var status *statusError
	if errors.As(err, &status) && status.code == http.StatusNotFound {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return ScanIDs(string(data)), nil
}

// osvPackage maps a registry url to OSV's ecosystem and package name.
func osvPackage(u *url.URL) (string, string, bool) {
	path := strings.Trim(u.Path, "/")
	switch u.Host {
	case "pypi.org":
		parts := strings.Split(path, "/")
		if len(parts) >= 2 && parts[0] == "pypi" {
			return "PyPI", parts[1], true
		}
	case "crates.io":
		parts := strings.Split(path, "/")
		if len(parts) >= 4 && parts[0] == "api" && parts[2] == "crates" {
			return "crates.io", parts[3], true
		}
	case "registry.npmjs.org":
		parts := strings.Split(path, "/")
		if len(parts) >= 2 && strings.HasPrefix(parts[0], "@") {
			return "npm", parts[0] + "/" + parts[1], true
		}
		if len(parts) >= 1 && parts[0] != "" {
			return "npm", parts[0], true
		}
	}
	return "", "", false
}

// osvFixed returns the advisories OSV lists for current and no longer lists
// for candidate: the ones the upgrade fixes.
func (f *Finder) osvFixed(ctx context.Context, u *url.URL, current, candidate string) ([]string, error) {
	ecosystem, name, ok := osvPackage(u)
	if !ok || current == "" {
		return nil, nil
	}
	before, err := f.osvQuery(ctx, ecosystem, name, current)
	if err != nil {
		return nil, err
	}
	if len(before) == 0 {
		return nil, nil
	}
	after, err := f.osvQuery(ctx, ecosystem, name, candidate)
	if err != nil {
		return nil, err
	}
	var ids []string
	for id, display := range before {
		if _, still := after[id]; !still {
			ids = append(ids, display)
		}
	}
	return ids, nil
}

// osvQuery returns OSV id -> display id (the CVE alias when there is one) of
// every advisory affecting ecosystem/name at version.
func (f *Finder) osvQuery(ctx context.Context, ecosystem, name, version string) (map[string]string, error) {
	body, err := json.Marshal(map[string]any{
		"package": map[string]string{"name": name, "ecosystem": ecosystem},
		"version": version,
	})
	if err != nil {
		return nil, fmt.Errorf("advisory: encoding OSV query for %s: %w", name, err)
	}
	endpoint := f.osvAPI + "/v1/query"
	data, err := f.getJSON(ctx, http.MethodPost, endpoint, bytes.NewReader(body), map[string]string{"Content-Type": "application/json"})
	if err != nil {
		return nil, err
	}
	var resp struct {
		Vulns []struct {
			ID      string   `json:"id"`
			Aliases []string `json:"aliases"`
		} `json:"vulns"`
	}
	if err := json.Unmarshal(data, &resp); err != nil {
		return nil, fmt.Errorf("advisory: decoding OSV answer for %s %s: %w", name, version, err)
	}
	out := make(map[string]string, len(resp.Vulns))
	for _, v := range resp.Vulns {
		display := v.ID
		for _, a := range v.Aliases {
			if strings.HasPrefix(a, "CVE-") {
				display = a
				break
			}
		}
		out[v.ID] = display
	}
	return out, nil
}
