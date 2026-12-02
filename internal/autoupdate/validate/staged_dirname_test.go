package validate

import (
	"path/filepath"
	"regexp"
	"testing"
)

// ruleSafeName is the alphabet llm.CheckAgentDir accepts, minus '/'.
var ruleSafeName = regexp.MustCompile(`^[A-Za-z0-9._+@-]+$`)

// TestStagedPackageDirRoundTrip: every key shape maps to a directory name a
// permission rule can carry, and back to the same key.
func TestStagedPackageDirRoundTrip(t *testing.T) {
	cases := []struct{ key, dir string }{
		{"app-misc/hello", "hello"},
		{"net-libs/nodejs:26", "nodejs.26"},
		{"net-libs/webkit-gtk:4.1", "webkit-gtk.4.1"},
		{"app-editors/zed@stable", "zed@stable"},
		{"net-libs/webkit-gtk:4.1@lts", "webkit-gtk.4.1@lts"},
		{"dev-libs/libsigc++:2", "libsigc++.2"},
		{"app-office/libreoffice@v.27", "libreoffice@v.27"},
	}
	for _, c := range cases {
		got, err := StagedPackageDir("/s", c.key)
		if err != nil {
			t.Fatalf("StagedPackageDir(%q): %v", c.key, err)
		}
		if want := filepath.Join("/s", filepath.Dir(c.key), c.dir); got != want {
			t.Errorf("StagedPackageDir(%q) = %s, want %s", c.key, got, want)
		}
		if !ruleSafeName.MatchString(c.dir) {
			t.Errorf("directory name %q for %q is outside the permission-rule alphabet", c.dir, c.key)
		}
		back, ok := StagedKeyFromDir(filepath.Dir(c.key), filepath.Base(got))
		if !ok || back != c.key {
			t.Errorf("StagedKeyFromDir(%s) = %q, %v; want %q", got, back, ok, c.key)
		}
	}
}

// TestStagedPackageDirRefusesDottedName: a '.' in the package name would make
// "foo.bar" and "foo:bar" share one directory.
func TestStagedPackageDirRefusesDottedName(t *testing.T) {
	if _, err := StagedPackageDir("/s", "app-misc/foo.bar"); err == nil {
		t.Error("StagedPackageDir accepted a package name containing '.'")
	}
	if _, err := StagedTreePath("/s", "app-misc/foo.bar:1", "1.0"); err == nil {
		t.Error("StagedTreePath accepted a package name containing '.'")
	}
}

// TestStagedKeyFromDirRejectsLegacyColon: the pre-fix layout is not read back.
func TestStagedKeyFromDirRejectsLegacyColon(t *testing.T) {
	if key, ok := StagedKeyFromDir("net-libs", "nodejs:26"); ok {
		t.Errorf("StagedKeyFromDir accepted the legacy name as %q", key)
	}
}
