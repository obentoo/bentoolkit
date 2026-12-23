package mirror

import (
	"fmt"
	"path/filepath"
	"strings"
)

// staleness says how ::gentoo's ebuild of the version we mirror departs from
// our copy, "" when it does not. ::gentoo edits ebuilds in place, and a copy of
// the old text then reads as up to date in every comparison of versions: on
// 2026-12-23 that hid eight of the overlay's mirrors, llvm-core/llvm-23.1.8
// without ::gentoo's patchset among them.
//
// It is "" too when a tag of ours declares more than the python target: which
// of two edits a line comes from is then a guess.
func staleness(overlay, gentoo, category, pn string, ours, theirs version) (string, error) {
	if beyond, _ := declaredBeyondTarget(ours.body); beyond != "" {
		return "", nil
	}
	a, b := []byte(ours.body), []byte(theirs.body)
	var parts []string
	if line := Divergence(a, b, nil); line != "" {
		if only := undeclaredLines(theirs.body, [][]byte{a}); only != "" {
			parts = append(parts, fmt.Sprintf("::gentoo's has %q", only))
		}
		if only := undeclaredLines(ours.body, [][]byte{b}); only != "" {
			parts = append(parts, fmt.Sprintf("ours has %q", only))
		}
		if len(parts) == 0 {
			parts = append(parts, fmt.Sprintf("the same lines stand in another order from %q on", line))
		}
	}
	files, err := FilesDiverging(a, pn, ours.pvr,
		filepath.Join(overlay, category, pn, "files"), filepath.Join(gentoo, category, pn, "files"))
	if err != nil {
		return "", err
	}
	for _, f := range files {
		parts = append(parts, "files/"+f)
	}
	return strings.Join(parts, "; "), nil
}

// staleDetail is Detail for StateStale.
func (a Assessment) staleDetail() string {
	advice := "cannot tell whose change that is: compare the two, then re-derive the mirror from that ebuild or declare what is ours"
	if a.PythonOnlyTags {
		advice = "our BENTOO-DIVERGENCE tags declare only the " + Target + " change, so it is ::gentoo's own edit unless the tags are wrong: re-derive the mirror from that ebuild"
	}
	return fmt.Sprintf("stale: our mirror of %s-%s (SLOT %s) is not ::gentoo's ebuild of that version any more, which has no %s yet: %s; %s",
		a.Package, a.Ours, a.Slot, Target, a.Stale, advice)
}
