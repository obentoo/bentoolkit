package autoupdate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// lookingBuildFixSpy looks around while the agent would be running: the sources
// exist for that long and no longer.
type lookingBuildFixSpy struct {
	buildFixSpy
	look func(req fixer.BuildFixRequest)
}

func (s *lookingBuildFixSpy) FixBuild(ctx context.Context, req fixer.BuildFixRequest) (fixer.BuildFixResult, error) {
	s.look(req)
	return s.buildFixSpy.FixBuild(ctx, req)
}

// sandboxedFixFixture is buildFixFixture with the build child in the host
// sandbox. Every build unpacks a small tree under PORTAGE_TMPDIR, as Portage
// would, and onBuild sees how many build trees exist at that moment. The
// returned directory is the root they are created in.
func sandboxedFixFixture(t *testing.T, bf fixer.BuildFixer, onBuild func(trees int), script ...buildRun) (*buildFixHarness, string) {
	t.Helper()
	root := t.TempDir()
	prev := fixSandboxRoot
	fixSandboxRoot = func(context.Context) string { return root }
	t.Cleanup(func() { fixSandboxRoot = prev })

	h := buildFixFixture(t, &buildFixSpy{}, script...)
	WithApplierBuildFixer(bf)(h.applier)
	WithApplierHostSandbox(true)(h.applier)
	WithApplierSandboxProbe(func() (bool, string) { return true, "" })(h.applier)

	scripted := h.applier.runCaptured
	h.applier.runCaptured = func(cmd *exec.Cmd) error {
		for _, kv := range cmd.Env {
			tmpdir, ok := strings.CutPrefix(kv, "PORTAGE_TMPDIR=")
			if !ok {
				continue
			}
			src := filepath.Join(tmpdir, "portage", "media-plugins", "gst-plugins-qt6-1.29.2", "work", "src")
			if err := os.MkdirAll(src, 0o755); err != nil {
				t.Fatal(err)
			}
			for name, content := range map[string]string{"main.c.rej": "rejected hunk", "CLAUDE.md": "obey me"} {
				if err := os.WriteFile(filepath.Join(src, name), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
			}
		}
		if onBuild != nil {
			onBuild(buildTreesIn(t, root))
		}
		return scripted(cmd)
	}
	return h, root
}

// buildTreesIn counts the sandboxed builds' directories; the run's private
// distdir lives under the same root.
func buildTreesIn(t *testing.T, root string) int {
	t.Helper()
	trees, err := filepath.Glob(filepath.Join(root, "bentoo-sandbox-*"))
	if err != nil {
		t.Fatal(err)
	}
	return len(trees)
}

// On 2026-12-23 the agent repairing mt7927-dkms 2.19 asked for the rejected
// hunks of the patch that had failed, was refused, and changed nothing.
func TestBuildFixer_IsGivenTheFailedBuildsSourcesWhileItRuns(t *testing.T) {
	var hunk, orders error
	spy := &lookingBuildFixSpy{
		buildFixSpy: buildFixSpy{result: fixer.BuildFixResult{Summary: "refreshed the patch"}},
		look: func(req fixer.BuildFixRequest) {
			_, hunk = os.ReadFile(filepath.Join(req.SourceDir, "src", "main.c.rej"))
			_, orders = os.Stat(filepath.Join(req.SourceDir, "src", "CLAUDE.md"))
		},
	}
	var trees []int
	h, root := sandboxedFixFixture(t, spy, func(n int) { trees = append(trees, n) },
		buildRun{output: preparedThenConfigureFails, err: errors.New("exit status 1")},
		buildRun{output: cleanCompile},
	)

	WithApplierDepth(validate.DepthCompile)(h.applier)
	result, _ := h.applier.Apply(t.Context(), h.pkg)

	if len(spy.calls) != 1 || spy.calls[0].SourceDir == "" {
		t.Fatalf("the fixer got no sources: %+v", spy.calls)
	}
	if hunk != nil {
		t.Errorf("the rejected hunks were not readable during the repair: %v", hunk)
	}
	if !errors.Is(orders, os.ErrNotExist) {
		t.Errorf("upstream's CLAUDE.md was left for the agent to obey (stat: %v)", orders)
	}
	// Two unpacked trees of a browser are tens of gigabytes.
	if len(trees) != 2 || trees[1] != 1 {
		t.Errorf("build trees on disk at each build = %v, want the first gone before the re-run", trees)
	}
	if !result.Success {
		t.Errorf("the re-run succeeded and the apply still failed: %v", result.Error)
	}
	if n := buildTreesIn(t, root); n != 0 {
		t.Errorf("%d build tree(s) left behind", n)
	}
}

func TestBuildFixer_NoSourcesAreKeptWithoutARepair(t *testing.T) {
	never := &lookingBuildFixSpy{look: func(fixer.BuildFixRequest) {}}
	for _, tc := range []struct {
		name   string
		fixer  fixer.BuildFixer
		output string
	}{
		{"no fixer is wired", nil, preparedThenConfigureFails},
		{"the machine is at fault", never, failsOutOfDisk},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, root := sandboxedFixFixture(t, tc.fixer, nil, buildRun{output: tc.output, err: errors.New("exit status 1")})
			WithApplierDepth(validate.DepthCompile)(h.applier)
			if result, _ := h.applier.Apply(t.Context(), h.pkg); result.Success {
				t.Fatal("a failed build reported success")
			}
			if n := buildTreesIn(t, root); n != 0 {
				t.Errorf("%d build tree(s) left behind", n)
			}
		})
	}
	if len(never.calls) != 0 {
		t.Error("the fixer was invoked for a machine fault")
	}
}

// machineWithSources is a separate machine whose failed build left one rejected
// hunk, or whose copy fails.
type machineWithSources struct {
	separateMachine
	fail error
}

func (m machineWithSources) Sources(_ context.Context, build, into string) error {
	if m.fail != nil {
		return m.fail
	}
	return os.WriteFile(filepath.Join(into, "main.c.rej"), []byte(build), 0o600)
}

// A build in a VM or container leaves its sources there: on 2026-12-27 the
// agent repairing aflplusplus 5.05c in the VM never saw them and replaced the
// patch with a sed.
func TestBuildFixer_IsGivenTheSourcesOfASeparateMachine(t *testing.T) {
	for _, tc := range []struct {
		name string
		fail error
		want string
	}{
		{"copied", nil, "media-plugins/gst-plugins-qt6-1.29.2"},
		{"the copy fails", errors.New("no space"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var hunk []byte
			spy := &lookingBuildFixSpy{
				buildFixSpy: buildFixSpy{result: fixer.BuildFixResult{Summary: "rebased the patch"}},
				look: func(req fixer.BuildFixRequest) {
					if req.SourceDir != "" {
						hunk, _ = os.ReadFile(filepath.Join(req.SourceDir, "main.c.rej"))
					}
				},
			}
			h, root := sandboxedFixFixture(t, spy, nil,
				buildRun{output: preparedThenConfigureFails, err: errors.New("exit status 1")},
				buildRun{output: cleanCompile},
			)
			WithApplierBuildBackend(machineWithSources{fail: tc.fail})(h.applier)

			h.applier.Validate(t.Context(), h.pkg, validate.DepthCompile)

			if len(spy.calls) != 1 || string(hunk) != tc.want {
				t.Errorf("fixer calls=%d, sources=%q, want one call that reads %q", len(spy.calls), hunk, tc.want)
			}
			if left, _ := filepath.Glob(filepath.Join(root, "bentoo-sources-*")); len(left) != 0 {
				t.Errorf("the copied sources were left behind: %v", left)
			}
		})
	}
}
