package overlay

import (
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// stableCopy measures the shown version against ::gentoo when its registry line
// keeps it for users of stable keywords (mirror.CheckStableCopy). Like exitMet,
// it needs ::gentoo on disk and yields nothing without it.
func stableCopy(result CompareResult, prov provider.Provider, overlayPath string) *mirror.StableCopy {
	dirProv, ok := prov.(provider.PackageDirProvider)
	if overlayPath == "" || result.PatchedReason == "" || !ok {
		return nil
	}
	upstreamDir, err := dirProv.LocalPackagePath(result.Category, result.Package)
	if err != nil {
		return nil
	}
	c, err := mirror.CheckStableCopy(overlayPath, filepath.Dir(filepath.Dir(upstreamDir)),
		result.Category, result.Package, result.LocalVersion, result.PatchedReason)
	if err != nil {
		return nil
	}
	return c
}

// applyStableCopy lets a copy that users of stable keywords still need answer
// for the version columns: ::gentoo is ahead in ~arch only, so nothing has to be
// re-applied, and an exit condition a ~arch version meets is not met for them.
func applyStableCopy(result *CompareResult) {
	if result.StableCopy == nil || !result.StableCopy.Needed() {
		return
	}
	result.ExitMet = nil
	if result.Verdict == VerdictNeedsRebase {
		result.Verdict = VerdictKeep
	}
}

// stableCopyFindings says, for every copy kept for users of stable keywords,
// either why a version below ::gentoo's is kept or that the reason is gone. A
// copy that is not behind needs no explanation, and one with a mirror-redundant
// finding is already told to retire.
func stableCopyFindings(results []CompareResult) []Finding {
	var out []Finding
	for _, r := range results {
		if r.StableCopy == nil || mirrorRedundant(r.Mirrors) {
			continue
		}
		atom := r.Category + "/" + r.Package
		f := Finding{Kind: FindingKeptForStable, Atom: atom, Version: r.StableCopy.Ours, Upstream: r.StableCopy.Best}
		switch {
		case !r.StableCopy.Needed():
			f.Kind, f.Upstream = FindingExitConditionMet, r.StableCopy.Stable
		case r.Status != StatusOutdated:
			continue
		}
		f.Detail = r.StableCopy.Detail(atom)
		out = append(out, f)
	}
	return out
}
