package buildenv

import (
	"regexp"
	"slices"

	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
)

// A binary package records the subslots it was built against. When the
// environment cannot provide one of them any more, the resolve fails although
// the same version builds from source: dev-cpp/libcmis asked for
// dev-libs/boost:0/1.90.0= and kept app-office/libreoffice waiting at every
// check (2026-12-26). Emerge names the binary package that asked, so that one
// package is built from source instead.

// excludeBinaries has emerge leave the binary packages of a space-separated
// list of packages alone.
const excludeBinaries = "--usepkg-exclude="

// requiredByBinary is the line of a failed resolve naming the binary package
// whose dependency could not be satisfied.
var requiredByBinary = regexp.MustCompile(`(?m)^\(dependency required by "([^"/\s]+)/([^":\s]+)(?:::?[^"]*)?" \[binary\]\)`)

// staleBinariesLocked returns the packages, as category/package, a failed
// resolve blames a binary package of, without those excluded already.
func (s *Session) staleBinariesLocked(out []byte) []string {
	var stale []string
	for _, m := range requiredByBinary.FindAllSubmatch(out, -1) {
		name, _, ok := targets.SplitPF(string(m[2]))
		if !ok {
			continue
		}
		// A binary package may carry its build number after the version
		// ("libcmis-0.6.3-2"), and no package name ends in a version (PMS 3.1.2).
		if inner, _, ok := targets.SplitPF(name); ok {
			name = inner
		}
		pkg := string(m[1]) + "/" + name
		if !slices.Contains(s.excluded, pkg) && !slices.Contains(stale, pkg) {
			stale = append(stale, pkg)
		}
	}
	return stale
}
