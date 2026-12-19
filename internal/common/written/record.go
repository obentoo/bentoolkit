package written

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

// Schema is the record format version this package reads and writes. A record
// carrying any other value is refused rather than guessed at.
const Schema = 1

// RecordFile is the record's file name inside Dir.
const RecordFile = "autoupdate-written.json"

// lockFile is taken with flock around every read-merge-write. It is separate
// from the record because the record is replaced by rename on every write, and
// a lock on a replaced file locks nothing anyone opens again.
const lockFile = "autoupdate-written.lock"

// Entry is one path an Apply changed, at the content it left there.
type Entry struct {
	Path    string `json:"path"`
	Package string `json:"package"`
	// SHA256 is the content hash the Apply left; empty when Deleted.
	SHA256  string `json:"sha256"`
	Deleted bool   `json:"deleted"`
	// DirtyBefore is set when the path already held uncommitted changes the
	// record does not account for, so another session's edit may be inside it.
	DirtyBefore bool `json:"dirty_before"`
	// CleanBefore is set by Diff when the path matched HEAD when the Apply
	// began. Any dirt an earlier record entry noted there was committed or
	// discarded since, so Merge does not carry that entry's DirtyBefore over.
	// Never persisted: it describes one Apply, not the record.
	CleanBefore bool `json:"-"`
}

// Record is the persisted list of paths not yet staged.
type Record struct {
	Schema  int     `json:"schema"`
	Entries []Entry `json:"entries"`
}

// Dir returns the record directory of the checkout git runs in,
// "<git-dir>/bentoo", creating it with mode 0700. The git directory of a
// linked worktree is its own (.git/worktrees/<name>), so each worktree keeps a
// separate record and git never tracks it; --git-common-dir would make two
// worktrees share one.
func Dir(ctx context.Context, git Git) (string, error) {
	out, err := git.Run(ctx, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return "", fmt.Errorf("locating the git directory for the autoupdate record: %w", err)
	}
	gitDir := strings.TrimRight(string(out), "\n")
	if gitDir == "" {
		return "", errors.New("locating the git directory for the autoupdate record: git printed no path")
	}
	dir := filepath.Join(gitDir, "bentoo")
	if _, err := os.Stat(dir); err == nil {
		// An existing directory keeps the mode it has: re-opening one a person
		// made read-only would defeat the point of making it so.
		return dir, nil
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating the autoupdate record directory %s: %w", dir, err)
	}
	// MkdirAll's mode is narrowed by the umask but never widened past it;
	// the chmod pins exactly 0700 whatever the umask allows.
	if err := os.Chmod(dir, 0o700); err != nil { //nolint:gosec // G302: a directory needs the x bit; 0700 keeps it private to the owner
		return "", fmt.Errorf("restricting the autoupdate record directory %s: %w", dir, err)
	}
	return dir, nil
}

// Load reads the record in dir. A missing record is an empty one. A record
// that does not parse, carries another schema, or holds an entry whose package
// or path is not one an Apply could have written is refused with an error
// naming the file: it is never read as a partial list.
func Load(dir string) (Record, error) {
	file := filepath.Join(dir, RecordFile)
	data, err := os.ReadFile(file) //nolint:gosec // G304: file is the fixed record name inside the checkout's own git directory
	if errors.Is(err, fs.ErrNotExist) {
		return Record{Schema: Schema}, nil
	}
	if err != nil {
		return Record{}, fmt.Errorf("reading autoupdate record %s: %w", file, err)
	}
	var rec Record
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&rec); err != nil {
		return Record{}, fmt.Errorf("parsing autoupdate record %s: %w", file, err)
	}
	if dec.More() {
		return Record{}, fmt.Errorf("parsing autoupdate record %s: trailing data after the record", file)
	}
	if rec.Schema != Schema {
		return Record{}, fmt.Errorf("autoupdate record %s: schema %d, this version reads only %d", file, rec.Schema, Schema)
	}
	seen := map[string]bool{}
	for _, e := range rec.Entries {
		if err := validateEntry(e); err != nil {
			return Record{}, fmt.Errorf("autoupdate record %s: %w", file, err)
		}
		if seen[e.Path] {
			return Record{}, fmt.Errorf("autoupdate record %s: path %q listed twice", file, e.Path)
		}
		seen[e.Path] = true
	}
	return rec, nil
}

// validateEntry refuses an entry that would let a tampered record stage a path
// no Apply of its package could have written.
func validateEntry(e Entry) error {
	if !validPackage(e.Package) {
		return fmt.Errorf("entry %q: package %q is not category/name", e.Path, e.Package)
	}
	p := e.Path
	switch {
	case p == "":
		return errors.New("entry with an empty path")
	case strings.HasPrefix(p, "/"), filepath.IsAbs(p):
		return fmt.Errorf("entry %q: absolute path", p)
	case strings.ContainsRune(p, 0), strings.Contains(p, `\`):
		return fmt.Errorf("entry %q: invalid character in path", p)
	case path.Clean(p) != p:
		return fmt.Errorf("entry %q: path is not in clean form", p)
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return fmt.Errorf("entry %q: path has a \"..\" segment", p)
	}
	if !InScope(e.Package, p) {
		return fmt.Errorf("entry %q: path is outside the scope of package %s", p, e.Package)
	}
	if e.Deleted && e.SHA256 != "" {
		return fmt.Errorf("entry %q: deleted path carries a hash", p)
	}
	return nil
}

// writeRecord replaces the record in dir with rec, sorted by path, or removes
// the file when rec holds no entry.
func writeRecord(dir string, rec Record) error {
	file := filepath.Join(dir, RecordFile)
	if len(rec.Entries) == 0 {
		if err := os.Remove(file); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("removing the empty autoupdate record %s: %w", file, err)
		}
		return nil
	}
	rec.Schema = Schema
	sortEntries(rec.Entries)
	data, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return fmt.Errorf("encoding autoupdate record %s: %w", file, err)
	}
	return writeAtomic(file, append(data, '\n'))
}
