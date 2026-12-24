package provider

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Without a url every remote provider used to go ahead: git cloned
// https://github.com/.git, and the APIs answered 404 to each lookup, so the
// report said ::gentoo carried none of the packages.
func TestRemoteProvidersNeedAURL(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, provider, url string
		clone               bool
	}{
		{name: "git", provider: "git"},
		{name: "unnamed provider", provider: ""},
		{name: "github", provider: "github"},
		{name: "gitlab", provider: "gitlab"},
		{name: "blank", provider: "git", url: "  "},
		{name: "local tree with --clone", provider: "local", clone: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prov, err := NewProvider(&RepositoryInfo{Name: "gentoo", Provider: tc.provider, URL: tc.url, Path: "/var/db/repos/gentoo"}, tc.clone)
			if !errors.Is(err, ErrInvalidRepoURL) {
				t.Fatalf("NewProvider = %v, %v; want an error wrapping ErrInvalidRepoURL", prov, err)
			}
			for _, want := range []string{`"gentoo"`, "repositories.gentoo.url", "provider: local"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error = %q, want it to contain %q", err, want)
				}
			}
		})
	}
}

// config.example.yaml offers both spellings, and the API takes only the short
// one.
func TestGitHubProviderTakesAFullAddress(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/gentoo/gentoo/contents/app-misc/foo" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`[{"name":"foo-1.0.ebuild","type":"file"}]`))
	}))
	defer server.Close()

	for _, url := range []string{
		"gentoo/gentoo",
		"gentoo/gentoo/",
		"https://github.com/gentoo/gentoo",
		"https://github.com/gentoo/gentoo.git",
		" github.com/gentoo/gentoo ",
	} {
		t.Run(url, func(t *testing.T) {
			prov, err := NewGitHubProvider(&RepositoryInfo{Name: "gentoo", Provider: "github", URL: url})
			if err != nil {
				t.Fatalf("NewGitHubProvider(%q): %v", url, err)
			}
			prov.BaseURL, prov.CacheDir = server.URL, ""
			versions, err := prov.GetPackageVersions(t.Context(), "app-misc", "foo")
			if err != nil || len(versions) != 1 || versions[0] != "1.0" {
				t.Errorf("GetPackageVersions = %v, %v; want [1.0]", versions, err)
			}
		})
	}
}

// An address the API cannot be asked about is refused, and the refusal does not
// print it: it can hold a credential.
func TestGitHubProviderRefusesOtherAddresses(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, url := range []string{
		"gentoo",
		"/gentoo",
		"https://token-1234@ghe.example.org/org/repo",
		"git@github.com:gentoo/gentoo.git",
		"group/subgroup/project",
	} {
		t.Run(url, func(t *testing.T) {
			_, err := NewGitHubProvider(&RepositoryInfo{Name: "mine", Provider: "github", URL: url})
			if !errors.Is(err, ErrInvalidRepoURL) {
				t.Fatalf("NewGitHubProvider(%q) error = %v, want one wrapping ErrInvalidRepoURL", url, err)
			}
			if !strings.Contains(err.Error(), `"mine"`) {
				t.Errorf("error = %q, want it to name the repository", err)
			}
			if strings.Contains(err.Error(), "token-1234") {
				t.Errorf("error = %q repeats the credential in the url", err)
			}
		})
	}
}
