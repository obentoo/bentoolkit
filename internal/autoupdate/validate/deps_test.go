package validate

// Authored for story 033, sub-task 6.1 — R5, R5.3, R6, R6.2.
//
// `countEntries` comes from archive_test.go and is reused, never reimplemented.
//
// THE FALSE-POSITIVE CLASS THE SOURCE PROTOCOL MISSES. `ebuild … configure`
// never installs dependencies. So a package whose build dependencies are simply
// absent from this host fails configure for a reason that has nothing to do with
// the bump — and without this pre-check the gate reports a confident FAILED
// about an ebuild that is fine. Over a whole-registry sweep that is not one
// wrong answer, it is a report nobody trusts.
//
// The answer is Portage's own, read-only and deterministic, rather than a guess
// parsed out of a build log. Measured (design M-D):
//
//	$ PORTAGE_REPOSITORIES="$(portageq repos_config /)
//	  [bentoo-staging]
//	  location = <staged>
//	  masters = gentoo bentoo" \
//	  emerge -p --quiet "=media-plugins/gst-plugins-qt6-1.29.2::bentoo-staging"
//	[ebuild  N    ] media-plugins/gst-plugins-qt6-1.29.2
//	EXIT=0
//
// Anything the pretend-run lists BEYOND the package under test is an unsatisfied
// dependency.
//
// WHY "NO FILE IS CREATED" IS ASSERTED. `emerge` does not inherit `ebuild`'s
// auto-append of PORTDIR_OVERLAY, so the staged tree has to be made visible
// somehow — and the obvious wrong implementation is to write a temporary
// repos.conf fragment into /etc/portage/repos.conf. That would pass any check
// that only looked at the ANSWER: it needs root on most hosts, it races every
// other bentoo process, and it leaves a file behind when the run is killed.
// PORTAGE_REPOSITORIES supplies the whole repository configuration as an
// environment VALUE, so nothing is written anywhere — and that is asserted, not
// assumed.
//
// This file pins `DependenciesSatisfied(ctx, stagedRoot, atom, version string,
// deps BuildDeps) (bool, []string, error)`, the signature design.md fixes.
//
// ORDERING NOTE FOR RUN MODE: design.md places `BuildDeps` in build.go
// (sub-task 7.1), but 6.1 is its FIRST consumer and group 6 precedes group 7.
// The type therefore lands with this sub-task; 7.1 then uses it rather than
// defining it. Only the seam fields this file reads are needed here:
// ExecCommand and LookPath.

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The two pretend-run outputs this sub-task classifies, in `emerge -p --quiet`'s
// own shape.
const (
	emergeOnlyTheBump = "[ebuild  N    ] media-plugins/gst-plugins-qt6-1.29.2\n"

	emergeWithMissingDeps = "[ebuild  N    ] media-libs/gst-plugins-base-1.29.2\n" +
		"[ebuild  N    ] dev-qt/qtbase-6.9.1\n" +
		"[ebuild  N    ] media-plugins/gst-plugins-qt6-1.29.2\n"
)

// depsSeam captures the pretend-run invocation and answers with a fixed output.
// The *exec.Cmd pointer is kept so the child ENVIRONMENT can be inspected after
// the call returns — the production code sets cmd.Env after this factory hands
// the command back, and the field is still populated once Run has finished.
type depsSeam struct {
	spawns int
	names  []string
	args   [][]string
	cmd    *exec.Cmd
}

