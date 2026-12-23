package validate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// ErrDependenciesUndetermined reports that this host could not be ASKED whether
// a candidate's build dependencies are satisfied — Portage is absent, the
// staged tree is not there, the resolve failed or timed out.
//
// IT IS A DIFFERENT ANSWER FROM "a dependency is missing", and the difference is
// the reason this sentinel exists. Both make the caller skip the build gates
// but only one of them can name an atom to install. A caller that
// read a bare false as "something is missing" would print a skip blaming a
// dependency nobody has evidence for; errors.Is against this sentinel is how it
// tells the two apart, and it survives a reworded message the way a
// strings.Contains on the text would not.
var ErrDependenciesUndetermined = errors.New("whether the build dependencies are satisfied could not be determined")

// portageRepositoriesVar is the environment variable carrying a whole
// repository configuration as a VALUE. It is the mechanism that lets the staged
// tree be made visible without writing a repos.conf fragment anywhere: see
// DependenciesSatisfied.
const portageRepositoriesVar = "PORTAGE_REPOSITORIES"

// portageRepoConfigPaths are the two locations Portage reads repository
// configuration from when portageRepositoriesVar is unset, IN THE ORDER PORTAGE
// READS THEM — the distribution's defaults first, the host's own second, so the
// host's values win. They are portage.const's GLOBAL_CONFIG_PATH and
// USER_CONFIG_PATH; either may be a file or a directory of files.
var portageRepoConfigPaths = []string{
	"/usr/share/portage/config/repos.conf",
	"/etc/portage/repos.conf",
}

// installActions are the merge-list tags that mean "this package would be
// installed". Every other tag is deliberately ignored: `nomerge` names a package
// that is ALREADY installed (so it satisfies a dependency rather than missing
// one), and `uninstall` and `blocks` are not installs at all. Counting a nomerge
// as unsatisfied would skip a gate this host could perfectly well have run.
var installActions = map[string]bool{"ebuild": true, "binary": true}

// depsResolveTimeout bounds one pretend resolve.
//
// Generous on purpose, and for the opposite reason to a UI timeout: `emerge -p`
// on a cold metadata cache spends minutes regenerating it before it can answer
// anything, and a bound that fired there would report UNDETERMINED for a host
// that could in fact answer — quietly turning a slow machine into a machine
// whose bumps are never really validated. This exists for the resolve that never
// returns at all, not to keep the gate snappy.
const depsResolveTimeout = 5 * time.Minute

// BuildDeps is the set of process- and host-level seams the build gates run
// through, injected as functions so that every branch — the tool is missing, the
// resolve failed, the host cannot isolate — stays reachable in a test on a host
// where the real thing behaves the other way. It is declared here, not beside
// RunBuildGates in build.go, because DependenciesSatisfied was its first consumer.
//
// Every field may be nil, and nil means "use the real thing". Each consumer
// normalises what it reads (see commandFactory and binaryLookup), so a caller
// that needs no substitution passes BuildDeps{}, and a nil seam can never reach
// a call site and panic there.
type BuildDeps struct {
	// ExecCommand builds a command whose output this package CAPTURES, in the
	// shape the rest of the repository already uses for an exec seam. It
	// defaults to the package-level execCommand of archive.go.
	ExecCommand func(ctx context.Context, name string, arg ...string) *exec.Cmd

	// RunAttached executes a command and returns its combined output. It is the
	// seam the compile gate needs rather than this one: a long build is streamed
	// and the caller keeps the transcript, which is a different relationship with
	// the child process than "collect stdout and parse it".
	RunAttached func(cmd *exec.Cmd) ([]byte, error)

	// LookPath answers "is this tool installed at all". It is separate from
	// ExecCommand so the absent-binary branch stays reachable in a test on a host
	// that does have Portage — which is every host this is developed on. It
	// defaults to the package-level lookPath of pkgcheck.go.
	LookPath func(name string) (string, error)

	// IsolationProbe measures whether this process can create a network
	// namespace, returning the answer and, when it is no, the reason. It defaults
	// to ProbeIsolation and is consumed by the compile gate.
	IsolationProbe func() (bool, string)

	// SandboxProbe answers whether the bubblewrap sandbox can run here, and
	// why not. It defaults to ProbeHostSandbox and is read only when a
	// BuildRequest asks for HostSandbox.
	SandboxProbe func() (bool, string)

	// KeepSources, when set, takes over the source tree of a sandboxed build
	// that ran and failed, which is otherwise deleted with the sandbox. dir is
	// the package's work directory (${WORKDIR}), cleared of every link that
	// leads out of it; discard deletes the whole build tree and is the callee's
	// to call, once dir was read. A build that passed, was interrupted or
	// unpacked nothing hands over nothing.
	KeepSources func(dir string, discard func())
}

