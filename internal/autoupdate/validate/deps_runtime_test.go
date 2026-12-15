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

func TestResolveDependencies_AccountPackagesNeverBlockTheBuild(t *testing.T) {
	var calls [][]string
	build := emergeAcctInDepend
	answer, err := ResolveDependenciesIn(context.Background(), t.TempDir(),
		"net-vpn/obscura", "1.188", ResolveScope{}, splitDepsSeam(&calls, emergeAcctInDepend+"[ebuild  N    ] net-vpn/obscura-1.188\n", &build))
	if err != nil {
		t.Fatalf("ResolveDependenciesIn: %v", err)
	}
	if len(answer.Build) != 0 || !slices.Equal(answer.Runtime, []string{"acct-user/obscura-0"}) {
		t.Errorf("answer = %+v, want the account package as runtime only", answer)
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
