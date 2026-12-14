package validate

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
)

// The fixtures are emerge's own output on the maintainer's host, 2026-12-03,
// for the libvirt 12.10.0 pair: libvirt-python 12.10.0 pins
// app-emulation/libvirt:0/${PV}, and the installed libvirt-python 12.9.0 pins
// libvirt:0/12.9.0.
//
//   - emerge-sibling-subslot-update.txt: =dev-python/libvirt-python-12.10.0 with
//     libvirt 12.10.0 visible only from the run's siblings (exit 0). This is the
//     resolve the 2026-12-02 check read as satisfied.
//   - emerge-no-ebuilds-to-satisfy.txt: the same resolve without the sibling
//     (exit 1).
//   - emerge-slot-conflict-installed-pin.txt: =app-emulation/libvirt-12.10.0
//     (exit 1).
func readFixture(t *testing.T, name string) string {
	t.Helper()
	// The resolve composes its repositories from this variable when set, so
	// no test reads the host's repos.conf.
	t.Setenv(portageRepositoriesVar, "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	body, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// failingEmerge prints out and exits 1, as emerge does on a refused resolve.
func failingEmerge(out string) BuildDeps {
	return BuildDeps{
		ExecCommand: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "sh", "-c", `printf %s "$1"; exit 1`, "sh", out)
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
}

// TestUnsatisfiedFrom_AnUpdateForcedBySubslotIsMissing: `[ebuild  r  U ]` is a
// version the host does not hold. Read as a reinstall, the libvirt-python
// 12.10.0 resolve came back satisfied, its build gates ran and passed, and the
// bump was published while libvirt 12.10.0 was not.
func TestUnsatisfiedFrom_AnUpdateForcedBySubslotIsMissing(t *testing.T) {
	got := unsatisfiedFrom(readFixture(t, "emerge-sibling-subslot-update.txt"), "dev-python/libvirt-python")
	if len(got) != 1 || got[0] != "app-emulation/libvirt-12.10.0" {
		t.Errorf("unsatisfied = %v, want only app-emulation/libvirt-12.10.0 (the rR rebuilds are not missing)", got)
	}
}

// TestDependenciesSatisfied_ASiblingOnlyDependencyIsNotSatisfied is the same
// resolve through the public entry, with libvirt 12.10.0 a candidate of the run:
// the bump waits for its partner instead of passing.
func TestDependenciesSatisfied_ASiblingOnlyDependencyIsNotSatisfied(t *testing.T) {
	scope := ResolveScope{Siblings: Siblings{CPVs: []string{"app-emulation/libvirt-12.10.0", "dev-python/libvirt-python-12.10.0"}}}
	ok, missing, err := DependenciesSatisfiedIn(context.Background(), t.TempDir(), "dev-python/libvirt-python", "12.10.0",
		scope, fakeEmergeOutput(readFixture(t, "emerge-sibling-subslot-update.txt")))
	if err != nil {
		t.Fatalf("DependenciesSatisfiedIn: %v", err)
	}
	if ok || len(missing) != 1 || missing[0] != "app-emulation/libvirt-12.10.0"+siblingNote {
		t.Fatalf("ok=%v missing=%v, want libvirt-12.10.0 named as a candidate of this run", ok, missing)
	}
	if action := DependencyAction(missing); !strings.Contains(action, "publish and install app-emulation/libvirt-12.10.0") {
		t.Errorf("action = %q", action)
	}
}

func fakeEmergeOutput(out string) BuildDeps {
	return BuildDeps{
		ExecCommand: func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
			return exec.CommandContext(ctx, "printf", "%s", out)
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
	}
}

// TestDependenciesSatisfied_NoEbuildForAnOwnDependencyIsTheCandidates: the
// resolve names the unsatisfiable atom and its parent is the candidate, so the
// answer is a typed candidate defect that still reads as undetermined to a
// caller that does not look for it.
func TestDependenciesSatisfied_NoEbuildForAnOwnDependencyIsTheCandidates(t *testing.T) {
	out := readFixture(t, "emerge-no-ebuilds-to-satisfy.txt")
	for _, tc := range []struct {
		name     string
		siblings []string
		sibling  string
		partner  string
	}{
		{"no partner candidate", nil, "", "app-emulation/libvirt has no such version yet"},
		{"partner candidate at another version", []string{"app-emulation/libvirt-12.11.0"},
			"app-emulation/libvirt-12.11.0", "this run's candidate app-emulation/libvirt-12.11.0 does not match it either"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scope := ResolveScope{Siblings: Siblings{CPVs: tc.siblings}}
			ok, missing, err := DependenciesSatisfiedIn(context.Background(), t.TempDir(), "dev-python/libvirt-python", "12.10.0",
				scope, failingEmerge(out))
			if ok || missing != nil {
				t.Fatalf("ok=%v missing=%v, want no answer list", ok, missing)
			}
			var ude *UnsatisfiableDependencyError
			if !errors.As(err, &ude) || !errors.Is(err, ErrDependenciesUndetermined) {
				t.Fatalf("err = %v, want an UnsatisfiableDependencyError that is still undetermined", err)
			}
			var exit *exec.ExitError
			if !errors.As(err, &exit) {
				t.Errorf("err = %v does not keep emerge's exit status as its cause", err)
			}
			if ude.Atom != "app-emulation/libvirt:0/12.10.0" || ude.Package != "app-emulation/libvirt" || ude.Sibling != tc.sibling {
				t.Errorf("error = %+v", ude)
			}
			if !strings.Contains(ude.Partner(), tc.partner) {
				t.Errorf("Partner() = %q, want it to contain %q", ude.Partner(), tc.partner)
			}
			if !strings.Contains(ude.Error(), "app-emulation/libvirt:0/12.10.0") {
				t.Errorf("Error() = %q does not name the atom", ude.Error())
			}
		})
	}
}

// TestUnsatisfiableDependency_OnlyTheCandidatesOwn: a missing dependency of
// another package in the graph, a USE-constrained miss and an unknown argument
// are not the candidate's defect and stay plain undetermined.
func TestUnsatisfiableDependency_OnlyTheCandidatesOwn(t *testing.T) {
	for name, out := range map[string]string{
		"another package's dependency": "emerge: there are no ebuilds to satisfy \"dev-libs/gone\".\n" +
			"(dependency required by \"dev-libs/middle-1.0::gentoo\" [ebuild])\n" +
			"(dependency required by \"dev-python/libvirt-python-12.10.0::staged\" [ebuild])\n",
		"built with USE flags": "emerge: there are no ebuilds built with USE flags to satisfy \"dev-libs/foo[bar]\".\n" +
			"(dependency required by \"dev-python/libvirt-python-12.10.0::staged\" [ebuild])\n",
		"the argument itself": "emerge: there are no ebuilds to satisfy \"=dev-python/libvirt-python-12.10.0::staged\".\n",
	} {
		if atom, found := unsatisfiableDependency(out, "dev-python/libvirt-python"); found {
			t.Errorf("%s: reported %q as the candidate's own unsatisfiable dependency", name, atom)
		}
	}
}

// TestDependenciesSatisfied_AnInstalledPinIsNamed: the libvirt 12.10.0 slot
// conflict is an answer, not an undetermined resolve: the installed
// libvirt-python pins the old sub-slot, so it must be bumped with libvirt.
func TestDependenciesSatisfied_AnInstalledPinIsNamed(t *testing.T) {
	ok, missing, err := DependenciesSatisfied(context.Background(), t.TempDir(), "app-emulation/libvirt", "12.10.0",
		failingEmerge(readFixture(t, "emerge-slot-conflict-installed-pin.txt")))
	if err != nil {
		t.Fatalf("a slot conflict with an installed pin was reported as undetermined: %v", err)
	}
	want := "dev-python/libvirt-python-12.9.0 (installed, pins app-emulation/libvirt:0/12.9.0)"
	if ok || len(missing) != 1 || missing[0] != want {
		t.Fatalf("ok=%v missing=%q, want [%q]", ok, missing, want)
	}
	action := DependencyAction(missing)
	if action != "bump dev-python/libvirt-python together with it (the installed dev-python/libvirt-python-12.9.0 pins app-emulation/libvirt:0/12.9.0)" {
		t.Errorf("action = %q", action)
	}
}

// TestInstalledPinsFrom_OtherConflictsStayUndetermined: a conflict whose
// installed instance is not the candidate's package, or that names no
// installed parent, yields nothing.
func TestInstalledPinsFrom_OtherConflictsStayUndetermined(t *testing.T) {
	out := readFixture(t, "emerge-slot-conflict-installed-pin.txt")
	if pins := installedPinsFrom(out, "dev-libs/other"); pins != nil {
		t.Errorf("pins for an unrelated candidate = %v", pins)
	}
	if pins := installedPinsFrom("[ebuild  N ] a/b-1\n", "a/b"); pins != nil {
		t.Errorf("pins without a slot conflict = %v", pins)
	}
	argOnly := slotConflictMarker + "\n\na/b:0\n\n  (a/b-1:0/1::gentoo, installed) pulled in by\n    a/c (Argument)\n"
	if pins := installedPinsFrom(argOnly, "a/b"); pins != nil {
		t.Errorf("pins with no installed parent = %v", pins)
	}
}

func TestPackageOfAtomAndInstalledCPV(t *testing.T) {
	for atom, want := range map[string]string{
		"app-emulation/libvirt:0/12.10.0": "app-emulation/libvirt",
		">=dev-libs/foo-1.2:0=[bar]":      "dev-libs/foo",
		"~dev-util/mesa_clc-27.0.0":       "dev-util/mesa_clc",
		"=dev-libs/foo-1*":                "dev-libs/foo",
		"dev-libs/foo-bar[baz]":           "dev-libs/foo-bar",
	} {
		if got := packageOfAtom(atom); got != want {
			t.Errorf("packageOfAtom(%q) = %q, want %q", atom, got, want)
		}
	}
	for instance, want := range map[string]string{
		"dev-python/libvirt-python-12.9.0-1:0/0::bentoo": "dev-python/libvirt-python-12.9.0",
		"app-emulation/libvirt-12.9.0-2:0/12.9.0":        "app-emulation/libvirt-12.9.0",
		"dev-libs/foo-1.0-r1::gentoo":                    "dev-libs/foo-1.0-r1",
		"dev-libs/foo-1":                                 "dev-libs/foo-1",
	} {
		if got := installedCPV(instance); got != want {
			t.Errorf("installedCPV(%q) = %q, want %q", instance, got, want)
		}
	}
	if isDigits("") {
		t.Error("an empty string is not a build id")
	}
}

// TestDependenciesSatisfied_ADependencysRequiredUseIsTheHostsUSE is the
// gst-plugins-zbar resolve of 2026-12-13 through the public entry: the refusal
// arrives typed, names media-gfx/zbar and its constraint, and the reason the
// build gates carry says it is this host's USE rather than "could not be
// determined".
func TestDependenciesSatisfied_ADependencysRequiredUseIsTheHostsUSE(t *testing.T) {
	out := readFixture(t, "emerge-required-use-dependency.txt")
	_, _, err := DependenciesSatisfiedIn(context.Background(), t.TempDir(), "media-plugins/gst-plugins-zbar@stable", "1.28.10",
		ResolveScope{}, failingEmerge(out))
	var rue *RequiredUseError
	if !errors.As(err, &rue) || !errors.Is(err, ErrDependenciesUndetermined) {
		t.Fatalf("err = %v, want a RequiredUseError that still reads as undetermined", err)
	}
	if rue.Package != "media-gfx/zbar-0.23.93-r3::gentoo" || rue.Candidate {
		t.Fatalf("rue = %+v, want the dependency media-gfx/zbar", rue)
	}
	reason := UndeterminedDependenciesReason("media-plugins/gst-plugins-zbar@stable", "1.28.10", err)
	if strings.Contains(reason, "could not be determined") ||
		!strings.Contains(reason, "media-gfx/zbar-0.23.93-r3::gentoo") || !strings.Contains(reason, "introspection? ( gtk )") {
		t.Errorf("reason = %q", reason)
	}
}
