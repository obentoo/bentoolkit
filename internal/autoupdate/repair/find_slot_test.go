package repair

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// TestFindBundleSlottedKeyUsesSafeStagingDir: a bundle written for a slotted
// key sits under the directory validate.StagedTreePath names (":slot" written
// as ".slot"), FindBundle finds it by the key the operator types, and
// ListBundles spells it back as that key.
func TestFindBundleSlottedKeyUsesSafeStagingDir(t *testing.T) {
	staging := t.TempDir()
	keys := []string{"net-libs/nodejs:26", "net-libs/webkit-gtk:4.1", "net-libs/webkit-gtk:6", "app-editors/zed@stable"}
	for _, key := range keys {
		root, err := validate.StagedTreePath(staging, key, "26.14.0")
		if err != nil {
			t.Fatalf("StagedTreePath(%q): %v", key, err)
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			t.Fatal(err)
		}
		b := Bundle{Schema: SchemaVersion, Package: key, CurrentVersion: "1", Candidate: "26.14.0",
			Stage: "gate:compile", StagedRoot: root, EbuildPath: filepath.Join(root, "x.ebuild"), Created: t0}
		if err := WriteBundle(b); err != nil {
			t.Fatalf("WriteBundle(%s): %v", key, err)
		}
	}
	for _, key := range keys {
		b, _, err := FindBundle(staging, key)
		if err != nil || b.Package != key {
			t.Errorf("FindBundle(%q) = %q, %v; want its own bundle", key, b.Package, err)
		}
	}
	got, err := ListBundles(staging)
	if err != nil {
		t.Fatal(err)
	}
	want := slices.Sorted(slices.Values(keys))
	if !slices.Equal(got, want) {
		t.Errorf("ListBundles = %v, want %v", got, want)
	}
}

// TestListBundlesSkipsLegacyColonDir: a tree staged by 0.50.3 or older under
// "<package>:<slot>" is not offered, because FindBundle no longer looks there.
func TestListBundlesSkipsLegacyColonDir(t *testing.T) {
	staging := t.TempDir()
	root := filepath.Join(staging, "net-libs", "nodejs:26", "26.14.0")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	b := Bundle{Schema: SchemaVersion, Package: "net-libs/nodejs:26", CurrentVersion: "1", Candidate: "26.14.0",
		Stage: "gate:compile", StagedRoot: root, EbuildPath: filepath.Join(root, "x.ebuild"), Created: t0}
	if err := WriteBundle(b); err != nil {
		t.Fatal(err)
	}
	got, err := ListBundles(staging)
	if err != nil || len(got) != 0 {
		t.Errorf("ListBundles = %v, %v; want no package for the legacy directory", got, err)
	}
}
