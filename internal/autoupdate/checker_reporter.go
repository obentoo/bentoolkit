package autoupdate

import (
	"errors"
	"fmt"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// WithCheckReporter makes CheckAll report each package it checks to r: the
// batch opens with the number of packages, each package is a task opened when
// its check starts and closed with its outcome. It is what lets a live region
// show which packages are in flight during a scan that can take minutes. A nil
// reporter reports nothing. CheckPackage alone never reports.
//
// r is called from CheckAll's worker goroutines, so it must be safe for
// concurrent use, as every tui.Reporter backend is.
func WithCheckReporter(r tui.Reporter) CheckerOption {
	return func(c *Checker) error {
		c.reporter = r
		return nil
	}
}

// reportPackageDone closes package n's task on the reporter, when one is set.
func (c *Checker) reportPackageDone(n string, result *CheckResult, err error) {
	if c.reporter == nil {
		return
	}
	ok, summary := checkRowOutcome(result, err)
	c.reporter.TaskDone(n, ok, summary, "")
}

// checkRowOutcome turns one package's check into the ✓/✗ and the short text a
// live row shows. Only a failed check is ✗: a package that is skipped, up to
// date or whose ebuild is gone was checked successfully. The final report, not
// this row, is where an outcome is explained.
func checkRowOutcome(result *CheckResult, err error) (bool, string) {
	switch {
	case err != nil && errors.Is(err, ebuilds.ErrNoEbuildFound):
		return true, i18n.T("no ebuild in the overlay")
	case err != nil:
		return false, err.Error()
	case result == nil:
		return false, errNoCheckResult.Error()
	case result.Error != nil:
		return false, result.Error.Error()
	case result.Skipped != "":
		return true, fmt.Sprintf(i18n.T("skipped: %s"), result.Skipped)
	case result.HasUpdate && result.Hold:
		return true, fmt.Sprintf(i18n.T("on hold: %s → %s"), result.CurrentVersion, result.UpstreamVersion)
	case result.HasUpdate:
		return true, fmt.Sprintf("%s → %s", result.CurrentVersion, result.UpstreamVersion)
	case result.NotComparable:
		return true, fmt.Sprintf(i18n.T("%s and %s cannot be compared"), result.CurrentVersion, result.UpstreamVersion)
	default:
		return true, fmt.Sprintf(i18n.T("up to date (%s)"), result.CurrentVersion)
	}
}
