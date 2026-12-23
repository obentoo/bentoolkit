package fileutil

import (
	"io/fs"
	"os"
	"path/filepath"
)

// RemoveUnder deletes every entry below dir that match selects, a directory with
// all it holds. A link is matched as itself and never followed, and nothing
// outside dir can be deleted, whatever the tree does meanwhile.
//
// An error means that part of the tree was not searched.
func RemoveUnder(dir string, match func(path string, d fs.DirEntry) bool) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	// Not fs.WalkDir over root.FS(): that refuses a directory whose name is not
	// UTF-8, which old source archives do have.
	return filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == dir || !match(path, d) {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if err := root.RemoveAll(rel); err != nil {
			return err
		}
		if d.IsDir() {
			return fs.SkipDir
		}
		return nil
	})
}
