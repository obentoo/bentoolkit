package validate

import (
	"archive/zip"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// writeCargoZip covers the readers through the zip path; the applier's gate
// tests cover them through tar.
func writeCargoZip(t *testing.T, members ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "foo-1.0.zip")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	w := zip.NewWriter(f)
	for _, m := range members {
		e, err := w.Create(m)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fmt.Fprintf(e, "# %s", m); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCargoLocksShallowestFirst(t *testing.T) {
	members := []string{"foo/Cargo.lock.orig", "foo/a/b/Cargo.lock", "foo/Cargo.lock", "foo/MyCargo.lock"}
	locks, err := CargoLocks(t.Context(), writeCargoZip(t, members...))
	if err != nil {
		t.Fatal(err)
	}
	want := []CargoLock{{"foo/Cargo.lock", []byte("# foo/Cargo.lock")}, {"foo/a/b/Cargo.lock", []byte("# foo/a/b/Cargo.lock")}}
	if !reflect.DeepEqual(locks, want) {
		t.Fatalf("locks = %q, want %q", locks, want)
	}
}

func TestCargoLocksCapped(t *testing.T) {
	var members []string
	for i := range maxCargoLocks + 5 {
		members = append(members, fmt.Sprintf("foo/example%d/Cargo.lock", i))
	}
	locks, err := CargoLocks(t.Context(), writeCargoZip(t, append(members, "foo/Cargo.lock")...))
	if err != nil {
		t.Fatal(err)
	}
	if len(locks) != maxCargoLocks || locks[0].Member != "foo/Cargo.lock" {
		t.Fatalf("read %d locks, first %s; want %d with the root one first", len(locks), locks[0].Member, maxCargoLocks)
	}
}

func TestCargoReadersRefuseABrokenArchive(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foo-1.0.tar.gz")
	if err := os.WriteFile(path, []byte("not an archive"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := CargoLocks(t.Context(), path); err == nil {
		t.Error("CargoLocks read a broken archive as one holding no lock")
	}
	if err := VisitArchiveNames(t.Context(), path, func(string) {}); err == nil {
		t.Error("VisitArchiveNames read a broken archive")
	}
}

func TestVisitArchiveNames(t *testing.T) {
	want := []string{"gentoo/a-1.0.0/x", "README"}
	var got []string
	err := VisitArchiveNames(t.Context(), writeCargoZip(t, want...), func(name string) { got = append(got, name) })
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatalf("names = %v, %v, want %v", got, err, want)
	}
}
