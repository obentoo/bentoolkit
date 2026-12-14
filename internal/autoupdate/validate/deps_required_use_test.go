package validate

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
)

// The fixture is emerge's own stderr for a python-single-r1 ebuild whose
// PYTHON_COMPAT omits the only PYTHON_SINGLE_TARGET a host enables.
func TestRequiredUseConstraintsFromEmerge(t *testing.T) {
	out, err := os.ReadFile("testdata/emerge-required-use.txt")
	if err != nil {
		t.Fatal(err)
	}
	got := requiredUseConstraints(string(out))
	want := "python? ( exactly-one-of ( python_single_target_python3_12 python_single_target_python3_13 python_single_target_python3_14 ) )"
	if len(got) != 1 || got[0] != want {
		t.Fatalf("constraints = %q, want [%q]", got, want)
	}
}

func TestRequiredUseConstraintsAbsent(t *testing.T) {
	if got := requiredUseConstraints("!!! All ebuilds that could satisfy \"x\" have been masked.\n"); got != nil {
		t.Fatalf("constraints = %q, want none", got)
	}
}

func TestRequiredUseErrorStaysUndetermined(t *testing.T) {
	cause := errors.New("exit status 1")
	err := fmt.Errorf("%w: %w", ErrDependenciesUndetermined, &RequiredUseError{Constraints: []string{"a? ( b )"}, cause: cause})
	var rue *RequiredUseError
	if !errors.As(err, &rue) || !errors.Is(err, ErrDependenciesUndetermined) || !errors.Is(err, cause) {
		t.Fatalf("err = %v does not carry both answers and the cause", err)
	}
	if rue.Error() != "REQUIRED_USE unsatisfied: a? ( b )" {
		t.Errorf("Error() = %q", rue.Error())
	}
}

// The fixture is emerge's own output on this host for
// media-plugins/gst-plugins-zbar 1.28.10 (2026-12-13): the refused REQUIRED_USE
// is a dependency's, media-gfx/zbar under this host's USE="introspection -gtk".
func TestRequiredUseFailureNamesTheDependency(t *testing.T) {
	out, err := os.ReadFile("testdata/emerge-required-use-dependency.txt")
	if err != nil {
		t.Fatal(err)
	}
	rue := requiredUseFailure(string(out), "media-plugins/gst-plugins-zbar")
	if rue == nil {
		t.Fatal("the refusal was not read as REQUIRED_USE")
	}
	if rue.Package != "media-gfx/zbar-0.23.93-r3::gentoo" || rue.Candidate {
		t.Fatalf("package = %q, candidate = %v; want the dependency media-gfx/zbar", rue.Package, rue.Candidate)
	}
	if len(rue.Constraints) != 1 || rue.Constraints[0] != "introspection? ( gtk )" {
		t.Fatalf("constraints = %q", rue.Constraints)
	}

	reason := UndeterminedDependenciesReason("media-plugins/gst-plugins-zbar@stable", "1.28.10",
		fmt.Errorf("%w: the pretend resolve failed: %w", ErrDependenciesUndetermined, rue))
	for _, want := range []string{"USE configuration", "media-gfx/zbar-0.23.93-r3::gentoo",
		"a dependency of media-plugins/gst-plugins-zbar@stable-1.28.10", "introspection? ( gtk )", "package.use"} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason %q lacks %q", reason, want)
		}
	}
	if strings.Contains(reason, "could not be determined") {
		t.Errorf("reason %q still says the cause could not be determined", reason)
	}
}

func TestRequiredUseFailureOfTheCandidateItself(t *testing.T) {
	out, err := os.ReadFile("testdata/emerge-required-use.txt")
	if err != nil {
		t.Fatal(err)
	}
	rue := requiredUseFailure(string(out), "app-editors/vim")
	if rue == nil || rue.Package != "app-editors/vim-9.2.1302::gentoo" || !rue.Candidate {
		t.Fatalf("rue = %+v, want the candidate vim itself", rue)
	}
	reason := UndeterminedDependenciesReason("app-editors/vim", "9.2.1302", rue)
	if !strings.Contains(reason, "REQUIRED_USE of app-editors/vim-9.2.1302::gentoo itself") {
		t.Errorf("reason = %q", reason)
	}
	if got := rue.Error(); got != "REQUIRED_USE of app-editors/vim-9.2.1302::gentoo unsatisfied: "+rue.Constraints[0] {
		t.Errorf("Error() = %q", got)
	}
}

func TestUndeterminedDependenciesReasonKeepsOtherFailures(t *testing.T) {
	err := fmt.Errorf("%w: emerge was not found on PATH", ErrDependenciesUndetermined)
	reason := UndeterminedDependenciesReason("dev-libs/m", "1.0", err)
	if !strings.Contains(reason, "could not be determined") || !strings.Contains(reason, "emerge was not found") {
		t.Errorf("reason = %q", reason)
	}
	bare := UndeterminedDependenciesReason("dev-libs/m", "1.0", &RequiredUseError{Constraints: []string{"a? ( b )"}})
	if !strings.Contains(bare, "USE configuration") || !strings.Contains(bare, "a? ( b )") {
		t.Errorf("reason = %q", bare)
	}
}
