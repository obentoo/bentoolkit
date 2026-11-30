package main

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/output"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// staleGuardFailure is the verdict of a lint that leaves stale mirror guard
// lines, whatever packages.toml says.
func staleGuardFailure(n int) error {
	return failWith(1, fmt.Errorf("profiles/package.mask: %d stale mirror guard line(s)", n))
}

// fixMirrorGuard is the mirror guard half of `--lint --fix`. guard is what the
// lint reported, already printed. It moves every bound below our mirror up to
// our version (mirror.MoveGuardBounds, the edit an apply makes when it
// publishes), behind the same write gate as the registry repair, and returns
// the guard's issues as they stand AFTER the run: re-read from the file when
// it wrote, else guard unchanged.
//
// It repairs only that kind. A line for a package or SLOT the overlay no
// longer carries, one whose best ebuild no longer lists python3_15, and one
// not of the guard's form need a person to decide whether the mirror goes or
// stays, so they are left and keep the run failing.
func (ar *autoupdateRun) fixMirrorGuard(overlayPath string, guard []mirror.GuardIssue) []mirror.GuardIssue {
	if len(guard) == 0 {
		return nil
	}
	path := filepath.Join(overlayPath, "profiles", "package.mask")
	data, err := os.ReadFile(path) //nolint:gosec // G304: a fixed name under the configured overlay
	if err != nil {
		ar.log().Error("mirror guard: profiles/package.mask could not be read", "err", err)
		return guard
	}
	_, planned, err := mirror.MoveGuardBounds(overlayPath, data, mirror.GuardScope{})
	if err != nil {
		ar.log().Error("mirror guard: the bounds to move could not be computed", "err", err)
		return guard
	}
	if len(planned) == 0 {
		output.Warning.Printf("  "+i18n.TCount("Nothing to move in the mirror guard: the %d line(s) above need a human — --fix does not guess at them.", len(guard))+"\n", len(guard))
		return guard
	}

	fmt.Println()
	output.Header.Println(i18n.T("Mirror Guard Repair"))
	fmt.Println()
	for _, m := range planned {
		fmt.Printf("  profiles/package.mask:%d\n  - %s\n  + %s\n", m.Line, m.Old(), m.New())
	}
	fmt.Println()
	if !ar.confirmGuardRepair(len(planned)) {
		output.Warning.Println("  " + i18n.T("profiles/package.mask is unchanged."))
		return guard
	}

	moves, err := mirror.MoveGuardFile(overlayPath, mirror.GuardScope{})
	if err != nil {
		ar.log().Error("mirror guard: the bounds could not be moved", "err", err)
		output.Error.Fprintf(os.Stderr, "  "+i18n.T("The mirror guard was NOT moved: %v")+"\n", err)
		return guard
	}
	for _, m := range moves {
		ar.log().Info("mirror guard: bound moved to our version", "package", m.Package, "slot", m.Slot,
			"line", m.Line, "from", m.From, "to", m.To)
	}
	output.Success.Printf("  "+i18n.TCount("Moved %d mirror guard line(s) in profiles/package.mask.", len(moves))+"\n", len(moves))

	// Re-read rather than subtract: only the file can say what is left.
	remaining, err := mirror.StaleGuard(overlayPath)
	if err != nil {
		ar.log().Error("mirror guard: profiles/package.mask could not be re-read after the repair", "err", err)
		return guard
	}
	if len(remaining) > 0 {
		output.Warning.Printf("  "+i18n.TCount("%d mirror guard line(s) still need a human — --fix does not guess at them:", len(remaining))+"\n", len(remaining))
		for _, g := range remaining {
			output.Warning.Println("    " + g.String())
		}
	}
	return remaining
}

// confirmGuardRepair is confirmLintRepair's gate for the guard: --yes writes
// unattended, an interactive terminal is asked, anything else writes nothing.
// The overlay is committed and pushed from this checkout, so an unattended
// edit of package.mask is as published as one of packages.toml.
func (ar *autoupdateRun) confirmGuardRepair(n int) bool {
	if ar.opts.yes {
		output.Warning.Printf("  "+i18n.TCount("--yes given: moving %d mirror guard line(s) without a prompt.", n)+"\n", n)
		return true
	}
	if !ar.deps.registryPromptIsInteractive() {
		output.Warning.Println("  " + i18n.T("Not an interactive terminal and --yes was not given: nothing written."))
		output.Info.Printf("  "+i18n.TCount("Re-run with --yes to move these %d mirror guard line(s) unattended.", n)+"\n", n)
		return false
	}
	return ar.deps.confirmRegistryWrite(fmt.Sprintf(
		i18n.TCount("Move %d mirror guard line(s) in profiles/package.mask? (the lines above are the whole change)", n), n))
}
