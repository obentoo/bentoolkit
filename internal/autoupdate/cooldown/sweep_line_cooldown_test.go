package cooldown_test

// A package followed on several release lines (net-libs/nodejs:24 and :26,
// app-office/libreoffice-l10n@stable and @testing) is released line by line.

import (
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

func inLine(pkg, version, line string, since time.Time) cooldown.Entry {
	e := entry(pkg, version, since)
	e.Line = line
	return e
}

// Confirming the newer line's version says nothing about the older line's.
func TestCooldownSweep_AManualConfirmStaysInItsLine(t *testing.T) {
	recent := sweepNow.Add(-day(1))
	block := func() *cooldown.Block {
		return blockOf(7,
			inLine("net-libs/nodejs", "24.13.0", "net-libs/nodejs:24", recent),
			inLine("net-libs/nodejs", "26.3.0", "net-libs/nodejs:26", recent),
			inLine("net-libs/nodejs", "26.4.0", "net-libs/nodejs:26", recent),
			entry("net-libs/nodejs", "22.1.0", recent), // a manual add: no line
		)
	}
	want := map[liftKey]string{
		{"net-libs/nodejs", "22.1.0"}: "manual",
		{"net-libs/nodejs", "26.3.0"}: "manual",
		{"net-libs/nodejs", "26.4.0"}: "manual",
	}
	kept := []liftKey{{"net-libs/nodejs", "24.13.0"}}
	confirm := []cooldown.Confirm{confirmOf("net-libs/nodejs", "26.4.0")}

	lifts, rest := cooldown.Sweep(block(), sweepNow, confirm, everyEbuildExists)
	expectSweep(t, lifts, rest, want, kept)

	b := block()
	lifts, err := cooldown.ConfirmLift(b, confirm)
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b, want, kept)
}
