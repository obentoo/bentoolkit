package autoupdate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/tui"
	"github.com/obentoo/bentoolkit/internal/gentoo/cargocrates"
)

// TestRefreshCratesLive replays a bump with the real pycargoebuild and pkgdev:
// the old ebuild is staged under the new version and its rewritten CRATES must
// be the ones of the new ebuild, which a person checked. Crates already in the
// distdir are linked, the others are downloaded.
//
//	BENTOO_LIVE_REFRESH=app-misc/watchexec:2.9.1:2.10.0 BENTOO_LIVE_CRATES=/path/to/overlay \
//	  BENTOO_LIVE_DISTDIR=/var/cache/distfiles go test ./internal/autoupdate -run RefreshCratesLive -v
func TestRefreshCratesLive(t *testing.T) {
	spec, overlay, shared := strings.Split(os.Getenv("BENTOO_LIVE_REFRESH"), ":"), os.Getenv("BENTOO_LIVE_CRATES"), os.Getenv("BENTOO_LIVE_DISTDIR")
	if len(spec) != 3 || overlay == "" || shared == "" {
		t.Skip("set BENTOO_LIVE_REFRESH, BENTOO_LIVE_CRATES and BENTOO_LIVE_DISTDIR to run it")
	}
	pkg, from, to := spec[0], spec[1], spec[2]
	pn := filepath.Base(pkg)
	staged, distdir := t.TempDir(), t.TempDir()
	dir := filepath.Join(staged, pkg)
	ebuildPath := filepath.Join(dir, pn+"-"+to+".ebuild")
	writeRequiredUseFile(t, ebuildPath, readFile(t, filepath.Join(overlay, pkg, pn+"-"+from+".ebuild")))
	writeRequiredUseFile(t, filepath.Join(staged, "metadata/layout.conf"), "masters = gentoo\nthin-manifests = true\nsign-manifests = false\n")
	writeRequiredUseFile(t, filepath.Join(staged, "profiles/repo_name"), "live-refresh\n")

	// What the first manifest step leaves: the release's archive and every
	// crate of the old list, but none that only the new one names.
	oldList := cargocrates.ParseEbuild([]byte(readFile(t, ebuildPath)), pn, to)
	names := []string{pn + "-" + to + ".tar.gz"}
	for _, c := range oldList.Crates {
		names = append(names, c+".crate")
	}
	for _, name := range names {
		if err := os.Symlink(filepath.Join(shared, name), filepath.Join(distdir, name)); err != nil {
			t.Fatal(err)
		}
	}
	first := exec.CommandContext(t.Context(), "pkgdev", "manifest", "--distdir", distdir)
	first.Dir = dir
	if out, err := first.CombinedOutput(); err != nil {
		t.Fatalf("first manifest: %v\n%s", err, out)
	}

	a := &Applier{overlayPath: overlay, distdir: distdir, reporter: tui.Noop(), execCommand: exec.CommandContext, lookPath: exec.LookPath}
	cand := candidatePaths{staged: true, repoRoot: staged, pkgDir: dir, ebuildPath: ebuildPath}
	before, _ := a.cratesGate(context.Background(), cand, pkg, to)
	result := &ApplyResult{}
	a.refreshCrates(t.Context(), cand, pkg, to, distdir, result)
	t.Logf("before: %s %s\nnote: %s", before.Outcome, before.Reason, result.CratesNote)

	got := cargocrates.ParseEbuild([]byte(readFile(t, ebuildPath)), pn, to).Crates
	want := cargocrates.ParseEbuild([]byte(readFile(t, filepath.Join(overlay, pkg, pn+"-"+to+".ebuild"))), pn, to).Crates
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("rewritten CRATES has %d entries, the published one %d", len(got), len(want))
	}
	manifest := readFile(t, filepath.Join(dir, "Manifest"))
	for _, c := range got {
		if !strings.Contains(manifest, "DIST "+c+".crate ") {
			t.Errorf("the Manifest lacks %s", c)
		}
	}
	after, _ := a.cratesGate(context.Background(), cand, pkg, to)
	t.Logf("after: %s %s", after.Outcome, after.Reason)
	if before.Outcome != validate.OutcomeFailed || strings.Contains(after.Reason, "does not fetch") {
		t.Errorf("gate went from %s to %s", before.Outcome, after.Outcome)
	}
	if path := os.Getenv("BENTOO_LIVE_KEEP"); path != "" {
		writeRequiredUseFile(t, path, readFile(t, ebuildPath))
	}
}