func newDepsSeam(spy *depsSeam, output string, fail bool) BuildDeps {
	return BuildDeps{
		ExecCommand: func(ctx context.Context, name string, arg ...string) *exec.Cmd {
			spy.spawns++
			spy.names = append(spy.names, name)
			spy.args = append(spy.args, arg)
			var cmd *exec.Cmd
			if fail {
				cmd = exec.CommandContext(ctx, "false")
			} else {
				// printf writes the fixture to whatever stdout the production
				// code attached, exactly as emerge would.
				cmd = exec.CommandContext(ctx, "printf", "%s", output)
			}
			spy.cmd = cmd
			return cmd
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
}

// TestDependenciesSatisfied_OnlyTheBumpItselfIsSatisfied is the measured case:
// on the maintainer's host the gst bump listed only itself, and that is what
// "this host can answer the question" looks like.
func TestDependenciesSatisfied_OnlyTheBumpItselfIsSatisfied(t *testing.T) {
	spy := &depsSeam{}

	ok, missing, err := DependenciesSatisfied(context.Background(),
		t.TempDir(), "media-plugins/gst-plugins-qt6", "1.29.2", newDepsSeam(spy, emergeOnlyTheBump, false))

	if err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if !ok {
		t.Errorf("reported unsatisfied although the pretend run listed only the package under test; missing=%v", missing)
	}
	if len(missing) != 0 {
		t.Errorf("reported %v as missing; the package under test is not its own unsatisfied dependency", missing)
	}
	if spy.spawns != 1 {
		t.Errorf("spawned %d processes, want exactly 1 pretend run", spy.spawns)
	}
}

// TestDependenciesSatisfied_ExtraAtomsAreReportedByName is what makes the skip
// actionable. "Dependencies are missing" sends the operator to work out which;
// naming them turns the skip into an instruction.
func TestDependenciesSatisfied_ExtraAtomsAreReportedByName(t *testing.T) {
	spy := &depsSeam{}

	ok, missing, err := DependenciesSatisfied(context.Background(),
		t.TempDir(), "media-plugins/gst-plugins-qt6", "1.29.2", newDepsSeam(spy, emergeWithMissingDeps, false))

	if err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if ok {
		t.Fatal("reported satisfied although the pretend run listed two packages beyond the one under test")
	}

	joined := strings.Join(missing, " ")
	for _, want := range []string{"media-libs/gst-plugins-base", "dev-qt/qtbase"} {
		if !strings.Contains(joined, want) {
			t.Errorf("the unsatisfied list %v does not name %q", missing, want)
		}
	}
	if strings.Contains(joined, "media-plugins/gst-plugins-qt6") {
		t.Errorf("the unsatisfied list %v includes the package under test; it is the subject of the question, not an answer to it", missing)
	}
}

// TestDependenciesSatisfied_NonZeroExitIsUndeterminedNotUnsatisfied is R5.3 and
// R6.2 together, and the distinction is the whole story in miniature: "Portage
// says a dependency is missing" and "Portage could not be asked" are different
// answers. Both make the caller SKIP, and only one of them is about the bump.
//
// The error is returned so the caller can name the right reason; ok is false so
// no build starts on an unanswered question.
func TestDependenciesSatisfied_NonZeroExitIsUndeterminedNotUnsatisfied(t *testing.T) {
	spy := &depsSeam{}

	ok, missing, err := DependenciesSatisfied(context.Background(),
		t.TempDir(), "media-plugins/gst-plugins-qt6", "1.29.2", newDepsSeam(spy, "", true))

	if err == nil {
		t.Fatal("a failed pretend run returned no error; the caller cannot then tell 'a dependency is missing' from 'I could not ask'")
	}
	if ok {
		t.Error("reported satisfied from a pretend run that failed; a build must not start on an unanswered question")
	}
	if len(missing) != 0 {
		t.Errorf("returned %v as unsatisfied atoms from a run that produced no usable output; that is a claim, not a measurement", missing)
	}
}

// TestDependenciesSatisfied_ComposesPortageRepositoriesInTheChildEnvironment
// pins HOW the staged tree is made visible. emerge does not inherit ebuild's
// auto-append, and PORTAGE_REPOSITORIES is the way that needs no file.
func TestDependenciesSatisfied_ComposesPortageRepositoriesInTheChildEnvironment(t *testing.T) {
	spy := &depsSeam{}
	staged := t.TempDir()

	if _, _, err := DependenciesSatisfied(context.Background(),
		staged, "media-plugins/gst-plugins-qt6", "1.29.2", newDepsSeam(spy, emergeOnlyTheBump, false)); err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}

	if spy.cmd == nil {
		t.Fatal("no command was captured")
	}
	if spy.cmd.Env == nil {
		t.Fatal("cmd.Env was never set, so the child inherits the operator's shell and cannot see the staged tree at all")
	}

	var repos string
	for _, kv := range spy.cmd.Env {
		if strings.HasPrefix(kv, "PORTAGE_REPOSITORIES=") {
			repos = strings.TrimPrefix(kv, "PORTAGE_REPOSITORIES=")
		}
	}
	if repos == "" {
		t.Fatalf("PORTAGE_REPOSITORIES is absent from the child environment: %v", spy.cmd.Env)
	}
	if !strings.Contains(repos, staged) {
		t.Errorf("PORTAGE_REPOSITORIES does not name the staged tree %q:\n%s", staged, repos)
	}
	if !strings.Contains(repos, "location") {
		t.Errorf("PORTAGE_REPOSITORIES carries no location line; Portage cannot resolve the staged repo:\n%s", repos)
	}

	// And the pretend run is a PRETEND run, scoped to the exact version in the
	// staged repo. `emerge` without -p installs.
	args := strings.Join(spy.args[0], " ")
	if !strings.Contains(args, "-p") && !strings.Contains(args, "--pretend") {
		t.Errorf("the emerge invocation %q is not a pretend run; this function must never install anything", args)
	}
	if !strings.Contains(args, "media-plugins/gst-plugins-qt6-1.29.2") {
		t.Errorf("the emerge invocation %q does not name the exact version under test", args)
	}
}

// TestDependenciesSatisfied_WritesNoFileAnywhere is the assertion that rules out
// the obvious wrong implementation. A temporary repos.conf fragment would
// produce the same answer, need root on most hosts, race every concurrent
// bentoo process, and survive a killed run.
func TestDependenciesSatisfied_WritesNoFileAnywhere(t *testing.T) {
	spy := &depsSeam{}
	staged := t.TempDir()

	// A watched, empty working directory: a relative path written by mistake
	// lands here.
	work := t.TempDir()
	t.Chdir(work)

	// And a watched TMPDIR, so an os.MkdirTemp/CreateTemp is visible too.
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)

	stagedBefore := countEntries(t, staged)

	if _, _, err := DependenciesSatisfied(context.Background(),
		staged, "media-plugins/gst-plugins-qt6", "1.29.2", newDepsSeam(spy, emergeOnlyTheBump, false)); err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}

	if got := countEntries(t, work); got != 0 {
		entries, _ := os.ReadDir(work)
		var names []string
		for _, e := range entries {
			names = append(names, filepath.Join(work, e.Name()))
		}
		t.Errorf("the pretend run wrote %v into the working directory; the repository configuration travels in the environment, not in a file", names)
	}
	if got := countEntries(t, tmp); got != 0 {
		t.Errorf("the pretend run left %d entries under TMPDIR; nothing is written anywhere (design M-D)", got)
	}
	if got := countEntries(t, staged); got != stagedBefore {
		t.Errorf("the pretend run modified the staged tree: %d entries before, %d after", stagedBefore, got)
	}
}

