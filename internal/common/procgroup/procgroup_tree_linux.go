//go:build linux

package procgroup

import (
	"bytes"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
)

// ForegroundTree is Foreground for a child whose own children must not outlive
// a cancel, such as git running a pre-commit hook. The child stays in the
// caller's process group, so a passphrase or pinentry prompt keeps working.
//
// On cancel it lists the child's descendants from /proc BEFORE signalling, as
// they are reparented once the child dies, sends each of them and the child
// SIGTERM, and GracePeriod later SIGKILLs every listed process still running
// together with the children it started since. The direct child gets SIGKILL
// from os/exec at WaitDelay, as in Foreground. A process is matched by pid and
// start time, so a pid reused within the grace is never signalled.
func ForegroundTree(cmd *exec.Cmd) {
	Foreground(cmd)
	terminateChild := cmd.Cancel
	delay := grace
	cmd.Cancel = func() error {
		// Process is non-nil: os/exec calls Cancel only after a successful Start.
		tree := descendants(cmd.Process.Pid)
		signalTree(tree, syscall.SIGTERM)
		if len(tree) > 0 {
			time.AfterFunc(delay, func() { killTree(tree) })
		}
		return terminateChild()
	}
}

// proc names one process: its pid and its start time in clock ticks since
// boot, which tells it apart from a later process given the same pid.
type proc struct {
	pid   int
	start uint64
}

// statFields returns the parent pid and the start time of pid from
// /proc/<pid>/stat, and false when the process is gone or unreadable.
func statFields(pid int) (ppid int, start uint64, ok bool) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, 0, false
	}
	// The command name, field 2, may hold spaces and parentheses: the fields
	// that follow start after its LAST ')'. There, state is index 0, ppid 1
	// and starttime (field 22 of proc(5)) 19.
	i := bytes.LastIndexByte(data, ')')
	if i < 0 {
		return 0, 0, false
	}
	fields := bytes.Fields(data[i+1:])
	if len(fields) < 20 {
		return 0, 0, false
	}
	ppid, err = strconv.Atoi(string(fields[1]))
	if err != nil {
		return 0, 0, false
	}
	start, err = strconv.ParseUint(string(fields[19]), 10, 64)
	if err != nil {
		return 0, 0, false
	}
	return ppid, start, true
}

// descendants returns every process below root, children before their own
// children. A process that ends while /proc is read is simply not listed.
func descendants(root int) []proc {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	children := make(map[int][]proc)
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if ppid, start, ok := statFields(pid); ok {
			children[ppid] = append(children[ppid], proc{pid: pid, start: start})
		}
	}
	var tree []proc
	queue := []int{root}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, c := range children[next] {
			tree = append(tree, c)
			queue = append(queue, c.pid)
		}
	}
	return tree
}

// same reports whether p still names the process it named when listed.
func same(p proc) bool {
	_, start, ok := statFields(p.pid)
	return ok && start == p.start
}

// signalTree sends sig to every process of tree that is still the one listed.
// A timer or a cancel runs it, so no caller is left to take an error: ESRCH
// means the process already ended, EPERM that it now runs as another user.
func signalTree(tree []proc, sig syscall.Signal) {
	for _, p := range tree {
		if same(p) {
			syscall.Kill(p.pid, sig) //nolint:errcheck // no caller to take it: see the doc above
		}
	}
}

// killTree is ForegroundTree's escalation: SIGKILL to every listed process
// still running and to any child it started after the SIGTERM.
func killTree(tree []proc) {
	var all []proc
	for _, p := range tree {
		if same(p) {
			all = append(all, p)
			all = append(all, descendants(p.pid)...)
		}
	}
	signalTree(all, syscall.SIGKILL)
}