// commandFactory is the command builder a call must use: the injected seam when
// there is one, otherwise this package's production seam.
func (d BuildDeps) commandFactory() func(ctx context.Context, name string, arg ...string) *exec.Cmd {
	if d.ExecCommand != nil {
		return d.ExecCommand
	}
	return execCommand
}

// binaryLookup is the PATH lookup a call must use, normalised the same way and
// for the same reason as commandFactory.
func (d BuildDeps) binaryLookup() func(name string) (string, error) {
	if d.LookPath != nil {
		return d.LookPath
	}
	return lookPath
}

// isolationProbe is the isolation measurement a build must use, normalised the
// same way again — and the reason it is a seam at all is that BOTH answers are
// unreachable on any single host: the maintainer's machine is denied a network
// namespace, and a machine that is granted one can never exercise
// the label the other produces.
//
// Its default is validate.ProbeIsolation, the same probe the compile gate is
// measured with, so the label a build gate prints and the label the applier
// prints cannot come to disagree about this host.
func (d BuildDeps) isolationProbe() func() (bool, string) {
	if d.IsolationProbe != nil {
		return d.IsolationProbe
	}
	return ProbeIsolation
}

// sandboxProbe is the sandbox measurement a build must use, normalised like
// isolationProbe.
func (d BuildDeps) sandboxProbe() func() (bool, string) {
	if d.SandboxProbe != nil {
		return d.SandboxProbe
	}
	return ProbeHostSandbox
}

// attachedRunner is the runner a build must use, normalised the same way again.
//
// Its default is exactly cmd.CombinedOutput, which is the applier's own default
// for the compile it already runs: the log a failed gate retains is therefore
// byte-identical to the one that shipped before this package existed. A caller
// that has to stream the child to a real terminal — a privileged build prompting
// for a password cannot have its stdout captured into a pipe — substitutes its
// own and hands back the transcript.
func (d BuildDeps) attachedRunner() func(cmd *exec.Cmd) ([]byte, error) {
	if d.RunAttached != nil {
		return d.RunAttached
	}
	return func(cmd *exec.Cmd) ([]byte, error) { return cmd.CombinedOutput() }
}

// DependenciesSatisfied asks Portage whether this host could build the staged
// candidate at all, and reports every package it would have to install first.
//
// `ebuild … configure` NEVER INSTALLS DEPENDENCIES, so a bump whose build
// dependencies are absent here would fail configure for a reason unrelated to
// the bump. Asking Portage first — a read-only `emerge -p` of the atom pinned
// with `=` and a `::` qualifier — separates "the bump is broken" from "this host
// cannot build it". Anything the pretend run lists BEYOND the package under test
// is a dependency this host lacks.
//
//	err == nil, ok == true           — satisfied; the build gates may run.
//	err == nil, ok == false, missing — unsatisfied; the caller skips every build
//	                                   gate and NAMES these atoms.
//	err != nil                       — UNDETERMINED; the caller skips but names
//	                                   nothing (missing is nil on any error).
//
// The staged repository is supplied as a PORTAGE_REPOSITORIES value, never as a
// repos.conf fragment (root, racing runs, a leftover after a kill): nothing is
// written anywhere.
func DependenciesSatisfied(ctx context.Context, stagedRoot, atom, version string, deps BuildDeps) (ok bool, missing []string, err error) {
	return DependenciesSatisfiedIn(ctx, stagedRoot, atom, version, ResolveScope{}, deps)
}

// ResolveScope widens a pretend resolve beyond this host's repositories and the
// candidate's own staged tree. The zero value widens nothing.
type ResolveScope struct {
	// Siblings is the run's siblings repository (see StageSiblings), registered
	// at siblingsPriority so an exact-version dependency on another candidate of
	// the same run resolves. A listed sibling is marked with siblingNote.
	Siblings Siblings

	// CooldownHeld are the category/package-version strings the overlay's
	// cooldown block masks. They are overlay versions waiting for time, not
	// broken ones, so a listed one is marked with cooldownNote, and a resolve
	// that failed only because one of them is masked is an answer — the host
	// lacks it — rather than an undetermined failure.
	CooldownHeld map[string]bool

	// TargetEnv are USE_EXPAND assignments (PYTHON_SINGLE_TARGET=python3_14)
	// the resolve runs with, appended after everything else so they win. Set
	// only when the overlay's target policy refused the candidate on a gap its
	// published versions share: the resolve then answers for the newest
	// implementation the candidate does offer, the one the build will use.
	TargetEnv []string
}

// DependenciesSatisfiedIn is DependenciesSatisfied with the resolve widened by
// scope.
//
// Only BUILD-time dependencies decide ok and are returned as missing: see
// DependencyAnswer for why a package only needed at run time never blocks a
// build phase. A caller asking whether the candidate could be INSTALLED reads
// ResolveDependenciesIn instead.
func DependenciesSatisfiedIn(ctx context.Context, stagedRoot, atom, version string, scope ResolveScope, deps BuildDeps) (ok bool, missing []string, err error) {
	answer, err := ResolveDependenciesIn(ctx, stagedRoot, atom, version, scope, deps)
	if err != nil {
		return false, nil, err
	}
	return len(answer.Build) == 0, answer.Build, nil
}

