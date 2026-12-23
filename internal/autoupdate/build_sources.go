package autoupdate

import "github.com/obentoo/bentoolkit/internal/autoupdate/llm"

// failedSources is the unpacked source tree of a failed build, held for as long
// as the build fixer reads it. The zero value holds nothing.
type failedSources struct {
	dir     string
	discard func()
}

// drop deletes the tree. It may be called again, and on the zero value.
func (s failedSources) drop() {
	if s.discard != nil {
		s.discard()
	}
}

// sourceKeeper is the validate seam that holds a failed build's sources in into
// for the build fixer, or nil when no fixer will read them and they are better
// deleted with the build. The caller drops them.
func (a *Applier) sourceKeeper(pkg, version string, into *failedSources) func(dir string, discard func()) {
	if a.buildFixer == nil {
		return nil
	}
	return func(dir string, discard func()) {
		if err := llm.RemoveAgentInstructions(dir); err != nil {
			discard()
			a.logger().Warn("build gates: the failed build's sources are withheld from the build fixer",
				"package", pkg, "version", version, "err", err)
			return
		}
		into.drop() // of an earlier src_prepare: see buildAttempt.settle
		*into = failedSources{dir: dir, discard: discard}
	}
}
