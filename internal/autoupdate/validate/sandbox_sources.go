package validate

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/fileutil"
)

// close deletes the build directory unless handOver gave it away.
func (s *buildSandbox) close() {
	if !s.handedOver {
		s.remove()
	}
}

// handOver gives the sources of the failed build of category/pf to keep, which
// owns the build tree from then on. It does nothing when nobody wants them, when
// the build unpacked nothing, and when the tree cannot be made safe to read.
//
// The build ran code the bump brought in, so the tree is hostile input. Inside
// the sandbox a link to a user's key points at an empty tmpfs; read from outside
// it points at the key. The build's processes ended with its PID namespace, so
// nothing can put back a link this removes.
func (s *buildSandbox) handOver(keep func(dir string, discard func()), category, pf string) {
	if keep == nil {
		return
	}
	root, err := filepath.EvalSymlinks(s.tmpdir)
	if err != nil {
		return
	}
	// Compared resolved: the build could have replaced any directory of this
	// path, too, with a link to one of the user's.
	dir := filepath.Join(root, "portage", category, pf, "work")
	if real, err := filepath.EvalSymlinks(dir); err != nil || real != dir {
		return
	}
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return
	}
	s.makeWritable()
	if err := removeWaysOut(dir); err != nil {
		return
	}
	s.handedOver = true
	keep(dir, s.remove)
}

// removeWaysOut deletes every entry under root, a resolved path, that a reader
// could leave it through or block on: a link that resolves outside root or
// nowhere, and anything that is not a file, a directory or a link.
func removeWaysOut(root string) error {
	return fileutil.RemoveUnder(root, func(path string, d fs.DirEntry) bool {
		if d.Type() != fs.ModeSymlink {
			return !d.IsDir() && !d.Type().IsRegular()
		}
		target, err := filepath.EvalSymlinks(path)
		return err != nil || target != root && !strings.HasPrefix(target, root+string(filepath.Separator))
	})
}
