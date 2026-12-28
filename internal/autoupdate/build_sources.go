package autoupdate

import (
	"cmp"
	"context"

	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
	"github.com/obentoo/bentoolkit/internal/common/scratch"
)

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

// fetchEnvironmentSources copies the sources a failed build left in the
// separate build environment to this host, into into, where the build fixer
// reads them. Without them a fixer cannot rebase a patch and works around it.
//
// It does nothing on the host backend or when into already holds a tree. A copy
// that fails costs the fixer the sources and nothing else: a WARN.
func (a *Applier) fetchEnvironmentSources(ctx context.Context, pkg, version string, into *failedSources) {
	env := a.environment()
	if env == nil || into.dir != "" {
		return
	}
	dir, err := scratch.Make(cmp.Or(fixSandboxRoot(ctx), "/var/tmp"), scratchSources, a.logger())
	if err != nil {
		a.logger().Warn("build gates: no directory for the failed build's sources; the build fixer works without them",
			"package", pkg, "version", version, "err", err)
		return
	}
	discard := func() {
		if err := scratch.Remove(dir); err != nil {
			a.logger().Warn("build gates: the copied sources could not be deleted", "path", dir, "err", err)
		}
	}
	if err := env.Sources(ctx, pkg+"-"+version, dir); err != nil {
		discard()
		a.logger().Warn("build gates: the failed build's sources could not be copied; the build fixer works without them",
			"package", pkg, "version", version, "environment", a.buildBackend.Name(), "err", err)
		return
	}
	if keep := a.sourceKeeper(pkg, version, into); keep != nil {
		keep(dir, discard)
		return
	}
	discard()
}
