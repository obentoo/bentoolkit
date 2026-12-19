package validate

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// The 2026-12-15 scrcpy case: the full resolve lists runtime-only packages,
// the build-only resolve (--onlydeps --onlydeps-with-rdeps=n) lists nothing.
const (
	emergeScrcpyFull = "[ebuild  N    ] acct-group/android-0-r2\n" +
		"[ebuild  N    ] dev-util/android-udev-rules-20260922\n" +
		"[ebuild  N    ] dev-util/android-tools-36.0.1\n" +
		"[ebuild  N    ] app-mobilephone/scrcpy-5.1\n"
	emergeFluidsynthFull = "[ebuild  N    ] dev-cpp/gcem-1.18.0\n" +
		"[ebuild  N    ] media-sound/fluid-soundfont-3.1-r4\n" +
		"[ebuild  N    ] media-sound/fluidsynth-2.6.4\n"
	emergeFluidsynthBuild = "[ebuild  N    ] dev-cpp/gcem-1.18.0\n"
	emergeAcctInDepend    = "[ebuild  N    ] acct-user/obscura-0\n"
)

// splitDepsSeam answers the full resolve with full and the build-only one
// with build; a nil build makes the build-only resolve fail.
func splitDepsSeam(calls *[][]string, full string, build *string) BuildDeps {
	return BuildDeps{
		ExecCommand: func(ctx context.Context, name string, arg ...string) *exec.Cmd {
			*calls = append(*calls, arg)
			if !slices.Contains(arg, "--onlydeps") {
				return exec.CommandContext(ctx, "printf", "%s", full)
			}
			if build == nil {
				return exec.CommandContext(ctx, "false")
			}
			return exec.CommandContext(ctx, "printf", "%s", *build)
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
}

func TestDependenciesSatisfied_RuntimeOnlyDoesNotBlockTheBuild(t *testing.T) {
	var calls [][]string
	empty := ""
	ok, missing, err := DependenciesSatisfied(context.Background(), t.TempDir(),
		"app-mobilephone/scrcpy", "5.1", splitDepsSeam(&calls, emergeScrcpyFull, &empty))
	if err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if !ok || len(missing) != 0 {
		t.Fatalf("ok=%v missing=%v: runtime-only packages must not block a build phase", ok, missing)
	}
	if len(calls) != 2 || !slices.Contains(calls[1], "--onlydeps-with-rdeps=n") {
		t.Fatalf("resolves = %v, want the full one then a build-only one", calls)
	}
}

func TestResolveDependencies_SplitsBuildAndRuntime(t *testing.T) {
	var calls [][]string
	build := emergeFluidsynthBuild
	answer, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
		"media-sound/fluidsynth", "2.6.4", ResolveScope{}, splitDepsSeam(&calls, emergeFluidsynthFull, &build))
	if err != nil {
		t.Fatalf("ResolveDependenciesIn: %v", err)
	}
	if !slices.Equal(answer.Build, []string{"dev-cpp/gcem-1.18.0"}) {
		t.Errorf("Build = %v, want only the DEPEND package", answer.Build)
	}
	if !slices.Equal(answer.Runtime, []string{"media-sound/fluid-soundfont-3.1-r4"}) {
		t.Errorf("Runtime = %v, want only the RDEPEND package", answer.Runtime)
	}
	if got := len(answer.All()); got != 2 {
		t.Errorf("All() has %d entries, want 2", got)
	}
	note := RuntimeOnlyNote(answer.Runtime)
	if !strings.Contains(note, "fluid-soundfont") || !strings.Contains(note, "run time") {
		t.Errorf("RuntimeOnlyNote = %q, want it to name the runtime package and its class", note)
	}
	if RuntimeOnlyNote(nil) != "" {
		t.Error("RuntimeOnlyNote(nil) must be empty")
	}
}

// An account in DEPEND is there for src_install's fowners, which fails with
// "invalid group" without it, so it stays a build dependency; one only in
// RDEPEND is runtime-only.
func TestResolveDependencies_AccountPackagesFollowTheirPhase(t *testing.T) {
	const account = "acct-user/obscura-0"
	full := emergeAcctInDepend + "[ebuild  N    ] net-vpn/obscura-1.188\n"
	inDepend, inRdepend := emergeAcctInDepend, ""
	for name, c := range map[string]struct {
		build          *string
		wantB, wantRun []string
	}{
		"DEPEND":  {&inDepend, []string{account}, nil},
		"RDEPEND": {&inRdepend, nil, []string{account}},
	} {
		var calls [][]string
		answer, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
			"net-vpn/obscura", "1.188", ResolveScope{}, splitDepsSeam(&calls, full, c.build))
		if err != nil {
			t.Fatalf("%s: ResolveDependenciesIn: %v", name, err)
		}
		if !slices.Equal(answer.Build, c.wantB) || !slices.Equal(answer.Runtime, c.wantRun) {
			t.Errorf("%s: answer = %+v, want Build %v and Runtime %v", name, answer, c.wantB, c.wantRun)
		}
	}
}

