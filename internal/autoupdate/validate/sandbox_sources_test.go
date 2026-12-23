package validate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// keptSources records what a build handed to KeepSources.
type keptSources struct {
	calls   int
	dir     string
	discard func()
}

func (k *keptSources) keep(dir string, discard func()) {
	k.calls++
	k.dir, k.discard = dir, discard
}

// sandboxedBuild is a sandboxed configure run whose child fills its private
// PORTAGE_TMPDIR through unpack and then ends with runErr. It returns the deps,
// the request and the directory every sandbox is created under.
func sandboxedBuild(t *testing.T, unpack func(t *testing.T, workdir string), runErr error) (BuildDeps, BuildRequest, string) {
	t.Helper()
	deps := buildSeam(&buildSpy{}, configureOKLog, nil)
	deps.SandboxProbe = func() (bool, string) { return true, "" }
	deps.RunAttached = func(cmd *exec.Cmd) ([]byte, error) {
		for _, kv := range cmd.Env {
			if tmpdir, ok := strings.CutPrefix(kv, "PORTAGE_TMPDIR="); ok && unpack != nil {
				unpack(t, filepath.Join(tmpdir, "portage", "media-plugins", "gst-plugins-qt6-1.29.2", "work"))
			}
		}
		return []byte(configureOKLog), runErr
	}
	req := buildRequestFor(t, DepthConfigure)
	req.HostSandbox = true
	req.SandboxTmpRoot = t.TempDir()
	return deps, req, req.SandboxTmpRoot
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertEmptyDir(t *testing.T, dir, why string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("%s still holds %d entries: %s", dir, len(entries), why)
	}
}

// The agent repairing mt7927-dkms 2.19 asked for the rejected hunks of the patch
// that failed and for upstream's PKGBUILD, and had neither: the tree was deleted
// with the sandbox.
func TestRunBuildGates_KeepsAFailedBuildsSourcesUntilDiscarded(t *testing.T) {
	deps, req, root := sandboxedBuild(t, func(t *testing.T, workdir string) {
		writeFile(t, filepath.Join(workdir, "src", "main.c.rej"), "rejected hunk")
	}, errors.New("exit status 1"))
	var kept keptSources
	deps.KeepSources = kept.keep

	if _, err := RunBuildGates(context.Background(), req, deps); err != nil {
		t.Fatalf("RunBuildGates: %v", err)
	}
	if kept.calls != 1 {
		t.Fatalf("KeepSources called %d times for a failed build, want 1", kept.calls)
	}
	if got, err := os.ReadFile(filepath.Join(kept.dir, "src", "main.c.rej")); err != nil || string(got) != "rejected hunk" {
		t.Errorf("the rejected hunks are not readable under %s: %q, %v", kept.dir, got, err)
	}
	kept.discard()
	assertEmptyDir(t, root, "discard deletes the whole build tree, not only the sources")
	kept.discard() // a second call is harmless
}

