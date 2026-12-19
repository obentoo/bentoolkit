package written_test

// Authored for story 106, sub-task 1.2 — R1.5, R1.6, R1.9 (R1.7 in
// record_lock_test.go).
//
// Written from the contract (design C1 and Data Models), never from an
// implementation:
//
//	Dir(ctx, git Git) (string, error)        // <git rev-parse --git-dir>/bentoo, 0700
//	Load(dir string) (Record, error)         // missing → empty; invalid → error naming the file
//	Merge(dir string, entries []Entry) error // union, later wins, dirty_before sticky
//	Remove(dir string, staged map[string]string) error
//	Record{Schema int; Entries []Entry}
//	file <dir>/autoupdate-written.json, 0600, {"schema":1,"entries":[...]} sorted by path
//
// Entries are built and read by their persisted names (path, package, sha256,
// deleted, dirty_before) through recEntry and recByPath, so the Go spelling of
// Entry's fields stays the implementer's.
//
// Red on arrival: the package does not exist.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/written"
)

const (
	recFile = "autoupdate-written.json"
	recPkg  = "dev-util/foo"
	recSHA1 = "17a40d2468af5d1195e7afc2228e2ad2d26ee21786e2eb07d39ae6e6b408f2fd"
	recSHA2 = "0099515e22dc5c86f100cce5002c3e7fa7e6cac52c223f2562b26fe33b6e1605"
	recSHA3 = "9cbaa971787472c40ea3aa501ccb9553b8cefad71f7f4ca5e2bc250d0bf503bb"
)

// recRepoGit stands in for the overlay's GitRunner: the real git binary in one
// directory, with no system or global configuration.
type recRepoGit struct{ dir string }

func (g recRepoGit) Run(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", g.dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return out, errors.Join(err, errors.New(stderr.String()))
	}
	return out, nil
}

func recGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	full := append([]string{"-C", dir, "-c", "user.name=S106", "-c", "user.email=s106@example.invalid", "-c", "commit.gpgsign=false"}, args...)
	cmd := exec.Command("git", full...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

func recNorm(key string) string { return strings.ToLower(strings.ReplaceAll(key, "_", "")) }

// recEntry builds an Entry from its persisted field names: a key matches a
// field by json tag or by name, case and underscores aside.
func recEntry(t *testing.T, fields map[string]any) written.Entry {
	t.Helper()
	var e written.Entry
	v := reflect.ValueOf(&e).Elem()
	for key, val := range fields {
		set := false
		for i := range v.NumField() {
			sf := v.Type().Field(i)
			tag, _, _ := strings.Cut(sf.Tag.Get("json"), ",")
			if !sf.IsExported() || (tag != key && recNorm(sf.Name) != recNorm(key)) {
				continue
			}
			raw, err := json.Marshal(val)
			if err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(raw, v.Field(i).Addr().Interface()); err != nil {
				t.Fatalf("setting Entry.%s from %q: %v", sf.Name, key, err)
			}
			set = true
			break
		}
		if !set {
			t.Fatalf("written.Entry has no field for %q (data model: path, package, sha256, deleted, dirty_before)", key)
		}
	}
	return e
}

// recE is the common entry shape: path, package, sha256.
func recE(t *testing.T, path, pkg, sha string) written.Entry {
	t.Helper()
	return recEntry(t, map[string]any{"path": path, "package": pkg, "sha256": sha})
}

// recByPath reads entries back by persisted name; an omitted key reads as its
// zero value, and a path listed twice fails the test.
func recByPath(t *testing.T, entries []written.Entry) map[string]map[string]any {
	t.Helper()
	data, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	var raw []map[string]any
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatal(err)
	}
	out := map[string]map[string]any{}
	for _, r := range raw {
		norm := map[string]any{"sha256": "", "deleted": false, "dirtybefore": false}
		for k, v := range r {
			norm[recNorm(k)] = v
		}
		p, _ := norm["path"].(string)
		if _, dup := out[p]; dup {
			t.Errorf("the record holds %q twice — one path is one entry", p)
		}
		out[p] = norm
	}
	return out
}

func recLoad(t *testing.T, dir string) map[string]map[string]any {
	t.Helper()
	rec, err := written.Load(dir)
	if err != nil {
		t.Fatalf("Load(%s): %v", dir, err)
	}
	return recByPath(t, rec.Entries)
}

func recMerge(t *testing.T, dir string, entries ...written.Entry) {
	t.Helper()
	if err := written.Merge(dir, entries); err != nil {
		t.Fatalf("Merge: %v", err)
	}
}

func recKeys(m map[string]map[string]any) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

