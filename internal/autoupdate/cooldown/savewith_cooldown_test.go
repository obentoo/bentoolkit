package cooldown_test

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeSaveWithMask(t *testing.T, body string) (root, path string) {
	t.Helper()
	root = t.TempDir()
	path = filepath.Join(root, "profiles", "package.mask")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return root, path
}

// TestSaveWith_EditBesideTheBlockLandsInTheSameWrite: an edit outside the
// block is written with it, and the block still saves afterwards — a separate
// write would have made every later Save refuse with ErrChangedSinceLoad.
func TestSaveWith_EditBesideTheBlockLandsInTheSameWrite(t *testing.T) {
	root, path := writeSaveWithMask(t, ">a/b-1:0::gentoo\n"+saveEmptyBlock)
	b := loadOrFatal(t, root)
	edit := func(data []byte) ([]byte, error) {
		return bytes.Replace(data, []byte(">a/b-1:0::gentoo"), []byte(">a/b-2:0::gentoo"), 1), nil
	}
	if err := b.SaveWith(root, edit); err != nil {
		t.Fatalf("SaveWith: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil || string(got) != ">a/b-2:0::gentoo\n"+saveEmptyBlock {
		t.Errorf("package.mask = %q, %v", got, err)
	}
	if err := b.Save(root); err != nil {
		t.Errorf("a Save after SaveWith refused the file SaveWith wrote: %v", err)
	}
}

// TestSaveWith_RefusesAnEditOfTheBlock: an edit that changes the block, or
// fails, writes nothing.
func TestSaveWith_RefusesAnEditOfTheBlock(t *testing.T) {
	const before = ">a/b-1:0::gentoo\n" + saveEmptyBlock
	root, path := writeSaveWithMask(t, before)
	b := loadOrFatal(t, root)
	for name, edit := range map[string]func([]byte) ([]byte, error){
		"changes the block": func(data []byte) ([]byte, error) {
			return []byte(strings.Replace(string(data), "days=7", "days=8", 1)), nil
		},
		"breaks the block": func(data []byte) ([]byte, error) {
			return []byte(strings.Replace(string(data), "# END bentoo-cooldown\n", "", 1)), nil
		},
		"fails": func([]byte) ([]byte, error) { return nil, errors.New("boom") },
	} {
		if err := b.SaveWith(root, edit); err == nil {
			t.Errorf("%s: SaveWith wrote", name)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != before {
			t.Errorf("%s: package.mask = %q, %v; want it untouched", name, got, err)
		}
	}
}
