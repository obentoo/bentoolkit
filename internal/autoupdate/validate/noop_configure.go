package validate

import (
	"fmt"
	"os"
	"regexp"
)

// noopConfigurePattern matches a src_configure whose whole body is a no-op:
// `src_configure() { :; }`, `src_configure() { :; }` across lines, or an empty
// body. Anything else — a call, a comment-only body, a default — is not a no-op.
var noopConfigurePattern = regexp.MustCompile(`(?m)^src_configure\(\)\s*\{\s*(?::\s*;?\s*)?\}`)

// ebuildHasNoopConfigure reports whether the ebuild at path defines src_configure
// as a no-op.
func ebuildHasNoopConfigure(path string) (bool, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: the ebuild under validation, read-only
	if err != nil {
		return false, fmt.Errorf("read ebuild %s: %w", path, err)
	}
	return noopConfigurePattern.Match(data), nil
}
