package validate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// lookPath is the seam that answers "is pkgcheck installed". It is separate
// from execCommand so the absent-binary branch stays reachable in tests on a
// host that does have pkgcheck — which is every host this is developed on.
var lookPath = exec.LookPath

// qaTimeout bounds one pkgcheck scan.
//
// Two minutes, matching the budget internal/autoupdate.qaCheckTimeout already
// gives pkgcheck in applier.go. Written out rather than imported: autoupdate
// imports this package for the isolation probe, so taking the constant back
// would be an import cycle. If one moves, move the other.
//
// The clock starts once a QA slot is held (Options.QASlots), so the budget
// measures one scan and not the queue in front of it: with --concurrency 10
// and no slot, a dozen media-plugins/gst-plugins-* scans each ran pkgcheck
// with one job per CPU at once and were killed at two minutes (2026-12-13).
const qaTimeout = 2 * time.Minute

// qaAttempts is how many times a scan that timed out is run. One retry: a scan
// that times out twice with a slot held is slow for a reason a third run would
// not change.
const qaAttempts = 2

// DefaultQAConcurrency bounds how many pkgcheck scans one batch runs at once,
// whatever --concurrency is, when autoupdate.qa.concurrency is unset. pkgcheck
// already spreads one scan over every CPU, so more scans at once only slow
// each of them down.
const DefaultQAConcurrency = 2

// PkgcheckFindings collects the QA findings pkgcheck reports for one package,
// beside the option gate and without touching its verdict.
//
// The reason is non-empty exactly when the outcome is SKIPPED: "pkgcheck found
// nothing" and "pkgcheck did not run" are different answers, and rendering them
// alike is a silent pass. A scan stopped by its own timeout says so — "pkgcheck
// timed out after 2m0s" — rather than reading like any other failure.
//
// --cache=-git, because pkgcheck's GitAddon raises on this overlay's history: it
// prints a traceback to STDERR, writes nothing to stdout and EXITS 0, so every
// scan looks clean. Disabling it costs only the git-history checks (commit
// messages, dropped blockers), none of which say whether an ebuild matches its
// source.
//
// The exit code is not the verdict: pkgcheck exits 0 with findings AND for an
// atom the repository does not hold. Records that did arrive are reported even
// after a non-zero exit, because findings on stdout are findings whatever the
// process did afterwards. Findings are carried at Gate "qa" so Report.ExitCode
// can exclude them.
func PkgcheckFindings(ctx context.Context, pkgDir, atom string) ([]Finding, Outcome, string) {
	return pkgcheckFindings(ctx, pkgDir, atom, nil, qaTimeout)
}

// pkgcheckFindings is PkgcheckFindings holding one of slots (nil: no bound)
// and with each attempt bounded by timeout.
func pkgcheckFindings(ctx context.Context, pkgDir, atom string, slots chan struct{}, timeout time.Duration) ([]Finding, Outcome, string) {
	if _, err := lookPath("pkgcheck"); err != nil {
		return nil, OutcomeSkipped, "pkgcheck was not found on PATH, so no QA findings were collected"
	}

	if slots != nil {
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			return nil, OutcomeSkipped, fmt.Sprintf("pkgcheck did not run for %s: the run ended while it waited for a QA slot: %v", atom, ctx.Err())
		}
		defer func() { <-slots }()
	}

	for attempt := 1; ; attempt++ {
		findings, outcome, reason, timedOut := pkgcheckScan(ctx, pkgDir, atom, timeout)
		if !timedOut {
			return findings, outcome, reason
		}
		if attempt == qaAttempts {
			return nil, OutcomeSkipped, fmt.Sprintf(
				"pkgcheck timed out after %s for %s on each of %d attempts, so no QA findings were collected; "+
					"this is not a QA finding", timeout, atom, qaAttempts)
		}
	}
}

// pkgcheckScan runs one bounded scan. timedOut reports that the scan's own
// timeout stopped it while the caller's context was still live: only then is a
// retry worth anything.
func pkgcheckScan(ctx context.Context, pkgDir, atom string, timeout time.Duration) ([]Finding, Outcome, string, bool) {
	scanCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := execCommand(scanCtx, "pkgcheck", "scan", "--cache=-git", "-R", "JsonStream", atom)
	// Run from the package directory so pkgcheck resolves the overlay repo from
	// cwd, the way runQACheck already does.
	cmd.Dir = pkgDir

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	if runErr != nil && ctx.Err() == nil && errors.Is(scanCtx.Err(), context.DeadlineExceeded) {
		return nil, OutcomeSkipped, "", true
	}

	findings, decodeErr := decodePkgcheckStream(stdout.Bytes())

	if decodeErr != nil {
		return nil, OutcomeSkipped, fmt.Sprintf("pkgcheck output for %s could not be read: %v", atom, decodeErr), false
	}
	if runErr != nil && len(findings) == 0 {
		return nil, OutcomeSkipped, fmt.Sprintf("pkgcheck failed for %s: %v%s", atom, runErr, diagnostic(stderr.String())), false
	}

	return findings, OutcomePass, "", false
}

// decodePkgcheckStream decodes every record in a JsonStream body.
//
// One undecodable line fails the whole stream rather than being skipped. The
// alternative — dropping what cannot be read and returning the rest — is how a
// package with problems comes back looking quiet, and the caller has no way to
// know how much it did not see.
func decodePkgcheckStream(out []byte) ([]Finding, error) {
	var findings []Finding

	scanner := bufio.NewScanner(bytes.NewReader(out))
	scanner.Buffer(make([]byte, 0, 64*1024), maxArchiveBytes)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		finding, err := decodePkgcheckRecord([]byte(line))
		if err != nil {
			return nil, err
		}
		findings = append(findings, finding)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("reading pkgcheck output: %w", err)
	}
	return findings, nil
}

// diagnostic renders pkgcheck's stderr for a reason line, or nothing when it
// said nothing.
func diagnostic(stderr string) string {
	if flat := flattenDiagnostic(stderr); flat != "" {
		return ": " + flat
	}
	return ""
}
