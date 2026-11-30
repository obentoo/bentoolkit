package mirror

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// guardMoveOverlay carries: vim with a mirror at 9.2.1421 in SLOT 0 and one at
// 2.0 in SLOT 1; gdb whose best ebuild no longer lists python3_15; layers,
// whose 1.4.369_p20261126 is the mirror the guard trails.
func guardMoveOverlay(t *testing.T) string {
	t.Helper()
	overlay := t.TempDir()
	slot1 := strings.Replace(oursGdb, `SLOT="0"`, `SLOT="1"`, 1)
	tree(t, overlay, "app-editors/vim", map[string]string{"9.2.1373": oursGdb, "9.2.1421": oursGdb, "2.0": slot1})
	tree(t, overlay, "dev-debug/gdb", map[string]string{"18.1-r2": oursGdb, "18.1-r3": gentooGdb("x")})
	tree(t, overlay, "media-libs/vulkan-layers", map[string]string{"1.4.369_p20261123": oursGdb, "1.4.369_p20261126": oursGdb})
	return overlay
}

const guardMoveCooldown = "# BEGIN bentoo-cooldown format=1 days=7\n" +
	"# Managed by `bentoo overlay autoupdate`. Edit with `bentoo overlay cooldown`, never by hand.\n" +
	"# cooldown since=2026-11-29T07:10:00Z origin=autoupdate line=media-libs/vulkan-layers\n" +
	"=media-libs/vulkan-layers-1.4.369_p20261126\n" +
	"# END bentoo-cooldown\n"

func guardMoveMask() string {
	return "# hand mask\n>app-editors/vim-9.2.1373:0::gentoo\n\n" + GuardBegin + "\n# why: python3_15\n" +
		">app-editors/vim-9.2.1373:0::gentoo\n" + // line 6: below our 9.2.1421
		"  >app-editors/vim-1.0:1::gentoo\n" + // line 7: SLOT 1, below our 2.0, indented
		">dev-debug/gdb-18.1-r2:0::gentoo\n" + // line 8: our best no longer lists python3_15
		">media-libs/vulkan-layers-1.4.369_p20261126:0::gentoo\n" + // line 9: already at our version
		">dev-python/gone-1.0:0::gentoo\n" + // line 10: not in the overlay
		">app-editors/vim-9.2.1373:0\n" + // line 11: not ::gentoo-qualified
		GuardEnd + "\n" + guardMoveCooldown
}

func TestMoveGuardBounds(t *testing.T) {
	overlay := guardMoveOverlay(t)
	in := guardMoveMask()
	out, moves, err := MoveGuardBounds(overlay, []byte(in), GuardScope{})
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(in, "\n>app-editors/vim-9.2.1373:0::gentoo\n  >app-editors/vim-1.0:1::gentoo",
		"\n>app-editors/vim-9.2.1421:0::gentoo\n  >app-editors/vim-2.0:1::gentoo", 1)
	if string(out) != want {
		t.Errorf("MoveGuardBounds changed more or less than the two vim lines:\n--- got ---\n%s\n--- want ---\n%s", out, want)
	}
	if !strings.HasPrefix(string(out), "# hand mask\n>app-editors/vim-9.2.1373:0::gentoo\n") {
		t.Errorf("a hand mask outside the guard block was moved:\n%s", out)
	}
	if !strings.HasSuffix(string(out), guardMoveCooldown) {
		t.Errorf("the cooldown block changed:\n%s", out)
	}
	if len(moves) != 2 || moves[0] != (GuardMove{Line: 6, Package: "app-editors/vim", Slot: "0", From: "9.2.1373", To: "9.2.1421"}) ||
		moves[1] != (GuardMove{Line: 7, Package: "app-editors/vim", Slot: "1", From: "1.0", To: "2.0"}) {
		t.Errorf("moves = %+v", moves)
	}
	if s := moves[0].String(); s != "profiles/package.mask:6: mirror-guard: >app-editors/vim-9.2.1373:0::gentoo -> >app-editors/vim-9.2.1421:0::gentoo" {
		t.Errorf("String() = %q", s)
	}

	// Narrowed to one SLOT, the other SLOT of the same package is left alone.
	out, moves, err = MoveGuardBounds(overlay, []byte(in), GuardScope{Package: "app-editors/vim", Slot: "1"})
	if err != nil || len(moves) != 1 || moves[0].Slot != "1" || !strings.Contains(string(out), "\n>app-editors/vim-9.2.1373:0::gentoo\n  >app-editors/vim-2.0:1::gentoo") {
		t.Errorf("vim:1 scope: moves %+v, err %v:\n%s", moves, err, out)
	}
	// Another package's scope moves nothing, and returns the input as is.
	if out, moves, err := MoveGuardBounds(overlay, []byte(in), GuardScope{Package: "media-libs/vulkan-layers"}); err != nil || moves != nil || string(out) != in {
		t.Errorf("vulkan-layers scope (already at our version): moves %+v, err %v", moves, err)
	}
}

