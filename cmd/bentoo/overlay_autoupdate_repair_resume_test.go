package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/repair"
)

const repairSessionID = "a1a2535e-0000-4000-8000-000000000001"

// writeTranscript records the fixer's session under dir as claude does.
func writeTranscript(t *testing.T, dir string) {
	t.Helper()
	project := filepath.Join(dir, "projects", "-staged-tree")
	if err := os.MkdirAll(project, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, repairSessionID+".jsonl"), []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// setRepairKyomei adds the kyomei block to the fixture's configuration file.
func setRepairKyomei(t *testing.T, enabled bool, dir string) {
	t.Helper()
	path := filepath.Join(os.Getenv("XDG_CONFIG_HOME"), "bentoo", "config.yaml")
	block := fmt.Sprintf("autoupdate:\n  llm:\n    kyomei:\n      enabled: %v\n      account: \"1\"\n      config_dir: %s\n", enabled, dir)
	if err := os.WriteFile(path, []byte(readFileOrEmpty(path)+block), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestRepairResumesTheFixerSessionWhereItIsRecorded: the session is resumed in
// the configuration directory that holds it, and not at all when none does.
func TestRepairResumesTheFixerSessionWhereItIsRecorded(t *testing.T) {
	for _, tc := range []struct {
		name string
		// recordedIn is which directory holds the transcript.
		recordedIn string
		kyomeiExit int
		disabled   bool
		wantResume bool
		wantKyomei bool
	}{
		{name: "in the directory kyomei serves", recordedIn: "kyomei", wantResume: true, wantKyomei: true},
		{name: "in the operator's own", recordedIn: "operator", wantResume: true},
		{name: "nowhere"},
		{name: "kyomei cannot deliver the account", recordedIn: "kyomei", kyomeiExit: 1},
		{name: "kyomei was turned off since", recordedIn: "kyomei", disabled: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			auOpts := testAutoupdateOptions()
			f := repairFixture(t, auOpts, 1)
			operator, served := t.TempDir(), t.TempDir()
			t.Setenv("CLAUDE_CONFIG_DIR", operator)
			switch tc.recordedIn {
			case "kyomei":
				writeTranscript(t, served)
			case "operator":
				writeTranscript(t, operator)
			}
			writeStub(t, f.toolDir, "kyomei", fmt.Sprintf("exit %d\n", tc.kyomeiExit))
			writeStub(t, f.toolDir, "claude", fmt.Sprintf("echo \"$CLAUDE_CONFIG_DIR\" > %q.dir\nprintf '%%s\\0' \"$@\" > %q.argv\n", f.record, f.record))
			setRepairKyomei(t, !tc.disabled, served)
			b, err := repair.ReadBundle(f.bundlePath)
			if err != nil {
				t.Fatal(err)
			}
			b.FixerSession = repairSessionID
			if err := repair.WriteBundle(b); err != nil {
				t.Fatal(err)
			}

			_, out := runRepair(t, auOpts, ttyDeps(true, true), "y\n")

			argv := strings.Split(readFileOrEmpty(f.record+".argv"), "\x00")
			if len(argv) < 2 {
				t.Fatalf("no session ran:\n%s", out)
			}
			if got := slices.Contains(argv, "--resume"); got != tc.wantResume {
				t.Errorf("--resume passed = %v, want %v", got, tc.wantResume)
			}
			wantDir := operator
			if tc.wantKyomei {
				wantDir = served
			}
			if got := strings.TrimSpace(readFileOrEmpty(f.record + ".dir")); got != wantDir {
				t.Errorf("the session's CLAUDE_CONFIG_DIR = %q, want %q", got, wantDir)
			}
		})
	}
}

// TestHasClaudeSessionRefusesAnIDThatIsNotOne: the id comes from a plain file.
func TestHasClaudeSessionRefusesAnIDThatIsNotOne(t *testing.T) {
	dir := t.TempDir()
	writeTranscript(t, dir)
	if !hasClaudeSession(dir, repairSessionID) {
		t.Fatal("fixture: the recorded session was not found")
	}
	for _, id := range []string{"", "../-staged-tree/" + repairSessionID, "--print", "*"} {
		if hasClaudeSession(dir, id) {
			t.Errorf("%q was taken for a recorded session", id)
		}
	}
}
