package autoupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

const (
	// The commit of media-libs/mesa-27.0.0_pre20261222, whose archive URL
	// answered with the archive of branch main on 2026-12-22.
	mesaCommit  = "0db4b3b3d66574bfe6e977f440b9d7c4c84e541e"
	mesaArchive = "https://gitlab.freedesktop.org/mesa/mesa/-/archive/" + mesaCommit + "/mesa-" + mesaCommit + ".tar.gz"

	// A bzip2 tar holding upower-v1.91.6/README; the standard library has no
	// bzip2 writer.
	upowerBzip2 = "QlpoOTFBWSZTWQGCLBAAAJn/gMmQAAFAA/egJgowAGIA38AICCAAdBKKJ6TTCMJjU0wGnqBJUANAAAAA+tjolTqQET6SEUm5VAwJKmhhCIQ0B62oS0JiuQEcKCD8YxCQmwOTz4X6tU89T3RK8oFL/3/J2S4qQGIDHBAiGOOmGOiOgRA7F3JFOFCQAYIsEA=="
)

// tarOf returns a tar as `git archive` writes it: a pax global header with the
// commit, then root/ and one file in it.
func tarOf(t *testing.T, root string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, h := range []*tar.Header{
		{Typeflag: tar.TypeXGlobalHeader, Name: "pax_global_header", PAXRecords: map[string]string{"comment": mesaCommit}},
		{Typeflag: tar.TypeDir, Name: root + "/", Mode: 0o755},
		{Typeflag: tar.TypeReg, Name: root + "/README", Mode: 0o644},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func gzipOf(t *testing.T, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	if _, err := zw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func zipOf(t *testing.T, root string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	if _, err := zw.Create(root + "/README"); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// The cases gitlab.freedesktop.org produced on 2026-12-22 and 2026-12-23, and
// the ones the check must leave alone.
func TestDistfileProblem(t *testing.T) {
	bz2, err := base64.StdEncoding.DecodeString(upowerBzip2)
	if err != nil {
		t.Fatal(err)
	}
	const upower = "https://gitlab.freedesktop.org/upower/upower/-/archive/v1.91.6/upower-v1.91.6"
	const venusCommit = "ca19b6358d7cc491bc3e4de76f04c6700876a8fa"
	cases := []struct {
		name, file string
		uris       []string
		body       []byte
		want       []string // every part the verdict must say; none = no verdict
	}{
		{name: "the archive of another ref", file: "mesa-27.0.0_pre20261222.tar.gz", uris: []string{mesaArchive},
			body: gzipOf(t, tarOf(t, "mesa-main")), want: []string{"mesa-main/", mesaCommit, mesaArchive}},
		{name: "another compression of the same commit", file: "upower-1.91.6.tar.gz", uris: []string{upower + ".tar.gz"},
			body: bz2, want: []string{"bzip2", "gzip", upower + ".tar.gz"}},
		{name: "the archive cached for another file name", file: "x-1.0.tar.gz",
			uris: []string{"https://gitlab.example.org/g/x/-/archive/v1.0/x-v1.0.tar.gz"},
			body: gzipOf(t, tarOf(t, "x-v1.0-"+venusCommit)), want: []string{"x-v1.0-" + venusCommit + "/", "x-v1.0/"}},
		{name: "a zip of another ref", file: "x-1.0.zip", uris: []string{"https://gitlab.example.org/g/x/-/archive/v1.0/x-v1.0.zip"},
			body: zipOf(t, "x-v1.0.1"), want: []string{"x-v1.0.1/", "v1.0"}},
		{name: "a page instead of the file", file: "tool-1.0.tar.xz", uris: []string{"https://example.org/tool-1.0.tar.xz"},
			body: []byte("\n<!DOCTYPE html>\n<html><body>Sign in</body></html>"), want: []string{"an HTML page", "xz"}},
		{name: "a tar the client unpacked", file: "tool-1.0.tar.gz", uris: []string{"https://example.org/tool-1.0.tar.gz"},
			body: tarOf(t, "tool-1.0"), want: []string{"tar", "gzip"}},

		{name: "the right commit", file: "mesa.tar.gz", uris: []string{mesaArchive}, body: gzipOf(t, tarOf(t, "mesa-"+mesaCommit))},
		{name: "the right tag, bzip2", file: "upower-1.91.6.tar.bz2", uris: []string{upower + ".tar.bz2"}, body: bz2},
		{name: "a zip named as asked", file: "x-1.0.zip", uris: []string{"https://gitlab.example.org/g/x/-/archive/v1.0/x-v1.0.zip"}, body: zipOf(t, "x-v1.0")},
		{name: "a ref with a slash", file: "x.tar.gz", uris: []string{"https://gitlab.example.org/g/x/-/archive/release/1.0/x-release-1.0.tar.gz"},
			body: gzipOf(t, tarOf(t, "x-release-1.0"))},
		{name: "a file name of the ebuild's choice gets the commit appended", file: "x.tar.gz",
			uris: []string{"https://gitlab.example.org/g/x/-/archive/v1.0/anything.tar.gz"}, body: gzipOf(t, tarOf(t, "x-v1.0-"+venusCommit))},
		{name: "a renamed project redirects to its new name", file: "x.tar.gz",
			uris: []string{"https://gitlab.example.org/g/x/-/archive/v1.0/x-v1.0.tar.gz"}, body: gzipOf(t, tarOf(t, "newname-v1.0-"+venusCommit))},
		{name: "an archive of another forge", file: "tool-1.0.tar.gz", uris: []string{"https://github.com/o/tool/archive/v1.0.tar.gz"},
			body: gzipOf(t, tarOf(t, "tool-1.0"))},
		{name: "an extension with no rule", file: "tool-1.0.AppImage", uris: []string{"https://example.org/tool"}, body: []byte("PK\x03\x04")},
		{name: "bytes nothing recognises", file: "tool-1.0.tar.gz", uris: []string{"https://example.org/tool-1.0.tar.gz"}, body: []byte("?")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), tc.file)
			if err := os.WriteFile(path, tc.body, 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := distfileProblem(path, prefetchItem{Name: tc.file, URIs: tc.uris})
			if err != nil {
				t.Fatalf("distfileProblem: %v", err)
			}
			if len(tc.want) == 0 && got != "" {
				t.Errorf("a good file was refused: %s", got)
			}
			if len(tc.want) > 0 && got == "" {
				t.Error("the wrong file was accepted")
			}
			for _, part := range tc.want {
				if got != "" && !strings.Contains(got, part) {
					t.Errorf("the verdict %q does not say %q", got, part)
				}
			}
		})
	}
}

// A directory name inside a download is the sender's text. One that climbs out
// of the archive, or carries a terminal escape, marks the file as wrong and is
// never repeated in the message, which reaches the terminal and the log. Each
// name ends in the ref that was asked for, so only this rule can refuse it.
func TestDistfileProblemNeverRepeatsAHostileName(t *testing.T) {
	const uri = "https://gitlab.example.org/g/x/-/archive/v1.0/x-v1.0"
	for name, root := range map[string]string{
		"climbs out":        "..-v1.0",
		"hides a climb":     "a..b-v1.0",
		"terminal escape":   "\x1b[2Jx-v1.0",
		"line break":        "x\n-v1.0",
		"no directory name": "/x-v1.0",
	} {
		for ext, body := range map[string][]byte{".tar.gz": gzipOf(t, tarOf(t, root)), ".zip": zipOf(t, root)} {
			t.Run(name+ext, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "x-1.0"+ext)
				if err := os.WriteFile(path, body, 0o600); err != nil {
					t.Fatal(err)
				}
				got, err := distfileProblem(path, prefetchItem{Name: "x-1.0" + ext, URIs: []string{uri + ext}})
				if err != nil {
					t.Fatalf("distfileProblem: %v", err)
				}
				if !strings.Contains(got, "no plain top directory") {
					t.Errorf("the verdict %q does not say what is wrong with the archive", got)
				}
				if strings.ContainsAny(got, "\x1b\n") || strings.Contains(got, "..") {
					t.Errorf("the verdict repeats the hostile name: %q", got)
				}
			})
		}
	}
}

