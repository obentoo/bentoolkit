package validate

import (
	"path/filepath"
	"strings"
	"testing"
)

// TestFindDistfile_TheReleaseArchiveWinsOverItsBundles: the shapes the
// 2026-11-13 run declined. A vendored or crates bundle beside the release is
// not the release, and of per-architecture builds the host's is read.
func TestFindDistfile_TheReleaseArchiveWinsOverItsBundles(t *testing.T) {
	cases := []struct {
		desc, version string
		names         []string
		want          string
	}{
		{"trufflehog: a vendor bundle", "3.97.6", []string{"trufflehog-3.97.6-vendor.tar.xz", "trufflehog-3.97.6.tar.gz"}, "trufflehog-3.97.6.tar.gz"},
		{"codex: a crates bundle", "0.169.0", []string{"codex-0.169.0.tar.gz", "codex-rust-v0.169.0-crates.tar.xz"}, "codex-0.169.0.tar.gz"},
		{"a single .crate beside the release", "1.2.0", []string{"m-1.2.0.tar.gz", "m-1.2.0.crate"}, "m-1.2.0.tar.gz"},
		{"parallel: a detached signature", "20261122", []string{"parallel-20261122.tar.bz2", "parallel-20261122.tar.bz2.sig"}, "parallel-20261122.tar.bz2"},
		{"an armored signature", "2.0", []string{"m-2.0.tar.xz.asc", "m-2.0.tar.xz"}, "m-2.0.tar.xz"},
		{"amd-debug-tools: a PEP 740 provenance", "0.3.1", []string{"amd_debug_tools-0.3.1.tar.gz", "amd_debug_tools-0.3.1.tar.gz.provenance"}, "amd_debug_tools-0.3.1.tar.gz"},
		{"wireshark: a clear-signed signatures.txt", "5.0.0", []string{"wireshark-5.0.0-signatures.txt", "wireshark-5.0.0.tar.xz"}, "wireshark-5.0.0.tar.xz"},
		{"a checksums.txt list", "2.0", []string{"m-2.0.tar.gz", "m-2.0-checksums.txt"}, "m-2.0.tar.gz"},
		{"a SHA256SUMS list", "2.0", []string{"m-2.0-SHA256SUMS", "m-2.0.tar.gz"}, "m-2.0.tar.gz"},
		{"a Sigstore bundle", "2.0", []string{"m-2.0.tar.gz.sigstore.json", "m-2.0.tar.gz"}, "m-2.0.tar.gz"},
		{"a bare Sigstore bundle", "2.0", []string{"m-2.0.tar.gz", "m-2.0.tar.gz.sigstore"}, "m-2.0.tar.gz"},
		{"an in-toto statement", "2.0", []string{"m-2.0.tar.gz", "m-2.0.intoto.jsonl"}, "m-2.0.tar.gz"},
		{"a cosign certificate", "2.0", []string{"m-2.0.tar.gz.pem", "m-2.0.tar.gz"}, "m-2.0.tar.gz"},
		{"a certificate beside a binary", "2.0", []string{"m-2.0-x86_64.AppImage", "m-2.0-x86_64.AppImage.crt"}, "m-2.0-x86_64.AppImage"},
		{"localai: a node_modules bundle named after its own version", "5.1.0", []string{"LocalAI-v5.1.0-source.tar.gz", "localai-5.1.0-vendor.tar.xz", "localai-react-ui-node_modules-5.1.0.tar.xz", "protoc-gen-go-grpc-1.4.0-vendor.tar.xz"}, "LocalAI-v5.1.0-source.tar.gz"},
	}
	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			pkgDir, distdir := s089vFixture(t, c.names, c.names)
			s089vChosen(t, pkgDir, distdir, c.version, c.want)
		})
	}
}

func TestMainArchive_TheHostArchitectureWins(t *testing.T) {
	names := []string{"dart-3.13.3-amd64.zip", "dart-3.13.3-arm64.zip"}
	for goarch, want := range map[string]string{"amd64": "dart-3.13.3-amd64.zip", "arm64": "dart-3.13.3-arm64.zip"} {
		if got, ok := mainArchive(names, "3.13.3", "", goarch); !ok || got != want {
			t.Errorf("mainArchive(%s) = %q, %v; want %q", goarch, got, ok, want)
		}
	}
	if got, ok := mainArchive(names, "3.13.3", "", "riscv64"); ok {
		t.Errorf("no build for riscv64, yet %q was picked", got)
	}
	if got, ok := mainArchive([]string{"m-1.0-docs.tar.gz", "m-1.0-extras.tar.gz"}, "1.0", "", "amd64"); ok {
		t.Errorf("two primary archives and no architecture to tell them apart, yet %q was picked", got)
	}
}

