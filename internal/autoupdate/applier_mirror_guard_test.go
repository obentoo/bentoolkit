package autoupdate

import (
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

const vulkanLayersPkg = "media-libs/vulkan-layers"

// vulkanLayersEbuild is our python3_15 mirror of vulkan-layers.
const vulkanLayersEbuild = "# Mirrored from ::gentoo only to add python3_15.\nEAPI=8\nPYTHON_COMPAT=( python3_{11..15} )\n" +
	"DESCRIPTION=\"Vulkan layers\"\nHOMEPAGE=\"https://example.com\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"

// vulkanLayersMask is package.mask on 2026-11-29 before the run: a hand mask,
// the guard block with vulkan-layers and another package's stale line, and
// the cooldown block.
const vulkanLayersMask = "# hand mask\n=media-libs/sdl3-3.4.20\n\n" + mirror.GuardBegin + "\n# python3_15 mirrors\n" +
	">media-libs/vulkan-layers-1.4.369_p20261123:0::gentoo\n" +
	">dev-python/gone-1.0:0::gentoo\n" +
	mirror.GuardEnd + "\n\n" + cooldownEmptyBlock

// TestApply_MirrorGuardFollowsTheBump is the vulkan-layers run of 2026-11-29:
// `--apply all --clean --cooldown` bumped our mirror from 1.4.369_p20261123
// to 1.4.369_p20261126 and left the guard at the old version, so the
// overlay's pre-commit --lint failed. The guard line must move in the same
// write as the cooldown entry's file, every other line must stay, and the
// block must still save afterwards.
func TestApply_MirrorGuardFollowsTheBump(t *testing.T) {
	const from, to = "1.4.369_p20261123", "1.4.369_p20261126"
	f := newCooldownFixture(t, []cooldownBump{{vulkanLayersPkg, from, to}}, nil,
		map[string]registry.PackageConfig{vulkanLayersPkg: {Version: from}}, vulkanLayersMask, WithApplierClean(true))
	createTestEbuildFileWithContent(t, f.overlay, vulkanLayersPkg, from, vulkanLayersEbuild)

	r := applyOne(t, f, vulkanLayersPkg)
	if !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if _, ok := entryFor(f.block(t), vulkanLayersPkg, to); !ok {
		t.Fatalf("precondition: %s-%s is not under cooldown:\n%s", vulkanLayersPkg, to, f.mask(t))
	}

	got := f.mask(t)
	want := strings.Replace(vulkanLayersMask, ">media-libs/vulkan-layers-"+from+":0::gentoo", ">media-libs/vulkan-layers-"+to+":0::gentoo", 1)
	head, _, _ := strings.Cut(got, "# BEGIN bentoo-cooldown")
	wantHead, _, _ := strings.Cut(want, "# BEGIN bentoo-cooldown")
	if head != wantHead {
		t.Errorf("package.mask outside the cooldown block:\n%s\nwant:\n%s", head, wantHead)
	}
	if !strings.Contains(got, "=media-libs/vulkan-layers-"+to+"\n# END bentoo-cooldown\n") {
		t.Errorf("the cooldown entry is not in the block:\n%s", got)
	}
	if len(r.MirrorGuardMoved) != 1 || r.MirrorGuardMoved[0].From != from || r.MirrorGuardMoved[0].To != to || r.MirrorGuardMoved[0].Line != 6 {
		t.Errorf("MirrorGuardMoved = %+v, want line 6 moved %s -> %s", r.MirrorGuardMoved, from, to)
	}
	if r.MirrorGuard != nil {
		t.Errorf("MirrorGuard = %+v: the other package's stale line is not this apply's to report", r.MirrorGuard)
	}

	issues, err := mirror.StaleGuardFor(f.overlay, vulkanLayersPkg, "0")
	if err != nil || len(issues) != 0 {
		t.Errorf("the overlay's --lint would still fail on vulkan-layers: %+v, %v", issues, err)
	}
	// The run's block must still be writable: the guard move went through it.
	block, err := f.a.cooldownLocked()
	if err != nil || block == nil {
		t.Fatalf("the run's cooldown block: %v", err)
	}
	if err := block.Save(f.overlay); err != nil {
		t.Errorf("the cooldown block no longer saves after the guard move: %v", err)
	}
}

// TestApply_MirrorGuardWithoutCooldownBlock: an overlay without the cooldown
// block gets the same move through a plain atomic write.
func TestApply_MirrorGuardWithoutCooldownBlock(t *testing.T) {
	const from, to = "1.4.369_p20261123", "1.4.369_p20261126"
	mask := mirror.GuardBegin + "\n>media-libs/vulkan-layers-" + from + ":0::gentoo\n" + mirror.GuardEnd + "\n"
	f := newCooldownFixture(t, []cooldownBump{{vulkanLayersPkg, from, to}}, nil, nil, mask)
	createTestEbuildFileWithContent(t, f.overlay, vulkanLayersPkg, from, vulkanLayersEbuild)

	r := applyOne(t, f, vulkanLayersPkg)
	if !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if want := mirror.GuardBegin + "\n>media-libs/vulkan-layers-" + to + ":0::gentoo\n" + mirror.GuardEnd + "\n"; f.mask(t) != want {
		t.Errorf("package.mask:\n%s\nwant:\n%s", f.mask(t), want)
	}
	if len(r.MirrorGuardMoved) != 1 {
		t.Errorf("MirrorGuardMoved = %+v", r.MirrorGuardMoved)
	}
}

// TestApply_MirrorGuardNotMovedOntoANonMirror: a bump whose ebuild no longer
// lists python3_15 leaves the guard line as written and reports it.
func TestApply_MirrorGuardNotMovedOntoANonMirror(t *testing.T) {
	const from, to = "1.4.369_p20261123", "1.4.369_p20261126"
	mask := mirror.GuardBegin + "\n>media-libs/vulkan-layers-" + from + ":0::gentoo\n" + mirror.GuardEnd + "\n"
	f := newCooldownFixture(t, []cooldownBump{{vulkanLayersPkg, from, to}}, nil, nil, mask)

	r := applyOne(t, f, vulkanLayersPkg)
	if !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if f.mask(t) != mask {
		t.Errorf("the guard moved onto an ebuild without python3_15:\n%s", f.mask(t))
	}
	if r.MirrorGuardMoved != nil || len(r.MirrorGuard) != 1 || !strings.Contains(r.MirrorGuard[0].Reason, "no longer lists python3_15") {
		t.Errorf("moved %+v, stale %+v; want the line reported, not moved", r.MirrorGuardMoved, r.MirrorGuard)
	}
}

// TestApply_MirrorGuardIgnoresASiblingSlot is the webkit-gtk run of
// 2026-12-14: the :4.1 apply moved its own line and then warned that the :6
// line was stale, which the :6 apply moved a moment later. A sibling SLOT's
// line is not this apply's to report; --lint still sees it.
func TestApply_MirrorGuardIgnoresASiblingSlot(t *testing.T) {
	const from, to = "1.4.369_p20261123", "1.4.369_p20261126"
	sibling := ">media-libs/vulkan-layers-1.0:1::gentoo"
	mask := mirror.GuardBegin + "\n>media-libs/vulkan-layers-" + from + ":0::gentoo\n" + sibling + "\n" + mirror.GuardEnd + "\n"
	f := newCooldownFixture(t, []cooldownBump{{vulkanLayersPkg, from, to}}, nil, nil, mask)
	createTestEbuildFileWithContent(t, f.overlay, vulkanLayersPkg, from, vulkanLayersEbuild)
	createTestEbuildFileWithContent(t, f.overlay, vulkanLayersPkg, "1.2",
		strings.Replace(vulkanLayersEbuild, `SLOT="0"`, `SLOT="1"`, 1))

	r := applyOne(t, f, vulkanLayersPkg)
	if !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if len(r.MirrorGuardMoved) != 1 || r.MirrorGuardMoved[0].To != to {
		t.Errorf("MirrorGuardMoved = %+v, want the SLOT 0 line moved to %s", r.MirrorGuardMoved, to)
	}
	if r.MirrorGuard != nil {
		t.Errorf("MirrorGuard = %+v: the SLOT 1 line belongs to SLOT 1's own bump", r.MirrorGuard)
	}
	issues, err := mirror.StaleGuardFor(f.overlay, vulkanLayersPkg, "1")
	if err != nil || len(issues) != 1 {
		t.Errorf("--lint must still report the SLOT 1 line: %+v, %v", issues, err)
	}
}
