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
	// redundant: ::gentoo lists python3_15 at our version, and the rest of
	// its ebuild is ours.
	gentooPy := strings.Replace(gentooGdb(">=dev-libs/rocdbgapi-6.3"), "{11..14}", "{11..15}", 1)
	tree(t, overlay, "dev-python/done", map[string]string{"2.0": oursGdb})
	tree(t, gentoo, "dev-python/done", map[string]string{"2.0": gentooPy})
	// slotted: only SLOT 2 is newer in ::gentoo; our SLOT 1 mirror is current.
	slot := func(body, s string) string { return strings.Replace(body, `SLOT="0"`, `SLOT="`+s+`"`, 1) }
	tree(t, overlay, "dev-libs/slotted", map[string]string{"1.5": slot(oursGdb, "1")})
	tree(t, gentoo, "dev-libs/slotted", map[string]string{"1.5": slot(gentooGdb(">=dev-libs/rocdbgapi-6.3"), "1"), "2.0": slot(gentooGdb("x"), "2")})
	// masked: ::gentoo's newer version is in its package.mask.
	tree(t, overlay, "dev-libs/masked", map[string]string{"1.0": oursGdb})
	tree(t, gentoo, "dev-libs/masked", map[string]string{"1.0": gentooGdb(">=dev-libs/rocdbgapi-6.3"), "1.1": gentooGdb("x")})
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

// TestAssess_KeptForDivergence is dev-debug/rr-5.10.0: ::gentoo now lists
// python3_15 at our version, but ours also installs an OpenRC initd from
// files/ that ::gentoo's lacks. Retiring the mirror would drop the service, so
// it is kept, with what it is kept for; a pure python3_15 mirror stays
// redundant, and a files/-only difference is a divergence too.
func TestAssess_KeptForDivergence(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	gentooPy := strings.Replace(gentooGdb(">=dev-libs/rocdbgapi-6.3"), "{11..14}", "{11..15}", 1)
	initd := "\t# Overlay rule: every unit has an OpenRC counterpart of the same scope.\n\tnewinitd \"${FILESDIR}\"/rr-zen_workaround.initd rr-zen_workaround\n"

	// rr: ::gentoo has our version with python3_15, without the initd.
	tree(t, overlay, "dev-debug/rr", map[string]string{"5.10.0": strings.Replace(oursGdb, "\tdefault\n", "\tdefault\n"+initd, 1)})
	writeFile(t, filepath.Join(overlay, "dev-debug", "rr", "files", "rr-zen_workaround.initd"), "#!/sbin/openrc-run\n")
	tree(t, gentoo, "dev-debug/rr", map[string]string{"5.10.0": gentooPy, "9999": gentooPy})
	// pure: nothing but python3_15, and ::gentoo now lists it.
	tree(t, overlay, "dev-python/pure", map[string]string{"1.0": oursGdb})
	tree(t, gentoo, "dev-python/pure", map[string]string{"1.0": gentooPy})
	// patchonly: the ebuilds match, the patch they apply does not.
	patched := strings.Replace(gentooPy, "\tdefault\n", "\teapply \"${FILESDIR}\"/${P}-fix.patch\n\tdefault\n", 1)
	tree(t, overlay, "dev-libs/patchonly", map[string]string{"1.0": strings.Replace(patched, "PYTHON_COMPAT", "# Mirrored from ::gentoo only to add python3_15.\nPYTHON_COMPAT", 1)})
	tree(t, gentoo, "dev-libs/patchonly", map[string]string{"1.0": patched})
	writeFile(t, filepath.Join(overlay, "dev-libs", "patchonly", "files", "patchonly-1.0-fix.patch"), "ours\n")
	writeFile(t, filepath.Join(gentoo, "dev-libs", "patchonly", "files", "patchonly-1.0-fix.patch"), "theirs\n")
	// samefiles: the same patch on both sides is no divergence.
	tree(t, overlay, "dev-libs/samefiles", map[string]string{"1.0": strings.Replace(patched, "PYTHON_COMPAT", "# Mirrored from ::gentoo only to add python3_15.\nPYTHON_COMPAT", 1)})
	tree(t, gentoo, "dev-libs/samefiles", map[string]string{"1.0": patched})
	writeFile(t, filepath.Join(overlay, "dev-libs", "samefiles", "files", "samefiles-1.0-fix.patch"), "same\n")
	writeFile(t, filepath.Join(gentoo, "dev-libs", "samefiles", "files", "samefiles-1.0-fix.patch"), "same\n")
	// ahead: ::gentoo no longer has our version; its higher one lists
	// python3_15, a line of ours is in none of its ebuilds, and a tag of ours
	// declares it, so the line is ours.
	tree(t, overlay, "dev-libs/ahead", map[string]string{"1.0": strings.Replace(
		strings.Replace(oursGdb, "\tdefault\n", "\tdefault\n\tskip Test_spelldump\n", 1),
		"PYTHON_COMPAT=(", "# BENTOO-DIVERGENCE: src_prepare - Test_spelldump skipped, it needs the network.\nPYTHON_COMPAT=(", 1)})
	tree(t, gentoo, "dev-libs/ahead", map[string]string{"2.0": gentooPy})

	for atom, want := range map[string]struct {
		state State
		kept  []string
	}{
		"dev-debug/rr":       {StateKept, []string{`newinitd`, "files/rr-zen_workaround.initd (::gentoo has none)"}},
		"dev-python/pure":    {StateRedundant, nil},
		"dev-libs/patchonly": {StateKept, []string{"files/patchonly-1.0-fix.patch (::gentoo's has other bytes)"}},
		"dev-libs/samefiles": {StateRedundant, nil},
		"dev-libs/ahead":     {StateKept, []string{"Test_spelldump skipped", "no ::gentoo ebuild has", "skip Test_spelldump"}},
	} {
		category, pn, _ := strings.Cut(atom, "/")
		got, err := Assess(overlay, gentoo, category, pn, "")
		if err != nil {
			t.Fatalf("%s: %v", atom, err)
		}
		if len(got) != 1 || got[0].State != want.state {
			t.Errorf("%s: %+v, want %s", atom, got, want.state)
			continue
		}
		a := got[0]
		if want.kept == nil && a.Kept != "" {
			t.Errorf("%s: redundant mirror kept for %q", atom, a.Kept)
		}
		for _, w := range want.kept {
			if !strings.Contains(a.Kept, w) {
				t.Errorf("%s: kept for %q, want it to name %q", atom, a.Kept, w)
			}
		}
		if want.state == StateKept {
			d := a.Detail()
			if strings.Contains(d, "retire") || !strings.Contains(d, "python3_15 now in ::gentoo") || !strings.Contains(d, "the mirror is kept for: "+a.Kept) {
				t.Errorf("%s: detail %q must say why it is kept and never recommend retiring it", atom, d)
			}
		}
	}
}

