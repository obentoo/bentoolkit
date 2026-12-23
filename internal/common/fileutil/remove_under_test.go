package fileutil

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveUnder(t *testing.T) {
	outside := t.TempDir()
	dir := t.TempDir()
	latin1 := "caf\xe9" // a directory name that is not UTF-8
	for _, path := range []string{
		filepath.Join(outside, "drop"),
		filepath.Join(dir, "keep", "drop"),
		filepath.Join(dir, latin1, "drop"),
		filepath.Join(dir, "drop", "below", "keep"),
		filepath.Join(dir, "keep", "kept"),
	} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}

	if err := RemoveUnder(dir, func(_ string, d fs.DirEntry) bool { return d.Name() == "drop" }); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]bool{
		filepath.Join(outside, "drop"):     true, // reached only through the link
		filepath.Join(dir, "link"):         true,
		filepath.Join(dir, "keep", "kept"): true,
		filepath.Join(dir, "keep", "drop"): false,
		filepath.Join(dir, latin1, "drop"): false,
		filepath.Join(dir, "drop"):         false,
	} {
		if _, err := os.Lstat(path); (err == nil) != want {
			t.Errorf("%q exists = %v, want %v (%v)", path, err == nil, want, err)
		}
	}

	if err := RemoveUnder(filepath.Join(dir, "absent"), func(string, fs.DirEntry) bool { return false }); err == nil {
		t.Error("a tree that cannot be read reported no error")
	}
}
