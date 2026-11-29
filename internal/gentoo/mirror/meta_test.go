package mirror

import "testing"

func TestKeywordedFor(t *testing.T) {
	cases := []struct {
		name, body string
		want       bool
	}{
		{"testing keyword", "KEYWORDS=\"~amd64 ~arm64\"\n", true},
		{"stable keyword", "KEYWORDS=\"amd64 x86\"\n", true},
		{"commented out (glibc -r5)", "\t#KEYWORDS=\"~amd64 ~x86\"\n", false},
		{"no assignment (snapshot)", "EAPI=8\nSLOT=0\n", false},
		{"other arch only", "KEYWORDS=\"~arm64\"\n", false},
		{"live branch then release branch", "if [[ ${PV} == 9999 ]]; then\n\tinherit git-r3\nelse\n\tKEYWORDS=\"~amd64\"\nfi\n", true},
		{"multi-line value", "KEYWORDS=\"~arm64\n\t~amd64\"\n", true},
		{"masked arch", "KEYWORDS=\"-amd64 ~arm64\"\n", false},
	}
	for _, c := range cases {
		if got := KeywordedFor(c.body, "amd64"); got != c.want {
			t.Errorf("%s: keywordedFor = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestMainSlot(t *testing.T) {
	cases := []struct {
		body, version string
		main, sub     string
		ok            bool
	}{
		{"SLOT=\"0\"\n", "2.28.5", "0", "", true},
		{"SLOT=\"2.36\"\n", "2.36.3", "2.36", "", true},
		{"SLOT=\"3/$(ver_cut 1-2)\"\n", "5.0.1", "3", "5.0", true},
		{"SLOT=\"3/$(ver_cut 1-2)\"\n", "3.4.1-r1", "3", "3.4", true},
		{"SLOT=\"0.16/4\"\n", "0.16.2-r1", "0.16", "4", true},
		{"SLOT=\"${PV}\"\n", "1.2-r3", "1.2", "", true},
		{"SLOT=\"${LLVM_MAJOR}/${LLVM_SOABI}\"\n", "23.1.5", "", "", false},
		{"PYVER=$(ver_cut 1-2)\nSLOT=\"${PYVER}\"\n", "3.15.2_p1-r1", "3.15", "", true},
		{"EAPI=8\n", "16.2.1", "", "", false}, // gcc: SLOT comes from toolchain.eclass
	}
	for _, c := range cases {
		main, sub, ok := MainSlot(c.body, c.version)
		if main != c.main || sub != c.sub || ok != c.ok {
			t.Errorf("MainSlot(%q, %q) = (%q, %q, %v), want (%q, %q, %v)",
				c.body, c.version, main, sub, ok, c.main, c.sub, c.ok)
		}
	}
}

func TestMaskMatching(t *testing.T) {
	const atom = "dev-cpp/eigen"
	cases := []struct {
		line, version, slot, sub string
		want                     bool
	}{
		{"dev-cpp/eigen:3/5.0", "5.0.1", "3", "5.0", true},
		{"dev-cpp/eigen:3/5.0", "3.4.1-r1", "3", "3.4", false},
		{"dev-cpp/eigen", "3.4.1", "3", "3.4", true},
		{">=dev-cpp/eigen-5", "5.0.1", "3", "5.0", true},
		{">=dev-cpp/eigen-5", "3.4.1", "3", "3.4", false},
		{"=dev-cpp/eigen-5.0*", "5.0.1", "3", "5.0", true},
		{"~dev-cpp/eigen-3.4.1", "3.4.1-r1", "3", "3.4", true},
		{"<dev-cpp/eigen-3.4::gentoo", "3.3.9", "3", "3.3", true},
	}
	for _, c := range cases {
		a, ok := ParseMaskAtom(c.line, atom)
		if !ok {
			t.Fatalf("ParseMaskAtom(%q) refused a valid line", c.line)
		}
		if got := MaskedBy([]MaskAtom{a}, c.version, c.slot, c.sub, true); got != c.want {
			t.Errorf("%q masks %s = %v, want %v", c.line, c.version, got, c.want)
		}
	}
	for _, line := range []string{"dev-cpp/eigen-extra", "=dev-cpp/eigen-extra-1.0", "dev-cpp/eigenx"} {
		if _, ok := ParseMaskAtom(line, atom); ok {
			t.Errorf("ParseMaskAtom(%q) accepted a line about another package", line)
		}
	}
}