// TestDependenciesSatisfied_AsksNoQuestionWhenEmergeIsAbsent keeps a host
// without Portage from producing a confident answer. `emerge` missing is not
// "no dependencies are missing".
func TestDependenciesSatisfied_AsksNoQuestionWhenEmergeIsAbsent(t *testing.T) {
	spy := &depsSeam{}
	deps := newDepsSeam(spy, emergeOnlyTheBump, false)
	deps.LookPath = func(string) (string, error) { return "", os.ErrNotExist }

	ok, _, err := DependenciesSatisfied(context.Background(),
		t.TempDir(), "media-plugins/gst-plugins-qt6", "1.29.2", deps)

	if err == nil {
		t.Fatal("a host without emerge returned no error; the caller would read the answer as 'nothing is missing'")
	}
	if ok {
		t.Error("reported satisfied on a host where the question could not be asked")
	}
	if spy.spawns != 0 {
		t.Errorf("spawned %d processes although the binary lookup failed", spy.spawns)
	}
}

// TestDependenciesSatisfied_SuffixedKeyPinsTheCleanAtom is story 040's R5.1 at
// the resolver: the atom pinned in `emerge -p` derives from the suffix-stripped
// key. `=app-editors/zed-bin@preview-1.17.0::…` names a package that exists in
// no repository — the staged tree holds the CLEAN package — so the pretend run
// would fail on every suffixed registry entry, one gate after the manifest step.
func TestDependenciesSatisfied_SuffixedKeyPinsTheCleanAtom(t *testing.T) {
	stagedRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(stagedRoot, "profiles"), 0o755); err != nil {
		t.Fatalf("laying out the staged tree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stagedRoot, "profiles", "repo_name"), []byte("zed-preview-line\n"), 0o644); err != nil {
		t.Fatalf("writing the staged repo_name: %v", err)
	}

	spy := &depsSeam{}
	deps := newDepsSeam(spy, "[ebuild  N    ] app-editors/zed-bin-1.17.0\n", false)

	ok, missing, err := DependenciesSatisfied(context.Background(), stagedRoot, "app-editors/zed-bin@preview", "1.17.0", deps)
	if err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if spy.spawns != 1 || len(spy.args) != 1 || len(spy.args[0]) == 0 {
		t.Fatalf("expected exactly one emerge invocation, got %d (%v)", spy.spawns, spy.args)
	}

	spec := spy.args[0][len(spy.args[0])-1]
	const want = "=app-editors/zed-bin-1.17.0::zed-preview-line"
	if spec != want {
		t.Errorf("the pretend run pinned %q, want %q; the `::` qualifier keeps the WRITER's repository "+
			"name while the atom itself must be the clean package Portage can resolve", spec, want)
	}
	if !ok || len(missing) != 0 {
		t.Errorf("ok=%v missing=%v; a pretend run listing only the bump itself is a satisfied host, and "+
			"the bump has to be recognised under its CLEAN atom to be subtracted from the merge list", ok, missing)
	}
}

