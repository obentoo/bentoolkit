package autoupdate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

func TestNewestImplOrdersNumerically(t *testing.T) {
	cases := map[string][]string{
		"python3_14": {"python3_10", "python3_11", "python3_12", "python3_13", "python3_14", "python3_9"},
		"lua5-4":     {"lua5-1", "lua5-4", "lua5-3"},
		"":           nil,
	}
	for want, impls := range cases {
		if got := newestImpl(impls); got != want {
			t.Errorf("newestImpl(%v) = %q, want %q", impls, got, want)
		}
	}
}

func TestTargetFallbackEnv(t *testing.T) {
	gaps := []targets.Gap{
		{Group: "python_single_target", Missing: []string{"python3_15"}, Offered: []string{"python3_12", "python3_9", "python3_14"}},
		{Group: "python_single_target", Missing: []string{"python3_15"}, Offered: []string{"python3_13"}},
		{Group: "lua_single_target", Missing: []string{"lua5-4"}},
	}
	got := targetFallbackEnv(gaps)
	if want := []string{"PYTHON_SINGLE_TARGET=python3_14"}; !slices.Equal(got, want) {
		t.Fatalf("env = %v, want %v", got, want)
	}
}

// fallbackEmerge refuses REQUIRED_USE, as emerge does on a host whose
// PYTHON_SINGLE_TARGET the candidate does not offer, unless the resolve runs
// with PYTHON_SINGLE_TARGET set; then it prints out.
func fallbackEmerge(t *testing.T, out string) validate.BuildDeps {
	t.Helper()
	refusal, err := filepath.Abs("validate/testdata/emerge-required-use.txt")
	if err != nil {
		t.Fatal(err)
	}
	outFile := filepath.Join(t.TempDir(), "merge-list")
	if err := os.WriteFile(outFile, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	// The resolve sets its own Env, so the paths travel as arguments.
	script := `if [ -n "$PYTHON_SINGLE_TARGET" ]; then cat "$1"; else cat "$2" >&2; exit 1; fi`
	return validate.BuildDeps{
		ExecCommand: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "sh", "-c", script, "sh", outFile, refusal)
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
}

func fallbackFixture(t *testing.T, oldCompat, newCompat string) (*Applier, candidatePaths) {
	t.Helper()
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	t.Setenv("PYTHON_SINGLE_TARGET", "")
	a, cand := requiredUseFixture(t, requiredUsePolicy, oldCompat, newCompat)
	writeRequiredUseFile(t, filepath.Join(cand.repoRoot, "profiles", "repo_name"), "bentoolkit-staging-vim-9_2_1302\n")
	return a, cand
}

// dev-python/conda 26.11.0, 2026-12-18: the gap is one the published version
// shares, so the resolve is asked again on python3_14 and the build is allowed
// with that assignment instead of waiting for upstream.
func TestHostDependencyGates_ToleratedGapBuildsOnTheNewestOfferedImpl(t *testing.T) {
	a, cand := fallbackFixture(t, "python3_{12..14}", "python3_{12..14}")
	gates, stop, partners, env := a.hostDependencyGates(context.Background(), cand,
		"app-editors/vim", "9.2.1302", validate.DepthCompile, fallbackEmerge(t, "[ebuild  N    ] app-editors/vim-9.2.1302\n"))
	if stop || len(gates) != 0 || partners != nil {
		t.Fatalf("stop=%v gates=%+v partners=%+v, want the build allowed", stop, gates, partners)
	}
	if want := []string{"PYTHON_SINGLE_TARGET=python3_14"}; !slices.Equal(env, want) {
		t.Fatalf("env = %v, want %v", env, want)
	}
}

// On the fallback implementation the host still lacks a dependency: declined
// as the host's, naming the atom and the assignment.
func TestHostDependencyGates_ToleratedGapNamesWhatTheFallbackLacks(t *testing.T) {
	a, cand := fallbackFixture(t, "python3_{12..14}", "python3_{12..14}")
	out := "[ebuild  N    ] dev-python/ruamel-yaml-0.19.0\n[ebuild  N    ] app-editors/vim-9.2.1302\n"
	gates, stop, _, env := a.hostDependencyGates(context.Background(), cand,
		"app-editors/vim", "9.2.1302", validate.DepthCompile, fallbackEmerge(t, out))
	if !stop || env != nil || len(gates) == 0 {
		t.Fatalf("stop=%v env=%v gates=%+v, want the build declined", stop, env, gates)
	}
	for _, g := range gates {
		if g.Declined != validate.DeclineHost || !strings.Contains(g.Reason, "PYTHON_SINGLE_TARGET=python3_14") ||
			!strings.Contains(g.Reason, "dev-python/ruamel-yaml") {
			t.Fatalf("gate = %+v, want a host decline naming the fallback and the missing atom", g)
		}
	}
}

// A regression is never worked around: the candidate drops python3_15 a
// published version offers, so the refusal still fails it.
func TestHostDependencyGates_RegressionGetsNoFallback(t *testing.T) {
	a, cand := fallbackFixture(t, "python3_{12..15}", "python3_{12..14}")
	gates, stop, _, env := a.hostDependencyGates(context.Background(), cand,
		"app-editors/vim", "9.2.1302", validate.DepthCompile, fallbackEmerge(t, "[ebuild  N    ] app-editors/vim-9.2.1302\n"))
	if !stop || env != nil {
		t.Fatalf("stop=%v env=%v, want the build declined without a fallback", stop, env)
	}
	last := gates[len(gates)-1]
	if last.Gate != validate.GateRequiredUse || last.Outcome != validate.OutcomeFailed {
		t.Fatalf("last gate = %+v, want the FAILED required-use", last)
	}
}
