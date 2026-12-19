package autoupdate

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// reverseBoundsGate asks the question no forward resolve asks: does another
// package of the overlay refuse the candidate? sci-ml/onnx-1.24.0 went READY on
// 2026-12-19 while sci-libs/onnxruntime-1.32.0, the newest upstream, needs
// <sci-ml/onnx-1.24. Publishing it leaves the two uninstallable together, and
// once the cooldown ends the clean deletes the onnx that worked.
//
// Only a bound the bump newly breaks counts: an unconditional `<` or `<=` in
// the newest version of the other package, met by the version being replaced,
// not met by the candidate nor by an ebuild of another slot, which stays.
// Conditional bounds (USE, ||) are left out because the overlay offers a way
// around them, and `=`/`~` pins because their packages are bumped together.
//
// The gate is declined over the host and Undetermined, so the bump is WAIT: it
// passes by itself once the other package raises its bound. ok is false when
// nothing refuses the candidate, and when the overlay keeps no md5-cache.
func (a *Applier) reverseBoundsGate(pkg, version string) (validate.GateResult, bool) {
	atom := PackageAtom(pkg)
	current, err := a.resolveCurrentVersion(pkg)
	if atom == "" || err != nil {
		return validate.GateResult{}, false
	}
	cache, err := readOverlayCache(filepath.Join(a.overlayPath, "metadata", "md5-cache"))
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.logger().Warn("the bounds other packages put on the bump were not checked", "package", pkg, "version", version, "err", err)
		}
		return validate.GateResult{}, false
	}

	refusals := boundsRefusing(cache, atom, current, version)
	if len(refusals) == 0 {
		return validate.GateResult{}, false
	}
	return validate.GateResult{
		Gate:    validate.GateDependencies,
		Outcome: validate.OutcomeSkipped,
		Reason: fmt.Sprintf("%s-%s is refused by another package of this overlay: %s; bump that package first, or set hold = true on this record until it moves",
			atom, version, strings.Join(refusals, ", ")),
		Declined:     validate.DeclineHost,
		Undetermined: true,
	}, true
}

// boundsRefusing lists, as "<cat/pkg-version> needs <bound>", the bounds on
// atom that current meets and version breaks, in each other package's newest
// ebuild.
func boundsRefusing(cache map[string]map[string]cacheEntry, atom, current, version string) []string {
	slot := cache[atom][current].slot
	var refusals []string
	for other, versions := range cache {
		if other == atom {
			continue
		}
		newest := newestVersion(versions)
		for _, bound := range upperBounds(versions[newest].deps, atom) {
			if bound.allows(current) && !bound.allows(version) && !keptElsewhere(cache[atom], slot, bound) {
				refusals = append(refusals, fmt.Sprintf("%s-%s needs %s", other, newest, bound))
			}
		}
	}
	slices.Sort(refusals)
	return slices.Compact(refusals)
}

// upperBound is a `<cat/pkg-version` dependency.
type upperBound struct {
	op, atom, version string
}

func (b upperBound) String() string { return b.op + b.atom + "-" + b.version }

func (b upperBound) allows(version string) bool {
	c := ebuild.CompareVersions(version, b.version)
	return c < 0 || (c == 0 && b.op == "<=")
}

// cacheEntry is what the gate reads of one md5-cache file.
type cacheEntry struct {
	slot string // without the subslot
	deps string
}

// cacheNameRe splits an md5-cache file name into package and version.
var cacheNameRe = regexp.MustCompile(`^(.+?)-([0-9][^-]*(?:-r[0-9]+)?)$`)

// readOverlayCache reads every entry of an md5-cache, by atom and version. Live
// ebuilds are left out: their dependencies follow upstream's branch.
func readOverlayCache(dir string) (map[string]map[string]cacheEntry, error) {
	categories, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("reading the md5-cache: %w", err)
	}
	cache := map[string]map[string]cacheEntry{}
	for _, category := range categories {
		if !category.IsDir() {
			continue
		}
		files, err := os.ReadDir(filepath.Join(dir, category.Name()))
		if err != nil {
			return nil, fmt.Errorf("reading the md5-cache: %w", err)
		}
		for _, file := range files {
			m := cacheNameRe.FindStringSubmatch(file.Name())
			if m == nil || isLiveEbuild(file.Name(), m[2]) {
				continue
			}
			body, err := os.ReadFile(filepath.Join(dir, category.Name(), file.Name())) //nolint:gosec // G304: an entry listed under the overlay's md5-cache
			if err != nil {
				return nil, fmt.Errorf("reading the md5-cache: %w", err)
			}
			atom := category.Name() + "/" + m[1]
			if cache[atom] == nil {
				cache[atom] = map[string]cacheEntry{}
			}
			cache[atom][m[2]] = parseCacheEntry(body)
		}
	}
	return cache, nil
}

func parseCacheEntry(body []byte) cacheEntry {
	var entry cacheEntry
	var deps []string
	scanner := bufio.NewScanner(bytes.NewReader(body))
	scanner.Buffer(nil, len(body)+1) // SRC_URI of a Rust package is one very long line
	for scanner.Scan() {
		key, value, _ := strings.Cut(scanner.Text(), "=")
		switch key {
		case "SLOT":
			entry.slot, _, _ = strings.Cut(value, "/")
		case "DEPEND", "RDEPEND", "BDEPEND", "PDEPEND":
			deps = append(deps, value)
		}
	}
	entry.deps = strings.Join(deps, " ")
	return entry
}

var upperBoundRe = regexp.MustCompile(`^(<=?)([A-Za-z0-9+_.-]+/[A-Za-z0-9+_.-]+?)-([0-9][^:\[]*)(?:[:\[].*)?$`)

// upperBounds returns the `<` and `<=` dependencies on atom that apply under
// every USE: those inside a `flag? ( )` or `|| ( )` group are skipped.
func upperBounds(deps, atom string) []upperBound {
	var bounds []upperBound
	var groups []bool // true: the group, or one around it, is conditional
	conditional, next := false, false
	for _, token := range strings.Fields(deps) {
		switch {
		case token == "(":
			groups = append(groups, conditional)
			conditional = conditional || next
			next = false
		case token == ")":
			if len(groups) > 0 {
				conditional = groups[len(groups)-1]
				groups = groups[:len(groups)-1]
			}
		case token == "||" || strings.HasSuffix(token, "?"):
			next = true
		case !conditional:
			if m := upperBoundRe.FindStringSubmatch(token); m != nil && m[2] == atom {
				bounds = append(bounds, upperBound{op: m[1], atom: m[2], version: m[3]})
			}
		}
	}
	return bounds
}

// keptElsewhere reports whether a version of another slot than slot meets
// bound: the bump replaces its own slot only.
func keptElsewhere(versions map[string]cacheEntry, slot string, bound upperBound) bool {
	for version, entry := range versions {
		if entry.slot != slot && bound.allows(version) {
			return true
		}
	}
	return false
}

func newestVersion(versions map[string]cacheEntry) string {
	newest := ""
	for version := range versions {
		if newest == "" || ebuild.CompareVersions(version, newest) > 0 {
			newest = version
		}
	}
	return newest
}
