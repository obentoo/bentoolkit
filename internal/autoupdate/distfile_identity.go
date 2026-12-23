package autoupdate

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// ErrDistfileIdentity reports a distfile that is not the file its URI names.
//
// A new version's distfile has no published digest to compare with: pkgdev
// digests whatever the server sent, and the bump publishes that digest. On
// 2026-12-22 gitlab.freedesktop.org, which finds a generated archive in its
// cache by commit alone, answered the URL of media-libs/mesa's commit with the
// archive of branch main, and upower's .tar.gz URL with a bzip2 file. Users
// who download the right file later would fail on the digest.
//
// It is always wrapped beside ErrManifestFailed, and environmentVerdict turns
// it into a wait: the ebuild asks for the right file, so there is nothing in
// it for the LLM fixer to repair.
var ErrDistfileIdentity = errors.New("upstream served a different file than the URI names")

// Formats distfileKind and declaredKind name.
const (
	kindGzip  = "gzip"
	kindBzip2 = "bzip2"
	kindZip   = "zip"
	kindTar   = "an uncompressed tar"
	kindHTML  = "an HTML page"
)

// distfileMagics are the first bytes that identify a format.
var distfileMagics = []struct{ magic, kind string }{
	{"\x1f\x8b", kindGzip},
	{"BZh", kindBzip2},
	{"\xfd7zXZ\x00", "xz"},
	{"(\xb5/\xfd", "zstd"},
	{"LZIP", "lzip"},
	{"PK\x03\x04", kindZip},
	{"PK\x05\x06", kindZip},
	{"7z\xbc\xaf'\x1c", "7z"},
	{"!<arch>\n", "ar"},
	{"\xed\xab\xee\xdb", "rpm"},
}

// distfileExtensions map a distfile's extension to the format unpack(1)
// expects behind it. Formats that may start with something else are left out:
// an executable .jar opens with a shell script.
var distfileExtensions = []struct{ ext, kind string }{
	{".gz", kindGzip}, {".tgz", kindGzip}, {".crate", kindGzip},
	{".bz2", kindBzip2}, {".tbz2", kindBzip2}, {".tbz", kindBzip2},
	{".xz", "xz"}, {".txz", "xz"},
	{".zst", "zstd"}, {".tzst", "zstd"},
	{".lz", "lzip"},
	{".zip", kindZip}, {".whl", kindZip},
	{".7z", "7z"},
	{".deb", "ar"},
	{".rpm", "rpm"},
}

// distfileHeadSize is how much of a file distfileKind reads: one tar block,
// whose "ustar" magic sits at offset 257.
const distfileHeadSize = 512

// declaredKind returns the format name's extension promises, or "" when the
// extension promises none this file knows.
func declaredKind(name string) string {
	for _, e := range distfileExtensions {
		if strings.HasSuffix(name, e.ext) {
			return e.kind
		}
	}
	return ""
}

// distfileKind returns the format head opens, or "" for bytes it does not
// recognise.
func distfileKind(head []byte) string {
	for _, m := range distfileMagics {
		if bytes.HasPrefix(head, []byte(m.magic)) {
			return m.kind
		}
	}
	if len(head) >= 262 && string(head[257:262]) == "ustar" {
		return kindTar
	}
	text := strings.ToLower(string(bytes.TrimSpace(head)))
	if strings.HasPrefix(text, "<!doctype html") || strings.HasPrefix(text, "<html") {
		return kindHTML
	}
	return ""
}

// checkDistfileIdentity compares every distfile of items present in distdir
// with the URI it came from and returns an error wrapping ErrDistfileIdentity
// that names each one that is a different file. A file it cannot read is
// logged and left to the gates, which read the same bytes.
func (s *sweeper) checkDistfileIdentity(pkg, version, distdir string, items []prefetchItem) error {
	var problems []string
	for _, it := range items {
		problem, err := distfileProblem(filepath.Join(distdir, it.Name), it)
		switch {
		case errors.Is(err, os.ErrNotExist):
			// Not every member of SRC_URI is fetched: pkgdev leaves out what
			// the run did not need.
		case err != nil:
			s.log.Warn("could not check that a distfile is the one its URI names",
				"package", pkg, "version", version, "distfile", it.Name, "error", err)
		case problem != "":
			s.log.Warn("a distfile is not the one its URI names",
				"package", pkg, "version", version, "distfile", it.Name, "problem", problem)
			problems = append(problems, problem)
		}
	}
	if len(problems) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s; its digest would not match what users download, so retry later",
		ErrDistfileIdentity, strings.Join(problems, "; "))
}

