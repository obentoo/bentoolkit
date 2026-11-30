package main

import (
	"context"
	"testing"
)

// TestLiveScanSkippedIsNil pins that a quiet or single-package run never gets
// a scan region: the counter (or nothing) is what those runs print.
func TestLiveScanSkippedIsNil(t *testing.T) {
	ar := testAutoupdateRun(testAutoupdateOptions())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if scan := ar.newLiveScan(ctx, cancel, true); scan != nil {
		t.Fatal("newLiveScan(skip) returned a region")
	}
}

// TestRegionInterruptedOnlyFromTheRegion pins whose interrupt scanAll stops the
// run for: the region's own cancel is the operator's Ctrl+C; a run whose
// context ended was stopped by its signal handler, which reports that itself.
func TestRegionInterruptedOnlyFromTheRegion(t *testing.T) {
	runCtx, stopRun := context.WithCancel(t.Context())
	defer stopRun()
	scanCtx, cancel := context.WithCancel(runCtx)
	defer cancel()

	if regionInterrupted(runCtx, scanCtx) {
		t.Fatal("a running scan reported an interrupt")
	}
	cancel()
	if !regionInterrupted(runCtx, scanCtx) {
		t.Fatal("Ctrl+C in the region was not reported")
	}
	stopRun()
	if regionInterrupted(runCtx, scanCtx) {
		t.Fatal("a run stopped by its signal handler was reported as a region interrupt")
	}
}
