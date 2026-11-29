package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// s103Plain is an ebuild bumped past ::gentoo that never was a mirror: no
// "Mirrored from ::gentoo" header (dev-util/breakpad and sys-firmware/edk2 on
// 2026-11-28).
const s103Plain = `EAPI=8

DESCRIPTION="Not a mirror"
SLOT="0"
KEYWORDS="amd64 arm64 x86"
`

// writeS103Record writes a registry whose one record has the given patched text.
func writeS103Record(t *testing.T, c *testCLI, atom, patched string) {
	t.Helper()
	body := "[\"" + atom + "\"]\nurl = \"https://example.invalid/\"\nparser = \"regex\"\npattern = 'x-([0-9.]+)\\.tar'\n" +
		"patched = \"\"\"\n" + patched + "\n\"\"\"\ncomments = \"\"\"\nfixture.\n\"\"\"\n# END\n"
	s103WriteEbuild(t, filepath.Join(c.Overlay(), ".autoupdate"), "packages.toml", body)
}

// TestApplyMirrorWarningOnlyWhenTheProseExists: the conversion warning names
// the header comment and the registry `patched` text only when they say
// "Mirrored from ::gentoo". On main it fired for every bump past ::gentoo, so
// breakpad and edk2, which carry neither, were told to rewrite prose they
// never had.
func TestApplyMirrorWarningOnlyWhenTheProseExists(t *testing.T) {
	cases := []struct {
		name, patched string
		wantHeader    bool
		wantPatched   bool
	}{
		{name: "no header, no patched text"},
		{name: "no header, unrelated patched text", patched: "Carries a local fix for the build system."},
		{name: "patched text only", patched: "Mirrored from ::gentoo at the same version only to widen PYTHON_COMPAT to python3_15.", wantPatched: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bump := s103Bump{atom: "dev-util/plain", ebuild: s103Plain, gentoo: []string{"1.0"}}
			c, _ := s103World(t, true, bump)
			if tc.patched != "" {
				writeS103Record(t, c, bump.atom, tc.patched)
			}
			stdout, _ := s103Run(t, c, bump.atom, bump)

			// Precondition: the bump did leave ::gentoo behind (KEYWORDS rewritten).
			got, err := os.ReadFile(filepath.Join(c.Overlay(), "dev-util", "plain", "plain-1.1.ebuild"))
			if err != nil || !strings.Contains(string(got), `KEYWORDS="~amd64"`) {
				t.Fatalf("precondition: plain-1.1 was not converted (%v):\n%s", err, got)
			}
			block := strings.ToLower(s103Block(stdout, bump.atom))
			if strings.Contains(block, "header comment") != tc.wantHeader {
				t.Errorf("header warning = %v, want %v\nstdout:\n%s", !tc.wantHeader, tc.wantHeader, stdout)
			}
			if strings.Contains(block, "`patched` text") != tc.wantPatched {
				t.Errorf("patched warning = %v, want %v\nstdout:\n%s", !tc.wantPatched, tc.wantPatched, stdout)
			}
		})
	}
}
