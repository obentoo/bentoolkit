package vendor

import (
	"path/filepath"
	"strings"
	"testing"
)

// s090SubdirSource is dev-lang/typescript's layout: go.mod lives in tsc/,
// not at the archive's top directory.
var s090SubdirSource = map[string]string{
	"app-1.0/":            "",
	"app-1.0/README":      "not vendored\n",
	"app-1.0/tsc/":        "",
	"app-1.0/tsc/go.mod":  "module example.com/app\n\ngo 1.21\n",
	"app-1.0/tsc/main.go": "package main\n\nfunc main() {}\n",
}

// With Subdir set, go runs in <top>/<Subdir> and the tarball carries
// <top>/<Subdir>/vendor, so it unpacks into an ebuild's S of
// ${WORKDIR}/<top>/<Subdir>.
func TestGenerateVendorsAModuleBelowTheTopDir(t *testing.T) {
	s090NeedTools(t)
	t.Setenv("XZ_OPT", "-0")
	env := s090Setup(t, s090SubdirSource)
	env.req.Subdir = "tsc"

	got, err := Generate(t.Context(), env.runner, env.req)
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}
	gos := env.runner.callsNamed("go")
	if len(gos) != 1 || filepath.Base(gos[0].dir) != "tsc" || filepath.Base(filepath.Dir(gos[0].dir)) != "app-1.0" {
		t.Fatalf("go calls = %+v, want one in app-1.0/tsc", gos)
	}
	for _, h := range s090ReadTarXz(t, got) {
		if !strings.HasPrefix(h.Name, "app-1.0/tsc/vendor/") {
			t.Errorf("tarball entry %q is outside app-1.0/tsc/vendor/", h.Name)
		}
	}
}

// Without Subdir the same layout is refused, and the error names the fix.
func TestGenerateWithoutSubdirNamesVendorSubdir(t *testing.T) {
	s090NeedTools(t)
	env := s090Setup(t, s090SubdirSource)
	_, err := Generate(t.Context(), env.runner, env.req)
	if err == nil || !strings.Contains(err.Error(), "vendor_subdir") {
		t.Fatalf("Generate error = %v, want one naming vendor_subdir", err)
	}
}

func TestGenerateRefusesAnEscapingSubdir(t *testing.T) {
	for _, d := range []string{"../x", "/abs", "a/../b", ".", "a/"} {
		req := GenerateRequest{VendorFile: "v.tar.xz", Timeout: 1, Subdir: d}
		if err := req.validate(); err == nil {
			t.Errorf("Subdir %q was accepted", d)
		}
	}
}

func TestGenerateRefusesAMissingSubdir(t *testing.T) {
	s090NeedTools(t)
	env := s090Setup(t, s090SubdirSource)
	env.req.Subdir = "nope"
	if _, err := Generate(t.Context(), env.runner, env.req); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("Generate error = %v, want a missing-subdir refusal", err)
	}
}