func recRealpath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatalf("resolving %s: %v", p, err)
	}
	return r
}

// Two worktrees must never share a record (the hostile collapse), and one
// checkout must always resolve to the same one — from its root, where git
// answers a relative ".git", and from a subdirectory (the hostile split).
func TestDirIsPerWorktreeInsideTheGitDir(t *testing.T) {
	ctx := context.Background()
	main := t.TempDir()
	recGit(t, main, "init", "-q")
	if err := os.MkdirAll(filepath.Join(main, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(main, "profiles", "repo_name"), []byte("bentoo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recGit(t, main, "add", "-A")
	recGit(t, main, "commit", "-q", "-m", "init")
	linked := filepath.Join(t.TempDir(), "wt")
	recGit(t, main, "worktree", "add", "-q", "--detach", linked)

	mainDir, err := written.Dir(ctx, recRepoGit{main})
	if err != nil {
		t.Fatalf("Dir(main): %v", err)
	}
	linkedDir, err := written.Dir(ctx, recRepoGit{linked})
	if err != nil {
		t.Fatalf("Dir(linked worktree): %v", err)
	}
	if mainDir == "" || linkedDir == "" {
		t.Fatalf("Dir returned an empty path: main %q, linked %q", mainDir, linkedDir)
	}
	if recRealpath(t, mainDir) == recRealpath(t, linkedDir) {
		t.Errorf("the main checkout and a linked worktree share the record directory %s", mainDir)
	}

	wantMain := filepath.Join(recGit(t, main, "rev-parse", "--absolute-git-dir"), "bentoo")
	wantLinked := filepath.Join(recGit(t, linked, "rev-parse", "--absolute-git-dir"), "bentoo")
	if recRealpath(t, mainDir) != recRealpath(t, wantMain) {
		t.Errorf("Dir(main) = %s, want %s", mainDir, wantMain)
	}
	if recRealpath(t, linkedDir) != recRealpath(t, wantLinked) {
		t.Errorf("Dir(linked) = %s, want %s (the worktree's own git dir, never --git-common-dir)", linkedDir, wantLinked)
	}

	fromSub, err := written.Dir(ctx, recRepoGit{filepath.Join(main, "profiles")})
	if err != nil {
		t.Fatalf("Dir(subdirectory): %v", err)
	}
	if recRealpath(t, fromSub) != recRealpath(t, mainDir) {
		t.Errorf("Dir from a subdirectory = %s, from the root = %s: one checkout, two records", fromSub, mainDir)
	}

	info, err := os.Stat(wantMain)
	if err != nil {
		t.Fatalf("Dir did not create %s: %v", wantMain, err)
	}
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("%s: mode %v, want a 0700 directory", wantMain, info.Mode())
	}
	recMerge(t, mainDir, recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA1))
	if st := recGit(t, main, "status", "--porcelain", "--ignored"); st != "" {
		t.Errorf("the record shows in git status: %q", st)
	}
}

// Missing is empty, not an error; a record that exists reads back whole.
func TestLoadMissingRecordIsEmptyAndAWrittenOneReadsBack(t *testing.T) {
	dir := t.TempDir()
	rec, err := written.Load(dir)
	if err != nil {
		t.Fatalf("Load of a missing record: %v, want an empty record", err)
	}
	if len(rec.Entries) != 0 {
		t.Fatalf("Load of a missing record returned %d entries", len(rec.Entries))
	}

	recMerge(t, dir, recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA1))
	got := recLoad(t, dir)
	if e, ok := got["dev-util/foo/foo-1.1.ebuild"]; !ok || e["sha256"] != recSHA1 || e["package"] != recPkg {
		t.Errorf("Load after Merge = %v, want the merged entry", got)
	}
}

