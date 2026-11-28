//go:build !linux

package procgroup

import "os/exec"

// ForegroundTree is Foreground outside Linux: without /proc there is no
// portable way to list a child's descendants, so a cancel reaches the direct
// child only and a descendant it started keeps running.
func ForegroundTree(cmd *exec.Cmd) {
	Foreground(cmd)
}
