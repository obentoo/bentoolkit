package autoupdate

import (
	"os"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

const gstPkg = "media-plugins/gst-plugins-x265"

// gstEbuild is a ::gentoo gst-plugins-* ebuild: no PYTHON_COMPAT.
func gstEbuild(keywords, orc string) string {
	return "# Copyright 1999-2026 Gentoo Authors\n# Distributed under the terms of the GNU General Public License v2\n\nEAPI=8\n\n" +
		"GST_ORG_MODULE=gst-plugins-bad\ninherit gstreamer-meson\n\nKEYWORDS=\"" + keywords + "\"\n\nRDEPEND=\">=dev-lang/orc-" + orc + "\"\n"
}

// On 2026-12-12 every gst-plugins-* 1.28.10 bump was our 1.28.9 renamed:
// stable KEYWORDS carried forward and ::gentoo's own 1.28.10 changes missed,
// although ::gentoo already shipped that exact version.
func TestCandidateBody_SameVersionInGentooIsRebuiltFromIt(t *testing.T) {
	w := newRemirrorWorld(t, "1.28.10")
	ours := gstEbuild("amd64 x86", "0.4.33")
	w.write(t, w.overlay, gstPkg, "1.28.9", ours)
	w.write(t, w.gentoo, gstPkg, "1.28.9", gstEbuild("~amd64 ~x86", "0.4.33"))
	theirs := gstEbuild("~amd64 ~x86", "0.4.41")
	w.write(t, w.gentoo, gstPkg, "1.28.10", theirs)
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gstPkg, registry.PackageConfig{})

	update := &PendingUpdate{Package: gstPkg, CurrentVersion: "1.28.9", NewVersion: "1.28.10"}
	body, err := a.candidateBody(gstPkg, "1.28.9", "1.28.10", update, []byte(ours))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != theirs {
		t.Errorf("candidate:\n%s\nwant ::gentoo's 1.28.10:\n%s", body, theirs)
	}
	if !update.FromGentoo {
		t.Error("the update does not record that its candidate came from ::gentoo")
	}

	// The overlay path (no staging root) publishes the same bytes.
	if _, _, err := a.prepareInOverlay(gstPkg, "1.28.9", "1.28.10", update); err != nil {
		t.Fatalf("prepareInOverlay: %v", err)
	}
	if got, err := os.ReadFile(a.EbuildPath(gstPkg, "1.28.10")); err != nil || string(got) != theirs {
		t.Errorf("published = %q, %v", got, err)
	}
}

func TestCandidateBody_KeepsOurCopyWhenItDiverges(t *testing.T) {
	w := newRemirrorWorld(t, "1.28.10")
	ours := gstEbuild("~amd64", "0.4.33") + "src_install() {\n\tdefault\n}\n"
	w.write(t, w.overlay, gstPkg, "1.28.9", ours)
	w.write(t, w.gentoo, gstPkg, "1.28.9", gstEbuild("~amd64", "0.4.33"))
	w.write(t, w.gentoo, gstPkg, "1.28.10", gstEbuild("~amd64", "0.4.41"))
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gstPkg, registry.PackageConfig{})

	update := &PendingUpdate{Package: gstPkg, CurrentVersion: "1.28.9", NewVersion: "1.28.10"}
	body, err := a.candidateBody(gstPkg, "1.28.9", "1.28.10", update, []byte(ours))
	if err != nil {
		t.Fatal(err)
	}
	if string(body) != ours || update.FromGentoo {
		t.Errorf("a copy with its own src_install must be carried forward as before; FromGentoo=%v body:\n%s", update.FromGentoo, body)
	}
}

func TestCandidateBody_KeepsOurCopyWhenGentooLacksTheVersion(t *testing.T) {
	w := newRemirrorWorld(t, "1.29.2")
	ours := gstEbuild("~amd64", "0.4.33")
	w.write(t, w.overlay, gstPkg, "1.28.9", ours)
	w.write(t, w.gentoo, gstPkg, "1.28.9", gstEbuild("~amd64", "0.4.33"))
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gstPkg, registry.PackageConfig{})

	update := &PendingUpdate{Package: gstPkg, CurrentVersion: "1.28.9", NewVersion: "1.29.2"}
	body, err := a.candidateBody(gstPkg, "1.28.9", "1.29.2", update, []byte(ours))
	if err != nil || string(body) != ours || update.FromGentoo {
		t.Errorf("a version ::gentoo does not carry keeps our copy: FromGentoo=%v err=%v", update.FromGentoo, err)
	}
}

func TestCandidateBody_FromGentooSkipsOurSubstitutions(t *testing.T) {
	w := newRemirrorWorld(t, "1.28.10")
	ours := strings.Replace(gstEbuild("~amd64", "0.4.33"), "EAPI=8\n", "EAPI=8\nCOMMIT=\"aaaa\"\n", 1)
	w.write(t, w.overlay, gstPkg, "1.28.9", ours)
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gstPkg, registry.PackageConfig{})
	path := w.write(t, t.TempDir(), gstPkg, "1.28.10", gstEbuild("~amd64", "0.4.41"))
	before, _ := os.ReadFile(path)
	update := &PendingUpdate{Package: gstPkg, NewVersion: "1.28.10", CommitHash: strings.Repeat("b", 40), FromGentoo: true}
	if err := a.applySubstitutions(path, gstPkg, update); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Errorf("::gentoo's ebuild was edited with values captured for our copy:\n%s", after)
	}
}

// One --check derives a candidate's body for the proof digest, the staged
// tree and every batch member that stages it as a sibling; the derivation ran
// and logged each time (2026-12-12: the INFO line 2–4 times per package). It
// now runs once per run, and every caller still gets its own bytes.
func TestCandidateBody_SameVersionDerivedOncePerRun(t *testing.T) {
	w := newRemirrorWorld(t, "1.28.10")
	ours := gstEbuild("amd64 x86", "0.4.33")
	w.write(t, w.overlay, gstPkg, "1.28.9", ours)
	w.write(t, w.gentoo, gstPkg, "1.28.9", gstEbuild("~amd64 ~x86", "0.4.33"))
	theirs := gstEbuild("~amd64 ~x86", "0.4.41")
	w.write(t, w.gentoo, gstPkg, "1.28.10", theirs)
	pending, err := NewPendingList(w.config)
	if err != nil {
		t.Fatal(err)
	}
	a := w.applier(t, pending, gstPkg, registry.PackageConfig{})
	sink := &s090Sink{}
	a.log = sink.logger()

	for i := range 3 {
		update := &PendingUpdate{Package: gstPkg, CurrentVersion: "1.28.9", NewVersion: "1.28.10"}
		body, err := a.candidateBody(gstPkg, "1.28.9", "1.28.10", update, []byte(ours))
		if err != nil || string(body) != theirs || !update.FromGentoo {
			t.Fatalf("call %d: body %q, FromGentoo %v, err %v", i, body, update.FromGentoo, err)
		}
		body[0] = 'X' // a caller editing its copy must not reach the next one
	}
	n := 0
	for _, r := range sink.recs {
		if strings.Contains(r.text, "candidate rebuilt from ::gentoo's ebuild") {
			n++
		}
	}
	if n != 1 {
		t.Errorf("the rebuild was logged %d times, want 1", n)
	}
}