// TestMoveGuardBounds_LeavesWhatItCannotDecide: a mirror that no longer
// lists python3_15 keeps its line, and StaleGuard still reports it; an
// unclosed block is not edited at all.
func TestMoveGuardBounds_LeavesWhatItCannotDecide(t *testing.T) {
	overlay := guardMoveOverlay(t)
	in := GuardBegin + "\n>dev-debug/gdb-18.1-r1:0::gentoo\n" + GuardEnd + "\n"
	out, moves, err := MoveGuardBounds(overlay, []byte(in), GuardScope{})
	if err != nil || moves != nil || string(out) != in {
		t.Errorf("gdb (best ebuild without python3_15): moves %+v, err %v:\n%s", moves, err, out)
	}
	writeFile(t, filepath.Join(overlay, "profiles", "package.mask"), in)
	issues, err := StaleGuard(overlay)
	if err != nil || len(issues) != 1 || !strings.Contains(issues[0].Reason, "no longer lists python3_15") {
		t.Errorf("StaleGuard = %+v, %v; want the gdb line reported", issues, err)
	}

	unclosed := GuardBegin + "\n>app-editors/vim-9.2.1373:0::gentoo\n"
	if out, moves, err := MoveGuardBounds(overlay, []byte(unclosed), GuardScope{}); err != nil || moves != nil || string(out) != unclosed {
		t.Errorf("unclosed block: moves %+v, err %v:\n%s", moves, err, out)
	}
}

func TestMoveGuardFile(t *testing.T) {
	overlay := guardMoveOverlay(t)
	if moves, err := MoveGuardFile(overlay, GuardScope{}); err != nil || moves != nil {
		t.Errorf("no package.mask: %+v, %v", moves, err)
	}
	path := filepath.Join(overlay, "profiles", "package.mask")
	writeFile(t, path, guardMoveMask())
	moves, err := MoveGuardFile(overlay, GuardScope{Package: "app-editors/vim", Slot: "0"})
	if err != nil || len(moves) != 1 {
		t.Fatalf("MoveGuardFile = %+v, %v", moves, err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(got), GuardBegin+"\n# why: python3_15\n>app-editors/vim-9.2.1421:0::gentoo\n  >app-editors/vim-1.0:1::gentoo\n") {
		t.Errorf("package.mask after the move:\n%s", got)
	}
	issues, err := StaleGuardFor(overlay, "app-editors/vim", "0")
	if err != nil || len(issues) != 1 || issues[0].Line != 11 {
		t.Errorf("after the move, vim:0 still reports %+v, %v; want only the unqualified line 11", issues, err)
	}
	if moves, err := MoveGuardFile(overlay, GuardScope{Package: "app-editors/vim", Slot: "0"}); err != nil || moves != nil {
		t.Errorf("a second move of the same line: %+v, %v", moves, err)
	}
}
