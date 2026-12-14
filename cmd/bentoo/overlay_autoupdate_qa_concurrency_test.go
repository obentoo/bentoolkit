package main

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// autoupdate.qa.concurrency reaches every Applier the command builds; unset,
// the Applier keeps validate.DefaultQAConcurrency.
func TestApplierValidateOptions_CarryTheQAConcurrency(t *testing.T) {
	for _, tc := range []struct{ configured, want int }{
		{0, validate.DefaultQAConcurrency},
		{1, 1},
		{5, 5},
	} {
		ar := &autoupdateRun{validate: autoupdateValidatePolicy{QAConcurrency: tc.configured}}
		a, err := autoupdate.NewApplier(t.TempDir(), t.TempDir(), ar.applierValidateOptions(t.TempDir())...)
		if err != nil {
			t.Fatalf("NewApplier: %v", err)
		}
		if got := a.QAConcurrency(); got != tc.want {
			t.Errorf("configured %d: the Applier runs %d pkgcheck scans at once, want %d", tc.configured, got, tc.want)
		}
	}
}

// A config with autoupdate.qa.concurrency: 0 stops the command before any
// work, naming the key.
func TestQAConcurrency_ZeroInTheConfigIsRefusedByName(t *testing.T) {
	c := newTestCLI(t)
	appendHarnessConfig(t, c, "autoupdate:\n  qa:\n    concurrency: 0\n")
	_, stderr, code := c.Run("overlay", "autoupdate", "--check")
	if code == 0 || !strings.Contains(stderr, "autoupdate.qa.concurrency must be an integer of at least 1") {
		t.Errorf("autoupdate.qa.concurrency: 0 exited %d:\n%s", code, stderr)
	}
}
