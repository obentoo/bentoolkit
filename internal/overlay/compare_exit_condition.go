package overlay

import (
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// exitMet reports the exit condition of the shown version's `patched` text,
// when ::gentoo meets it (mirror.CheckExit). It reads PatchedReason, the text
// of the registry line that claims that version, never a sibling line's.
//
// It needs ::gentoo on disk; an API-only provider or an unreadable tree yields
// nothing. It never changes the verdict: a copy may have gained a reason of its
// own since the text was written, and only a person can tell.
func exitMet(result CompareResult, prov provider.Provider, overlayPath string) *mirror.ExitMet {
	dirProv, ok := prov.(provider.PackageDirProvider)
	if overlayPath == "" || result.PatchedReason == "" || !ok {
		return nil
	}
	upstreamDir, err := dirProv.LocalPackagePath(result.Category, result.Package)
	if err != nil {
		return nil
	}
	met, err := mirror.CheckExit(overlayPath, filepath.Dir(filepath.Dir(upstreamDir)),
		result.Category, result.Package, result.LocalVersion, result.PatchedReason)
	if err != nil {
		return nil
	}
	return met
}

// exitMetFindings turns every result's met exit condition into a finding. A
// package with a mirror-redundant finding gets none: it already says "retire".
func exitMetFindings(results []CompareResult) []Finding {
	var out []Finding
	for _, r := range results {
		if r.ExitMet == nil || mirrorRedundant(r.Mirrors) {
			continue
		}
		atom := r.Category + "/" + r.Package
		out = append(out, Finding{
			Kind:     FindingExitConditionMet,
			Atom:     atom,
			Version:  r.ExitMet.Ours,
			Upstream: r.ExitMet.Gentoo,
			Detail:   r.ExitMet.Detail(atom),
		})
	}
	return out
}

func mirrorRedundant(states []mirror.Assessment) bool {
	for _, a := range states {
		if a.State == mirror.StateRedundant {
			return true
		}
	}
	return false
}
