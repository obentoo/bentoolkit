package autoupdate

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gitRepo returns a repository with one commit, and that commit's id.
func gitRepo(t *testing.T) (dir, commit string) {
	t.Helper()
	dir = t.TempDir()
	git := func(args ...string) string {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "user.name=t", "-c", "user.email=t@example.invalid", "-c", "commit.gpgsign=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet", "--template=")
	if err := os.WriteFile(filepath.Join(dir, "VERSION"), []byte("27.0.0-devel\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git("add", "VERSION")
	git("commit", "--quiet", "-m", "one")
	return dir, git("rev-parse", "HEAD")
}

// localGit runs git with the project's address replaced by dir. The protocol
// limit is lifted by env(1), after runGit has set it.
func localGit(address, dir string) func(context.Context, string, ...string) *exec.Cmd {
	return func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		arg = slices.Clone(arg)
		for i := range arg {
			if arg[i] == address {
				arg[i] = "file://" + dir
			}
		}
		return exec.CommandContext(ctx, "env", append([]string{"GIT_ALLOW_PROTOCOL=file", name}, arg...)...)
	}
}

const mesaRepo = "https://gitlab.freedesktop.org/mesa/mesa"

func mesaItem(commit string) prefetchItem {
	return prefetchItem{Name: "mesa-27.tar.gz", URIs: []string{
		mesaRepo + "/-/archive/" + commit + "/mesa-" + commit + ".tar.gz",
		"https://distfiles.obentoo.org/mesa-27.tar.gz",
	}}
}

// The case of 2026-12-28: a zip under the .tar.gz name of mesa's commit.
func TestRebuildMirrored_ReplacesTheWrongArchive(t *testing.T) {
	repo, commit := gitRepo(t)
	item := mesaItem(commit)
	s := &sweeper{log: slog.New(slog.DiscardHandler), execCommand: localGit(mesaRepo+".git", repo)}
	plan := mirrorPlan{name: item.Name, uri: item.URIs[1], pending: true}

	var sums []string
	for name, served := range map[string]string{"a zip": "PK\x03\x04rest", "cut short": "\x1f\x8b", "absent": ""} {
		distdir := t.TempDir()
		path := filepath.Join(distdir, item.Name)
		if served != "" {
			if err := os.WriteFile(path, []byte(served), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		s.rebuildMirrored(t.Context(), "media-libs/mesa", "27", distdir, plan, []prefetchItem{item})
		if problem, err := distfileProblem(path, item); err != nil || problem != "" {
			t.Fatalf("%s: problem %q, err %v; want GitLab's own layout", name, problem, err)
		}
		if out, err := exec.Command("tar", "-xzOf", path, "mesa-"+commit+"/VERSION").Output(); err != nil || string(out) != "27.0.0-devel\n" {
			t.Errorf("%s: VERSION = %q, %v", name, out, err)
		}
		if left, _ := os.ReadDir(distdir); len(left) != 1 {
			t.Errorf("%s: distdir holds %v, want the archive alone", name, left)
		}
		sum, err := fileSHA512(path)
		if err != nil {
			t.Fatal(err)
		}
		sums = append(sums, sum)
	}
	if len(slices.Compact(sums)) != 1 {
		t.Error("the same commit gave different bytes, so mesa and mesa_clc would disagree")
	}
}

func TestRebuildMirrored_LeavesAloneWhatItMustNotTouch(t *testing.T) {
	_, commit := gitRepo(t)
	good := mesaItem(commit)
	short := prefetchItem{Name: good.Name, URIs: []string{mesaRepo + "/-/archive/main/mesa-main.tar.gz", good.URIs[1]}}
	other := prefetchItem{Name: good.Name, URIs: []string{"https://example.org/mesa-27.tar.gz", good.URIs[1]}}
	for name, tc := range map[string]struct {
		item    prefetchItem
		pending bool
	}{
		"the copy is already served": {good, false},
		"a branch":                   {short, true},
		"not a GitLab archive":       {other, true},
	} {
		distdir := t.TempDir()
		path := filepath.Join(distdir, tc.item.Name)
		if err := os.WriteFile(path, []byte("PK\x03\x04rest"), 0o644); err != nil {
			t.Fatal(err)
		}
		s := &sweeper{log: slog.New(slog.DiscardHandler), execCommand: func(context.Context, string, ...string) *exec.Cmd {
			t.Errorf("%s: git ran", name)
			return exec.Command("false")
		}}
		s.rebuildMirrored(t.Context(), "media-libs/mesa", "27", distdir, mirrorPlan{name: tc.item.Name, pending: tc.pending}, []prefetchItem{tc.item})
		if got, _ := os.ReadFile(path); string(got) != "PK\x03\x04rest" {
			t.Errorf("%s: the file was replaced", name)
		}
	}
}

// A repository that does not have the commit changes nothing, and the bump
// still ends on the identity check.
func TestRebuildMirrored_GitFailureKeepsTheServedFile(t *testing.T) {
	repo, _ := gitRepo(t)
	item := mesaItem(strings.Repeat("a", 40))
	distdir := t.TempDir()
	path := filepath.Join(distdir, item.Name)
	if err := os.WriteFile(path, []byte("PK\x03\x04rest"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := &sweeper{log: slog.New(slog.DiscardHandler), execCommand: localGit(mesaRepo+".git", repo)}
	s.rebuildMirrored(t.Context(), "media-libs/mesa", "27", distdir, mirrorPlan{name: item.Name, pending: true}, []prefetchItem{item})
	if problem, err := distfileProblem(path, item); err != nil || !strings.Contains(problem, "is zip") {
		t.Errorf("problem %q, err %v; want the zip still there", problem, err)
	}
}

// The whole apply: upstream answers with a zip, and what is digested and
// uploaded is the archive made from the commit.
func TestMirrorRebuiltFromGitIsWhatIsUploaded(t *testing.T) {
	repo, commit := gitRepo(t)
	e := mirrorFixture(t, s090UploadCmd, "")
	uri := "https://gitlab.freedesktop.org/mesa/vuln/-/archive/" + commit + "/vuln-" + commit + ".tar.gz"
	e.exec.md5 = strings.ReplaceAll(e.exec.md5, e.srcURI, uri)
	e.tr.set(http.MethodHead, uri, s090Resp{status: http.StatusOK})
	e.tr.set(http.MethodGet, uri, s090Resp{status: http.StatusOK, body: "PK\x03\x04rest"})
	git := localGit("https://gitlab.freedesktop.org/mesa/vuln.git", repo)
	e.applier.execCommand = func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		if name == "git" {
			return git(ctx, name, arg...)
		}
		return e.exec.fn(ctx, name, arg...)
	}

	if _, err := e.applier.Apply(t.Context(), s090Pkg); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !e.published() || !strings.HasPrefix(string(e.uploaded), "\x1f\x8b") || e.digested(t) != string(e.uploaded) {
		t.Errorf("published %v, uploaded %.4q; want the digested gzip on the host", e.published(), e.uploaded)
	}
}
