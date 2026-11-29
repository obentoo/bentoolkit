package mirror

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// gentooGdb is ::gentoo's gdb at one revision: rocdbgapi's slot operator is
// what -r3 changed.
func gentooGdb(rocm string) string {
	return "# Copyright 1999-2026 Gentoo Authors\n# Distributed under the terms of the GNU General Public License v2\n\nEAPI=8\n\n" +
		"GUILE_COMPAT=( 2-2 3-0 )\nPYTHON_COMPAT=( python3_{11..14} )\ninherit python-single-r1\n\n" +
		"SLOT=\"0\"\nKEYWORDS=\"~amd64 ~arm64\"\n\nRDEPEND=\"\n\trocm? ( " + rocm + " )\n\"\n\nsrc_prepare() {\n\tdefault\n}\n"
}

// oursGdb is our mirror of ::gentoo's -r2, as the overlay carried it.
var oursGdb = strings.Replace(gentooGdb(">=dev-libs/rocdbgapi-6.3"), "PYTHON_COMPAT=( python3_{11..14} )",
	"# Mirrored from ::gentoo only to add python3_15.\n# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\nPYTHON_COMPAT=( python3_{11..15} )", 1)

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// tree writes category/pn/pn-<version>.ebuild for every entry of versions.
func tree(t *testing.T, root, atom string, versions map[string]string) {
	t.Helper()
	category, pn, _ := strings.Cut(atom, "/")
	for v, body := range versions {
		writeFile(t, filepath.Join(root, category, pn, pn+"-"+v+".ebuild"), body)
	}
}

func TestPythonTargets(t *testing.T) {
	for body, want := range map[string][]string{
		"PYTHON_COMPAT=( python3_{11..15} )\n":       {"python3_11", "python3_12", "python3_13", "python3_14", "python3_15"},
		"PYTHON_COMPAT=( python3_{13,14} pypy3_11 )": {"python3_13", "python3_14", "pypy3_11"},
		"\tPYTHON_COMPAT=( python3_14 )\n":           {"python3_14"},
	} {
		got, ok := PythonTargets(body)
		if !ok || !slices.Equal(got, want) {
			t.Errorf("PythonTargets(%q) = %v, %v; want %v", body, got, ok, want)
		}
	}
	for _, body := range []string{"EAPI=8\n", "PYTHON_COMPAT=( ${MY_IMPLS} )\n", "PYTHON_COMPAT=( a )\nPYTHON_COMPAT=( b )\n"} {
		if _, ok := PythonTargets(body); ok {
			t.Errorf("PythonTargets(%q) read a value it cannot know", body)
		}
	}
}

