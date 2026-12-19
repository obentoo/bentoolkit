package written

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Git runs one git command in the checkout being updated and returns its
// standard output. GitRunner satisfies it; tests pass a fake.
type Git interface {
	Run(ctx context.Context, args ...string) ([]byte, error)
}

// fileState is what a snapshot knows about one dirty path: its content hash,
// or that it does not exist.
type fileState struct {
	sha256  string
	deleted bool
}

// State is the set of dirty paths inside one scope at one moment, with their
// content hashes. It is opaque: only Snapshot builds one and only Diff reads
// it.
type State struct {
	root  string
	files map[string]fileState
}

// Snapshot lists every path git reports as modified, added, deleted or
// untracked inside scope, and hashes each one that exists. Clean paths are
// absent: a path that is clean on both sides of an Apply was not written.
func Snapshot(ctx context.Context, git Git, scope []string) (State, error) {
	top, err := git.Run(ctx, "rev-parse", "--show-toplevel")
	if err != nil {
		return State{}, fmt.Errorf("locating the checkout root for a snapshot: %w", err)
	}
	root := strings.TrimRight(string(top), "\n")
	args := append([]string{"status", "--porcelain=v1", "-z", "--untracked-files=all", "--"}, scope...)
	out, err := git.Run(ctx, args...)
	if err != nil {
		return State{}, fmt.Errorf("listing changed paths in %s: %w", strings.Join(scope, " "), err)
	}
	paths, err := parsePorcelainZ(out)
	if err != nil {
		return State{}, fmt.Errorf("reading git status of %s: %w", root, err)
	}
	state := State{root: root, files: map[string]fileState{}}
	for _, p := range paths {
		if isScratch(p) || !inAnyScope(scope, p) {
			continue
		}
		st, err := hashPath(root, p)
		if err != nil {
			return State{}, err
		}
		state.files[p] = st
	}
	return state, nil
}

// inAnyScope applies the exact InScope rule for every package a scope list
// names, so a sibling the md5-cache glob over-selects is dropped.
func inAnyScope(scope []string, path string) bool {
	for _, spec := range scope {
		if spec == path && isShared(path) {
			return true
		}
		pkg, ok := strings.CutSuffix(spec, "/")
		if ok && InScope(pkg, path) {
			return true
		}
	}
	return false
}

// parsePorcelainZ splits `git status --porcelain=v1 -z` output into paths.
// Each record is "XY <path>"; a rename or copy record is followed by a second
// NUL-terminated field holding the source path, which is returned too since
// the source no longer exists where it was.
func parsePorcelainZ(out []byte) ([]string, error) {
	var paths []string
	fields := bytes.Split(out, []byte{0})
	for i := 0; i < len(fields); i++ {
		rec := fields[i]
		if len(rec) == 0 {
			continue
		}
		if len(rec) < 4 || rec[2] != ' ' {
			return nil, fmt.Errorf("unexpected status record %q", rec)
		}
		paths = append(paths, string(rec[3:]))
		if rec[0] == 'R' || rec[0] == 'C' || rec[1] == 'R' || rec[1] == 'C' {
			i++
			if i < len(fields) && len(fields[i]) > 0 {
				paths = append(paths, string(fields[i]))
			}
		}
	}
	return paths, nil
}

// hashPath reads the file at root/rel and returns its sha256, or the deleted
// state when it does not exist.
func hashPath(root, rel string) (fileState, error) {
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel))) //nolint:gosec // G304: rel comes from git status of the checkout and passed InScope
	if errors.Is(err, fs.ErrNotExist) {
		return fileState{deleted: true}, nil
	}
	if err != nil {
		return fileState{}, fmt.Errorf("hashing %s: %w", rel, err)
	}
	sum := sha256.Sum256(data)
	return fileState{sha256: hex.EncodeToString(sum[:])}, nil
}

// Diff returns one entry for every path whose content or existence differs
// between before and after, attributed to pkg and sorted by path.
//
// A path already dirty before the Apply is marked DirtyBefore — someone else's
// edit may be inside it — unless prior holds it at exactly that content, in
// which case the dirt is an earlier recorded Apply's own write (the same
// package applied twice, or two packages sharing the registry). A path dirty
// only before is one the Apply returned to HEAD: it is entered at its current
// content.
func Diff(before, after State, prior Record, pkg string) []Entry {
	known := map[string]Entry{}
	for _, e := range prior.Entries {
		known[e.Path] = e
	}
	paths := map[string]bool{}
	for p := range before.files {
		paths[p] = true
	}
	for p := range after.files {
		paths[p] = true
	}
	var entries []Entry
	for p := range paths {
		b, inBefore := before.files[p]
		a, inAfter := after.files[p]
		if !inAfter {
			current, err := hashPath(after.root, p)
			if err != nil {
				// An unreadable file cannot be staged safely; recording it as
				// changed with no hash makes the stager refuse it.
				current = fileState{}
			}
			a = current
		}
		if inBefore && a == b {
			continue
		}
		dirty := false
		if inBefore {
			k, ok := known[p]
			dirty = !ok || k.SHA256 != b.sha256 || k.Deleted != b.deleted
		}
		entries = append(entries, Entry{Path: p, Package: pkg, SHA256: a.sha256, Deleted: a.deleted, DirtyBefore: dirty, CleanBefore: !inBefore})
	}
	slices.SortFunc(entries, func(x, y Entry) int { return strings.Compare(x.Path, y.Path) })
	return entries
}

// Restrict returns the part of s inside the scope of pkg. A batch apply takes
// one snapshot over every candidate's scope, since concurrent Applies all
// rewrite the registry, and then attributes each published package its own
// part.
func (s State) Restrict(pkg string) State {
	out := State{root: s.root, files: map[string]fileState{}}
	for p, st := range s.files {
		if InScope(pkg, p) {
			out.files[p] = st
		}
	}
	return out
}

// DirtyPaths lists every modified, deleted or untracked path of the whole
// checkout, untracked files inside new directories included, as
// repository-relative paths. The stager names these as left unstaged.
func DirtyPaths(ctx context.Context, git Git) ([]string, error) {
	out, err := git.Run(ctx, "status", "--porcelain=v1", "-z", "--untracked-files=all")
	if err != nil {
		return nil, fmt.Errorf("listing changed paths of the checkout: %w", err)
	}
	paths, err := parsePorcelainZ(out)
	if err != nil {
		return nil, fmt.Errorf("reading git status of the checkout: %w", err)
	}
	return paths, nil
}

// CurrentState reports whether path (repository-relative) exists under the
// checkout root and its sha256, the same way a snapshot hashes it, so a stager
// can tell whether a recorded path still holds what the Apply left.
func CurrentState(root, path string) (sha256 string, deleted bool, err error) {
	st, err := hashPath(root, path)
	return st.sha256, st.deleted, err
}
