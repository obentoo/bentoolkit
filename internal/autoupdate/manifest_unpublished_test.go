package autoupdate

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

func TestURLShape(t *testing.T) {
	same := [][2]string{
		// dev-util/goose-bin 1.61.1 -> 1.62.0 (2026-12-04)
		{"https://github.com/aaif-goose/goose/releases/download/v1.61.1/goose-x86_64-unknown-linux-gnu.tar.bz2",
			"https://github.com/aaif-goose/goose/releases/download/v1.62.0/goose-x86_64-unknown-linux-gnu.tar.bz2"},
		// app-editors/antigravity-bin: MY_PV, not PV, spells the version
		{"https://edgedl.me.gvt1.com/edgedl/release2/j0qc3/antigravity/stable/2.9.0-4671306730438656/linux-x64/Antigravity%20IDE.tar.gz",
			"https://edgedl.me.gvt1.com/edgedl/release2/j0qc3/antigravity/stable/2.10.0-5643617398816768/linux-x64/Antigravity%20IDE.tar.gz"},
		// dev-util/codex: a third party's crates tarball
		{"https://github.com/gentoo-zh-drafts/codex/releases/download/rust-v0.172.0/codex-rust-v0.172.0-crates.tar.xz",
			"https://github.com/gentoo-zh-drafts/codex/releases/download/rust-v0.174.0/codex-rust-v0.174.0-crates.tar.xz"},
	}
	for _, p := range same {
		if urlShape(p[0]) != urlShape(p[1]) {
			t.Errorf("shapes differ:\n%s\n%s", urlShape(p[0]), urlShape(p[1]))
		}
	}
	differ := [][2]string{
		// dev-util/goose: the asset the template names is not the tag archive
		{"https://github.com/aaif-goose/goose/releases/download/v1.61.1/goose-source-v1.61.1.tar.gz",
			"https://github.com/aaif-goose/goose/archive/refs/tags/v1.62.0.tar.gz"},
		{"https://example.org/foo-1.2.tar.gz", "https://example.org/foo-1.2.1.tar.gz"},
		{"https://a.example.org/foo-1.2.tar.gz", "https://b.example.org/foo-1.3.tar.gz"},
	}
	for _, p := range differ {
		if urlShape(p[0]) == urlShape(p[1]) {
			t.Errorf("shapes agree for %s and %s", p[0], p[1])
		}
	}
}

