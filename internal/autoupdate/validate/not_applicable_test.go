package validate

import (
	"os"
	"path/filepath"
	"testing"
)

// An archive the option gate has no reader for is a gate with no question to
// ask, and says so as data; an archive that is simply missing is a gate that
// was stopped, and must stay an ordinary skip a report prints.
func TestValidateOptionsMarksAnUnreadableBuildSystemNotApplicable(t *testing.T) {
	pkgDir := t.TempDir()
	ebuild := filepath.Join(pkgDir, "prebuilt-1.1.ebuild")
	if err := os.WriteFile(ebuild, []byte("EAPI=8\nSLOT=\"0\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := ebuildTarget{atom: "app-misc/prebuilt", version: "1.1", dir: pkgDir, path: ebuild}
	names := func(string) ([]string, distNameSource, error) {
		return []string{"prebuilt-1.1.deb"}, distNameSource{origin: "the test", listed: "the test names"}, nil
	}

	distdir := t.TempDir()
	missing := validateOptions(t.Context(), target, distdir, true, names)
	if len(missing.Gates) != 1 || missing.Gates[0].Outcome != OutcomeSkipped || missing.Gates[0].NotApplicable {
		t.Fatalf("a missing distfile gave %+v; want one ordinary SKIPPED gate", missing.Gates)
	}

	if err := os.WriteFile(filepath.Join(distdir, "prebuilt-1.1.deb"), []byte("!<arch>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	prebuilt := validateOptions(t.Context(), target, distdir, true, names)
	if len(prebuilt.Gates) != 1 {
		t.Fatalf("got gates %+v, want exactly one", prebuilt.Gates)
	}
	gate := prebuilt.Gates[0]
	if gate.Gate != GateOptions || gate.Outcome != OutcomeSkipped || !gate.NotApplicable {
		t.Errorf("a prebuilt archive gave %+v; want a SKIPPED options gate marked NotApplicable", gate)
	}
	if gate.Reason == "" {
		t.Error("the not-applicable gate lost its reason; --json and the logs still print it")
	}
}
