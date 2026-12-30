package github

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
	"slices"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/fileutil"
	"github.com/obentoo/bentoolkit/internal/common/httpx"
	"github.com/obentoo/bentoolkit/internal/common/secrets"
)

var (
	// ErrRateLimit indicates GitHub API rate limit exceeded
	ErrRateLimit = errors.New("GitHub API rate limit exceeded")
	// ErrNotFound indicates the requested resource was not found
	ErrNotFound = errors.New("package not found in repository")
	// ErrAPIError indicates a general GitHub API error
	ErrAPIError = errors.New("GitHub API error")
	// ErrUnauthorized indicates GitHub rejected the token (HTTP 401). An
	// error carrying it also matches ErrAPIError.
	ErrUnauthorized = errors.New("GitHub authentication rejected")
)

// Client handles communication with the GitHub API
type Client struct {
	BaseURL    string
	Repository string
	UserAgent  string
	Token      string // GitHub personal access token (optional, increases rate limit)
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

// NewClient creates a new GitHub API client
func NewClient() *Client {
	return &Client{
		BaseURL:    "https://api.github.com",
		Repository: "gentoo/gentoo",
		UserAgent:  "bentoolkit/1.0",
		HTTPClient: &http.Client{
			Timeout: 30 * time.Second,
			// A redirect to another host or to plain http must not carry the
			// token.
			CheckRedirect: httpx.CredentialRedirectPolicy,
		},
		CacheTTL: 24 * time.Hour,
	}
}

// NewClientWithOptions creates a new GitHub API client with custom options
func NewClientWithOptions(repository string, cacheDir string, timeout time.Duration) *Client {
	client := NewClient()
	if repository != "" {
		client.Repository = repository
	}
	if cacheDir != "" {
		client.CacheDir = cacheDir
	}
	if timeout > 0 {
		client.HTTPClient.Timeout = timeout
	}
	return client
}

// SetCacheDir sets the cache directory for API responses
func (c *Client) SetCacheDir(dir string) error {
	if dir == "" {
		return nil
	}
	// Expand home directory
	if strings.HasPrefix(dir, "~") {
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		dir = filepath.Join(home, dir[1:])
	}
	c.CacheDir = dir
	return os.MkdirAll(dir, 0o750)
}

// GetPackageVersions fetches all ebuild versions for a package from GitHub
func (c *Client) GetPackageVersions(ctx context.Context, category, pkg string) ([]string, error) {
	// Check cache first
	if c.CacheDir != "" {
		if versions, ok := c.loadFromCache(category, pkg); ok {
			return versions, nil
		}
	}

	// Fetch from API
	versions, err := c.fetchPackageVersions(ctx, category, pkg)
	if err != nil {
		return nil, err
	}

	// Save to cache
	if c.CacheDir != "" {
		c.saveToCache(category, pkg, versions)
	}

	return versions, nil
}

// fetchPackageVersions fetches versions from GitHub API
func (c *Client) fetchPackageVersions(ctx context.Context, category, pkg string) ([]string, error) {
	url := fmt.Sprintf("%s/repos/%s/contents/%s/%s", c.BaseURL, c.Repository, category, pkg)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}

	req.Header.Set("User-Agent", c.UserAgent)
	req.Header.Set("Accept", "application/vnd.github.v3+json")

	// Add authorization header if token is set
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTPClient.Do(req)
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

		// Parse version from filename
		matches := ebuildVersionRegex.FindStringSubmatch(entry.Name)
		if matches == nil {
			continue
		}

		// Validate package name matches
		name := matches[1]
		version := matches[2]

		if name == pkg {
			versions = append(versions, version)
		}
	}

	return versions
}

// cacheFilePath returns the cache file path for a package
func (c *Client) cacheFilePath(category, pkg string) string {
	return filepath.Join(c.CacheDir, fmt.Sprintf("%s_%s.json", category, pkg))
}

// loadFromCache attempts to load versions from cache
func (c *Client) loadFromCache(category, pkg string) ([]string, bool) {
	if c.CacheDir == "" {
		return nil, false
	}

	cacheFile := c.cacheFilePath(category, pkg)
	data, err := os.ReadFile(cacheFile) //nolint:gosec // G304: cacheFile is <CacheDir>/<category>_<pkg>.json; CacheDir is the caller's cache directory and both parts are single path elements from splitPkgAtom or the overlay scan
	if err != nil {
		return nil, false
	}

	var entry CacheEntry
	if err := json.Unmarshal(data, &entry); err != nil {
		return nil, false
	}

	// Check if cache is still valid
	if time.Since(entry.Timestamp) > c.CacheTTL {
		return nil, false
	}

	return entry.Versions, true
}

// saveToCache saves versions to cache
func (c *Client) saveToCache(category, pkg string, versions []string) {
	if c.CacheDir == "" {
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

	cacheFile := c.cacheFilePath(category, pkg)
	// Cache files use fileutil.CacheFileMode (0600, owner-only) because they
	// may hold sensitive upstream metadata.
	_ = os.WriteFile(cacheFile, data, fileutil.CacheFileMode)
}

// ClearCache removes all cached data
func (c *Client) ClearCache() error {
	if c.CacheDir == "" {
		return nil
	}
	return os.RemoveAll(c.CacheDir)
}

// GetRateLimitInfo returns current rate limit status. The request is bound to
// ctx: cancelling it aborts the lookup in flight, and the returned error wraps
// ctx.Err().
func (c *Client) GetRateLimitInfo(ctx context.Context) (remaining int, resetTime time.Time, err error) {
	url := fmt.Sprintf("%s/rate_limit", c.BaseURL)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return 0, time.Time{}, fmt.Errorf("building GitHub rate_limit request: %w", err)
	}

	req.Header.Set("User-Agent", c.UserAgent)

	// Add authorization header if token is set
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}

	resp, err := c.HTTPClient.Do(req)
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

// ResolveToken resolves a GitHub API token through the unified secrets chain,
// honouring GITHUB_TOKEN first then GH_TOKEN (the gh CLI convention). It returns
// ("", nil) when neither is set — anonymous access is allowed. A present-but-
// unreadable secrets file returns a non-nil error wrapping secrets.ErrUnreadable
// so a caller can warn rather than silently degrade to anonymous requests. This
// is the single source of truth for GitHub-token resolution.
func ResolveToken() (string, error) {
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		v, found, err := secrets.Lookup(name)
		if err != nil {
			return "", err
		}
		if found {
			return v, nil
		}
	}
	return "", nil
}

// ResolveTokens returns every GitHub token the secrets chain holds, best first:
// ResolveToken's choice, then the ones it hides. A token of the environment can
// outlive its own validity (a shell exports `gh auth token` once and gh renews
// it later) while a valid one sits in the secrets file.
//
// An unreadable secrets file is an error only when no token was found before
// it: a token in hand means nothing degrades to anonymous access.
func ResolveTokens() ([]secrets.Candidate, error) {
	var tokens []secrets.Candidate
	for _, name := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		found, err := secrets.Candidates(name)
		for _, c := range found {
			if !slices.ContainsFunc(tokens, func(t secrets.Candidate) bool { return t.Value == c.Value }) {
				tokens = append(tokens, c)
			}
		}
		if err != nil {
			if len(tokens) > 0 {
				return tokens, nil
			}
			return nil, err
		}
	}
	return tokens, nil
}
