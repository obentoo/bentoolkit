package targets

import (
	"reflect"
	"strings"
	"testing"
)

const anyCompatPolicy = "[required]\npython_targets = [\"python3_15\"]\npython_single_target = [\"python3_15\"]\n"

// gstQt6 is media-plugins/gst-plugins-qt6-1.28.10 as autoupdate staged it.
const gstQt6 = "EAPI=8\nPYTHON_COMPAT=( python3_{11..13} )\ninherit meson python-any-r1 xdg-utils\nBDEPEND=\"${PYTHON_DEPS}\"\n"

func TestAnyCompatGapOf(t *testing.T) {
	p, err := DecodePolicy([]byte(anyCompatPolicy))
	if err != nil {
		t.Fatal(err)
	}
	missing := []string{"dev-lang/python-3.13.18_p1", "dev-qt/qtbase-6.12.1"}
	gap, ok := p.AnyCompatGapOf("media-plugins/gst-plugins-qt6", []byte(gstQt6), missing)
	if !ok {
		t.Fatal("a PYTHON_COMPAT without python3_15 behind a missing python-3.13 was not recognised")
	}
	want := AnyCompatGap{
		Compat:       []string{"python3_11", "python3_12", "python3_13"},
		Required:     []string{"python3_15"},
		Interpreters: []string{"dev-lang/python-3.13.18_p1"},
	}
	if !reflect.DeepEqual(gap, want) {
		t.Fatalf("gap = %+v, want %+v", gap, want)
	}
	if r := gap.Remedy(); r != "widen PYTHON_COMPAT in the ebuild to include python3_15" {
		t.Errorf("Remedy = %q", r)
	}
	reason := AnyCompatGapReason("media-plugins/gst-plugins-qt6", "1.28.10", gap)
	for _, w := range []string{"python3_11 python3_12 python3_13", "python3_15", PolicyFile, "widen PYTHON_COMPAT"} {
		if !strings.Contains(reason, w) {
			t.Errorf("reason %q does not name %q", reason, w)
		}
	}
	if strings.Contains(reason, "install ") {
		t.Errorf("reason %q tells the operator to install something", reason)
	}
	if !gap.OfferedBy([]byte("PYTHON_COMPAT=( python3_{13..15} )\n")) || gap.OfferedBy([]byte(gstQt6)) {
		t.Error("OfferedBy misreads which ebuild offers python3_15")
	}

	exempt, err := DecodePolicy([]byte(anyCompatPolicy + "[[exempt]]\natom = \"media-plugins/gst-plugins-qt6\"\ngroups = [\"python_targets\", \"python_single_target\"]\nreason = \"upstream\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		policy  *Policy
		content string
		missing []string
	}{
		"compat offers python3_15":    {p, strings.Replace(gstQt6, "{11..13}", "{11..15}", 1), missing},
		"no interpreter missing":      {p, gstQt6, []string{"dev-qt/qtbase-6.12.1"}},
		"the required slot missing":   {p, gstQt6, []string{"dev-lang/python-3.15.3::gentoo"}},
		"compat from a variable":      {p, "PYTHON_COMPAT=( ${X} )\ninherit python-any-r1\n", missing},
		"no PYTHON_COMPAT":            {p, "inherit meson\n", missing},
		"exempted from both groups":   {exempt, gstQt6, missing},
		"a package named like python": {p, gstQt6, []string{"dev-lang/python-exec-2.4.10"}},
	} {
		if gap, ok := tc.policy.AnyCompatGapOf("media-plugins/gst-plugins-qt6", []byte(tc.content), tc.missing); ok {
			t.Errorf("%s: reported %+v", name, gap)
		}
	}
}

func TestGapRemedy(t *testing.T) {
	for g, want := range map[*Gap]string{
		{Group: "python_single_target", Missing: []string{"python3_15"}}: "add python3_15 to PYTHON_COMPAT in the ebuild",
		{Group: "lua_single_target", Missing: []string{"lua5-4"}}:        "add lua5-4 to LUA_COMPAT in the ebuild",
		{Group: "ruby_targets", Missing: []string{"ruby34"}}:             "add ruby34 to USE_RUBY in the ebuild",
	} {
		if got := g.Remedy(); got != want {
			t.Errorf("Remedy = %q, want %q", got, want)
		}
	}
}