// identityFixture stages dev-go/govulncheck-1.9.0 with uri as its only
// distfile, served as body, and a pkgdev that digests whatever it finds.
func identityFixture(t *testing.T, uri string, body []byte) *s090Fix {
	t.Helper()
	f := unpublishedFixture(t, uri, "https://gitlab.freedesktop.org/mesa/mesa/-/archive/1.8.0/mesa-1.8.0.tar.gz")
	f.exec.pkgdevFail = false
	f.tr.set(http.MethodGet, uri, s090Resp{status: http.StatusOK, body: string(body)})
	return f
}

// media-libs/mesa and dev-util/mesa_clc 27.0.0_pre20261222: pkgdev digested
// the archive of branch main under the commit's name, the build then died in
// src_unpack, and the LLM fixer was sent to repair a correct ebuild. A wrong
// file waits for the next run and never reaches the fixer.
func TestAWrongArchiveWaitsWithoutTheFixer(t *testing.T) {
	f := identityFixture(t, mesaArchive, gzipOf(t, tarOf(t, "mesa-main")))
	fx := &fakeFixer{summary: "should not run"}
	a := f.applier(t, fx)

	distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if err == nil {
		t.Fatal("the archive of another ref was digested and accepted")
	}
	if !errors.Is(err, ErrDistfileIdentity) || !errors.Is(err, ErrManifestEnvironment) || !errors.Is(err, ErrManifestFailed) {
		t.Errorf("error %v does not carry ErrDistfileIdentity, ErrManifestEnvironment and ErrManifestFailed", err)
	}
	if fx.called != 0 {
		t.Errorf("the LLM fixer ran %d time(s) on a correct ebuild", fx.called)
	}
	if !strings.Contains(err.Error(), "govulncheck-1.9.0.tar.gz") || !strings.Contains(err.Error(), "mesa-main/") {
		t.Errorf("error %q names neither the distfile nor what it unpacks to", err)
	}

	gates := hostDeclinedGates(validate.DepthConfigure, "the manifest step failed: "+err.Error())
	facts := validate.ReportGateFacts(gates, validate.DepthConfigure.String())
	if state := report.StateOf(report.Classify(false, facts), facts); state != report.Wait {
		t.Errorf("the verdict is %s, want %s", state, report.Wait)
	}
}