func TestRunBuildGates_DeletesTheSourcesNobodyWillRead(t *testing.T) {
	failed := errors.New("exit status 1")
	unpacked := func(t *testing.T, workdir string) { writeFile(t, filepath.Join(workdir, "src", "main.c"), "x") }
	for name, tc := range map[string]struct {
		unpack func(t *testing.T, workdir string)
		runErr error
		reader bool
	}{
		"the build passed":                {unpacked, nil, true},
		"the build unpacked nothing":      {nil, failed, true},
		"the caller has no use for them":  {unpacked, failed, false},
		"the work directory is not a dir": {func(t *testing.T, w string) { writeFile(t, w, "a file") }, failed, true},
		"a parent is a link to elsewhere": {func(t *testing.T, w string) {
			home := t.TempDir()
			writeFile(t, filepath.Join(home, "work", "notes.txt"), "the user's own")
			if err := os.MkdirAll(filepath.Dir(filepath.Dir(w)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(home, filepath.Dir(w)); err != nil {
				t.Fatal(err)
			}
		}, failed, true},
	} {
		t.Run(name, func(t *testing.T) {
			deps, req, root := sandboxedBuild(t, tc.unpack, tc.runErr)
			var kept keptSources
			if tc.reader {
				deps.KeepSources = kept.keep
			}
			if _, err := RunBuildGates(context.Background(), req, deps); err != nil {
				t.Fatalf("RunBuildGates: %v", err)
			}
			if kept.calls != 0 {
				t.Errorf("KeepSources was handed %q", kept.dir)
			}
			assertEmptyDir(t, root, "the build tree must be deleted")
		})
	}
}

func TestRunBuildGates_AnInterruptedBuildKeepsNoSources(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	deps, req, root := sandboxedBuild(t, func(t *testing.T, workdir string) {
		writeFile(t, filepath.Join(workdir, "src", "main.c"), "x")
		cancel()
	}, errors.New("signal: killed"))
	var kept keptSources
	deps.KeepSources = kept.keep

	if _, err := RunBuildGates(ctx, req, deps); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the interrupt", err)
	}
	if kept.calls != 0 {
		t.Error("an interrupted build's sources were handed over; nobody is left to read them")
	}
	assertEmptyDir(t, root, "the build tree must be deleted")
}

// The build ran code the bump brought in, so the tree is hostile input. Inside
// the sandbox a link to ~/.ssh points at nothing; read from outside, by an agent
// that then edits a file bentoo publishes, it would point at the key.
func TestRunBuildGates_KeptSourcesHoldNoWayOut(t *testing.T) {
	outside := t.TempDir()
	secret := filepath.Join(outside, "id_ed25519")
	writeFile(t, secret, "PRIVATE KEY")

	links := map[string]string{ // name under work/ → target
		"src/absolute":  secret,
		"src/dir":       outside,
		"src/relative":  "../../../../../../../../../../../../../../../../" + secret,
		"src/dangling":  filepath.Join(outside, "not-there-yet"),
		"src/hop":       "back/id_ed25519",
		"src/back":      outside,
		"src/loop":      "loop",
		"locked/hidden": secret,
	}
	deps, req, _ := sandboxedBuild(t, func(t *testing.T, workdir string) {
		writeFile(t, filepath.Join(workdir, "src", "real.c"), "int main;")
		if err := os.Mkdir(filepath.Join(workdir, "locked"), 0o755); err != nil {
			t.Fatal(err)
		}
		for name, target := range links {
			if err := os.Symlink(target, filepath.Join(workdir, name)); err != nil {
				t.Fatal(err)
			}
		}
		// Links that stay inside are the source's own and must survive.
		for name, target := range map[string]string{"src/inside": "real.c", "inside-dir": filepath.Join(workdir, "src")} {
			if err := os.Symlink(target, filepath.Join(workdir, name)); err != nil {
				t.Fatal(err)
			}
		}
		// Reading a pipe nobody writes to blocks the reader for good.
		if err := syscall.Mkfifo(filepath.Join(workdir, "src", "pipe"), 0o644); err != nil {
			t.Fatal(err)
		}
		// A directory the build closed must not shelter a link.
		if err := os.Chmod(filepath.Join(workdir, "locked"), 0o500); err != nil {
			t.Fatal(err)
		}
	}, errors.New("exit status 1"))
	var kept keptSources
	deps.KeepSources = kept.keep

	if _, err := RunBuildGates(context.Background(), req, deps); err != nil {
		t.Fatalf("RunBuildGates: %v", err)
	}
	if kept.calls != 1 {
		t.Fatalf("KeepSources called %d times, want 1", kept.calls)
	}
	defer kept.discard()
	for name := range links {
		if _, err := os.Lstat(filepath.Join(kept.dir, name)); !os.IsNotExist(err) {
			t.Errorf("work/%s → %s survived (lstat err = %v)", name, links[name], err)
		}
	}
	if _, err := os.Lstat(filepath.Join(kept.dir, "src", "pipe")); !os.IsNotExist(err) {
		t.Errorf("the named pipe survived (lstat err = %v)", err)
	}
	for _, name := range []string{"src/real.c", "src/inside", "inside-dir/real.c"} {
		if got, err := os.ReadFile(filepath.Join(kept.dir, name)); err != nil || string(got) != "int main;" {
			t.Errorf("work/%s = %q, %v; the source's own files and inner links must stay", name, got, err)
		}
	}
	if _, err := os.Stat(secret); err != nil {
		t.Errorf("the target outside the tree was touched: %v", err)
	}
}
