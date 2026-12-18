package validate

import (
	"os"
	"path/filepath"
	"testing"
)

func TestEbuildHasNoopConfigure(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		body string
		want bool
	}{
		"colon one line":   {"EAPI=8\nsrc_configure() { :; }\nsrc_compile() { :; }\n", true},
		"colon multi line": {"EAPI=8\nsrc_configure() {\n\t:\n}\n", true},
		"empty body":       {"EAPI=8\nsrc_configure() {}\n", true},
		"real configure":   {"EAPI=8\nsrc_configure() {\n\tmeson_src_configure\n}\n", false},
		"no src_configure": {"EAPI=8\ninherit meson\n", false},
		"indented helper":  {"EAPI=8\n\tsrc_configure() { :; }\n", false},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "p-1.ebuild")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			got, err := ebuildHasNoopConfigure(path)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("ebuildHasNoopConfigure = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestEbuildHasNoopConfigureMissingFile(t *testing.T) {
	t.Parallel()
	if _, err := ebuildHasNoopConfigure(filepath.Join(t.TempDir(), "absent.ebuild")); err == nil {
		t.Fatal("want an error for a missing ebuild")
	}
}

// A no-op src_configure makes the option gate not applicable before any
// distfile is looked at, so a pack-only package never reaches the ambiguous
// archive picker (and never turns HUMAN through it).
func TestValidateOptionsNoopConfigureIsNotApplicable(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "libreoffice-l10n-1.0.ebuild")
	if err := os.WriteFile(path, []byte("EAPI=8\ninherit rpm\nsrc_configure() { :; }\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	target := ebuildTarget{atom: "app-office/libreoffice-l10n", version: "1.0", dir: dir, path: path}
	res := validateOptions(t.Context(), target, "", false, nil)
	g := res.Gates[0]
	if !g.NotApplicable || g.Undetermined || g.Outcome != OutcomeSkipped {
		t.Fatalf("gate = %+v, want a not-applicable skip", g)
	}
}

// Two archives of one version and an ebuild that passes no -D option: the
// ambiguity cannot change the verdict, so the gate is a plain skip, not an
// Undetermined one (which refuses the bump as HUMAN). The same ambiguity with
// an option passed stays Undetermined.
func TestValidateOptionsAmbiguousArchiveUndeterminedOnlyWithOptions(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		body             string
		wantUndetermined bool
	}{
		"no option":  {"EAPI=8\nsrc_configure() {\n\tdefault\n}\n", false},
		"one option": {"EAPI=8\nsrc_configure() {\n\tlocal emesonargs=( -Dfoo=true )\n}\n", true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			distdir := t.TempDir()
			path := filepath.Join(dir, "playwright-1.0.ebuild")
			if err := os.WriteFile(path, []byte(tc.body), 0o600); err != nil {
				t.Fatal(err)
			}
			names := []string{"playwright-1.0.npm.tgz", "playwright-core-1.0.npm.tgz"}
			for _, n := range names {
				if err := os.WriteFile(filepath.Join(distdir, n), []byte("x"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			lookup := func(string) ([]string, distNameSource, error) { return names, suppliedSource, nil }
			target := ebuildTarget{atom: "dev-util/playwright", version: "1.0", dir: dir, path: path}
			g := validateOptions(t.Context(), target, distdir, true, lookup).Gates[0]
			if g.Outcome != OutcomeSkipped || g.Undetermined != tc.wantUndetermined {
				t.Fatalf("gate = %+v, want skipped with Undetermined=%v", g, tc.wantUndetermined)
			}
		})
	}
}
