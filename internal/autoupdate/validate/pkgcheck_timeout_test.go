package validate

import (
	"context"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// stubPkgcheckRuns points the exec seam at script, run with the attempt number
// as $1, and returns the attempt counter.
func stubPkgcheckRuns(t *testing.T, script string) *atomic.Int32 {
	t.Helper()
	stubPkgcheckPresent(t)
	var calls atomic.Int32
	orig := execCommand
	execCommand = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		n := calls.Add(1)
		return exec.CommandContext(ctx, "sh", "-c", script, "sh", string(rune('0'+n)))
	}
	t.Cleanup(func() { execCommand = orig })
	return &calls
}

// The 2026-12-13 gst-plugins-* scans were killed by the deadline and reported
// as "pkgcheck failed ...: signal: killed". A timeout says it is one, and is
// retried once.
func TestPkgcheckFindings_ATimeoutIsReportedAsOneAfterARetry(t *testing.T) {
	calls := stubPkgcheckRuns(t, "exec sleep 5")

	findings, outcome, reason := pkgcheckFindings(context.Background(), t.TempDir(), "media-plugins/gst-plugins-zbar", nil, 50*time.Millisecond)

	if outcome != OutcomeSkipped || len(findings) != 0 {
		t.Fatalf("outcome = %s with %d findings, want SKIPPED and none", outcome, len(findings))
	}
	for _, want := range []string{"timed out after 50ms", "media-plugins/gst-plugins-zbar", "2 attempts", "not a QA finding"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q lacks %q", reason, want)
		}
	}
	if strings.Contains(reason, "signal: killed") {
		t.Errorf("reason %q still reads as a pkgcheck failure", reason)
	}
	if got := calls.Load(); got != qaAttempts {
		t.Errorf("pkgcheck ran %d times, want %d", got, qaAttempts)
	}
}

func TestPkgcheckFindings_TheRetryAnswers(t *testing.T) {
	calls := stubPkgcheckRuns(t, `if [ "$1" = 1 ]; then exec sleep 5; fi`)

	_, outcome, reason := pkgcheckFindings(context.Background(), t.TempDir(), "media-plugins/gst-plugins-zbar", nil, time.Second)

	if outcome != OutcomePass || reason != "" {
		t.Fatalf("outcome = %s (%q), want the retry's PASS", outcome, reason)
	}
	if got := calls.Load(); got != 2 {
		t.Errorf("pkgcheck ran %d times, want 2", got)
	}
}

// An interrupted run is not a timeout, and is not retried.
func TestPkgcheckFindings_AnInterruptIsNotRetried(t *testing.T) {
	calls := stubPkgcheckRuns(t, "exec sleep 5")
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	_, outcome, reason := pkgcheckFindings(ctx, t.TempDir(), "media-plugins/gst-plugins-zbar", nil, time.Minute)

	if outcome != OutcomeSkipped || strings.Contains(reason, "timed out") {
		t.Fatalf("outcome = %s (%q), want a SKIPPED that does not claim a timeout", outcome, reason)
	}
	if got := calls.Load(); got != 1 {
		t.Errorf("pkgcheck ran %d times, want 1", got)
	}
}

// The timeout starts once a slot is held, and a run that ends while it waits
// says so instead of running.
func TestPkgcheckFindings_WaitsForAQASlot(t *testing.T) {
	calls := stubPkgcheckRuns(t, "exit 0")
	slots := make(chan struct{}, 1)
	slots <- struct{}{}

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, outcome, reason := pkgcheckFindings(ctx, t.TempDir(), "media-plugins/gst-plugins-zbar", slots, time.Minute)
	if outcome != OutcomeSkipped || !strings.Contains(reason, "QA slot") {
		t.Fatalf("outcome = %s (%q), want a SKIPPED naming the slot wait", outcome, reason)
	}
	if calls.Load() != 0 {
		t.Fatal("pkgcheck ran without a slot")
	}

	<-slots
	_, outcome, _ = pkgcheckFindings(context.Background(), t.TempDir(), "media-plugins/gst-plugins-zbar", slots, time.Minute)
	if outcome != OutcomePass || len(slots) != 0 {
		t.Fatalf("outcome = %s with %d slots held after the scan, want PASS and the slot released", outcome, len(slots))
	}
}
