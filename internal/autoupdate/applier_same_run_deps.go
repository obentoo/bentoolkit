package autoupdate

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// sameRunCandidateNote is the wording every reason naming another candidate of
// the run as unpublished carries (validate.DependencyAction, the coupled proof
// and sameRunDependencyGate). ChainSameRunWaits finds the reasons to extend by
// it.
const sameRunCandidateNote = "(a candidate of this same run"

// sameRunDependencyGate is the dependency resolve for a bump whose depth runs
// no build gate (a binary record at depth none, a source record held at
// options): at those depths runBuildGates returns before hostDependencyGates,
// so nothing ever asked whether the candidate needs another candidate of this
// run. net-vpn/nordvpn-gui-bin pins ~net-vpn/nordvpn-bin-${PV} without being
// coupled to it: with both bumped in one run and nordvpn-bin waiting, the gui
// went READY on its fetch gate alone and `--apply all` could publish an ebuild
// nobody can install until its dependency is published.
//
// It returns a declined dependencies gate, and true, when the resolve lists a
// candidate of this run that is not a cooldown_with partner (those are
// published together or not at all by the coupled barrier). The gate is
// declined over the host and Undetermined, so the bump is WAIT and its fetch or
// option pass does not prove it; the next check, once the dependency is
// published, resolves it from the overlay and passes.
//
// Everything else the resolve says is ignored, as before: a prebuilt package is
// not built here, and an unanswered resolve leaves the other gates to decide.
func (a *Applier) sameRunDependencyGate(ctx context.Context, cand candidatePaths, pkg, version string, deps validate.BuildDeps) (validate.GateResult, bool) {
	scope := a.resolveScope()
	if !cand.staged || len(scope.Siblings.CPVs) < 2 {
		return validate.GateResult{}, false
	}
	// Build AND runtime: the question is whether the bump could be installed
	// once published, and a run-time dependency on an unpublished candidate
	// makes it uninstallable just as a build one does.
	answer, err := validate.ResolveDependenciesIn(ctx, cand.repoRoot, pkg, version, scope, deps)
	missing := answer.All()
	if err != nil {
		a.logger().Debug("same-run dependency check: the resolve could not answer; the bump is decided by its other gates",
			"package", pkg, "version", version, "err", err)
		return validate.GateResult{}, false
	}
	partners := a.coupledPartners(pkg)
	var waits []string
	for _, entry := range missing {
		cpv, sibling := validate.SiblingOfRun(entry)
		if !sibling {
			continue
		}
		if _, coupled := coupledPartnerOf(partners, scope.Siblings.CPVs, entry); coupled {
			continue
		}
		waits = append(waits, cpv)
	}
	if len(waits) == 0 {
		return validate.GateResult{}, false
	}
	slices.Sort(waits)
	waits = slices.Compact(waits)
	a.logger().Info("same-run dependency check: the bump needs another candidate of this run published first",
		"package", pkg, "version", version, "waits_on", waits)
	return validate.GateResult{
		Gate:    validate.GateDependencies,
		Outcome: validate.OutcomeSkipped,
		Reason: fmt.Sprintf("%s-%s depends on %s %s, so not published yet); published before it, this bump could not be installed: "+
			"publish it first and check this bump again", pkg, version, strings.Join(waits, ", "), sameRunCandidateNote),
		Declined:     validate.DeclineHost,
		Undetermined: true,
	}, true
}

// withSameRunDependency appends sameRunDependencyGate's gate to gates when the
// depth runs no build gate (at deeper depths hostDependencyGates already
// resolved) and the bump depends on an unpublished candidate of this run.
func (a *Applier) withSameRunDependency(ctx context.Context, cand candidatePaths, pkg, version string, depth validate.Depth, gates []validate.GateResult) []validate.GateResult {
	if depth > validate.DepthOptions {
		return gates
	}
	if gate, waits := a.sameRunDependencyGate(ctx, cand, pkg, version, a.buildDeps(nil)); waits {
		return append(gates, gate)
	}
	return gates
}