// DependencyAnswer is what this host lacks for a candidate, split by the phase
// that needs it.
//
// The build gates run `ebuild … configure/compile/install`, which installs
// nothing into the live system and never executes the package, so only
// DEPEND and BDEPEND have to be present for them: RDEPEND and PDEPEND matter
// when the package is merged and run, which no gate does. Lumping the two
// together made a bump WAIT for a runtime-only package it could have been
// built without (net-vpn/obscura on acct-group/obscura, app-mobilephone/scrcpy
// on android-tools and android-udev-rules, 2026-12-15).
type DependencyAnswer struct {
	// Build is what a build phase needs and this host lacks: the candidate's
	// DEPEND/BDEPEND closure. An account package listed there stays: src_install
	// may chown to it, so only the shallower depths go without
	// (OnlyAccountsMissing).
	Build []string
	// Runtime is what only installing the candidate would add on top of Build:
	// its RDEPEND/PDEPEND closure.
	Runtime []string
	// RuntimeErr is set when only the build-time closure could be resolved:
	// Runtime is then unknown, not empty.
	RuntimeErr error
}

// All is every package an install of the candidate would pull, build ones
// first.
func (a DependencyAnswer) All() []string {
	return append(slices.Clone(a.Build), a.Runtime...)
}

// ResolveDependenciesIn asks Portage what this host lacks to build and to
// install the staged candidate, in the same contract as DependenciesSatisfied:
// a non-nil error wraps ErrDependenciesUndetermined and the answer is empty.
func ResolveDependenciesIn(ctx context.Context, stagedRoot, atom, version string, scope ResolveScope, deps BuildDeps) (DependencyAnswer, error) {
	answer, err := unsatisfiedDependencies(ctx, stagedRoot, atom, version, scope, deps)
	if err != nil {
		// The sentinel is applied HERE, at the single boundary, rather than at
		// each return inside the body — the same shape, for the same reason, as
		// Stage and ErrStageUnpreparable. It leaves no site where a future
		// failure path can forget to say "undetermined", and the wrapped cause
		// keeps its own words for the operator who has to fix it.
		return DependencyAnswer{}, fmt.Errorf("%w: %w", ErrDependenciesUndetermined, err)
	}
	return answer, nil
}

// RuntimeOnlyNote is the clause a build-dependency message appends to name
// what the host also lacks only at run time, so an operator reading the skip
// sees the whole list and which part of it blocked the build. It is "" when
// runtime is empty.
func RuntimeOnlyNote(runtime []string) string {
	if len(runtime) == 0 {
		return ""
	}
	return " (also missing, but needed only at run time and not for a build phase: " + strings.Join(runtime, ", ") + ")"
}

// buildOnlyResolveArgs narrow a pretend resolve to the candidate's build-time
// dependencies: --onlydeps leaves the candidate itself out, and
// --onlydeps-with-rdeps=n drops its RDEPEND/PDEPEND (emerge(1)). The packages
// those dependencies need at run time are still pulled, as they must be: a
// build tool has to be runnable.
var buildOnlyResolveArgs = []string{"--onlydeps", "--onlydeps-with-rdeps=n"}

// classifyDependencies splits the full resolve's answer into Build and
// Runtime. build is the build-only resolve's answer, and buildErr its failure:
// when that resolve could not answer, everything the full one listed is
// treated as needed for the build, the answer this function gave before the
// split existed, so an unanswered narrowing can only cost a skip.
func classifyDependencies(full, build []string, buildErr error) DependencyAnswer {
	if buildErr != nil {
		build = full
	}
	needed := make(map[string]bool, len(build))
	var answer DependencyAnswer
	for _, entry := range build {
		needed[entry] = true
		answer.Build = append(answer.Build, entry)
	}
	for _, entry := range full {
		if !needed[entry] {
			answer.Runtime = append(answer.Runtime, entry)
		}
	}
	return answer
}

