package autoupdate

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

const (
	opencvPkg     = "media-plugins/gst-plugins-opencv"
	opencvPartner = "media-libs/gst-plugins-bad"
	opencvFrom    = "1.28.9"
	opencvTo      = "1.28.10"
	partnerCPV    = opencvPartner + "-" + opencvTo
)

// opencvBump is the bump that published a plugin nobody could build: a patch
// bump of an ebuild that carries one patch, whose prepare passes and whose
// configure stops in a build file.
type opencvBump struct {
	applier *Applier
	overlay string

	mu    sync.Mutex
	built []string // the arguments of each build child
}

// newOpencvBump makes the bump with a patch to the file named patched. resolve
// is what `emerge -p` lists besides the candidate.
func newOpencvBump(t *testing.T, patched, resolve string) *opencvBump {
	t.Helper()
	t.Setenv("PORTAGE_REPOSITORIES", "[gentoo]\nlocation = /var/db/repos/gentoo\n")
	tmp := t.TempDir()
	b := &opencvBump{overlay: filepath.Join(tmp, "overlay")}
	createTestEbuildFileWithContent(t, b.overlay, opencvPkg, opencvFrom,
		"EAPI=8\nSRC_URI=\"\"\nSLOT=\"0\"\nPATCHES=( \"${FILESDIR}\"/${PN}-only.patch )\n")
	writeTestFile(t, filepath.Join(b.overlay, opencvPkg, "files", "gst-plugins-opencv-only.patch"),
		"--- a/"+patched+"\n+++ b/"+patched+"\n@@ -1 +1 @@\n-a\n+b\n")

	pending, err := NewPendingList(filepath.Join(tmp, "config"))
	if err != nil {
		t.Fatal(err)
	}
	pending.Add(PendingUpdate{Package: opencvPkg, CurrentVersion: opencvFrom, NewVersion: opencvTo, Status: StatusPending})

	seam := func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		line := strings.Join(append([]string{name}, arg...), " ")
		switch {
		case filepath.Base(name) == "emerge":
			return exec.CommandContext(ctx, "printf", "%s", resolve+"[ebuild  N    ] "+opencvPkg+"-"+opencvTo+"\n")
		case strings.HasSuffix(line, " prepare"):
			b.record(line)
			return exec.CommandContext(ctx, "printf", "%s", ">>> Preparing source in x\n>>> Source prepared.\n")
		case strings.HasSuffix(line, " configure"):
			b.record(line)
			return exec.CommandContext(ctx, "sh", "-c", `printf '%s\n' ">>> Preparing source in x" ">>> Source prepared." ">>> Configuring source in x" \
				'ext/gtk/meson.build:25:7: ERROR: Unknown variable name "use_wayland".'; exit 1`)
		}
		return exec.CommandContext(ctx, "true")
	}
	b.applier, err = NewApplier(b.overlay, filepath.Join(tmp, "config"),
		WithApplierPendingList(pending),
		WithExecCommand(seam),
		WithApplierStagingRoot(filepath.Join(tmp, "staging")),
		WithApplierValidatePolicy(validate.DefaultDepthPolicy()),
		WithApplierIsolationProbe(func() (bool, string) { return true, "" }),
		WithApplierSetVersionsFunc(func(string, map[string]string) error { return nil }),
	)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func (b *opencvBump) record(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.built = append(b.built, line)
}

func (b *opencvBump) configured() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.ContainsFunc(b.built, func(line string) bool { return strings.HasSuffix(line, " configure") })
}

func gateOutcomes(gates []validate.GateResult) map[string]validate.Outcome {
	out := map[string]validate.Outcome{}
	for _, g := range gates {
		out[g.Gate] = g.Outcome
	}
	return out
}

// The check proves a patch bump to patches, and gst-plugins-opencv 1.28.10
// passed there: its patch applied. What the patched meson.build said was read
// for the first time by whoever built the package.
func TestValidate_APatchToABuildFileIsReadBeforeItIsPublished(t *testing.T) {
	t.Run("a patch to meson.build is taken to configure, which fails", func(t *testing.T) {
		b := newOpencvBump(t, "ext/gtk/meson.build", "")
		res := b.applier.Validate(t.Context(), opencvPkg, validate.DepthNone)
		if res.DepthRequested != "configure" || !b.configured() {
			t.Fatalf("asked for %q and built %q, want configure", res.DepthRequested, b.built)
		}
		if got := gateOutcomes(res.Gates)[validate.GateConfigure]; got != validate.OutcomeFailed {
			t.Errorf("configure = %q, want FAILED; gates = %+v", got, res.Gates)
		}
		if state := proofState(res.Gates, validate.DepthConfigure); state != "HUMAN" {
			t.Errorf("state = %s, want HUMAN", state)
		}
		if !strings.Contains(res.DepthReason, "gst-plugins-opencv-only.patch edits a build file") {
			t.Errorf("reason = %q, want the patch that raised the depth", res.DepthReason)
		}
	})

	t.Run("a patch to a source file leaves the bump at patches", func(t *testing.T) {
		b := newOpencvBump(t, "ext/opencv/gstfacedetect.cpp", "")
		res := b.applier.Validate(t.Context(), opencvPkg, validate.DepthNone)
		if res.DepthRequested != "patches" || b.configured() {
			t.Errorf("asked for %q and built %q, want patches", res.DepthRequested, b.built)
		}
		if got := gateOutcomes(res.Gates)[validate.GatePatches]; got != validate.OutcomePass {
			t.Errorf("patches = %q, want PASS; gates = %+v", got, res.Gates)
		}
	})
}