// TestFindDistfile_OnlyBundlesPresentSaysTheReleaseIsMissing: mesa's case —
// what is on disk is crates of other versions, and the refusal says the
// release's own archive is missing rather than that it could not choose.
func TestFindDistfile_OnlyBundlesPresentSaysTheReleaseIsMissing(t *testing.T) {
	present := []string{"paste-1.0.14.crate", "syn-2.0.87.crate"}
	pkgDir, distdir := s089vFixture(t, append([]string{"mesa-26.3.0_pre20260821.tar.gz"}, present...), present)
	_, err := findDistfile(pkgDir, distdir, "26.3.0_pre20260821")
	if err == nil || !strings.Contains(err.Error(), "this release's own archive is not on disk") {
		t.Errorf("err = %v; want a refusal saying the release's archive is missing", err)
	}
}

// TestFindDistfile_AnUpstreamSpellingOfTheSuffixIsThisVersion: mesa publishes
// 27.0.0_pre20261112 as mesa-27.0.0-pre20261112.tar.gz.
func TestFindDistfile_AnUpstreamSpellingOfTheSuffixIsThisVersion(t *testing.T) {
	for _, name := range []string{"mesa-27.0.0-pre20261112.tar.gz", "mesa-27.0.0.pre20261112.tar.gz", "mesa-27.0.0pre20261112.tar.gz"} {
		t.Run(name, func(t *testing.T) {
			names := []string{name, "paste-1.0.14.crate", "syn-2.0.87.crate"}
			pkgDir, distdir := s089vFixture(t, names, names)
			s089vChosen(t, pkgDir, distdir, "27.0.0_pre20261112", name)
		})
	}
	names := []string{"mesa-27.0.0-pre20261111.tar.gz", "syn-2.0.87.crate"}
	pkgDir, distdir := s089vFixture(t, names, names)
	if got, err := findDistfile(pkgDir, distdir, "27.0.0_pre20261112"); err == nil {
		t.Errorf("another snapshot's archive %q was read as 27.0.0_pre20261112", got)
	}
}

// TestFindDistfile_OnlyASignaturePresentSaysTheReleaseIsMissing: a signature
// alone on disk is not the release, so the shortcut for a single present name
// must not read it.
func TestFindDistfile_OnlyASignaturePresentSaysTheReleaseIsMissing(t *testing.T) {
	present := []string{"parallel-20261122.tar.bz2.sig"}
	pkgDir, distdir := s089vFixture(t, append([]string{"parallel-20261122.tar.bz2"}, present...), present)
	_, err := findDistfile(pkgDir, distdir, "20261122")
	if err == nil || !strings.Contains(err.Error(), "no distfile") {
		t.Errorf("err = %v; want a refusal saying no archive is present", err)
	}
}

// TestIsSignatureDistfile_ACertificateCanBeTheRelease: a .pem or .crt is set
// aside only when it follows another extension, because a CA bundle's own
// archive can be a bare cacert.pem.
func TestIsSignatureDistfile_ACertificateCanBeTheRelease(t *testing.T) {
	for name, want := range map[string]bool{
		"cacert-2026-11-01.pem":   false,
		"root.crt":                false,
		"cacert-2026.11.01.pem":   false,
		"m-1.0.tar.gz.pem":        true,
		"m-1.0.tar.gz.crt":        true,
		"m-1.0.tar.gz.provenance": true,
		"m-1.0.tar.gz":            false,
		"m-1.0-signatures.txt":    true,
		"m-1.0-checksums.txt":     true,
		"SHA512SUMS":              true,
		"words-1.0.txt":           false,
	} {
		if got := isSignatureDistfile(name); got != want {
			t.Errorf("isSignatureDistfile(%q) = %v, want %v", name, got, want)
		}
	}
}