// The persisted format is a contract with every later reader: schema 1,
// entries sorted by path, the five data-model keys, mode 0600.
func TestMergeWritesSchema1SortedByPathMode0600(t *testing.T) {
	dir := t.TempDir()
	recMerge(t, dir,
		recE(t, "metadata/md5-cache/dev-util/foo-1.1", recPkg, recSHA2),
		recE(t, ".autoupdate/packages.toml", recPkg, recSHA3),
		recEntry(t, map[string]any{"path": "dev-util/foo/foo-1.0.ebuild", "package": recPkg, "deleted": true}),
	)
	path := filepath.Join(dir, recFile)
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Merge wrote no %s: %v", path, err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Errorf("%s mode = %v, want 0600", path, info.Mode().Perm())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Schema  json.RawMessage  `json:"schema"`
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatalf("%s is not JSON: %v\n%s", path, err, data)
	}
	if string(file.Schema) != "1" {
		t.Errorf("schema = %s, want 1", file.Schema)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(data, &top); err != nil {
		t.Fatal(err)
	}
	if keys := slices.Sorted(maps.Keys(top)); !slices.Equal(keys, []string{"entries", "schema"}) {
		t.Errorf("top-level keys = %q, want [entries schema]", keys)
	}
	var paths []string
	allowed := []string{"path", "package", "sha256", "deleted", "dirty_before"}
	for _, e := range file.Entries {
		p, _ := e["path"].(string)
		paths = append(paths, p)
		for k := range e {
			if !slices.Contains(allowed, k) {
				t.Errorf("entry %q carries key %q, not in the data model %q", p, k, allowed)
			}
		}
		if e["package"] != recPkg {
			t.Errorf("entry %q: package = %v, want %q", p, e["package"], recPkg)
		}
	}
	want := []string{".autoupdate/packages.toml", "dev-util/foo/foo-1.0.ebuild", "metadata/md5-cache/dev-util/foo-1.1"}
	if !slices.Equal(paths, want) {
		t.Errorf("entries in file order = %q, want sorted %q", paths, want)
	}
}

// Union by path. Hostile first: near-identical paths stay apart; the one file
// two packages share is one entry, carrying the later run's package and hash.
func TestMergeKeepsTheUnionAndTheLatestHash(t *testing.T) {
	dir := t.TempDir()
	recMerge(t, dir,
		recE(t, "dev-util/foo/Manifest", recPkg, recSHA1),
		recE(t, "dev-util/foo/files/a.patch", recPkg, recSHA1),
		recE(t, ".autoupdate/packages.toml", "dev-util/bar", recSHA1),
	)
	recMerge(t, dir,
		recE(t, "dev-util/foo/Manifest.orig", recPkg, recSHA1),
		recE(t, "dev-util/foo/files/A.patch", recPkg, recSHA1),
		recE(t, ".autoupdate/packages.toml", recPkg, recSHA2),
		recE(t, "dev-util/foo/Manifest", recPkg, recSHA3),
	)
	got := recLoad(t, dir)
	want := []string{".autoupdate/packages.toml", "dev-util/foo/Manifest", "dev-util/foo/Manifest.orig", "dev-util/foo/files/A.patch", "dev-util/foo/files/a.patch"}
	if !slices.Equal(recKeys(got), want) {
		t.Fatalf("record paths = %q, want %q", recKeys(got), want)
	}
	if e := got[".autoupdate/packages.toml"]; e["package"] != recPkg || e["sha256"] != recSHA2 {
		t.Errorf("shared packages.toml = %v, want the later run's package %q and hash", e, recPkg)
	}
	if e := got["dev-util/foo/Manifest"]; e["sha256"] != recSHA3 {
		t.Errorf("Manifest sha256 = %v, want the later %s", e["sha256"], recSHA3)
	}
	if e := got["dev-util/foo/Manifest.orig"]; e["sha256"] != recSHA1 {
		t.Errorf("Manifest.orig took another path's hash: %v", e)
	}
}

// Sticky in both orders, and only where some run set it.
func TestMergeDirtyBeforeIsSticky(t *testing.T) {
	dir := t.TempDir()
	mk := func(path string, dirty bool, sha string) written.Entry {
		return recEntry(t, map[string]any{"path": path, "package": recPkg, "sha256": sha, "dirty_before": dirty})
	}
	recMerge(t, dir, mk("dev-util/foo/a", true, recSHA1), mk("dev-util/foo/b", false, recSHA1), mk("dev-util/foo/c", false, recSHA1))
	recMerge(t, dir, mk("dev-util/foo/a", false, recSHA2), mk("dev-util/foo/b", true, recSHA2), mk("dev-util/foo/c", false, recSHA2))
	got := recLoad(t, dir)
	for path, want := range map[string]bool{"dev-util/foo/a": true, "dev-util/foo/b": true, "dev-util/foo/c": false} {
		if got[path]["dirtybefore"] != want {
			t.Errorf("%s: dirty_before = %v, want %v", path, got[path]["dirtybefore"], want)
		}
		if got[path]["sha256"] != recSHA2 {
			t.Errorf("%s: sha256 = %v, want the later %s", path, got[path]["sha256"], recSHA2)
		}
	}
}

