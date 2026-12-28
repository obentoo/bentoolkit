package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"path/filepath"
	"slices"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/vendor"
	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/distfiles"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
)

// ErrMirrorConflict marks a mirror_distfile bump whose archive differs from the
// file this overlay's host already serves under the same name. That file is
// never overwritten: a published Manifest may describe it.
var ErrMirrorConflict = errors.New("the mirror already serves another file under this name")

// mirrorPlan is what a mirror_distfile record asks of one staged candidate. The
// zero value asks nothing.
//
// gitlab.freedesktop.org keeps one archive per commit and at times serves it
// with other bytes than the ones the Manifest digested, so mesa stopped
// fetching for users (2026-12-27). Our copy is the second address they fall
// back to, and it is only a fallback while it holds the digested bytes.
type mirrorPlan struct {
	name, uri string // the distfile, and its address on this overlay's host
	pending   bool   // the host does not serve it yet
}

// prefetchWithMirror is prefetchStagedDistfiles for a candidate that may have a
// mirrored archive, whose plan it returns.
func (s *sweeper) prefetchWithMirror(ctx context.Context, pkg, version, distdir string, items []prefetchItem) (mirrorPlan, error) {
	plan, err := s.prepareMirror(ctx, pkg, version, distdir, items)
	if err != nil {
		return mirrorPlan{}, err
	}
	s.prefetchStagedDistfiles(ctx, pkg, version, distdir, plan.hideFrom(items))
	s.rebuildMirrored(ctx, pkg, version, distdir, plan, items)
	return plan, plan.requireFetched(distdir)
}

// prepareMirror decides where the candidate's mirrored archive comes from. A
// copy the host already serves replaces whatever distdir was seeded with, so
// the Manifest digests exactly what users will be given and a second package
// built from the same archive (mesa_clc) agrees with the first. Otherwise the
// archive comes from upstream and the plan is pending.
func (s *sweeper) prepareMirror(ctx context.Context, pkg, version, distdir string, items []prefetchItem) (mirrorPlan, error) {
	if !s.configs[pkg].MirrorDistfile || s.httpClient == nil {
		return mirrorPlan{}, nil
	}
	plan, found := s.findMirrored(items)
	if found != 1 {
		s.log.Warn("mirror: nothing is copied; mirror_distfile needs exactly one distfile listed both upstream and on this overlay's host",
			"package", pkg, "version", version, "found", found)
		return mirrorPlan{}, nil
	}
	if s.originStatus(ctx, plan.uri) != http.StatusOK {
		// Not served, or no answer. The apply asks again before it uploads.
		plan.pending = true
		return plan, nil
	}

	// Written beside the seeded entry and renamed over it, so a link into the
	// shared distfiles is replaced and never written through.
	n, err := s.prefetchFrom(ctx, distdir, plan.name, cacheBypassURI(plan.uri), s.manifestLimits.withDefaults().StallTimeout/2)
	if err != nil {
		return mirrorPlan{}, fmt.Errorf("mirror: downloading the served copy: %w", err)
	}
	s.log.Info("mirror: using the copy already served", "package", pkg, "version", version, "uri", plan.uri, "bytes", n)
	return plan, nil
}

// findMirrored returns the distfile listed both upstream and on this overlay's
// host, and how many there are.
func (s *sweeper) findMirrored(items []prefetchItem) (plan mirrorPlan, found int) {
	hosts := config.VendorConfig{Hosts: s.vendorHosts}.EffectiveHosts()
	for _, it := range items {
		i := slices.IndexFunc(it.URIs, func(uri string) bool { return vendor.HostAllowed(uri, hosts) })
		if i < 0 || s.ownDistfile(it) {
			continue
		}
		plan = mirrorPlan{name: it.Name, uri: it.URIs[i]}
		found++
	}
	return plan, found
}

// hideFrom returns items without the address of a copy nobody uploaded yet. A
// download that fell back to it would leave a 404 in the CDN's cache for a year
// (see cacheBypassURI), and the upload that follows would not be seen.
func (p mirrorPlan) hideFrom(items []prefetchItem) []prefetchItem {
	if !p.pending {
		return items
	}
	out := slices.Clone(items)
	for i, it := range out {
		if it.Name == p.name {
			out[i].URIs = slices.DeleteFunc(slices.Clone(it.URIs), func(uri string) bool { return uri == p.uri })
		}
	}
	return out
}

