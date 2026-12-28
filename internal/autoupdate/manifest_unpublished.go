package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/vendor"
	"github.com/obentoo/bentoolkit/internal/common/distfiles"
)

// ErrUpstreamUnpublished reports that a failed manifest step met a distfile
// upstream does not serve yet: the candidate's URL answers 404 while the URL
// of the same shape that the published version fetched still answers. It is
// always wrapped beside ErrManifestEnvironment, so a check reports the bump
// WAIT and the LLM manifest fixer is not invoked: no ebuild edit creates a
// file upstream has not uploaded.
var ErrUpstreamUnpublished = errors.New("upstream has not published the distfile yet")

const (
	// maxUnpublishedProbes bounds the HEAD requests one classification
	// sends. A failed run usually leaves one or two files missing; a run
	// stopped early can leave hundreds (a crate list), and probing them all
	// would turn a classification into a second download pass.
	maxUnpublishedProbes = 16
	// unpublishedProbeTimeout bounds one HEAD request.
	unpublishedProbeTimeout = 30 * time.Second
)

// unpublishedDistfile is the evidence behind an ErrUpstreamUnpublished
// verdict.
type unpublishedDistfile struct {
	// Name and URI are the candidate's distfile and the URL that answered 404.
	Name, URI string
	// PublishedURI is the same-shaped URL a published version fetched, and
	// PublishedVersion that version.
	PublishedURI, PublishedVersion string
}

// publishedFetchable is one SRC_URI member of a published ebuild whose file
// the published Manifest lists, so the URL is known to have served it.
type publishedFetchable struct {
	URI, Version string
}

// urlShape returns uri with every run of ASCII digits replaced by one '#'.
// Two URLs of one shape differ only in their numbers, which is what one
// SRC_URI template yields for two versions: v1.61.1/goose-x86_64-….tar.bz2
// and v1.62.0/goose-x86_64-….tar.bz2 share a shape, while a renamed asset or
// another host does not. PV substitution alone would miss a template built
// from a derived variable (antigravity's MY_PV turns 2.10.0.56… into
// 2.10.0-56…); the shape does not care how the number was spelled.
func urlShape(uri string) string {
	var b strings.Builder
	inDigits := false
	for i := 0; i < len(uri); i++ {
		if isDigitByte(uri[i]) {
			if !inDigits {
				b.WriteByte('#')
				inDigits = true
			}
			continue
		}
		inDigits = false
		b.WriteByte(uri[i])
	}
	return b.String()
}

// findUnpublishedDistfile decides whether a failed manifest step met a file
// upstream has not published yet. For each candidate distfile absent from the
// distdir (in SRC_URI order) whose URL has the shape of a URL a published
// version fetched, it probes every URL of the file; when all answer 404 and
// the published URL still answers 200, that file is the verdict.
//
// Anything else is no evidence and returns false, leaving the LLM fixer
// path open: a 404 with no published URL of its shape (a new or changed
// template), a published URL that now fails too (the host moved, the template
// is what broke), any other status, a transport error, or the probe budget
// spent. A wrong "no" costs a fixer run; a wrong "yes" would only delay a bump
// by one check, since the next run probes again.
func findUnpublishedDistfile(ctx context.Context, candidate []prefetchItem, published []publishedFetchable,
	present func(name string) bool, probe func(ctx context.Context, uri string) (int, error)) (unpublishedDistfile, bool) {
	byShape := make(map[string]publishedFetchable, len(published))
	for _, p := range published {
		if _, ok := byShape[urlShape(p.URI)]; !ok {
			byShape[urlShape(p.URI)] = p
		}
	}
	probes := 0
	answers := func(uri string, want int) bool {
		if probes >= maxUnpublishedProbes || ctx.Err() != nil {
			return false
		}
		probes++
		status, err := probe(ctx, uri)
		return err == nil && status == want
	}
	for _, it := range candidate {
		if present(it.Name) {
			continue
		}
		var counterpart publishedFetchable
		found := false
		for _, uri := range it.URIs {
			if p, ok := byShape[urlShape(uri)]; ok && p.URI != uri {
				counterpart, found = p, true
				break
			}
		}
		if !found {
			continue
		}
		missing := true
		for _, uri := range it.URIs {
			if !answers(uri, http.StatusNotFound) {
				missing = false
				break
			}
		}
		if !missing || !answers(counterpart.URI, http.StatusOK) {
			continue
		}
		return unpublishedDistfile{Name: it.Name, URI: it.URIs[0],
			PublishedURI: counterpart.URI, PublishedVersion: counterpart.Version}, true
	}
	return unpublishedDistfile{}, false
}

// publishedFetchables reads the SRC_URI members of every published ebuild of
// pkgName except version from the overlay's committed md5-cache, keeping the
// http(s) URLs whose file the published Manifest lists. A version whose entry
// is missing or unreadable contributes nothing.
func (s *sweeper) publishedFetchables(category, pkgName, version string) []publishedFetchable {
	pkgDir := filepath.Join(s.overlayPath, category, pkgName)
	listed := make(map[string]bool)
	for _, name := range distfiles.ParseManifestDistFilenames(filepath.Join(pkgDir, "Manifest")) {
		listed[name] = true
	}
	if len(listed) == 0 {
		return nil
	}
	entries, err := os.ReadDir(pkgDir)
	if err != nil {
		return nil
	}
	var out []publishedFetchable
	for _, e := range entries {
		v, ok := strings.CutPrefix(strings.TrimSuffix(e.Name(), ".ebuild"), pkgName+"-")
		if e.IsDir() || !ok || !strings.HasSuffix(e.Name(), ".ebuild") || v == version || strings.Contains(v, "9999") {
			continue
		}
		for _, it := range s.publishedItems(category, pkgName, v) {
			if !listed[it.Name] {
				continue
			}
			for _, uri := range it.URIs {
				out = append(out, publishedFetchable{URI: uri, Version: v})
			}
		}
	}
	return out
}

