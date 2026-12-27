package autoupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// blockWith renders a cooldown block (days=7) around raw entry lines.
func blockWith(entries ...string) string {
	return "# BEGIN bentoo-cooldown format=1 days=7\n" +
		"# Managed by `bentoo overlay autoupdate`. Edit with `bentoo overlay cooldown`, never by hand.\n" +
		strings.Join(entries, "") +
		"# END bentoo-cooldown\n"
}

// A new upstream release while the line already holds two masked versions
// REPLACES the latest: the new version is masked with its own time, and the
// replaced one's ebuild and entry are gone once the promotion completed. The
// maturing version and the unmasked one below it stay. An entry with first=, as
// bentoolkit wrote until 0.67, is read and matures on its since=.
func TestCooldownApply_ANewCandidateReplacesTheLatestMaskedOne(t *testing.T) {
	const pkg = "app-misc/cooldown-line"
	since := cooldownNow.Add(-72 * time.Hour)
	mask := blockWith("# cooldown since="+since.Format(time.RFC3339)+" origin=autoupdate line="+pkg+" first="+
		since.Add(-72*time.Hour).Format(time.RFC3339)+"\n="+pkg+"-1.0.1\n", lineEntry(pkg, pkg, "1.1", 2))
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.1", "1.2"}}, map[string][]string{pkg: {"1.0", "1.0.1"}}, nil, mask)

	r := applyOne(t, f, pkg)
	if !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if got := f.treeOf(pkg, "1.0", "1.0.1", "1.1", "1.2"); got != "1.0 1.0.1 1.2" {
		t.Errorf("tree after the replacement: %q, want 1.1 alone gone", got)
	}
	b := f.block(t)
	if _, ok := entryFor(b, pkg, "1.1"); ok {
		t.Errorf("the superseded candidate is still in the block:\n%s", f.mask(t))
	}
	e, ok := entryFor(b, pkg, "1.2")
	if !ok {
		t.Fatalf("the new candidate is not masked:\n%s", f.mask(t))
	}
	if e.Line != pkg || !e.Since.Equal(cooldownNow) {
		t.Errorf("entry = %+v, want line %s since now", e, pkg)
	}
	if m, ok := entryFor(b, pkg, "1.0.1"); !ok || !m.Since.Equal(since) {
		t.Errorf("maturing entry = %+v (found %v), want it since %s", m, ok, since)
	}
	if strings.Join(r.CooldownRetired, ",") != "1.1" {
		t.Errorf("CooldownRetired = %v, want [1.1]", r.CooldownRetired)
	}
	if got := f.unmaskList(t); strings.Join(got, " ") != "="+pkg+"-1.0.1 ="+pkg+"-1.2" {
		t.Errorf("cooldown.unmask = %v, want the maturing version and the new one", got)
	}
}

// Another record's line is not touched: the stable candidate stays when the
// preview line promotes.
func TestCooldownApply_AnotherLineKeepsItsCandidate(t *testing.T) {
	const pkg = "app-misc/cooldown-two-lines"
	since := cooldownNow.Add(-24 * time.Hour).Format(time.RFC3339)
	mask := blockWith("# cooldown since=" + since + " origin=autoupdate line=" + pkg + "@stable\n=" + pkg + "-1.0\n")
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.1"}}, nil, nil, mask)

	if r := applyOne(t, f, pkg); !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if !f.ebuildExists(pkg, "1.0") {
		t.Error("the other line's candidate was removed")
	}
	if _, ok := entryFor(f.block(t), pkg, "1.0"); !ok {
		t.Errorf("the other line's candidate lost its mask:\n%s", f.mask(t))
	}
}

