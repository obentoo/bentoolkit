package main

import (
	"errors"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
)

// 2026-12-12: `--apply all` printed one full "Apply Result" block per
// unproven bump, 39 of them repeating one reason. They are now one section
// that says each cause once and the next step once, while applied, failed
// and held bumps keep their own block.
func TestApplyAllGroupsUnprovenBumps(t *testing.T) {
	const noTree = "no staged tree was retained for this package and version"
	unproven := func(pkg, cause string) *autoupdate.ApplyResult {
		return &autoupdate.ApplyResult{Package: pkg, OldVersion: "1.0", NewVersion: "1.1", Unproven: true,
			UnprovenCause:  cause,
			UnprovenReason: cause + "; not published and kept in pending: run `bentoo overlay autoupdate --check --llm " + pkg + "` to prove it, then apply again"}
	}
	results := []*autoupdate.ApplyResult{
		unproven("app-arch/rpm", noTree),
		{Package: "app-misc/applied", OldVersion: "1.0", NewVersion: "1.1", Success: true},
		unproven("dev-lang/zig", noTree),
		unproven("dev-util/foo", "the retained tree was proved 9d ago, past the 7d a proof stays valid"),
		{Package: "app-misc/held", OldVersion: "1.0", NewVersion: "1.1", Held: true, HoldReason: "hold = true"},
		{Package: "app-misc/broken", OldVersion: "1.0", NewVersion: "1.1", Error: errors.New("manifest failed")},
	}

	out := captureStdout(t, func() { testAutoupdateRun(testAutoupdateOptions()).displayApplyAllResults(results, 1) })

	if got := strings.Count(out, "Apply Result\n"); got != 3 {
		t.Errorf("%d Apply Result blocks, want 3 (applied, held, failed):\n%s", got, out)
	}
	for _, want := range []string{"Not proven: 3 bump(s)", "app-arch/rpm", "dev-lang/zig", "dev-util/foo",
		"--check --llm <package>", "Unproven: 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("output does not say %q:\n%s", want, out)
		}
	}
	if got := strings.Count(out, noTree); got != 1 {
		t.Errorf("the shared cause is printed %d times, want 1:\n%s", got, out)
	}
	if strings.Contains(out, "--check --llm app-arch/rpm") {
		t.Errorf("the per-package next step is still repeated:\n%s", out)
	}
	if strings.Index(out, "app-arch/rpm") > strings.Index(out, "dev-lang/zig") {
		t.Errorf("the group does not keep the batch order:\n%s", out)
	}
}

// A batch whose only unproven bumps are repaired ones needs no new check: the
// reason names the review, and "--check --llm" would throw the repair away.
func TestApplyAllDoesNotAskForACheckOfARepairedBump(t *testing.T) {
	results := []*autoupdate.ApplyResult{{Package: "media-libs/foo", OldVersion: "1", NewVersion: "2", Unproven: true,
		NeedsReview: true, UnprovenCause: "publish it by name with --apply media-libs/foo"}}

	out := captureStdout(t, func() { testAutoupdateRun(testAutoupdateOptions()).displayApplyAllResults(results, 0) })

	if !strings.Contains(out, "--apply media-libs/foo") || strings.Contains(out, "--check --llm") {
		t.Errorf("the batch names the wrong next step for a repaired bump:\n%s", out)
	}
}
