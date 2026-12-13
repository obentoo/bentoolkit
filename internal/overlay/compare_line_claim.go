package overlay

// LineClaim is the registry line that claims one overlay version: the key
// whose ":slot" and `series` select that ebuild, and what it declares.
//
// It exists because one atom can carry several lines with their own
// declarations. On 2026-12-13 dev-cpp/gtkmm@3.24 declared `patched` while
// dev-cpp/gtkmm@4 declared nothing, and the 4.24.0 row printed the 3.24 line's
// text as if it described 4.24.0.
type LineClaim struct {
	// Entry is the registry key, verbatim.
	Entry string
	// Reason is the line's trimmed `patched` text; "" means the line declares
	// nothing.
	Reason string
}

// applyLineClaim fills the declaration fields of result from div, attributing
// a declaration only to a version its own line claims.
//
// Patched is left as the caller set it, atom-wide: it decides the verdict and
// prune's refusal, and "any line patched" can only suppress a removal, never
// produce one. What changes is who SPEAKS for the row:
//
//   - the line claiming LocalVersion declares: it speaks;
//   - that line declares nothing: no declaration is printed for the row, and
//     PatchedOtherLine records why Patched is still true;
//   - no line claims LocalVersion (no claims recorded, or an ebuild outside
//     every series): the atom-level Entry speaks, which is the behaviour from
//     before claims existed.
func applyLineClaim(result *CompareResult, div Divergence) {
	if !div.Patched {
		return
	}
	claim, claimed := div.LineClaims[result.LocalVersion]
	switch {
	case !claimed:
		result.PatchedBy, result.PatchedReason = div.Entry, div.Reason
	case claim.Reason != "":
		result.PatchedBy, result.PatchedReason = claim.Entry, claim.Reason
	default:
		result.PatchedOtherLine = true
	}
}

// ShownVersionDeclared reports whether a registry line declares a divergence
// for the version the row shows. It is Patched narrowed to that version: a
// patched sibling line keeps the package from being removed, but it says
// nothing about whether this version's own difference from ::gentoo is
// intended, so such a difference is reported (and reviewed) as undeclared.
func (r CompareResult) ShownVersionDeclared() bool {
	return r.Patched && !r.PatchedOtherLine
}
