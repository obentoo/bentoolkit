package buildenv

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// PrepareRequest is what one build needs inside the environment.
type PrepareRequest struct {
	// StagedRoot is the staged repository; it is shipped whole.
	StagedRoot string
	// Distfiles are the absolute paths of the archives the build reads.
	Distfiles []string
	// RepoName and RepoSection register StagedRoot in the environment's
	// repos.conf under the name Stage gave it.
	RepoName, RepoSection string
	// Atom is the exact candidate, "=cat/pkg-version::repo", whose build
	// dependencies are installed before any gate runs.
	Atom string
	// Partners are the candidates of the same run Atom is coupled with
	// (cooldown_with), as category/package-version, and Siblings is the
	// repository holding them. They are published with it or not at all, so an
	// environment that lacks nothing else is readied without them.
	Partners []string
	Siblings validate.Siblings
	// Unmask are the atoms the environment accepts although the overlay masks
	// them: a mask is for users, and no reason to leave a candidate unproved.
	Unmask []string
	// Overlay is this host's copy of the overlay the candidate goes into, used
	// when the environment's own copy lacks a dependency. Zero uses none.
	Overlay Overlay
}

// Session is one environment for one bentoo run: started at the first build,
// started afresh before a verdict when it has already built, and stopped at
// the end. It satisfies validate.BuildBackend; the build children are moved
// into the environment by Adapt, after their environment and directory are
// set, so Wrap leaves the argv alone.
type Session struct {
	t Transport

	mu      sync.Mutex
	running bool
	// builds counts the build children Adapt sent in since the last Start.
	builds int
	// lastFresh says whether the last build child ran in an environment that
	// had built nothing before it.
	lastFresh bool
	// written are the files Prepare left in the environment for one candidate.
	// The next Prepare removes them: an environment that built nothing is used
	// again, and must not resolve with another candidate's configuration.
	written []string
	// overlay names this host's overlay while it stands in for the image's copy.
	overlay string
	// excluded are the packages whose binary package emerge must not take, for
	// this candidate only (staleBinaries).
	excluded []string
	// logDir receives the whole output of a failed dependency install; empty
	// keeps none.
	logDir string
}

// Option configures a Session.
type Option func(*Session)

// WithLogDir keeps the whole output of a failed dependency install in dir and
// names the file in the error: the message quotes only a few lines of it.
func WithLogDir(dir string) Option { return func(s *Session) { s.logDir = dir } }

