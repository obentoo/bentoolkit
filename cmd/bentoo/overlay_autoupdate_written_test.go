package main

// Authored for story 106, sub-task 2.1 — R1.4, R1.8, R1.11, R3.2.
//
// Written from the contract, never from an implementation:
//
//	applyRecorded(ctx, applier, git written.Git, pkg string) (*autoupdate.ApplyResult, error)
//
// where applier is anything with Apply(ctx, pkg) (*autoupdate.ApplyResult,
// error) — *autoupdate.Applier in production, scriptedApplier here. It returns
// exactly what Apply returned; a published bump's scope paths land in
// written.Load(written.Dir(git)); a failed or unpublished one records nothing;
// any recording failure — before the Apply (R1.11) or after it (R1.8) — keeps
// the bump, logs one WARN naming the package and the error through the
// context's logger, and makes the run summary (displayApplyResult) say the
// paths were not recorded.
//
// The test names match the task's validation filter 'Autoupdate.*Record'.
//
// Red on arrival: applyRecorded does not exist.

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/common/written"
)

const (
	awPkg      = "dev-util/foo"
	awNotRecTx = "not recorded"
)

// awRepoGit stands in for the overlay's GitRunner: the real git binary in one
// repository, with no system or global configuration.
type awRepoGit struct{ dir string }

func (g awRepoGit) Run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", g.dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, errors.Join(err, errors.New(stderr.String()))
	}
	return out, nil
}

// failingGitBinary stands in for a git that cannot run at all.
type failingGitBinary struct{}

func (failingGitBinary) Run(context.Context, ...string) ([]byte, error) {
	return nil, errors.New("exec: \"git\": executable file not found in $PATH")
}

// scriptedApplier stands in for *autoupdate.Applier: Apply runs write (the
// files a bump would leave in the tree) and returns the scripted outcome.
type scriptedApplier struct {
	write  func()
	result *autoupdate.ApplyResult
	err    error
	calls  []string
}

func (a *scriptedApplier) Apply(_ context.Context, pkg string) (*autoupdate.ApplyResult, error) {
	a.calls = append(a.calls, pkg)
	if a.write != nil {
		a.write()
	}
	return a.result, a.err
}

func awGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=S106", "-c", "user.email=s106@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func awWrite(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func awOverlay(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	awGit(t, dir, "init", "-q")
	for rel, content := range map[string]string{
		"profiles/repo_name":                  "bentoo\n",
		"scripts/validate.sh":                 "#!/bin/sh\n",
		".autoupdate/packages.toml":           "[dev-util.foo]\nversion = \"1.0\"\n",
		"dev-util/foo/foo-1.0.ebuild":         "EAPI=8\n# foo-1.0\n",
		"dev-util/foo/Manifest":               "DIST foo-1.0.tar.gz 10 BLAKE2B aa SHA512 bb\n",
		"metadata/md5-cache/dev-util/foo-1.0": "EAPI=8\nDESCRIPTION=foo 1.0\n",
	} {
		awWrite(t, dir, rel, content)
	}
	awGit(t, dir, "add", "-A")
	awGit(t, dir, "commit", "-q", "-m", "init")
	return dir
}

// awBump is what a published Apply of foo leaves in the tree, plus one write
// outside its scope that must never be recorded.
func awBump(t *testing.T, dir string) func() {
	return func() {
		awWrite(t, dir, "dev-util/foo/foo-1.1.ebuild", "EAPI=8\n# foo-1.1\n")
		awWrite(t, dir, "dev-util/foo/Manifest", "DIST foo-1.1.tar.gz 10 BLAKE2B aa SHA512 bb\n")
		awWrite(t, dir, "scripts/validate.sh", "local edit by another session\n")
	}
}

func awRecordDir(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(awGit(t, dir, "rev-parse", "--absolute-git-dir"), "bentoo")
}

func awRecorded(t *testing.T, dir string) []string {
	t.Helper()
	rec, err := written.Load(awRecordDir(t, dir))
	if err != nil {
		t.Fatalf("loading the record: %v", err)
	}
	data, err := json.Marshal(rec.Entries)
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, e := range raw {
		for k, v := range e {
			if strings.EqualFold(k, "path") {
				p, _ := v.(string)
				paths = append(paths, p)
			}
		}
	}
	slices.Sort(paths)
	return paths
}

// awLogger captures the JSON events applyRecorded logs through the context.
func awLogger() (context.Context, *bytes.Buffer) {
	var buf bytes.Buffer
	l := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return logging.NewContext(context.Background(), l), &buf
}

// awWarnings returns every WARN event as its raw line.
func awWarnings(t *testing.T, buf *bytes.Buffer) []string {
	t.Helper()
	var warns []string
	sc := bufio.NewScanner(bytes.NewReader(buf.Bytes()))
	for sc.Scan() {
		var ev map[string]any
		if json.Unmarshal(sc.Bytes(), &ev) == nil && ev["level"] == "WARN" {
			warns = append(warns, sc.Text())
		}
	}
	return warns
}

func awSummary(t *testing.T, result *autoupdate.ApplyResult) string {
	t.Helper()
	return captureStdout(t, func() { testAutoupdateRun(testAutoupdateOptions()).displayApplyResult(result) })
}

// awSameOutcome reports whether got carries Apply's outcome. It compares the
// outcome fields rather than the pointer, so marking the result "not recorded"
// — on the same value or a copy — stays the implementer's choice.
func awSameOutcome(got, want *autoupdate.ApplyResult) bool {
	if got == nil || want == nil {
		return got == want
	}
	return got.Package == want.Package && got.OldVersion == want.OldVersion &&
		got.NewVersion == want.NewVersion && got.Success == want.Success &&
		errors.Is(got.Error, want.Error) && got.Unproven == want.Unproven &&
		got.Held == want.Held && got.Obsolete == want.Obsolete &&
		slices.Equal(got.Waiting, want.Waiting)
}

func awPublished() *autoupdate.ApplyResult {
	return &autoupdate.ApplyResult{Package: awPkg, OldVersion: "1.0", NewVersion: "1.1", Success: true}
}

// A published bump records its own scope paths and nothing else, returns
// Apply's outcome untouched, and its summary says nothing about recording.
func TestAutoupdateApplyRecordedRecordsAPublishedBump(t *testing.T) {
	dir := awOverlay(t)
	want := awPublished()
	applier := &scriptedApplier{write: awBump(t, dir), result: want}
	ctx, logs := awLogger()

	got, err := applyRecorded(ctx, applier, awRepoGit{dir}, awPkg)
	if err != nil {
		t.Fatalf("applyRecorded: %v", err)
	}
	if !awSameOutcome(got, want) {
		t.Errorf("applyRecorded returned %+v, want the result Apply returned", got)
	}
	if !slices.Equal(applier.calls, []string{awPkg}) {
		t.Errorf("Apply calls = %q, want exactly one for %s", applier.calls, awPkg)
	}
	if paths, wantPaths := awRecorded(t, dir), []string{"dev-util/foo/Manifest", "dev-util/foo/foo-1.1.ebuild"}; !slices.Equal(paths, wantPaths) {
		t.Errorf("recorded paths = %q, want exactly %q", paths, wantPaths)
	}
	if w := awWarnings(t, logs); len(w) != 0 {
		t.Errorf("a recorded bump logged WARN: %q", w)
	}
	if out := awSummary(t, got); strings.Contains(out, awNotRecTx) {
		t.Errorf("the summary of a recorded bump says %q:\n%s", awNotRecTx, out)
	}
}

// R1.4: whatever an unpublished Apply left in the tree, nothing is recorded,
// and its outcome reaches the caller exactly as Apply gave it.
func TestAutoupdateApplyRecordedRecordsNothingUnpublished(t *testing.T) {
	applyErr := errors.New("pkgdev manifest: exit status 1")
	cases := map[string]struct {
		result *autoupdate.ApplyResult
		err    error
	}{
		"Apply returned an error": {&autoupdate.ApplyResult{Package: awPkg, Success: false, Error: applyErr}, applyErr},
		"rolled back":             {&autoupdate.ApplyResult{Package: awPkg, Success: false, Error: applyErr}, nil},
		"unproven":                {&autoupdate.ApplyResult{Package: awPkg, Unproven: true, UnprovenReason: "no proof"}, nil},
		"held":                    {&autoupdate.ApplyResult{Package: awPkg, Held: true, HoldReason: "hold"}, nil},
		"obsolete":                {&autoupdate.ApplyResult{Package: awPkg, Obsolete: true}, nil},
		"waiting":                 {&autoupdate.ApplyResult{Package: awPkg, Waiting: []string{"~dev-lang/dart-3.14.0"}}, nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := awOverlay(t)
			applier := &scriptedApplier{write: awBump(t, dir), result: tc.result, err: tc.err}
			ctx, _ := awLogger()

			got, err := applyRecorded(ctx, applier, awRepoGit{dir}, awPkg)
			if !awSameOutcome(got, tc.result) {
				t.Errorf("applyRecorded returned %+v, want the result Apply returned", got)
			}
			if tc.err == nil && err != nil {
				t.Errorf("applyRecorded added an error: %v", err)
			}
			if tc.err != nil && !errors.Is(err, tc.err) {
				t.Errorf("applyRecorded error = %v, want Apply's %v", err, tc.err)
			}
			if len(applier.calls) != 1 {
				t.Errorf("Apply ran %d times, want 1", len(applier.calls))
			}
			if paths := awRecorded(t, dir); len(paths) != 0 {
				t.Errorf("an unpublished Apply recorded %q", paths)
			}
		})
	}
}

