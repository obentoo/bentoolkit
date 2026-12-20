package validate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// patchDies is what ebuild prints when a patch does not match the sources.
const patchDies = `>>> Unpacking source...
>>> Source unpacked in /w
>>> Preparing source in /w/demo-2.0 ...
 * Applying demo-1.0-env.patch ...
1 out of 2 hunks FAILED -- saving rejects to file Makefile.rej
 [ !! ]
 * ERROR: app-misc/demo-2.0::r failed (prepare phase):
 *   patch -p1 failed with '/staged/app-misc/demo/files/demo-1.0-env.patch'
 *
 * Call stack:
 *     ebuild.sh, line  136:  Called src_prepare
`

func buildPrints(out string, err error) BuildDeps {
	d := newDepsSeam(&depsSeam{}, "", false)
	d.IsolationProbe = func() (bool, string) { return true, "" }
	d.RunAttached = func(*exec.Cmd) ([]byte, error) { return []byte(out), err }
	return d
}

func TestPatchFailureWithoutDependencies(t *testing.T) {
	died := errors.New("exit status 1")
	cases := []struct {
		name  string
		out   string
		err   error
		depth Depth
		want  bool
	}{
		{"a patch that no longer applies", patchDies, died, DepthCompile, true},
		{"at the patches depth itself", patchDies, died, DepthPatches, true},
		{"with colour escapes", strings.ReplaceAll(patchDies, " * ", " \x1b[31;01m*\x1b[0m "), died, DepthCompile, true},
		{"nothing is built below patches", patchDies, died, DepthOptions, false},
		{"src_prepare passed", ">>> Preparing source in /w ...\n>>> Source prepared.\n", nil, DepthCompile, false},
		{"a missing tool in src_prepare", ">>> Preparing source in /w ...\n * ERROR: app-misc/demo-2.0::r failed (prepare phase):\n *   eautoreconf failed\n", died, DepthCompile, false},
		{"pkg_setup needs the dependency", " * ERROR: app-misc/demo-2.0::r failed (setup phase):\n *   No supported Python implementation\n", died, DepthCompile, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gates, ok := PatchFailureWithoutDependencies(t.Context(), BuildRequest{
				StagedRoot: t.TempDir(), Key: "app-misc/demo", Version: "2.0", Depth: tc.depth,
			}, buildPrints(tc.out, tc.err))
			if ok != tc.want {
				t.Fatalf("ok = %v, want %v (gates %+v)", ok, tc.want, gates)
			}
			if !ok {
				if gates != nil {
					t.Errorf("gates = %+v beside ok=false", gates)
				}
				return
			}
			if len(gates) != len(SkippedGates(tc.depth, "")) {
				t.Errorf("%d gates, want one per gate of %s", len(gates), tc.depth)
			}
			for _, g := range gates {
				wantOutcome := OutcomeSkipped
				if g.Gate == GatePatches {
					wantOutcome = OutcomeFailed
				}
				if g.Outcome != wantOutcome || g.Declined != DeclineCandidate || !strings.Contains(g.Reason, "demo-1.0-env.patch no longer applies") {
					t.Errorf("gate %+v; want %s, the candidate's, naming the patch", g, wantOutcome)
				}
			}
			if ok, reason := PromotionDecision(gates, nil); ok {
				t.Errorf("a bump whose patch does not apply would be published: %s", reason)
			}
		})
	}
}

func TestPatchFailureWithoutDependencies_AnInterruptedRunSaysNothing(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if gates, ok := PatchFailureWithoutDependencies(ctx, BuildRequest{
		StagedRoot: t.TempDir(), Key: "app-misc/demo", Version: "2.0", Depth: DepthCompile,
	}, buildPrints(patchDies, errors.New("killed"))); ok {
		t.Errorf("gates = %+v from a cancelled run", gates)
	}
}

// The same host that lacks the dependencies reports the broken patch, not the
// dependency, through the entry point `overlay validate` uses.
func TestRunPreparedBuild_ABrokenPatchIsAVerdictWithoutTheDependencies(t *testing.T) {
	overlay, _ := seamDepthFixture(t)
	pkgDir := filepath.Join(overlay, "media-plugins", "gst-plugins-qt6")
	body, err := os.ReadFile(filepath.Join(pkgDir, "gst-plugins-qt6-1.28.6.ebuild"))
	if err != nil {
		t.Fatal(err)
	}
	deps := newDepsSeam(&depsSeam{}, emergeWithMissingDeps, false)
	deps.RunAttached = func(*exec.Cmd) ([]byte, error) { return []byte(patchDies), errors.New("exit status 1") }
	result := RunPreparedBuild(t.Context(), PreparedBuildRequest{
		Overlay: overlay, StagingRoot: t.TempDir(), Key: "media-plugins/gst-plugins-qt6", Version: "1.28.6",
		PackageDir: pkgDir, Ebuild: body, Depth: DepthConfigure, Deps: deps,
		StagedManifest: func(string) ([]byte, error) {
			return []byte("DIST gst-plugins-good-1.28.6.tar.gz 100 BLAKE2B ab SHA512 cd\n"), nil
		},
	})
	if g := gateOf(t, EbuildResult{Gates: result.Gates}, GatePatches); g.Outcome != OutcomeFailed {
		t.Errorf("patches gate = %+v, want FAILED", g)
	}
}