// unsatisfiedDependencies is DependenciesSatisfied's body, minus the sentinel.
// It reports causes in their own words, and DependenciesSatisfied is its only
// caller.
func unsatisfiedDependencies(ctx context.Context, stagedRoot, atom, version string, scope ResolveScope, deps BuildDeps) (DependencyAnswer, error) {
	stagedRoot = strings.TrimSpace(stagedRoot)
	atom = strings.TrimSpace(atom)
	version = strings.TrimSpace(version)

	// The atom is split before anything else because the split is also the
	// validator: a malformed atom must fail as a malformed atom, not as an
	// `emerge` invocation that means something unintended. It is split TWICE,
	// because a registry key has two roles here. splitContentAtom
	// answers role B: the atom PINNED in the pretend run, which must be the
	// suffix-stripped category/package — "=cat/pkg@label-1.0::repo" names a
	// package that exists in no repository, the staged tree included, since
	// Stage writes its content clean. splitStagedAtom answers role A: the
	// SUFFIXED package the staged repository's NAME was written from,
	// which stagedRepoNameAt's recomputing fallback must be handed too, or a
	// tree missing its repo_name file resolves under a name Stage never wrote.
	category, pkg, err := splitContentAtom(atom)
	if err != nil {
		return DependencyAnswer{}, err
	}
	_, suffixedPkg, err := splitStagedAtom(atom)
	if err != nil {
		return DependencyAnswer{}, err
	}
	// The clean spelling of the key, for the two places Portage has to
	// recognise the candidate by: the pinned spec below and the subtraction of
	// the bump itself from the merge list. The error messages keep naming the
	// full key — the operator knows the bump by its registry spelling.
	cleanAtom := category + "/" + pkg
	if version == "" {
		return DependencyAnswer{}, fmt.Errorf("resolving %s: no version given, so no exact atom can be pinned for the pretend run", atom)
	}
	if stagedRoot == "" {
		return DependencyAnswer{}, fmt.Errorf("resolving %s-%s: no staged tree given for Portage to resolve the candidate from", atom, version)
	}
	// Checked up front so a staged tree that was never built fails by name here,
	// instead of as an opaque non-zero exit from a resolver that could not find
	// the repository it was told about.
	info, err := os.Stat(stagedRoot)
	if err != nil {
		return DependencyAnswer{}, fmt.Errorf("reading the staged tree %s: %w", stagedRoot, err)
	}
	if !info.IsDir() {
		return DependencyAnswer{}, fmt.Errorf("the staged tree %s is not a directory", stagedRoot)
	}

	// A host with no Portage produces NO ANSWER, never a cheerful one. Without
	// this the absent binary would surface as a failed run, which is the same
	// outcome but a worse sentence for the operator to read.
	if _, err := deps.binaryLookup()("emerge"); err != nil {
		return DependencyAnswer{}, fmt.Errorf("emerge was not found on PATH, so no dependency resolve is possible on this host: %w", err)
	}

	repoName := stagedRepoNameAt(stagedRoot, suffixedPkg, version)
	repositories, err := composePortageRepositories(stagedRoot, repoName, scope.Siblings)
	if err != nil {
		return DependencyAnswer{}, err
	}

	spec := "=" + cleanAtom + "-" + version + "::" + repoName
	r := pretendResolve{spec: spec, atom: cleanAtom, repositories: repositories, scope: scope, deps: deps}
	full, err := r.run(ctx)
	if err != nil {
		return r.buildOnlyAnswer(ctx, err)
	}
	if len(full) == 0 {
		return DependencyAnswer{}, nil
	}
	// Something is missing: ask again for the build-time closure alone, so a
	// package only needed at run time can be told apart (DependencyAnswer).
	// Only now, so a host that lacks nothing still costs one resolve.
	build, buildErr := r.run(ctx, buildOnlyResolveArgs...)
	return classifyDependencies(full, build, buildErr), nil
}

// buildOnlyAnswer is the answer when the full resolve failed with fullErr. Its
// cause may lie on the run-time side alone (a masked RDEPEND), which must not
// block a build phase, so the build-time closure is asked for on its own and
// fullErr is kept as RuntimeErr. Two causes are the candidate's own defect,
// whichever side they are on, and stay an error: a refused REQUIRED_USE and a
// dependency no ebuild anywhere satisfies.
func (r pretendResolve) buildOnlyAnswer(ctx context.Context, fullErr error) (DependencyAnswer, error) {
	var requiredUse *RequiredUseError
	var unsatisfiable *UnsatisfiableDependencyError
	if errors.As(fullErr, &requiredUse) || errors.As(fullErr, &unsatisfiable) {
		return DependencyAnswer{}, fullErr
	}
	build, err := r.run(ctx, buildOnlyResolveArgs...)
	if err != nil {
		return DependencyAnswer{}, fullErr
	}
	answer := classifyDependencies(build, build, nil)
	answer.RuntimeErr = fullErr
	return answer, nil
}

// pretendResolve is one candidate's `emerge -p` question, asked once for
// everything an install needs and once for the build-time closure.
type pretendResolve struct {
	spec, atom   string
	repositories string
	scope        ResolveScope
	deps         BuildDeps
}