// newCoupledOpencvBump is newOpencvBump on a host that lacks only the bump's
// coupled partner, partnerCPV, a candidate of the same run.
func newCoupledOpencvBump(t *testing.T) *opencvBump {
	t.Helper()
	const repo = "bentoolkit-staging-siblings-1-run"
	b := newOpencvBump(t, "ext/gtk/meson.build", "[ebuild  N    ] "+partnerCPV+"::"+repo+"\n")
	b.applier.configs = map[string]registry.PackageConfig{opencvPkg: {CooldownWith: []string{opencvPartner}}}
	b.applier.siblings = &siblingsState{repo: validate.Siblings{Root: filepath.Join(t.TempDir(), repo), CPVs: []string{partnerCPV}}}
	return b
}

// settledOnPatches checks that the bump was not configured without its partner,
// and that its stage record holds the depth the gates settled on.
func (b *opencvBump) settledOnPatches(t *testing.T, asked, reason string) {
	t.Helper()
	if b.configured() {
		t.Errorf("configure ran without %s installed: %q", partnerCPV, b.built)
	}
	if asked != "patches" {
		t.Errorf("asked for %q, want patches", asked)
	}
	for _, want := range []string{"raised to configure", "back to patches: configure needs " + partnerCPV} {
		if !strings.Contains(reason, want) {
			t.Errorf("reason = %q, want it to carry %q", reason, want)
		}
	}
	staged, err := validate.StagedTreePath(b.applier.StagingRoot(), opencvPkg, opencvTo)
	if err != nil {
		t.Fatal(err)
	}
	record, err := validate.ReadStageRecord(staged)
	if err != nil {
		t.Fatal(err)
	}
	if record.Depth != validate.DepthPatches || record.State != "READY" || !slices.Equal(record.PublishedWith, []string{partnerCPV}) {
		t.Errorf("record = %s %s with %v, want patches, READY and %s", record.Depth, record.State, record.PublishedWith, partnerCPV)
	}
}

// A coupled partner is installed only once published, and both are published
// together: a pair like mesa and mesa_clc would wait for its configure forever.
// The check settles on patches, records that, and --apply asks for no more.
func TestValidate_ACoupledBumpGivesUpTheConfigureItsPatchesAskedFor(t *testing.T) {
	b := newCoupledOpencvBump(t)
	res := b.applier.Validate(t.Context(), opencvPkg, validate.DepthNone)
	b.settledOnPatches(t, res.DepthRequested, res.DepthReason)
	if state := proofState(res.Gates, validate.DepthPatches); state != "READY" {
		t.Errorf("state = %s, want READY; gates = %+v", state, res.Gates)
	}
	if _, listed := gateOutcomes(res.Gates)[validate.GateConfigure]; listed {
		t.Errorf("a configure nobody waits for is listed: %+v", res.Gates)
	}

	createTestEbuildFile(t, b.overlay, opencvPartner, opencvTo)
	result, err := b.applier.Apply(t.Context(), opencvPkg)
	if err != nil || !result.Success || result.ValidationSource != ValidationSourceStaged {
		t.Errorf("Apply = success %v, source %q, err %v, reason %q; want the proof promoted once the partner is published",
			result.Success, result.ValidationSource, err, result.DepthReason)
	}
}

// An apply that runs the gates itself, as --repair does, settles the same way.
func TestApply_ACoupledBumpGivesUpTheConfigureItsPatchesAskedFor(t *testing.T) {
	b := newCoupledOpencvBump(t)
	result, err := b.applier.Apply(t.Context(), opencvPkg)
	if err != nil {
		t.Fatal(err)
	}
	b.settledOnPatches(t, result.DepthRequested, result.DepthReason)
}

// A proof an older release took at patches does not answer for a bump that is
// now taken to configure, unless it is one that ran without its partners.
func TestReusableStagedTree_AProofAtPatchesDoesNotCoverABuildFile(t *testing.T) {
	applier, overlayDir, pkg, _, _ := promoteFixture(t, WithExecCommand(mockExecCommandSuccess))
	body := candidateBody(t, overlayDir)
	stageProvedCandidate(t, applier.StagingRoot(), overlayDir, body, validate.DepthPatches)
	inputs := stagedInputs{ebuild: digestOf(body)}

	raised := validate.DepthDecision{Depth: validate.DepthConfigure, ForBuildFiles: true}
	reuse := applier.reusableStagedTree(pkg, "1.29.2", inputs, raised)
	if reuse.promote || !strings.Contains(reuse.reason, "proved at depth patches and this run selected configure") {
		t.Errorf("promote = %v, reason = %q; want the shallow proof refused", reuse.promote, reuse.reason)
	}
}