// --urgent, the same version in ::gentoo, and an unkeyworded ebuild each
// promote unmasked, say why on the result, and write no entry.
func TestCooldownApply_AutomaticExemptions(t *testing.T) {
	const pkg = "app-misc/cooldown-exempt"
	var gentooDir string
	cases := map[string]struct {
		opts      func(t *testing.T) []ApplierOption
		keywords  bool
		wantWhy   string
		wantEntry bool
		// gentooCopy is ::gentoo's cooldown-exempt-1.1.ebuild: "derived" for the
		// overlay's own 1.0 bytes (what a version-agnostic mirror bumps to),
		// else the text given; "" writes none.
		gentooCopy string
	}{
		"urgent": {
			opts:     func(*testing.T) []ApplierOption { return []ApplierOption{WithApplierUrgent([]string{pkg})} },
			keywords: true, wantWhy: "urgent",
		},
		"same version in gentoo, our copy derived from it": {
			opts: func(t *testing.T) []ApplierOption {
				return []ApplierOption{WithApplierGentooPath(gentooDir)}
			},
			keywords: true, wantWhy: "same version in ::gentoo", gentooCopy: "derived",
		},
		"same version in gentoo, our copy carried forward from our old version": {
			opts: func(t *testing.T) []ApplierOption {
				return []ApplierOption{WithApplierGentooPath(gentooDir)}
			},
			keywords: true, wantEntry: true, gentooCopy: "EAPI=8\nFIREFOX_PATCHSET=\"firefox-161-patches-01.tar.xz\"\n",
		},
		"unkeyworded": {
			opts:     func(*testing.T) []ApplierOption { return nil },
			keywords: false, wantWhy: "unkeyworded",
		},
		"control: keyworded, not urgent, not in gentoo": {
			opts:     func(t *testing.T) []ApplierOption { return []ApplierOption{WithApplierGentooPath(t.TempDir())} },
			keywords: true, wantEntry: true,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			gentooDir = t.TempDir()
			f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.1"}}, nil, nil, cooldownEmptyBlock, tc.opts(t)...)
			if !tc.keywords {
				createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0",
					"EAPI=8\nDESCRIPTION=\"x\"\nHOMEPAGE=\"https://example.com\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\n#KEYWORDS=\"~amd64\"\n")
			}
			if tc.gentooCopy != "" {
				copyText := tc.gentooCopy
				if copyText == "derived" {
					ours, err := os.ReadFile(filepath.Join(f.overlay, "app-misc", "cooldown-exempt", "cooldown-exempt-1.0.ebuild"))
					if err != nil {
						t.Fatal(err)
					}
					copyText = string(ours)
				}
				dir := filepath.Join(gentooDir, "app-misc", "cooldown-exempt")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "cooldown-exempt-1.1.ebuild"), []byte(copyText), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			r := applyOne(t, f, pkg)
			if !r.Success {
				t.Fatalf("the apply failed: %v", r.Error)
			}
			_, masked := entryFor(f.block(t), pkg, "1.1")
			if masked != tc.wantEntry {
				t.Errorf("masked = %v, want %v:\n%s", masked, tc.wantEntry, f.mask(t))
			}
			if r.CooldownSkipped != tc.wantWhy {
				t.Errorf("CooldownSkipped = %q, want %q", r.CooldownSkipped, tc.wantWhy)
			}
		})
	}
}

// cooldown_days reaches the entry as days=N.
func TestCooldownApply_CooldownDaysIsWrittenOnTheEntry(t *testing.T) {
	const pkg = "app-misc/cooldown-days"
	cfgs := map[string]registry.PackageConfig{pkg: {CooldownDays: cooldownDaysOf(3), CooldownReason: &cooldownTestReason}}
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.1"}}, nil, cfgs, cooldownEmptyBlock)
	if r := applyOne(t, f, pkg); !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	e, ok := entryFor(f.block(t), pkg, "1.1")
	if !ok || e.Days != 3 {
		t.Fatalf("entry = %+v (found %v), want days 3", e, ok)
	}
	if !strings.Contains(f.mask(t), " days=3\n") {
		t.Errorf("days=3 not rendered:\n%s", f.mask(t))
	}
}

func TestEbuildHasKeywords(t *testing.T) {
	dir := t.TempDir()
	for content, want := range map[string]bool{
		"KEYWORDS=\"~amd64\"\n": true,
		"if [[ ${PV} == 9999 ]]; then\n\t:\nelse\n\tKEYWORDS=\"~amd64 ~arm64\"\nfi\n": true,
		"\t#KEYWORDS=\"~amd64\"\n": false,
		"KEYWORDS=\"\"\n":          false,
		"KEYWORDS=\" \"\n":         false,
		"EAPI=8\n":                 false,
	} {
		p := filepath.Join(dir, "x.ebuild")
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		if got := ebuildHasKeywords(p); got != want {
			t.Errorf("ebuildHasKeywords(%q) = %v, want %v", content, got, want)
		}
	}
	if !ebuildHasKeywords(filepath.Join(dir, "missing.ebuild")) {
		t.Error("an unreadable ebuild must count as keyworded, so a read error never skips the cooldown")
	}
}

// cooldownTestReason is the cooldown_reason every override in these tests
// carries: the registry refuses a cooldown_days without one.
var cooldownTestReason = "test override"

// cooldownDaysOf returns a cooldown_days value; the field is a pointer so 0
// (no cooldown) differs from absent (the block's days).
func cooldownDaysOf(n int) *int { return &n }