// requireFetched fails when upstream did not give the archive to copy. pkgdev
// is not left to try: it would ask our address next.
func (p mirrorPlan) requireFetched(distdir string) error {
	if !p.pending || distfilePresent(distdir)(p.name) {
		return nil
	}
	return fmt.Errorf("mirror: upstream did not serve %s, and it is not on %s yet", p.name, p.uri)
}

// reportMirror hands a pending copy to the apply, with the digest pkgdev just
// wrote into the Manifest.
func (s *sweeper) reportMirror(p mirrorPlan, distdir string) error {
	if !p.pending || s.vendorSink == nil {
		return nil
	}
	path := filepath.Join(distdir, p.name)
	sum, err := fileSHA512(path)
	if err != nil {
		return fmt.Errorf("mirror: %w", err)
	}
	*s.vendorSink = VendorOutcome{Generated: true, Mirror: true, Tarball: path, File: p.name, URI: p.uri, SHA512: sum}
	return nil
}

// mirrorServed reports whether the host already serves out's bytes, which is
// what the second of two packages sharing an archive finds. Only a definite 404
// answers no: another file under the name, or no answer, is an error, because
// an upload would replace what a published Manifest may describe.
func (a *Applier) mirrorServed(ctx context.Context, pkg, version string, out VendorOutcome) (bool, error) {
	if a.httpClient == nil {
		return false, vendorUploadError(pkg, version, out.URI, "the mirror was not asked before the upload", errors.New("no HTTP client configured"))
	}
	served, err := a.servedSHA512(ctx, cacheBypassURI(out.URI))
	switch {
	case errors.Is(err, errServedNotFound):
		return false, nil
	case err != nil:
		return false, vendorUploadError(pkg, version, out.URI, "the mirror gave no answer before the upload", err)
	case served != out.SHA512:
		return false, vendorUploadError(pkg, version, out.URI, "nothing was uploaded",
			fmt.Errorf("%w: sha512 %s served, %s validated; run --check --llm --force %s again, which validates the served file",
				ErrMirrorConflict, served, out.SHA512, pkg))
	}
	a.logger().Info("mirror: the archive is already served", "package", pkg, "version", version, "uri", out.URI)
	return true, a.verifyServedVendor(ctx, pkg, version, out)
}

// mirroredBy maps each archive the given published versions of a
// mirror_distfile package have on this overlay's host to its address there.
func (s *sweeper) mirroredBy(pkg string, versions []string) map[string]string {
	category, pkgName, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok || !s.configs[pkg].MirrorDistfile {
		return nil
	}
	copies := make(map[string]string)
	for _, version := range versions {
		if plan, found := s.findMirrored(s.publishedItems(category, pkgName, version)); found == 1 {
			copies[plan.name] = plan.uri
		}
	}
	return copies
}

// reportUnusedMirrors names the copies no Manifest of the overlay lists any
// more. It only says so: deleting one is the operator's, once every host has
// synced past the ebuilds that used it.
func (s *sweeper) reportUnusedMirrors(pkg string, copies map[string]string) {
	if len(copies) == 0 {
		return
	}
	manifests, err := filepath.Glob(filepath.Join(s.overlayPath, "*", "*", "Manifest"))
	if err != nil {
		s.log.Warn("mirror: cannot tell which copies are still used", "package", pkg, "error", err)
		return
	}
	for _, path := range manifests {
		for _, name := range distfiles.ParseManifestDistFilenames(path) {
			delete(copies, name)
		}
	}
	for _, uri := range slices.Sorted(maps.Values(copies)) {
		s.log.Info("mirror: a copy is no longer used by any ebuild", "package", pkg, "uri", uri)
		s.reporter.Log("info", fmt.Sprintf(i18n.T("%s: no ebuild uses the mirror copy %s any more; delete it by hand when no host needs it"), pkg, uri))
	}
}
