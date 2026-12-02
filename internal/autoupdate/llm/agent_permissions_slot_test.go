package llm

import (
	"path/filepath"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// TestAgentPermissionArgsAcceptsSlottedStagedDir reproduces the 2026-12-02
// failure: for a slot-qualified registry key the staged package directory
// embedded ":<slot>", which agentDirChars refuses, so the build fixer for
// net-libs/nodejs:26 never started. The directory is built the way the build
// fixer builds it: the staged tree of the key, then the suffix-free package
// directory inside it.
func TestAgentPermissionArgsAcceptsSlottedStagedDir(t *testing.T) {
	const stagingRoot = "/home/maintainer/.config/bentoo/autoupdate/staging"
	for _, key := range []string{
		"net-libs/nodejs:26",
		"net-libs/webkit-gtk:6",
		"net-libs/webkit-gtk:4.1",
		"app-editors/zed@stable",
		"net-libs/webkit-gtk:4.1@lts",
	} {
		root, err := validate.StagedTreePath(stagingRoot, key, "26.14.0")
		if err != nil {
			t.Fatalf("StagedTreePath(%q): %v", key, err)
		}
		category, pkg, ok := ebuilds.SplitPkgAtom(key)
		if !ok {
			t.Fatalf("SplitPkgAtom(%q) refused the key", key)
		}
		dir := filepath.Join(root, category, pkg)
		if _, err := AgentPermissionArgs(AgentPermissions{Agent: "build fixer", Dir: dir, Tools: []string{"Read", "Edit"}}); err != nil {
			t.Errorf("AgentPermissionArgs for %q (dir %s): %v", key, dir, err)
		}
	}
}
