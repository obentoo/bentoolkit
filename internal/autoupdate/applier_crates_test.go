package autoupdate

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

const (
	cratesOldPin = "f68d9017aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	cratesNewPin = "3a03a841bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func cratesLock(crates ...string) string {
	var b strings.Builder
	b.WriteString("version = 4\n")
	for _, c := range crates {
		name, version, _ := strings.Cut(c, "@")
		source := "registry+https://github.com/rust-lang/crates.io-index"
		if v, commit, ok := strings.Cut(version, "#"); ok {
			version, source = v, "git+https://example.org/sdk#"+commit
		}
		fmt.Fprintf(&b, "\n[[package]]\nname = %q\nversion = %q\nsource = %q\n", name, version, source)
	}
	return b.String()
}

func writeCratesTar(t *testing.T, path string, files map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	zw := gzip.NewWriter(f)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
}

// cratesFixture stages dev-util/foo-1.1 with the given ebuild body, a Manifest
// naming dists, and archives[name] = member → content in its distdir.
func cratesFixture(t *testing.T, ebuild string, dists []string, archives map[string]map[string]string) (*Applier, candidatePaths) {
	t.Helper()
	staged, distdir := t.TempDir(), t.TempDir()
	dir := filepath.Join(staged, "dev-util/foo")
	path := filepath.Join(dir, "foo-1.1.ebuild")
	writeRequiredUseFile(t, path, "EAPI=8\n"+ebuild+"\ninherit cargo\n")
	var manifest strings.Builder
	for _, d := range dists {
		fmt.Fprintf(&manifest, "DIST %s 1 BLAKE2B 00 SHA512 00\n", d)
	}
	writeRequiredUseFile(t, filepath.Join(dir, "Manifest"), manifest.String())
	for name, files := range archives {
		writeCratesTar(t, filepath.Join(distdir, name), files)
	}
	return &Applier{overlayPath: t.TempDir(), distdir: distdir},
		candidatePaths{staged: true, repoRoot: staged, pkgDir: dir, ebuildPath: path}
}

// cratesWraps is mesa's layout: no Cargo.lock, one Meson wrap per crate.
func cratesWraps(src string, crates ...string) map[string]map[string]string {
	files := map[string]string{
		"foo-1.1/subprojects/zlib.wrap":            "[wrap-file]\nsource_url = https://example.org/zlib.tar.gz\n",
		"foo-1.1/subprojects/packagefiles/a.build": "source_url = https://static.crates.io/crates/a/9.9.9/download\n",
	}
	for _, c := range crates {
		name, version, _ := strings.Cut(c, "@")
		files["foo-1.1/subprojects/"+name+"-1-rs.wrap"] = "[wrap-file]\ndirectory = " + name + "-" + version +
			"\nsource_url = https://static.crates.io/crates/" + name + "/" + version + "/download\n"
	}
	return map[string]map[string]string{src: files}
}

func cratesPin(commit string) string {
	return "declare -A GIT_CRATES=(\n\t[rmcp]='https://example.org/sdk;" + commit + ";sdk-%commit%'\n)"
}

func TestCratesGate(t *testing.T) {
	const src = "foo-1.1.tar.gz"
	lock := func(crates ...string) map[string]map[string]string {
		return map[string]map[string]string{src: {"foo-1.1/Cargo.lock": cratesLock(crates...)}}
	}
	bundle := map[string]string{"cargo_home/gentoo/a-1.0.0/Cargo.toml": "", "cargo_home/gentoo/b-1.0.0/Cargo.toml": ""}
	withBundle := func(files map[string]map[string]string, name string) map[string]map[string]string {
		files[name] = bundle
		return files
	}
	tests := []struct {
		name     string
		ebuild   string
		dists    []string
		archives map[string]map[string]string
		outcome  validate.Outcome // empty: the gate is not listed
		reason   string
		finding  string
	}{
		{"no crates", `SRC_URI="x"`, []string{src}, lock("a@1.0.0"), "", "", ""},
		{"empty crates", `CRATES=""`, []string{src}, lock("a@1.0.0"), "", "", ""},
		{"covered", `CRATES="a@1.0.0 b@1.0.0"`, []string{src}, lock("a@1.0.0", "b@1.0.0"), validate.OutcomePass, "foo-1.1/Cargo.lock", ""},
		{"stale crate", `CRATES="a@1.0.0 b@1.0.0"`, []string{src}, lock("a@1.0.0", "b@1.0.1"),
			validate.OutcomeFailed, "1 missing in CRATES", "CRATES lacks b-1.0.1"},
		{"stale pin", `CRATES="a@1.0.0"` + "\n" + cratesPin(cratesOldPin), []string{src}, lock("a@1.0.0", "rmcp@3.12.1#"+cratesNewPin),
			validate.OutcomeFailed, "1 stale", "GIT_CRATES rmcp: ebuild " + cratesOldPin + ", Cargo.lock " + cratesNewPin},
		{"new git crate", `CRATES="a@1.0.0 b@1.0.0"`, []string{src}, lock("a@1.0.0", "b@1.0.0", "net@0.1.0#"+cratesNewPin),
			validate.OutcomeFailed, "1 missing in GIT_CRATES", "GIT_CRATES lacks net at " + cratesNewPin},
		{"no lock in the archive", `CRATES="a@1.0.0"`, []string{src}, map[string]map[string]string{src: {"foo-1.1/Cargo.toml": ""}},
			validate.OutcomeSkipped, "holds no Cargo.lock", ""},
		{"meson wraps at the ebuild's versions", `CRATES="a@1.0.0 b-c@2.0.1"`, []string{src}, cratesWraps(src, "a@1.0.0", "b-c@2.0.1", "unused@3.0.0"),
			validate.OutcomePass, "the 2 crates of", ""},
		{"meson wrap moved on", `CRATES="a@1.0.0 b-c@2.0.1"`, []string{src}, cratesWraps(src, "a@1.0.0", "b-c@2.0.2", "unused@3.0.0"),
			validate.OutcomeFailed, "1 missing in CRATES", "CRATES lacks b-c-2.0.2"},
		{"meson wraps leave a crate out", `CRATES="a@1.0.0 b-c@2.0.1"`, []string{src}, cratesWraps(src, "a@1.0.0"),
			validate.OutcomeSkipped, "holds no Cargo.lock", ""},
		{"no archive", `CRATES="a@1.0.0"`, []string{src}, nil, validate.OutcomeSkipped, "not checked", ""},
		{"another component's lock", `CRATES="a@1.0.0"`, []string{src}, lock("x@1.0.0", "y@1.0.0"), validate.OutcomeSkipped, "resembles", ""},
		{"malformed lock", `CRATES="a@1.0.0"`, []string{src}, map[string]map[string]string{src: {"foo-1.1/Cargo.lock": "[["}},
			validate.OutcomeSkipped, "resembles", ""},
		{"crates tarball covers", `SRC_URI="https://example.org/${P}-crates.tar.xz"`, []string{src, "foo-1.1-crates.tar.xz"},
			withBundle(lock("a@1.0.0", "b@1.0.0"), "foo-1.1-crates.tar.xz"), validate.OutcomePass, "fetches every crate", ""},
		{"previous release's crates tarball", "CRATES_PV=\"1.0\"\nCRATES=\"c@1.0.0\"\nSRC_URI=\"https://example.org/${PN}-${CRATES_PV}-crates.tar.xz\"",
			[]string{src, "foo-1.0-crates.tar.xz"}, withBundle(lock("a@1.0.0", "b@1.0.1", "c@1.0.0"), "foo-1.0-crates.tar.xz"),
			validate.OutcomeFailed, "1 missing in CRATES", "CRATES lacks b-1.0.1"},
		{"crates tarball holds no crate", `SRC_URI="${P}-crates.tar.xz"` + "\n" + cratesPin(cratesNewPin), []string{src, "foo-1.1-crates.tar.xz"},
			map[string]map[string]string{src: {"foo-1.1/Cargo.lock": cratesLock("rmcp@3.12.1#" + cratesNewPin)}, "foo-1.1-crates.tar.xz": {"README": ""}},
			validate.OutcomeSkipped, "names no crate", ""},
		{"crates tarball absent, pins current", `SRC_URI="${P}-crates.tar.xz"` + "\n" + cratesPin(cratesNewPin), []string{src, "foo-1.1-crates.tar.xz"},
			lock("a@1.0.0", "rmcp@3.12.1#"+cratesNewPin), validate.OutcomeSkipped, "not checked", ""},
		{"crates tarball absent, pin stale", `SRC_URI="${P}-crates.tar.xz"` + "\n" + cratesPin(cratesOldPin), []string{src, "foo-1.1-crates.tar.xz"},
			lock("a@1.0.0", "rmcp@3.12.1#"+cratesNewPin), validate.OutcomeFailed, "0 missing in CRATES, 1 stale", "GIT_CRATES rmcp"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a, cand := cratesFixture(t, tt.ebuild, tt.dists, tt.archives)
			res, ok := a.cratesGate(t.Context(), cand, "dev-util/foo", "1.1")
			if ok != (tt.outcome != "") {
				t.Fatalf("listed = %v (%+v), want %v", ok, res, tt.outcome != "")
			}
			if res.Outcome != tt.outcome || !strings.Contains(res.Reason, tt.reason) {
				t.Fatalf("gate = %s %q, want %s naming %q", res.Outcome, res.Reason, tt.outcome, tt.reason)
			}
			if tt.finding != "" && !slices.ContainsFunc(res.Findings, func(f validate.Finding) bool { return strings.Contains(f.Detail, tt.finding) }) {
				t.Fatalf("findings = %+v, want %q", res.Findings, tt.finding)
			}
		})
	}
}

