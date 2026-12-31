package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/provider"
)

// TestSetCompareToken: only the global token has substitutes, and each token
// that may be sent is scrubbed from the report.
func TestSetCompareToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	path := filepath.Join(home, ".config", "bentoo", "secrets")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("GITHUB_TOKEN=from-file\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GITHUB_TOKEN", "from-env")
	t.Setenv("GH_TOKEN", "")
	saved := compareToken
	t.Cleanup(func() { compareToken = saved })

	for _, tc := range []struct {
		name, provider, flag, own string
		want                      string
		redact                    []string
	}{
		{"global", "github", "", "", "from-env", []string{"from-env", "from-file"}},
		{"the repository's own", "github", "", "own", "own", []string{"own"}},
		{"--token", "github", "flag", "own", "flag", []string{"flag"}},
		// The global tokens are GitHub's: no other server may see them.
		{"gitlab without a token", "gitlab", "", "", "", nil},
		{"gitlab's own", "gitlab", "", "own", "own", []string{"own"}},
		{"gitlab with --token", "gitlab", "flag", "", "flag", []string{"flag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compareToken = tc.flag
			info := &provider.RepositoryInfo{Provider: tc.provider, Token: tc.own}
			log := slog.New(slog.DiscardHandler)
			setCompareToken(log, newSecretsWarning(log), info)
			if info.Token != tc.want {
				t.Errorf("Token = %q, want %q", info.Token, tc.want)
			}
			if got := compareRedactions(info); !slices.Equal(got, tc.redact) {
				t.Errorf("redactions = %q, want %q", got, tc.redact)
			}
		})
	}
}

// TestResolveGentooProviderKeepsGitHubTokenFromGitLab: the revive scan reads
// ::gentoo from the configured GitLab server without the GitHub token.
func TestResolveGentooProviderKeepsGitHubTokenFromGitLab(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("GITHUB_TOKEN", "from-env")
	t.Setenv("GH_TOKEN", "")

	for _, own := range []string{"", "own"} {
		t.Setenv("BENTOO_REPO_GENTOO_TOKEN", own)
		cfg := &config.Config{Repositories: map[string]*config.RepoConfig{
			"gentoo": {Provider: "gitlab", URL: "https://gitlab.example.org/repo/gentoo"},
		}}
		prov, err := resolveGentooProvider(t.Context(), slog.New(slog.DiscardHandler), cfg)
		if err != nil {
			t.Fatal(err)
		}
		defer prov.Close()
		gitlab, ok := prov.(*provider.GitLabProvider)
		if !ok {
			t.Fatalf("provider = %T, want GitLab", prov)
		}
		if gitlab.Token != own {
			t.Errorf("Token = %q, want %q", gitlab.Token, own)
		}
	}
}
