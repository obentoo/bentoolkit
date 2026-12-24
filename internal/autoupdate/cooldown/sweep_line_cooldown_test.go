package cooldown_test

// A package followed on several release lines (net-libs/nodejs:24 and :26,
// app-office/libreoffice-l10n@stable and @testing) is released line by line.
// Compared by package name, the version installed from the newer line released
// every masked version of the older one: libreoffice-l10n 26.8.4.1 left the
// cooldown after two of its seven days because 27.2.0.1_pre was installed
// (2026-12-24).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

func inLine(pkg, version, line string, since time.Time) cooldown.Entry {
	e := entry(pkg, version, since)
	e.Line = line
	return e
}

// installedIn plants cat/pf in slot, from ::bentoo.
func installedIn(t *testing.T, root, cat, pf, slot string) {
	t.Helper()
	writeInstalled(t, root, cat, pf, "bentoo")
	if err := os.WriteFile(filepath.Join(root, "var", "db", "pkg", cat, pf, "SLOT"), []byte(slot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// bySlot is the filter of keys like "net-libs/nodejs:24".
func bySlot(e cooldown.Entry, _, slot string) bool {
	_, want, ok := strings.Cut(e.Line, ":")
	return !ok || want == slot
}

func installedByLine(t *testing.T, root string) cooldown.Installed {
	t.Helper()
	inst, err := cooldown.NewPkgdbInstalledContext(t.Context(), root, bySlot)
	if err != nil {
		t.Fatal(err)
	}
	return inst
}

func TestCooldownSweep_AnotherLinesInstalledVersionLiftsNothing(t *testing.T) {
	root := t.TempDir()
	installedIn(t, root, "net-libs", "nodejs-24.12.0", "24/137")
	installedIn(t, root, "net-libs", "nodejs-26.4.0", "26/147")
	recent := sweepNow.Add(-day(1))
	b := blockOf(7,
		inLine("net-libs/nodejs", "24.13.0", "net-libs/nodejs:24", recent),
		inLine("net-libs/nodejs", "26.4.0", "net-libs/nodejs:26", recent),
	)

	lifts, rest := cooldown.Sweep(b, sweepNow, installedByLine(t, root), nil, everyEbuildExists)

	expectSweep(t, lifts, rest,
		map[liftKey]string{{"net-libs/nodejs", "26.4.0"}: "installed"},
		[]liftKey{{"net-libs/nodejs", "24.13.0"}})
}

// The same line still releases, and an entry that names no line answers for
// the whole package, as every entry did.
func TestCooldownSweep_TheOwnLinesInstalledVersionStillLifts(t *testing.T) {
	root := t.TempDir()
	installedIn(t, root, "net-libs", "nodejs-24.13.1", "24/137")
	installedIn(t, root, "sys-apps", "foo-2.0", "0")
	recent := sweepNow.Add(-day(1))
	b := blockOf(7,
		inLine("net-libs/nodejs", "24.13.0", "net-libs/nodejs:24", recent),
		inLine("net-libs/nodejs", "26.4.0", "net-libs/nodejs:26", recent),
		entry("sys-apps/foo", "1.0", recent),
	)

	lifts, rest := cooldown.Sweep(b, sweepNow, installedByLine(t, root), nil, everyEbuildExists)

	expectSweep(t, lifts, rest,
		map[liftKey]string{
			{"net-libs/nodejs", "24.13.0"}: "installed",
			{"sys-apps/foo", "1.0"}:        "installed",
		},
		[]liftKey{{"net-libs/nodejs", "26.4.0"}})
}

// A group lifts whole, so one masked version nobody runs keeps all of it.
func TestCooldownSweep_AGroupIsCoveredLineByLine(t *testing.T) {
	const pair = "media-libs/bad,media-plugins/va"
	recent := sweepNow.Add(-day(1))
	member := func(pkg, version, slot string) cooldown.Entry {
		e := inLine(pkg, version, pkg+":"+slot, recent)
		e.Group = pair
		return e
	}
	dev := []cooldown.Entry{member("media-libs/bad", "1.29.3", "dev"), member("media-plugins/va", "1.29.3", "dev")}
	stable := member("media-libs/bad", "1.28.11", "stable")
	root := t.TempDir()
	installedIn(t, root, "media-libs", "bad-1.29.3", "dev")
	installedIn(t, root, "media-plugins", "va-1.29.3", "dev")

	t.Run("a masked version of the line nobody runs", func(t *testing.T) {
		b := blockOf(7, append([]cooldown.Entry{stable}, dev...)...)
		lifts, rest := cooldown.Sweep(b, sweepNow, installedByLine(t, root), nil, everyEbuildExists)
		expectSweep(t, lifts, rest, map[liftKey]string{},
			[]liftKey{{"media-libs/bad", "1.28.11"}, {"media-libs/bad", "1.29.3"}, {"media-plugins/va", "1.29.3"}})
	})
	t.Run("only the installed line is masked", func(t *testing.T) {
		lifts, rest := cooldown.Sweep(blockOf(7, dev...), sweepNow, installedByLine(t, root), nil, everyEbuildExists)
		expectSweep(t, lifts, rest,
			map[liftKey]string{{"media-libs/bad", "1.29.3"}: "installed", {"media-plugins/va", "1.29.3"}: "installed"}, nil)
	})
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

	lifts, rest := cooldown.Sweep(block(), sweepNow, nil, confirm, everyEbuildExists)
	expectSweep(t, lifts, rest, want, kept)

	b := block()
	lifts, err := cooldown.ConfirmLift(b, confirm)
	if err != nil {
		t.Fatal(err)
	}
	expectSweep(t, lifts, b, want, kept)
}

// The adapter hands the filter each installed version with its own slot, the
// subslot dropped, and compares versions, not directory order.
func TestCooldownInstalled_HighestInLineFiltersEachVersionByItsSlot(t *testing.T) {
	root := t.TempDir()
	installedIn(t, root, "net-libs", "webkit-gtk-2.54.4-r410", "4.1/0")
	installedIn(t, root, "net-libs", "webkit-gtk-2.54.10-r410", "4.1/0")
	installedIn(t, root, "net-libs", "webkit-gtk-2.54.12-r600", "6/4")
	writeInstalled(t, root, "net-libs", "webkit-gtk-9.0-r410", "gentoo")
	inst := installedByLine(t, root)

	for line, want := range map[string]string{
		"net-libs/webkit-gtk:4.1": "2.54.10-r410",
		"net-libs/webkit-gtk:6":   "2.54.12-r600",
		"net-libs/webkit-gtk:5":   "",
		"":                        "2.54.12-r600",
	} {
		got, ok := inst.HighestInLine(cooldown.Entry{Package: "net-libs/webkit-gtk", Line: line}, "bentoo")
		if got != want || ok != (want != "") {
			t.Errorf("HighestInLine(%q) = %q, %v; want %q", line, got, ok, want)
		}
	}
}
