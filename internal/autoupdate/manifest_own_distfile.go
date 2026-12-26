package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/vendor"
	"github.com/obentoo/bentoolkit/internal/common/config"
)

// ErrOwnDistfileUnserved reports a distfile that only this overlay publishes (a
// node_modules archive, a vendor tarball the vendor step cannot build) and that
// its server does not hand out. It is the environment's failure, so the bump is
// WAIT and the LLM manifest fixer is not invoked: no ebuild edit creates the
// file. Nor does waiting, which is what the upstream verdict beside it
// (ErrUpstreamUnpublished) asks for, so the error says what does.
var ErrOwnDistfileUnserved = errors.New("this overlay's own distfile is not served")

// ownDistfile reports whether it can come only from this overlay's own server.
// A file upstream serves as well is upstream's, and our copy a fallback.
func (s *sweeper) ownDistfile(it prefetchItem) bool {
	hosts := config.VendorConfig{Hosts: s.vendorHosts}.EffectiveHosts()
	return !slices.ContainsFunc(it.URIs, func(uri string) bool { return !vendor.HostAllowed(uri, hosts) })
}

// requireOwnDistfiles refuses a candidate whose own distfiles are not uploaded
// yet, before the manifest step asks for any. The step could only fail, after
// downloading everything else, and its request would be the one the CDN
// remembers: a 404 stays in its cache for a year, so the file's users would
// still get it after the upload (see cacheBypassURI). Only a definite 404
// counts; a server that gives no answer is left to the step itself.
func (s *sweeper) requireOwnDistfiles(ctx context.Context, distdir string, items []prefetchItem) error {
	present := distfilePresent(distdir)
	var missing []string
	for _, it := range items {
		if present(it.Name) || !s.ownDistfile(it) {
			continue
		}
		if uri := it.URIs[0]; s.originStatus(ctx, uri) == http.StatusNotFound {
			missing = append(missing, uri)
		}
	}
	if len(missing) == 0 {
		return nil
	}
	return notUploadedError(missing...)
}

// notUploadedError asks for the upload of the files at uris.
func notUploadedError(uris ...string) error {
	them := "it"
	if len(uris) > 1 {
		them = "them"
	}
	return fmt.Errorf("%w: HTTP 404 from %s; generate and upload %s, waiting does not bring %s",
		ErrOwnDistfileUnserved, strings.Join(uris, " and from "), them, them)
}

// originStatus is what the server behind the CDN answers for uri, 0 when it
// gives no answer.
func (s *sweeper) originStatus(ctx context.Context, uri string) int {
	pctx, cancel := context.WithTimeout(ctx, unpublishedProbeTimeout)
	defer cancel()
	status, err := s.headStatus(pctx, cacheBypassURI(uri))
	if err != nil {
		s.log.Debug("own distfile: the server gave no answer", "uri", uri, "error", err)
		return 0
	}
	return status
}

// refuseFixOnUnservedOwnDistfile returns why a failed manifest step has to wait
// when the public address of this overlay's own distfile answered 404 although
// requireOwnDistfiles let the step run: the server holds the file and the CDN
// before it repeats an answer from before the upload, or the server answers
// only now. nil when neither explains the failure.
func (a *Applier) refuseFixOnUnservedOwnDistfile(ctx context.Context, sw *sweeper, pkg, version string,
	items []prefetchItem, present func(name string) bool, firstErr error) error {
	for _, it := range items {
		uri := it.URIs[0]
		if present(it.Name) || !sw.ownDistfile(it) || !sw.notFound.has(uri) {
			continue
		}
		var cause error
		switch sw.originStatus(ctx, uri) {
		case http.StatusOK:
			cause = fmt.Errorf("%w: the server holds %s, but the CDN before it answers HTTP 404 from its cache; purge that address from the CDN, waiting does not bring the file",
				ErrOwnDistfileUnserved, uri)
		case http.StatusNotFound:
			cause = notUploadedError(uri)
		default:
			continue
		}
		err := fmt.Errorf("%s-%s: %w (%w; the LLM fixer was not invoked: no ebuild edit serves the file): %w",
			pkg, version, cause, ErrManifestEnvironment, firstErr)
		a.logger().Warn("manifest failed on a distfile this overlay publishes; the LLM fixer was not invoked",
			"package", pkg, "version", version, "distfile", it.Name, "uri", uri, "error", cause)
		a.reporter.Log("warn", err.Error())
		return err
	}
	return nil
}
