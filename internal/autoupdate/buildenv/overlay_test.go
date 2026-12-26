package buildenv

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const vul = "dev-util/vulkan-utility-libraries-1.4.372"

// hostOverlay is this host's overlay as a maintainer has it: a git checkout
// with its own tooling beside the repository.
func hostOverlay(t *testing.T) Overlay {
	t.Helper()
	root := filepath.Join(t.TempDir(), "bentoo")
	for name, body := range map[string]string{
		"profiles/repo_name":                        "bentoo\n",
		"metadata/layout.conf":                      "masters = gentoo\n",
		"dev-util/vulkan-utility-libraries/a.build": "EAPI=8\n",
		".git/objects/pack":                         "history",
		".autoupdate/packages.toml":                 "[meta]\n",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return Overlay{Name: "bentoo", Root: root}
}

// media-libs/vulkan-layers on 2026-12-25: it needs a vulkan-utility-libraries
// published ten days after the ISO's trees were pinned, so the resolve failed
// on every run although the overlay held the ebuild.
func TestPrepare_ADependencyNewerThanTheImageComesFromThisHostsOverlay(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer = hostOverlay(t), vul
	s := NewSession(f)
	if _, err := f.prepare(t, s, "staged"); err != nil {
		t.Fatalf("the environment was refused: %v\nemerge ran: %q", err, f.emerges)
	}
	if want := []string{"install", "pretend", "install with overlay"}; !slices.Equal(f.emerges, want) {
		t.Errorf("emerge ran %q, want %q", f.emerges, want)
	}
	location := overlayDir + f.overlay.Root
	if want := "[bentoo]\nlocation = " + location + "\n"; f.read(overlayConf) != want {
		t.Errorf("%s = %q, want %q", overlayConf, f.read(overlayConf), want)
	}
	if _, err := os.Stat(filepath.Join(f.root, location, "dev-util/vulkan-utility-libraries/a.build")); err != nil {
		t.Errorf("the overlay was registered but not sent: %v", err)
	}
	for _, private := range []string{".git", ".autoupdate"} {
		if _, err := os.Stat(filepath.Join(f.root, location, private)); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s was sent (%v): Portage reads nothing in it", private, err)
		}
	}
	if !strings.HasSuffix(s.Identity(), "with this host's bentoo") {
		t.Errorf("identity = %q, want it to say whose overlay the build read", s.Identity())
	}
}

// The image's own trees are what its binary packages were built from, so they
// stay in use while they are enough, and when no tree would help.
func TestPrepare_TheImagesOwnTreesStayWhileTheyResolve(t *testing.T) {
	for name, tc := range map[string]struct {
		broken  string
		emerges []string
	}{
		"everything installs":         {emerges: []string{"install"}},
		"a dependency fails to build": {broken: "dev-libs/broken-1", emerges: []string{"install", "pretend"}},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakePortage(t)
			f.overlay, f.broken = hostOverlay(t), tc.broken
			s := NewSession(f)
			_, err := f.prepare(t, s, "staged")
			if (err != nil) != (tc.broken != "") {
				t.Fatalf("err = %v", err)
			}
			if !slices.Equal(f.emerges, tc.emerges) {
				t.Errorf("emerge ran %q, want %q", f.emerges, tc.emerges)
			}
			if f.read(overlayConf) != "" || s.Identity() != "fake-image" {
				t.Errorf("this host's overlay stands in for the image's (identity %q)", s.Identity())
			}
		})
	}
}

// The overlay does not hold a coupled partner either, so the partner is still
// left out, now of a resolve that reads the overlay.
func TestPrepare_APartnerIsLeftOutWithThisHostsOverlayToo(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer, f.build = hostOverlay(t), vul, []string{clc}
	missing, err := f.prepare(t, NewSession(f), "staged", clc)
	if err != nil || !slices.Equal(missing, []string{clc}) {
		t.Fatalf("missing = %v, err = %v; want %s\nemerge ran: %q", missing, err, clc, f.emerges)
	}
	if last := f.emerges[len(f.emerges)-1]; last != "install with overlay provided="+clc {
		t.Errorf("the last emerge was %q", last)
	}
}