// A build-only resolve that cannot answer keeps the previous, conservative
// answer: everything the full resolve listed blocks the build.
func TestResolveDependencies_FailedBuildOnlyResolveIsConservative(t *testing.T) {
	var calls [][]string
	answer, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
		"media-sound/fluidsynth", "2.6.4", ResolveScope{}, splitDepsSeam(&calls, emergeFluidsynthFull, nil))
	if err != nil {
		t.Fatalf("ResolveDependenciesIn: %v", err)
	}
	if len(answer.Build) != 2 || len(answer.Runtime) != 0 {
		t.Errorf("answer = %+v, want both packages counted as build dependencies", answer)
	}
}

// A host that lacks nothing pays for one resolve only.
func TestResolveDependencies_NothingMissingRunsOneResolve(t *testing.T) {
	var calls [][]string
	_, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
		"media-plugins/gst-plugins-qt6", "1.29.2", ResolveScope{}, splitDepsSeam(&calls, emergeOnlyTheBump, nil))
	if err != nil {
		t.Fatalf("ResolveDependenciesIn: %v", err)
	}
	if len(calls) != 1 {
		t.Errorf("ran %d resolves, want 1", len(calls))
	}
}

// failingFullSeam fails the full resolve with output and answers the
// build-only one with build.
func failingFullSeam(output, build string) BuildDeps {
	return BuildDeps{
		ExecCommand: func(ctx context.Context, _ string, arg ...string) *exec.Cmd {
			if slices.Contains(arg, "--onlydeps") && slices.Contains(arg, "--onlydeps-with-rdeps=n") {
				return exec.CommandContext(ctx, "printf", "%s", build)
			}
			return exec.CommandContext(ctx, "sh", "-c", `printf '%s' "$1" >&2; exit 1`, "sh", output)
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
}

// A full resolve that fails on the run-time side does not block a build whose
// own dependencies resolve; the cause is kept for the log.
func TestResolveDependencies_FailedFullResolveFallsBackToBuildOnly(t *testing.T) {
	answer, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
		"net-vpn/obscura", "1.189", ResolveScope{}, failingFullSeam("emerge: a run-time atom is masked", ""))
	if err != nil {
		t.Fatalf("ResolveDependenciesIn: %v", err)
	}
	if len(answer.Build) != 0 || answer.RuntimeErr == nil {
		t.Errorf("answer = %+v, want no build dependency and the full resolve's cause", answer)
	}
}

// A target-implementation override reaches both resolves.
func TestResolveDependencies_TargetEnvReachesBothResolves(t *testing.T) {
	var cmds []*exec.Cmd
	deps := BuildDeps{
		ExecCommand: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			cmd := exec.CommandContext(ctx, "printf", "%s", emergeFluidsynthFull)
			cmds = append(cmds, cmd)
			return cmd
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
	const target = "PYTHON_SINGLE_TARGET=python3_14"
	if _, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
		"media-sound/fluidsynth", "2.6.4", ResolveScope{TargetEnv: []string{target}}, deps); err != nil {
		t.Fatalf("ResolveDependenciesIn: %v", err)
	}
	if len(cmds) != 2 {
		t.Fatalf("ran %d resolves, want 2", len(cmds))
	}
	for i, cmd := range cmds {
		if !slices.Contains(cmd.Env, target) {
			t.Errorf("resolve %d ran without %s", i, target)
		}
	}
}
