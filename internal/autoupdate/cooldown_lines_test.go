package autoupdate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// lineTree writes one ebuild of pkg per version into overlay, in the slot given.
func lineTree(t *testing.T, overlay, pkg string, slots map[string]string) {
	t.Helper()
	dir := filepath.Join(overlay, filepath.FromSlash(pkg))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for version, slot := range slots {
		path := filepath.Join(dir, filepath.Base(pkg)+"-"+version+".ebuild")
		if err := os.WriteFile(path, []byte("EAPI=8\nSLOT=\""+slot+"\"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCooldownLineFilter_AnInstalledVersionSpeaksForItsOwnLine(t *testing.T) {
	const office, node = "app-office/libreoffice-l10n", "net-libs/nodejs"
	cfgs := map[string]registry.PackageConfig{
		office + "@stable":  {Series: `^26\.8\.`},
		office + "@testing": {Series: `^27\.2\.`},
		node + ":24":        {},
		node + ":26":        {},
		"dev-libs/boost":    {},
		// An exact series: the installed revbump is still of the line.
		"dev-libs/boost@1.91": {Series: `^1\.91\.0$`},
	}
	for _, c := range []struct {
		name, pkg, line, version, slot string
		want                           bool
	}{
		{"the testing line does not speak for stable", office, office + "@stable", "27.2.0.1_pre", "0", false},
		{"the stable line speaks for itself", office, office + "@stable", "26.8.5.1", "0", true},
		{"another slot does not speak", node, node + ":24", "26.4.0", "26", false},
		{"the own slot speaks", node, node + ":24", "24.13.0", "24", true},
		{"a revision does not leave an exact series", "dev-libs/boost", "dev-libs/boost@1.91", "1.91.0-r3", "0", true},
		{"a newer version leaves it", "dev-libs/boost", "dev-libs/boost@1.91", "1.92.0", "0", false},
		{"an unfiltered record takes every version", "dev-libs/boost", "dev-libs/boost", "1.92.0", "0", true},
		{"a record that is gone, told apart by its label", office, office + "@old", "27.2.0.1_pre", "0", false},
		{"a record that is gone, told apart by its slot", node, node + ":22", "22.1.0", "22", true},
		{"a record that is gone, with nothing to tell apart", "dev-libs/gone", "dev-libs/gone", "2.0", "0", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			filter := CooldownLineFilter(nil, t.TempDir(), cfgs)
			if got := filter(cooldown.Entry{Package: c.pkg, Version: "1", Line: c.line}, c.version, c.slot); got != c.want {
				t.Errorf("installed %s (slot %s) speaks for %q = %v, want %v", c.version, c.slot, c.line, got, c.want)
			}
		})
	}
}

// Without the registry nothing tells "@stable" from "@testing"; a slot still
// does, and a plain record never had a second line.
func TestCooldownLineFilter_WithoutARegistryNothingSpeaksForALabelledLine(t *testing.T) {
	filter := CooldownLineFilter(nil, t.TempDir(), nil)
	for line, want := range map[string]bool{
		"app-editors/zed@stable": false,
		"app-editors/zed:0":      true,
		"app-editors/zed:1":      false,
		"app-editors/zed":        true,
		"":                       true,
	} {
		if got := filter(cooldown.Entry{Package: "app-editors/zed", Version: "1.0", Line: line}, "2.0", "0"); got != want {
			t.Errorf("line %q: an installed 2.0 speaks for it = %v, want %v", line, got, want)
		}
	}
}

// `cooldown add` writes no line, so the entry's own ebuild says which it is of.
func TestCooldownLineFilter_AManualEntryIsReadFromTheTree(t *testing.T) {
	const pkg = "net-libs/nodejs"
	overlay := t.TempDir()
	lineTree(t, overlay, pkg, map[string]string{"24.13.0": "24/137", "26.4.0": "26/147"})
	// Another package at the entry's version, whose record takes any version:
	// it must not lend the entry its line.
	lineTree(t, overlay, "net-libs/other", map[string]string{"24.13.0": "0"})
	cfgs := map[string]registry.PackageConfig{pkg + ":24": {}, pkg + ":26": {}, "net-libs/other": {}}
	filter := CooldownLineFilter(nil, overlay, cfgs)

	manual := cooldown.Entry{Package: pkg, Version: "24.13.0", Origin: cooldown.OriginManual}
	if filter(manual, "26.4.0", "26") {
		t.Error("the installed 26 spoke for a manual entry whose ebuild is in slot 24")
	}
	if !filter(manual, "24.13.0", "24") {
		t.Error("the installed 24 did not speak for a manual entry of its own slot")
	}

	// No record's line holds the version: the whole package answers, as before.
	manual.Version = "20.1.0"
	if !filter(manual, "26.4.0", "26") {
		t.Error("the installed 26 did not speak for a manual entry no record's line holds")
	}
}

// With the package directory unreadable nothing says which of its lines a
// manual entry is of, so no installed version speaks for it.
func TestCooldownLineFilter_InAnUnreadableTreeNothingSpeaksForAManualEntry(t *testing.T) {
	const pkg = "net-libs/nodejs"
	overlay := t.TempDir()
	if err := os.MkdirAll(filepath.Join(overlay, "net-libs"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A regular file where the package directory should be: ReadDir fails with
	// something other than "does not exist", for root too.
	if err := os.WriteFile(filepath.Join(overlay, pkg), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	filter := CooldownLineFilter(nil, overlay, map[string]registry.PackageConfig{pkg + ":24": {}, pkg + ":26": {}})
	manual := cooldown.Entry{Package: pkg, Version: "24.13.0", Origin: cooldown.OriginManual}
	for version, slot := range map[string]string{"24.13.0": "24", "26.4.0": "26"} {
		if filter(manual, version, slot) {
			t.Errorf("an installed %s spoke for a manual entry whose line cannot be read", version)
		}
	}
	// An entry that names its line needs no tree.
	manual.Line = pkg + ":24"
	if !filter(manual, "24.13.0", "24") {
		t.Error("an entry that names its line was held back by a tree it does not need")
	}
}
