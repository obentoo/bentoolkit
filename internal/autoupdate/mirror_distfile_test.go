package autoupdate

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

const (
	mirrorFile = "govulncheck-1.9.0.tar.gz"
	mirrorURI  = "https://distfiles.obentoo.org/" + mirrorFile
)

// mirrorFixture is s090ApplyFixture for a mirror_distfile record: the ebuild
// lists one archive, upstream and on this overlay's host, and the host serves
// served, or answers 404 while it is empty and nothing was uploaded. No
// distfiles directory holds the archive, so it has to be downloaded.
func mirrorFixture(t *testing.T, upload []string, served string) *s090Apply {
	t.Helper()
	e := s090ApplyFixture(t, upload, false)
	e.exec.vendorFile = mirrorFile
	e.exec.md5 = "DESCRIPTION=Reports known vulnerabilities\nEAPI=8\nSLOT=0\nSRC_URI=" +
		e.srcURI + " -> " + mirrorFile + " " + mirrorURI + "\n"
	for _, dir := range []string{e.cache, e.host, e.distdir} {
		if err := os.Remove(filepath.Join(dir, mirrorFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	if served != "" {
		e.uploaded = []byte(served)
	}
	answer := func() s090Resp {
		e.mu.Lock()
		defer e.mu.Unlock()
		if e.uploaded == nil {
			return s090Resp{status: http.StatusNotFound}
		}
		return s090Resp{status: http.StatusOK, body: string(e.uploaded)}
	}
	e.tr.setFunc(http.MethodHead, mirrorURI, answer)
	e.tr.setFunc(http.MethodGet, mirrorURI, answer)
	cfg := e.applier.configs[s090Pkg]
	cfg.MirrorDistfile = true
	e.applier.configs = map[string]registry.PackageConfig{s090Pkg: cfg}
	return e
}

// digested is what pkgdev last read as the archive.
func (e *s090Apply) digested(t *testing.T) string {
	t.Helper()
	if len(e.exec.pkgdev) == 0 {
		t.Fatal("pkgdev never ran")
	}
	return string(e.exec.pkgdev[len(e.exec.pkgdev)-1].vendor)
}

// The whole path: the check keeps the archive it read and uploads nothing, the
// apply uploads those bytes, and only then publishes. The public address is
// never asked before the upload, or the CDN would keep its 404 for a year.
func TestMirrorIsUploadedBeforeTheBumpIsPublished(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	res := e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)
	if len(e.uploads) != 0 {
		t.Fatalf("a check uploaded: %q", e.uploads)
	}
	if !strings.Contains(strings.Join(res.Notes, "\n"), MirrorPendingNote) {
		t.Errorf("the check does not say the copy is pending: %q", res.Notes)
	}
	for _, r := range e.tr.rawRequests() {
		if r.url == mirrorURI {
			t.Errorf("%s %s was asked before the upload", r.method, r.url)
		}
	}
	if rec := e.s090Record(t); rec.VendorUnpublished != mirrorFile || rec.VendorURI != mirrorURI || !rec.VendorMirror {
		t.Fatalf("the record names %q at %q, mirror %v", rec.VendorUnpublished, rec.VendorURI, rec.VendorMirror)
	}

	result, err := e.applier.Apply(t.Context(), s090Pkg)
	if err != nil || result == nil || !result.Success || !e.published() {
		t.Fatalf("Apply = (%+v, %v), want the bump published", result, err)
	}
	if len(e.uploads) != 1 || string(e.uploaded) != s090SourceBytes {
		t.Errorf("uploads %q of %q, want one of the archive the gates read", e.uploads, e.uploaded)
	}
}

// mesa_clc after mesa: the copy is already there. It is what gets digested,
// whatever upstream serves today, and nothing is uploaded.
func TestMirrorAlreadyServedIsWhatTheManifestDigests(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "SOURCE as mirrored")
	// The host's own distfiles hold the other variant, as this host's did.
	s090Write(t, filepath.Join(e.cache, mirrorFile), s090SourceBytes)

	result, err := e.applier.Apply(t.Context(), s090Pkg)
	if err != nil || result == nil || !result.Success || !e.published() {
		t.Fatalf("Apply = (%+v, %v), want the bump published", result, err)
	}
	if got := e.digested(t); got != "SOURCE as mirrored" {
		t.Errorf("the Manifest digests %q, not the mirrored copy", got)
	}
	if len(e.uploads) != 0 {
		t.Errorf("uploads %q, want none", e.uploads)
	}
	if data, _ := os.ReadFile(filepath.Join(e.cache, mirrorFile)); string(data) != s090SourceBytes {
		t.Errorf("the shared cache now holds %q", data)
	}
}

// Another file took the name between the check and the apply: a published
// Manifest may describe it, so it stays and the bump is not published.
func TestMirrorNeverOverwritesAnotherFile(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)
	e.mu.Lock()
	e.uploaded = []byte("SOURCE of someone else")
	e.mu.Unlock()

	_, err := e.applier.Apply(t.Context(), s090Pkg)
	if !errors.Is(err, ErrMirrorConflict) || e.published() {
		t.Fatalf("Apply error = %v, published %v; want ErrMirrorConflict and nothing published", err, e.published())
	}
	if len(e.uploads) != 0 || string(e.uploaded) != "SOURCE of someone else" {
		t.Errorf("the served file was replaced: uploads %q, now %q", e.uploads, e.uploaded)
	}
}

