package autoupdate

import (
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/procgroup"
)

// fullCommit is a whole commit id. An abbreviated one, a tag or a branch names
// whatever the server says it does, and git cannot check it.
var fullCommit = regexp.MustCompile(`^[0-9a-f]{40}$`)

// gitSource is a GitLab commit archive written as the git tree it is made of.
type gitSource struct {
	repo, commit string
	prefix       string // the archive's top directory
}

// gitSourceOf returns the source of an archive this code can rebuild: a .tar.gz
// of a full commit, over https, whose URL makes GitLab name the top directory
// <project>-<commit>.
func gitSourceOf(it prefetchItem) (gitSource, bool) {
	if declaredKind(it.Name) != kindGzip {
		return gitSource{}, false
	}
	for _, uri := range it.URIs {
		a, ok := parseGitLabArchive(uri)
		if !ok || !strings.HasPrefix(uri, "https://") || !fullCommit.MatchString(a.ref) || a.base != a.project+"-"+a.ref {
			continue
		}
		repo, _, _ := strings.Cut(uri, "/-/archive/")
		return gitSource{repo: repo + ".git", commit: a.ref, prefix: a.base + "/"}, true
	}
	return gitSource{}, false
}

// rebuildMirrored replaces a pending archive that upstream served wrong, or not
// at all, with one made from the git commit it stands for. On 2026-12-28
// gitlab.freedesktop.org kept answering mesa's .tar.gz with a zip, so the bump
// waited on a cache nobody here controls, although our copy, not that file, is
// what the Manifest has to describe.
//
// The commit id is the check: git refuses a tree that does not hash to it. Only
// a copy about to be uploaded may be rebuilt, because users without our address
// would never get these bytes. A failure is logged and changes nothing, so the
// checks that follow report the file as they always did.
func (s *sweeper) rebuildMirrored(ctx context.Context, pkg, version, distdir string, plan mirrorPlan, items []prefetchItem) {
	i := slices.IndexFunc(items, func(it prefetchItem) bool { return it.Name == plan.name })
	if !plan.pending || i < 0 {
		return
	}
	src, ok := gitSourceOf(items[i])
	if !ok {
		return
	}
	path := filepath.Join(distdir, plan.name)
	problem, err := distfileProblem(path, items[i])
	switch {
	case errors.Is(err, os.ErrNotExist):
		problem = "upstream did not serve " + plan.name
	case err != nil:
		problem = err.Error() // cut short, or damaged
	case problem == "":
		return
	}
	if err := s.archiveFromGit(ctx, src, distdir, path); err != nil {
		s.log.Warn("mirror: the archive could not be rebuilt from git", "package", pkg, "version", version,
			"repo", src.repo, "commit", src.commit, "problem", problem, "err", err)
		return
	}
	s.log.Info("mirror: archive rebuilt from git", "package", pkg, "version", version,
		"repo", src.repo, "commit", src.commit, "problem", problem)
}

// archiveFromGit writes src's tree to path as a .tar.gz. The bytes depend only
// on the commit, git and this binary, so two packages built from one archive
// agree on its digest.
func (s *sweeper) archiveFromGit(ctx context.Context, src gitSource, distdir, path string) error {
	work, err := os.MkdirTemp(distdir, ".git-archive-")
	if err != nil {
		return fmt.Errorf("create a work directory: %w", err)
	}
	defer os.RemoveAll(work) //nolint:errcheck // inside the private distdir, which the caller removes whole

	repo := filepath.Join(work, "repo")
	if err := s.runGit(ctx, nil, "init", "--quiet", "--bare", "--template=", repo); err != nil {
		return err
	}
	if err := s.runGit(ctx, nil, "--git-dir="+repo, "fetch", "--quiet", "--depth=1", "--no-tags", src.repo, src.commit); err != nil {
		return err
	}
	tmp := filepath.Join(work, "archive")
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644) //nolint:gosec // G302: a distfile, as readable as every other one
	if err != nil {
		return fmt.Errorf("create the archive: %w", err)
	}
	zw := gzip.NewWriter(out)
	err = errors.Join(
		s.runGit(ctx, zw, "--git-dir="+repo, "archive", "--format=tar", "--prefix="+src.prefix, src.commit),
		zw.Close(), out.Close())
	if err != nil {
		return err
	}
	// Renamed over the wrong file, so a link into the shared distfiles is
	// replaced and never written through.
	return os.Rename(tmp, path)
}

// runGit runs one git command over https only, without the user's
// configuration, whose filters, hooks and url rewrites would change the result.
func (s *sweeper) runGit(ctx context.Context, stdout io.Writer, args ...string) error {
	cmd := s.execCommand(ctx, "git", args...)
	cmd.Env = append(cmd.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_ALLOW_PROTOCOL=https", "GIT_TERMINAL_PROMPT=0")
	procgroup.Group(cmd)
	var stderr strings.Builder
	cmd.Stdout, cmd.Stderr = stdout, &stderr
	if err := procgroup.Result(cmd, cmd.Run()); err != nil {
		verb := slices.IndexFunc(args, func(a string) bool { return !strings.HasPrefix(a, "-") })
		return fmt.Errorf("git %s: %w: %s", args[verb], err, strings.TrimSpace(stderr.String()))
	}
	return nil
}