// proposingReviewer answers every bump with the same proposal.
type proposingReviewer struct {
	depth  validate.Depth
	reason string
}

func (r proposingReviewer) ReviewBump(context.Context, fixer.BumpReviewRequest) (fixer.BumpReviewReport, error) {
	return fixer.BumpReviewReport{ProposedDepth: &r.depth, Reason: r.reason}, nil
}

// A reviewer that asks for configure too makes it more than our patches', so a
// coupled bump waits for it. One that asks for less, or gives no reason, leaves
// the decision as it was.
func TestReviewBump_ADepthOurPatchesRaised(t *testing.T) {
	floor := validate.DepthDecision{Depth: validate.DepthConfigure, Reason: "raised by x.patch", ForBuildFiles: true}
	escalated := func(depth validate.Depth) validate.DepthDecision {
		return validate.DepthDecision{Depth: depth,
			Reason: "reviewer escalation (" + depth.String() + ", above the patches depth policy chose): an option moved"}
	}
	for name, tc := range map[string]struct {
		reviewer proposingReviewer
		want     validate.DepthDecision
	}{
		"less":                     {proposingReviewer{validate.DepthPatches, "looks harmless"}, floor},
		"as much":                  {proposingReviewer{validate.DepthConfigure, "an option moved"}, escalated(validate.DepthConfigure)},
		"as much without a reason": {proposingReviewer{validate.DepthConfigure, ""}, floor},
		"more":                     {proposingReviewer{validate.DepthCompile, "an option moved"}, escalated(validate.DepthCompile)},
	} {
		t.Run(name, func(t *testing.T) {
			tmp := t.TempDir()
			const pkg = "media-plugins/gst-plugins-qt6"
			b := newReviewableBump(t, tmp, pkg, "1.28.5", "1.28.6")
			a, err := NewApplier(b.overlay, filepath.Join(tmp, "config"),
				WithApplierDistdir(b.distdir, ""), WithApplierBumpReviewer(tc.reviewer))
			if err != nil {
				t.Fatal(err)
			}
			var gates []validate.GateResult
			if got := a.reviewBump(t.Context(), b.cand, pkg, "1.28.5", "1.28.6", floor, &gates); got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

// The depth a kept tree was validated at is asked for again, whatever the
// partners: it is no longer the patches' alone.
func TestRaiseDepthToRecord_TheRecordedDepthIsNotGivenUp(t *testing.T) {
	root := t.TempDir()
	if err := validate.WriteStageRecord(root, validate.StageRecord{
		Package: opencvPkg, Version: opencvTo, ProducedBy: validate.ProducedByApplier, Depth: validate.DepthCompile,
	}); err != nil {
		t.Fatal(err)
	}
	r := &applyRun{pkg: opencvPkg, newVersion: opencvTo, result: &ApplyResult{},
		depth: validate.DepthDecision{Depth: validate.DepthConfigure, Reason: "raised", ForBuildFiles: true}}
	if err := r.raiseDepthToRecord(root); err != nil {
		t.Fatal(err)
	}
	if got := r.depth.WithoutPartners([]string{"a/b-1"}); got.Depth != validate.DepthCompile {
		t.Errorf("depth = %s, want compile, the depth the record asked for", got.Depth)
	}
}

// An ebuild that is not there names no patch, so the bump keeps the depth of
// its class; the label of a registry key is no part of the path.
func TestBuildFilePatches_ReadsThePublishedEbuild(t *testing.T) {
	b := newOpencvBump(t, "CMakeLists.txt", "")
	want := []string{"gst-plugins-opencv-only.patch"}
	for _, key := range []string{opencvPkg, opencvPkg + "@stable", opencvPkg + ":0"} {
		if got := BuildFilePatches(b.overlay, key, opencvFrom); !slices.Equal(got, want) {
			t.Errorf("BuildFilePatches(%s) = %v, want %v", key, got, want)
		}
	}
	if got := BuildFilePatches(b.overlay, opencvPkg, "0.1"); got != nil {
		t.Errorf("BuildFilePatches = %v for a version the overlay does not hold", got)
	}
	if err := os.Remove(filepath.Join(b.overlay, opencvPkg, "files", want[0])); err != nil {
		t.Fatal(err)
	}
	if got := BuildFilePatches(b.overlay, opencvPkg, opencvFrom); got != nil {
		t.Errorf("BuildFilePatches = %v for a patch that is not there", got)
	}
}
