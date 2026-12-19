package autoupdate

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// overlayFiles maps every file under root to its content.
func overlayFiles(t *testing.T, root string) map[string]string {
	t.Helper()
	paths, err := filesUnder(root)
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, path := range paths {
		body, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		files[strings.TrimPrefix(path, root)] = string(body)
	}
	return files
}

func assertSameFiles(t *testing.T, got, want map[string]string) {
	t.Helper()
	for path, body := range want {
		if got[path] != body {
			t.Errorf("%s = %q, want %q", path, got[path], body)
		}
	}
	for path := range got {
		if _, ok := want[path]; !ok {
			t.Errorf("%s was left behind", path)
		}
	}
}

// TestReviveUndoesAFailedBump reproduces app-containers/runc of 2026-12-19: the
// bump failed after the seed, and the overlay kept ::gentoo's ebuild and an
// enabled record.
func TestReviveUndoesAFailedBump(t *testing.T) {
	boom := errors.New("aux var not found")
	revive := func(t *testing.T, rig *s060ReviveRig, stub ReviveApplier) ReviveOutcome {
		t.Helper()
		rv, err := NewReviver(rig.overlayDir, stub, rig.gentoo, rig.newChecker)
		if err != nil {
			t.Fatal(err)
		}
		return rv.Revive(t.Context(), s060RevivePkg)
	}

	t.Run("absent package", func(t *testing.T) {
		rig := newS060ReviveRig(t, []string{"1.0.0"}, "2.0.0")
		// A maintainer's own reason must come back, not "auto".
		reg := filepath.Join(rig.overlayDir, ".autoupdate", "packages.toml")
		body, err := os.ReadFile(reg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(reg, append(body, "disabled_by = \"maintainer: too old\"\n"...), 0o644); err != nil {
			t.Fatal(err)
		}
		before := overlayFiles(t, rig.overlayDir)

		got := revive(t, rig, &failingApplier{real: rig.applier, err: boom})

		assertOutcome(t, got, s060RevivePkg, ReviveFailed, boom.Error())
		assertSameFiles(t, overlayFiles(t, rig.overlayDir), before)
		if _, err := os.Stat(filepath.Join(rig.overlayDir, "app-misc")); !os.IsNotExist(err) {
			t.Errorf("the category directory the seed created is still there (%v)", err)
		}
	})
	t.Run("directory that held files", func(t *testing.T) {
		rig := newS060ReviveRig(t, []string{"1.0.0"}, "2.0.0")
		createTestEbuildFile(t, rig.overlayDir, s060RevivePkg, "0.9.0")
		own := filepath.Join(rig.overlayDir, s060RevivePkg, "orphan-1.0.0.ebuild")
		if err := os.WriteFile(own, []byte("# our own 1.0.0\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		before := overlayFiles(t, rig.overlayDir)

		revive(t, rig, &failingApplier{real: rig.applier, err: boom})

		assertSameFiles(t, overlayFiles(t, rig.overlayDir), before)
	})
	t.Run("seed that stopped half way", func(t *testing.T) {
		rig := newS060ReviveRig(t, []string{"1.0.0"}, "2.0.0")
		rig.gentoo.versions = []string{"1.5.0"}
		before := overlayFiles(t, rig.overlayDir)

		got := revive(t, rig, rig.applier)

		if got.Status != ReviveFailed {
			t.Fatalf("outcome = %+v, want failed", got)
		}
		assertSameFiles(t, overlayFiles(t, rig.overlayDir), before)
	})
}

// A bump that reached the overlay before a later step failed is not deleted.
func TestReviveUndoKeepsAPublishedBump(t *testing.T) {
	overlay := t.TempDir()
	undo, err := newReviveUndo(overlay, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	createTestEbuildFile(t, overlay, "a/b", "1.0")
	if err := undo.markSeeded(); err != nil {
		t.Fatal(err)
	}
	createTestEbuildFile(t, overlay, "a/b", "1.1")
	before := overlayFiles(t, overlay)
	if err := undo.run(); err != nil {
		t.Fatal(err)
	}
	assertSameFiles(t, overlayFiles(t, overlay), before)
}

// packages.toml written by someone else since the re-enable is left alone, and
// the undo says so.
func TestReviveUndoKeepsAForeignRegistryWrite(t *testing.T) {
	overlay := t.TempDir()
	reg := filepath.Join(overlay, ".autoupdate", "packages.toml")
	writeRequiredUseFile(t, reg, "before")
	undo, err := newReviveUndo(overlay, "a", "b")
	if err != nil {
		t.Fatal(err)
	}
	if err := undo.reenable(func() error { return os.WriteFile(reg, []byte("after"), 0o644) }); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(reg, []byte("foreign"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := undo.run(); err == nil || !strings.Contains(err.Error(), "stays enabled") {
		t.Errorf("run = %v, want it to say the record stays enabled", err)
	}
	if body, _ := os.ReadFile(reg); string(body) != "foreign" {
		t.Errorf("packages.toml = %q, want the foreign write kept", body)
	}
}

// The base a revive bumped from has no digest in the published Manifest, so a
// published bump leaves only itself; an ebuild the overlay had before stays.
func TestReviveDropsTheSeededBase(t *testing.T) {
	for _, had := range []bool{false, true} {
		rig := newS060ReviveRig(t, []string{"1.0.0"}, "2.0.0")
		if had {
			createTestEbuildFile(t, rig.overlayDir, s060RevivePkg, "1.0.0")
		}
		cache := filepath.Join(rig.overlayDir, "metadata", "md5-cache", s060RevivePkg+"-1.0.0")
		writeRequiredUseFile(t, cache, "SLOT=0\n")

		got := rig.reviver(t).Revive(t.Context(), s060RevivePkg)

		assertOutcome(t, got, s060RevivePkg, ReviveRevived, "1.0.0 → 2.0.0")
		if _, err := os.Stat(rig.applier.EbuildPath(s060RevivePkg, "2.0.0")); err != nil {
			t.Errorf("the bump is gone: %v", err)
		}
		for _, path := range []string{rig.applier.EbuildPath(s060RevivePkg, "1.0.0"), cache} {
			if _, err := os.Stat(path); (err == nil) != had {
				t.Errorf("had base = %v: %s present = %v", had, path, err == nil)
			}
		}
	}
}
