package autoupdate

import (
	"fmt"
	"slices"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/report"
)

// This file keeps a bump an LLM repaired from being published unread. The gates
// prove that the repaired ebuild builds, not that the repair is right: on
// 2026-12-27 a repair of media-libs/fontconfig 2.19.0 added a sed that matched
// nothing, every gate passed, and `--apply all` published it.

// withRepairReview appends the gate that leaves a repaired bump to the
// maintainer (HUMAN) when every other gate would make it READY. A bump no agent
// edited, or one the gates already stopped, comes back as it is.
func (a *Applier) withRepairReview(gates []validate.GateResult, cand candidatePaths, pkg, version string,
	depth validate.Depth, result *ApplyResult) []validate.GateResult {
	if !result.Fixed || proofState(gates, depth) != string(report.Ready) {
		return gates
	}
	where := cand.ebuildPath
	if published, err := publishedCandidate(a.overlayPath, pkg, version); err == nil {
		where = fmt.Sprintf("diff -ru %s %s", published.pkgDir, cand.pkgDir)
	}
	a.logger().Info("the gates pass on an ebuild the LLM repaired; the bump waits for the maintainer to read the repair",
		"package", pkg, "version", version, "summary", result.FixSummary)
	return append(gates, validate.GateResult{
		Gate:    validate.GateRepairReview,
		Outcome: validate.OutcomeSkipped,
		Reason: fmt.Sprintf("the gates pass on %s-%s only after an LLM repair (%s), which nobody has read: review it (%s), "+
			"then publish it by name with --apply %s", pkg, version, result.FixSummary, where, pkg),
		Declined:     validate.DeclineCandidate,
		Undetermined: true,
	})
}

// splitRepairReview takes the review gate back out of gates for the stage
// record, which says what was proved, and returns the repair still to be
// reviewed: result's summary, or "" when there is none.
func splitRepairReview(gates []validate.GateResult, result *ApplyResult) (proved []validate.GateResult, repaired string) {
	i := slices.IndexFunc(gates, func(g validate.GateResult) bool { return g.Gate == validate.GateRepairReview })
	if i < 0 {
		return gates, ""
	}
	return slices.Delete(slices.Clone(gates), i, i+1), result.FixSummary
}

// unreviewedRepair is why a tree whose record names a repair may not be
// promoted by this apply, or "" when it may. Naming the package is the
// maintainer's confirmation, as it is for reviving a retired record.
func (a *Applier) unreviewedRepair(repaired, pkg string) string {
	if repaired == "" || a.repairsReviewed {
		return ""
	}
	return fmt.Sprintf("an LLM repaired this ebuild (%s) and nobody has confirmed the repair: review it, then publish it by name with --apply %s",
		repaired, pkg)
}

// checkHint is the next step a check's row ends with: the review of a repair,
// or the command that resumes the bundle the check left.
func (a *Applier) checkHint(gates []validate.GateResult, result *ApplyResult) string {
	if _, repaired := splitRepairReview(gates, result); repaired != "" {
		return fmt.Sprintf(i18n.T("(review the LLM repair, then: bentoo overlay autoupdate --apply %s)"), result.Package)
	}
	if result.RepairBundle == "" || a.outcomeHint == nil {
		return ""
	}
	return a.outcomeHint(result)
}
