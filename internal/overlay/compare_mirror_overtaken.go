package overlay

import (
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// mirrorStates measures every SLOT of pkg whose best ebuild lists python3_15
// against ::gentoo (mirror.Assess) and keeps every one that is not current.
// Like mirrorAheadVersions it needs ::gentoo's package directory on disk, so an
// API-only provider yields nothing; a tree that cannot be read yields nothing
// too, since an unread tree proves no overtake.
func mirrorStates(pkg repo.PackageInfo, prov provider.Provider, overlayPath, patched string) []mirror.Assessment {
	dirProv, ok := prov.(provider.PackageDirProvider)
	if overlayPath == "" || !ok {
		return nil
	}
	upstreamDir, err := dirProv.LocalPackagePath(pkg.Category, pkg.Package)
	if err != nil {
		return nil
	}
	gentoo := filepath.Dir(filepath.Dir(upstreamDir))
	all, err := mirror.Assess(overlayPath, gentoo, pkg.Category, pkg.Package, patched)
	if err != nil {
		return nil
	}
	var out []mirror.Assessment
	for _, a := range all {
		if a.State != mirror.StateCurrent {
			out = append(out, a)
		}
	}
	return out
}

// mirrorOvertaken reports whether any slot of the result was overtaken.
func mirrorOvertaken(states []mirror.Assessment) bool {
	for _, a := range states {
		if a.State == mirror.StateOvertaken {
			return true
		}
	}
	return false
}

// mirrorStateFindings turns every result's mirrors that are not current into
// findings. The overtaken ones already set the verdict to needs-rebase; these
// say why.
func mirrorStateFindings(results []CompareResult) []Finding {
	var out []Finding
	for _, r := range results {
		for _, a := range r.Mirrors {
			kind := FindingMirrorRedundant
			switch a.State {
			case mirror.StateOvertaken:
				kind = FindingMirrorOvertaken
			case mirror.StateKept:
				kind = FindingMirrorKept
			case mirror.StateUnattributed:
				kind = FindingMirrorUnattributed
			case mirror.StateStale:
				kind = FindingMirrorStale
			case mirror.StateRedundant, mirror.StateCurrent:
			}
			out = append(out, Finding{
				Kind:     kind,
				Atom:     r.Category + "/" + r.Package,
				Version:  a.Ours,
				Upstream: a.Gentoo,
				Detail:   a.Detail(),
			})
		}
	}
	return out
}
