package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/obentoo/bentoolkit/internal/overlay"
)

// lineClaimRegistry is the two shapes measured on 2026-12-13: parallel lines
// of one atom told apart by `series` under "@label" keys, where only the OLDER
// line declares `patched` while the newest version belongs to a silent line.
const lineClaimRegistry = `["dev-cpp/gtkmm@3.24"]
url = "https://example.com/gtkmm"
parser = "json"
path = "tag_name"
series = '^3\.24\.'
patched = "Mirrored from ::gentoo at the same version only to widen PYTHON_COMPAT"
comments = """
gtkmm 3.24 line.
"""
# END

["dev-cpp/gtkmm@4"]
url = "https://example.com/gtkmm"
parser = "json"
path = "tag_name"
series = '^4\.'
comments = """
gtkmm 4 line, declaring nothing.
"""
# END

["media-gfx/inkscape@stable"]
url = "https://example.com/inkscape"
parser = "json"
path = "tag_name"
series = '^1\.4'
patched = "Mirrored from ::gentoo at the same version only to widen PYTHON_COMPAT"
comments = """
inkscape stable line.
"""
# END

["media-gfx/inkscape@testing"]
url = "https://example.com/inkscape"
parser = "json"
path = "tag_name"
series = '^1\.5'
comments = """
inkscape testing line, declaring nothing.
"""
# END
`

// TestBuildDivergenceMapRecordsWhichLineClaimsEachVersion pins that the map
// says which registry line owns each overlay version, so the report can keep
// dev-cpp/gtkmm@3.24's `patched` text off the 4.24.0 row (owned by @4) and
// media-gfx/inkscape@stable's off the 1.5_alpha row (owned by @testing).
func TestBuildDivergenceMapRecordsWhichLineClaimsEachVersion(t *testing.T) {
	dir := writeLintRegistry(t, lineClaimRegistry)
	for _, rel := range []string{
		"dev-cpp/gtkmm/gtkmm-3.24.12.ebuild",
		"dev-cpp/gtkmm/gtkmm-4.24.0.ebuild",
		"media-gfx/inkscape/inkscape-1.4.4-r1.ebuild",
		"media-gfx/inkscape/inkscape-1.5_alpha.ebuild",
	} {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(p, []byte("EAPI=8\nSLOT=\"0\"\n"), 0o600); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	m, err := buildDivergenceMap(discardLog(), dir)
	if err != nil {
		t.Fatalf("buildDivergenceMap returned %v, want nil", err)
	}

	const mirrored = "Mirrored from ::gentoo at the same version only to widen PYTHON_COMPAT"
	for _, tc := range []struct {
		atom, version string
		want          overlay.LineClaim
	}{
		{"dev-cpp/gtkmm", "4.24.0", overlay.LineClaim{Entry: "dev-cpp/gtkmm@4"}},
		{"dev-cpp/gtkmm", "3.24.12", overlay.LineClaim{Entry: "dev-cpp/gtkmm@3.24", Reason: mirrored}},
		{"media-gfx/inkscape", "1.5_alpha", overlay.LineClaim{Entry: "media-gfx/inkscape@testing"}},
		{"media-gfx/inkscape", "1.4.4-r1", overlay.LineClaim{Entry: "media-gfx/inkscape@stable", Reason: mirrored}},
	} {
		d := m[tc.atom]
		if !d.Patched {
			t.Errorf("%s: Patched = false; a patched line still marks the atom, so prune keeps refusing it", tc.atom)
		}
		got, ok := d.LineClaims[tc.version]
		if !ok {
			t.Errorf("%s-%s: no line claim recorded; claims = %v", tc.atom, tc.version, d.LineClaims)
			continue
		}
		if got != tc.want {
			t.Errorf("%s-%s: claim = %+v, want %+v", tc.atom, tc.version, got, tc.want)
		}
	}
}
