package git

import (
	"context"
	"fmt"
)

// Run runs one local git command in the runner's working directory, bounded
// by the local timeout, and returns its standard output. It is the narrow,
// read-mostly entry point packages such as internal/common/written take
// through a one-method interface, so they can be tested against a fake.
func (g *GitRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	stdout, _, err := g.runCommand(ctx, localTimeout, args...)
	if err != nil {
		cmd := ""
		if len(args) > 0 {
			cmd = args[0]
		}
		return []byte(stdout), fmt.Errorf("git %s in %s: %w", cmd, g.workDir, err)
	}
	return []byte(stdout), nil
}
