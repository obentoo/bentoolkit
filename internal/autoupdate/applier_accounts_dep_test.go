package autoupdate

import (
	"context"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// obscuraResolve is the pretend resolve of net-vpn/obscura on 2026-12-14:
// everything but its system group is installed.
const obscuraResolve = "[ebuild  N    ] acct-group/obscura-0::bentoo\n" +
	"[ebuild  N    ] net-vpn/obscura-1.188_p20261211\n"

// TestHostDependencyGates_AMissingAccountRunsTheBuildPhases: a missing
// acct-group/acct-user stops no phase below src_install, so a configure-depth
// check runs instead of waiting; an install-depth one still waits for it.
func TestHostDependencyGates_AMissingAccountRunsTheBuildPhases(t *testing.T) {
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	a := siblingsApplier(t)
	cand := stagedCandidateTree(t, "bentoolkit-staging-obscura-1_188_p20261211")

	gates, stop, _, _ := a.hostDependencyGates(context.Background(), cand,
		"net-vpn/obscura", "1.188_p20261211", validate.DepthConfigure, fakeEmerge(obscuraResolve))
	if stop || gates != nil {
		t.Errorf("configure depth: stop=%v gates=%v, want the build phases to run", stop, gates)
	}

	gates, stop, _, _ = a.hostDependencyGates(context.Background(), cand,
		"net-vpn/obscura", "1.188_p20261211", validate.DepthInstall, fakeEmerge(obscuraResolve))
	if !stop || len(gates) == 0 {
		t.Errorf("install depth: stop=%v gates=%v, want the gates declined until the group is installed", stop, gates)
	}
}
