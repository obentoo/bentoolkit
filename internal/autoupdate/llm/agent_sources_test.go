package llm

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestAgentPermissionArgs_ReadDirsAreReadOnly(t *testing.T) {
	args, err := AgentPermissionArgs(AgentPermissions{
		Agent: "build fixer", Dir: "/stage/pkg", ReadDirs: []string{"/var/tmp/x/work"}, Tools: []string{"Read", "Edit"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for rule, want := range map[string]bool{
		"Read(//var/tmp/x/work/**)": true,
		"Edit(//var/tmp/x/work/**)": false,
		"Read(//stage/pkg/**)":      true,
		"Edit(//stage/pkg/**)":      true,
	} {
		if got := slices.Contains(args, rule); got != want {
			t.Errorf("rule %s present = %v, want %v; args = %q", rule, got, want, args)
		}
	}

	if _, err := AgentPermissionArgs(AgentPermissions{
		Agent: "build fixer", Dir: "/stage/pkg", ReadDirs: []string{"/var/tmp/a b"}, Tools: []string{"Read"},
	}); err == nil {
		t.Error("a read directory with a space was accepted; the CLI would split it into a second rule")
	}
	args, err = AgentPermissionArgs(AgentPermissions{Agent: "no reader", ReadDirs: []string{"/var/tmp/x/work"}, Tools: []string{"WebFetch"}})
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(args, "Read(//var/tmp/x/work/**)") {
		t.Errorf("an agent without Read was granted it: %q", args)
	}
}

// Upstream's own agent files are data to bentoo and orders to the CLI, which
// loads them from an added directory in bare mode.
func TestRemoveAgentInstructions(t *testing.T) {
	root := t.TempDir()
	write := func(name string) string {
		t.Helper()
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	var gone, kept []string
	for _, name := range []string{"CLAUDE.md", "foo-1.2/CLAUDE.md", "foo-1.2/sub/claude.local.md", "foo-1.2/AGENTS.md", "foo-1.2/.claude/settings.json", ".claude/rules/r.md"} {
		gone = append(gone, write(name))
	}
	for _, name := range []string{"foo-1.2/main.c", "foo-1.2/CLAUDE.md.in", "foo-1.2/docs/claude.c"} {
		kept = append(kept, write(name))
	}
	if err := RemoveAgentInstructions(root); err != nil {
		t.Fatal(err)
	}
	for _, path := range gone {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s survived (err = %v)", path, err)
		}
	}
	for _, path := range kept {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("%s: %v; it is upstream's source", path, err)
		}
	}
	if err := RemoveAgentInstructions(filepath.Join(root, "absent")); err == nil {
		t.Error("a tree that cannot be read reported no error")
	}
}
