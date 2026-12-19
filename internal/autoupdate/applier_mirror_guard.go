package autoupdate

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// followMirrorGuard moves the mirror guard with a published version: every
// guard line of the package's published SLOT whose bound is below our best
// version there is rewritten to that version (mirror.MoveGuardBounds), and
// whatever the package's guard lines still have wrong afterwards is recorded
// on the result for a person (mirror.StaleGuard).
//
// Without it a bump of a mirror left the guard at the old version, so the
// guard unmasked ::gentoo's versions between the two and the overlay's
// pre-commit --lint failed on the next commit.
//
// When our best version in the SLOT no longer lists python3_15 the line is
// NOT moved and NOT dropped: StaleGuard reports it, because whether the
// mirror is retired or python3_15 is restored is the maintainer's call.
//
// The edit shares the cooldown block's write, under the same lock, since the
// block refuses to save over a package.mask that changed since it was loaded.
// Like the rest of completeApply it is warn-only: a guard it cannot move is
// logged and reported, and the apply stays a success.
func (a *Applier) followMirrorGuard(pkg, newVersion string, result *ApplyResult) {
	atom, _ := ebuilds.SplitPkgSlot(pkg)
	category, pn, ok := ebuilds.SplitPkgAtom(atom)
	if !ok {
		return
	}
	atom = category + "/" + pn
	slot, ok := mirror.SlotOf(a.overlayPath, category, pn, newVersion)
	if !ok {
		a.logger().Warn("mirror guard: the SLOT of the published version could not be read, so the guard was not moved",
			"package", pkg, "version", newVersion)
	} else {
		moves, err := a.moveMirrorGuard(mirror.GuardScope{Package: atom, Slot: slot})
		if err != nil {
			a.logger().Warn("mirror guard: the guard line could not be moved with the published version",
				"package", pkg, "version", newVersion, "slot", slot, "err", err)
		}
		for _, m := range moves {
			a.logger().Info("mirror guard: bound moved to our version", "package", m.Package, "slot", m.Slot,
				"line", m.Line, "from", m.From, "to", m.To)
		}
		result.MirrorGuardMoved = moves
	}

	issues, err := mirror.StaleGuard(a.overlayPath)
	if err != nil {
		a.logger().Warn("mirror guard: profiles/package.mask could not be read", "package", pkg, "err", err)
		return
	}
	for _, g := range issues {
		if g.Package != atom {
			continue
		}
		// A sibling SLOT's bound below our mirror there is that SLOT's own
		// publish to move, often later in the same --apply all: the :4.1 apply
		// of net-libs/webkit-gtk warned on 2026-12-14 about the :6 line the
		// next apply moved. Lines nobody else fixes are still reported.
		if ok && g.Slot != slot && g.BelowMirror {
			continue
		}
		a.logger().Warn("mirror guard: a guard line of the package is still stale", "package", pkg,
			"line", g.Line, "entry", g.Text, "reason", g.Reason)
		result.MirrorGuard = append(result.MirrorGuard, g)
	}
}

// moveMirrorGuard rewrites the guard lines in scope and returns the moves it
// wrote. It reads the file first and writes nothing when no line moves, so an
// apply of a package without a guard line never rewrites package.mask.
func (a *Applier) moveMirrorGuard(scope mirror.GuardScope) ([]mirror.GuardMove, error) {
	a.cooldown.mu.Lock()
	defer a.cooldown.mu.Unlock()

	path := filepath.Join(a.overlayPath, cooldown.MaskRel)
	data, err := os.ReadFile(path) //nolint:gosec // G304: the overlay's own profiles/package.mask
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if _, planned, err := mirror.MoveGuardBounds(a.overlayPath, data, scope); err != nil || len(planned) == 0 {
		return nil, err
	}

	block, err := a.cooldownLocked()
	if err != nil {
		return nil, fmt.Errorf("the cooldown block shares the file and cannot be read: %w", err)
	}
	if block == nil {
		return mirror.MoveGuardFile(a.overlayPath, scope)
	}
	var moves []mirror.GuardMove
	var editErr error
	saveErr := block.SaveWith(a.overlayPath, func(b []byte) ([]byte, error) {
		var out []byte
		out, moves, editErr = mirror.MoveGuardBounds(a.overlayPath, b, scope)
		return out, editErr
	})
	if saveErr != nil {
		if editErr == nil {
			// The same rule as every other failed save of the run's block: the
			// block in memory may now disagree with the disk.
			a.cooldown.err = fmt.Errorf("an earlier cooldown save failed: %w", saveErr)
		}
		return nil, fmt.Errorf("saving the guard move with the cooldown block: %w", saveErr)
	}
	return moves, nil
}
