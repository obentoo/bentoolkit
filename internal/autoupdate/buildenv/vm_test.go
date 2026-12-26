package buildenv

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeShidashi writes a shidashi that honours the contract the vm backend
// relies on, measured against the real one on 2026-11-14: `vm start --dev`
// prints one JSON line (exit 3 with no ISO), `vm run` hands the guest's shell
// its arguments joined by spaces and exits with the command's code (255 once
// the VM is gone), `vm stop` powers it off. The guest is this host.
// From 0.4.0 its help also offers `--worker`, and a start relayed to a worker
// adds "worker" to the JSON line; withDev false is a Shidashi older than both.
func fakeShidashi(t *testing.T, withDev bool) (bin, state string) {
	t.Helper()
	dir := t.TempDir()
	state = filepath.Join(dir, "state")
	help := "--dev  A VM ready to build ebuilds  --worker NAME  On a paired worker"
	if !withDev {
		help = "--uefi  Boot with OVMF"
	}
	script := `#!/bin/sh
state='` + state + `'
[ "$1" = vm ] || exit 2
shift
cmd=$1; shift
case "$cmd" in
start)
	[ "$1" = --help ] && { echo '` + help + `'; exit 0; }
	[ -n "$FAKE_SHIDASHI_NO_ISO" ] && { echo 'error: no minimal ISO' >&2; exit 3; }
	[ -n "$FAKE_SHIDASHI_WARNS" ] && printf '%s\n\n' "$FAKE_SHIDASHI_WARNS" >&2
	echo running > "$state"
	worker=$SHIDASHI_DEV_WORKER
	while [ $# -gt 0 ]; do [ "$1" = --worker ] && worker=$2; shift; done
	echo "$worker" > "$state.worker"
	extra=
	[ -n "$worker" ] && extra=', "worker": "'"$worker"'"'
	echo '{"name": "x", "cid": 42, "iso": "/isos/bentoo-2026.11.12-minimal-systemd-v3.iso", "pin": "p20261101.28ad071a", "ready": true'"$extra"'}'
	;;
run)
	while [ "$1" != -- ]; do shift; done
	shift
	[ "$(cat "$state" 2>/dev/null)" = running ] || { echo 'Failed to connect to vsock:42:22' >&2; exit 255; }
	exec sh -c "$*"
	;;
stop)
	echo stopped > "$state"
	;;
esac
`
	bin = filepath.Join(dir, "shidashi")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return bin, state
}

func startedVM(t *testing.T) (*VM, string) {
	t.Helper()
	bin, state := fakeShidashi(t, true)
	v, err := NewVM(t.Context(), bin, "", "", VMSeams{})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return v, state
}

// TestVM_TheArgvReachesTheGuestUnchanged: the guest's shell re-parses what
// shidashi hands it, so every word is quoted here; spaces, quotes, $ and
// newlines arrive as they left, and so do the environment and the directory.
func TestVM_TheArgvReachesTheGuestUnchanged(t *testing.T) {
	v, _ := startedVM(t)
	dir := filepath.Join(t.TempDir(), "a dir with 'quotes'")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	argv := []string{"sh", "-c", `printf '%s|' "$@" "$PWD" "$GREETING" "${HOME-unset}"`, "sh", "a b", "$HOME", "it's", "two\nlines", ""}
	cmd := v.Command(t.Context(), argv, []string{"GREETING=hello world"}, dir)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s", err, out.String())
	}
	want := "a b|$HOME|it's|two\nlines||" + dir + "|hello world|unset|"
	if out.String() != want {
		t.Errorf("guest saw %q\nwant      %q", out.String(), want)
	}
}

// TestVM_TheCommandIsStreamedWithNoTimeout: a legitimate build runs for hours,
// so the run has no limit and its output is passed through as it is written.
func TestVM_TheCommandIsStreamedWithNoTimeout(t *testing.T) {
	v, _ := startedVM(t)
	got := strings.Join(v.Command(t.Context(), []string{"true"}, nil, "").Args, " ")
	for _, want := range []string{"vm run --name " + v.name, "--stream", "--timeout 0", "-- "} {
		if !strings.Contains(got, want) {
			t.Errorf("run %q lacks %q", got, want)
		}
	}
}

// TestVM_StartNamesWhatItBooted: the proof record names the ISO and its pin.
func TestVM_StartNamesWhatItBooted(t *testing.T) {
	v, _ := startedVM(t)
	if want := "bentoo-2026.11.12-minimal-systemd-v3.iso (p20261101.28ad071a)"; v.Identity() != want {
		t.Errorf("identity = %q, want %q", v.Identity(), want)
	}
}

// TestVM_WhatShidashiWarnsOfIsLogged: a build VM that comes up without the
// ISO's binary packages compiles every dependency, for hours. Shidashi says so
// on stderr, which was dropped when the start succeeded (2026-12-25).
func TestVM_WhatShidashiWarnsOfIsLogged(t *testing.T) {
	bin, _ := fakeShidashi(t, true)
	const warning = "the ISO's binhost bentoo did not answer: a package only it has is compiled in this VM"
	for _, warns := range []string{"", warning} {
		t.Setenv("FAKE_SHIDASHI_WARNS", warns)
		var log bytes.Buffer
		v, err := NewVM(t.Context(), bin, "", "", VMSeams{Log: slog.New(slog.NewJSONHandler(&log, nil))})
		if err != nil {
			t.Fatal(err)
		}
		if err := v.Start(t.Context()); err != nil {
			t.Fatal(err)
		}
		lines := strings.Count(log.String(), "\n")
		if warns == "" && lines != 0 {
			t.Errorf("a quiet start logged %s", log.String())
		}
		if warns != "" && (lines != 1 || !strings.Contains(log.String(), `"level":"WARN"`) || !strings.Contains(log.String(), warning) || !strings.Contains(log.String(), v.name)) {
			t.Errorf("logged %q, want one WARN with the warning and the VM's name", log.String())
		}
	}
}

