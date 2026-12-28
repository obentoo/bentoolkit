package autoupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
)

// ErrDistfileReused marks a bump that fetches nothing new: every distfile
// named for the new version has the bytes of one the overlay already publishes
// under another name.
//
// app-containers/pods took its archive from a COMMIT its record did not track
// and named it after ${P}, so each bump downloaded the 2.4.0 source under the
// new version's name, passed every gate, and shipped 2.4.0 as 3.0.0 to 3.3.0
// (found 2026-12-26).
var ErrDistfileReused = errors.New("the bump fetches the previous version's distfile under a new name")

// refuseReusedDistfiles compares the Manifest just written for the candidate
// with the published one and fails on a bump that brings no new content.
//
// Three kinds of bump repeat a file on purpose and are left alone: a revision
// of the published version, whose distfile may be named after ${PVR}; a record
// that tracks a commit or fills an aux_var, because this check resolved what
// the ebuild fetches and equal bytes then mean upstream tagged the snapshot the
// overlay already had; and a candidate written into the published directory,
// whose Manifest no longer tells the two versions apart.
//
// Like crossCheckGentooDigests it runs after the LLM fixer, never before it.
func (a *Applier) refuseReusedDistfiles(cand candidatePaths, pkg, version string, result *ApplyResult) error {
	cfg := a.configs[pkg]
	if !cand.staged || cfg.Track == "commit" || cfg.AuxVar != "" {
		return nil
	}
	category, name, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil
	}
	ours, err := os.ReadFile(filepath.Join(cand.pkgDir, "Manifest"))
	if err != nil {
		return nil //nolint:nilerr // no Manifest is the coverage check's finding, not this one's
	}
	published, err := os.ReadFile(filepath.Join(a.overlayPath, category, name, "Manifest")) //nolint:gosec // G304: a package directory of the configured overlay
	if err != nil {
		return nil //nolint:nilerr // nothing published to repeat
	}
	made := ""
	if result.Vendor.Generated && !result.Vendor.Mirror {
		made = result.Vendor.File
	}
	pairs := reusedDistfiles(parseManifestDists(ours), parseManifestDists(published), version, made)
	if len(pairs) == 0 {
		return nil
	}
	a.logger().Error("the bump fetches no new content; bump refused",
		"package", pkg, "version", version, "distfiles", pairs)
	return fmt.Errorf("%w: %s; either SRC_URI takes its content from something the bump does not move "+
		"(a pinned commit, tag or build number: give the record an aux_var, or use ${PV}), or upstream published the same file again",
		ErrDistfileReused, strings.Join(pairs, ", "))
}

// reusedDistfiles returns "new = old" for each distfile of ours that is named
// for version and has the bytes of a published file of another name, sorted.
//
// It returns nothing as soon as one file of ours has content the overlay does
// not publish yet, because then the bump does bring something: podofo and
// ollama-bin repeat an auxiliary archive under each new version while the main
// one changes, and a main archive may carry a commit in its name instead of the
// version. Crates are not such evidence, being chosen by the ebuild's own list,
// nor is made, the vendor tarball this run generated from the main archive.
func reusedDistfiles(ours, published map[string]manifestDist, version, made string) []string {
	var pairs []string
	for name, dist := range ours {
		if old, ok := published[name]; ok {
			if !sameDist(dist, old) {
				return nil
			}
			continue
		}
		twin := publishedTwin(dist, published, version)
		switch {
		case twin != "" && namesVersion(name, version):
			pairs = append(pairs, name+" = "+twin)
		case twin == "" && name != made && !strings.HasSuffix(name, ".crate"):
			return nil
		}
	}
	slices.Sort(pairs)
	return pairs
}

// publishedTwin returns the first published name, in order, whose file has
// dist's bytes and is not itself one of version's.
func publishedTwin(dist manifestDist, published map[string]manifestDist, version string) string {
	twin := ""
	for name, old := range published {
		if sameDist(dist, old) && !namesVersion(name, version) && (twin == "" || name < twin) {
			twin = name
		}
	}
	return twin
}

// sameDist reports whether two DIST lines describe the same bytes: equal
// sizes, and equal digests of every type both carry, at least one.
func sameDist(a, b manifestDist) bool {
	if a.size != b.size {
		return false
	}
	shared := false
	for typ, hash := range a.hashes {
		other, ok := b.hashes[typ]
		if ok && other != hash {
			return false
		}
		shared = shared || ok
	}
	return shared
}

// separators reads "1_2_3", "1-2-3" and "1.2.3" alike, for the archives an
// upstream names with another separator than Gentoo's.
var separators = strings.NewReplacer(".", "_", "-", "_")

// namesVersion reports whether a distfile name carries version, its revision
// left out.
func namesVersion(name, version string) bool {
	pv := ebuilds.RevisionSuffixRegex.ReplaceAllString(version, "")
	_, found := replaceBounded(separators.Replace(name), separators.Replace(pv), "")
	return found
}