func TestCratesGateCapsFindings(t *testing.T) {
	var have, want []string
	for i := range 30 {
		have = append(have, fmt.Sprintf("crate%d@1.0.0", i))
		want = append(want, fmt.Sprintf("crate%d@1.0.1", i))
	}
	a, cand := cratesFixture(t, `CRATES="`+strings.Join(have, " ")+`"`, []string{"foo-1.1.tar.gz"},
		map[string]map[string]string{"foo-1.1.tar.gz": {"foo-1.1/Cargo.lock": cratesLock(want...)}})
	res, _ := a.cratesGate(t.Context(), cand, "dev-util/foo", "1.1")
	if len(res.Findings) != maxCrateFindings+1 || !strings.Contains(res.Findings[maxCrateFindings].Detail, "10 more") {
		t.Fatalf("findings = %d, last %+v, want %d and a total", len(res.Findings), res.Findings[len(res.Findings)-1], maxCrateFindings)
	}
}

// A stale list must stop the bump even beside a build that passed, and an
// unread one must not.
func TestCratesGateDecidesPromotion(t *testing.T) {
	built := validate.GateResult{Gate: validate.GateConfigure, Outcome: validate.OutcomePass}
	archives := map[string]map[string]string{"foo-1.1.tar.gz": {"foo-1.1/Cargo.lock": cratesLock("a@1.0.1", "b@1.0.0")}}
	for _, tt := range []struct {
		name     string
		archives map[string]map[string]string
		promote  bool
		state    report.State
	}{
		{"stale", archives, false, report.Human},
		{"unread", map[string]map[string]string{"foo-1.1.tar.gz": {"foo-1.1/x": ""}}, true, report.Ready},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, cand := cratesFixture(t, `CRATES="a@1.0.0 b@1.0.0"`, []string{"foo-1.1.tar.gz"}, tt.archives)
			var gates []validate.GateResult
			for _, g := range a.runStaticGates(t.Context(), cand, "dev-util/foo", "1.1") {
				if g.Gate == validate.GateCrates {
					gates = append(gates, g)
				}
			}
			if len(gates) != 1 {
				t.Fatalf("runStaticGates listed %d crates gates, want 1", len(gates))
			}
			gates = append(gates, built)
			if got, _ := validate.PromotionDecision(gates, nil); got != tt.promote {
				t.Errorf("promoted = %v, want %v", got, tt.promote)
			}
			facts := validate.ReportGateFacts(gates, validate.DepthConfigure.String())
			if got := report.StateOf(report.Classify(false, facts), facts); got != tt.state {
				t.Errorf("state = %s, want %s", got, tt.state)
			}
		})
	}
}
