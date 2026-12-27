// Package advisory answers one question for the autoupdate cooldown: does the
// candidate version fix a published security advisory? The overlay's policy
// (bentoo CLAUDE.md, "Security fixes skip the cooldown", 2026-12-18) publishes
// such a release unmasked, because for a security fix the cooldown's delay is
// the larger risk to users.
//
// Only identifiers count as evidence — CVE and GHSA ids — so every skip names
// something an auditor can look up. Which upstream document is read depends on
// where the record's url points:
//
//   - GitHub: the repository's published security advisories whose patched
//     version lies in (current, candidate], then the candidate's release notes;
//   - GitLab (any /api/v4/projects/ url): the candidate's release notes, or
//     its tag message where the project publishes no releases;
//   - download.gnome.org: the candidate's .news file (one release per file);
//   - PyPI, npm and crates.io: OSV.dev, the advisories that affect the current
//     version and no longer affect the candidate;
//   - php.net: the ChangeLog sections of the releases in (current, candidate];
//   - wireshark.org: the candidate's release notes;
//   - the chromium tarballs repository: the Chrome Releases blog;
//   - Brave: the Chrome Releases blog, for the Chromium each release carries;
//   - LibreWolf: Mozilla's advisories for the Firefox release it is built from;
//   - the GStreamer monorepo: GStreamer's security advisories.
//
// Any other upstream has no source: the answer says so (Answer.NoSource), since
// "nobody looked" is not "nothing found", and the cooldown applies as usual.
package advisory

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
)

// Doer sends one HTTP request; fetch.RetryableHTTPClient satisfies it.
type Doer interface {
	Do(req *http.Request) (*http.Response, error)
}

// maxBody bounds every response read, so an upstream answering with something
// huge does not make the apply hold it in memory. It sits above the largest
// release list measured over the overlay's GitHub records on 2026-12-19
// (sherpa-onnx, 16.4 MB for 30 releases); the previous 4 MiB cut five of them.
const maxBody = 32 << 20

// Finder looks up advisories fixed by a candidate version.
type Finder struct {
	http Doer
	// githubAPI and osvAPI are the API roots, overridable so tests can point
	// them at a local server; production uses the public endpoints.
	githubAPI string
	osvAPI    string
	// chromeBlog, mozilla and gstreamer are the vendor sites read for records
	// whose url points elsewhere; overridable for the same reason.
	chromeBlog string
	mozilla    string
	gstreamer  string
}

// Option configures a Finder.
type Option func(*Finder)

// WithGitHubAPI overrides the api.github.com root (tests).
func WithGitHubAPI(root string) Option {
	return func(f *Finder) { f.githubAPI = strings.TrimSuffix(root, "/") }
}

// WithOSVAPI overrides the api.osv.dev root (tests).
func WithOSVAPI(root string) Option {
	return func(f *Finder) { f.osvAPI = strings.TrimSuffix(root, "/") }
}

// WithVendorSites overrides the Chrome Releases, Mozilla and GStreamer roots
// with one server (tests).
func WithVendorSites(root string) Option {
	return func(f *Finder) {
		root = strings.TrimSuffix(root, "/")
		f.chromeBlog, f.mozilla, f.gstreamer = root, root, root
	}
}

// New returns a Finder that sends its requests through client.
func New(client Doer, opts ...Option) *Finder {
	f := &Finder{
		http:       client,
		githubAPI:  "https://api.github.com",
		osvAPI:     "https://api.osv.dev",
		chromeBlog: "https://chromereleases.googleblog.com",
		mozilla:    "https://www.mozilla.org",
		gstreamer:  "https://gstreamer.freedesktop.org",
	}
	for _, o := range opts {
		o(f)
	}
	return f
}

// Answer is what an upstream says about upgrading from one version to another.
// Every list holds sorted, unique ids, the CVE preferred over the GHSA when an
// advisory has both.
type Answer struct {
	// Fixes are the advisories the upgrade fixes.
	Fixes []string
	// Unfixed are the advisories that affect the current version and name no
	// fixed version. They are not evidence that the candidate fixes anything:
	// upstream has not said that any version does.
	Unfixed []string
	// NoSource is true when nothing readable was found behind the record's url,
	// so no upstream was asked and the empty lists mean nothing.
	NoSource bool
}

// source reads one upstream document. ids are the fixed advisories, unfixed the
// ones Answer.Unfixed describes.
type source func(ctx context.Context, u *url.URL, current, candidate string) (ids, unfixed []string, err error)

// fixesOnly adapts a source whose document names only what a release fixes.
func fixesOnly(read func(context.Context, *url.URL, string, string) ([]string, error)) source {
	return func(ctx context.Context, u *url.URL, current, candidate string) ([]string, []string, error) {
		ids, err := read(ctx, u, current, candidate)
		return ids, nil, err
	}
}