// run performs one pretend resolve with extra emerge arguments and returns
// the packages this host lacks, or the cause when the resolve did not answer.
func (r pretendResolve) run(ctx context.Context, extra ...string) ([]string, error) {
	spec, cleanAtom, scope := r.spec, r.atom, r.scope
	ctx, cancel := context.WithTimeout(ctx, depsResolveTimeout)
	defer cancel()

	// --color=n because the merge list is PARSED here: escape sequences around
	// the atoms would make the answer depend on whether stdout looked like a
	// terminal to Portage.
	args := append([]string{"-p", "--quiet", "--color=n"}, extra...)
	cmd := r.deps.commandFactory()(ctx, "emerge", append(args, spec)...)
	// The build's own signing opt-out, so the resolve answers for the USE the
	// build will use (see WithSigningDisabled).
	cmd.Env = WithSigningDisabled(append(os.Environ(), portageRepositoriesVar+"="+r.repositories))
	cmd.Env = append(cmd.Env, scope.TargetEnv...)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		if rue := requiredUseFailure(stdout.String()+"\n"+stderr.String(), cleanAtom); rue != nil {
			rue.cause = err
			return nil, fmt.Errorf("the pretend resolve of %s failed: %w", spec, rue)
		}
		// No ebuild anywhere satisfies one of the candidate's own dependencies:
		// a defect of the candidate, not of this host.
		if atom, found := unsatisfiableDependency(stdout.String()+"\n"+stderr.String(), cleanAtom); found {
			return nil, fmt.Errorf("the pretend resolve of %s failed: %w", spec, newUnsatisfiableDependencyError(atom, scope.Siblings, err))
		}
		// A block is an answer, not a failure to ask: the host cannot build the
		// bump until the named package is out of the way.
		if blockers := blockersFrom(stdout.String()+"\n"+stderr.String(), cleanAtom); len(blockers) > 0 {
			return blockers, nil
		}
		// So is a slot conflict with an installed package that pins the
		// candidate's previous version: that package has to be bumped with it.
		if pins := installedPinsFrom(stdout.String()+"\n"+stderr.String(), cleanAtom); len(pins) > 0 {
			return pins, nil
		}
		// Masked by the overlay's cooldown alone is an answer too: the version
		// exists and is fine, it is waiting for time. Only on a host that does not
		// unmask cooldown.unmask is it a resolve failure at all.
		if held := cooldownMaskedFrom(stdout.String()+"\n"+stderr.String(), scope.CooldownHeld); len(held) > 0 {
			return held, nil
		}
		return nil, fmt.Errorf("the pretend resolve of %s failed%s: %w", spec, diagnostic(stderr.String()), err)
	}
	// The CLEAN atom, matching the spec above: emerge's merge list names the
	// package as Portage knows it, so the bump subtracts itself from the list
	// only under its clean spelling — matched against the suffixed key, the
	// candidate would count as its own unsatisfied dependency.
	return annotateUnsatisfied(unsatisfiedFrom(stdout.String(), cleanAtom), scope), nil
}

// stagedRepoNameAt answers by what name Portage will know the staged tree.
//
// profiles/repo_name is authoritative because it is the file PORTAGE itself
// reads: a section header that named the repository something else would leave
// the `::` qualifier on the emerge command pointing at a repository nothing
// matches, and the resolve would fail for a reason no message would explain.
// Stage writes that file, so in production this always reads it; the derived
// fallback is Stage's own naming rule reused, so a tree without one still gets
// the name Stage would have given it.
func stagedRepoNameAt(stagedRoot, pkg, version string) string {
	raw, err := os.ReadFile(filepath.Join(stagedRoot, "profiles", "repo_name")) //nolint:gosec // the path is profiles/repo_name inside the staged tree the caller named
	if err == nil {
		if name := strings.TrimSpace(string(raw)); name != "" {
			return name
		}
	}
	return stagedRepoName(pkg, version)
}

// composePortageRepositories renders the value portageRepositoriesVar carries:
// this host's own repository configuration, plus one section for the staged
// tree.
func composePortageRepositories(stagedRoot, repoName string, siblings Siblings) (string, error) {
	cfg, err := hostReposConfig()
	if err != nil {
		return "", err
	}

	// Absolute, because a relative location in a repos.conf is resolved against a
	// working directory Portage never promised to be in.
	location, err := filepath.Abs(stagedRoot)
	if err != nil {
		return "", fmt.Errorf("resolving the staged tree path %s: %w", stagedRoot, err)
	}

	if cfg.has(repoName) {
		// Overwriting would silently point an existing repository at the staged
		// tree, which is a worse outcome than refusing to answer.
		return "", fmt.Errorf("this host already configures a repository named %q, so the staged tree at %s cannot be registered under that name", repoName, location)
	}
	cfg.set(repoName, "location", location)

	// The masters line is stage.go's own stagedMasters, taken apart
	// rather than retyped: the section written here and the layout.conf written
	// into the tree must not be able to name different masters.
	mastersKey, mastersValue, _ := strings.Cut(stagedMasters, "=")
	cfg.set(repoName, strings.TrimSpace(mastersKey), strings.TrimSpace(mastersValue))

	if siblings.Root != "" {
		name := siblings.Name()
		if cfg.has(name) {
			return "", fmt.Errorf("this host already configures a repository named %q, so the run's siblings at %s cannot be registered under that name", name, siblings.Root)
		}
		cfg.set(name, "location", siblings.Root)
		cfg.set(name, strings.TrimSpace(mastersKey), strings.TrimSpace(mastersValue))
		cfg.set(name, "priority", siblingsPriority)
	}

	return cfg.render(), nil
}

