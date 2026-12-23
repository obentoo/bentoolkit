package autoupdate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// leavesAPatchOut makes every build of h save an environment whose src_prepare
// applies gdal.patch only with USE=gdal and mpi.patch only with USE=mpi, so a
// build that passes is followed by a second src_prepare.
func leavesAPatchOut(t *testing.T, h *buildFixHarness) {
	t.Helper()
	build := h.applier.runCaptured
	h.applier.runCaptured = func(cmd *exec.Cmd) error {
		for _, kv := range cmd.Env {
			tmpdir, ok := strings.CutPrefix(kv, "PORTAGE_TMPDIR=")
			if !ok {
				continue
			}
			dir := filepath.Join(tmpdir, "portage", "media-plugins", "gst-plugins-qt6-1.29.2", "temp")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			env := "declare -x USE=\"amd64\"\nsrc_prepare () \n{ \n    use gdal && eapply \"${FILESDIR}\"/gdal.patch;\n" +
				"    use mpi && eapply \"${FILESDIR}\"/mpi.patch;\n    default\n}\n"
			if err := os.WriteFile(filepath.Join(dir, "environment"), []byte(env), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		return build(cmd)
	}
}

const (
	gdalPatchDies = ">>> Preparing source in /x ...\n * Applying gdal.patch ...\nHunk #1 FAILED at 57.\n" +
		" * ERROR: media-plugins/gst-plugins-qt6-1.29.2::bentoo-staging failed (prepare phase):\n" +
		" *   patch -p1 -f -g0 --no-backup-if-mismatch failed with '/staged/files/gdal.patch'\n"
	gdalPatchApplies = ">>> Preparing source in /x ...\n * Applying gdal.patch ...\n>>> Source prepared.\n"
	gdalCannotBeSet  = "  The following REQUIRED_USE flag constraints are unsatisfied:\n    gdal? ( python )\n"
)

// The five patches of vtk 9.7.3 that only another host's USE applies would have
// gone to the build fixer like any other patch that stopped applying.
func TestBuildFixer_RepairsAPatchOnlyAnotherUseApplies(t *testing.T) {
	var log, sources string
	spy := &lookingBuildFixSpy{
		buildFixSpy: buildFixSpy{result: fixer.BuildFixResult{Summary: "dropped gdal.patch"}},
		look:        func(req fixer.BuildFixRequest) { log, sources = req.BuildLog, req.SourceDir },
	}
	h, root := sandboxedFixFixture(t, spy, nil,
		buildRun{output: cleanCompile},
		buildRun{output: gdalPatchDies, err: errors.New("exit status 1")},
		buildRun{output: cleanCompile},
		buildRun{output: gdalPatchApplies},
	)
	leavesAPatchOut(t, h)
	WithApplierDepth(validate.DepthCompile)(h.applier)

	result, _ := h.applier.Apply(t.Context(), h.pkg)
	if len(spy.calls) != 1 || !strings.Contains(log, "failed with '/staged/files/gdal.patch'") || sources == "" {
		t.Fatalf("the fixer was called %d times, with sources %q and the log:\n%s", len(spy.calls), sources, log)
	}
	if !result.Success || !result.Fixed {
		t.Errorf("both runs passed after the repair: success %v, fixed %v, %v", result.Success, result.Fixed, result.Error)
	}
	if gate := spy.calls[0].Gate; gate != validate.GatePatches {
		t.Errorf("the fixer was told the %s gate failed; the compile gate passed", gate)
	}
	if n := buildTreesIn(t, root); n != 0 {
		t.Errorf("%d build tree(s) left behind", n)
	}
}

// A flag this host cannot set says nothing about the ebuild.
func TestApply_ASecondPrepareThatCannotStartFailsNothing(t *testing.T) {
	never := &lookingBuildFixSpy{look: func(fixer.BuildFixRequest) {}}
	h, root := sandboxedFixFixture(t, never, nil,
		buildRun{output: cleanCompile},
		// USE="gdal mpi", then each alone.
		buildRun{output: gdalCannotBeSet, err: errors.New("exit status 1")},
		buildRun{output: gdalCannotBeSet, err: errors.New("exit status 1")},
		buildRun{output: strings.ReplaceAll(gdalPatchApplies, "gdal", "mpi")},
	)
	leavesAPatchOut(t, h)
	WithApplierDepth(validate.DepthCompile)(h.applier)

	result, _ := h.applier.Apply(t.Context(), h.pkg)
	if !result.Success || len(never.calls) != 0 {
		t.Errorf("success %v, %d repairs, %v", result.Success, len(never.calls), result.Error)
	}
	if n := buildTreesIn(t, root); n != 0 {
		t.Errorf("%d build tree(s) left behind", n)
	}
}
