package provider

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/fileutil"
	"github.com/obentoo/bentoolkit/internal/common/github"
	"github.com/obentoo/bentoolkit/internal/common/httpx"
)

// GitHubProvider fetches package versions from GitHub API
type GitHubProvider struct {
	BaseURL    string
	Repository string // e.g., "gentoo/gentoo"
	UserAgent  string
	Token      string
	// Tokens, when set, is used instead of Token.
	Tokens     *github.Tokens
	HTTPClient *http.Client
	CacheDir   string
	CacheTTL   time.Duration
}

// ContentEntry represents a file/directory entry from GitHub Contents API
type ContentEntry struct {
	Name        string `json:"name"`
	Path        string `json:"path"`
	Type        string `json:"type"` // "file" or "dir"
	DownloadURL string `json:"download_url,omitempty"`
}

// CacheEntry represents a cached API response
type CacheEntry struct {
	Versions  []string  `json:"versions"`
	Timestamp time.Time `json:"timestamp"`
}

// NewGitHubProvider creates a new GitHub API provider
func NewGitHubProvider(repoInfo *RepositoryInfo) (*GitHubProvider, error) {
	repository, err := gitHubRepository(repoInfo)
	if err != nil {
		return nil, err
	}

	p := &GitHubProvider{
		BaseURL:    "https://api.github.com",
		Repository: repository,
		UserAgent:  "bentoolkit/1.0",
		Token:      repoInfo.Token,
		Tokens:     repoInfo.GitHubTokens,
		HTTPClient: &http.Client{
			Timeout:   30 * time.Second,
			Transport: httpx.BuildTransport(),
			// A redirect to another host or to plain http must not carry the
			// token.
			CheckRedirect: httpx.CredentialRedirectPolicy,
		},
		CacheTTL: 24 * time.Hour,
	}

	// Setup default cache directory
	home, err := os.UserHomeDir()
	if err == nil {
		p.CacheDir = filepath.Join(home, ".cache", "bentoo", "compare", "github", strings.ReplaceAll(repository, "/", "_"))
		os.MkdirAll(p.CacheDir, 0o750) //nolint:errcheck // best-effort cache dir creation
	}

	return p, nil
}

// gitHubRepository returns the "org/repo" the API addresses a repository by. The
// url setting holds either that or the repository's full address. Anything else
// is refused: the API answers 404 to it, which a lookup reads as "this
// repository does not carry the package". The refusal does not repeat the url,
// which may hold a credential.
func gitHubRepository(repoInfo *RepositoryInfo) (string, error) {
	if err := requireURL(repoInfo); err != nil {
		return "", err
	}
	repository := strings.TrimRight(strings.TrimSpace(repoInfo.URL), "/")
	if orgRepo := extractGitHubOrgRepo(repository); orgRepo != "" {
		return orgRepo, nil
	}
	org, name, _ := strings.Cut(repository, "/")
	if org == "" || name == "" || strings.ContainsAny(repository, ":@") || strings.Contains(name, "/") {
		return "", fmt.Errorf("%w: repository %q: a github url is \"org/repo\" or https://github.com/org/repo", ErrInvalidRepoURL, repoInfo.Name)
	}
	return repository, nil
}

// GetName returns the provider name
func (p *GitHubProvider) GetName() string {
	return fmt.Sprintf("GitHub API (%s)", p.Repository)
}

// SupportsAPI returns true
func (p *GitHubProvider) SupportsAPI() bool {
	return true
}

// Close cleans up resources
func (p *GitHubProvider) Close() error {
	return nil
}

// SetCacheDir sets the cache directory for API responses
func (p *GitHubProvider) SetCacheDir(dir string) error {
	if dir == "" {
		return nil
	}
	if strings.HasPrefix(dir, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, dir[1:])
	}
	p.CacheDir = dir
	return os.MkdirAll(dir, 0o750)
}

// GetPackageVersions fetches all ebuild versions for a package from GitHub
func (p *GitHubProvider) GetPackageVersions(ctx context.Context, category, pkg string) ([]string, error) {
	// Check cache first
	if p.CacheDir != "" {
		if versions, ok := p.loadFromCache(category, pkg); ok {
			return versions, nil
		}
	}

	// Fetch from API
	versions, err := p.fetchPackageVersions(ctx, category, pkg)
	if err != nil {
		return nil, err
	}

	// Save to cache
	if p.CacheDir != "" {
		p.saveToCache(category, pkg, versions)
	}

	return versions, nil
}

