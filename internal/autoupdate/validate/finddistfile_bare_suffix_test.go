package validate

import (
	"fmt"
	"strings"
	"testing"
)

// A Gentoo suffix without a number can be Gentoo's alone: the options gate of
// app-office/libreoffice 27.2.0.1_pre read nothing on 2026-12-23, with
// libreoffice-27.2.0.1.tar.xz in the directory it searched.
func TestFindDistfile_ASuffixWithoutANumberMayBeGentoosOwn(t *testing.T) {
	const own, sibling = "libreoffice-27.2.0.1.tar.xz", "libreoffice-help-27.2.0.1.tar.xz"
	pkgDir, distdir := s089vFixture(t, []string{own, "box2d-3.2.0.tar.gz"}, []string{own, "box2d-3.2.0.tar.gz"})
	s089vChosen(t, pkgDir, distdir, "27.2.0.1_pre", own)
	s089vChosen(t, pkgDir, distdir, "27.2.0.1_pre-r1", own)

	pkgDir, distdir = s089vFixture(t, []string{own}, []string{own})
	s089vChosen(t, pkgDir, distdir, "27.2.0.1_beta", own)

	// Two names carry it and neither is the plain <pn>-<version>: still no guess.
	pkgDir, distdir = s089vFixture(t, []string{own, sibling}, []string{own, sibling})
	if got, err := findDistfile(pkgDir, distdir, "27.2.0.1_pre"); err == nil {
		t.Errorf("findDistfile guessed %q between two archives", got)
	}
}

// media-gfx/inkscape 1.5_alpha has inkscape-1.5alpha.tar.xz: once a name spells
// the suffix out, the final release's archive is another release's.
func TestFindDistfile_ASpelledSuffixIsNeverDropped(t *testing.T) {
	pkgDir, distdir := s089vFixture(t, []string{"m-1.5alpha.tar.xz", "m-1.5.tar.xz"}, []string{"m-1.5.tar.xz"})
	s089vDeclined(t, pkgDir, distdir, "1.5_alpha", "m-1.5.tar.xz")

	// A numbered suffix is upstream's: 1.0_rc1 is never 1.0.
	pkgDir, distdir = s089vFixture(t, []string{"m-1.0.tar.xz"}, []string{"m-1.0.tar.xz"})
	s089vDeclined(t, pkgDir, distdir, "1.0_rc1", "m-1.0.tar.xz")
}

// app-office/libreoffice-l10n has 180 archives; its report was a page of names.
func TestFindDistfile_ARefusalNamesAFewFiles(t *testing.T) {
	var names []string
	for i := range 40 {
		names = append(names, fmt.Sprintf("lang-%02d-7.0.tar.gz", i))
	}
	pkgDir, distdir := s089vFixture(t, names, names)
	for _, version := range []string{"8.0", "7.0"} {
		_, err := findDistfile(pkgDir, distdir, version)
		if err == nil {
			t.Fatalf("version %s: findDistfile chose one of 40 archives", version)
		}
		if msg := err.Error(); strings.Count(msg, ".tar.gz") > 8 || !strings.Contains(msg, "more") || !strings.Contains(msg, "40") {
			t.Errorf("version %s: the refusal lists too much, or not how much: %s", version, msg)
		}
	}
	pkgDir, distdir = s089vFixture(t, names, nil)
	if _, err := findDistfile(pkgDir, distdir, "7.0"); err == nil || strings.Count(err.Error(), ".tar.gz") > 8 {
		t.Errorf("an empty directory: %v", err)
	}
}