// NewSession wraps t. Nothing starts until the first Prepare.
func NewSession(t Transport, opts ...Option) *Session {
	s := &Session{t: t}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Name is the transport's name.
func (s *Session) Name() string { return s.t.Name() }

// Wrap leaves the command as it is: Adapt moves it into the environment once
// its environment and directory are known.
func (s *Session) Wrap(name string, arg []string) (string, []string) { return name, arg }

// Prepare starts the environment if it is not running, ships the staged tree
// and the distfiles in, registers the staged repository, and installs the
// candidate's build dependencies. Every failure wraps ErrEnvironment.
//
// It returns the req.Partners a build phase needs and the environment does not
// hold: only the phases that need no dependency installed may run then.
func (s *Session) Prepare(ctx context.Context, req PrepareRequest) (missing []string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.startLocked(ctx); err != nil {
		return nil, err
	}
	if err := s.removeLocked(ctx, slices.Clone(s.written)...); err != nil {
		return nil, fmt.Errorf("%w: removing the previous candidate's configuration: %w", ErrEnvironment, err)
	}
	s.overlay, s.excluded = "", nil
	ship := append([]string{req.StagedRoot}, req.Distfiles...)
	if err := s.shipLocked(ctx, "/", ship); err != nil {
		return nil, err
	}
	if err := s.writeLocked(ctx, reposConf(req.RepoName), req.RepoSection); err != nil {
		return nil, fmt.Errorf("%w: registering the staged repository %s: %w", ErrEnvironment, req.RepoName, err)
	}
	if err := s.unmaskLocked(ctx, req.Unmask); err != nil {
		return nil, err
	}
	failure := s.installLocked(ctx, req.Atom)
	if failure != nil && req.Overlay.Root != "" && s.unresolvedLocked(ctx, req.Atom) {
		if err := s.useOverlayLocked(ctx, req.Overlay); err != nil {
			return nil, err
		}
		// Other trees, other binary packages that fit them.
		s.excluded = nil
		failure = s.installLocked(ctx, req.Atom)
	}
	if failure == nil {
		return nil, nil
	}
	return s.installWithoutPartners(ctx, req, failure)
}

// installLocked installs the build dependencies of atom, building from source
// those whose binary package no longer fits the trees.
func (s *Session) installLocked(ctx context.Context, atom string) error {
	out, err := s.emergeLocked(ctx, atom)
	for err != nil && ctx.Err() == nil {
		// Every turn excludes a package the last one did not, so the loop ends.
		stale := s.staleBinariesLocked(out)
		if len(stale) == 0 {
			break
		}
		s.excluded = append(s.excluded, stale...)
		out, err = s.emergeLocked(ctx, atom)
	}
	if err == nil {
		return nil
	}
	trees := ""
	if s.overlay != "" {
		trees = " with this host's " + s.overlay
	}
	return fmt.Errorf("%w: installing the build dependencies of %s%s: %w%s", ErrEnvironment, atom, trees, err, s.emergeFailure(atom, out))
}

// unresolvedLocked reports, after a failed install, whether emerge cannot even
// resolve the dependencies of atom. When it can, one of them failed to build:
// nothing is missing, and no other tree would help. An interrupted run is not
// asked, since every further emerge fails for the interrupt alone.
func (s *Session) unresolvedLocked(ctx context.Context, atom string) bool {
	if ctx.Err() != nil {
		return false
	}
	_, err := s.emergeLocked(ctx, atom, "--pretend")
	return err != nil
}

// reposConf is where the environment's Portage reads the section of the
// repository called name.
func reposConf(name string) string { return "/etc/portage/repos.conf/" + name + ".conf" }

// Adapt returns cmd moved into the environment: the same argv, directory,
// standard streams and process attributes, with the environment variables the
// gate set and none of this host's own (PATH, HOME and the like).
func (s *Session) Adapt(ctx context.Context, cmd *exec.Cmd) *exec.Cmd {
	s.mu.Lock()
	s.builds++
	s.lastFresh = s.builds == 1
	s.mu.Unlock()

	argv := append([]string(nil), cmd.Args...)
	if len(argv) == 0 {
		argv = []string{cmd.Path}
	}
	adapted := s.t.Command(ctx, argv, gateEnv(cmd.Env), cmd.Dir)
	adapted.Stdin, adapted.Stdout, adapted.Stderr = cmd.Stdin, cmd.Stdout, cmd.Stderr
	adapted.SysProcAttr = cmd.SysProcAttr
	adapted.WaitDelay = cmd.WaitDelay
	return adapted
}

// Isolated measures, inside the environment, what validate.ProbeIsolation
// measures on this host: whether a build there can be put in its own network,
// IPC and PID namespaces. The host's answer says nothing about a container
// that runs without the capability.
func (s *Session) Isolated(ctx context.Context) (bool, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return false, "the " + s.t.Name() + " environment is not running"
	}
	out, err := s.runLocked(ctx, []string{"unshare", "--net", "--ipc", "--pid", "--fork", "true"}, nil)
	if err != nil {
		return false, fmt.Sprintf("could not create a network namespace in the %s environment: %v%s", s.t.Name(), err, tail(out))
	}
	return true, ""
}

// Identity is what the running environment was started from, whether this
// host's overlay stands in for the image's copy, and which dependencies were
// built from source because their binary package did not fit.
func (s *Session) Identity() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	identity := s.t.Identity()
	if len(s.excluded) > 0 {
		identity += ", without the binary package of " + strings.Join(s.excluded, ", ")
	}
	if s.overlay != "" {
		identity += ", with this host's " + s.overlay
	}
	return identity
}

// Alive reports whether the environment still runs commands. After a failed
// build it tells a build that failed from an environment that died under it:
// the transports exit with the command's own code, so the code alone cannot.
func (s *Session) Alive(ctx context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return false
	}
	_, err := s.runLocked(ctx, []string{"sh", "-c", "exit 0"}, nil)
	return err == nil
}

// Fresh replaces an environment that has already built with a new one, so the
// pass whose verdict is recorded starts from a clean disk. An environment that
// has built nothing is fresh already and is left alone.
func (s *Session) Fresh(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running || s.builds == 0 {
		return nil
	}
	if err := s.t.Stop(ctx); err != nil {
		return fmt.Errorf("%w: stopping the used environment: %w", ErrEnvironment, err)
	}
	s.running = false
	return s.startLocked(ctx)
}

// LastPassFresh reports whether the last build child ran in an environment
// that had built nothing before it.
func (s *Session) LastPassFresh() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastFresh
}

