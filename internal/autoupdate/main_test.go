package autoupdate

import (
	"context"
	"fmt"
	"os"
	"testing"

	"go.uber.org/goleak"
)

// TestMain runs the autoupdate package test suite under goleak so a goroutine
// that outlives the tests (an unclosed httptest.Server, an unjoined worker, a
// timer never stopped) fails the run instead of leaking silently. This guards
// the R3 context spine: a cancelled context must let every in-flight HTTP/exec
// goroutine return.
//
// The scratch root is a directory of the run's own: the host's PORTAGE_TMPDIR
// is where the operator's runs work, and an interrupted suite left directories
// there (2026-12-27).
func TestMain(m *testing.M) {
	root, err := os.MkdirTemp("", "bentoo-autoupdate-test-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "TestMain: creating a scratch root: %v\n", err)
		os.Exit(1)
	}
	fixSandboxRoot = func(context.Context) string { return root }
	goleak.VerifyTestMain(m, goleak.Cleanup(func(code int) {
		_ = os.RemoveAll(root)
		os.Exit(code)
	}))
}