// hostReposConfig reads the repository configuration this host is running with.
//
// PORTAGE_REPOSITORIES REPLACES the file-based configuration rather than adding
// to it (portage/repository/config.py: load_repository_config reads the variable
// INSTEAD of the files whenever it is set). So the staged section cannot be
// handed over on its own — a value carrying only the staged tree would hide
// gentoo from the resolve, and every answer on every host would be "nothing can
// be built here".
//
// The same precedence is honoured rather than reimplemented: an environment that
// already sets the variable — a container, a chroot, a test harness — IS the
// configuration Portage would have used, so it is the base. Only when it is
// unset are the files read, in Portage's own order.
func hostReposConfig() (*reposConfig, error) {
	cfg := newReposConfig()

	if inherited := os.Getenv(portageRepositoriesVar); strings.TrimSpace(inherited) != "" {
		cfg.merge(inherited)
		return cfg, nil
	}

	for _, path := range portageRepoConfigPaths {
		if err := cfg.mergePath(path); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// reposConfig is a repos.conf held in the order it was read: section names in
// first-appearance order, each section's keys likewise, values last-assignment
// wins.
//
// The order is kept, rather than a map being rendered in whatever order Go feels
// like, so that two runs on one host compose byte-identical configurations. A
// resolve that differed run to run would be a resolve nobody could reproduce
// from a report.
type reposConfig struct {
	order    []string
	sections map[string]*reposSection
}

// reposSection is one [name] block: its keys, in first-appearance order, and
// their current values.
type reposSection struct {
	keys   []string
	values map[string]string
}

func newReposConfig() *reposConfig {
	return &reposConfig{sections: make(map[string]*reposSection)}
}

func (c *reposConfig) has(name string) bool {
	_, ok := c.sections[name]
	return ok
}

// ensure returns the named section, creating it — and recording where it first
// appeared — if this is the first time it has been seen.
func (c *reposConfig) ensure(name string) *reposSection {
	if section, ok := c.sections[name]; ok {
		return section
	}
	section := &reposSection{values: make(map[string]string)}
	c.sections[name] = section
	c.order = append(c.order, name)
	return section
}

// set assigns one key in one section, last assignment winning.
func (c *reposConfig) set(name, key, value string) {
	section := c.ensure(name)
	if _, seen := section.values[key]; !seen {
		section.keys = append(section.keys, key)
	}
	section.values[key] = value
}

// merge folds one repos.conf body into c with the semantics Portage's own parser
// has when it reads several files into one ConfigParser: a section seen again is
// EXTENDED, and a key seen again is OVERWRITTEN by the later file.
//
// It is a merge, not a concatenation, because Portage rejects a duplicate
// section within a single stream:
//
//	!!! Error while reading repo config file: While reading from
//	'<io.StringIO>' [line 24]: section 'gentoo' already exists
//
// and every host that has run `eselect repo` carries a second [gentoo] section
// in /etc/portage/repos.conf, so concatenating would report UNDETERMINED on the
// typical Gentoo host.
//
// The reader is deliberately narrow, like carriedLayout's: comments and lines it
// cannot read as a header, an assignment or a continuation are dropped, because
// they carry no repository configuration.
func (c *reposConfig) merge(body string) {
	section, key := "", ""

	for line := range strings.Lines(body) {
		trimmed := strings.TrimSpace(line)
		indented := strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")

		switch {
		case trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";"):
			continue

		case strings.HasPrefix(trimmed, "["):
			name, _, closed := strings.Cut(strings.TrimPrefix(trimmed, "["), "]")
			if !closed {
				continue
			}
			section, key = strings.TrimSpace(name), ""
			c.ensure(section)

		case section == "":
			// An assignment before any header is a line Portage's parser rejects
			// outright; carrying it forward would only move the rejection.
			continue

		case indented && key != "":
			// A value continued on an indented line. It is re-emitted indented so
			// the rendered config parses back to the same value, rather than to a
			// value plus a stray line.
			c.set(section, key, c.sections[section].values[key]+"\n    "+trimmed)

		default:
			name, value, assigned := strings.Cut(trimmed, "=")
			if !assigned {
				continue
			}
			key = strings.TrimSpace(name)
			c.set(section, key, strings.TrimSpace(value))
		}
	}
}

// mergePath folds one configured location into c. It may be a file or a
// directory of files, because Portage accepts either at both of its config
// paths.
//
// A location that does not exist is not an error: a host configured only through
// the other path is an ordinary host, and a host with no Portage at all was
// already refused by the binary lookup. A location that exists but cannot be
// READ is an error, because silently composing a configuration that is missing
// gentoo would turn a permission problem into a wrong answer about a bump.
func (c *reposConfig) mergePath(root string) error {
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil
		case err != nil:
			return fmt.Errorf("reading the Portage repository configuration %s: %w", path, err)
		case entry.IsDir():
			if path != root && skipReposConfEntry(entry.Name()) {
				return fs.SkipDir
			}
			return nil
		case skipReposConfEntry(entry.Name()):
			return nil
		default:
			return c.mergeFile(path)
		}
	})
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