// Close stops the environment. It is safe to call when nothing started, and
// twice.
func (s *Session) Close(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return nil
	}
	s.running = false
	if err := s.t.Stop(ctx); err != nil {
		return fmt.Errorf("stopping the %s build environment: %w", s.t.Name(), err)
	}
	return nil
}

func (s *Session) startLocked(ctx context.Context) error {
	if s.running {
		return nil
	}
	if err := s.t.Start(ctx); err != nil {
		return fmt.Errorf("%w: starting the %s environment: %w", ErrEnvironment, s.t.Name(), err)
	}
	s.running, s.builds, s.written, s.overlay, s.excluded = true, 0, nil, "", nil
	return nil
}

// emergeLocked installs the dependencies of atom; extra narrows or pretends it.
//
// --with-bdeps=y because --onlydeps alone leaves the build dependencies out,
// and those are the ones a build gate needs. With the build's own signing
// opt-out, so the resolve does not install sbsigntools and the like for a build
// that never signs.
func (s *Session) emergeLocked(ctx context.Context, atom string, extra ...string) ([]byte, error) {
	argv := append([]string{"emerge", "-1", "--onlydeps", "--with-bdeps=y", "--getbinpkg", "--quiet", "--color=n"}, extra...)
	if s.overlay != "" {
		argv = append(argv, preferBinaries)
	}
	if len(s.excluded) > 0 {
		argv = append(argv, excludeBinaries+strings.Join(s.excluded, " "))
	}
	return s.runLockedEnv(ctx, append(argv, atom), validate.WithSigningDisabled(nil), nil)
}

// writeLocked writes body to path in the environment, creating its directory,
// until the next Prepare.
func (s *Session) writeLocked(ctx context.Context, path, body string) error {
	s.written = append(s.written, path)
	out, err := s.runLocked(ctx, []string{"sh", "-c", `mkdir -p "${1%/*}" && cat > "$1"`, "sh", path}, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("writing %s: %w%s", path, err, tail(out))
	}
	return nil
}

// removeLocked removes files writeLocked wrote.
func (s *Session) removeLocked(ctx context.Context, paths ...string) error {
	if len(paths) == 0 {
		return nil
	}
	if out, err := s.runLocked(ctx, append([]string{"rm", "-f", "--"}, paths...), nil); err != nil {
		return fmt.Errorf("removing %s: %w%s", strings.Join(paths, ", "), err, tail(out))
	}
	s.written = slices.DeleteFunc(s.written, func(path string) bool { return slices.Contains(paths, path) })
	return nil
}

// shipLocked sends paths into the environment by tar, each at its own absolute
// path below dir ("/" for that very path). Sent rather than shared, so an
// agent's edit on this host never reaches a build through a stale shared mount.
func (s *Session) shipLocked(ctx context.Context, dir string, paths []string) error {
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeTar(pw, paths)) }()
	out, err := s.runLocked(ctx, []string{"tar", "-C", dir, "-xf", "-"}, pr)
	_ = pr.Close()
	if err != nil {
		return fmt.Errorf("%w: shipping %s: %w%s", ErrEnvironment, strings.Join(paths, ", "), err, tail(out))
	}
	return nil
}

func (s *Session) runLocked(ctx context.Context, argv []string, stdin io.Reader) ([]byte, error) {
	return s.runLockedEnv(ctx, argv, nil, stdin)
}

// runLockedEnv is runLocked with env as the command's whole environment.
func (s *Session) runLockedEnv(ctx context.Context, argv, env []string, stdin io.Reader) ([]byte, error) {
	cmd := s.t.Command(ctx, argv, env, "/")
	cmd.Stdin = stdin
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.Bytes(), err
}

// gateEnv keeps the variables a gate set for the build and drops this host's
// own, which mean nothing inside the environment.
func gateEnv(env []string) []string {
	kept := make([]string, 0, len(env))
	for _, kv := range env {
		key, _, _ := strings.Cut(kv, "=")
		switch {
		case key == "PATH", key == "HOME", key == "USER", key == "LOGNAME", key == "SHELL", key == "PWD",
			key == "TERM", strings.HasPrefix(key, "XDG_"):
			continue
		}
		kept = append(kept, kv)
	}
	return kept
}

// tail is the last lines of a command's output, for an error message.
func tail(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	if len(lines) == 0 || lines[0] == "" {
		return ""
	}
	if len(lines) > 8 {
		lines = lines[len(lines)-8:]
	}
	return "\n" + strings.Join(lines, "\n")
}
