package cargocrates

import (
	"regexp"
	"slices"
)

// wrapSourceRe is a Meson wrap's crates.io address, in both spellings:
// https://crates.io/api/v1/crates/syn/2.0.87/download and
// https://static.crates.io/crates/syn/2.0.87/download.
var wrapSourceRe = regexp.MustCompile(`(?m)^\s*source_url\s*=\s*https://(?:static\.)?crates\.io/(?:api/v1/)?crates/([A-Za-z0-9_-]+)/([^/\s]+)/download\s*$`)

// ParseWraps returns the crates the given Meson wrap files fetch from
// crates.io, as "name-version", sorted and without repeats.
func ParseWraps(body []byte) []string {
	var crates []string
	for _, m := range wrapSourceRe.FindAllSubmatch(body, -1) {
		crates = append(crates, string(m[1])+"-"+string(m[2]))
	}
	slices.Sort(crates)
	return slices.Compact(crates)
}

// CompareWraps measures the ebuild's CRATES against the wraps of its release.
// moved are the wrap crates the ebuild lists at another version only, and
// matched counts those it lists at the wrap's. A wrap crate the ebuild does not
// list at all is neither: a release carries wraps for drivers the ebuild never
// builds, and only the build knows which.
func CompareWraps(wraps []string, e Ebuild) (moved []string, matched int) {
	have, exact := map[string]bool{}, map[string]bool{}
	for _, c := range e.Crates {
		have[crateName(c)], exact[c] = true, true
	}
	for _, w := range wraps {
		switch {
		case exact[w]:
			matched++
		case have[crateName(w)]:
			moved = append(moved, w)
		}
	}
	return moved, matched
}