// TestDependenciesSatisfied_SuffixedKeyFallbackRecomputesTheWriterName is story
// 040's R5.4 on the reading side: a staged tree with no profiles/repo_name file
// answers the SAME name Stage would have written — derived from the full key,
// suffix included — or the writer and the fallback silently diverge and the `::`
// qualifier points at a repository nothing registered. A regression pin (the
// suffixed pkg already feeds both today); task 4.1's mutation ledger proves it.
func TestDependenciesSatisfied_SuffixedKeyFallbackRecomputesTheWriterName(t *testing.T) {
	stagedRoot := t.TempDir() // no profiles/repo_name: the fallback answers

	spy := &depsSeam{}
	deps := newDepsSeam(spy, "[ebuild  N    ] app-editors/zed-bin-1.17.0\n", false)

	if _, _, err := DependenciesSatisfied(context.Background(), stagedRoot, "app-editors/zed-bin@preview", "1.17.0", deps); err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if spy.spawns != 1 || len(spy.args) != 1 || len(spy.args[0]) == 0 {
		t.Fatalf("expected exactly one emerge invocation, got %d (%v)", spy.spawns, spy.args)
	}

	spec := spy.args[0][len(spy.args[0])-1]
	want := "=app-editors/zed-bin-1.17.0::" + stagedRepoName("zed-bin@preview", "1.17.0")
	if spec != want {
		t.Errorf("the fallback pinned %q, want %q; stagedRepoNameAt's recomputation must use the same "+
			"suffixed package the writer used, or a tree missing its repo_name file resolves under a name "+
			"Stage never wrote", spec, want)
	}
}

// TestUnsatisfiedFrom_AReinstallIsNotMissing pins #338 item 5: libcbor 0.15.0
// moves its subslot, so the pretend resolve rebuilds the installed
// dev-libs/libfido2 bound with `:=`. A reinstall (`r`, `R`) names a package the
// host already holds; only a real install (`N` here) is missing.
func TestUnsatisfiedFrom_AReinstallIsNotMissing(t *testing.T) {
	out := "[ebuild     U  ] dev-libs/libcbor-0.15.0::bentoo-staged [0.14.1::bentoo]\n" +
		"[ebuild  rR    ] dev-libs/libfido2-1.17.0::gentoo\n" +
		"[ebuild   R    ] app-misc/same-1.0::gentoo\n" +
		"[ebuild  N     ] dev-libs/really-missing-2.0::gentoo\n"

	got := unsatisfiedFrom(out, "dev-libs/libcbor")
	if len(got) != 1 || got[0] != "dev-libs/really-missing-2.0::gentoo" {
		t.Errorf("unsatisfied = %v, want only dev-libs/really-missing-2.0::gentoo", got)
	}
}

// TestDependenciesSatisfied_AsksForBuildDependenciesOnly pins the resolve to
// DEPEND/BDEPEND. Without --onlydeps-with-rdeps=n a run-time-only atom
// (acct-group/obscura in net-vpn/obscura's RDEPEND, 2026-12-18) blocked the
// build gates of a package whose build dependencies were all present.
func TestDependenciesSatisfied_AsksForBuildDependenciesOnly(t *testing.T) {
	spy := &depsSeam{}

	if _, _, err := DependenciesSatisfied(context.Background(),
		t.TempDir(), "net-vpn/obscura", "1.189_p20261216", newDepsSeam(spy, "", false)); err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if len(spy.args) != 1 {
		t.Fatalf("spawned %d pretend runs, want 1", len(spy.args))
	}
	args := strings.Join(spy.args[0], " ")
	for _, want := range []string{"-p", "--onlydeps", "--onlydeps-with-rdeps=n"} {
		if !strings.Contains(" "+args+" ", " "+want+" ") {
			t.Errorf("emerge %s: missing %s", args, want)
		}
	}
}