// publishedItems reads what the published ebuild of version fetches from the
// overlay's committed md5-cache; nil when its entry is missing or unreadable.
func (s *sweeper) publishedItems(category, pkgName, version string) []prefetchItem {
	f, err := os.Open(filepath.Join(s.overlayPath, "metadata", "md5-cache", category, pkgName+"-"+version)) //nolint:gosec // G304: an md5-cache entry of the overlay this run maintains
	if err != nil {
		return nil
	}
	defer func() { _ = f.Close() }() // read-only handle: a failed close cannot lose data
	fetchables, restrict, err := vendor.EntryFetchables(f)
	if err != nil {
		return nil
	}
	return prefetchPlan(fetchables, restrict)
}

// refuseFixOnMissingDistfile returns why a failed manifest step has to wait
// when it lacks a distfile no ebuild edit can bring: the file's host did not
// answer, this overlay's own server does not hand it out, or upstream has not
// published it yet. nil leaves the failure to the LLM fixer. Only a staged
// candidate is classified: its expanded SRC_URI is read with egencache, and its
// private distdir says which files the run could not fetch.
func (a *Applier) refuseFixOnMissingDistfile(ctx context.Context, sw *sweeper, cand candidatePaths,
	pkg, version, distdir string, firstErr error) error {
	if !cand.staged || sw.httpClient == nil || distdir == "" {
		return nil
	}
	category, pkgName, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil
	}
	entry, err := sw.stagedMetadataEntry(ctx, cand.repoRoot, category, pkgName, version)
	if err != nil {
		a.logger().Debug("missing distfile check: cannot read the candidate's fetchables", "package", pkg, "version", version, "error", err)
		return nil
	}
	fetchables, restrict, err := vendor.EntryFetchables(entry)
	_ = entry.Close() // read-only handle: a failed close cannot lose data
	if err != nil {
		a.logger().Debug("missing distfile check: cannot parse the candidate's fetchables", "package", pkg, "version", version, "error", err)
		return nil
	}
	items, present := prefetchPlan(fetchables, restrict), distfilePresent(distdir)

	// First, because it asks no server: the prefetch already knows.
	if err := a.refuseFixOnUnreachableUpstream(sw, pkg, version, items, present, firstErr); err != nil {
		return err
	}
	if err := a.refuseFixOnUnservedOwnDistfile(ctx, sw, pkg, version, items, present, firstErr); err != nil {
		return err
	}
	published := sw.publishedFetchables(category, pkgName, version)
	return a.refuseFixOnUnpublishedUpstream(ctx, sw, pkg, version, items, published, present, firstErr)
}

// distfilePresent returns a predicate that reports whether distdir holds a
// distfile of that name.
func distfilePresent(distdir string) func(name string) bool {
	return func(name string) bool {
		_, err := os.Lstat(filepath.Join(distdir, name)) //nolint:gosec // G703: prefetchPlan keeps bare file names only
		return err == nil
	}
}

// refuseFixOnUnpublishedUpstream returns an error wrapping both
// ErrManifestEnvironment and ErrUpstreamUnpublished when the failed manifest
// step met a file upstream has not published yet (see
// findUnpublishedDistfile), and nil otherwise. When the record's GitHub
// release carries the file, ErrPublishedElsewhere replaces
// ErrUpstreamUnpublished (see publishedElsewhereError).
func (a *Applier) refuseFixOnUnpublishedUpstream(ctx context.Context, sw *sweeper, pkg, version string,
	items []prefetchItem, published []publishedFetchable, present func(name string) bool, firstErr error) error {
	probe := func(ctx context.Context, uri string) (int, error) {
		// The prefetch of this apply already got a 404 from uri: that answer
		// is seconds old and definite, so the server is not asked again.
		if sw.notFound.has(uri) {
			return http.StatusNotFound, nil
		}
		pctx, cancel := context.WithTimeout(ctx, unpublishedProbeTimeout)
		defer cancel()
		return sw.headStatus(pctx, uri)
	}
	found, ok := findUnpublishedDistfile(ctx, items, published, present, probe)
	if !ok {
		return nil
	}

	if elsewhere := a.publishedElsewhereError(ctx, sw, pkg, version, found, firstErr); elsewhere != nil {
		return elsewhere
	}
	err := fmt.Errorf("%s-%s: upstream has not published %s yet: %s answers HTTP 404, while %s of the published %s still answers; retry later, or edit SRC_URI by hand if upstream renamed the file "+
		"(%w; %w; the LLM fixer was not invoked: no ebuild edit creates a file upstream has not published): %w",
		pkg, version, found.Name, found.URI, found.PublishedURI, found.PublishedVersion,
		ErrUpstreamUnpublished, ErrManifestEnvironment, firstErr)
	a.logger().Warn("manifest failed on a distfile upstream has not published yet; the LLM fixer was not invoked",
		"package", pkg, "version", version, "distfile", found.Name, "uri", found.URI,
		"published_uri", found.PublishedURI, "published_version", found.PublishedVersion)
	a.reporter.Log("warn", err.Error())
	return err
}
