package mirror

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/common/fileutil"
)

// GuardMove is one guard line whose bound was moved up to our mirror.
type GuardMove struct {
	// Line is the 1-indexed line in profiles/package.mask.
	Line int
	// Package and Slot are the atom the line masks.
	Package, Slot string
	// From is the bound as it was written, To our version it now names.
	From, To string
}

// Old is the line as it was written.
func (m GuardMove) Old() string { return guardLine(m.Package, m.From, m.Slot) }

// New is the line as it is now written.
func (m GuardMove) New() string { return guardLine(m.Package, m.To, m.Slot) }

// String renders the move the way a linter prints a finding.
func (m GuardMove) String() string {
	return fmt.Sprintf("profiles/package.mask:%d: mirror-guard: %s -> %s", m.Line, m.Old(), m.New())
}

func guardLine(pkg, pvr, slot string) string {
	return ">" + pkg + "-" + pvr + ":" + slot + "::gentoo"
}

// GuardScope narrows MoveGuardBounds to one package and, when Slot is set, to
// one of its SLOTs. The zero value moves every line of the block.
type GuardScope struct {
	Package, Slot string
}

func (s GuardScope) covers(pkg, slot string) bool {
	return (s.Package == "" || s.Package == pkg) && (s.Slot == "" || s.Slot == slot)
}

// MoveGuardBounds returns data, the bytes of overlay's profiles/package.mask,
// with the bound of every guard line in scope that is below our mirror moved
// to our best version in its SLOT: exactly the lines StaleGuard reports as "a
// bound below our mirror's version". Every other byte is kept, comments and
// the cooldown block included.
//
// A bound is never raised past our best version, and a line is moved only
// when that version still lists python3_15: moving the guard onto an ebuild
// that is no longer a mirror would keep hiding ::gentoo's versions for
// nothing, so such a line is left as written for StaleGuard to report. So are
// lines for a package or SLOT the overlay no longer carries, lines not of the
// guard's form, and every line of a block without its END line: which lines
// belong to such a block is a guess, and the edit does not guess.
func MoveGuardBounds(overlay string, data []byte, scope GuardScope) ([]byte, []GuardMove, error) {
	lines := strings.SplitAfter(string(data), "\n")
	begin, end := -1, -1
	for i, line := range lines {
		t := strings.TrimSpace(line)
		if begin < 0 && t == GuardBegin {
			begin = i
		} else if begin >= 0 && t == GuardEnd {
			end = i
			break
		}
	}
	if begin < 0 || end < 0 {
		return data, nil, nil
	}
	var moves []GuardMove
	for i := begin + 1; i < end; i++ {
		t := strings.TrimSpace(lines[i])
		m := guardAtomRe.FindStringSubmatch(t)
		if m == nil || m[4] != "::gentoo" || !ebuild.IsValidVersion(m[2]) || !scope.covers(m[1], m[3]) {
			continue
		}
		pkg, bound, slot := m[1], m[2], m[3]
		top, ok, err := bestMirror(overlay, pkg, slot)
		if err != nil {
			return nil, nil, err
		}
		if !ok || ebuild.CompareVersions(bound, top) >= 0 {
			continue
		}
		mv := GuardMove{Line: i + 1, Package: pkg, Slot: slot, From: bound, To: top}
		lines[i] = strings.Replace(lines[i], t, mv.New(), 1)
		moves = append(moves, mv)
	}
	if len(moves) == 0 {
		return data, nil, nil
	}
	return []byte(strings.Join(lines, "")), moves, nil
}

// bestMirror is our best version of pkg in SLOT slot when it lists
// python3_15; ok is false when the overlay carries nothing in that SLOT or its
// best version is not a mirror.
func bestMirror(overlay, pkg, slot string) (string, bool, error) {
	category, pn, _ := strings.Cut(pkg, "/")
	vs, err := readVersions(overlay, category, pn)
	if err != nil {
		return "", false, fmt.Errorf("reading the overlay's %s to move its mirror guard: %w", pkg, err)
	}
	var inSlot []version
	for _, v := range vs {
		if v.slotOK && v.slot == slot {
			inSlot = append(inSlot, v)
		}
	}
	if len(inSlot) == 0 {
		return "", false, nil
	}
	top := best(inSlot)
	if !ListsTarget(top.body, Target) {
		return "", false, nil
	}
	return top.pvr, true, nil
}

// MoveGuardFile applies MoveGuardBounds to overlay's profiles/package.mask
// and writes the result through fileutil.WriteFileAtomic when a line moved.
// A caller that holds a loaded cooldown.Block of the same file must write
// through the block instead (cooldown.Block.SaveWith): the block's next save
// refuses a file whose bytes changed since it was loaded. The caller owns the
// lock that keeps two writers apart. An overlay without the file moves
// nothing.
func MoveGuardFile(overlay string, scope GuardScope) ([]GuardMove, error) {
	path := filepath.Join(overlay, "profiles", "package.mask")
	data, err := os.ReadFile(path) //nolint:gosec // G304: a fixed name under the configured overlay
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	out, moves, err := MoveGuardBounds(overlay, data, scope)
	if err != nil || len(moves) == 0 || bytes.Equal(out, data) {
		return nil, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("reading the mode of %s: %w", path, err)
	}
	if err := fileutil.WriteFileAtomic(path, out, info.Mode().Perm()); err != nil {
		return nil, fmt.Errorf("moving the mirror guard in %s: %w", path, err)
	}
	return moves, nil
}