// TestIsBundledDistfile_MarkerNeedsABoundary: a marker is a bundle only when an
// extension or a version follows it, so a project whose own name merely
// contains the word is still read as the release.
func TestIsBundledDistfile_MarkerNeedsABoundary(t *testing.T) {
	for name, want := range map[string]bool{
		"localai-react-ui-node_modules-5.1.0.tar.xz": true,
		"trufflehog-3.97.6-vendor.tar.xz":            true,
		"m-1.0-deps-2.tar.gz":                        true,
		"vendor-sync-1.0.tar.gz":                     false,
		"go-deps-helper-1.0.tar.gz":                  false,
		"m-1.0-vendored.tar.gz":                      false,
	} {
		if got := isBundledDistfile(name); got != want {
			t.Errorf("isBundledDistfile(%q) = %v; want %v", name, got, want)
		}
	}
}

// libreofficeTestingDistfiles is what the 2026-12-13 check fetched for
// app-office/libreoffice 27.2.0.0_beta1, minus the bundled third-party zips
// that carry no version of the release.
var libreofficeTestingDistfiles = []string{
	"Java-WebSocket-1.6.0.tar.gz",
	"box2d-3.2.0.tar.gz",
	"libreoffice-27.2.0.0.beta1.tar.xz",
	"libreoffice-branding-gentoo-0.8.tar.xz",
	"libreoffice-help-27.2.0.0.beta1.tar.xz",
	"skia-m150-31238c6efe24011a423df82c2816876f700cf58b.tar.xz",
}

// TestFindDistfile_ThePackageNamedArchiveWinsAmongPlainNames: libreoffice's
// help tarball is as plain a release name as the source tarball, so only the
// package name tells them apart.
func TestFindDistfile_ThePackageNamedArchiveWinsAmongPlainNames(t *testing.T) {
	overlay := overlayWith(t, "app-office/libreoffice", "27.2.0.0_beta1", goldenEbuild, libreofficeTestingDistfiles[0])
	pkgDir := filepath.Join(overlay, "app-office", "libreoffice")
	manifestNaming(t, pkgDir, libreofficeTestingDistfiles...)
	distdir := t.TempDir()
	for _, name := range libreofficeTestingDistfiles {
		linkInto(t, buildTarGz(t, map[string]string{"x/meson.build": "project('x')\n"}), filepath.Join(distdir, name))
	}
	s089vChosen(t, pkgDir, distdir, "27.2.0.0_beta1", "libreoffice-27.2.0.0.beta1.tar.xz")
}

func TestMainArchive_PackageNameBreaksOnlyAPlainTie(t *testing.T) {
	plainTie := []string{"libreoffice-27.2.tar.xz", "libreoffice-help-27.2.tar.xz"}
	if got, ok := mainArchive(plainTie, "27.2", "libreoffice", "amd64"); !ok || got != "libreoffice-27.2.tar.xz" {
		t.Errorf("mainArchive = %q, %v; want the package-named archive", got, ok)
	}
	if got, ok := mainArchive(plainTie, "27.2", "LibreOffice", "amd64"); !ok || got != "libreoffice-27.2.tar.xz" {
		t.Errorf("mainArchive with a differently cased pn = %q, %v", got, ok)
	}
	if got, ok := mainArchive(plainTie, "27.2", "", "amd64"); ok {
		t.Errorf("no package name given, yet %q was picked", got)
	}
	if got, ok := mainArchive([]string{"m_1.0.tar.gz", "m-v1.0.zip", "other-1.0.tar.gz"}, "1.0", "m", "amd64"); ok {
		t.Errorf("two archives named after the package, yet %q was picked", got)
	}
	// The langpacks of app-office/libreoffice-l10n: none is plain, so the
	// package name is never consulted and the pick still declines.
	packs := []string{
		"LibreOffice_27.2.0.0.beta1_Linux_x86-64_rpm_langpack_de.tar.gz",
		"LibreOffice_27.2.0.0.beta1_Linux_x86-64_rpm_helppack_de.tar.gz",
	}
	if got, ok := mainArchive(packs, "27.2.0.0.beta1", "libreoffice-l10n", "amd64"); ok {
		t.Errorf("language packs have no main archive, yet %q was picked", got)
	}
}
