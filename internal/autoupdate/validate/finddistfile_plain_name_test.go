package validate

import (
	"strings"
	"testing"
)

// TestFindDistfile_ThePlainReleaseNameWins: the pairs the 2026-12-13 run
// declined with "cannot tell which of 2 distfiles". A docs tarball beside the
// release, and a prebuilt binary with no archive extension, are not the
// release's source.
func TestFindDistfile_ThePlainReleaseNameWins(t *testing.T) {
	cases := []struct {
		desc, version string
		names         []string
		want          string
	}{
		{"wireplumber: a docs tarball", "0.5.21", []string{"wireplumber-0.5.21-docs.tar.xz", "wireplumber-0.5.21.tar.bz2"}, "wireplumber-0.5.21.tar.bz2"},
		{"scrcpy: a prebuilt server with no extension", "5.1", []string{"scrcpy-5.1.tar.gz", "scrcpy-server-v5.1"}, "scrcpy-5.1.tar.gz"},
		{"lua-language-server: a submodules zip", "3.19.4", []string{"lua-language-server-3.19.4-submodules.zip", "lua-language-server-3.19.4.tar.gz"}, "lua-language-server-3.19.4.tar.gz"},
		{"a revision is not in the name", "1.0-r1", []string{"m-1.0.zip", "m-1.0-docs.zip"}, "m-1.0.zip"},
		{"an underscore spelling", "1.93.0", []string{"boost_1_93_0.tar.bz2", "boost_1_93_0-docs.tar.bz2"}, "boost_1_93_0.tar.bz2"},
		{"trufflehog: a vendor bundle still loses", "3.97.6", []string{"trufflehog-3.97.6-vendor.tar.xz", "trufflehog-3.97.6.tar.gz"}, "trufflehog-3.97.6.tar.gz"},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			pkgDir, distdir := s089vFixture(t, c.names, c.names)
			s089vChosen(t, pkgDir, distdir, c.version, c.want)
		})
	}
}

// TestFindDistfile_TwoPlainNamesStayAmbiguous: the plain-name rule decides only
// when exactly one name has that shape; two packages' archives of the same
// version, or two suffixed archives, are still declined by name.
func TestFindDistfile_TwoPlainNamesStayAmbiguous(t *testing.T) {
	for _, names := range [][]string{
		{"a-1.0.tar.gz", "b-1.0.tar.gz"},
		{"m-1.0-docs.tar.gz", "m-1.0-extras.tar.gz"},
		{"m-server-v1.0", "m-client-v1.0"},
	} {
		t.Run(strings.Join(names, "+"), func(t *testing.T) {
			pkgDir, distdir := s089vFixture(t, names, names)
			got, err := findDistfile(pkgDir, distdir, "1.0")
			if err == nil || !strings.Contains(err.Error(), "cannot tell which of 2 distfiles") {
				t.Errorf("findDistfile = %q, %v; want the ambiguity refusal", got, err)
			}
		})
	}
}

func TestHasArchiveExtension(t *testing.T) {
	for name, want := range map[string]bool{
		"m-1.0.tar.gz": true, "m-1.0.TGZ": true, "m-1.0.zip": true, "m-1.0.tar.zst": true,
		"m-1.0-x86_64.AppImage": true, "m-1.0.deb": true,
		"scrcpy-server-v5.1": false, "m-1.0.bin": false, "m-1.0": false,
	} {
		if got := hasArchiveExtension(name); got != want {
			t.Errorf("hasArchiveExtension(%q) = %v, want %v", name, got, want)
		}
	}
}
