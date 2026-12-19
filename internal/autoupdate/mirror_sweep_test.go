package autoupdate

import (
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// TestSweepMirrors_SeriesRecordOwnsTheMirror is the 2026-12-16 LLVM 23.1.8
// sweep: the records are keyed by series (llvm-core/clang@23), and the sweep
// reported each overtaken mirror as having no record, telling the maintainer
// to re-mirror by hand while the record existed and held it.
func TestSweepMirrors_SeriesRecordOwnsTheMirror(t *testing.T) {
	w := newRemirrorWorld(t, "1")
	w.write(t, w.overlay, gdbPkg, "18.1-r2", remirrorOurs(remirrorGentoo("0", "x")))
	w.write(t, w.gentoo, gdbPkg, "18.1-r3", remirrorGentoo("0", "y"))

	sweep, err := SweepMirrors(w.overlay, w.gentoo, &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
		gdbPkg + "@17": {Series: `^17\.`},
		gdbPkg + "@18": {Series: `^18\.`, Hold: true},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(sweep.Overtaken) != 1 {
		t.Fatalf("overtaken = %+v, want the one gdb mirror", sweep.Overtaken)
	}
	if got := sweep.Overtaken[0]; got.Record != gdbPkg+"@18" || got.Refused != "hold = true" {
		t.Errorf("record = %q, refused = %q: want %s@18 refused by its hold", got.Record, got.Refused, gdbPkg)
	}
}

// TestRecordFor_Precedence pins the lookup order: the per-slot key, then a
// series record matching our version, then the bare atom.
func TestRecordFor_Precedence(t *testing.T) {
	const atom = "llvm-core/clang"
	held := registry.PackageConfig{Hold: true}
	tests := []struct {
		name    string
		records map[string]registry.PackageConfig
		version string
		want    string
		refused string
	}{
		{"slot key wins", map[string]registry.PackageConfig{atom + ":23": {}, atom + "@23": {Series: `^23\.`}}, "23.1.7-r1", atom + ":23", ""},
		{"series matches the version", map[string]registry.PackageConfig{atom + "@22": {Series: `^22\.`}, atom + "@23": {Series: `^23\.`, Hold: true}}, "23.1.7-r1", atom + "@23", "hold = true"},
		{"series beats the bare atom", map[string]registry.PackageConfig{atom: held, atom + "@23": {Series: `^23\.`}}, "23.1.7", atom + "@23", ""},
		{"bare atom when no series matches", map[string]registry.PackageConfig{atom: held, atom + "@22": {Series: `^22\.`}}, "23.1.7", atom, "hold = true"},
		{"a series record of another slot is skipped", map[string]registry.PackageConfig{atom + ":22@x": {Series: `^23\.`}}, "23.1.7", "", MirrorNoRecord},
		{"another package's record is not ours", map[string]registry.PackageConfig{"llvm-core/clang-common@23": {Series: `^23\.`}}, "23.1.7", "", MirrorNoRecord},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			key, refused := recordFor(tt.records, atom, "23", tt.version)
			if key != tt.want || refused != tt.refused {
				t.Errorf("recordFor = (%q, %q), want (%q, %q)", key, refused, tt.want, tt.refused)
			}
		})
	}
}
