package mirror

import (
	"errors"
	"strings"
	"testing"
)

// gstPlugin is a ::gentoo gst-plugins-* ebuild: no PYTHON_COMPAT at all. dep
// is the line ::gentoo moved between releases.
func gstPlugin(keywords, dep string) string {
	return "# Copyright 1999-2026 Gentoo Authors\n# Distributed under the terms of the GNU General Public License v2\n\nEAPI=8\n\n" +
		"GST_ORG_MODULE=gst-plugins-good\ninherit gstreamer-meson\n\n" +
		"KEYWORDS=\"" + keywords + "\"\n\nRDEPEND=\"" + dep + "\"\n"
}

// On 2026-12-12 the gst-plugins-* 1.28.10 bumps were copied from our 1.28.9,
// keeping its stable KEYWORDS and missing what ::gentoo changed in its own
// 1.28.10. Our 1.28.9 differed from ::gentoo's only by KEYWORDS and neither
// carries PYTHON_COMPAT, so the rebuild has nothing to re-apply and must give
// ::gentoo's 1.28.10, KEYWORDS included.
func TestRemirror_NoPythonCompatOnEitherSide(t *testing.T) {
	base := gstPlugin("~amd64 ~x86", ">=dev-lang/orc-0.4.33")
	ours := gstPlugin("amd64 x86", ">=dev-lang/orc-0.4.33")
	theirs := gstPlugin("~amd64 ~x86", ">=dev-lang/orc-0.4.41")
	out, err := Remirror(Input{Ours: []byte(ours), Base: []byte(base), BasePath: "base", Theirs: []byte(theirs), TheirsPath: "theirs"})
	if err != nil {
		t.Fatal(err)
	}
	if string(out) != theirs {
		t.Errorf("rebuilt:\n%s\nwant ::gentoo's ebuild unchanged:\n%s", out, theirs)
	}
}

func TestRemirror_NoPythonCompatKeepsOurComments(t *testing.T) {
	base := gstPlugin("~amd64", "x")
	ours := strings.Replace(gstPlugin("amd64", "x"), "EAPI=8\n", "EAPI=8\n# a note of ours\n", 1)
	theirs := gstPlugin("~amd64", "y")
	out, err := Remirror(Input{Ours: []byte(ours), Base: []byte(base), BasePath: "base", Theirs: []byte(theirs), TheirsPath: "theirs"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "# a note of ours\n") || !strings.Contains(string(out), `RDEPEND="y"`) {
		t.Errorf("our comment or ::gentoo's change was lost:\n%s", out)
	}
}

func TestRemirror_NoPythonCompatStillRefusesADivergence(t *testing.T) {
	base := gstPlugin("~amd64", "x")
	ours := gstPlugin("~amd64", "x") + "src_install() {\n\tdefault\n}\n"
	theirs := gstPlugin("~amd64", "y")
	if _, err := Remirror(Input{Ours: []byte(ours), Base: []byte(base), BasePath: "base", Theirs: []byte(theirs), TheirsPath: "theirs"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("a src_install of ours must refuse, got %v", err)
	}
}

func TestRemirror_PythonCompatOnOneSideOnlyRefuses(t *testing.T) {
	base := gstPlugin("~amd64", "x")
	ours := gstPlugin("~amd64", "x")
	theirs := strings.Replace(gstPlugin("~amd64", "y"), "inherit", "PYTHON_COMPAT=( python3_{12..14} )\ninherit", 1)
	if _, err := Remirror(Input{Ours: []byte(ours), Base: []byte(base), BasePath: "base", Theirs: []byte(theirs), TheirsPath: "theirs"}); !errors.Is(err, ErrRefused) {
		t.Fatalf("::gentoo gaining PYTHON_COMPAT is not mechanical for a copy without one, got %v", err)
	}
}
