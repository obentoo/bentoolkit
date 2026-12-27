package buildenv

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// localTransport runs the commands on this host, with a portageq that names
// tmpdir as PORTAGE_TMPDIR.
type localTransport struct{ bin string }

func newLocalTransport(t *testing.T, tmpdir string) localTransport {
	t.Helper()
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "portageq"), []byte("#!/bin/sh\necho '"+tmpdir+"'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return localTransport{bin: bin}
}

func (localTransport) Name() string                { return "local" }
func (localTransport) Identity() string            { return "local" }
func (localTransport) Start(context.Context) error { return nil }
func (localTransport) Stop(context.Context) error  { return nil }
func (l localTransport) Command(ctx context.Context, argv, _ []string, dir string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	cmd.Env = append(os.Environ(), "PATH="+l.bin+":"+os.Getenv("PATH"))
	cmd.Dir = dir
	return cmd
}

// failedBuild leaves the work directory of app-misc/demo-2 below a new
// PORTAGE_TMPDIR.
func failedBuild(t *testing.T) (tmpdir string) {
	t.Helper()
	tmpdir = t.TempDir()
	src := filepath.Join(tmpdir, "portage", "app-misc", "demo-2", "work", "demo-2")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "main.c.rej"), []byte("rejected hunk"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	return tmpdir
}

func runningSession(t *testing.T, tr Transport) *Session {
	t.Helper()
	s := NewSession(tr)
	if err := s.startLocked(t.Context()); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSources_CopiesTheFailedBuildsFiles(t *testing.T) {
	s := runningSession(t, newLocalTransport(t, failedBuild(t)))
	into := t.TempDir()

	if err := s.Sources(t.Context(), "app-misc/demo-2", into); err != nil {
		t.Fatal(err)
	}

	hunk := filepath.Join(into, "demo-2", "main.c.rej")
	if body, err := os.ReadFile(hunk); err != nil || string(body) != "rejected hunk" {
		t.Errorf("rejected hunk = %q, %v", body, err)
	}
	if info, err := os.Stat(hunk); err != nil || info.Mode().Perm()&0o111 != 0 {
		t.Errorf("the copied file kept its execute bit: %v, %v", info, err)
	}
	if _, err := os.Lstat(filepath.Join(into, "demo-2", "link")); !os.IsNotExist(err) {
		t.Errorf("a link out of the tree was copied (lstat: %v)", err)
	}
}

func TestSources_Refuses(t *testing.T) {
	tmpdir := failedBuild(t)
	for _, tc := range []struct {
		name, build, want string
		limit             int64
		stopped           bool
	}{
		{name: "a tree past the limit", build: "app-misc/demo-2", limit: 1 << 10, want: "more than"},
		{name: "a build that left no tree", build: "app-misc/other-1", limit: maxSourceBytes, want: "measuring"},
		{name: "a stopped environment", build: "app-misc/demo-2", limit: maxSourceBytes, stopped: true, want: "not running"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := runningSession(t, newLocalTransport(t, tmpdir))
			s.running = !tc.stopped
			into := t.TempDir()
			err := s.sources(t.Context(), tc.build, into, tc.limit)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want one saying %q", err, tc.want)
			}
			if left, _ := os.ReadDir(into); len(left) != 0 {
				t.Errorf("a refused copy left %v", left)
			}
		})
	}
}

// tarOf is an archive of one regular file.
func tarOf(t *testing.T, name, body string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(tw, body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestExtractSources_TrustsNothingInTheArchive(t *testing.T) {
	parent := t.TempDir()
	into := filepath.Join(parent, "into")
	if err := os.Mkdir(into, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := extractSources(tarOf(t, "../escaped", "x"), into, 100); err == nil {
		t.Error("a path outside the tree was accepted")
	}
	if _, err := os.Stat(filepath.Join(parent, "escaped")); !os.IsNotExist(err) {
		t.Errorf("a file was written outside the tree (stat: %v)", err)
	}
	if err := extractSources(tarOf(t, "big", "0123456789"), into, 9); err == nil {
		t.Error("an archive past the limit was accepted")
	}
	if err := extractSources(strings.NewReader("not a tar"), into, 100); err == nil {
		t.Error("a broken archive was accepted")
	}
}
