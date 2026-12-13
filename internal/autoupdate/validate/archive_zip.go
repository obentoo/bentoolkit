package validate

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

// zipMagic opens every non-empty zip file. GNU tar cannot read zip at all
// ("This does not look like a tar archive"), which SKIPPED the option gate of
// dev-util/lua-language-server-3.19.4 on 2026-12-13, so zip is read with the
// standard library instead of a new dependency.
var zipMagic = []byte("PK\x03\x04")

// isZipArchive reports whether archive is a zip, by extension or, for a
// distfile renamed without one, by its first bytes. An unreadable file is
// "not zip" so the tar path reports the error it always has.
func isZipArchive(archive string) bool {
	if strings.HasSuffix(strings.ToLower(archive), ".zip") {
		return true
	}
	f, err := os.Open(archive) //nolint:gosec // G304: the distfile the caller selected for this gate, opened read-only
	if err != nil {
		return false
	}
	defer func() { _ = f.Close() }()
	head := make([]byte, len(zipMagic))
	if _, err := io.ReadFull(f, head); err != nil {
		return false
	}
	return bytes.Equal(head, zipMagic)
}

// openZip opens archive for reading. zip.ErrInsecurePath is not fatal: the
// reader is still valid, and safeZipName keeps those members out of every
// listing and extraction.
func openZip(archive string) (*zip.ReadCloser, error) {
	r, err := zip.OpenReader(archive)
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		return nil, fmt.Errorf("opening zip %s: %w", archive, err)
	}
	return r, nil
}

// safeZipName reports whether a zip member name stays inside the tree. tar's
// -O never writes, so it needs no such check; here a name like ../x or /x is
// dropped because it cannot be a file of the release.
func safeZipName(name string) bool {
	if name == "" || strings.HasPrefix(name, "/") || strings.Contains(name, "\\") {
		return false
	}
	for part := range strings.SplitSeq(strings.TrimSuffix(name, "/"), "/") {
		if part == ".." {
			return false
		}
	}
	return validMemberName(name) == nil
}

// listZipMembers is listArchiveMembers for a zip: the same relevance filter
// and the same cap on the names kept. The central directory is read, never a
// member's data.
func listZipMembers(ctx context.Context, archive string) ([]string, error) {
	r, err := openZip(archive)
	if err != nil {
		return nil, fmt.Errorf("listing %s: %w", archive, err)
	}
	defer func() { _ = r.Close() }()

	var members []string
	kept := 0
	heads := map[string]bool{}
	for _, f := range r.File {
		if err := ctx.Err(); err != nil {
			return nil, fmt.Errorf("listing %s: %w", archive, err)
		}
		if !safeZipName(f.Name) || !listingRelevant(f.Name, heads) {
			continue
		}
		if kept += len(f.Name) + 1; kept > maxArchiveBytes {
			return nil, fmt.Errorf("listing %s: %w (%d bytes of relevant names)", archive, ErrArchiveTooLarge, maxArchiveBytes)
		}
		members = append(members, f.Name)
	}
	return members, nil
}

// readZipMembers returns the named members' bytes concatenated in the order
// asked, as `tar -xOf archive -- m...` would, under the same total cap.
// A name absent from the archive is an error, as it is for tar.
func readZipMembers(ctx context.Context, archive, what string, names []string) ([]byte, error) {
	r, err := openZip(archive)
	if err != nil {
		return nil, fmt.Errorf("%s %s: %w", what, archive, err)
	}
	defer func() { _ = r.Close() }()

	byName := make(map[string]*zip.File, len(r.File))
	for _, f := range r.File {
		if safeZipName(f.Name) && !strings.HasSuffix(f.Name, "/") {
			byName[path.Clean(f.Name)] = f
		}
	}

	var out bytes.Buffer
	for _, name := range names {
		f, ok := byName[path.Clean(name)]
		if !safeZipName(name) || !ok {
			return nil, fmt.Errorf("%s %s: %s: not found in archive", what, archive, name)
		}
		if err := copyZipMember(ctx, &out, f); err != nil {
			return nil, fmt.Errorf("%s %s: %w", what, archive, err)
		}
	}
	return out.Bytes(), nil
}

// copyZipMember appends one member to out, stopping one byte past what the
// cap still allows: the declared size in the header is the archive's claim,
// not a bound, so only the bytes actually inflated are counted.
func copyZipMember(ctx context.Context, out *bytes.Buffer, f *zip.File) error {
	rc, err := f.Open()
	if err != nil {
		return fmt.Errorf("opening member %s: %w", f.Name, err)
	}
	defer func() { _ = rc.Close() }()
	room := maxArchiveBytes - out.Len()
	limited := io.LimitReader(rc, int64(room)+1)
	buf := make([]byte, 32<<10)
	for read := 0; ; {
		// Checked per chunk so archiveTimeout bounds a zip read the way it
		// bounds a tar process.
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("reading member %s: %w", f.Name, err)
		}
		n, err := limited.Read(buf)
		out.Write(buf[:n])
		if read += n; read > room {
			return fmt.Errorf("%w (%d bytes)", ErrArchiveTooLarge, maxArchiveBytes)
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading member %s: %w", f.Name, err)
		}
	}
}