// TestAssess_BaseGone is sys-auth/polkit-128: a pure python3_15 mirror whose
// version ::gentoo deleted for 128-r1, which lists python3_15 itself and also
// rewrote unrelated lines. Our old lines are then in no ::gentoo ebuild, but
// they are ::gentoo's own earlier text, not a divergence of ours: with the
// base gone nothing can be attributed, so the mirror is never "kept". It is a
// retire candidate when its tags declare only the python target, and
// "cannot tell" when it declares nothing.
func TestAssess_BaseGone(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	// ::gentoo's -r1: python3_15 listed, inherit and RDEPEND rewritten.
	r1 := strings.Replace(strings.Replace(gentooGdb("y"), "{11..14}", "{11..15}", 1), "inherit python-single-r1", "inherit optfeature python-single-r1", 1)
	untagged := strings.Replace(oursGdb, "# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\n", "", 1)

	tree(t, overlay, "sys-auth/polkit", map[string]string{"128": oursGdb})
	tree(t, gentoo, "sys-auth/polkit", map[string]string{"128-r1": r1, "9999": r1})
	tree(t, overlay, "sys-auth/untagged", map[string]string{"128": untagged})
	tree(t, gentoo, "sys-auth/untagged", map[string]string{"128-r1": r1})
	// dropped: ::gentoo's -r1 also dropped a patch the old version applied.
	withPatch := strings.Replace(oursGdb, "\tdefault\n", "\teapply \"${FILESDIR}\"/${P}-fix.patch\n\tdefault\n", 1)
	tree(t, overlay, "sys-auth/dropped", map[string]string{"128": withPatch})
	writeFile(t, filepath.Join(overlay, "sys-auth", "dropped", "files", "dropped-128-fix.patch"), "fix\n")
	tree(t, gentoo, "sys-auth/dropped", map[string]string{"128-r1": r1})

	for atom, want := range map[string]struct {
		pythonOnly bool
		evidence   []string
	}{
		"sys-auth/polkit":   {true, []string{"no ::gentoo ebuild has", "inherit python-single-r1"}},
		"sys-auth/untagged": {false, []string{"no ::gentoo ebuild has", "inherit python-single-r1"}},
		"sys-auth/dropped":  {true, []string{"files/dropped-128-fix.patch (::gentoo has none)"}},
	} {
		category, pn, _ := strings.Cut(atom, "/")
		got, err := Assess(overlay, gentoo, category, pn, "")
		if err != nil {
			t.Fatalf("%s: %v", atom, err)
		}
		if len(got) != 1 || got[0].State != StateUnattributed {
			t.Errorf("%s: %+v, want %s", atom, got, StateUnattributed)
			continue
		}
		a := got[0]
		if a.Kept != "" || a.PythonOnlyTags != want.pythonOnly {
			t.Errorf("%s: Kept = %q, PythonOnlyTags = %v, want no kept reason and %v", atom, a.Kept, a.PythonOnlyTags, want.pythonOnly)
		}
		d := a.Detail()
		for _, w := range append(want.evidence, "::gentoo no longer carries "+pn+"-128", pn+"-128-r1", "retire") {
			if !strings.Contains(a.Unattributed+" "+d, w) {
				t.Errorf("%s: evidence %q, detail %q, want %q named", atom, a.Unattributed, d, w)
			}
		}
		if strings.Contains(d, "the mirror is kept") || strings.Contains(d, "update its header") {
			t.Errorf("%s: detail %q asserts a divergence nobody can attribute", atom, d)
		}
		if candidate := strings.Contains(d, "retire candidate"); candidate != want.pythonOnly {
			t.Errorf("%s: detail %q, retire candidate = %v, want %v", atom, d, candidate, want.pythonOnly)
		}
	}
	if StateUnattributed.String() != "unattributed" {
		t.Errorf("state word = %q", StateUnattributed.String())
	}
}

