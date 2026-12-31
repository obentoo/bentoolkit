package validate

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
)

// crateListTimeout bounds one listing pass for the crates gate. A crates
// tarball is an xz of a thousand unpacked crates, which archiveTimeout, sized
// for a source archive, would cut on a loaded host.
const crateListTimeout = 2 * time.Minute

// maxCargoLocks caps how many Cargo.lock files of one archive are read, the
// shallowest first: each costs one pass over the archive.
const maxCargoLocks = 24

// CargoLock is one Cargo.lock of a source archive.
type CargoLock struct {
	Member string
	Body   []byte
}

// CargoLocks returns the Cargo.lock files of archive, shallowest first. Nothing
// is written to disk. An archive holding none is an empty answer, not an error.
func CargoLocks(ctx context.Context, archive string) ([]CargoLock, error) {
	members, err := listMembers(ctx, archive, crateListTimeout, func(name string) bool {
		return path.Base(name) == "Cargo.lock" && !strings.HasSuffix(name, "/")
	})
	if err != nil {
		return nil, err
	}
	slices.SortStableFunc(members, func(a, b string) int {
		return strings.Count(a, "/") - strings.Count(b, "/")
	})
	var locks []CargoLock
	for _, member := range members[:min(len(members), maxCargoLocks)] {
		body, err := extractArchiveMember(ctx, archive, member)
		if err != nil {
			return nil, err
		}
		locks = append(locks, CargoLock{Member: member, Body: body})
	}
	return locks, nil
}

// CrateWraps returns the text of archive's Meson crate wraps
// (subprojects/*-rs.wrap) joined together, read in one pass. An archive
// holding none is an empty answer, not an error.
func CrateWraps(ctx context.Context, archive string) ([]byte, error) {
	members, err := listMembers(ctx, archive, crateListTimeout, func(name string) bool {
		return path.Base(path.Dir(name)) == "subprojects" && strings.HasSuffix(name, "-rs.wrap")
	})
	if err != nil || len(members) == 0 {
		return nil, err
	}
	for _, member := range members {
		if err := validMemberName(member); err != nil {
			return nil, fmt.Errorf("refusing to extract from %s: %w", archive, err)
		}
	}
	return extractArchiveMembers(ctx, archive, "extracting the crate wraps", members)
}

// VisitArchiveNames hands visit every member name of archive, in its order, from
// the index alone. Keeping what matters is the caller's: a crates tarball lists
// tens of thousands of files for a thousand crates.
func VisitArchiveNames(ctx context.Context, archive string, visit func(name string)) error {
	_, err := listMembers(ctx, archive, crateListTimeout, func(name string) bool {
		visit(name)
		return false
	})
	return err
}

// FindNamedDistfile is FindDistfile over names the caller supplies, for a
// staged tree whose Manifest names no archive.
func FindNamedDistfile(names []string, distdir, pn, version string) (string, error) {
	return selectDistfile(names, suppliedSource, distdir, pn, version)
}
