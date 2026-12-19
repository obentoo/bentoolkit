package autoupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

const mirrorTemplateEbuild = "# Copyright 2026 Gentoo Authors\n" +
	"# Distributed under the terms of the GNU General Public License v2\n\n" +
	"# Mirrored from ::gentoo only to add python3_15: no code change is needed\n" +
	"# for it. Drop this copy once ::gentoo lists python3_15.\n\n" +
	"EAPI=8\n\n" +
	"# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT.\n" +
	"PYTHON_COMPAT=( python3_{12..15} )\n" +
	"KEYWORDS=\"~amd64 ~arm64 ~x86\"\n"

func TestRewriteMirrorHeader(t *testing.T) {
	got, ok := rewriteMirrorHeader([]byte(mirrorTemplateEbuild), "1.32.0", "1.33.0")
	if !ok {
		t.Fatal("the exact template was not rewritten")
	}
	body := string(got)
	if strings.Contains(body, "Mirrored from ::gentoo") {
		t.Errorf("the mirror header is still there:\n%s", body)
	}
	want := "# Based on ::gentoo's 1.32.0 ebuild, bumped ahead of ::gentoo to 1.33.0 with\n# python3_15 added to PYTHON_COMPAT.\n"
	if !strings.Contains(body, want) {
		t.Errorf("rewritten header missing %q in:\n%s", want, body)
	}
	for _, line := range strings.Split(body, "\n") {
		if len(line) > headerWidth {
			t.Errorf("line wider than %d columns: %q", headerWidth, line)
		}
	}

	// A hand-written header is left alone.
	hand := strings.Replace(mirrorTemplateEbuild, "no code change is needed", "the USE=python tools", 1)
	if out, ok := rewriteMirrorHeader([]byte(hand), "1", "2"); ok || string(out) != hand {
		t.Error("a header that is not the exact template was rewritten")
	}
}

func TestConvertMirrorBumpRewritesTheTemplateHeader(t *testing.T) {
	overlay := t.TempDir()
	pkg := "dev-libs/libinput"
	path := filepath.Join(overlay, pkg, "libinput-1.33.0.ebuild")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(mirrorTemplateEbuild), 0o644); err != nil {
		t.Fatal(err)
	}
	a := &Applier{gentooPath: gentooTreeWith(t, "dev-libs/libinput/libinput-1.32.0")}
	if err := a.convertMirrorBump(path, pkg, &PendingUpdate{CurrentVersion: "1.32.0", NewVersion: "1.33.0"}); err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "Mirrored from ::gentoo") || !strings.Contains(string(body), "Based on ::gentoo's 1.32.0 ebuild") {
		t.Errorf("header not converted:\n%s", body)
	}
	if !strings.Contains(string(body), keywordsDivergenceTag) {
		t.Errorf("KEYWORDS not converted:\n%s", body)
	}
}

func TestNoteMirrorConversionRewritesTheTemplatePatchedText(t *testing.T) {
	overlay := t.TempDir()
	pkg := "dev-libs/libinput"
	ebuild := strings.Replace(mirrorTemplateEbuild, "# BENTOO-DIVERGENCE: IUSE", keywordsDivergenceTag+"\n# BENTOO-DIVERGENCE: IUSE", 1)
	ebuild = string(must(rewriteMirrorHeader([]byte(ebuild), "1.32.0", "1.33.0")))
	writeMirrorFile(t, filepath.Join(overlay, pkg, "libinput-1.33.0.ebuild"), ebuild)
	toml := "[\"dev-libs/libinput\"]\nurl = \"https://example.invalid/\"\nparser = \"json\"\npath = \"tag\"\n" +
		"patched = \"\"\"\n" + mirrorPatchedTemplate + "\n\"\"\"\nversion = \"1.33.0\"\n"
	writeMirrorFile(t, filepath.Join(overlay, ".autoupdate", "packages.toml"), toml)
	cfg, err := registry.LoadPackagesConfig(overlay)
	if err != nil {
		t.Fatal(err)
	}
	a := &Applier{overlayPath: overlay, gentooPath: gentooTreeWith(t, "dev-libs/libinput/libinput-1.32.0"), configs: cfg.Packages}
	result := &ApplyResult{OldVersion: "1.32.0", NewVersion: "1.33.0"}

	a.noteMirrorConversion(pkg, result)

	if result.MirrorConversion == nil || result.MirrorConversion.HeaderDescribesMirror || result.MirrorConversion.PatchedDescribesMirror {
		t.Fatalf("MirrorConversion = %+v, want nothing left describing a mirror", result.MirrorConversion)
	}
	after, err := registry.LoadPackagesConfig(overlay)
	if err != nil {
		t.Fatal(err)
	}
	want := mirrorPatchedRewrite("1.32.0", "1.33.0", true)
	if got := strings.TrimSpace(after.Packages[pkg].Patched); got != want {
		t.Errorf("patched = %q, want %q", got, want)
	}
	if !strings.Contains(want, "KEYWORDS reduced to ~amd64") {
		t.Errorf("the KEYWORDS clause is missing from %q", want)
	}
}

// A hand-written patched text is not touched, so the warning stays.
func TestNoteMirrorConversionKeepsAHandWrittenPatchedText(t *testing.T) {
	overlay := t.TempDir()
	pkg := "dev-libs/libinput"
	writeMirrorFile(t, filepath.Join(overlay, pkg, "libinput-1.33.0.ebuild"), mirrorTemplateEbuild)
	hand := "Mirrored from ::gentoo to widen PYTHON_COMPAT and carry a patch."
	toml := "[\"dev-libs/libinput\"]\nurl = \"https://example.invalid/\"\nparser = \"json\"\npath = \"tag\"\npatched = \"" + hand + "\"\n"
	writeMirrorFile(t, filepath.Join(overlay, ".autoupdate", "packages.toml"), toml)
	cfg, err := registry.LoadPackagesConfig(overlay)
	if err != nil {
		t.Fatal(err)
	}
	a := &Applier{overlayPath: overlay, gentooPath: gentooTreeWith(t, "dev-libs/libinput/libinput-1.32.0"), configs: cfg.Packages}
	result := &ApplyResult{OldVersion: "1.32.0", NewVersion: "1.33.0"}
	a.noteMirrorConversion(pkg, result)
	if !result.MirrorConversion.PatchedDescribesMirror || !result.MirrorConversion.HeaderDescribesMirror {
		t.Errorf("MirrorConversion = %+v, want both warnings kept", result.MirrorConversion)
	}
	raw, err := os.ReadFile(filepath.Join(overlay, ".autoupdate", "packages.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != toml {
		t.Errorf("packages.toml changed:\n%s", raw)
	}
}

func must(b []byte, _ bool) []byte { return b }

func writeMirrorFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
