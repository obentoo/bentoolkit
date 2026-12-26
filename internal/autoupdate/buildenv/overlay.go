package buildenv

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// An environment knows the overlay only as it was when its image was made, so a
// candidate that needs something published since then could never be proved
// there (media-libs/vulkan-layers on 2026-12-25, ten days after the ISO's trees
// were pinned). When the image's own trees do not resolve, this host's overlay
// takes the place of the image's copy.

// Overlay is a repository of this host: the name Portage knows it by and the
// directory holding it.
type Overlay struct{ Name, Root string }

// overlayDir is where this host's overlay goes in the environment, with its own
// absolute path below it. Not at that path: an overlay kept where the image has
// its copy (/var/db/repos/bentoo) would be merged into it, for the candidates
// that follow too.
const overlayDir = "/var/tmp/bentoolkit-overlay"

// overlayConf registers this host's overlay under the name the image's copy
// has. Portage merges the sections of one name in file order, so this location
// is the one that counts.
const overlayConf = "/etc/portage/repos.conf/zz-bentoolkit-overlay.conf"

// preferBinaries has emerge take an older binary package that satisfies a
// dependency over a newer ebuild. The image's binary packages were built from
// its own trees, so with a newer overlay every updated package would otherwise
// be compiled first.
const preferBinaries = "--useoldpkg-atoms=*/*"

// unmaskDir is package.unmask in its directory form.
const unmaskDir = "/etc/portage/package.unmask"

// useOverlayLocked puts this host's overlay in the place of the environment's
// copy until the next Prepare.
func (s *Session) useOverlayLocked(ctx context.Context, overlay Overlay) error {
	root, err := filepath.Abs(overlay.Root)
	if err != nil {
		return fmt.Errorf("%w: resolving the path of this host's overlay: %w", ErrEnvironment, err)
	}
	entries, err := repositoryEntries(root)
	if err != nil {
		return fmt.Errorf("%w: reading this host's overlay: %w", ErrEnvironment, err)
	}
	empty := []string{"sh", "-c", `rm -rf -- "$1" && mkdir -p -- "$1"`, "sh", overlayDir}
	if out, err := s.runLocked(ctx, empty, nil); err != nil {
		return fmt.Errorf("%w: emptying %s: %w%s", ErrEnvironment, overlayDir, err, tail(out))
	}
	if err := s.shipLocked(ctx, overlayDir, entries); err != nil {
		return err
	}
	section := "[" + overlay.Name + "]\nlocation = " + overlayDir + root + "\n"
	if err := s.writeLocked(ctx, overlayConf, section); err != nil {
		return fmt.Errorf("%w: registering this host's %s: %w", ErrEnvironment, overlay.Name, err)
	}
	s.overlay = overlay.Name
	return nil
}

// repositoryEntries lists what the repository at root is made of: every
// top-level entry but the hidden ones. No category starts with a dot (PMS
// 3.1.1), and what does (.git, .autoupdate) is the maintainer's and can be
// larger than the repository itself.
func repositoryEntries(root string) ([]string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".") {
			paths = append(paths, filepath.Join(root, entry.Name()))
		}
	}
	return paths, nil
}

// unmaskLocked has Portage accept atoms, whatever masks them, until the next
// Prepare.
func (s *Session) unmaskLocked(ctx context.Context, atoms []string) error {
	if len(atoms) == 0 {
		return nil
	}
	if err := s.openDirLocked(ctx, unmaskDir); err != nil {
		return err
	}
	if err := s.writeLocked(ctx, unmaskDir+"/bentoolkit", strings.Join(atoms, "\n")+"\n"); err != nil {
		return fmt.Errorf("%w: unmasking %s: %w", ErrEnvironment, strings.Join(atoms, ", "), err)
	}
	return nil
}

// openDirLocked makes the Portage configuration file dir a directory, so an
// entry can be put beside what the image declares there. What the image keeps
// in a plain file stays, as dir/image.
func (s *Session) openDirLocked(ctx context.Context, dir string) error {
	script := `if [ -f "$1" ]; then mv "$1" "$1.image" && mkdir "$1" && mv "$1.image" "$1/image"; fi`
	if out, err := s.runLocked(ctx, []string{"sh", "-c", script, "sh", dir}, nil); err != nil {
		return fmt.Errorf("%w: opening %s: %w%s", ErrEnvironment, dir, err, tail(out))
	}
	return nil
}
