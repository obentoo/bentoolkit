package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"

	tea "github.com/charmbracelet/bubbletea"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// liveScan is the live region a batch `--check` draws while it scans upstream:
// a "Checking for updates  done/total" header over one row per package in
// flight. It replaces the single self-rewriting counter line whenever this run
// draws a live region at all; plain runs keep the counter.
//
// Its history is NOT printed when it is released, unlike the apply and
// validation regions: every package it lists is listed again, with more to
// say, by the report that follows a few lines later.
type liveScan struct {
	prog     *tui.Program
	reporter tui.Reporter
	log      *slog.Logger
}

// newLiveScan returns the scan's live region over scanCtx, or nil when this run
// renders the scan as plain text: skip is set (a quiet or single-package run),
// or the resolved mode draws no live region, or stdin cannot carry one. Ctrl+C
// in the region calls cancel, which must end scanCtx. Nothing is started yet,
// so a run that fails before the scan leaves no program behind.
func (ar *autoupdateRun) newLiveScan(scanCtx context.Context, cancel context.CancelFunc, skip bool) *liveScan {
	if skip || !ar.tuiEnabledForApply() {
		return nil
	}
	prog, r := tui.NewTitled(scanCtx, cancel, os.Stdout, os.Stdin, i18n.T("Checking for updates"))
	return &liveScan{prog: prog, reporter: r, log: ar.log()}
}

// scanProgressOption is how the batch scan reports its progress: to the live
// region when there is one, else as the one-line counter, else (quiet) not at
// all.
//
// The counter rewrites one line with `\r`: CheckAll fans out concurrently and
// otherwise prints nothing until the final table. It is driven by CheckAll's
// atomic counter, so the count is monotonic even though it fires from many
// goroutines. The single-package path never fires it.
func scanProgressOption(scan *liveScan, quiet bool) autoupdate.CheckerOption {
	switch {
	case scan != nil:
		return autoupdate.WithCheckReporter(scan.reporter)
	case quiet:
		return autoupdate.WithProgressCallback(nil)
	}
	return autoupdate.WithProgressCallback(func(done, total uint64) {
		percent := uint64(0)
		if total > 0 {
			percent = (done * 100) / total
		}
		fmt.Printf("\r  "+i18n.T("Checking: [%3d%%] %d/%d"), percent, done, total)
	})
}

// scanAll runs the batch scan on scanCtx under whichever progress display this
// run has, then puts the terminal back: it clears the counter line, releases
// the live region, and calls releaseLog so the records held meanwhile print.
//
// Ctrl+C in the region is the operator's interrupt, the same one a SIGINT is in
// plain mode, so it stops the run (exit 130) before any report or prompt is
// built on a scan that was cut short. A run whose own context ended was stopped
// by its signal handler, which reports that itself.
func (ar *autoupdateRun) scanAll(runCtx, scanCtx context.Context, checker *autoupdate.Checker, scan *liveScan, quiet bool, releaseLog func()) (autoupdate.BatchResult[autoupdate.CheckResult], error) {
	if scan == nil {
		result := checker.CheckAll(scanCtx, ar.opts.force)
		if !quiet {
			// Mirrors `overlay compare`'s clear step, so the counter does not
			// bleed into the table.
			fmt.Print("\r                                        \r")
		}
		releaseLog()
		return result, nil
	}

	result := scan.run(func() autoupdate.BatchResult[autoupdate.CheckResult] {
		return checker.CheckAll(scanCtx, ar.opts.force)
	})
	releaseLog()
	if regionInterrupted(runCtx, scanCtx) {
		ar.log().Warn("the scan was interrupted; no report was built")
		return result, exitWith(130)
	}
	return result, nil
}

// regionInterrupted reports whether the scan's own context ended while the
// run's did not: the operator's Ctrl+C in the region, not a signal.
func regionInterrupted(runCtx, scanCtx context.Context) bool {
	return scanCtx.Err() != nil && runCtx.Err() == nil
}

// run draws the region for as long as scan runs, then releases it.
func (s *liveScan) run(scan func() autoupdate.BatchResult[autoupdate.CheckResult]) autoupdate.BatchResult[autoupdate.CheckResult] {
	s.prog.Start()
	result := scan()
	checked := len(result.Items) + len(result.Failures)
	s.reporter.BatchDone(fmt.Sprintf(i18n.TCount("%d package(s) checked", checked), checked))
	s.prog.Stop()
	// A program killed after the release grace is expected, never a failure:
	// the scan's result is already in hand.
	if err := s.prog.Wait(); err != nil && !errors.Is(err, tea.ErrProgramKilled) {
		s.log.Debug("check: live scan program exited with error", "err", err)
	}
	return result
}
