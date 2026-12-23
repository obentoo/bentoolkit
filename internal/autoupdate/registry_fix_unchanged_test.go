package autoupdate

// An agent that changes nothing is not a fix. On 2026-12-23 the registry fixer
// answered "No change made to app-emulation/qemu-guest-agent"; the run then asked
// whether to keep the edit and counted the untouched record as fixed.

import (
	"os"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
)

func TestRegistryFixWithoutAnEditIsUnchanged(t *testing.T) {
	r := newS060Registry(t)
	res := fixer.RegistryFixResult{Summary: "No change made", Model: "sonnet", DeniedTools: []string{"WebFetch(www.example.com)"}}

	for name, edit := range map[string]func(t *testing.T){
		"the agent wrote nothing":           nil,
		"the agent wrote the same contents": r.editTo("nonexistent"),
	} {
		t.Run(name, func(t *testing.T) {
			a := r.attempt(t, &s060Fixer{edit: edit, result: res}, r.newChecker)

			if a.Status != RegistryFixUnchanged {
				t.Fatalf("Status = %v, want RegistryFixUnchanged: there is no edit to keep", a.Status)
			}
			if a.RecheckErr == nil {
				t.Error("RecheckErr is nil; the operator must still be shown why the record fails")
			}
			if a.Result == nil || a.Result.Summary != "No change made" || len(a.Result.DeniedTools) != 1 {
				t.Errorf("Result = %+v, want the agent's own reason and the tools it was refused", a.Result)
			}
			assertStage(t, a, 0)
			if err := a.Revert(); err != nil {
				t.Errorf("Revert with nothing to revert: %v", err)
			}
			r.assertOnDisk(t, r.original, s060RegistryMode, "an attempt without an edit leaves the record alone")
		})
	}
}

// A record that passes again on its own was never repaired: the failure was the
// server's, and crediting the agent would hide that the entry needs no edit.
func TestRegistryFixWithoutAnEditThatPassesIsNotAFix(t *testing.T) {
	r := newS060Registry(t)
	if err := os.WriteFile(r.configPath, []byte(r.entry("version")), s060RegistryMode); err != nil {
		t.Fatal(err)
	}

	a := r.attempt(t, &s060Fixer{result: fixer.RegistryFixResult{Summary: "the entry looks right"}}, r.newChecker)

	if a.Status != RegistryFixUnchanged {
		t.Fatalf("Status = %v, want RegistryFixUnchanged", a.Status)
	}
	if a.RecheckErr != nil || a.Recheck == nil || a.Recheck.UpstreamVersion != "2.0.0" {
		t.Errorf("Recheck = %+v RecheckErr = %v, want the version the untouched record now yields", a.Recheck, a.RecheckErr)
	}
}

// The record is broken because upstream moved, so its own url is the last place
// to look for the new one. The ebuild names the project's other addresses, and
// the agent may read those too. A URL whose host is a shell variable names no
// host, and a package key's label is no part of the directory name.
func TestRegistryFixOffersTheHostsTheEbuildNames(t *testing.T) {
	r := newS060Registry(t)
	createTestEbuildFileWithContent(t, r.overlayDir, r.pkg, "1.0.0", `EAPI=8
HOMEPAGE="https://wiki.example.org/Inkscape https://${PN}.example.net/"
SRC_URI="
	https://dl.example.com/${PN}/${P}.tar.xz
	verify-sig? ( https://dl.example.com/${PN}/${P}.tar.xz.asc )
	${MIRROR}/x.patch
"
SLOT="0"
`)
	f := &s060Fixer{edit: r.editTo("version")}
	r.attempt(t, f, r.newChecker)

	want := []string{
		"https://wiki.example.org/Inkscape",
		"https://dl.example.com/${PN}/${P}.tar.xz",
		"https://dl.example.com/${PN}/${P}.tar.xz.asc",
	}
	if !slices.Equal(f.lastReq.UpstreamURLs, want) {
		t.Errorf("UpstreamURLs = %q\nwant %q", f.lastReq.UpstreamURLs, want)
	}
}

// A record whose package has no ebuild is still repairable from its own hosts.
func TestRegistryFixWithoutAnEbuildStillRuns(t *testing.T) {
	r := newS060Registry(t)
	if err := os.RemoveAll(r.overlayDir + "/media-gfx"); err != nil {
		t.Fatal(err)
	}
	f := &s060Fixer{}
	r.attempt(t, f, r.newChecker)
	if f.calls != 1 || len(f.lastReq.UpstreamURLs) != 0 {
		t.Errorf("calls = %d UpstreamURLs = %q, want one call with no ebuild URL", f.calls, f.lastReq.UpstreamURLs)
	}
}