// What nobody holds is still missing, and the error is the one of the resolve
// that read this host's overlay.
func TestPrepare_ADependencyNoTreeHoldsIsReported(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer, f.lacks = hostOverlay(t), vul, ">=x11-libs/libdrm-9"
	_, err := f.prepare(t, NewSession(f), "staged")
	if !errors.Is(err, ErrEnvironment) || !strings.Contains(err.Error(), f.lacks) || !strings.Contains(err.Error(), "with this host's bentoo") {
		t.Errorf("err = %v, want ErrEnvironment naming %s and the overlay it was looked for in", err, f.lacks)
	}
}

// An overlay that cannot be read is the environment's failure, not the bump's.
func TestPrepare_AnUnreadableOverlayWaits(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer = Overlay{Name: "bentoo", Root: filepath.Join(t.TempDir(), "absent")}, vul
	if _, err := f.prepare(t, NewSession(f), "staged"); !errors.Is(err, ErrEnvironment) || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want ErrEnvironment naming the overlay that is not there", err)
	}
}

// An overlay kept where the image has its own copy (/var/db/repos/bentoo) must
// not be merged into that copy, nor one candidate's overlay into the next one's:
// a version this host dropped would still be there to resolve with.
func TestPrepare_ThisHostsOverlayIsMergedIntoNothing(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer = hostOverlay(t), vul
	const pkgDir = "dev-util/vulkan-utility-libraries"
	dropped := filepath.Join(f.overlay.Root, pkgDir, "dropped.build")
	images := filepath.Join(f.root, f.overlay.Root, pkgDir, "image.build")
	for _, path := range []string{dropped, images} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("EAPI=8\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s := NewSession(f)
	if _, err := f.prepare(t, s, "first"); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(dropped); err != nil {
		t.Fatal(err)
	}
	if _, err := f.prepare(t, s, "second"); err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{
		filepath.Dir(images): "image.build",
		filepath.Join(f.root, overlayDir, f.overlay.Root, pkgDir): "a.build",
	} {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || entries[0].Name() != want {
			t.Errorf("%s holds %v (%v), want only %s", dir, entries, err, want)
		}
	}
}

// The next candidate starts from the image's trees again.
func TestPrepare_ThisHostsOverlayIsForOneCandidate(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer = hostOverlay(t), vul
	s := NewSession(f)
	if _, err := f.prepare(t, s, "first"); err != nil {
		t.Fatal(err)
	}
	f.newer = ""
	if _, err := f.prepare(t, s, "second"); err != nil {
		t.Fatal(err)
	}
	if last := f.emerges[len(f.emerges)-1]; last != "install" || s.Identity() != "fake-image" {
		t.Errorf("the second candidate's emerge was %q in %q, want the image's own trees", last, s.Identity())
	}
}

// dev-util/mdds-4.1.0 on 2026-12-25: the overlay masks the line it belongs to
// by hand, so the environment refused the very candidate it was to prove.
func TestPrepare_TheCandidatesOwnMaskIsLifted(t *testing.T) {
	f := newFakePortage(t)
	f.unmask = []string{">=dev-util/mdds-4", ">=dev-libs/libixion-0.21"}
	if err := os.MkdirAll(f.root+filepath.Dir(unmaskDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.root+unmaskDir, []byte("sys-libs/own\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s := NewSession(f)
	if _, err := f.prepare(t, s, "staged"); err != nil {
		t.Fatal(err)
	}
	if got, want := f.read(unmaskDir+"/bentoolkit"), strings.Join(f.unmask, "\n")+"\n"; got != want {
		t.Errorf("unmasked %q, want %q", got, want)
	}
	if got := f.read(unmaskDir + "/image"); got != "sys-libs/own\n" {
		t.Errorf("the image's own entries = %q, want them kept beside ours", got)
	}

	f.unmask = nil
	if _, err := f.prepare(t, s, "next"); err != nil {
		t.Fatal(err)
	}
	if got := f.read(unmaskDir + "/bentoolkit"); got != "" {
		t.Errorf("the next candidate still resolves with %q unmasked", got)
	}
}