// fetchPackageVersions fetches versions from GitHub API
func (p *GitHubProvider) fetchPackageVersions(ctx context.Context, category, pkg string) ([]string, error) {
	url := fmt.Sprintf("%s/repos/%s/contents/%s/%s", p.BaseURL, p.Repository, category, pkg)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", p.UserAgent)
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	resp, err := p.do(req)
	if err != nil {
		return nil, fmt.Errorf("GitHub lookup %s/%s: %w", category, pkg, err)
	}
	// Cap every read of this body: an oversized or hostile response fails
	// with httpx.ErrResponseTooLarge instead of exhausting memory.
	resp.Body = http.MaxBytesReader(nil, resp.Body, httpx.MaxBodyBytes)
	defer resp.Body.Close()

	// Handle rate limiting
	if resp.StatusCode == 403 {
		resetHeader := resp.Header.Get("X-RateLimit-Reset")
		return nil, fmt.Errorf("%w: rate limit resets at %s", ErrRateLimit, resetHeader)
	}

	// Handle not found
	if resp.StatusCode == 404 {
		return nil, ErrNotFound
	}

	// Handle rejected credentials: still an API error, and also an auth one
	if resp.StatusCode == http.StatusUnauthorized {
		body, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("%w: %w: status %d: %s", ErrAPIError, ErrUnauthorized, resp.StatusCode, string(body))
	}

	// Handle other errors
	if resp.StatusCode != 200 {
		// The quoted error body is best-effort, except that an oversized one
		// is reported as such rather than quoted.
		body, readErr := io.ReadAll(resp.Body)
		if readErr = httpx.ClassifyBodyReadError(readErr); errors.Is(readErr, httpx.ErrResponseTooLarge) {
			return nil, fmt.Errorf("reading GitHub error response for %s/%s: %w", category, pkg, readErr)
		}
		return nil, fmt.Errorf("%w: status %d: %s", ErrAPIError, resp.StatusCode, string(body))
	}

	// Parse response
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading GitHub response for %s/%s: %w", category, pkg, httpx.ClassifyBodyReadError(err))
	}

	var entries []ContentEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return nil, fmt.Errorf("failed to parse GitHub response: %w", err)
	}

	// Extract versions from ebuild filenames
	versions := extractVersionsFromEntries(entries, pkg)

	return versions, nil
}

// ebuildVersionRegex matches package-version.ebuild format
var ebuildVersionRegex = regexp.MustCompile(`^(.+)-(\d+[\d.]*[\w._-]*)\.ebuild$`)

// extractVersionsFromEntries extracts version strings from ContentEntry list
func extractVersionsFromEntries(entries []ContentEntry, pkg string) []string {
	var versions []string

	for _, entry := range entries {
		if entry.Type != "file" {
			continue
		}
		if !strings.HasSuffix(entry.Name, ".ebuild") {
			continue
		}

		matches := ebuildVersionRegex.FindStringSubmatch(entry.Name)
		if matches == nil {
			continue
		}

		name := matches[1]
		version := matches[2]

		if name == pkg {
			versions = append(versions, version)
		}
	}

	return versions
}

// cacheFilePath returns the cache file path for a package
func (p *GitHubProvider) cacheFilePath(category, pkg string) string {
	return filepath.Join(p.CacheDir, fmt.Sprintf("%s_%s.json", category, pkg))
}

// loadFromCache attempts to load versions from cache
func (p *GitHubProvider) loadFromCache(category, pkg string) ([]string, bool) {
	if p.CacheDir == "" {
		return nil, false
	}

	cacheFile := p.cacheFilePath(category, pkg)
	data, err := os.ReadFile(cacheFile) //nolint:gosec // G304: cacheFile is <CacheDir>/<category>_<pkg>.json; CacheDir is under ~/.cache/bentoo and both parts are single path elements from splitPkgAtom or the overlay scan
	if err != nil {
		return nil, false
	}

	var entry CacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}

	if time.Since(entry.Timestamp) > p.CacheTTL {
		return nil, false
	}

	return entry.Versions, true
}

// saveToCache saves versions to cache
func (p *GitHubProvider) saveToCache(category, pkg string, versions []string) {
	if p.CacheDir == "" {
		return
	}

	entry := CacheEntry{
		Versions:  versions,
		Timestamp: time.Now(),
	}

	data, err := json.Marshal(entry)
	if err != nil {
		return
	}

	cacheFile := p.cacheFilePath(category, pkg)
	// Cache files use 0600 (owner-only): they may hold sensitive upstream
	// metadata. os.WriteFile applies the mode on file creation directly.
	_ = os.WriteFile(cacheFile, data, fileutil.CacheFileMode)
}

// do sends req with the provider's token, and again with the next one of Tokens
// while GitHub refuses it.
func (p *GitHubProvider) do(req *http.Request) (*http.Response, error) {
	switch {
	case p.Tokens != nil:
		p.Tokens.Authorize(req)
	case p.Token != "":
		req.Header.Set("Authorization", "Bearer "+p.Token)
	}
	for {
		resp, err := p.HTTPClient.Do(req)
		if err != nil || !p.Tokens.Retry(req, resp.StatusCode) {
			return resp, err
		}
		_ = resp.Body.Close()
	}
}

// GetRateLimitInfo returns current rate limit status. The request is bound to
// ctx: cancelling it aborts the lookup in flight, and the returned error wraps
// ctx.Err().
func (p *GitHubProvider) GetRateLimitInfo(ctx context.Context) (remaining int, resetTime time.Time, err error) {
	url := fmt.Sprintf("%s/rate_limit", p.BaseURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("building GitHub rate_limit request: %w", err)
	}

	req.Header.Set("User-Agent", p.UserAgent)

	resp, err := p.do(req)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("GitHub rate_limit request: %w", err)
	}
	resp.Body = http.MaxBytesReader(nil, resp.Body, httpx.MaxBodyBytes)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("reading GitHub rate_limit response: %w", httpx.ClassifyBodyReadError(err))
	}

	var result struct {
		Resources struct {
			Core struct {
				Remaining int   `json:"remaining"`
				Reset     int64 `json:"reset"`
			} `json:"core"`
		} `json:"resources"`
	}

	if err := json.Unmarshal(body, &result); err != nil {
		return 0, time.Time{}, err
	}

	resetTime = time.Unix(result.Resources.Core.Reset, 0)
	return result.Resources.Core.Remaining, resetTime, nil
}

// Ensure GitHubProvider implements Provider interface
var _ Provider = (*GitHubProvider)(nil)