// A mirror that gives no answer may hold a file: nothing is uploaded over it.
func TestMirrorThatDoesNotAnswerStopsTheUpload(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	e.tr.set(http.MethodHead, mirrorURI, s090Resp{status: http.StatusForbidden})
	e.tr.set(http.MethodGet, mirrorURI, s090Resp{status: http.StatusForbidden})

	_, err := e.applier.Apply(t.Context(), s090Pkg)
	if !errors.Is(err, ErrVendorUpload) || e.published() || len(e.uploads) != 0 {
		t.Fatalf("Apply error = %v, published %v, uploads %q; want a refused upload", err, e.published(), e.uploads)
	}
}

// Upstream is down and nobody uploaded the copy: the step ends without asking
// our address, which pkgdev would have tried next.
func TestMirrorWithoutUpstreamDoesNotAskForTheCopy(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	e.tr.set(http.MethodGet, e.srcURI, s090Resp{status: http.StatusNotFound})
	e.tr.set(http.MethodHead, e.srcURI, s090Resp{status: http.StatusNotFound})

	if _, err := e.applier.Apply(t.Context(), s090Pkg); err == nil || !strings.Contains(err.Error(), "upstream did not serve "+mirrorFile) {
		t.Fatalf("Apply error = %v", err)
	}
	if len(e.exec.pkgdev) != 0 {
		t.Error("pkgdev ran and would have fetched the copy nobody uploaded")
	}
	for _, r := range e.tr.rawRequests() {
		if r.url == mirrorURI {
			t.Errorf("%s %s was asked before any upload", r.method, r.url)
		}
	}
}

// Without the field a second address stays a plain fallback: no upload is
// owed, as for libcamera and upower.
func TestWithoutMirrorDistfileNothingIsUploaded(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	e.applier.configs = map[string]registry.PackageConfig{}

	result, err := e.applier.Apply(t.Context(), s090Pkg)
	if err != nil || result == nil || !result.Success || !e.published() {
		t.Fatalf("Apply = (%+v, %v), want the bump published", result, err)
	}
	if len(e.uploads) != 0 {
		t.Errorf("uploads %q, want none", e.uploads)
	}
}

// The record asks for a copy and the ebuild has no address for it: the bump
// goes out as it would without the field, and a WARN says so.
func TestMirrorWithoutAnAddressInTheEbuildWarns(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	e.exec.md5 = strings.Replace(e.exec.md5, " "+mirrorURI, "", 1)

	result, err := e.applier.Apply(t.Context(), s090Pkg)
	if err != nil || result == nil || !result.Success {
		t.Fatalf("Apply = (%+v, %v), want the bump published", result, err)
	}
	if len(e.uploads) != 0 || !e.sink.warned(s090Pkg, "mirror_distfile", "found=0") {
		t.Errorf("uploads %q; records %+v", e.uploads, e.sink.recs)
	}
}

// Removing mesa's old ebuild frees its copy only once mesa_clc, which shares
// the archive, is gone too.
func TestSweepNamesTheMirrorCopiesNobodyUses(t *testing.T) {
	const uri = "https://distfiles.obentoo.org/govulncheck-1.8.0.tar.gz"
	for _, shared := range []bool{false, true} {
		f := s090Fixture(t, "1.9.0", "go-module", s090VendorOK)
		s090Write(t, filepath.Join(f.overlay, "metadata", "md5-cache", s090Pkg+"-1.8.0"),
			"EAPI=8\nSLOT=0\nSRC_URI=https://gitlab.example.org/a.tar.gz -> govulncheck-1.8.0.tar.gz "+uri+"\n")
		if shared {
			s090Write(t, filepath.Join(f.overlay, "dev-go", "other", "Manifest"), "DIST govulncheck-1.8.0.tar.gz 1 SHA512 aa\n")
		}
		s := f.sweeper()
		s.configs = map[string]registry.PackageConfig{s090Pkg: {MirrorDistfile: true}}

		s.reportUnusedMirrors(s090Pkg, s.mirroredBy(s090Pkg, []string{"1.8.0"}))

		if named := f.sink.logged(uri); named == shared {
			t.Errorf("shared=%v: named=%v", shared, named)
		}
	}
}

func (s *s090Sink) logged(part string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.ContainsFunc(s.recs, func(r s090Record) bool { return strings.Contains(r.text, part) })
}
