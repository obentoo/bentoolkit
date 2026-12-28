package autoupdate

import (
	"context"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

const licensedCrates = "CRATES=\"a@1.0.0 b@1.0.0\"\n" + crateLicenseMarker + "LICENSE+=\" MIT\""

// fakeCargoTools stands in for pycargoebuild and pkgdev and records their argv.
// rewrite is the sed program the first applies to the ebuild it is given.
func fakeCargoTools(a *Applier, rewrite string, pycargoFails, pkgdevFails bool) *[][]string {
	var calls [][]string
	a.reporter = tui.Noop()
	a.lookPath = func(name string) (string, error) { return name, nil }
	a.execCommand = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		calls = append(calls, append([]string{name}, arg...))
		script := "exit 0"
		switch {
		case name == pycargoebuildTool && pycargoFails:
			script = "echo no route to crates.io >&2; exit 1"
		case name == pycargoebuildTool:
			// $6 is the ebuild and $7 the directory of the lock.
			script = `grep -q '^\[package\]' "$7/Cargo.toml" && test -s "$7/Cargo.lock" && sed -i "$REWRITE" "$6"`
		case name == "pkgdev" && pkgdevFails:
			script = "echo broken > Manifest; exit 1"
		case name == "pkgdev":
			script = "echo 'DIST b-1.0.1.crate 1 BLAKE2B x SHA512 y' >> Manifest"
		}
		cmd := exec.CommandContext(ctx, "sh", append([]string{"-c", script, name}, arg...)...)
		cmd.Env = append(os.Environ(), "REWRITE="+rewrite)
		return cmd
	}
	return &calls
}

func TestRefreshCrates(t *testing.T) {
	const src = "foo-1.1.tar.gz"
	const bump = "s/b@1.0.0/b@1.0.1/"
	stale := map[string]string{"foo-1.1/Cargo.lock": cratesLock("a@1.0.0", "b@1.0.1")}
	with := func(files map[string]string, name, body string) map[string]string {
		out := maps.Clone(files)
		out[name] = body
		return out
	}
	for _, tt := range []struct {
		name         string
		ebuild       string
		files        map[string]string
		rewrite      string
		pycargoFails bool
		pkgdevFails  bool
		noTool       bool
		bundle       bool
		note         string // empty: nothing is tried
		rewritten    bool
	}{
		{name: "rewritten", ebuild: licensedCrates, files: stale, rewrite: bump, note: "1 added, 1 removed", rewritten: true},
		{name: "current", ebuild: licensedCrates, files: map[string]string{"foo-1.1/Cargo.lock": cratesLock("a@1.0.0", "b@1.0.0")}},
		{name: "no lock", ebuild: licensedCrates, files: map[string]string{"foo-1.1/Cargo.toml": ""}},
		{name: "tool fails", ebuild: licensedCrates, files: stale, pycargoFails: true, note: "no route to crates.io"},
		{name: "tool changes nothing", ebuild: licensedCrates, files: stale, rewrite: "s/x/x/", note: "left 1 crates"},
		{name: "tool absent", ebuild: licensedCrates, files: stale, noTool: true, note: "is not installed"},
		{name: "manifest fails", ebuild: licensedCrates, files: stale, rewrite: bump, pkgdevFails: true, note: "has no Manifest"},
		{name: "no licence marker", ebuild: `CRATES="a@1.0.0 b@1.0.0"`, files: stale, rewrite: bump, note: "lacks the comment"},
		{name: "git pin moved too", ebuild: licensedCrates + "\n" + cratesPin(cratesOldPin),
			files: map[string]string{"foo-1.1/Cargo.lock": cratesLock("a@1.0.0", "b@1.0.1", "rmcp@3.12.1#"+cratesNewPin)}, rewrite: bump, note: "GIT_CRATES is changed by hand"},
		{name: "tool drops the git pin", ebuild: licensedCrates + "\n# " + cratesNewPin + "\nX=" + cratesNewPin + "\n" + cratesPin(cratesNewPin),
			files:   map[string]string{"foo-1.1/Cargo.lock": cratesLock("a@1.0.0", "b@1.0.1", "rmcp@3.12.1#"+cratesNewPin)},
			rewrite: bump + ";/rmcp/d", note: "changed GIT_CRATES"},
		{name: "crates of a second lock", ebuild: "CRATES=\"a@1.0.0 b@1.0.0 z@2.0.0\"\n" + crateLicenseMarker + "LICENSE+=\" MIT\"",
			files: with(stale, "foo-1.1/tool/Cargo.lock", cratesLock("z@2.0.0")), rewrite: bump, note: "another Cargo.lock"},
		{name: "crates tarball", ebuild: licensedCrates + "\nSRC_URI=\"${P}-crates.tar.xz\"", files: stale, rewrite: bump, bundle: true, note: "crates tarball"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			dists, archives := []string{src}, map[string]map[string]string{src: tt.files}
			if tt.bundle {
				dists = append(dists, "foo-1.1-crates.tar.xz")
				archives["foo-1.1-crates.tar.xz"] = map[string]string{"cargo_home/gentoo/a-1.0.0/Cargo.toml": ""}
			}
			a, cand := cratesFixture(t, tt.ebuild, dists, archives)
			old := fixSandboxRoot
			root := t.TempDir()
			fixSandboxRoot = func(context.Context) string { return root }
			t.Cleanup(func() { fixSandboxRoot = old })
			calls := fakeCargoTools(a, tt.rewrite, tt.pycargoFails, tt.pkgdevFails)
			if tt.noTool {
				a.lookPath = func(string) (string, error) { return "", errors.New("absent") }
			}
			manifest := filepath.Join(cand.pkgDir, "Manifest")
			ebuildBefore, manifestBefore := readFile(t, cand.ebuildPath), readFile(t, manifest)

			result := &ApplyResult{}
			a.refreshCrates(t.Context(), cand, "dev-util/foo", "1.1", a.distdir, result)

			if (result.CratesNote == "") != (tt.note == "") || !strings.Contains(result.CratesNote, tt.note) {
				t.Fatalf("note = %q, want %q", result.CratesNote, tt.note)
			}
			changed := readFile(t, cand.ebuildPath) != ebuildBefore
			if changed != tt.rewritten || (readFile(t, manifest) != manifestBefore) != tt.rewritten {
				t.Fatalf("ebuild changed = %v, want %v with its Manifest\n%s", changed, tt.rewritten, readFile(t, cand.ebuildPath))
			}
			if left, _ := os.ReadDir(root); len(left) != 0 {
				t.Errorf("scratch left behind: %v", left)
			}
			for _, c := range *calls {
				if slices.Contains(c, "--force") {
					t.Errorf("%v: --force refuses the links the distdir is seeded with", c)
				}
				if slices.ContainsFunc(c, func(s string) bool { return strings.HasPrefix(s, a.overlayPath) }) {
					t.Errorf("%v names the published overlay", c)
				}
			}
			gates := withCratesNote([]validate.GateResult{{Gate: validate.GateQA}, {Gate: validate.GateCrates, Reason: "r"}}, result)
			if tt.note != "" && (gates[0].Reason != "" || !strings.Contains(gates[1].Reason, tt.note)) {
				t.Errorf("gates = %+v, want the note on the crates gate only", gates)
			}
			if res, _ := a.cratesGate(t.Context(), cand, "dev-util/foo", "1.1"); tt.rewritten && res.Outcome != validate.OutcomePass {
				t.Errorf("gate after the rewrite = %s %q", res.Outcome, res.Reason)
			}
		})
	}
}