// A later Apply that found the path clean drops the earlier sticky dirt: the
// dirt was committed or discarded in between (a registry left dirty-before by
// an old run blocked every later single-package apply, 2026-12-15).
func TestMergeCleanBeforeResetsStaleDirtyBefore(t *testing.T) {
	dir := t.TempDir()
	path := ".autoupdate/packages.toml"
	old := recEntry(t, map[string]any{"path": path, "package": recPkg, "sha256": recSHA1, "dirty_before": true})
	recMerge(t, dir, old)
	later := recEntry(t, map[string]any{"path": path, "package": recPkg, "sha256": recSHA2, "dirty_before": false})
	later.CleanBefore = true
	recMerge(t, dir, later)
	got := recLoad(t, dir)
	if got[path]["dirtybefore"] != false {
		t.Errorf("dirty_before = %v after a clean-before apply, want false", got[path]["dirtybefore"])
	}
	if got[path]["sha256"] != recSHA2 {
		t.Errorf("sha256 = %v, want %s", got[path]["sha256"], recSHA2)
	}
}

// The later run's existence wins in both directions.
func TestMergeLatestDeletionStateWins(t *testing.T) {
	dir := t.TempDir()
	recMerge(t, dir,
		recEntry(t, map[string]any{"path": "dev-util/foo/foo-1.0.ebuild", "package": recPkg, "deleted": true}),
		recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA1),
	)
	recMerge(t, dir,
		recE(t, "dev-util/foo/foo-1.0.ebuild", recPkg, recSHA2),
		recEntry(t, map[string]any{"path": "dev-util/foo/foo-1.1.ebuild", "package": recPkg, "deleted": true}),
	)
	got := recLoad(t, dir)
	if e := got["dev-util/foo/foo-1.0.ebuild"]; e["deleted"] != false || e["sha256"] != recSHA2 {
		t.Errorf("recreated foo-1.0.ebuild = %v, want deleted false with %s", e, recSHA2)
	}
	if e := got["dev-util/foo/foo-1.1.ebuild"]; e["deleted"] != true || e["sha256"] != "" {
		t.Errorf("deleted foo-1.1.ebuild = %v, want deleted true with no hash", e)
	}
}

// R1.9 / R2.9: a record that cannot be trusted is never read as a partial list
// and never overwritten. Each case carries one valid entry beside the bad one,
// so a reader that skips the bad entry and keeps going is caught too.
func TestCorruptRecordIsRefusedAndLeftUnchanged(t *testing.T) {
	valid := `{"path":"dev-util/foo/foo-1.1.ebuild","package":"dev-util/foo","sha256":"` + recSHA1 + `","deleted":false,"dirty_before":false}`
	bad := func(path, pkg string) string {
		return `{"schema":1,"entries":[` + valid + `,{"path":"` + path + `","package":"` + pkg + `","sha256":"` + recSHA2 + `","deleted":false,"dirty_before":false}]}`
	}
	cases := map[string]string{
		"unparseable":                      `{"schema":1,"entries":[` + valid,
		"schema 2":                         `{"schema":2,"entries":[` + valid + `]}`,
		"no schema":                        `{"entries":[` + valid + `]}`,
		"absolute path":                    bad("/etc/passwd", recPkg),
		"dotdot path":                      bad("dev-util/foo/../../scripts/validate.sh", recPkg),
		"leading dotdot":                   bad("../outside/x", recPkg),
		"path outside every scope":         bad("scripts/validate.sh", recPkg),
		"path in another package's scope":  bad("dev-util/bar/bar-1.0.ebuild", recPkg),
		"md5-cache of a sibling":           bad("metadata/md5-cache/dev-util/foo-bar-1.0", recPkg),
		"package with dotdot":              bad("../../etc/x", "../../etc"),
		"package with a dotdot name":       bad("dev-util/../x/y", "dev-util/.."),
		"package without a name":           bad("dev-util/x", "dev-util"),
		"package with three segments":      bad("dev-util/foo/extra/x", "dev-util/foo/extra"),
		"package starting with a dash":     bad("-x/foo/foo-1.ebuild", "-x/foo"),
		"package with a space":             bad("dev-util/fo o/x", "dev-util/fo o"),
		"package empty":                    bad("dev-util/foo/x", ""),
		"absolute package":                 bad("/dev-util/foo/x", "/dev-util/foo"),
		"path empty":                       bad("", recPkg),
		"package valid, path its neighbor": bad("dev-util/foobar/foobar-1.0.ebuild", recPkg),
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, recFile)
			if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}

			_, err := written.Load(dir)
			if err == nil {
				t.Errorf("Load accepted the record:\n%s", content)
			} else if !strings.Contains(err.Error(), path) {
				t.Errorf("Load error %q does not name the record file %s", err, path)
			}

			if err := written.Merge(dir, []written.Entry{recE(t, "dev-util/foo/Manifest", recPkg, recSHA3)}); err == nil {
				t.Error("Merge over the record returned no error")
			}
			after, _ := os.ReadFile(path)
			if !bytes.Equal(after, []byte(content)) {
				t.Errorf("Merge rewrote the record it refused:\n%s", after)
			}
		})
	}
}

