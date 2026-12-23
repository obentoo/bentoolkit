package overlay

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// writeMirrorAheadEbuild writes <root>/<cat>/<pn>/<pn>-<v>.ebuild.
func writeMirrorAheadEbuild(t *testing.T, root, cat, pn, v, body string) {
	t.Helper()
	dir := filepath.Join(root, cat, pn)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, pn+"-"+v+".ebuild"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestMirrorAheadAPIProviderYieldsNothing(t *testing.T) {
	overlay := t.TempDir()
	writeMirrorAheadEbuild(t, overlay, "dev-libs", "p", "1.1", "KEYWORDS=\"amd64\"\n")
	pkg := repo.PackageInfo{Category: "dev-libs", Package: "p", Versions: []string{"1.1"}}

	// fakeProvider implements no PackageDirProvider: there is no local content
	// to read, so the finding is not produced (R3) rather than guessed.
	if got := mirrorAheadVersions(pkg, &fakeProvider{versions: map[string][]string{"dev-libs/p": {"1.0"}}}, overlay); len(got) != 0 {
		t.Errorf("an API-only provider produced %v, want nothing", got)
	}
}

func TestMirrorAheadMultiLineKeywordsIsNotBaseline(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	writeMirrorAheadEbuild(t, gentoo, "dev-libs", "p", "1.0", "KEYWORDS=\"amd64\"\n")
	writeMirrorAheadEbuild(t, overlay, "dev-libs", "p", "1.1", "KEYWORDS=\"~amd64\n\t~arm64\"\n")
	pkg := repo.PackageInfo{Category: "dev-libs", Package: "p", Versions: []string{"1.1"}}

	got := mirrorAheadVersions(pkg, &localRootedFakeProvider{root: gentoo}, overlay)
	if len(got) != 1 || got[0].Version != "1.1" || !got[0].Keywords || got[0].Header {
		t.Errorf("a multi-line KEYWORDS must read as not ~amd64: got %+v", got)
	}
}

// TestMirrorAheadBinaryKeywordsAreBaseline pins that "-* ~amd64" is the
// overlay baseline, while ::gentoo's multi-arch ~ keywords are not.
func TestMirrorAheadBinaryKeywordsAreBaseline(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	writeMirrorAheadEbuild(t, gentoo, "dev-libs", "p", "1.0", "KEYWORDS=\"amd64\"\n")
	writeMirrorAheadEbuild(t, overlay, "dev-libs", "p", "1.1", "KEYWORDS=\"-* ~amd64\"\n")
	writeMirrorAheadEbuild(t, overlay, "dev-libs", "p", "1.2", "KEYWORDS=\"~amd64 ~arm64 ~x86\"\n")
	pkg := repo.PackageInfo{Category: "dev-libs", Package: "p", Versions: []string{"1.1", "1.2"}}

	got := mirrorAheadVersions(pkg, &localRootedFakeProvider{root: gentoo}, overlay)
	if len(got) != 1 || got[0].Version != "1.2" || !got[0].Keywords {
		t.Errorf("want only 1.2 (multi-arch ~ keywords) flagged, got %+v", got)
	}
}

// TestMirrorAheadReadsTheKeywordsPortageComputed covers an ebuild that sets
// KEYWORDS in more than one branch, as espeak-ng does for a snapshot and for a
// release. The text alone cannot say which one applies; a fresh md5-cache entry
// can. A stale entry decides nothing, and the text stays ambiguous.
func TestMirrorAheadReadsTheKeywordsPortageComputed(t *testing.T) {
	const body = "if [[ ${PV} == *_p* ]]; then\n\tKEYWORDS=\"~amd64\"\nelse\n\tKEYWORDS=\"~amd64 ~arm64\"\nfi\n"
	for name, tc := range map[string]struct {
		fresh   bool
		cache   []string
		flagged bool
	}{
		"stale entry":                       {fresh: false, cache: []string{"KEYWORDS=~amd64"}, flagged: true},
		"fresh entry, keywords of ::gentoo": {fresh: true, cache: []string{"KEYWORDS=~amd64 ~arm64"}, flagged: true},
		"fresh entry, unkeyworded":          {fresh: true, flagged: true},
		"fresh entry, the overlay baseline": {fresh: true, cache: []string{"KEYWORDS=~amd64"}, flagged: false},
	} {
		t.Run(name, func(t *testing.T) {
			overlay, gentoo := t.TempDir(), t.TempDir()
			writeMirrorAheadEbuild(t, gentoo, "dev-libs", "p", "1.0", "KEYWORDS=\"amd64\"\n")
			writeMirrorAheadEbuild(t, overlay, "dev-libs", "p", "1.0_p1", body)
			writeMd5Cache(t, overlay, "dev-libs", "p", "1.0_p1", tc.fresh, tc.cache...)
			pkg := repo.PackageInfo{Category: "dev-libs", Package: "p", Versions: []string{"1.0_p1"}}

			got := mirrorAheadVersions(pkg, &localRootedFakeProvider{root: gentoo}, overlay)
			if flagged := len(got) == 1 && got[0].Keywords; flagged != tc.flagged {
				t.Errorf("flagged = %v, want %v (got %+v)", flagged, tc.flagged, got)
			}
		})
	}
}

// TestMirrorAheadFindingForShownVersionLeads pins the order the report relies
// on: its first finding becomes the row's reason, so the sentence beside a row
// showing 9.20.0 must be about 9.20.0, not the older 9.19.0 the scan met first.
func TestMirrorAheadFindingForShownVersionLeads(t *testing.T) {
	results := []CompareResult{{
		Category:     "app-text",
		Package:      "calibre",
		LocalVersion: "9.20.0",
		MirrorAhead: []MirrorAhead{
			{Version: "9.19.0", Keywords: true},
			{Version: "9.20.0", Keywords: true},
		},
	}}

	got := mirrorAheadFindings(results)
	if len(got) != 2 {
		t.Fatalf("got %d finding(s), want 2: %+v", len(got), got)
	}
	if got[0].Version != "9.20.0" || got[1].Version != "9.19.0" {
		t.Errorf("finding order is %s, %s; want the shown 9.20.0 first", got[0].Version, got[1].Version)
	}
	if !strings.HasPrefix(got[0].Detail, "version 9.20.0 is ahead") {
		t.Errorf("the shown version's finding reads %q", got[0].Detail)
	}
	if !strings.HasPrefix(got[1].Detail, "older version 9.19.0 (newest: 9.20.0) is ahead") {
		t.Errorf("the older version's finding does not say it is older: %q", got[1].Detail)
	}
	if results[0].MirrorAhead[0].Version != "9.19.0" {
		t.Errorf("the result's own MirrorAhead was reordered: %+v", results[0].MirrorAhead)
	}
}

// TestMirrorAheadFindingOrderKeptWithoutShownVersion: when the shown version
// is not mirror-shaped, nothing is reordered and each sentence still names its
// own version.
func TestMirrorAheadFindingOrderKeptWithoutShownVersion(t *testing.T) {
	results := []CompareResult{{
		Category:     "dev-libs",
		Package:      "p",
		LocalVersion: "3.0",
		MirrorAhead:  []MirrorAhead{{Version: "1.0", Header: true}, {Version: "2.0", Keywords: true}},
	}}

	got := mirrorAheadFindings(results)
	if len(got) != 2 || got[0].Version != "1.0" || got[1].Version != "2.0" {
		t.Fatalf("got %+v, want 1.0 then 2.0", got)
	}
	if !strings.HasPrefix(got[0].Detail, "older version 1.0 (newest: 3.0) ") {
		t.Errorf("finding %q does not name its version", got[0].Detail)
	}
}