// distfileProblem says why the file at path is not the one its URIs name, or
// "" when nothing shows it is not. Only positive evidence counts: bytes of
// another known format, or a GitLab archive of another ref. Over the 4832
// distfiles of the host this was measured on, no legitimate file met either.
func distfileProblem(path string, it prefetchItem) (string, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a distfile of the run's private distdir, whose name prefetchPlan confined
	if err != nil {
		return "", fmt.Errorf("open distfile: %w", err)
	}
	defer f.Close() //nolint:errcheck // read-only handle: a failed close cannot lose data

	head := make([]byte, distfileHeadSize)
	n, err := io.ReadFull(f, head)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("read distfile: %w", err)
	}
	want, got := declaredKind(it.Name), distfileKind(head[:n])
	if want != "" && got != "" && got != want {
		return fmt.Sprintf("%s is %s, not %s (from %s)", it.Name, got, want, strings.Join(it.URIs, ", ")), nil
	}

	for _, uri := range it.URIs {
		a, ok := parseGitLabArchive(uri)
		if !ok {
			continue
		}
		root, err := archiveTopDir(f, got)
		if err != nil {
			return "", fmt.Errorf("read the top directory of the archive: %w", err)
		}
		if root == "" {
			return fmt.Sprintf("%s has no plain top directory (from %s)", it.Name, uri), nil
		}
		if why := a.rootProblem(root); why != "" {
			return fmt.Sprintf("%s unpacks to %s/, %s (from %s)", it.Name, root, why, uri), nil
		}
	}
	return "", nil
}

// gitlabArchive is a GitLab "download source" URL,
// <host>/<group>/<project>/-/archive/<ref>/<file>.<ext>.
type gitlabArchive struct {
	project, ref string
	base         string // the file name without its archive extension
}

func parseGitLabArchive(uri string) (gitlabArchive, bool) {
	u, err := url.Parse(uri)
	if err != nil {
		return gitlabArchive{}, false
	}
	projectPath, rest, ok := strings.Cut(u.Path, "/-/archive/")
	if !ok {
		return gitlabArchive{}, false
	}
	slash := strings.LastIndexByte(rest, '/')
	if slash <= 0 {
		return gitlabArchive{}, false
	}
	a := gitlabArchive{
		project: projectPath[strings.LastIndexByte(projectPath, '/')+1:],
		ref:     rest[:slash],
	}
	for _, ext := range []string{".tar.gz", ".tar.bz2", ".tar", ".zip"} {
		if base, ok := strings.CutSuffix(rest[slash+1:], ext); ok {
			a.base = base
			return a, a.project != "" && base != ""
		}
	}
	return gitlabArchive{}, false
}

// rootProblem says why root is not the top directory GitLab gives this
// archive, or "". GitLab names it <project>-<ref>, slashes in the ref turned
// into dashes, and appends -<commit> unless the requested file name is exactly
// that. A root that names the ref under another project is a renamed project
// GitLab redirected, not a wrong file.
func (a gitlabArchive) rootProblem(root string) string {
	slug := strings.ReplaceAll(a.ref, "/", "-")
	if !strings.HasSuffix(root, "-"+slug) && !strings.Contains(root, "-"+slug+"-") {
		return "which does not name the ref " + a.ref
	}
	asked := a.project + "-" + slug
	if strings.EqualFold(a.base, asked) && len(root) > len(asked) && strings.EqualFold(root[:len(asked)+1], asked+"-") {
		return "where this URL yields " + asked + "/"
	}
	return ""
}

// archiveTopDir returns the first path component of the archive f, whose
// format is kind, or "" for a name firstPathPart refuses. It reads one entry,
// never the whole file.
func archiveTopDir(f *os.File, kind string) (string, error) {
	if kind == kindZip {
		info, err := f.Stat()
		if err != nil {
			return "", err
		}
		zr, err := zip.NewReader(f, info.Size())
		if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
			return "", err
		}
		if len(zr.File) == 0 {
			return "", errors.New("the zip is empty")
		}
		return firstPathPart(zr.File[0].Name), nil
	}

	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var r io.Reader = f
	switch kind {
	case kindGzip:
		zr, err := gzip.NewReader(f)
		if err != nil {
			return "", err
		}
		defer zr.Close() //nolint:errcheck // the archive is not read to its end, so there is no checksum to report
		r = zr
	case kindBzip2:
		r = bzip2.NewReader(f)
	}
	for tr := tar.NewReader(r); ; {
		h, err := tr.Next()
		if err != nil && !errors.Is(err, tar.ErrInsecurePath) {
			return "", err
		}
		// git archive opens the tar with a pax global header, not a member.
		if h.Typeflag != tar.TypeXGlobalHeader {
			return firstPathPart(h.Name), nil
		}
	}
}

// firstPathPart returns the first component of an archive member's name, or ""
// when it is not a plain directory name: absent, climbing out of the archive, or
// holding a character that does not print. The name is the sender's and ends up
// on the terminal and in the log, so such a name is refused, not repeated.
func firstPathPart(name string) string {
	first, _, _ := strings.Cut(strings.TrimPrefix(name, "./"), "/")
	if strings.Contains(first, "..") || strings.ContainsFunc(first, func(r rune) bool { return !strconv.IsPrint(r) }) {
		return ""
	}
	return first
}