func TestFindUnpublishedDistfile(t *testing.T) {
	const (
		oldURI = "https://github.com/o/r/releases/download/v1.61.1/tool-x86_64.tar.bz2"
		newURI = "https://github.com/o/r/releases/download/v1.62.0/tool-x86_64.tar.bz2"
		srcURI = "https://github.com/o/r/archive/refs/tags/v1.62.0.tar.gz"
	)
	published := []publishedFetchable{{URI: oldURI, Version: "1.61.1"}}
	candidate := []prefetchItem{
		{Name: "tool-1.62.0.tar.gz", URIs: []string{srcURI}},
		{Name: "tool-1.62.0-amd64.tar.bz2", URIs: []string{newURI}},
	}
	absent := func(string) bool { return false }

	cases := []struct {
		name    string
		status  map[string]int
		present func(string) bool
		pub     []publishedFetchable
		want    bool
	}{
		{name: "404 at the published shape, published URL still served",
			status: map[string]int{newURI: 404, oldURI: 200}, want: true},
		{name: "published URL fails too: the template broke",
			status: map[string]int{newURI: 404, oldURI: 404}},
		{name: "not a 404", status: map[string]int{newURI: 403, oldURI: 200}},
		{name: "the file was fetched", status: map[string]int{newURI: 404, oldURI: 200},
			present: func(n string) bool { return n == "tool-1.62.0-amd64.tar.bz2" }},
		{name: "no published URL of that shape", status: map[string]int{newURI: 404, srcURI: 404},
			pub: []publishedFetchable{{URI: "https://github.com/o/r/releases/download/v1.61.1/tool-source-v1.61.1.tar.gz", Version: "1.61.1"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			present, pub := absent, published
			if tc.present != nil {
				present = tc.present
			}
			if tc.pub != nil {
				pub = tc.pub
			}
			var probed []string
			probe := func(_ context.Context, uri string) (int, error) {
				probed = append(probed, uri)
				if s, ok := tc.status[uri]; ok {
					return s, nil
				}
				return 0, errors.New("unexpected probe of " + uri)
			}
			got, ok := findUnpublishedDistfile(t.Context(), candidate, pub, present, probe)
			if ok != tc.want {
				t.Fatalf("verdict = %v (%+v), want %v; probed %v", ok, got, tc.want, probed)
			}
			if ok && (got.URI != newURI || got.PublishedURI != oldURI || got.PublishedVersion != "1.61.1" || got.Name != "tool-1.62.0-amd64.tar.bz2") {
				t.Errorf("evidence = %+v", got)
			}
			for _, uri := range probed {
				if uri == srcURI && tc.pub == nil {
					t.Errorf("probed %s, which has no published URL of its shape", srcURI)
				}
			}
		})
	}
}

func TestFindUnpublishedDistfileProbeBudget(t *testing.T) {
	var candidate []prefetchItem
	var published []publishedFetchable
	for i := range 2 * maxUnpublishedProbes {
		n := strings.Repeat("x", i+1)
		candidate = append(candidate, prefetchItem{Name: n, URIs: []string{"https://h/" + n + "/2.0"}})
		published = append(published, publishedFetchable{URI: "https://h/" + n + "/1.0", Version: "1.0"})
	}
	probes := 0
	probe := func(context.Context, string) (int, error) { probes++; return http.StatusForbidden, nil }
	if _, ok := findUnpublishedDistfile(t.Context(), candidate, published, func(string) bool { return false }, probe); ok {
		t.Fatal("a 403 everywhere was classified as unpublished")
	}
	if probes != maxUnpublishedProbes {
		t.Errorf("sent %d probes, want the budget of %d", probes, maxUnpublishedProbes)
	}
}

// unpublishedFixture stages dev-go/govulncheck-1.9.0 over a published 1.8.0
// whose committed md5-cache names publishedURI, the candidate's md5-cache
// naming candidateURI, and the candidate's distfile absent everywhere.
func unpublishedFixture(t *testing.T, candidateURI, publishedURI string) *s090Fix {
	t.Helper()
	f := s090Fixture(t, "1.9.0", "go-module", "https://distfiles.obentoo.org/govulncheck-1.9.0-data.tar.gz")
	f.exec.md5 = "DESCRIPTION=Reports known vulnerabilities\nEAPI=8\nSLOT=0\nSRC_URI=" + candidateURI + " -> govulncheck-1.9.0.tar.gz\n"
	s090Write(t, filepath.Join(f.overlay, "metadata", "md5-cache", "dev-go", "govulncheck-1.8.0"),
		"DESCRIPTION=Reports known vulnerabilities\nEAPI=8\nSLOT=0\nSRC_URI="+publishedURI+" -> govulncheck-1.8.0.tar.gz\n")
	for _, d := range []string{f.cache, f.host, f.distdir} {
		if err := os.Remove(filepath.Join(d, "govulncheck-1.9.0.tar.gz")); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
	}
	f.exec.pkgdevFail = true
	return f
}

// The 2026-12-04 run: dev-util/goose-bin 1.62.0, app-editors/antigravity-bin
// 2.10.0.5643617398816768 and dev-util/codex 0.174.0 each failed the manifest
// step on a 404 at the URL the published version's template yields, because
// upstream had not uploaded the file yet. The fixer was invoked, could not
// help, and the bumps ended HUMAN. Such a failure waits, names the URL, and
// never reaches the fixer.
func TestUnpublishedUpstreamFileWaits(t *testing.T) {
	const (
		oldURI = "https://github.com/golang/vuln/releases/download/v1.8.0/govulncheck-linux-amd64.tar.gz"
		newURI = "https://github.com/golang/vuln/releases/download/v1.9.0/govulncheck-linux-amd64.tar.gz"
	)
	f := unpublishedFixture(t, newURI, oldURI)
	f.tr.set(http.MethodHead, newURI, s090Resp{status: http.StatusNotFound})
	f.tr.set(http.MethodHead, oldURI, s090Resp{status: http.StatusOK})
	fx := &fakeFixer{summary: "should not run"}
	a := f.applier(t, fx)

	distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
	t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
	if err == nil {
		t.Fatal("runManifestWithFix succeeded although pkgdev failed")
	}
	if fx.called != 0 {
		t.Errorf("the LLM fixer ran %d time(s) on a file upstream has not published", fx.called)
	}
	if !errors.Is(err, ErrUpstreamUnpublished) || !errors.Is(err, ErrManifestEnvironment) || !errors.Is(err, ErrManifestFailed) {
		t.Errorf("error %v does not carry ErrUpstreamUnpublished, ErrManifestEnvironment and ErrManifestFailed", err)
	}
	for _, want := range []string{"upstream has not published govulncheck-1.9.0.tar.gz yet", newURI, oldURI, "retry later"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not say %q", err, want)
		}
	}
	if !f.sink.warned(s090Pkg, "1.9.0", newURI) {
		t.Errorf("no WARN naming %s, 1.9.0 and %s; records: %+v", s090Pkg, newURI, f.sink.recs)
	}

	// What --check makes of it: the gates are declined over the host, WAIT.
	gates := hostDeclinedGates(validate.DepthConfigure, "the manifest step failed: "+err.Error())
	facts := validate.ReportGateFacts(gates, validate.DepthConfigure.String())
	if state := report.StateOf(report.Classify(false, facts), facts); state != report.Wait {
		t.Errorf("the verdict is %s, want %s", state, report.Wait)
	}
}

