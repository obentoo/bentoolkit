package validate

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// maxSecondRuns bounds how often src_prepare runs again for one candidate.
const maxSecondRuns = 6

// proveLeftOut completes gates, those of a build that passed, for the patches
// its USE left out: src_prepare runs again with the USE that selects them.
//
// A build proves only what this host's USE selects. sci-libs/vtk-9.7.2 was
// published with five patches upstream had merged, all behind flags the
// maintainer leaves off, and src_prepare stopped for whoever enabled one.
func (r buildRun) proveLeftOut(ctx context.Context, req BuildRequest, deps BuildDeps, first *buildSandbox, category, pn, pvr string, gates []GateResult) ([]GateResult, error) {
	at := slices.IndexFunc(gates, func(g GateResult) bool { return g.Gate == GatePatches && g.Outcome == OutcomePass })
	leftOut, use := leftOutPatches(first.savedEnvironment(category, pn+"-"+pvr), pn, pvr, r.trace.patches)
	if at < 0 || len(leftOut) == 0 {
		return gates, nil
	}
	first.remove() // two trees of a browser fill a disk

	// All of them in one run, and each condition in its own when those flags
	// cannot be set together.
	runs := 0
	for pending := [][]guardedPatch{leftOut}; len(pending) > 0; {
		patches := pending[0]
		pending = pending[1:]
		second := secondRun{use: selecting(patches, use)}
		if len(second.use) > 0 && runs < maxSecondRuns {
			runs++
			if err := second.start(ctx, req, deps); err != nil {
				return nil, err
			}
			if second.failed != nil {
				gates[at] = *second.failed
				return gates, nil
			}
			if alone := byCondition(patches); !second.prepared && len(alone) > 1 {
				pending = append(alone, pending...)
				continue
			}
		}
		gates[at].Reason += second.proved(patches)
	}
	return gates, nil
}

// secondRun is one more src_prepare, with changes to this host's USE.
type secondRun struct {
	use []string
	// failed is the patches gate of a run that eapply stopped.
	failed *GateResult
	// prepared reports that src_prepare finished, having applied applied; cause
	// says why it did not, when that is known.
	prepared bool
	applied  []string
	cause    string
}

// start runs src_prepare. As in PatchFailureWithoutDependencies, only eapply's
// own die message counts against the candidate: any other death may be a
// dependency the flag needs, which says nothing about a patch.
func (s *secondRun) start(ctx context.Context, req BuildRequest, deps BuildDeps) error {
	var transcript string
	run := deps.attachedRunner()
	deps.RunAttached = func(cmd *exec.Cmd) ([]byte, error) {
		out, err := run(cmd)
		transcript = stripANSI(string(out))
		return out, err
	}
	req.Depth, req.Use = DepthPatches, s.use
	gates, err := RunBuildGates(ctx, req, deps)
	if err != nil {
		return err
	}
	for _, g := range gates {
		if g.Gate == GatePatches && g.Outcome == OutcomeFailed && failedPatch(transcript) != "" {
			g.Reason = "with " + s.String() + ", which this host leaves off, " + g.Reason
			s.failed = &g
		}
	}
	trace := tracePhases(transcript)
	s.prepared, s.applied = trace.completed[phasePrepare], trace.patches
	s.cause = EarlyDeathCause(transcript)
	return nil
}

// withUse adds changes to the USE env gives a build.
func withUse(env, changes []string) []string {
	env = withIncremental(env, "USE", changes...)
	if slices.Contains(changes, "test") {
		// Portage sets USE=test from FEATURES, whatever USE says.
		env = withIncremental(env, "FEATURES", "test")
	}
	return env
}

func (s *secondRun) String() string { return fmt.Sprintf("USE=%q", strings.Join(s.use, " ")) }

// proved is what the patches gate's reason gains from the run about patches.
func (s *secondRun) proved(patches []guardedPatch) string {
	var applied, uncovered []string
	for _, p := range patches {
		if name := path.Base(p.name); s.prepared && slices.Contains(s.applied, name) {
			applied = append(applied, name)
		} else {
			uncovered = append(uncovered, p.String())
		}
	}
	said := ""
	if len(applied) > 0 {
		said = fmt.Sprintf("; with %s it applied %s as well", s, namedFiles(applied))
	}
	if len(uncovered) > 0 {
		said += "; this pass does not cover " + namedFiles(uncovered)
		if !s.prepared && len(s.use) > 0 {
			said += fmt.Sprintf(": src_prepare could not be tried with %s", s)
			if s.cause != "" {
				said += ": " + s.cause
			}
		}
	}
	return said
}

// byCondition splits patches by the condition that guards them, in order.
func byCondition(patches []guardedPatch) [][]guardedPatch {
	var groups [][]guardedPatch
	for _, p := range patches {
		at := slices.IndexFunc(groups, func(g []guardedPatch) bool { return g[0].when == p.when })
		if at < 0 {
			at, groups = len(groups), append(groups, nil)
		}
		groups[at] = append(groups[at], p)
	}
	return groups
}

// maxEnvironment bounds the ${T}/environment read back; a real one is under 1 MiB.
const maxEnvironment = 16 << 20

// savedEnvironment is the ${T}/environment of the build of category/pf, or ""
// when it is not a plain file of a sane size inside the build tree, which the
// bump's own code could write to.
func (s *buildSandbox) savedEnvironment(category, pf string) string {
	root, err := os.OpenRoot(s.tmpdir)
	if err != nil {
		return ""
	}
	defer func() { _ = root.Close() }()
	name := filepath.Join("portage", category, pf, "temp", "environment")
	if info, err := root.Lstat(name); err != nil || !info.Mode().IsRegular() || info.Size() > maxEnvironment {
		return ""
	}
	env, err := root.ReadFile(name)
	if err != nil {
		return ""
	}
	return string(env)
}
