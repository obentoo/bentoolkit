package autoupdate

import (
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"slices"
)

// noServerAnswer reports whether err says a download got no answer from the
// server, as opposed to an HTTP status, a name that does not exist, a refused
// certificate or a local write failure. It is isUpstreamUnreachable for the
// plain download client, which reports the network error itself instead of
// retrying it. Only what is recognised counts: an unknown failure keeps the
// LLM fixer's path open, because a wrong "no" costs one fixer run and a wrong
// "yes" hides a broken SRC_URI.
func noServerAnswer(err error) bool {
	if errors.Is(err, errPrefetchIdle) || errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	if dns := (*net.DNSError)(nil); errors.As(err, &dns) {
		return !dns.IsNotFound
	}
	if op := (*net.OpError)(nil); errors.As(err, &op) {
		return slices.Contains([]string{"dial", "read", "write"}, op.Op)
	}
	// A TLS handshake or response header that never came.
	ue := (*url.Error)(nil)
	return errors.As(err, &ue) && (ue.Timeout() || errors.Is(ue.Err, io.EOF))
}

// refuseFixOnUnreachableUpstream returns an error wrapping both
// ErrManifestEnvironment and ErrUpstreamUnreachable when a distfile of items
// is missing from the failed run because the host of its first URI gave no
// answer, and nil otherwise. On 2026-12-23 gitlab.kitware.com was down and the
// fixer rewrote SRC_URI of sci-libs/vtk over it.
//
// The first URI decides because it is upstream's own: a 404 from a fallback
// (the overlay's distfiles host, before the file is uploaded there) says
// nothing about the ebuild, while a 404 from upstream with only the fallback
// down is the renamed asset the fixer can follow.
func (a *Applier) refuseFixOnUnreachableUpstream(sw *sweeper, pkg, version string, items []prefetchItem,
	present func(name string) bool, firstErr error) error {
	for _, it := range items {
		if present(it.Name) {
			continue
		}
		why, ok := sw.unreachable.why(it.URIs[0])
		if !ok {
			continue
		}
		err := fmt.Errorf("%s-%s: %s could not be downloaded, its host did not answer: %w; retry later "+
			"(%w; %w; the LLM fixer was not invoked: no ebuild edit brings a server back): %w",
			pkg, version, it.Name, why, ErrUpstreamUnreachable, ErrManifestEnvironment, firstErr)
		a.logger().Warn("manifest failed on a distfile whose host did not answer; the LLM fixer was not invoked",
			"package", pkg, "version", version, "distfile", it.Name, "uri", it.URIs[0], "error", why)
		a.reporter.Log("warn", err.Error())
		return err
	}
	return nil
}