// Neither a published ebuild nor a tree the operator edited is rewritten.
func TestRefreshCratesLeavesOthersAlone(t *testing.T) {
	for _, name := range []string{"published", "adopted"} {
		t.Run(name, func(t *testing.T) {
			a, cand := cratesFixture(t, licensedCrates, []string{"foo-1.1.tar.gz"},
				map[string]map[string]string{"foo-1.1.tar.gz": {"foo-1.1/Cargo.lock": cratesLock("a@1.0.0", "b@1.0.1")}})
			calls := fakeCargoTools(a, "s/b@1.0.0/b@1.0.1/", false, false)
			if name == "published" {
				cand.staged = false
			} else {
				a.adoptedRoot = cand.repoRoot
			}
			result := &ApplyResult{}
			a.refreshCrates(t.Context(), cand, "dev-util/foo", "1.1", a.distdir, result)
			if len(*calls) != 0 || result.CratesNote != "" {
				t.Fatalf("calls = %v, note = %q, want none", *calls, result.CratesNote)
			}
		})
	}
}

func TestRustMinimumGate(t *testing.T) {
	const src = "foo-1.1.tar.gz"
	toml := func(v string) string { return "[package]\nrust-version = \"" + v + "\"\n" }
	archives := map[string]map[string]string{
		src:                        {"foo-1.1/Cargo.lock": cratesLock("a@1.0.0", "b@1.0.0", "windows-sys@0.61.0")},
		"a-1.0.0.crate":            {"a-1.0.0/Cargo.toml": toml("1.95")},
		"windows-sys-0.61.0.crate": {"windows-sys-0.61.0/Cargo.toml": toml("1.99")},
	}
	for _, tt := range []struct {
		name, min string
		outcome   validate.Outcome
		reason    string
	}{
		{"high enough", `RUST_MIN_VER="1.95.0"`, validate.OutcomePass, ""},
		{"too low", `RUST_MIN_VER="1.89.0"`, validate.OutcomeFailed, `a-1.0.0 needs Rust 1.95.0: set RUST_MIN_VER="1.95.0"`},
		{"the eclass's default", "", validate.OutcomeFailed, "default is 1.71.1"},
		{"an expression", `RUST_MIN_VER="${X}"`, validate.OutcomePass, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// b's archive is absent: it is logged and the others still count.
			a, cand := cratesFixture(t, "CRATES=\"a@1.0.0 b@1.0.0 windows-sys@0.61.0\"\n"+tt.min, []string{src}, archives)
			a.gentooPath = t.TempDir()
			writeRequiredUseFile(t, filepath.Join(a.gentooPath, "eclass/cargo.eclass"), "_CARGO_ECLASS_RUST_MIN_VER=\"1.71.1\"\n")
			res, _ := a.cratesGate(t.Context(), cand, "dev-util/foo", "1.1")
			if res.Outcome != tt.outcome || !strings.Contains(res.Reason, tt.reason) {
				t.Fatalf("gate = %s %q, want %s naming %q", res.Outcome, res.Reason, tt.outcome, tt.reason)
			}
		})
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}
