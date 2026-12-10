package main

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/report"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// fakeClaudeOnPath puts an executable named `claude` running script first on
// PATH, so the review spawns it exactly as it spawns the real CLI.
func fakeClaudeOnPath(t *testing.T, script string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "claude"), []byte("#!/bin/sh\n"+script+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":/usr/bin:/bin")
}

// failedReviewOf runs one divergence review against the `claude` on PATH and
// returns the log it wrote and its error.
func failedReviewOf(t *testing.T) (string, error) {
	t.Helper()
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, &slog.HandlerOptions{Level: slog.LevelInfo}))
	reviewer, err := newDivergenceReviewer(log, 30*time.Second, defaultDeps())
	if err != nil || reviewer == nil {
		t.Fatalf("newDivergenceReviewer = %v, %v", reviewer, err)
	}
	_, err = reviewer.ReviewDivergence(t.Context(), overlay.ReviewRequest{
		Category: "net-libs", Package: "wallet-engine-telegram", Version: "1.0",
		Ours: []byte("EAPI=8\n"), Theirs: []byte("EAPI=8\nIUSE=\"x\"\n"),
	})
	if err == nil {
		t.Fatal("a `claude` that exited non-zero produced no error")
	}
	return logged.String(), err
}

// TestCompareReview_ANonZeroExitSaysWhy is net-libs/wallet-engine-telegram on
// 2026-12-10: the CLI exited non-zero after three seconds and the run said
// only "exited non-zero". The review's error and the log record now carry the
// exit code and the end of what the CLI printed.
func TestCompareReview_ANonZeroExitSaysWhy(t *testing.T) {
	fakeClaudeOnPath(t, `cat >/dev/null; echo "API Error: 529 overloaded_error, try again later" >&2; exit 4`)

	logged, err := failedReviewOf(t)
	if !errors.Is(err, overlay.ErrReviewExitedNonZero) {
		t.Fatalf("err = %v, want overlay.ErrReviewExitedNonZero", err)
	}
	if want := "the divergence review failed: LLM API request failed: claude CLI failed: exit status 4: API Error: 529 overloaded_error, try again later"; err.Error() != want {
		t.Errorf("err = %q\nwant  %q", err.Error(), want)
	}
	for _, want := range []string{"level=WARN", `msg="claude CLI invocation finished"`, "outcome=exited-non-zero", "exit_code=4", `stderr_tail="API Error: 529 overloaded_error, try again later"`} {
		if !strings.Contains(logged, want) {
			t.Errorf("log lacks %s:\n%s", want, logged)
		}
	}
}

// TestCompareReview_AnExpiredLoginIsNamed: compare reaches the CLI through the
// same client as autoupdate, so an expired login is named with its remedy and
// not reported as a bare non-zero exit.
func TestCompareReview_AnExpiredLoginIsNamed(t *testing.T) {
	fakeClaudeOnPath(t, `cat >/dev/null; printf '%s' '{"type":"result","subtype":"success","is_error":true,"result":"Failed to authenticate: OAuth session expired and could not be refreshed"}'; exit 1`)

	logged, err := failedReviewOf(t)
	for _, want := range []string{"claude is not authenticated", "OAuth session expired", "log in by running `claude`"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err %q lacks %q", err.Error(), want)
		}
	}
	for _, want := range []string{"level=WARN", "exit_code=1", "auth_failure=true"} {
		if !strings.Contains(logged, want) {
			t.Errorf("log lacks %s:\n%s", want, logged)
		}
	}
}

// TestCompareUnanswered_AFailedReviewCarriesItsCause: the "Left Without an
// Answer" row said `review failed (exited non-zero)` and stopped. It now ends
// with the review's own error, on one line and bounded.
func TestCompareUnanswered_AFailedReviewCarriesItsCause(t *testing.T) {
	failed := compareFixtureResultReading("net-libs", "wallet-engine-telegram", overlay.ReadingFailed)
	failed.ReviewFailure = overlay.ReviewExitedNonZero
	failed.FailureText = "the divergence review failed: LLM API request failed: claude CLI failed: exit status 1:\n  Credit balance is too low"
	long := compareFixtureResultReading("net-libs", "long", overlay.ReadingFailed)
	long.ReviewFailure = overlay.ReviewUnusableReply
	long.FailureText = "the model's reply is not the JSON the review asked for: " + strings.Repeat("x", 4000)
	bare := compareFixtureResultReading("net-libs", "bare", overlay.ReadingFailed)
	bare.ReviewFailure = overlay.ReviewCancelled

	rep := &overlay.CompareReport{TotalPackages: 3, ComparedPackages: 3, Results: []overlay.CompareResult{failed, long, bare}}
	run := buildCompareReport(rep, "gentoo", nil)
	payload, ok := run.Payload.(report.CompareRun)
	if !ok {
		t.Fatalf("payload is %T, want report.CompareRun", run.Payload)
	}
	reasons := map[string]string{}
	for _, u := range payload.Unanswered {
		reasons[u.Package] = u.Reason
	}
	if want := "review failed (exited non-zero): the divergence review failed: LLM API request failed: claude CLI failed: exit status 1: Credit balance is too low"; reasons["net-libs/wallet-engine-telegram"] != want {
		t.Errorf("reason = %q\nwant     %q", reasons["net-libs/wallet-engine-telegram"], want)
	}
	if got := reasons["net-libs/long"]; !strings.HasPrefix(got, "review failed (empty or unusable reply): the model's reply") ||
		!strings.HasSuffix(got, "…") || len([]rune(got)) > compareFailureCellMax+60 {
		t.Errorf("a 4000-character error was not bounded: %d runes, %q…", len([]rune(got)), got[:80])
	}
	if got := reasons["net-libs/bare"]; got != "review failed (cancelled)" {
		t.Errorf("a failure with no text reads %q", got)
	}
}
