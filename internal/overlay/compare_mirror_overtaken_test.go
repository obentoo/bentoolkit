package overlay

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// TestCompare_MirrorOvertakenNeedsRebase: an overlay copy listing python3_15
// that ::gentoo passed without it is needs-rebase, with a finding saying why,
// even with nothing recorded in the registry and even when the version columns
// alone would say otherwise. A redundant declared mirror is a finding only.
func TestCompare_MirrorOvertakenNeedsRebase(t *testing.T) {
	overlay, gentoo := t.TempDir(), t.TempDir()
	gentooBody := func(slot string) string {
		return "EAPI=8\nPYTHON_COMPAT=( python3_{11..14} )\nSLOT=\"" + slot + "\"\nKEYWORDS=\"~amd64\"\n"
	}
	ours := func(slot string) string {
		return "# Mirrored from ::gentoo only to add python3_15.\n" + strings.Replace(gentooBody(slot), "{11..14}", "{11..15}", 1)
	}
	writeVerifyEbuild(t, overlay, "dev-debug", "gdb", "18.1-r2", ours("0"))
	writeVerifyEbuild(t, gentoo, "dev-debug", "gdb", "18.1-r3", gentooBody("0"))
	writeVerifyEbuild(t, overlay, "dev-debug", "rr", "5.10.0", ours("0"))
	writeVerifyEbuild(t, gentoo, "dev-debug", "rr", "5.10.0", ours("0"))
	// initd is dev-debug/rr's real shape: python3_15 is in ::gentoo now, but
	// ours installs an OpenRC service ::gentoo's does not.
	writeVerifyEbuild(t, overlay, "dev-debug", "initd", "5.10.0", ours("0")+"newinitd \"${FILESDIR}\"/zen.initd zen\n")
	writeVerifyEbuild(t, gentoo, "dev-debug", "initd", "5.10.0", ours("0"))
	// polkit is sys-auth/polkit-128: ::gentoo dropped our version for a
	// revision that lists python3_15 and rewrote other lines.
	writeVerifyEbuild(t, overlay, "sys-auth", "polkit", "128", ours("0")+"# BENTOO-DIVERGENCE: BDEPEND - python3_15 added to PYTHON_COMPAT, nothing else.\ninherit meson\n")
	writeVerifyEbuild(t, gentoo, "sys-auth", "polkit", "128-r1", ours("0")+"inherit meson optfeature\n")
	// llvm is llvm-core/llvm-23.1.8: ::gentoo edited its ebuild of our version.
	writeVerifyEbuild(t, overlay, "llvm-core", "llvm", "23.1.8", ours("0"))
	writeVerifyEbuild(t, gentoo, "llvm-core", "llvm", "23.1.8", gentooBody("0")+"LLVM_PATCHSET=23.1.6\n")
	writeVerifyEbuild(t, overlay, "dev-libs", "slotted", "1.5", ours("1"))
	writeVerifyEbuild(t, gentoo, "dev-libs", "slotted", "1.5", gentooBody("1"))
	writeVerifyEbuild(t, gentoo, "dev-libs", "slotted", "2.0", gentooBody("2"))

	prov := &localRootedFakeProvider{root: gentoo, versions: map[string][]string{
		"dev-debug/gdb":    {"18.1-r3"},
		"dev-debug/rr":     {"5.10.0"},
		"dev-debug/initd":  {"5.10.0"},
		"sys-auth/polkit":  {"128-r1"},
		"llvm-core/llvm":   {"23.1.8"},
		"dev-libs/slotted": {"1.5", "2.0"},
	}}
	for _, tc := range []struct {
		pkg     repo.PackageInfo
		verdict Verdict
		kind    FindingKind
	}{
		{repo.PackageInfo{Category: "dev-debug", Package: "gdb", LatestVersion: "18.1-r2"}, VerdictNeedsRebase, FindingMirrorOvertaken},
		{repo.PackageInfo{Category: "dev-debug", Package: "rr", LatestVersion: "5.10.0"}, VerdictUnknown, FindingMirrorRedundant},
		{repo.PackageInfo{Category: "dev-debug", Package: "initd", LatestVersion: "5.10.0"}, VerdictUnknown, FindingMirrorKept},
		{repo.PackageInfo{Category: "sys-auth", Package: "polkit", LatestVersion: "128"}, VerdictUnknown, FindingMirrorUnattributed},
		{repo.PackageInfo{Category: "llvm-core", Package: "llvm", LatestVersion: "23.1.8"}, VerdictUnknown, FindingMirrorStale},
		{repo.PackageInfo{Category: "dev-libs", Package: "slotted", LatestVersion: "1.5"}, VerdictUnknown, 0},
	} {
		got, findings := verifyRun(t, overlay, prov, tc.pkg, nil)
		if got.Verdict != tc.verdict {
			t.Errorf("%s: verdict %v, want %v", tc.pkg.Package, got.Verdict, tc.verdict)
		}
		var kinds []FindingKind
		for _, f := range findings {
			if f.Kind == FindingMirrorOvertaken || f.Kind == FindingMirrorRedundant || f.Kind == FindingMirrorKept || f.Kind == FindingMirrorUnattributed || f.Kind == FindingMirrorStale {
				kinds = append(kinds, f.Kind)
				if !strings.Contains(f.Detail, f.Upstream) || f.Atom != tc.pkg.Category+"/"+tc.pkg.Package {
					t.Errorf("%s: finding %+v does not name ::gentoo's version", tc.pkg.Package, f)
				}
				if f.Kind == FindingMirrorUnattributed && (strings.Contains(f.Detail, "the mirror is kept") || !strings.Contains(f.Detail, "retire candidate")) {
					t.Errorf("%s: unattributed finding %q must offer the retirement and never claim a kept divergence", tc.pkg.Package, f.Detail)
				}
				if f.Kind == FindingMirrorStale && !strings.Contains(f.Detail, "LLVM_PATCHSET=23.1.6") {
					t.Errorf("%s: stale finding %q must name ::gentoo's edit", tc.pkg.Package, f.Detail)
				}
				if f.Kind == FindingMirrorKept && (strings.Contains(f.Detail, "retire") || !strings.Contains(f.Detail, "newinitd")) {
					t.Errorf("%s: kept finding %q must name the divergence and never recommend removal", tc.pkg.Package, f.Detail)
				}
			}
		}
		switch {
		case tc.kind == 0 && len(kinds) != 0:
			t.Errorf("%s: unexpected mirror findings %v", tc.pkg.Package, kinds)
		case tc.kind != 0 && (len(kinds) != 1 || kinds[0] != tc.kind):
			t.Errorf("%s: mirror findings %v, want one %v", tc.pkg.Package, kinds, tc.kind)
		}
	}
	if FindingMirrorOvertaken.String() != "mirror-overtaken" || FindingMirrorRedundant.String() != "mirror-redundant" || FindingMirrorKept.String() != "mirror-kept" || FindingMirrorUnattributed.String() != "mirror-unattributed" || FindingMirrorStale.String() != "mirror-stale" {
		t.Error("finding words changed")
	}
}
