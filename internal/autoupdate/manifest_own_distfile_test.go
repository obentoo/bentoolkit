package autoupdate

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

const (
	ownOldURI = "https://distfiles.obentoo.org/govulncheck-node_modules-1.8.0.tar.gz"
	ownNewURI = "https://distfiles.obentoo.org/govulncheck-node_modules-1.9.0.tar.gz"
)

// runOwnDistfile runs the manifest step of f's candidate, with a fixer that must
// stay unused, and returns its error.
func runOwnDistfile(t *testing.T, f *s090Fix) error {
	t.Helper()
	fx := &fakeFixer{summary: "should not run"}
	a := f.applier(t, fx)
	distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if fx.called != 0 {
		t.Errorf("the LLM fixer ran %d time(s) over a file only this overlay can upload", fx.called)
	}
	return err
}

// wantOwnDistfileWait checks that err is the verdict on an own distfile, says
// every one of wants, and leaves the bump WAIT.
func wantOwnDistfileWait(t *testing.T, err error, wants ...string) {
	t.Helper()
	if !errors.Is(err, ErrOwnDistfileUnserved) || !errors.Is(err, ErrManifestEnvironment) || !errors.Is(err, ErrManifestFailed) {
		t.Fatalf("error %v does not carry ErrOwnDistfileUnserved, ErrManifestEnvironment and ErrManifestFailed", err)
	}
	for _, want := range wants {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "upstream") || strings.Contains(err.Error(), "retry later") {
		t.Errorf("error %q blames upstream or asks to wait for this overlay's own file", err)
	}
	gates := hostDeclinedGates(validate.DepthConfigure, "the manifest step failed: "+err.Error())
	facts := validate.ReportGateFacts(gates, validate.DepthConfigure.String())
	if state := report.StateOf(report.Classify(false, facts), facts); state != report.Wait {
		t.Errorf("the verdict is %s, want %s", state, report.Wait)
	}
}

// dev-util/basedpyright 1.40.3 (2026-12-25): the check downloaded everything
// else, failed on the node_modules archive only this overlay makes, and told the
// maintainer to wait for upstream. Its request also left a 404 in the CDN's
// cache, where the users of the file would have found it after the upload.
func TestOwnDistfileNotUploadedStopsTheStepFirst(t *testing.T) {
	f := unpublishedFixture(t, ownNewURI, ownOldURI)
	f.tr.set(http.MethodHead, ownOldURI, s090Resp{status: http.StatusOK})

	wantOwnDistfileWait(t, runOwnDistfile(t, f), "HTTP 404 from "+ownNewURI, "generate and upload it")

	if len(f.exec.pkgdev) != 0 {
		t.Errorf("pkgdev ran %d time(s) for a file that is not there", len(f.exec.pkgdev))
	}
	for _, r := range f.tr.rawRequests() {
		if r.url == ownNewURI {
			t.Errorf("%s %s: asked by its public address before the upload", r.method, r.url)
		}
	}
	if !f.sink.warned(s090Pkg, "1.9.0", ownNewURI) {
		t.Errorf("no WARN naming %s, 1.9.0 and %s; records: %+v", s090Pkg, ownNewURI, f.sink.recs)
	}
}

// The server holds the file, but an older request left a 404 in the CDN's cache:
// uploading again changes nothing, purging the address does.
func TestOwnDistfileBehindACachedNotFoundAsksForThePurge(t *testing.T) {
	f := unpublishedFixture(t, ownNewURI, ownOldURI)
	f.tr.set(http.MethodHead, ownNewURI, s090Resp{status: http.StatusOK})
	f.tr.set(http.MethodGet, ownNewURI, s090Resp{status: http.StatusNotFound})

	wantOwnDistfileWait(t, runOwnDistfile(t, f), "the server holds "+ownNewURI, "purge")
}

// A server that answers only once the step has failed is asked again, and the
// file it lacks is still this overlay's.
func TestOwnDistfileOfAServerThatAnswersLate(t *testing.T) {
	f := unpublishedFixture(t, ownNewURI, ownOldURI)
	asked := 0
	f.tr.setFunc(http.MethodHead, ownNewURI, func() s090Resp {
		if asked++; asked == 1 {
			return s090Resp{status: http.StatusForbidden}
		}
		return s090Resp{status: http.StatusNotFound}
	})

	wantOwnDistfileWait(t, runOwnDistfile(t, f), "HTTP 404 from "+ownNewURI, "generate and upload it")
	if len(f.exec.pkgdev) == 0 {
		t.Error("the step was refused over an answer that decides nothing")
	}
}

// media-libs/libcamera and three more fetch from upstream and keep our copy as a
// second address. A bump needs no upload to be right.
func TestAFileUpstreamServesTooIsNotOurs(t *testing.T) {
	const upstream = "https://gitlab.example.org/govulncheck/-/archive/v1.9.0/govulncheck-v1.9.0.tar.gz"
	f := unpublishedFixture(t, upstream+" -> govulncheck-1.9.0.tar.gz "+ownNewURI, "https://example.org/other-1.8.0.zip")
	f.exec.pkgdevFail = false
	f.tr.set(http.MethodGet, upstream, s090Resp{status: http.StatusOK, body: "SOURCE"})

	fx := &fakeFixer{summary: "should not run"}
	distdir, err := f.applier(t, fx).runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if err != nil {
		t.Fatalf("a file upstream serves was held back for our copy of it: %v", err)
	}
	if slices.ContainsFunc(f.tr.rawRequests(), func(r s090RawRequest) bool { return strings.HasPrefix(r.url, ownNewURI) }) {
		t.Errorf("our copy was asked for although upstream answered: %v", f.tr.rawRequests())
	}
}

// Every missing file is named at once, so one round of uploads is enough.
func TestEveryOwnDistfileNotUploadedIsNamed(t *testing.T) {
	const second = "https://distfiles.obentoo.org/govulncheck-1.9.0-extra.tar.xz"
	f := unpublishedFixture(t, second+" "+ownNewURI, ownOldURI)

	wantOwnDistfileWait(t, runOwnDistfile(t, f), second, ownNewURI, "generate and upload them")
}

// Only a 404 says that the file was never uploaded. A server that is down, or one
// that holds the file and fails to send it, says nothing about it: the step runs
// and gets the verdict any other file would.
func TestOnlyANotFoundMeansOurFileIsMissing(t *testing.T) {
	cases := []struct {
		name      string
		head, get s090Resp
	}{
		{"the server gives no answer", s090Resp{err: dialTimeout()}, s090Resp{err: dialTimeout()}},
		{"it holds the file and fails to send it", s090Resp{status: http.StatusOK}, s090Resp{status: http.StatusServiceUnavailable}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := unpublishedFixture(t, ownNewURI, ownOldURI)
			f.tr.set(http.MethodHead, ownNewURI, tc.head)
			f.tr.set(http.MethodGet, ownNewURI, tc.get)

			distdir, err := f.applier(t, &fakeFixer{}).runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
			t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
			if errors.Is(err, ErrOwnDistfileUnserved) {
				t.Errorf("the file was reported as not uploaded, or as hidden by the CDN: %v", err)
			}
			if len(f.exec.pkgdev) == 0 {
				t.Error("the step was refused over an answer that decides nothing")
			}
		})
	}
}
