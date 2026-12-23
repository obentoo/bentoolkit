package autoupdate

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// dialTimeout is what the client reported for gitlab.kitware.com on
// 2026-12-23.
func dialTimeout() error {
	return &net.OpError{Op: "dial", Net: "tcp", Addr: &net.TCPAddr{IP: net.IPv4(66, 162, 65, 214), Port: 443}, Err: os.ErrDeadlineExceeded}
}

func TestNoServerAnswer(t *testing.T) {
	get := func(err error) error {
		return fmt.Errorf("GET https://example.org/x: %w", &url.Error{Op: "Get", URL: "https://example.org/x", Err: err})
	}
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"dial timeout", get(dialTimeout()), true},
		{"connection refused", get(&net.OpError{Op: "dial", Net: "tcp", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}), true},
		{"reset while reading the body", fmt.Errorf("GET x: %w", &net.OpError{Op: "read", Net: "tcp", Err: syscall.ECONNRESET}), true},
		{"body cut short", fmt.Errorf("GET x: %w", io.ErrUnexpectedEOF), true},
		{"no byte for the idle budget", fmt.Errorf("%w: %w", errPrefetchIdle, get(context.Canceled)), true},
		{"resolver out of reach", get(&net.OpError{Op: "dial", Err: &net.DNSError{Err: "server misbehaving", Name: "example.org", IsTemporary: true}}), true},

		// Definite answers, or this machine's own trouble: the fixer path stays.
		{"the name does not exist", get(&net.OpError{Op: "dial", Err: &net.DNSError{Err: "no such host", Name: "example.org", IsNotFound: true}}), false},
		{"an HTTP status", &httpStatusError{uri: "https://example.org/x", status: http.StatusForbidden}, false},
		{"a certificate for another host", get(x509.HostnameError{Certificate: &x509.Certificate{}, Host: "example.org"}), false},
		{"the disk is full", fmt.Errorf("GET x: %w", &fs.PathError{Op: "write", Path: "/tmp/x", Err: syscall.ENOSPC}), false},
		{"nothing", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := noServerAnswer(tc.err); got != tc.want {
				t.Errorf("noServerAnswer(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// sci-libs/vtk 9.7.3 on 2026-12-23: gitlab.kitware.com accepted no connection
// for six minutes, the manifest step failed on two patches it serves, and the
// LLM fixer was sent to rewrite SRC_URI. The bump waits instead, and says
// which host did not answer.
func TestAnUnreachableHostWaitsWithoutTheFixer(t *testing.T) {
	const (
		uri      = "https://gitlab.kitware.com/vtk/vtk/-/commit/2395603fdddc40c29efc64c632ae98225ca2a58e.patch"
		fallback = "https://distfiles.obentoo.org/govulncheck-1.9.0.tar.gz"
	)
	cases := []struct {
		name string
		uris string
		get  map[string]s090Resp
	}{
		{"the only URI", uri, map[string]s090Resp{uri: {err: dialTimeout()}}},
		{"and the overlay's own copy answers 404", uri + " -> govulncheck-1.9.0.tar.gz " + fallback,
			map[string]s090Resp{uri: {err: dialTimeout()}, fallback: {status: http.StatusNotFound}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := unpublishedFixture(t, tc.uris, "https://example.org/govulncheck-1.8.0.tar.gz")
			for u, r := range tc.get {
				f.tr.set(http.MethodGet, u, r)
				f.tr.set(http.MethodHead, u, r)
			}
			fx := &fakeFixer{summary: "should not run"}
			a := f.applier(t, fx)

			distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
			t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
			if err == nil {
				t.Fatal("runManifestWithFix succeeded although pkgdev failed")
			}
			if fx.called != 0 {
				t.Errorf("the LLM fixer ran %d time(s) because a server was down", fx.called)
			}
			if !errors.Is(err, ErrUpstreamUnreachable) || !errors.Is(err, ErrManifestEnvironment) || !errors.Is(err, ErrManifestFailed) {
				t.Errorf("error %v does not carry ErrUpstreamUnreachable, ErrManifestEnvironment and ErrManifestFailed", err)
			}
			for _, want := range []string{"govulncheck-1.9.0.tar.gz", uri, "i/o timeout"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not say %q", err, want)
				}
			}
			if !f.sink.warned(s090Pkg, "1.9.0", uri) {
				t.Errorf("no WARN naming %s, 1.9.0 and %s", s090Pkg, uri)
			}
			gates := hostDeclinedGates(validate.DepthConfigure, "the manifest step failed: "+err.Error())
			facts := validate.ReportGateFacts(gates, validate.DepthConfigure.String())
			if state := report.StateOf(report.Classify(false, facts), facts); state != report.Wait {
				t.Errorf("the verdict is %s, want %s", state, report.Wait)
			}
		})
	}
}

// What an ebuild edit can still repair keeps reaching the fixer: upstream's
// own URI answered 404 and only the fallback's host is down, or the file whose
// host was down did arrive and something else failed.
func TestAReachableFailureStillReachesTheFixer(t *testing.T) {
	const (
		uri      = "https://example.org/govulncheck-1.9.0.tar.gz"
		fallback = "https://distfiles.obentoo.org/govulncheck-1.9.0.tar.gz"
	)
	t.Run("upstream answers 404 and the fallback is down", func(t *testing.T) {
		f := unpublishedFixture(t, uri+" -> govulncheck-1.9.0.tar.gz "+fallback, "https://example.org/other-1.8.0.zip")
		f.tr.set(http.MethodGet, uri, s090Resp{status: http.StatusNotFound})
		f.tr.set(http.MethodGet, fallback, s090Resp{err: dialTimeout()})
		fx := &fakeFixer{summary: "followed the renamed asset"}
		distdir, err := f.applier(t, fx).runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
		t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
		if fx.called != 1 || errors.Is(err, ErrUpstreamUnreachable) {
			t.Errorf("the LLM fixer ran %d time(s), want 1 (err %v)", fx.called, err)
		}
	})
	t.Run("pkgdev fetched the file and failed on something else", func(t *testing.T) {
		f := unpublishedFixture(t, uri, "https://example.org/other-1.8.0.zip")
		f.tr.set(http.MethodGet, uri, s090Resp{err: dialTimeout()})
		fx := &fakeFixer{summary: "fixed something else"}
		a := f.applier(t, fx)
		a.execCommand = arrivingDistfile(a.execCommand, "govulncheck-1.9.0.tar.gz")
		distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
		t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
		if fx.called != 1 || errors.Is(err, ErrUpstreamUnreachable) {
			t.Errorf("the LLM fixer ran %d time(s), want 1 (err %v)", fx.called, err)
		}
	})
}

// arrivingDistfile makes pkgdev leave name in the distdir it is given, as a
// fetch that succeeded on its second try would.
func arrivingDistfile(inner func(context.Context, string, ...string) *exec.Cmd, name string) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, prog string, args ...string) *exec.Cmd {
		for i, a := range args {
			if prog == "pkgdev" && a == "--distdir" && i+1 < len(args) {
				_ = os.WriteFile(filepath.Join(args[i+1], name), []byte("bytes"), 0o600)
			}
		}
		return inner(ctx, prog, args...)
	}
}
