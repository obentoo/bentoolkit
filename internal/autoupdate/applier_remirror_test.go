package autoupdate

import (
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// remirrorGentoo is a ::gentoo ebuild: dep is the line its revisions move.
func remirrorGentoo(slot, dep string) string {
	return "# Copyright 1999-2026 Gentoo Authors\n# Distributed under the terms of the GNU General Public License v2\n\nEAPI=8\n\n" +
		"PYTHON_COMPAT=( python3_{11..14} )\ninherit python-single-r1\n\n" +
		"SLOT=\"" + slot + "\"\nKEYWORDS=\"~amd64 ~arm64\"\n\nRDEPEND=\"" + dep + "\"\n\nsrc_test() {\n\tdefault\n}\n"
}

const remirrorHeader = "# Mirrored from ::gentoo only to add python3_15.\n# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\n"

// remirrorOurs is our mirror of body: the header and python3_15, nothing else.
func remirrorOurs(body string) string {
	return strings.Replace(body, "PYTHON_COMPAT=( python3_{11..14} )", remirrorHeader+"PYTHON_COMPAT=( python3_{11..15} )", 1)
}

// remirrorWorld is one overlay, one ::gentoo tree and one upstream that
// serves upstreamVersion.
type remirrorWorld struct {
	overlay, gentoo, config, staging string
	upstream                         *httptest.Server
}

func newRemirrorWorld(t *testing.T, upstreamVersion string) *remirrorWorld {
	t.Helper()
	tmp := t.TempDir()
	t.Setenv("HOME", filepath.Join(tmp, "home"))
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(tmp, "xdg"))
	w := &remirrorWorld{
		overlay: filepath.Join(tmp, "overlay"), gentoo: filepath.Join(tmp, "gentoo"),
		config: filepath.Join(tmp, "config"), staging: filepath.Join(tmp, "staging"),
	}
	w.upstream = httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		_, _ = rw.Write([]byte("release-" + upstreamVersion + ".tar.xz"))
	}))
	t.Cleanup(w.upstream.Close)
	return w
}

func (w *remirrorWorld) write(t *testing.T, root, pkg, version, body string) string {
	t.Helper()
	category, pn, _ := strings.Cut(pkg, "/")
	path := filepath.Join(root, category, pn, pn+"-"+version+".ebuild")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func (w *remirrorWorld) record(cfg registry.PackageConfig) registry.PackageConfig {
	cfg.URL, cfg.Parser, cfg.Pattern = w.upstream.URL, "regex", `release-([0-9.]+(?:-r[0-9]+)?)\.tar`
	return cfg
}

func (w *remirrorWorld) check(t *testing.T, pkg string, cfg registry.PackageConfig) (*CheckResult, *PendingList) {
	t.Helper()
	cfgs := &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{pkg: w.record(cfg)}}
	c, err := NewChecker(w.overlay, WithConfigDir(w.config), WithPackagesConfig(cfgs),
		WithRateLimiter(unlimitedRateLimiter()), WithGentooPath(w.gentoo))
	if err != nil {
		t.Fatal(err)
	}
	res, err := c.CheckPackage(t.Context(), pkg, true)
	if err != nil {
		t.Fatalf("CheckPackage: %v", err)
	}
	return res, c.Pending()
}

func (w *remirrorWorld) applier(t *testing.T, pending *PendingList, pkg string, cfg registry.PackageConfig) *Applier {
	t.Helper()
	a, err := NewApplier(w.overlay, w.config,
		WithApplierPendingList(pending),
		WithApplierGentooPath(w.gentoo),
		WithApplierPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{pkg: w.record(cfg)}}),
		WithExecCommand((&execRecorder{}).command),
		WithApplierIsolationProbe(func() (bool, string) { return true, "" }),
		WithApplierStagingRoot(w.staging),
		WithApplierDistdir(t.TempDir(), ""),
		WithApplierRunCaptured(capturedFrom(func(*exec.Cmd) ([]byte, error) { return []byte(cleanCompile), nil })),
	)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

