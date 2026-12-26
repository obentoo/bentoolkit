package buildenv

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const cmis = "dev-cpp/libcmis-0.6.3"

// staleBinaryOutput is what emerge printed for app-office/libreoffice on
// 2026-12-26, with cpv as the binary package at fault.
func staleBinaryOutput(cpv string) string {
	return `
!!! The ebuild selected to satisfy "dev-libs/boost:0/1.90.0=" has unmet requirements.
- dev-libs/boost-1.90.0-r3::gentoo USE="nls python -debug" PYTHON_TARGETS="-python3_14"

  The following REQUIRED_USE flag constraints are unsatisfied:
    python? ( any-of ( python_targets_python3_14 ) )

(dependency required by "` + cpv + `::gentoo" [binary])
(dependency required by "app-office/libreoffice-26.8.4.1::staged" [ebuild])
(dependency required by "=app-office/libreoffice-26.8.4.1::staged" [argument])
`
}

// Only the package emerge calls a binary is excluded: an ebuild or an argument
// that cannot be satisfied is not a binary package's fault.
func TestPrepare_ADependencyWhoseBinaryNoLongerFitsIsBuiltFromSource(t *testing.T) {
	f := newFakePortage(t)
	f.stale = cmis
	s := NewSession(f)
	if _, err := f.prepare(t, s, "staged"); err != nil {
		t.Fatalf("the environment was refused: %v\nemerge ran: %q", err, f.emerges)
	}
	if want := []string{"install", "install excluding=dev-cpp/libcmis"}; !slices.Equal(f.emerges, want) {
		t.Errorf("emerge ran %q, want %q", f.emerges, want)
	}
	if want := "fake-image, without the binary package of dev-cpp/libcmis"; s.Identity() != want {
		t.Errorf("identity = %q, want %q", s.Identity(), want)
	}

	// The next candidate starts with every binary package again.
	f.stale, f.emerges = "", nil
	if _, err := f.prepare(t, s, "next"); err != nil {
		t.Fatal(err)
	}
	if want := []string{"install"}; !slices.Equal(f.emerges, want) || s.Identity() != "fake-image" {
		t.Errorf("the next candidate ran %q in %q, want %q in fake-image", f.emerges, s.Identity(), want)
	}
}

// Excluding the binary package does not hide a cause that remains, and the
// failure reported is the one of the last resolve.
func TestPrepare_AStaleBinaryIsNotTheOnlyCause(t *testing.T) {
	f := newFakePortage(t)
	f.stale, f.lacks = cmis, ">=x11-libs/libdrm-9"
	_, err := f.prepare(t, NewSession(f), "staged")
	if !errors.Is(err, ErrEnvironment) || !strings.Contains(err.Error(), f.lacks) {
		t.Errorf("err = %v, want ErrEnvironment naming %s", err, f.lacks)
	}
}

// With this host's overlay the exclusion is found anew and lasts.
func TestPrepare_AStaleBinaryWithThisHostsOverlay(t *testing.T) {
	f := newFakePortage(t)
	f.overlay, f.newer, f.stale = hostOverlay(t), vul, cmis
	s := NewSession(f)
	if _, err := f.prepare(t, s, "staged"); err != nil {
		t.Fatalf("the environment was refused: %v\nemerge ran: %q", err, f.emerges)
	}
	want := []string{"install", "pretend", "install with overlay", "install with overlay excluding=dev-cpp/libcmis"}
	if !slices.Equal(f.emerges, want) {
		t.Errorf("emerge ran %q, want %q", f.emerges, want)
	}
	if !strings.HasSuffix(s.Identity(), "with this host's bentoo") {
		t.Errorf("identity = %q", s.Identity())
	}
}

func TestStaleBinaries(t *testing.T) {
	for line, want := range map[string][]string{
		`(dependency required by "dev-cpp/libcmis-0.6.3::gentoo" [binary])`:               {"dev-cpp/libcmis"},
		`(dependency required by "dev-cpp/libcmis-0.6.3-r1-2:0/0::gentoo" [binary])`:      {"dev-cpp/libcmis"},
		`(dependency required by "media-fonts/font-adobe-100dpi-1.0.4::gentoo" [binary])`: {"media-fonts/font-adobe-100dpi"},
		`(dependency required by "dev-cpp/libcmis-0.6.3::gentoo" [ebuild])`:               nil,
		`(dependency required by "dev-cpp/excluded-1::gentoo" [binary])`:                  nil,
	} {
		s := &Session{excluded: []string{"dev-cpp/excluded"}}
		if got := s.staleBinariesLocked([]byte("x\n" + line + "\n" + line + "\n")); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", line, got, want)
		}
	}
}