func TestWidenPythonCompat(t *testing.T) {
	for in, want := range map[string]string{
		"PYTHON_COMPAT=( python3_{11..14} )\n": "PYTHON_COMPAT=( python3_{11..15} )\n",
		"PYTHON_COMPAT=( python3_{13,14} )\n":  "PYTHON_COMPAT=( python3_{13,14} python3_15 )\n",
		"PYTHON_COMPAT=( python3_12 )\n":       "PYTHON_COMPAT=( python3_12 python3_15 )\n",
	} {
		got, ok := widenPythonCompat(in, []string{Target})
		if !ok || got != want {
			t.Errorf("widenPythonCompat(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestDeclaredAndTags(t *testing.T) {
	if !Declared("", "Based on ::gentoo's 6.2.0 ebuild, bumped ahead") || Declared("# a native package\n", "") {
		t.Error("Declared reads the header or the registry's patched text, nothing else")
	}
	if !pythonOnlyTag("# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.") {
		t.Error("a PYTHON_COMPAT tag is python-only")
	}
	for _, tag := range []string{"# BENTOO-DIVERGENCE: DEPEND - ruby34 and ruby40 added", "# BENTOO-DIVERGENCE: KEYWORDS - ~amd64 only"} {
		if pythonOnlyTag(tag) {
			t.Errorf("%q is not a python-only tag", tag)
		}
	}
}

// TestAssess covers each state on fixtures shaped like the 2026-11-28 breakages.
func TestAssess(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	// gdb: ::gentoo moved 18.1-r2 to -r3 without python3_15; our -r2 stayed.
	tree(t, overlay, "dev-debug/gdb", map[string]string{"18.1-r2": oursGdb})
	tree(t, gentoo, "dev-debug/gdb", map[string]string{
		"18.1": gentooGdb("x"), "18.1-r3": gentooGdb(">=dev-libs/rocdbgapi-6.3:="), "9999": gentooGdb("live"),
		"19.0_pre": strings.Replace(gentooGdb("x"), "KEYWORDS=\"~amd64 ~arm64\"", "KEYWORDS=\"\"", 1),
	})
	// redundant: ::gentoo lists python3_15 at our version.
	gentooPy := strings.Replace(gentooGdb("x"), "{11..14}", "{11..15}", 1)
	tree(t, overlay, "dev-python/done", map[string]string{"2.0": oursGdb})
	tree(t, gentoo, "dev-python/done", map[string]string{"2.0": gentooPy})
	// slotted: only SLOT 2 is newer in ::gentoo; our SLOT 1 mirror is current.
	slot := func(body, s string) string { return strings.Replace(body, `SLOT="0"`, `SLOT="`+s+`"`, 1) }
	tree(t, overlay, "dev-libs/slotted", map[string]string{"1.5": slot(oursGdb, "1")})
	tree(t, gentoo, "dev-libs/slotted", map[string]string{"1.5": slot(gentooGdb("x"), "1"), "2.0": slot(gentooGdb("x"), "2")})
	// masked: ::gentoo's newer version is in its package.mask.
	tree(t, overlay, "dev-libs/masked", map[string]string{"1.0": oursGdb})
	tree(t, gentoo, "dev-libs/masked", map[string]string{"1.0": gentooGdb("x"), "1.1": gentooGdb("x")})
	writeFile(t, filepath.Join(gentoo, "profiles", "package.mask"), "# broken\n=dev-libs/masked-1.1\n")
	// undeclared: no header, no patched text, but ::gentoo's higher version
	// still wins without python3_15 (vim's shape).
	undeclared := strings.Replace(oursGdb, "# Mirrored from ::gentoo only to add python3_15.\n", "", 1)
	tree(t, overlay, "dev-libs/native", map[string]string{"1.0": undeclared})
	tree(t, gentoo, "dev-libs/native", map[string]string{"2.0": gentooGdb("x")})
	// an undeclared copy is never called redundant.
	tree(t, overlay, "dev-libs/fork", map[string]string{"2.0": undeclared})
	tree(t, gentoo, "dev-libs/fork", map[string]string{"2.0": gentooPy})
	// no python3_15 on our side: not this package's business.
	tree(t, overlay, "dev-libs/plain", map[string]string{"1.0": gentooGdb("x")})
	tree(t, gentoo, "dev-libs/plain", map[string]string{"2.0": gentooGdb("x")})

	for atom, want := range map[string]struct {
		state  State
		gentoo string
		none   bool
	}{
		"dev-debug/gdb":    {state: StateOvertaken, gentoo: "18.1-r3"},
		"dev-python/done":  {state: StateRedundant, gentoo: "2.0"},
		"dev-libs/slotted": {state: StateCurrent, gentoo: "1.5"},
		"dev-libs/masked":  {state: StateCurrent, gentoo: "1.0"},
		"dev-libs/native":  {state: StateOvertaken, gentoo: "2.0"},
		"dev-libs/fork":    {state: StateCurrent, gentoo: "2.0"},
		"dev-libs/plain":   {none: true},
	} {
		category, pn, _ := strings.Cut(atom, "/")
		got, err := Assess(overlay, gentoo, category, pn, "")
		if err != nil {
			t.Fatalf("%s: %v", atom, err)
		}
		if want.none {
			if len(got) != 0 {
				t.Errorf("%s is not a mirror, assessed %+v", atom, got)
			}
			continue
		}
		if len(got) != 1 || got[0].State != want.state || got[0].Gentoo != want.gentoo {
			t.Errorf("%s: %+v, want state %s against ::gentoo %s", atom, got, want.state, want.gentoo)
			continue
		}
		if !strings.Contains(got[0].Detail(), want.state.String()) {
			t.Errorf("%s: detail %q does not say %s", atom, got[0].Detail(), want.state)
		}
	}

	// The registry's patched text declares a mirror the header does not.
	got, err := Assess(overlay, gentoo, "dev-libs", "fork", "Mirrored from ::gentoo at the same version")
	if err != nil || len(got) != 1 || got[0].State != StateRedundant || !got[0].Declared {
		t.Errorf("patched-declared mirror: %+v, %v", got, err)
	}
	if got, err := Assess(overlay, gentoo, "dev-libs", "absent", ""); err != nil || got != nil {
		t.Errorf("an absent package is no assessment: %+v, %v", got, err)
	}
	if s, ok := SlotOf(overlay, "dev-libs", "slotted", "1.5"); !ok || s != "1" {
		t.Errorf("SlotOf = %q, %v", s, ok)
	}
}

// TestRemirror_RevisionOvertake is gdb: ::gentoo dropped our -r2, so there is
// no base, and every line of ours is in some ::gentoo ebuild.
func TestRemirror_RevisionOvertake(t *testing.T) {
	theirs := gentooGdb(">=dev-libs/rocdbgapi-6.3:=")
	out, err := Remirror(Input{
		Ours: []byte(oursGdb), OursPath: "gdb-18.1-r2.ebuild",
		Theirs: []byte(theirs), TheirsPath: "gentoo/gdb-18.1-r3.ebuild",
		Others: [][]byte{[]byte(gentooGdb(">=dev-libs/rocdbgapi-6.3")), []byte(gentooGdb("x"))},
	})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(theirs, "PYTHON_COMPAT=( python3_{11..14} )",
		"# Mirrored from ::gentoo only to add python3_15.\n# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\nPYTHON_COMPAT=( python3_{11..15} )", 1)
	if string(out) != want {
		t.Errorf("rebuilt mirror:\n%s\nwant:\n%s", out, want)
	}
}

// TestRemirror_WithBase rebuilds against a newer ::gentoo version that moved
// lines around, keeping our header where its neighbours are.
func TestRemirror_WithBase(t *testing.T) {
	base := gentooGdb("x")
	ours := strings.Replace(oursGdb, ">=dev-libs/rocdbgapi-6.3", "x", 1) + "# trailing note of ours\n"
	theirs := strings.Replace(gentooGdb("y"), "EAPI=8\n", "EAPI=8\n\nMY_NEW=1\n", 1)
	out, err := Remirror(Input{Ours: []byte(ours), Theirs: []byte(theirs), Base: []byte(base), BasePath: "base", TheirsPath: "theirs"})
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	if !strings.Contains(s, "# Mirrored from ::gentoo only to add python3_15.\n# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\nPYTHON_COMPAT=( python3_{11..15} )\n") {
		t.Errorf("header not carried beside PYTHON_COMPAT:\n%s", s)
	}
	if !strings.HasSuffix(s, "}\n# trailing note of ours\n") || !strings.Contains(s, "MY_NEW=1") || !strings.Contains(s, "rocm? ( y )") {
		t.Errorf("::gentoo's lines or our trailing comment were lost:\n%s", s)
	}
}

// TestRemirror_Refuses is vim and its relatives: a divergence beyond
// PYTHON_COMPAT must reach a person, naming ::gentoo's ebuild.
func TestRemirror_Refuses(t *testing.T) {
	base := gentooGdb("x")
	theirs := gentooGdb("y")
	for name, in := range map[string]Input{
		"a declared ruby divergence": {
			Ours: []byte(strings.Replace(oursGdb, "EAPI=8", "EAPI=8\n# BENTOO-DIVERGENCE: DEPEND - ruby34 and ruby40 added to the ::gentoo set.", 1)),
			Base: []byte(base),
		},
		"an undeclared line against the base": {
			Ours: []byte(strings.Replace(oursGdb, "\tdefault\n", "\tdefault\n\tskip Test_spelldump\n", 1)),
			Base: []byte(base),
		},
		"an undeclared line no ::gentoo ebuild has": {
			Ours:   []byte(strings.Replace(oursGdb, "\tdefault\n", "\tdefault\n\tskip Test_spelldump\n", 1)),
			Others: [][]byte{[]byte(base)},
		},
		"a computed PYTHON_COMPAT": {
			Ours: []byte(strings.Replace(oursGdb, "PYTHON_COMPAT=( python3_{11..15} )", "PYTHON_COMPAT=( ${IMPLS} )", 1)),
			Base: []byte(base),
		},
	} {
		t.Run(name, func(t *testing.T) {
			in.Theirs, in.TheirsPath, in.OursPath, in.BasePath = []byte(theirs), "gentoo/vim-9.2.1421.ebuild", "ours", "base"
			_, err := Remirror(in)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "gentoo/vim-9.2.1421.ebuild") {
				t.Errorf("Remirror = %v, want ErrRefused naming ::gentoo's ebuild", err)
			}
		})
	}
}

func TestFilesNeeded(t *testing.T) {
	ours, theirs := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(theirs, "gdb-18.1-new.patch"), "new")
	writeFile(t, filepath.Join(theirs, "gdb-8.3.1-verbose-build.patch"), "v2")
	writeFile(t, filepath.Join(ours, "gdb-8.3.1-verbose-build.patch"), "v1")
	writeFile(t, filepath.Join(theirs, "same.conf"), "s")
	writeFile(t, filepath.Join(ours, "same.conf"), "s")
	body := "PATCHES=(\n\t\"${FILESDIR}\"/${PN}-8.3.1-verbose-build.patch\n\t\"${FILESDIR}/${P}-new.patch\"\n)\n" +
		"newconfd $FILESDIR/same.conf x\ndoins \"${FILESDIR}\"/${MY_X}.cfg\ndoins \"${FILESDIR}\"/absent\n"
	got, err := FilesNeeded([]byte(body), "gdb", "18.1-r3", ours, theirs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"gdb-8.3.1-verbose-build.patch", "gdb-18.1-new.patch"}; !slices.Equal(got, want) {
		t.Errorf("FilesNeeded = %v, want %v", got, want)
	}
}

func TestStaleGuard(t *testing.T) {
	overlay := t.TempDir()
	tree(t, overlay, "dev-debug/gdb", map[string]string{"18.1-r2": oursGdb})
	tree(t, overlay, "app-editors/vim", map[string]string{"9.2.1421": oursGdb})
	tree(t, overlay, "dev-libs/native", map[string]string{"1.0": gentooGdb("x")})
	mask := "# hand mask\n>dev-libs/elsewhere-1:0::gentoo\n\n" + GuardBegin + "\n# why\n" +
		">dev-debug/gdb-18.1-r2:0::gentoo\n" + // still guards our -r2
		">app-editors/vim-9.2.1373:0::gentoo\n" + // bound below our 9.2.1421
		">dev-python/gone-1.0:0::gentoo\n" + // not in the overlay any more
		">dev-libs/native-1.0:0::gentoo\n" + // ours is not a mirror
		">dev-debug/gdb-18.1-r2:0\n" + // masks our own ebuilds
		"=dev-debug/gdb-18.1\n" + // not the guard's form
		GuardEnd + "\n"
	writeFile(t, filepath.Join(overlay, "profiles", "package.mask"), mask)

	issues, err := StaleGuard(overlay)
	if err != nil {
		t.Fatal(err)
	}
	want := map[int]string{7: "below our mirror", 8: "no longer carries", 9: "no longer lists python3_15", 10: "not qualified ::gentoo", 11: "not of the form"}
	if len(issues) != len(want) {
		t.Fatalf("issues = %v, want %d", issues, len(want))
	}
	for _, is := range issues {
		if !strings.Contains(is.Reason, want[is.Line]) || !strings.Contains(is.String(), "mirror-guard") {
			t.Errorf("line %d: %q, want it to say %q", is.Line, is.String(), want[is.Line])
		}
	}

	writeFile(t, filepath.Join(overlay, "profiles", "package.mask"), GuardBegin+"\n>dev-debug/gdb-18.1-r2:0::gentoo\n")
	issues, err = StaleGuard(overlay)
	if err != nil || len(issues) != 1 || !strings.Contains(issues[0].String(), "no "+GuardEnd) {
		t.Errorf("unclosed block: %v, %v", issues, err)
	}
	if issues, err := StaleGuard(t.TempDir()); err != nil || issues != nil {
		t.Errorf("no package.mask: %v, %v", issues, err)
	}

	writeFile(t, filepath.Join(overlay, "profiles", "package.mask"), mask)
	narrowed, err := StaleGuardFor(overlay, "app-editors/vim", "0")
	if err != nil || len(narrowed) != 1 || narrowed[0].Line != 7 || narrowed[0].Package != "app-editors/vim" {
		t.Errorf("StaleGuardFor(vim) = %v, %v, want line 7 alone", narrowed, err)
	}
	if narrowed, err := StaleGuardFor(overlay, "dev-debug/gdb", "0"); err != nil || len(narrowed) != 1 || narrowed[0].Line != 10 {
		t.Errorf("StaleGuardFor(gdb) = %v, %v, want only the unqualified line 10", narrowed, err)
	}
	if narrowed, err := StaleGuardFor(overlay, "app-editors/vim", "1"); err != nil || len(narrowed) != 0 {
		t.Errorf("StaleGuardFor(vim:1) = %v, %v, want nothing", narrowed, err)
	}
}
