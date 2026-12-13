package validate

import (
	"archive/zip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// buildZip writes a zip archive holding the given member→content pairs, in
// the given order, and returns its path. name is the file name, so a test can
// give it the extension the real distfile had.
func buildZip(t *testing.T, name string, members [][2]string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	f, err := os.Create(path)
	if err != nil {
		t.Fatalf("creating fixture: %v", err)
	}
	defer func() { _ = f.Close() }()
	zw := zip.NewWriter(f)
	for _, m := range members {
		w, err := zw.Create(m[0])
		if err != nil {
			t.Fatalf("adding %q: %v", m[0], err)
		}
		if _, err := w.Write([]byte(m[1])); err != nil {
			t.Fatalf("writing %q: %v", m[0], err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("closing zip: %v", err)
	}
	return path
}

// TestListArchiveMembers_Zip: lua-language-server-3.19.4-submodules.zip was
// handed to tar on 2026-12-13 and the option gate SKIPPED with "This does not
// look like a tar archive".
func TestListArchiveMembers_Zip(t *testing.T) {
	archive := buildZip(t, "lua-language-server-3.19.4-submodules.zip", [][2]string{
		{"proj-1.0/", ""},
		{"proj-1.0/meson.build", "project('proj')\n"},
		{"proj-1.0/meson.options", "option('aalib')\n"},
		{"proj-1.0/src/main.c", "int main(void){return 0;}\n"},
	})
	got, err := listArchiveMembers(context.Background(), archive)
	if err != nil {
		t.Fatalf("listArchiveMembers: %v", err)
	}
	for _, want := range []string{"proj-1.0/meson.build", "proj-1.0/meson.options"} {
		if !slices.Contains(got, want) {
			t.Errorf("member %q missing from listing %v", want, got)
		}
	}
	if slices.Contains(got, "proj-1.0/src/main.c") {
		t.Errorf("listing %v keeps a member no gate reads", got)
	}
}

func TestExtractArchiveMember_Zip(t *testing.T) {
	archive := buildZip(t, "m-1.0.zip", [][2]string{
		{"proj-1.0/meson.build", "project('proj')\n"},
		{"proj-1.0/meson.options", "option('aalib')\n"},
	})
	got, err := extractArchiveMember(context.Background(), archive, "proj-1.0/meson.options")
	if err != nil {
		t.Fatalf("extractArchiveMember: %v", err)
	}
	if string(got) != "option('aalib')\n" {
		t.Errorf("extracted %q", got)
	}
	if _, err := extractArchiveMember(context.Background(), archive, "proj-1.0/absent"); err == nil ||
		!strings.Contains(err.Error(), archive) {
		t.Errorf("a missing member returned %v; want an error naming the archive", err)
	}
}

func TestExtractArchiveMember_ZipCapsTheBytesRead(t *testing.T) {
	archive := buildZip(t, "m-1.0.zip", [][2]string{{"proj-1.0/meson.options", strings.Repeat("x", 5<<20)}})
	_, err := extractArchiveMember(context.Background(), archive, "proj-1.0/meson.options")
	if !errors.Is(err, ErrArchiveTooLarge) {
		t.Errorf("err = %v; want ErrArchiveTooLarge", err)
	}
}

// TestZipArchive_TraversalNamesAreNeverRead: nothing is written to disk, but
// a name that climbs out of the tree is not a member of the release either.
func TestZipArchive_TraversalNamesAreNeverRead(t *testing.T) {
	archive := buildZip(t, "m-1.0.zip", [][2]string{
		{"proj-1.0/meson.build", "project('proj')\n"},
		{"../meson.options", "option('evil')\n"},
		{"/abs/meson.options", "option('evil')\n"},
	})
	got, err := listArchiveMembers(context.Background(), archive)
	if err != nil {
		t.Fatalf("listArchiveMembers: %v", err)
	}
	for _, bad := range []string{"../meson.options", "/abs/meson.options"} {
		if slices.Contains(got, bad) {
			t.Errorf("listing %v keeps %q", got, bad)
		}
		if _, err := extractArchiveMember(context.Background(), archive, bad); err == nil {
			t.Errorf("extracting %q succeeded", bad)
		}
	}
}

func TestZipArchive_TheGatesReadIt(t *testing.T) {
	meson := buildZip(t, "m-1.0.zip", [][2]string{
		{"m-1.0/meson.build", "project('m')\n"},
		{"m-1.0/meson.options", "option('gl', type: 'boolean')\n"},
	})
	if system, err := ArchiveBuildSystem(context.Background(), meson); err != nil || system != "meson" {
		t.Errorf("ArchiveBuildSystem = %q, %v; want meson", system, err)
	}
	declared, err := OptionsFromArchive(context.Background(), meson)
	if err != nil || len(declared.Root) != 1 || declared.Root[0].Name != "gl" {
		t.Errorf("OptionsFromArchive = %+v, %v; want the gl option", declared, err)
	}

	cmake := buildZip(t, "c-1.0.zip", [][2]string{
		{"c-1.0/CMakeLists.txt", "option(WITH_GL \"gl\" ON)\n"},
		{"c-1.0/cmake/extra.cmake", "option(WITH_VK \"vk\" OFF)\n"},
	})
	declared, err = OptionsFromArchive(context.Background(), cmake)
	if err != nil {
		t.Fatalf("OptionsFromArchive(cmake zip): %v", err)
	}
	var names []string
	for _, o := range declared.Root {
		names = append(names, o.Name)
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"WITH_GL", "WITH_VK"}) {
		t.Errorf("CMake options %v; want WITH_GL and WITH_VK", names)
	}
}