// TestAssess_SameVersionDivergenceStaysKept is dev-qt/qtwebengine: ::gentoo
// carries our exact version, and ours adds a patch to PATCHES with its file
// under files/. That difference is ours beyond doubt, so the mirror is kept
// even while ::gentoo also ships a higher revision that lists python3_15.
func TestAssess_SameVersionDivergenceStaysKept(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	gentooPy := strings.Replace(gentooGdb("x"), "{11..14}", "{11..15}", 1)
	ours := strings.Replace(strings.Replace(oursGdb, ">=dev-libs/rocdbgapi-6.3", "x", 1),
		"src_prepare() {", "PATCHES=( \"${FILESDIR}\"/${PN}-6.140.0-gcc16.patch )\n\nsrc_prepare() {", 1)
	tree(t, overlay, "dev-qt/qtwebengine", map[string]string{"6.140.0": ours})
	writeFile(t, filepath.Join(overlay, "dev-qt", "qtwebengine", "files", "qtwebengine-6.140.0-gcc16.patch"), "ours\n")
	tree(t, gentoo, "dev-qt/qtwebengine", map[string]string{"6.140.0": gentooPy, "6.140.0-r1": gentooPy})

	got, err := Assess(overlay, gentoo, "dev-qt", "qtwebengine", "")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].State != StateKept {
		t.Fatalf("%+v, want %s", got, StateKept)
	}
	for _, w := range []string{"differs from ::gentoo's 6.140.0", "PATCHES=", "files/qtwebengine-6.140.0-gcc16.patch (::gentoo has none)"} {
		if !strings.Contains(got[0].Kept, w) {
			t.Errorf("kept for %q, want it to name %q", got[0].Kept, w)
		}
	}
	if got[0].Unattributed != "" {
		t.Errorf("a same-version divergence is attributed, got unattributed %q", got[0].Unattributed)
	}
}