// mergeFile folds one configuration file into c.
func (c *reposConfig) mergeFile(path string) error {
	raw, err := os.ReadFile(path) //nolint:gosec // the path comes from walking Portage's own configuration locations, not from input
	if err != nil {
		return fmt.Errorf("reading the Portage repository configuration %s: %w", path, err)
	}
	c.merge(string(raw))
	return nil
}

// skipReposConfEntry mirrors the filter Portage's own directory walk applies:
// a name beginning with "." or ending with "~" is not configuration.
//
// This is not tidiness. The maintainer's host carries
// /etc/portage/repos.conf/eselect-repo.conf~ — an eselect backup still declaring
// a [torbrowser] repository whose location has since been removed. Reading it
// would hand Portage a repository pointing at a directory that is not there, and
// the resolve would fail for a reason that has nothing to do with any bump.
func skipReposConfEntry(name string) bool {
	return strings.HasPrefix(name, ".") || strings.HasSuffix(name, "~")
}

// render writes the configuration back out as a single repos.conf stream, one
// section per name — which is the whole point of having merged them.
func (c *reposConfig) render() string {
	var body strings.Builder
	for _, name := range c.order {
		section := c.sections[name]
		body.WriteString("[" + name + "]\n")
		for _, key := range section.keys {
			body.WriteString(key + " = " + section.values[key] + "\n")
		}
		body.WriteString("\n")
	}
	return body.String()
}

// unsatisfiedFrom reads the packages an `emerge -p --quiet` run says it would
// install, minus the one under test — which is the subject of the question, not
// an answer to it.
//
// The listed order is kept: it is the order Portage would build them in, which
// is the order an operator installing them by hand wants.
func unsatisfiedFrom(out, atom string) []string {
	var unsatisfied []string
	for line := range strings.Lines(out) {
		spec, listed := listedPackage(line)
		if !listed || namesPackageUnderTest(spec, atom) {
			continue
		}
		unsatisfied = append(unsatisfied, spec)
	}
	return unsatisfied
}

// listedPackage reads one merge-list line — `[ebuild  N    ] cat/pkg-1.2.3` —
// and reports the package spec it names, if it names one that would be
// installed.
//
// Only the first field after the tag is taken: with --quiet a line may still
// carry USE flags and a download size after the atom, and none of that is part
// of the package's name.
//
// A reinstall is not an install: `r` (forced, as when the candidate changes
// its subslot and a consumer bound with `:=` must rebuild) and `R` (same
// version) name a package this host already holds. Counting one asked the
// operator to install dev-libs/libfido2 while it was installed, for a gate
// nothing on the host could ever satisfy.
func listedPackage(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, "[") {
		return "", false
	}
	tag, rest, closed := strings.Cut(strings.TrimPrefix(trimmed, "["), "]")
	if !closed {
		return "", false
	}

	action := strings.Fields(tag)
	if len(action) == 0 || !installActions[action[0]] {
		return "", false
	}
	// `r` beside a version change (`N`, `U`, `D`) is still an install: Portage
	// prints `[ebuild  r  U ]` for a dependency pinned by sub-slot that only a
	// newer version satisfies. Dropping it read libvirt-python 12.10.0, whose
	// libvirt 12.10.0 came only from the run's siblings, as satisfied, and the
	// bump was published with a dependency no published ebuild met.
	flags := strings.Join(action[1:], "")
	if strings.ContainsAny(flags, "rR") && !strings.ContainsAny(flags, "NUD") {
		return "", false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return "", false
	}
	return fields[0], true
}

// namesPackageUnderTest reports whether a listed spec names the package being
// validated, in any version and from any repository.
//
// ANY version, deliberately: a resolve may list a second slot or the installed
// version alongside the candidate, and none of those is a dependency this host
// is missing. The version is cut with Gentoo's own rule — the name ends at the
// last hyphen followed by a digit — so a sibling package whose name merely
// starts the same, media-plugins/gst-plugins-qt6-extra beside
// media-plugins/gst-plugins-qt6, is still reported.
func namesPackageUnderTest(spec, atom string) bool {
	name, _, _ := strings.Cut(spec, "::")
	if name == atom {
		return true
	}
	rest, prefixed := strings.CutPrefix(name, atom+"-")
	return prefixed && rest != "" && rest[0] >= '0' && rest[0] <= '9'
}

