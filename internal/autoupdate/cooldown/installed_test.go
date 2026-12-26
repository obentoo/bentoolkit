package cooldown_test

// What this host has installed, as `cooldown status` shows it. A package may be
// followed on several release lines (net-libs/nodejs:24 and :26), and a version
// of one line says nothing about a masked version of another.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

// writeInstalled plants cat/pf in slot under root/var/db/pkg, with a repository
// record when repo is non-empty.
func writeInstalled(t *testing.T, root, cat, pf, slot, repo string) {
	t.Helper()
	dir := filepath.Join(root, "var", "db", "pkg", cat, pf)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{"SLOT": slot}
	if repo != "" {
		files["repository"] = repo
	}
	for name, value := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// bySlot is the filter of keys like "net-libs/nodejs:24".
func bySlot(e cooldown.Entry, _, slot string) bool {
	_, want, ok := strings.Cut(e.Line, ":")
	return !ok || want == slot
}

func readInstalled(t *testing.T, root string, lines cooldown.LineFilter) cooldown.Installed {
	t.Helper()
	inst, err := cooldown.NewPkgdbInstalledContext(t.Context(), root, lines)
	if err != nil {
		t.Fatalf("NewPkgdbInstalledContext(%s): %v", root, err)
	}
	return inst
}

// Hostile first: a prefix-named package, a name holding a version-looking
// segment, another repository and a package with no repository record must not
// answer for the package asked about.
func TestCooldownInstalled_ReadsTheHighestVersionPerRepository(t *testing.T) {
	root := t.TempDir()
	writeInstalled(t, root, "sys-apps", "foo-1.9", "0", "bentoo")
	writeInstalled(t, root, "sys-apps", "foo-1.10", "1", "bentoo")
	writeInstalled(t, root, "sys-apps", "foo-2.0", "2", "gentoo")
	writeInstalled(t, root, "sys-apps", "foo-bin-9.0", "0", "bentoo")
	writeInstalled(t, root, "media-libs", "libfoo-2d-1.0-r1", "0", "bentoo")
	writeInstalled(t, root, "dev-libs", "norepo-1.0", "0", "")
	inst := readInstalled(t, root, nil)

	for _, c := range []struct{ pkg, repo, want string }{
		{"sys-apps/foo", "bentoo", "1.10"}, // 1.10 > 1.9; gentoo's 2.0 and foo-bin's 9.0 do not count
		{"sys-apps/foo", "gentoo", "2.0"},
		{"sys-apps/foo-bin", "bentoo", "9.0"},
		{"media-libs/libfoo-2d", "bentoo", "1.0-r1"},
		{"media-libs/libfoo", "bentoo", ""},
		{"dev-libs/norepo", "bentoo", ""},
		{"sys-apps/absent", "bentoo", ""},
	} {
		got, ok := inst.HighestInLine(cooldown.Entry{Package: c.pkg}, c.repo)
		if got != c.want || ok != (c.want != "") {
			t.Errorf("HighestInLine(%q, %q) = (%q, %v), want %q", c.pkg, c.repo, got, ok, c.want)
		}
	}
}

// The filter gets each installed version with its own slot, the subslot
// dropped, and versions are compared, not directory order.
func TestCooldownInstalled_FiltersEachVersionByItsSlot(t *testing.T) {
	root := t.TempDir()
	writeInstalled(t, root, "net-libs", "webkit-gtk-2.54.4-r410", "4.1/0", "bentoo")
	writeInstalled(t, root, "net-libs", "webkit-gtk-2.54.10-r410", "4.1/0", "bentoo")
	writeInstalled(t, root, "net-libs", "webkit-gtk-2.54.12-r600", "6/4", "bentoo")
	writeInstalled(t, root, "net-libs", "webkit-gtk-9.0-r410", "4.1/0", "gentoo")
	inst := readInstalled(t, root, bySlot)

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

func TestCooldownInstalled_AnUnreadableDatabaseIsAnError(t *testing.T) {
	root := t.TempDir()
	if _, err := cooldown.NewPkgdbInstalledContext(t.Context(), root, nil); err == nil {
		t.Errorf("NewPkgdbInstalledContext(%s) with no var/db/pkg returned no error", root)
	}
}

// Versions compare as PVR: an installed 1.2.3 is older than a masked 1.2.3-r1
// and 1.9 is older than 1.10, while 1.0_p1 is newer than 1.0. Only ::bentoo's
// packages count, and only those of the entry's own line.
func TestCooldownCovered(t *testing.T) {
	root := t.TempDir()
	writeInstalled(t, root, "dev-libs", "rev-1.2.3", "0", "bentoo")
	writeInstalled(t, root, "dev-libs", "ten-1.9", "0", "bentoo")
	writeInstalled(t, root, "dev-libs", "patch-1.0_p1", "0", "bentoo")
	writeInstalled(t, root, "dev-libs", "same-1.0", "0", "bentoo")
	writeInstalled(t, root, "dev-libs", "elsewhere-2.0", "0", "gentoo")
	writeInstalled(t, root, "net-libs", "nodejs-26.4.0", "26/147", "bentoo")
	inst := readInstalled(t, root, bySlot)

	for _, c := range []struct {
		pkg, version, line string
		want               bool
	}{
		{"dev-libs/rev", "1.2.3-r1", "", false},
		{"dev-libs/ten", "1.10", "", false},
		{"dev-libs/patch", "1.0", "", true},
		{"dev-libs/same", "1.0", "", true},
		{"dev-libs/elsewhere", "2.0", "", false},
		{"dev-libs/absent", "1.0", "", false},
		{"net-libs/nodejs", "24.13.0", "net-libs/nodejs:24", false},
		{"net-libs/nodejs", "26.4.0", "net-libs/nodejs:26", true},
		{"net-libs/nodejs", "24.13.0", "", true}, // names no line: the whole package answers
	} {
		e := cooldown.Entry{Package: c.pkg, Version: c.version, Line: c.line}
		if got := cooldown.Covered(inst, e); got != c.want {
			t.Errorf("Covered(%s, line %q) = %v, want %v", e.Atom(), c.line, got, c.want)
		}
	}
}