func TestTheRightArchivePasses(t *testing.T) {
	f := identityFixture(t, mesaArchive, gzipOf(t, tarOf(t, "mesa-"+mesaCommit)))
	a := f.applier(t, &fakeFixer{summary: "should not run"})
	distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if err != nil {
		t.Fatalf("the archive the URI names was refused: %v", err)
	}
}

// A server that labels its .tar.gz "Content-Encoding: gzip" makes Go's client
// unpack the body unless the request says it takes the bytes as they are.
// wget and Portage store what was sent, so an unpacked copy would publish a
// digest no user can match.
func TestPrefetchStoresTheBytesTheServerSent(t *testing.T) {
	body := gzipOf(t, tarOf(t, "tool-1.0"))
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(body)
	}))
	t.Cleanup(ts.Close)
	s, distdir := newPrefetchSweeper(t, ManifestLimits{}), t.TempDir()

	stats := s.prefetchDistfiles(t.Context(), "dev-util/tool", distdir,
		[]prefetchItem{{Name: "tool-1.0.tar.gz", URIs: []string{ts.URL + "/tool-1.0.tar.gz"}}})
	if stats.Fetched != 1 {
		t.Fatalf("stats = %+v, want 1 fetched", stats)
	}
	got, err := os.ReadFile(filepath.Join(distdir, "tool-1.0.tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, body) {
		t.Errorf("stored %d bytes starting %x, want the %d bytes sent, starting %x", len(got), got[:4], len(body), body[:4])
	}
}
