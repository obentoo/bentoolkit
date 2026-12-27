package buildenv

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// maxSourceBytes is the largest source tree Sources copies out. A browser
// unpacks to more, and copying it would cost more than the repair it helps.
const maxSourceBytes int64 = 4 << 30

// sourcesTimeout bounds the copy: the repair can go on without the sources.
const sourcesTimeout = 10 * time.Minute

// inWorkDir enters the ${WORKDIR} of the build "$1" (category/PF) inside the
// environment, where Portage puts it, and runs what follows.
const inWorkDir = `tmp=$(portageq envvar PORTAGE_TMPDIR 2>/dev/null); cd "${tmp:-/var/tmp}/portage/$1/work" || exit 1; `

// Sources copies the ${WORKDIR} the last build of build ("category/PF") left in
// the environment into the existing directory into, on this host.
//
// The build ran code the bump brought in, so the tree is hostile input: only
// directories and regular files are written, with modes of this host's own, and
// none outside into. Links are left out: read here, one could name a file of the
// user's. An error may leave part of the tree behind.
func (s *Session) Sources(ctx context.Context, build, into string) error {
	return s.sources(ctx, build, into, maxSourceBytes)
}

func (s *Session) sources(ctx context.Context, build, into string, limit int64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return fmt.Errorf("the %s environment is not running", s.t.Name())
	}
	ctx, cancel := context.WithTimeout(ctx, sourcesTimeout)
	defer cancel()

	// Asked first, so a tree that is too large costs no transfer.
	out, err := s.runLocked(ctx, []string{"sh", "-c", inWorkDir + "du -sk . | cut -f1", "sh", build}, nil)
	if err != nil {
		return fmt.Errorf("measuring the sources of %s: %w%s", build, err, tail(out))
	}
	kib, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return fmt.Errorf("measuring the sources of %s: %w", build, err)
	}
	if kib > limit>>10 {
		return fmt.Errorf("the sources of %s take %d MiB, more than the %d MiB copied for a repair", build, kib>>10, limit>>20)
	}

	cmd := s.t.Command(ctx, []string{"sh", "-c", inWorkDir + "exec tar -cf - .", "sh", build}, nil, "/")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("copying the sources of %s: %w", build, err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("copying the sources of %s: %w", build, err)
	}
	extractErr := extractSources(stdout, into, limit)
	if extractErr != nil {
		// tar is still writing to a pipe nobody reads any more.
		cancel()
	}
	waitErr := cmd.Wait()
	if extractErr != nil {
		return fmt.Errorf("copying the sources of %s: %w", build, extractErr)
	}
	if waitErr != nil {
		return fmt.Errorf("copying the sources of %s: %w%s", build, waitErr, tail(stderr.Bytes()))
	}
	return nil
}

// extractSources writes the directories and regular files of the tar archive r
// below into, up to limit bytes, and reads r to its end.
func extractSources(r io.Reader, into string, limit int64) error {
	root, err := os.OpenRoot(into)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()

	tr := tar.NewReader(r)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			// The padding after the end marker: a writer whose reader left
			// early dies on the closed pipe.
			_, err := io.Copy(io.Discard, r)
			return err
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(hdr.Name)
		if !filepath.IsLocal(name) {
			return fmt.Errorf("the archive names %q, outside the source tree", hdr.Name)
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := root.MkdirAll(name, 0o700); err != nil {
				return err
			}
		case tar.TypeReg:
			if limit -= hdr.Size; limit < 0 {
				return errors.New("the source tree is larger than the size it was measured at")
			}
			if err := writeSource(root, name, tr); err != nil {
				return err
			}
		}
	}
}

// writeSource writes one file of the source tree below root.
func writeSource(root *os.Root, name string, r io.Reader) error {
	if err := root.MkdirAll(filepath.Dir(name), 0o700); err != nil {
		return err
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, r); err != nil {
		_ = f.Close() // the copy's error is the one worth reporting
		return err
	}
	return f.Close()
}
