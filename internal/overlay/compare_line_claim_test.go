package overlay

import "testing"

// TestApplyLineClaimKeepsASiblingLinesDeclarationOffTheRow reproduces the
// 2026-12-13 rows: "dev-cpp/gtkmm 4.24.0 … patched — declared by
// dev-cpp/gtkmm@3.24" and "media-gfx/inkscape 1.5_alpha … declared by
// media-gfx/inkscape@stable", where the shown version belongs to a line that
// declares nothing.
func TestApplyLineClaimKeepsASiblingLinesDeclarationOffTheRow(t *testing.T) {
	const mirrored = "Mirrored from ::gentoo at the same version only to widen PYTHON_COMPAT"
	gtkmm := Divergence{
		Patched: true, Entry: "dev-cpp/gtkmm@3.24", Reason: mirrored,
		LineClaims: map[string]LineClaim{
			"3.24.12": {Entry: "dev-cpp/gtkmm@3.24", Reason: mirrored},
			"4.24.0":  {Entry: "dev-cpp/gtkmm@4"},
		},
	}
	inkscape := Divergence{
		Patched: true, Entry: "media-gfx/inkscape@stable", Reason: mirrored,
		LineClaims: map[string]LineClaim{
			"1.4.4-r1":  {Entry: "media-gfx/inkscape@stable", Reason: mirrored},
			"1.5_alpha": {Entry: "media-gfx/inkscape@testing"},
		},
	}

	for _, tc := range []struct {
		name, category, pkg, local, remote string
		status                             CompareStatus
		div                                Divergence
		wantEntry                          string // "" = no declaration on the row
	}{
		{"gtkmm 4 row, owned by the silent @4 line", "dev-cpp", "gtkmm", "4.24.0", "4.22.0", StatusNewer, gtkmm, ""},
		{"inkscape alpha row, owned by the silent @testing line", "media-gfx", "inkscape", "1.5_alpha", "1.4.4-r1", StatusNewer, inkscape, ""},
		{"gtkmm 3.24 row, owned by the declaring line", "dev-cpp", "gtkmm", "3.24.12", "3.24.12", StatusUpToDate, gtkmm, "dev-cpp/gtkmm@3.24"},
		{"a version no line claims falls back to the atom's entry", "dev-cpp", "gtkmm", "5.0", "4.22.0", StatusNewer, gtkmm, "dev-cpp/gtkmm@3.24"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := CompareResult{
				Category: tc.category, Package: tc.pkg,
				LocalVersion: tc.local, RemoteVersion: tc.remote,
				Status: tc.status, Patched: tc.div.Patched,
			}
			applyLineClaim(&r, tc.div)
			r.Verdict = deriveVerdict(r.Status, tc.div, true)

			found, ok := declFinding(declFindings(r), tc.pkg)
			if tc.wantEntry == "" {
				if ok {
					t.Errorf("the %s row carries %q (%q), a sibling line's declaration", tc.local, found.Detail, found.Effect.Text)
				}
				if !r.Patched || !r.PatchedOtherLine {
					t.Errorf("Patched = %v, PatchedOtherLine = %v; the atom stays patched so prune keeps refusing it", r.Patched, r.PatchedOtherLine)
				}
				return
			}
			if !ok || found.Entry != tc.wantEntry || found.Effect.Text != mirrored {
				t.Errorf("declaration = %+v (found %v), want one by %q carrying the line's text", found, ok, tc.wantEntry)
			}
		})
	}
}

// TestShownVersionDeclaredReadsTheRowsOwnLine pins that a differing pair owned
// by a silent line is an undeclared divergence of that version, while the
// atom-wide Patched (verdict, prune) is untouched.
func TestShownVersionDeclaredReadsTheRowsOwnLine(t *testing.T) {
	r := CompareResult{Patched: true, PatchedOtherLine: true, Verified: VerifiedDiffers}
	if r.ShownVersionDeclared() {
		t.Error("ShownVersionDeclared = true for a row whose own line declares nothing")
	}
	if !isUndeclaredDivergence(r) {
		t.Error("a differing pair owned by a silent line is not reported as undeclared")
	}
	r.PatchedOtherLine = false
	if !r.ShownVersionDeclared() || isUndeclaredDivergence(r) {
		t.Error("a row whose own line declares is not read as declared")
	}
}