// stagedEbuild finds the one file named name under the staging root.
func (w *remirrorWorld) stagedEbuild(t *testing.T, name string) string {
	t.Helper()
	var found []string
	_ = filepath.WalkDir(w.staging, func(path string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == name {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 1 {
		t.Fatalf("staged %s: found %v", name, found)
	}
	body, err := os.ReadFile(found[0])
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

const gdbPkg = "dev-debug/gdb"

// TestRemirror_RevisionOvertake is gdb on 2026-11-28: ::gentoo moved 18.1-r2
// to -r3 without python3_15, upstream still says 18.1. On main the check
// reported gdb up to date; it must queue ::gentoo's -r3 as a re-mirror, and
// the validation must stage ::gentoo's ebuild with our change re-applied.
func TestRemirror_RevisionOvertake(t *testing.T) {
	w := newRemirrorWorld(t, "18.1")
	theirs := remirrorGentoo("0", ">=dev-libs/rocdbgapi-6.3:=")
	w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", ">=dev-libs/rocdbgapi-6.3")))
	// ::gentoo's 18.1-r1 still carries the line -r3 changed; our -r2 is gone.
	w.write(t, w.gentoo, gdbPkg, "18.1-r1", remirrorGentoo("0", ">=dev-libs/rocdbgapi-6.3"))
	w.write(t, w.gentoo, gdbPkg, "18.1-r3", theirs)

	res, pending := w.check(t, gdbPkg, registry.PackageConfig{})
	if !res.Remirror || !res.HasUpdate || res.UpstreamVersion != "18.1-r3" || res.Mirror == nil || res.Mirror.State != mirror.StateOvertaken {
		t.Fatalf("check = %+v, want a re-mirror of ::gentoo's 18.1-r3", res)
	}
	entry, ok := pending.Get(gdbPkg)
	if !ok || !entry.Remirror || entry.NewVersion != "18.1-r3" || entry.CurrentVersion != "18.1-r2" {
		t.Fatalf("pending = %+v, %v", entry, ok)
	}

	vr := w.applier(t, pending, gdbPkg, registry.PackageConfig{}).Validate(t.Context(), gdbPkg, validate.DepthCompile)
	if vr.Version != "18.1-r3" {
		t.Errorf("validated version %q, want ::gentoo's 18.1-r3 kept as is", vr.Version)
	}
	for _, g := range vr.Gates {
		if g.Declined == validate.DeclineCandidate {
			t.Fatalf("the re-mirror was declined: %+v", g)
		}
	}
	if got, want := w.stagedEbuild(t, "gdb-18.1-r3.ebuild"), remirrorOurs(theirs); got != want {
		t.Errorf("staged candidate:\n%s\nwant ::gentoo's -r3 with our change:\n%s", got, want)
	}
}

const vimPkg = "app-editors/vim"

// vimWorld is vim's mirror: ours widens USE_RUBY under a tag, and ::gentoo has
// the version it started from and a newer one.
func vimWorld(t *testing.T, theirsRuby string) (w *remirrorWorld, theirs, theirsPath, header string) {
	t.Helper()
	w = newRemirrorWorld(t, "9.2.1373")
	body := func(dep, ruby string) string {
		return strings.Replace(remirrorGentoo("0", dep), "SLOT=", ruby+"\nSLOT=", 1)
	}
	header = "# BENTOO-DIVERGENCE: DEPEND - ruby34 added to the ::gentoo set.\nUSE_RUBY=\"ruby33 ruby34\""
	w.write(t, w.overlay, vimPkg, "9.2.1373", remirrorOurs(body("x", header)))
	w.write(t, w.gentoo, vimPkg, "9.2.1302", body("x", "USE_RUBY=\"ruby33\""))
	theirs = body("y", theirsRuby)
	return w, theirs, w.write(t, w.gentoo, vimPkg, "9.2.1421", theirs), header
}

// TestRemirror_DeclaredDivergenceIsReplayed is vim on 2026-12-28: ::gentoo
// overtook it without python3_15 while ours widens USE_RUBY too, and every such
// re-mirror was left to a person although nobody had touched those lines.
func TestRemirror_DeclaredDivergenceIsReplayed(t *testing.T) {
	w, theirs, _, header := vimWorld(t, "USE_RUBY=\"ruby33\"")
	res, pending := w.check(t, vimPkg, registry.PackageConfig{})
	if !res.Remirror || res.UpstreamVersion != "9.2.1421" {
		t.Fatalf("check = %+v, want the overtake reported as a re-mirror candidate", res)
	}
	w.applier(t, pending, vimPkg, registry.PackageConfig{}).Validate(t.Context(), vimPkg, validate.DepthCompile)
	want := remirrorOurs(strings.Replace(theirs, "USE_RUBY=\"ruby33\"", header, 1))
	if got := w.stagedEbuild(t, "vim-9.2.1421.ebuild"); got != want {
		t.Errorf("staged candidate:\n%s\nwant ::gentoo's with both our changes:\n%s", got, want)
	}
}

// TestRemirror_ConflictWithADivergenceIsHuman: ::gentoo changed the line ours
// replaces. Nothing may be guessed: the candidate is declined, naming ::gentoo's
// ebuild and our divergence.
func TestRemirror_ConflictWithADivergenceIsHuman(t *testing.T) {
	w, _, theirsPath, _ := vimWorld(t, "USE_RUBY=\"ruby33 ruby40\"")
	_, pending := w.check(t, vimPkg, registry.PackageConfig{})
	vr := w.applier(t, pending, vimPkg, registry.PackageConfig{}).Validate(t.Context(), vimPkg, validate.DepthCompile)
	if vr.WorstOutcome() == validate.OutcomePass {
		t.Fatalf("a mirror in conflict with ::gentoo was proven: %+v", vr.Gates)
	}
	var declined bool
	for _, g := range vr.Gates {
		if g.Declined == validate.DeclineCandidate && strings.Contains(g.Reason, theirsPath) && strings.Contains(g.Reason, "ruby34") {
			declined = true
		}
	}
	if !declined {
		t.Errorf("no gate declined the candidate naming %s and the ruby divergence: %+v", theirsPath, vr.Gates)
	}
	if state := proofState(vr.Gates, validate.DepthCompile); state != string(report.Human) {
		t.Errorf("state %s, want HUMAN", state)
	}
}

// TestRemirror_NotQueued covers what must not become a re-mirror.
func TestRemirror_NotQueued(t *testing.T) {
	t.Run("redundant: ::gentoo lists python3_15", func(t *testing.T) {
		w := newRemirrorWorld(t, "2.0")
		w.write(t, w.overlay, gdbPkg, "2.0", remirrorOurs(remirrorGentoo("0", "x")))
		w.write(t, w.gentoo, gdbPkg, "2.0", strings.Replace(remirrorGentoo("0", "x"), "{11..14}", "{11..15}", 1))
		res, pending := w.check(t, gdbPkg, registry.PackageConfig{})
		if res.Remirror || res.Mirror == nil || res.Mirror.State != mirror.StateRedundant {
			t.Errorf("check = %+v, want a redundant mirror and no re-mirror", res)
		}
		if _, ok := pending.Get(gdbPkg); ok {
			t.Error("a redundant mirror was queued")
		}
	})
	t.Run("only another slot is newer", func(t *testing.T) {
		w := newRemirrorWorld(t, "1.5")
		w.write(t, w.overlay, gdbPkg, "1.5", remirrorOurs(remirrorGentoo("1", "x")))
		w.write(t, w.gentoo, gdbPkg, "1.5", remirrorGentoo("1", "x"))
		w.write(t, w.gentoo, gdbPkg, "2.0", remirrorGentoo("2", "x"))
		res, pending := w.check(t, gdbPkg, registry.PackageConfig{})
		if res.Remirror || res.HasUpdate || (res.Mirror != nil && res.Mirror.State != mirror.StateCurrent) {
			t.Errorf("check = %+v, want SLOT 1 current despite ::gentoo's SLOT 2", res)
		}
		if _, ok := pending.Get(gdbPkg); ok {
			t.Error("another slot's version was queued")
		}
	})
	t.Run("upstream's own bump is above ::gentoo", func(t *testing.T) {
		w := newRemirrorWorld(t, "18.2")
		w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", "x")))
		w.write(t, w.gentoo, gdbPkg, "18.1-r3", remirrorGentoo("0", "y"))
		res, pending := w.check(t, gdbPkg, registry.PackageConfig{})
		entry, ok := pending.Get(gdbPkg)
		if res.Remirror || !ok || entry.Remirror || entry.NewVersion != "18.2" {
			t.Errorf("check = %+v, pending = %+v: want upstream's 18.2 bump kept", res, entry)
		}
	})
	t.Run("held record overtaken by a ::gentoo version", func(t *testing.T) {
		w := newRemirrorWorld(t, "18.1")
		w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", "x")))
		w.write(t, w.gentoo, gdbPkg, "18.2", remirrorGentoo("0", "y"))
		held := registry.PackageConfig{Hold: true}
		res, pending := w.check(t, gdbPkg, held)
		if res.Skipped != "" || !res.Hold || res.Remirror {
			t.Errorf("check = %+v, want the held record checked report-only, no re-mirror", res)
		}
		if _, ok := pending.Get(gdbPkg); ok {
			t.Error("a held record was queued")
		}
		sweep, err := SweepMirrors(w.overlay, w.gentoo, &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{gdbPkg: w.record(held)}})
		if err != nil || len(sweep.Overtaken) != 1 || sweep.Overtaken[0].Refused != "hold = true" || sweep.Overtaken[0].Record != gdbPkg {
			t.Errorf("sweep = %+v, %v: want the held mirror reported overtaken, refused by its hold", sweep, err)
		}
	})
}

// TestRemirror_HeldRevisionOvertakeIsRemirrored is sys-libs/glibc on
// 2026-12-15: hold = true guards upstream bumps, and ::gentoo moved 2.44-r6
// to -r7 (PATCH_VER only). Re-mirroring copies ::gentoo's own ebuild, so the
// hold does not block it: queued, not refused by the sweep, and applied.
func TestRemirror_HeldRevisionOvertakeIsRemirrored(t *testing.T) {
	w := newRemirrorWorld(t, "18.1")
	theirs := remirrorGentoo("0", "y")
	w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", "x")))
	w.write(t, w.gentoo, gdbPkg, "18.1-r2", remirrorGentoo("0", "x"))
	w.write(t, w.gentoo, gdbPkg, "18.1-r3", theirs)
	held := registry.PackageConfig{Hold: true}

	res, pending := w.check(t, gdbPkg, held)
	entry, ok := pending.Get(gdbPkg)
	if !res.Remirror || !ok || !entry.Remirror || entry.NewVersion != "18.1-r3" {
		t.Fatalf("check = %+v, pending = %+v, %v: want the revision re-mirror queued despite the hold", res, entry, ok)
	}
	if res.Hold || !res.HasUpdate {
		t.Errorf("check = %+v: a queued re-mirror still reads as on hold, so the plan drops it unproven", res)
	}
	sweep, err := SweepMirrors(w.overlay, w.gentoo, &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{gdbPkg: w.record(held)}})
	if err != nil || len(sweep.Overtaken) != 1 || sweep.Overtaken[0].Refused != "" {
		t.Errorf("sweep = %+v, %v: want the overtaken mirror not refused", sweep, err)
	}

	a := w.applier(t, pending, gdbPkg, held)
	applied, err := a.Apply(t.Context(), gdbPkg)
	if err != nil || !applied.Success || applied.Held || !applied.Remirrored {
		t.Fatalf("Apply = %+v, %v: want the re-mirror published", applied, err)
	}
	got, err := os.ReadFile(a.EbuildPath(gdbPkg, "18.1-r3"))
	if err != nil || string(got) != remirrorOurs(theirs) {
		t.Errorf("published = %q, %v", got, err)
	}

	if HoldAllowsRemirror("18.1-r2", "18.2") || HoldAllowsRemirror("18.1", "18.1") || !HoldAllowsRemirror("2.44-r6", "2.44-r7") || !HoldAllowsRemirror("2.44", "2.44-r1") {
		t.Error("HoldAllowsRemirror must accept a revision-only change and nothing else")
	}
	if HoldAllowsUpdate(PendingUpdate{CurrentVersion: "2.44-r6", NewVersion: "2.44-r7"}) {
		t.Error("an upstream bump is no re-mirror, whatever its versions")
	}
}

// TestSweepMirrors reports overtaken, redundant and guard findings across the
// overlay, with the record each belongs to.
func TestSweepMirrors(t *testing.T) {
	w := newRemirrorWorld(t, "1")
	w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", "x")))
	w.write(t, w.gentoo, gdbPkg, "18.1-r3", remirrorGentoo("0", "y"))
	w.write(t, w.overlay, "dev-debug/rr", "5.10.0", remirrorOurs(remirrorGentoo("0", "x")))
	w.write(t, w.gentoo, "dev-debug/rr", "5.10.0", strings.Replace(remirrorGentoo("0", "x"), "{11..14}", "{11..15}", 1))
	// zen is rr's real shape: python3_15 in ::gentoo, an initd only ours has.
	w.write(t, w.overlay, "dev-debug/zen", "5.10.0", strings.Replace(remirrorOurs(remirrorGentoo("0", "x")), "\tdefault\n", "\tdefault\n\tnewinitd \"${FILESDIR}\"/zen.initd zen\n", 1))
	w.write(t, w.gentoo, "dev-debug/zen", "5.10.0", strings.Replace(remirrorGentoo("0", "x"), "{11..14}", "{11..15}", 1))
	// polkit is sys-auth/polkit-128: ::gentoo dropped our version for -r1,
	// which lists python3_15 and rewrote a line our copy still has.
	w.write(t, w.overlay, "sys-auth/polkit", "128", remirrorOurs(remirrorGentoo("0", "x")))
	w.write(t, w.gentoo, "sys-auth/polkit", "128-r1", strings.Replace(remirrorGentoo("0", "y"), "{11..14}", "{11..15}", 1))
	mask := filepath.Join(w.overlay, "profiles", "package.mask")
	if err := os.MkdirAll(filepath.Dir(mask), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mask, []byte(mirror.GuardBegin+"\n>dev-python/gone-1.0:0::gentoo\n"+mirror.GuardEnd+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	sweep, err := SweepMirrors(w.overlay, w.gentoo, &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
		"dev-debug/rr:0": {Patched: "Mirrored from ::gentoo at the same version"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sweep.Overtaken) != 1 || sweep.Overtaken[0].Package != gdbPkg || sweep.Overtaken[0].Refused != MirrorNoRecord {
		t.Errorf("overtaken = %+v", sweep.Overtaken)
	}
	if len(sweep.Redundant) != 1 || sweep.Redundant[0].Record != "dev-debug/rr:0" || sweep.Redundant[0].Refused != "" {
		t.Errorf("redundant = %+v", sweep.Redundant)
	}
	if len(sweep.Kept) != 1 || sweep.Kept[0].Package != "dev-debug/zen" || !strings.Contains(sweep.Kept[0].Kept, "newinitd") {
		t.Errorf("kept = %+v, want dev-debug/zen kept for its initd", sweep.Kept)
	}
	if len(sweep.Unattributed) != 1 || sweep.Unattributed[0].Package != "sys-auth/polkit" || sweep.Unattributed[0].Unattributed == "" {
		t.Errorf("unattributed = %+v, want sys-auth/polkit, whose base version left ::gentoo", sweep.Unattributed)
	}
	if len(sweep.Guard) != 1 || sweep.Guard[0].Line != 2 {
		t.Errorf("guard = %+v", sweep.Guard)
	}
	if only, err := SweepMirrors(w.overlay, "", nil); err != nil || len(only.Overtaken) != 0 || len(only.Guard) != 1 {
		t.Errorf("without ::gentoo the sweep reads only the guard: %+v, %v", only, err)
	}
}

// TestRemirror_ApplierRefusals covers the refusals that need a person and
// the overlay path that writes the candidate in place.
func TestRemirror_ApplierRefusals(t *testing.T) {
	w := newRemirrorWorld(t, "1")
	ours := remirrorOurs(remirrorGentoo("0", "x"))
	w.write(t, w.overlay, gdbPkg, "18.1-r2", ours)
	theirs := strings.Replace(remirrorGentoo("0", "y"), "src_test() {", "PATCHES=( \"${FILESDIR}\"/${P}-fix.patch )\nsrc_test() {", 1)
	w.write(t, w.gentoo, gdbPkg, "18.1-r3", theirs)
	w.write(t, w.gentoo, gdbPkg, "18.1", remirrorGentoo("0", "x"))
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gdbPkg, registry.PackageConfig{})

	files := filepath.Join(w.gentoo, "dev-debug", "gdb", "files")
	if err := os.MkdirAll(files, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(files, "gdb-18.1-fix.patch"), []byte("p"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := a.remirrorBody(gdbPkg, "18.1-r2", "18.1-r3"); !errors.Is(err, ErrRemirrorRefused) || !strings.Contains(err.Error(), "files/gdb-18.1-fix.patch") {
		t.Errorf("a missing files/ entry: %v", err)
	}
	if _, err := a.remirrorBody(gdbPkg, "18.1-r2", "18.1-r9"); !errors.Is(err, ErrRemirrorRefused) {
		t.Errorf("a ::gentoo version that does not exist: %v", err)
	}
	if err := os.Remove(filepath.Join(files, "gdb-18.1-fix.patch")); err != nil {
		t.Fatal(err)
	}

	update := &PendingUpdate{Package: gdbPkg, CurrentVersion: "18.1-r2", NewVersion: "18.1-r3", Remirror: true}
	if _, _, err := a.prepareInOverlay(gdbPkg, "18.1-r2", "18.1-r3", update); err != nil {
		t.Fatalf("prepareInOverlay: %v", err)
	}
	got, err := os.ReadFile(a.EbuildPath(gdbPkg, "18.1-r3"))
	if err != nil || string(got) != remirrorOurs(theirs) {
		t.Errorf("published re-mirror = %q, %v", got, err)
	}
	if err := a.publishRemirror(gdbPkg, "18.1-r2", "18.1-r3"); !errors.Is(err, ErrEbuildExists) {
		t.Errorf("a second publish must refuse to overwrite: %v", err)
	}
	if a.candidateVersion(gdbPkg, "18.1-r3", update) != "18.1-r3" || a.candidateVersion(gdbPkg, "18.1-r3", &PendingUpdate{}) != "18.1" {
		t.Error("only a re-mirror keeps ::gentoo's revision")
	}
	if waiting, err := a.unmetRequirements(gdbPkg, update); err != nil || waiting != nil {
		t.Errorf("a re-mirror waits for nothing: %v, %v", waiting, err)
	}

	noTree, err := NewApplier(w.overlay, w.config, WithApplierPendingList(pending))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := noTree.remirrorBody(gdbPkg, "18.1-r2", "18.1-r3"); !errors.Is(err, ErrRemirrorRefused) {
		t.Errorf("no ::gentoo tree: %v", err)
	}
}

// TestRemirror_CompleteApplyDropsTheCacheEntry: an entry already under the
// new name is deleted before egencache runs, never carried over.
func TestRemirror_CompleteApplyDropsTheCacheEntry(t *testing.T) {
	w := newRemirrorWorld(t, "1")
	w.write(t, w.overlay, gdbPkg, "18.1-r3", "EAPI=8\n")
	entry := filepath.Join(w.overlay, "metadata", "md5-cache", "dev-debug", "gdb-18.1-r3")
	if err := os.MkdirAll(filepath.Dir(entry), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(entry, []byte("SRC_URI=stale\n_md5_=x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gdbPkg, registry.PackageConfig{})
	a.setVersionsFn = func(string, map[string]string) error { return nil }

	a.completeApply(t.Context(), gdbPkg, "18.1-r3", &ApplyResult{Package: gdbPkg, Remirrored: true})
	if _, err := os.Stat(entry); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the stale md5-cache entry survived the re-mirror: %v", err)
	}
}

// TestRemirror_FollowMirrorGuard: a published version moves the guard line
// of its SLOT to our best version there, on a re-mirror and on an ordinary
// bump alike; the package's other stale lines are reported, other packages'
// lines are neither moved nor reported, and a guard already moved is left.
func TestRemirror_FollowMirrorGuard(t *testing.T) {
	w := newRemirrorWorld(t, "1")
	w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", "x")))
	w.write(t, w.overlay, gdbPkg, "18.1-r3", remirrorOurs(remirrorGentoo("0", "y")))
	w.write(t, w.overlay, "app-editors/vim", "9.2.1421", remirrorOurs(remirrorGentoo("0", "z")))
	mask := filepath.Join(w.overlay, "profiles", "package.mask")
	if err := os.MkdirAll(filepath.Dir(mask), 0o755); err != nil {
		t.Fatal(err)
	}
	writeMask := func(body string) {
		t.Helper()
		if err := os.WriteFile(mask, []byte(mirror.GuardBegin+"\n"+body+mirror.GuardEnd+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	readMask := func() string {
		t.Helper()
		b, err := os.ReadFile(mask)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gdbPkg, registry.PackageConfig{})

	for _, remirrored := range []bool{true, false} {
		writeMask(">dev-debug/gdb-18.1-r2:0::gentoo\n>dev-debug/gdb-1:9::gentoo\n>app-editors/vim-9.2.1373:0::gentoo\n")
		res := &ApplyResult{Package: gdbPkg, NewVersion: "18.1-r3", Remirrored: remirrored, Success: true}
		a.followMirrorGuard(gdbPkg, "18.1-r3", res)
		if len(res.MirrorGuardMoved) != 1 || res.MirrorGuardMoved[0].Line != 2 || res.MirrorGuardMoved[0].To != "18.1-r3" {
			t.Errorf("remirrored=%v: moved %+v, want line 2 moved to 18.1-r3", remirrored, res.MirrorGuardMoved)
		}
		want := mirror.GuardBegin + "\n>dev-debug/gdb-18.1-r3:0::gentoo\n>dev-debug/gdb-1:9::gentoo\n>app-editors/vim-9.2.1373:0::gentoo\n" + mirror.GuardEnd + "\n"
		if got := readMask(); got != want {
			t.Errorf("remirrored=%v: package.mask\n%s\nwant\n%s", remirrored, got, want)
		}
		if len(res.MirrorGuard) != 1 || res.MirrorGuard[0].Line != 3 || !strings.Contains(res.MirrorGuard[0].Reason, "no longer carries") {
			t.Errorf("remirrored=%v: still stale %+v, want gdb's SLOT 9 line alone", remirrored, res.MirrorGuard)
		}
	}

	writeMask(">dev-debug/gdb-18.1-r3:0::gentoo\n")
	moved := &ApplyResult{Package: gdbPkg, NewVersion: "18.1-r3", Success: true}
	a.followMirrorGuard(gdbPkg, "18.1-r3", moved)
	if moved.MirrorGuardMoved != nil || moved.MirrorGuard != nil {
		t.Errorf("a guard already at the new version: moved %+v, stale %+v", moved.MirrorGuardMoved, moved.MirrorGuard)
	}
}

// TestRemirror_ApplyPublishesGentooRevision drives a whole --apply of the gdb
// re-mirror: the published ebuild is ::gentoo's -r3 with our change, it is
// exempt from the cooldown (the same version ::gentoo ships), and the guard
// line bound at our old revision is moved to the new one.
func TestRemirror_ApplyPublishesGentooRevision(t *testing.T) {
	w := newRemirrorWorld(t, "18.1")
	theirs := remirrorGentoo("0", ">=dev-libs/rocdbgapi-6.3:=")
	w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", ">=dev-libs/rocdbgapi-6.3")))
	w.write(t, w.gentoo, gdbPkg, "18.1-r1", remirrorGentoo("0", ">=dev-libs/rocdbgapi-6.3"))
	w.write(t, w.gentoo, gdbPkg, "18.1-r3", theirs)
	mask := filepath.Join(w.overlay, "profiles", "package.mask")
	if err := os.MkdirAll(filepath.Dir(mask), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mask, []byte(mirror.GuardBegin+"\n>dev-debug/gdb-18.1-r2:0::gentoo\n"+mirror.GuardEnd+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, pending := w.check(t, gdbPkg, registry.PackageConfig{})
	a := w.applier(t, pending, gdbPkg, registry.PackageConfig{})
	res, err := a.Apply(t.Context(), gdbPkg)
	if err != nil || !res.Success {
		t.Fatalf("Apply = %+v, %v", res, err)
	}
	if !res.Remirrored || res.NewVersion != "18.1-r3" {
		t.Errorf("result = %+v, want a re-mirror at 18.1-r3", res)
	}
	got, err := os.ReadFile(a.EbuildPath(gdbPkg, "18.1-r3"))
	if err != nil || string(got) != remirrorOurs(theirs) {
		t.Errorf("published = %q, %v\nwant ::gentoo's -r3 with our change", got, err)
	}
	if res.MirrorConversion != nil {
		t.Errorf("a re-mirror stays at ::gentoo's version, yet a conversion was noted: %+v", res.MirrorConversion)
	}
	if len(res.MirrorGuardMoved) != 1 || res.MirrorGuardMoved[0].Line != 2 || res.MirrorGuard != nil {
		t.Errorf("guard moved %+v, stale %+v; want line 2 moved and nothing left", res.MirrorGuardMoved, res.MirrorGuard)
	}
	if len(res.CooldownAdded) != 0 || res.CooldownSkipped != "same version in ::gentoo" {
		t.Errorf("cooldown added %+v, skipped %q: a masked re-mirror lets ::gentoo's own -r3 win", res.CooldownAdded, res.CooldownSkipped)
	}
	if body, err := os.ReadFile(mask); err != nil || string(body) != mirror.GuardBegin+"\n>dev-debug/gdb-18.1-r3:0::gentoo\n"+mirror.GuardEnd+"\n" {
		t.Errorf("the guard did not follow the re-mirror: %q, %v", body, err)
	}
	if _, ok := pending.Get(gdbPkg); ok {
		t.Error("the applied re-mirror is still pending")
	}
}
