package llm

import (
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/fileutil"
)

// agentInstructionNames are the entries the claude CLI reads as orders rather
// than as data, lowercased: its memory files and its configuration directory.
var agentInstructionNames = []string{"claude.md", "claude.local.md", "agents.md", ".claude"}

// RemoveAgentInstructions deletes, at any depth under root, the files an agent
// would obey instead of read. Call it on a source tree before an agent gets it
// as a ReadDirs entry: the tree is upstream's, and --add-dir makes the CLI load
// the instructions it finds in a directory.
//
// An error means part of the tree was not searched, so it must not be handed over.
func RemoveAgentInstructions(root string) error {
	err := fileutil.RemoveUnder(root, func(_ string, d fs.DirEntry) bool {
		return slices.Contains(agentInstructionNames, strings.ToLower(d.Name()))
	})
	if err != nil {
		return fmt.Errorf("removing agent instructions under %s: %w", root, err)
	}
	return nil
}
