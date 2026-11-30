package main

import (
	"bytes"
	"strings"
	"testing"
)

// TestAutoupdateNoActionWithAFlagIsRefused pins that a flag without an action
// — `overlay autoupdate --ui=fullscreen`, `--force` — prints the help AND
// fails saying nothing ran. Exiting 0 under the help read as a run that worked
// and showed nothing, which is how a "fullscreen does not work" report began.
func TestAutoupdateNoActionWithAFlagIsRefused(t *testing.T) {
	auOpts := testAutoupdateOptions()
	s056AutoupdateEnv(t, auOpts)
	auOpts.check = false

	auCmd := testAutoupdateCmd()
	var help bytes.Buffer
	auCmd.SetOut(&help)
	if err := auCmd.Flags().Set("force", "true"); err != nil {
		t.Fatal(err)
	}

	err := runAutoupdate(auCmd, nil, auOpts, defaultDeps())
	if err == nil || !strings.Contains(err.Error(), "no action was given") {
		t.Fatalf("runAutoupdate(--force) = %v, want the no-action refusal", err)
	}
	for _, action := range []string{"--check", "--apply", "--list"} {
		if !strings.Contains(err.Error(), action) {
			t.Errorf("refusal %q does not name %s", err, action)
		}
	}
	if help.Len() == 0 {
		t.Error("the help was not printed above the refusal")
	}
}

// TestAutoupdateNoFlagsShowsHelp pins the unchanged half: a bare `overlay
// autoupdate` is a request for the help, and it exits 0.
func TestAutoupdateNoFlagsShowsHelp(t *testing.T) {
	auOpts := testAutoupdateOptions()
	s056AutoupdateEnv(t, auOpts)
	auOpts.check = false

	auCmd := testAutoupdateCmd()
	var help bytes.Buffer
	auCmd.SetOut(&help)

	if err := runAutoupdate(auCmd, nil, auOpts, defaultDeps()); err != nil {
		t.Fatalf("runAutoupdate() = %v, want nil", err)
	}
	if help.Len() == 0 {
		t.Error("no help was printed")
	}
}
