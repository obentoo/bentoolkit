package autoupdate

import (
	"errors"
	"os/exec"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// TestHostDependencyGates_ABrokenPatchIsNotAWait: a candidate whose patch does
// not apply is refused on a host that lacks its dependencies, instead of
// waiting for them; any other death, or none, still waits.
func TestHostDependencyGates_ABrokenPatchIsNotAWait(t *testing.T) {
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	const resolve = "[ebuild  N    ] dev-libs/missing-1\n[ebuild  N    ] app-misc/demo-2.0\n"
	cases := []struct {
		name, out string
		err       error
		patches   validate.Outcome
		declined  validate.DeclineCause
	}{
		{"the patch does not apply",
			">>> Preparing source in /w ...\n * ERROR: app-misc/demo-2.0::r failed (prepare phase):\n *   patch -p1 failed with '/f/x.patch'\n",
			errors.New("exit status 1"), validate.OutcomeFailed, validate.DeclineCandidate},
		{"the patches apply", ">>> Preparing source in /w ...\n>>> Source prepared.\n", nil,
			validate.OutcomeSkipped, validate.DeclineHost},
		{"a missing dependency", " * ERROR: app-misc/demo-2.0::r failed (setup phase):\n *   no python\n",
			errors.New("exit status 1"), validate.OutcomeSkipped, validate.DeclineHost},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := siblingsApplier(t)
			a.reporter = tui.Noop()
			deps := fakeEmerge(resolve)
			deps.IsolationProbe = func() (bool, string) { return true, "" }
			a.runCaptured = func(cmd *exec.Cmd) error {
				_, _ = cmd.Stdout.Write([]byte(tc.out))
				return tc.err
			}
			gates, stop, _, _ := a.hostDependencyGates(t.Context(), stagedCandidateTree(t, "bentoolkit-staging-demo-2_0"),
				"app-misc/demo", "2.0", validate.DepthCompile, deps)
			if !stop {
				t.Fatal("the build was allowed to run without its dependencies")
			}
			for _, g := range gates {
				if g.Gate == validate.GatePatches && g.Outcome != tc.patches || g.Declined != tc.declined {
					t.Errorf("gate %+v, want patches %s and every gate declined by %s", g, tc.patches, tc.declined)
				}
			}
		})
	}
}
