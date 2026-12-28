package cargocrates

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"slices"
	"testing"
)

func crateArchive(t *testing.T, files map[string]string) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for name, body := range files {
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return &buf
}

func TestCrateRustVersion(t *testing.T) {
	for _, tt := range []struct {
		name  string
		files map[string]string
		want  string
		ok    bool
		err   bool
	}{
		{"short", map[string]string{"a-1.0.0/Cargo.toml": "[package]\nrust-version = \"1.95\"\n"}, "1.95.0", true, false},
		{"full", map[string]string{"a-1.0.0/Cargo.toml": "[package]\nrust-version = \"1.95.1\"\n"}, "1.95.1", true, false},
		{"none", map[string]string{"a-1.0.0/Cargo.toml": "[package]\nname = \"a\"\n"}, "", false, false},
		{"inherited", map[string]string{"a-1.0.0/Cargo.toml": "[package]\nrust-version.workspace = true\n"}, "", false, false},
		{"only a nested manifest", map[string]string{"a-1.0.0/sub/Cargo.toml": "[package]\nrust-version = \"1.99\"\n"}, "", false, true},
		{"malformed", map[string]string{"a-1.0.0/Cargo.toml": "[["}, "", false, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v, ok, err := CrateRustVersion(crateArchive(t, tt.files), "a-1.0.0")
			if ok != tt.ok || (err != nil) != tt.err || ok && v.String() != tt.want {
				t.Fatalf("got %s %v %v, want %s %v err=%v", v, ok, err, tt.want, tt.ok, tt.err)
			}
		})
	}
	if _, _, err := CrateRustVersion(bytes.NewBufferString("not gzip"), "a-1.0.0"); err == nil {
		t.Fatal("a file that is no archive was read")
	}
}

func TestEbuildRustMin(t *testing.T) {
	for _, tt := range []struct {
		name, ebuild, want string
		declared, ok       bool
	}{
		{"quoted", `RUST_MIN_VER="1.89.0"`, "1.89.0", true, true},
		{"commented value", `RUST_MIN_VER=1.89 # edition 2024`, "1.89.0", true, true},
		{"absent", "# RUST_MIN_VER=\"1.2.3\"\ninherit cargo", "0.0.0", false, true},
		{"expression", `RUST_MIN_VER="${FOO}"`, "0.0.0", true, false},
		{"twice", "RUST_MIN_VER=1.89\n\tRUST_MIN_VER=1.90", "0.0.0", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			v, declared, ok := EbuildRustMin([]byte(tt.ebuild))
			if v.String() != tt.want || declared != tt.declared || ok != tt.ok {
				t.Fatalf("got %s %v %v", v, declared, ok)
			}
		})
	}
	if v, ok := EclassRustMin([]byte("x\n_CARGO_ECLASS_RUST_MIN_VER=\"1.71.1\"\n")); !ok || v.String() != "1.71.1" {
		t.Fatalf("eclass default = %s %v", v, ok)
	}
	if _, ok := EclassRustMin([]byte("inherit rust")); ok {
		t.Fatal("an eclass without a default gave one")
	}
}

func TestRustVersionLess(t *testing.T) {
	for _, tt := range []struct {
		a, b string
		want bool
	}{{"1.89", "1.95", true}, {"1.100", "1.95", false}, {"1.95", "1.95.0", false}, {"1.95.0", "1.95.1", true}} {
		a, _ := ParseRustVersion(tt.a)
		b, _ := ParseRustVersion(tt.b)
		if a.Less(b) != tt.want {
			t.Errorf("%s < %s = %v", tt.a, tt.b, !tt.want)
		}
	}
}

func TestBuiltOnLinux(t *testing.T) {
	for crate, want := range map[string]bool{
		"windows-sys-0.61.0": false, "windows_x86_64_msvc-0.52.6": false, "winapi-0.3.9": false, "wasip2-1.0.0": false,
		"wit-bindgen-0.51.0": false, "objc2-foundation-0.3.0": false, "serde-1.0.0": true, "winnow-1.0.1": true, "wasm-encoder-0.2.0": true,
	} {
		if BuiltOnLinux(crate) != want {
			t.Errorf("BuiltOnLinux(%s) = %v", crate, !want)
		}
	}
}

func TestOrphans(t *testing.T) {
	e := Ebuild{Crates: []string{"syn-1.0.109", "syn-2.0.1", "rand-0.8.5", "gone-1.0.0"}}
	lock := Lock{Registry: []string{"syn-2.0.9", "rand-0.9.0"}}
	other := Lock{Registry: []string{"syn-1.0.100", "rand-0.8.9"}}
	if got := Orphans(e, lock, []Lock{other}); !slices.Equal(got, []string{"syn-1.0.109", "rand-0.8.5"}) {
		t.Fatalf("orphans = %v", got)
	}
	if got := Orphans(e, lock, nil); len(got) != 0 {
		t.Fatalf("orphans without a second lock = %v", got)
	}
}
