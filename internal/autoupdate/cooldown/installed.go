package cooldown

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/gentoo/pkgdb"
)

// What this host has installed is shown beside an entry, by `bentoo overlay
// cooldown status`, and releases nothing (see Sweep).

// Repo is the repository whose installed versions answer for an entry.
const Repo = "bentoo"

// Installed answers which version of a package is installed from a repository.
type Installed interface {
	// HighestInLine returns the highest installed version of e's own release
	// line: an installed net-libs/nodejs 26 says nothing about a masked 24.
	HighestInLine(e Entry, repo string) (version string, ok bool)
}

// LineFilter reports whether an installed version of e's package, in the slot
// it was installed to, belongs to e's release line. This package reads no
// registry, so its caller says what tells two lines apart.
type LineFilter func(e Entry, version, slot string) bool

// Covered reports whether the host has e's version, or a newer one of its
// release line, installed from Repo.
func Covered(inst Installed, e Entry) bool {
	v, ok := inst.HighestInLine(e, Repo)
	return ok && ebuild.CompareVersions(v, e.Version) >= 0
}

// ErrPkgdbUnreadable is wrapped by NewPkgdbInstalledContext when the
// installed-package database cannot be read.
var ErrPkgdbUnreadable = errors.New("installed-package database unreadable")

// installedVersion is one installed version and the slot it is in.
type installedVersion struct{ version, slot string }

type pkgdbInstalled struct {
	// versions is repo -> cat/pkg -> what is installed.
	versions map[string]map[string][]installedVersion
	inLine   LineFilter
}

func (p pkgdbInstalled) HighestInLine(e Entry, repo string) (version string, ok bool) {
	for _, v := range p.versions[repo][e.Package] {
		if p.inLine != nil && !p.inLine(e, v.version, v.slot) {
			continue
		}
		if !ok || ebuild.CompareVersions(v.version, version) > 0 {
			version, ok = v.version, true
		}
	}
	return version, ok
}

// NewPkgdbInstalledContext reads <root>/var/db/pkg once and answers from that
// snapshot; ctx bounds the read. A package with no repository record answers
// for no repository. inLine tells the release lines of a package apart; nil
// reads every version of it as one line.
func NewPkgdbInstalledContext(ctx context.Context, root string, inLine LineFilter) (Installed, error) {
	dir := filepath.Join(root, strings.TrimPrefix(pkgdb.DefaultRoot, "/"))
	pkgs, _, err := pkgdb.Read(ctx, dir)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrPkgdbUnreadable, err)
	}
	versions := map[string]map[string][]installedVersion{}
	for _, p := range pkgs {
		if p.Repo == "" {
			continue
		}
		if versions[p.Repo] == nil {
			versions[p.Repo] = map[string][]installedVersion{}
		}
		key := p.Category + "/" + p.Name
		versions[p.Repo][key] = append(versions[p.Repo][key], installedVersion{version: p.Version, slot: p.Slot})
	}
	return pkgdbInstalled{versions: versions, inLine: inLine}, nil
}