// TestVM_NoISOToBootIsErrNoISO: Shidashi's exit 3, and a configured ISO that
// is not there, are both the missing image of this backend.
func TestVM_NoISOToBootIsErrNoISO(t *testing.T) {
	bin, _ := fakeShidashi(t, true)
	v, err := NewVM(t.Context(), bin, "", "", VMSeams{})
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_SHIDASHI_NO_ISO", "1")
	if err := v.Start(t.Context()); !errors.Is(err, ErrNoISO) {
		t.Errorf("start with no ISO: err = %v, want ErrNoISO", err)
	}
	if _, err := NewVM(t.Context(), bin, filepath.Join(t.TempDir(), "absent.iso"), "", VMSeams{}); !errors.Is(err, ErrNoISO) {
		t.Errorf("an absent configured ISO: err = %v, want ErrNoISO", err)
	}
}

// TestVM_AShidashiWithoutDevIsRefused: the installed Shidashi may predate the
// build VM; that is said before anything boots.
func TestVM_AShidashiWithoutDevIsRefused(t *testing.T) {
	bin, _ := fakeShidashi(t, false)
	if _, err := NewVM(t.Context(), bin, "", "", VMSeams{}); err == nil || !strings.Contains(err.Error(), "update Shidashi") {
		t.Errorf("err = %v, want a refusal asking to update Shidashi", err)
	}
	if _, err := NewVM(t.Context(), filepath.Join(t.TempDir(), "shidashi"), "", "", VMSeams{}); err == nil {
		t.Error("an absent shidashi was accepted")
	}
}

// TestVM_ADeadVMIsNotAlive: after the VM is gone a command exits like a failed
// one would, so the session asks the VM itself.
func TestVM_ADeadVMIsNotAlive(t *testing.T) {
	bin, state := fakeShidashi(t, true)
	v, err := NewVM(t.Context(), bin, "", "", VMSeams{})
	if err != nil {
		t.Fatal(err)
	}
	s := NewSession(v)
	if err := s.startLocked(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !s.Alive(t.Context()) {
		t.Fatal("a running VM is not alive")
	}
	if err := os.WriteFile(state, []byte("crashed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if s.Alive(t.Context()) {
		t.Error("a VM that stopped answering is still alive")
	}
	if err := s.Close(t.Context()); err != nil {
		t.Errorf("close: %v", err)
	}
}

func TestShellQuote(t *testing.T) {
	for in, want := range map[string]string{
		"plain/path-1.0_p2": "plain/path-1.0_p2",
		"":                  "''",
		"a b":               "'a b'",
		"it's":              `'it'\''s'`,
		"$HOME":             "'$HOME'",
	} {
		if got := shellQuote(in); got != want {
			t.Errorf("shellQuote(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestVM_AConfiguredWorkerIsWhereTheVMRuns: autoupdate.build.vm.worker reaches
// Shidashi as --worker, and the proof record names the worker the VM ran on.
func TestVM_AConfiguredWorkerIsWhereTheVMRuns(t *testing.T) {
	t.Setenv("SHIDASHI_DEV_WORKER", "")
	bin, state := fakeShidashi(t, true)
	v, err := NewVM(t.Context(), bin, "", " bentoo-lab ", VMSeams{})
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(state + ".worker")
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(got)) != "bentoo-lab" {
		t.Errorf("shidashi was asked for worker %q, want bentoo-lab", strings.TrimSpace(string(got)))
	}
	if want := "bentoo-2026.11.12-minimal-systemd-v3.iso (p20261101.28ad071a) on worker bentoo-lab"; v.Identity() != want {
		t.Errorf("identity = %q, want %q", v.Identity(), want)
	}
}

// TestVM_AWorkerChosenByShidashiIsRecordedToo: with no worker configured,
// SHIDASHI_DEV_WORKER may still send the VM to one; the record says so.
func TestVM_AWorkerChosenByShidashiIsRecordedToo(t *testing.T) {
	t.Setenv("SHIDASHI_DEV_WORKER", "bentoo-lab")
	v, _ := startedVM(t)
	if !strings.HasSuffix(v.Identity(), " on worker bentoo-lab") {
		t.Errorf("identity = %q, want it to name the worker", v.Identity())
	}
}

// TestVM_AWorkerNeedsAShidashiThatRelays: a Shidashi older than 0.4.0 has
// `vm start --dev` but not --worker; that is said before anything boots,
// instead of a VM booting on this host against the configuration.
func TestVM_AWorkerNeedsAShidashiThatRelays(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "shidashi")
	script := "#!/bin/sh\necho '--dev  A VM ready to build ebuilds'\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := NewVM(t.Context(), bin, "", "", VMSeams{}); err != nil {
		t.Errorf("no worker configured: err = %v, want none", err)
	}
	if _, err := NewVM(t.Context(), bin, "", "bentoo-lab", VMSeams{}); err == nil || !strings.Contains(err.Error(), "0.4.0") {
		t.Errorf("err = %v, want a refusal asking for Shidashi 0.4.0", err)
	}
}