// R1.8 / R1.9 / R1.11 / R3.2: a record that cannot be read or written never
// costs the bump. Each case is one place recording can fail; in every one the
// Apply runs once, its outcome comes back with no error, one WARN names the
// package, and the summary says the paths were not recorded.
func TestAutoupdateApplyRecordedKeepsTheBumpWhenRecordingFails(t *testing.T) {
	const corrupt = `{"schema":1,"entries":[`
	cases := map[string]struct {
		git    func(dir string) written.Git
		before func(t *testing.T, dir string) // runs before applyRecorded
		during func(t *testing.T, dir string) // runs inside Apply, after the bump
		check  func(t *testing.T, dir string, warns []string)
	}{
		"git cannot run": {
			git: func(string) written.Git { return failingGitBinary{} },
		},
		"the existing record is corrupt": {
			git: func(dir string) written.Git { return awRepoGit{dir} },
			before: func(t *testing.T, dir string) {
				rd := awRecordDir(t, dir)
				if err := os.MkdirAll(rd, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(rd, "autoupdate-written.json"), []byte(corrupt), 0o600); err != nil {
					t.Fatal(err)
				}
			},
			check: func(t *testing.T, dir string, warns []string) {
				data, err := os.ReadFile(filepath.Join(awRecordDir(t, dir), "autoupdate-written.json"))
				if err != nil || string(data) != corrupt {
					t.Errorf("the corrupt record was changed: %q, %v", data, err)
				}
				if !slices.ContainsFunc(warns, func(w string) bool { return strings.Contains(w, "autoupdate-written.json") }) {
					t.Errorf("no WARN names the record file: %q", warns)
				}
			},
		},
		"the record directory turns read-only during the Apply": {
			git: func(dir string) written.Git { return awRepoGit{dir} },
			during: func(t *testing.T, dir string) {
				rd := awRecordDir(t, dir)
				if err := os.MkdirAll(rd, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"autoupdate-written.lock", "autoupdate-written.json"} {
					_ = os.Remove(filepath.Join(rd, name))
				}
				if err := os.Chmod(rd, 0o500); err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = os.Chmod(rd, 0o700) })
			},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if os.Geteuid() == 0 {
				t.Skip("root ignores directory permissions")
			}
			dir := awOverlay(t)
			if tc.before != nil {
				tc.before(t, dir)
			}
			bump := awBump(t, dir)
			want := awPublished()
			applier := &scriptedApplier{result: want, write: func() {
				bump()
				if tc.during != nil {
					tc.during(t, dir)
				}
			}}
			ctx, logs := awLogger()

			got, err := applyRecorded(ctx, applier, tc.git(dir), awPkg)
			if err != nil {
				t.Errorf("a recording failure failed the bump: %v", err)
			}
			if !awSameOutcome(got, want) {
				t.Errorf("applyRecorded returned %+v, want the result Apply returned", got)
			}
			if !slices.Equal(applier.calls, []string{awPkg}) {
				t.Errorf("Apply calls = %q, want exactly one for %s — a recording failure must never skip the Apply", applier.calls, awPkg)
			}
			warns := awWarnings(t, logs)
			if !slices.ContainsFunc(warns, func(w string) bool { return strings.Contains(w, awPkg) }) {
				t.Errorf("no WARN event names %s; WARN events: %q\nall logs:\n%s", awPkg, warns, logs)
			}
			if got != nil {
				if out := awSummary(t, got); !strings.Contains(out, awNotRecTx) {
					t.Errorf("the summary does not say the paths were %q:\n%s", awNotRecTx, out)
				}
			}
			if tc.check != nil {
				tc.check(t, dir, warns)
			}
		})
	}
}
