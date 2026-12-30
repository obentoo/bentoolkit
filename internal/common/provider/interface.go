package provider

import (
	"context"
	"errors"

	"github.com/obentoo/bentoolkit/internal/common/github"
)

var (
	// ErrNotFound indicates the requested resource was not found
	ErrNotFound = errors.New("package not found in repository")
	// ErrRateLimit indicates API rate limit exceeded
	ErrRateLimit = errors.New("API rate limit exceeded")
	// ErrAPIError indicates a general API error
	ErrAPIError = errors.New("API error")
	// ErrUnauthorized indicates the host rejected the credentials (HTTP 401).
	// An error carrying it also matches ErrAPIError, so callers that only
	// know about ErrAPIError keep treating a 401 as one.
	ErrUnauthorized = errors.New("authentication rejected")
	// ErrCloneFailed indicates git clone operation failed
	ErrCloneFailed = errors.New("git clone failed")
	// ErrInvalidRepoURL indicates the repository URL is missing, has a scheme
	// outside the allowed set {http, https, git, ssh}, or has an empty host.
	ErrInvalidRepoURL = errors.New("invalid repository URL")
	// ErrInvalidBranch indicates the git branch name fails git check-ref-format
	// style validation (control chars, "..", "@{", a leading "-", shell
	// metacharacters, and similar unsafe constructs).
	ErrInvalidBranch = errors.New("invalid git branch name")
)

// Provider is the interface for fetching package versions from a repository
type Provider interface {
	// GetPackageVersions returns all ebuild versions for a package. ctx ends
	// the lookup: an HTTP implementation sends its request with it.
	GetPackageVersions(ctx context.Context, category, pkg string) ([]string, error)

	// GetName returns a human-readable name for this provider
	GetName() string

	// SupportsAPI returns true if this provider uses an API (vs git clone)
	SupportsAPI() bool

	// Close cleans up any resources (e.g., temporary directories)
	Close() error
}

// PackageDirProvider is implemented by providers that expose an on-disk package
// directory (git clone / local tree). The revive flow type-asserts to it
// (autoupdate.CanRevive); an API-only provider simply does not implement it,
// which is the "API-only" signal.
type PackageDirProvider interface {
	LocalPackagePath(category, pkg string) (string, error)
}

// Preparer is implemented by a provider that fetches its whole repository before
// the first lookup. A lookup does that on its own when Prepare was not called;
// calling it first turns a repository that cannot be fetched into one error,
// where every package would otherwise report it.
type Preparer interface {
	Prepare(ctx context.Context) error
}

// RepositoryInfo contains information about a repository to compare against
type RepositoryInfo struct {
	Name     string // e.g., "gentoo", "guru", "my-overlay"
	Provider string // "github", "gitlab", "git", "local"
	URL      string // Full URL or org/repo for GitHub/GitLab/git (remote)
	Path     string // On-disk tree for provider "local" (read in place, no clone)
	Token    string // Optional auth token
	Branch   string // Branch to use (default: master/main)
	// GitHubTokens, when set, is the list Token came from: the GitHub provider
	// tries the next one when GitHub refuses it.
	GitHubTokens *github.Tokens
}

// TakesGlobalGitHubToken reports whether the token of GITHUB_TOKEN/GH_TOKEN may
// be used for this repository. A GitLab repository is on another server, which
// must not see it.
func (r *RepositoryInfo) TakesGlobalGitHubToken() bool {
	return r.Provider == "github" && r.Token == ""
}

// Clone returns a copy of the RepositoryInfo
func (r *RepositoryInfo) Clone() *RepositoryInfo {
	return &RepositoryInfo{
		Name:     r.Name,
		Provider: r.Provider,
		URL:      r.URL,
		Path:     r.Path,
		Token:    r.Token,
		Branch:   r.Branch,

		GitHubTokens: r.GitHubTokens,
	}
}
