//go:build linux

package procgroup_test

import (
	"context"
	"os/exec"
	"syscall"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/procgroup"
)

// ForegroundTree reaches the grandchild that Foreground leaves running: one
// honouring SIGTERM ends at once, one ignoring it is killed after the grace.
func TestForegroundTreeStopsGrandchildren(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, script string
		min          bool
	}{
		{"grandchild honouring SIGTERM", scriptGrandchild, false},
		{"grandchild ignoring SIGTERM", scriptStubbornGrandchild, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			cmd, out := startSh(t, ctx, tc.script, procgroup.ForegroundTree)
			grandchild := out.pid(t)

			cancel()
			elapsed, _ := waitWithin(t, cmd)
			if elapsed > waitBound {
				t.Errorf("Wait returned after %v, want <= %v", elapsed, waitBound)
			}
			if tc.min && elapsed < earliestKill {
				t.Errorf("Wait returned after %v: the TERM-ignoring grandchild was killed before the %v grace", elapsed, grace)
			}
			if !tc.min && elapsed > fastReturn {
				t.Errorf("Wait returned after %v, want < %v: SIGTERM should end a grandchild that honours it", elapsed, fastReturn)
			}
			assertGone(t, grandchild, tc.name)
		})
	}
}

// ForegroundTree keeps the child in the caller's process group, as Foreground
// does, so a passphrase or pinentry prompt still reads the terminal.
func TestForegroundTreeStaysInCallerGroup(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "sleep", "60")
	procgroup.ForegroundTree(cmd)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { cancel(); _ = cmd.Wait() }()
	pgid, err := syscall.Getpgid(cmd.Process.Pid)
	if err != nil {
		t.Fatalf("getpgid: %v", err)
	}
	if want := syscall.Getpgrp(); pgid != want {
		t.Errorf("child pgid = %d, want the caller's %d", pgid, want)
	}
}