// The converse of the refusals above: names a careless validator would
// reject — a dot-directory, a "+" or "." in a package name, a space or an
// "-r1" in a file name, a deletion — all load.
func TestLoadAcceptsEveryInScopePath(t *testing.T) {
	dir := t.TempDir()
	content := `{"schema":1,"entries":[` +
		`{"path":".autoupdate/packages.toml","package":"dev-util/foo","sha256":"` + recSHA1 + `","deleted":false,"dirty_before":false},` +
		`{"path":"dev-libs/libsigc++/libsigc++-3.6.0.ebuild","package":"dev-libs/libsigc++","sha256":"` + recSHA1 + `","deleted":false,"dirty_before":false},` +
		`{"path":"dev-python/zope.interface/Manifest","package":"dev-python/zope.interface","sha256":"` + recSHA1 + `","deleted":false,"dirty_before":true},` +
		`{"path":"dev-util/foo/files/with space.patch","package":"dev-util/foo","sha256":"` + recSHA1 + `","deleted":false,"dirty_before":false},` +
		`{"path":"dev-util/foo/foo-1.0.ebuild","package":"dev-util/foo","sha256":"","deleted":true,"dirty_before":false},` +
		`{"path":"metadata/md5-cache/dev-util/foo-1.1-r1","package":"dev-util/foo","sha256":"` + recSHA2 + `","deleted":false,"dirty_before":false}` +
		`]}`
	if err := os.WriteFile(filepath.Join(dir, recFile), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	rec, err := written.Load(dir)
	if err != nil {
		t.Fatalf("Load refused a valid record: %v", err)
	}
	if rec.Schema != 1 {
		t.Errorf("Schema = %d, want 1", rec.Schema)
	}
	got := recByPath(t, rec.Entries)
	if len(got) != 6 {
		t.Errorf("Load returned %d entries, want 6: %q", len(got), recKeys(got))
	}
	if e := got["dev-util/foo/foo-1.0.ebuild"]; e["deleted"] != true {
		t.Errorf("the deletion read back as %v", e)
	}
	if e := got["dev-python/zope.interface/Manifest"]; e["dirtybefore"] != true {
		t.Errorf("dirty_before read back as %v", e)
	}
}

// Remove deletes an entry only while it still holds the hash that was staged:
// a Merge that landed between Load and Remove survives. A path that merely
// extends a staged one survives too. The file goes once nothing is left.
func TestRemoveDeletesOnlyEntriesStillAtTheStagedHash(t *testing.T) {
	dir := t.TempDir()
	recMerge(t, dir,
		recE(t, "dev-util/foo/Manifest", recPkg, recSHA1),
		recE(t, "dev-util/foo/Manifest.orig", recPkg, recSHA1),
		recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA1),
		recEntry(t, map[string]any{"path": "dev-util/foo/foo-1.0.ebuild", "package": recPkg, "deleted": true}),
	)
	// Read by the stager, then overtaken by a newer Apply.
	recMerge(t, dir, recE(t, "dev-util/foo/foo-1.1.ebuild", recPkg, recSHA2))

	staged := map[string]string{
		"dev-util/foo/Manifest":       recSHA1,
		"dev-util/foo/foo-1.1.ebuild": recSHA1,
		"dev-util/foo/foo-1.0.ebuild": "",
	}
	if err := written.Remove(dir, staged); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	got := recLoad(t, dir)
	if want := []string{"dev-util/foo/Manifest.orig", "dev-util/foo/foo-1.1.ebuild"}; !slices.Equal(recKeys(got), want) {
		t.Fatalf("after Remove the record holds %q, want %q", recKeys(got), want)
	}
	if got["dev-util/foo/foo-1.1.ebuild"]["sha256"] != recSHA2 {
		t.Errorf("the newer Apply's entry changed: %v", got["dev-util/foo/foo-1.1.ebuild"])
	}

	if err := written.Remove(dir, map[string]string{"dev-util/foo/Manifest.orig": recSHA1, "dev-util/foo/foo-1.1.ebuild": recSHA2}); err != nil {
		t.Fatalf("Remove of the rest: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, recFile)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the empty record file was kept: stat error %v", err)
	}
	if got := recLoad(t, dir); len(got) != 0 {
		t.Errorf("Load after the last Remove = %q, want empty", recKeys(got))
	}
}