func TestFilesDiverging(t *testing.T) {
	ours, theirs := t.TempDir(), t.TempDir()
	writeFile(t, filepath.Join(ours, "rr-zen_workaround.initd"), "i")
	writeFile(t, filepath.Join(ours, "rr-5.7.0-no-force-lto.patch"), "same")
	writeFile(t, filepath.Join(theirs, "rr-5.7.0-no-force-lto.patch"), "same")
	writeFile(t, filepath.Join(ours, "rr.conf"), "v1")
	writeFile(t, filepath.Join(theirs, "rr.conf"), "v2")
	writeFile(t, filepath.Join(theirs, "only-theirs.patch"), "t")
	body := "PATCHES=( \"${FILESDIR}\"/${PN}-5.7.0-no-force-lto.patch \"${FILESDIR}\"/only-theirs.patch )\n" +
		"newinitd \"${FILESDIR}\"/rr-zen_workaround.initd rr-zen_workaround\nnewconfd $FILESDIR/rr.conf rr\ndoins \"${FILESDIR}\"/absent\n"
	got, err := FilesDiverging([]byte(body), "rr", "5.10.0", ours, theirs)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"rr-zen_workaround.initd (::gentoo has none)", "rr.conf (::gentoo's has other bytes)"}; !slices.Equal(got, want) {
		t.Errorf("FilesDiverging = %v, want %v", got, want)
	}
}

func TestDivergence(t *testing.T) {
	base := []byte(gentooGdb("x"))
	if d := Divergence([]byte(strings.Replace(oursGdb, ">=dev-libs/rocdbgapi-6.3", "x", 1)), base, nil); d != "" {
		t.Errorf("a python3_15-only mirror diverges by %q", d)
	}
	if d := Divergence([]byte(oursGdb), base, nil); !strings.Contains(d, "rocdbgapi") {
		t.Errorf("Divergence against the base = %q, want the rocm line", d)
	}
	if d := Divergence([]byte(oursGdb), nil, [][]byte{base, []byte(gentooGdb(">=dev-libs/rocdbgapi-6.3"))}); d != "" {
		t.Errorf("every line of ours is in some ::gentoo ebuild, yet %q", d)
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

// An overtaken mirror the guard covers is not what Portage leaves behind: the
// report must say users stay on ours, not that Portage picks ::gentoo's.
func TestAssess_OvertakenBehindTheGuard(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	tree(t, overlay, "dev-debug/gdb", map[string]string{"18.1-r2": oursGdb})
	tree(t, gentoo, "dev-debug/gdb", map[string]string{"18.1-r3": gentooGdb("x")})
	mask := filepath.Join(overlay, "profiles", "package.mask")
	for _, tt := range []struct {
		name, mask string
		guarded    bool
	}{
		{"covered", GuardBegin + "\n>dev-debug/gdb-18.1-r2:0::gentoo\n" + GuardEnd + "\n", true},
		{"bound at ::gentoo's version", GuardBegin + "\n>dev-debug/gdb-18.1-r3:0::gentoo\n" + GuardEnd + "\n", false},
		{"another slot", GuardBegin + "\n>dev-debug/gdb-18.1-r2:1::gentoo\n" + GuardEnd + "\n", false},
		{"another package", GuardBegin + "\n>dev-debug/rr-1:0::gentoo\n" + GuardEnd + "\n", false},
		{"outside the block", GuardBegin + "\n" + GuardEnd + "\n>dev-debug/gdb-18.1-r2:0::gentoo\n", false},
		{"no guard", "# nothing\n", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writeFile(t, mask, tt.mask)
			got, err := Assess(overlay, gentoo, "dev-debug", "gdb", "")
			if err != nil || len(got) != 1 || got[0].State != StateOvertaken || got[0].Guarded != tt.guarded {
				t.Fatalf("Assess = %+v, %v, want overtaken with Guarded %v", got, err, tt.guarded)
			}
			if picks := strings.Contains(got[0].Detail(), "Portage picks it"); picks == tt.guarded {
				t.Errorf("Detail() = %q", got[0].Detail())
			}
		})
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