// Lookup asks the upstream recordURL points at which advisories upgrading from
// current to candidate fixes, and which ones it leaves without a known fix. An
// error means a source could not be read; what another source found is still
// returned with it, so one unreachable document does not hide what another one
// proved.
func (f *Finder) Lookup(ctx context.Context, recordURL, current, candidate string) (Answer, error) {
	u, err := url.Parse(recordURL)
	if err != nil {
		return Answer{}, fmt.Errorf("advisory: parsing the record url: %w", err)
	}
	sources := f.sourcesOf(u)
	if len(sources) == 0 {
		return Answer{NoSource: true}, nil
	}
	var answer Answer
	var errs []error
	for _, read := range sources {
		ids, unfixed, err := read(ctx, u, current, candidate)
		answer.Fixes = append(answer.Fixes, ids...)
		answer.Unfixed = append(answer.Unfixed, unfixed...)
		if err != nil {
			errs = append(errs, err)
		}
	}
	answer.Fixes = sortedUnique(answer.Fixes)
	// The release notes may name a fix its advisory does not.
	answer.Unfixed = slices.DeleteFunc(sortedUnique(answer.Unfixed), func(id string) bool {
		return slices.Contains(answer.Fixes, id)
	})
	return answer, errors.Join(errs...)
}

// sourcesOf returns the documents to read for a record's url, none when the url
// names no upstream that publishes any.
func (f *Finder) sourcesOf(u *url.URL) []source {
	switch {
	case u.Host == "":
		return nil
	case isChromiumTarballs(u):
		return []source{fixesOnly(f.chromeReleases)}
	case isBrave(u):
		return []source{f.githubAdvisories, fixesOnly(f.braveChromium)}
	case isLibreWolf(u):
		return []source{fixesOnly(f.firefoxAdvisories)}
	case isGStreamer(u):
		return []source{fixesOnly(f.gstreamerAdvisories)}
	case u.Host == "www.php.net" || u.Host == "php.net":
		return []source{fixesOnly(f.phpChangelog)}
	case u.Host == "www.wireshark.org":
		return []source{fixesOnly(f.wiresharkNotes)}
	case u.Host == "api.github.com" || u.Host == "github.com":
		if _, _, ok := githubRepo(u); ok {
			return []source{f.githubAdvisories, fixesOnly(f.githubReleaseNotes)}
		}
	case gitlabProject(u) != "":
		return []source{fixesOnly(f.gitlabReleaseNotes)}
	case u.Host == "download.gnome.org":
		if gnomeModule(u) != "" {
			return []source{fixesOnly(f.gnomeNews)}
		}
	default:
		if _, _, ok := osvPackage(u); ok {
			return []source{fixesOnly(f.osvFixed)}
		}
	}
	return nil
}

func sortedUnique(ids []string) []string {
	slices.Sort(ids)
	return slices.Compact(ids)
}

// cveRe and ghsaRe match the two identifier forms the policy accepts. GHSA ids
// use GitHub's restricted base-32 alphabet; matching it exactly keeps prose
// such as "GHSA-like" out.
var (
	cveRe  = regexp.MustCompile(`\bCVE-\d{4}-\d{4,}\b`)
	ghsaRe = regexp.MustCompile(`\bGHSA(?:-[23456789cfghjmpqrvwx]{4}){3}\b`)
)

// ScanIDs returns the CVE and GHSA ids text mentions, sorted and unique.
func ScanIDs(text string) []string {
	ids := append(cveRe.FindAllString(text, -1), ghsaRe.FindAllString(text, -1)...)
	return sortedUnique(ids)
}

// getJSON GETs u (or POSTs body when non-nil) and returns the bounded body of
// a 2xx answer; any other status is an error naming it.
func (f *Finder) getJSON(ctx context.Context, method, u string, body io.Reader, header map[string]string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, fmt.Errorf("advisory: building request for %s: %w", u, err)
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := f.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("advisory: fetching %s: %w", u, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return nil, fmt.Errorf("advisory: reading %s: %w", u, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, &statusError{url: u, code: resp.StatusCode}
	}
	// Said here, or the cut body fails later as malformed JSON.
	if len(data) > maxBody {
		return nil, fmt.Errorf("advisory: reading %s: the answer is over the %d MiB limit", u, maxBody>>20)
	}
	return data, nil
}

// statusError is a non-2xx answer; a source that reads a missing document as
// "no evidence" (gnomeNews) tells 404 apart from a failure through it.
type statusError struct {
	url  string
	code int
}

func (e *statusError) Error() string {
	return fmt.Sprintf("advisory: fetching %s: HTTP %d", e.url, e.code)
}

// tagMatches reports whether a release tag names version: the tag with its
// non-numeric prefix ("v", "release-", "glib-") dropped, compared as is and
// with "_" and "-" read as ".", which covers "1_2_3" style tags.
func tagMatches(tag, version string) bool {
	i := strings.IndexFunc(tag, func(r rune) bool { return r >= '0' && r <= '9' })
	if i < 0 || version == "" {
		return false
	}
	t := tag[i:]
	if t == version {
		return true
	}
	dot := strings.NewReplacer("_", ".", "-", ".")
	return dot.Replace(t) == dot.Replace(version)
}