// The other half of a 404: when no published URL has the candidate's shape,
// or the published URL fails as well, the template itself is suspect and the
// LLM fixer may repair it (dev-util/goose's asset rename, fixed by switching
// to the tag archive). Those keep the fixer path.
func TestA404TheFixerCanRepairStillReachesIt(t *testing.T) {
	const newURI = "https://github.com/golang/vuln/releases/download/v1.9.0/govulncheck-linux-amd64.tar.gz"
	cases := []struct {
		name, oldURI string
		oldStatus    int
	}{
		{"published URL of another shape", "https://github.com/golang/vuln/releases/download/v1.8.0/govulncheck-source-v1.8.0.tar.gz", http.StatusOK},
		{"published URL gone too", "https://github.com/golang/vuln/releases/download/v1.8.0/govulncheck-linux-amd64.tar.gz", http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f := unpublishedFixture(t, newURI, tc.oldURI)
			f.tr.set(http.MethodHead, newURI, s090Resp{status: http.StatusNotFound})
			f.tr.set(http.MethodHead, tc.oldURI, s090Resp{status: tc.oldStatus})
			fx := &fakeFixer{summary: "pointed SRC_URI at the tag archive"}
			a := f.applier(t, fx)

			distdir, err := a.runManifestWithFix(t.Context(), f.cand(), s090Pkg, "1.9.0", &ApplyResult{})
			t.Cleanup(func() { removeStagedDistdir(nil, distdir) })
			if fx.called != 1 {
				t.Errorf("the LLM fixer ran %d time(s), want 1", fx.called)
			}
			if errors.Is(err, ErrUpstreamUnpublished) || errors.Is(err, ErrManifestEnvironment) {
				t.Errorf("error %v is classified as upstream's or the environment's", err)
			}
		})
	}
}
