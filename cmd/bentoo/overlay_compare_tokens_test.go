package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"testing"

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
		name, flag, own string
		want            string
		redact          []string
	}{
		{"global", "", "", "from-env", []string{"from-env", "from-file"}},
		{"the repository's own", "", "own", "own", []string{"own"}},
		{"--token", "flag", "own", "flag", []string{"flag"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			compareToken = tc.flag
			info := &provider.RepositoryInfo{Token: tc.own}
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