// requiredUseHeader opens the block in which emerge lists the REQUIRED_USE
// constraints the selected ebuild does not meet under this host's USE.
const requiredUseHeader = "The following REQUIRED_USE flag constraints are unsatisfied:"

// RequiredUseError is a pretend resolve that failed because an ebuild's
// REQUIRED_USE cannot be met with this host's USE: the candidate's own, or that
// of a dependency the resolve selected (media-gfx/zbar's introspection? ( gtk )
// under media-plugins/gst-plugins-zbar, 2026-12-13). It still wraps
// ErrDependenciesUndetermined through DependenciesSatisfied, so a caller that
// does not look for it keeps the old answer; one that does can tell it apart
// from a resolve that merely could not run.
type RequiredUseError struct {
	Constraints []string
	// Package is the category/package-version::repository whose REQUIRED_USE
	// emerge refused, empty when its output did not name one.
	Package string
	// Candidate reports that Package is the package under test rather than a
	// dependency of it.
	Candidate bool
	cause     error
}

func (e *RequiredUseError) Error() string {
	if e.Package == "" {
		return "REQUIRED_USE unsatisfied: " + strings.Join(e.Constraints, "; ")
	}
	return "REQUIRED_USE of " + e.Package + " unsatisfied: " + strings.Join(e.Constraints, "; ")
}

// requiredUseFailure reads a REQUIRED_USE refusal out of emerge's output, or
// returns nil when there is none. The refused package is the "- <cpv>::<repo>"
// line emerge prints after "The ebuild selected to satisfy ... has unmet
// requirements.", the last one before the constraint block; atom is the clean
// category/package under test.
func requiredUseFailure(output, atom string) *RequiredUseError {
	constraints := requiredUseConstraints(output)
	if len(constraints) == 0 {
		return nil
	}
	rue := &RequiredUseError{Constraints: constraints}
	before, _, _ := strings.Cut(output, requiredUseHeader)
	for _, line := range strings.Split(before, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if fields := strings.Fields(rest); ok && len(fields) > 0 && strings.Contains(fields[0], "/") {
			rue.Package = fields[0]
		}
	}
	if rue.Package != "" {
		name, _, _ := strings.Cut(rue.Package, "::")
		rue.Candidate = namesPackageUnderTest(name, atom)
	}
	return rue
}

// UndeterminedDependenciesReason is the SKIPPED reason for build gates whose
// dependency probe returned err (an ErrDependenciesUndetermined). A REQUIRED_USE
// refusal is not "could not be determined": emerge did answer, and the answer
// is this host's USE configuration, so the reason names the package whose
// REQUIRED_USE is unmet and the constraint, and the operator's next action.
// The applier and Run both word it here so the two cannot drift.
func UndeterminedDependenciesReason(atom, version string, err error) string {
	var rue *RequiredUseError
	if !errors.As(err, &rue) {
		return fmt.Sprintf(
			"whether this host holds the build dependencies of %s-%s could not be determined, so no build phase was run: %v",
			atom, version, err)
	}
	constraints := strings.Join(rue.Constraints, "; ")
	switch {
	case rue.Package == "":
		return fmt.Sprintf("this host's USE configuration does not satisfy a REQUIRED_USE constraint in the resolve of %s-%s (%s), "+
			"so no build phase was run; adjust the USE in /etc/portage/package.use to validate it here",
			atom, version, constraints)
	case rue.Candidate:
		return fmt.Sprintf("this host's USE configuration does not satisfy the REQUIRED_USE of %s itself (%s), "+
			"so no build phase was run; adjust its USE in /etc/portage/package.use to validate it here",
			rue.Package, constraints)
	default:
		return fmt.Sprintf("this host's USE configuration does not satisfy the REQUIRED_USE of %s, a dependency of %s-%s (%s), "+
			"so no build phase was run; adjust that package's USE in /etc/portage/package.use to validate it here",
			rue.Package, atom, version, constraints)
	}
}

func (e *RequiredUseError) Unwrap() error { return e.cause }

// requiredUseConstraints returns the indented lines under requiredUseHeader, up
// to the first blank line.
func requiredUseConstraints(output string) []string {
	_, rest, found := strings.Cut(output, requiredUseHeader)
	if !found {
		return nil
	}
	var constraints []string
	for _, line := range strings.Split(rest, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			if len(constraints) > 0 {
				break
			}
			continue
		}
		constraints = append(constraints, line)
	}
	return constraints
}
