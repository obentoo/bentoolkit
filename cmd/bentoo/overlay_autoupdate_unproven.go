package main

import (
	"fmt"
	"slices"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/output"
)

// unprovenGroup is the bumps of one batch refused for the same cause.
type unprovenGroup struct {
	cause   string
	results []*autoupdate.ApplyResult
}

// needsCheck reports a group a new check may prove. A repaired bump is proven
// already: its cause names its own next step.
func (g unprovenGroup) needsCheck() bool {
	return slices.ContainsFunc(g.results, func(r *autoupdate.ApplyResult) bool { return !r.NeedsReview })
}

// groupUnproven gathers the unproven results of a batch by cause, groups and
// members in the order the batch returned them. Every other result is left
// to displayApplyResult.
func groupUnproven(results []*autoupdate.ApplyResult) []unprovenGroup {
	var groups []unprovenGroup
	index := map[string]int{}
	for _, r := range results {
		if !isGroupedUnproven(r) {
			continue
		}
		cause := r.UnprovenCause
		if cause == "" {
			cause = r.UnprovenReason
		}
		i, ok := index[cause]
		if !ok {
			i = len(groups)
			index[cause] = i
			groups = append(groups, unprovenGroup{cause: cause})
		}
		groups[i].results = append(groups[i].results, r)
	}
	return groups
}

// displayUnprovenGroups prints the unproven bumps of `--apply all` as one
// section. On 2026-12-12 a batch printed 39 full "Apply Result" blocks that
// differed only in the package name, each repeating the same reason and the
// same next step; nothing was done to them, so one list with the cause said
// once per group and the next step said once carries everything those blocks
// did. Applied, failed, held and waiting bumps keep their own block.
func displayUnprovenGroups(groups []unprovenGroup) {
	if len(groups) == 0 {
		return
	}
	n := 0
	for _, g := range groups {
		n += len(g.results)
	}
	fmt.Println()
	output.Header.Printf(i18n.TCount("Not proven: %d bump(s), not published and kept in pending", n)+"\n", n)
	for _, g := range groups {
		fmt.Println()
		output.Info.Printf("  "+i18n.T("Reason:  %s")+"\n", g.cause)
		for _, r := range g.results {
			output.Package.Printf("    %s", r.Package)
			fmt.Printf("  %s → %s\n", r.OldVersion, r.NewVersion)
		}
	}
	if !slices.ContainsFunc(groups, unprovenGroup.needsCheck) {
		return
	}
	fmt.Println()
	output.Warning.Println("  " + i18n.T("Next:    bentoo overlay autoupdate --check --llm <package>, then --apply again"))
}

// isGroupedUnproven reports a result displayUnprovenGroups prints instead of
// displayApplyResult. Obsolete wins, as it does there: an obsolete result
// prints as obsolete even when it is also unproven.
func isGroupedUnproven(r *autoupdate.ApplyResult) bool {
	return r != nil && r.Unproven && !r.Obsolete
}