// ChainSameRunWaits extends, in a finished check's results, every reason that
// names another candidate of the run as unpublished with what that candidate
// itself ended as. "publish and install dev-python/openai-3.68.0 (a candidate
// of this same run …) first" told the operator of sci-ml/amd-gaia what to do,
// but not that openai was WAIT in the same table, on build dependencies of its
// own, so the apply would not publish it either.
//
// One level only, read from the results as the gates left them: a chain of
// chains would repeat the whole table in each row. A candidate that is READY
// gets a pointer to the next step instead. results is not modified; the
// returned slice holds copies of the results it changed, positions kept.
func ChainSameRunWaits(results []validate.EbuildResult) []validate.EbuildResult {
	type verdict struct {
		state  report.State
		reason string
	}
	verdicts := make(map[string]verdict, len(results))
	for _, res := range results {
		cpv := candidateCPV(res)
		if cpv == "" {
			continue
		}
		facts := validate.ReportGateFacts(res.Gates, res.DepthRequested)
		state := report.StateOf(report.Classify(false, facts), facts)
		verdicts[cpv] = verdict{state: state, reason: declinedReasons(res.Gates)}
	}

	out := make([]validate.EbuildResult, len(results))
	copy(out, results)
	for i, res := range out {
		own := candidateCPV(res)
		var gates []validate.GateResult
		for j, gate := range res.Gates {
			if !strings.Contains(gate.Reason, sameRunCandidateNote) {
				continue
			}
			var tails []string
			for _, cpv := range slices.Sorted(maps.Keys(verdicts)) {
				if cpv == own || !namesCandidate(gate.Reason, cpv) {
					continue
				}
				v := verdicts[cpv]
				switch {
				case v.state == report.Ready:
					tails = append(tails, fmt.Sprintf("%s is READY in this run: --apply publishes it, then install it and check this bump again", cpv))
				case v.reason != "":
					tails = append(tails, fmt.Sprintf("%s is itself %s in this run, so --apply does not publish it either: %s", cpv, v.state, v.reason))
				default:
					tails = append(tails, fmt.Sprintf("%s is itself %s in this run, so --apply does not publish it either", cpv, v.state))
				}
			}
			if len(tails) == 0 {
				continue
			}
			if gates == nil {
				gates = slices.Clone(res.Gates)
			}
			gates[j].Reason = gate.Reason + " [" + strings.Join(tails, "; ") + "]"
		}
		if gates != nil {
			out[i].Gates = gates
		}
	}
	return out
}

// candidateCPV is a result's candidate as category/package-version, the form
// the reasons name it in, or "" when the result names no package.
func candidateCPV(res validate.EbuildResult) string {
	atom := PackageAtom(res.Package)
	if atom == "" || res.Version == "" {
		return ""
	}
	return atom + "-" + res.Version
}

// declinedReasons joins the distinct reasons of the gates that failed or
// declined, in gate order: what the report prints for a bump that is not READY.
func declinedReasons(gates []validate.GateResult) string {
	var reasons []string
	for _, gate := range gates {
		if gate.Gate == validate.GateQA || gate.Outcome == validate.OutcomePass || gate.NotApplicable || gate.Reason == "" {
			continue
		}
		if !slices.Contains(reasons, gate.Reason) {
			reasons = append(reasons, gate.Reason)
		}
	}
	return strings.Join(reasons, "; ")
}

// namesCandidate reports whether reason names cpv as a whole version: the
// character after it may not continue the version (openai-3.68.0 is not named
// by openai-3.68.0_rc1 or openai-3.68.0-r1).
func namesCandidate(reason, cpv string) bool {
	for rest := reason; ; {
		i := strings.Index(rest, cpv)
		if i < 0 {
			return false
		}
		if i > 0 && !strings.ContainsRune(" ,(", rune(rest[i-1])) {
			rest = rest[i+len(cpv):]
			continue
		}
		end := i + len(cpv)
		if end == len(rest) || strings.ContainsRune(" ,);", rune(rest[end])) {
			return true
		}
		rest = rest[end:]
	}
}
