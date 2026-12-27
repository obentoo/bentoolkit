package autoupdate

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// writeStagedManifest puts the Manifest the manifest step leaves in a staged
// package directory: the candidate's own archives and nothing else.
func writeStagedManifest(t *testing.T, staged, body string) {
	t.Helper()
	path := filepath.Join(staged, "media-plugins", "gst-plugins-qt6", "Manifest")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("writing the staged Manifest: %v", err)
	}
}

// stageProvedCandidateScoped is stageProvedCandidate with the record a current
// proof writes: the candidate-scoped distfile digest beside the legacy one.
func stageProvedCandidateScoped(t *testing.T, a *Applier, overlayDir, stagedManifest, candidateDigest string) {
	t.Helper()
	body := candidateBody(t, overlayDir)
	staged := stageCandidateFor(t, a.StagingRoot(), overlayDir, body)
	writeStagedManifest(t, staged, stagedManifest)
	rec := provedRecord(validate.DepthConfigure, digestOf(body), stagedDistfileDigest)
	rec.CandidateDistfileDigest = &candidateDigest
	if err := validate.WriteStageRecord(staged, rec); err != nil {
		t.Fatalf("writing the stage record: %v", err)
	}
}

// TestApplierPromote_PruningAnotherVersionKeepsTheProof is #338 item 1: a
// `--clean` removed the fallback version after the proof, the published
// Manifest lost that version's DIST line, and the apply refused the proved
// candidate as "re-rolled upstream". The candidate's own archive never moved.
func TestApplierPromote_PruningAnotherVersionKeepsTheProof(t *testing.T) {
	applier, overlayDir, pkg, watch, _ := promoteFixture(t, WithExecCommand(mockExecCommandSuccess))
	// Proved while the published Manifest held only the 1.28.6 archive; the
	// candidate's 1.29.2 archive is in the staged Manifest alone.
	stageProvedCandidateScoped(t, applier, overlayDir,
		"DIST gst-plugins-good-1.29.2.tar.xz 200 BLAKE2B 99 SHA512 99\n", "")

	writePublishedManifest(t, overlayDir, "") // the fallback was pruned
	spawnsBefore := watch.spawns

	result, err := applier.Apply(t.Context(), pkg)
	if err != nil {
		t.Fatalf("Apply: %v", err)
	}
	if !result.Success || result.ValidationSource != ValidationSourceStaged {
		t.Errorf("the proved tree was not promoted after another version was pruned: success=%v source=%q err=%v",
			result.Success, result.ValidationSource, result.Error)
	}
	if watch.spawns != spawnsBefore {
		t.Errorf("%d child process(es) ran; the proof still describes this candidate", watch.spawns-spawnsBefore)
	}
}

// TestApplierPromote_ACandidateArchiveRedigestedIsStillRefused keeps the guard:
// an archive the candidate itself uses, digested differently since the proof,
// is a different source tree.
func TestApplierPromote_ACandidateArchiveRedigestedIsStillRefused(t *testing.T) {
	applier, overlayDir, pkg, _, pins := promoteFixture(t, WithExecCommand(mockExecCommandSuccess))
	// A revision bump: the candidate uses the archive 1.28.6 already published.
	stageProvedCandidateScoped(t, applier, overlayDir,
		"DIST gst-plugins-good-1.28.6.tar.xz 100 BLAKE2B ab SHA512 cd\n", stagedDistfileDigest)

	writePublishedManifest(t, overlayDir,
		"DIST gst-plugins-good-1.28.6.tar.xz 100 BLAKE2B "+rerolledDistfileDigest+" SHA512 "+rerolledDistfileDigest+"\n")

	result, _ := applier.Apply(t.Context(), pkg)
	if result.Success && result.ValidationSource == ValidationSourceStaged {
		t.Fatal("a retained tree was promoted although the candidate's own archive was re-digested")
	}
	if result.ValidationSource == ValidationSourceThisRun {
		return // revalidating is an acceptable answer
	}
	report := ""
	if result.Error != nil {
		report = result.Error.Error()
	}
	for _, want := range []string{stagedDistfileDigest, rerolledDistfileDigest} {
		if !strings.Contains(report, want) {
			t.Errorf("the refusal does not name the digest %q: %q", want, report)
		}
	}
	if len(pins) != 0 {
		t.Errorf("a refused bump wrote a pin: %v", pins)
	}
}

// TestRecordStagedProof_WritesTheCandidateScopedDigest is the producing side:
// without it every new record would fall back to the whole-Manifest digest.
func TestRecordStagedProof_WritesTheCandidateScopedDigest(t *testing.T) {
	applier, overlayDir, pkg, _, _ := promoteFixture(t, WithExecCommand(mockExecCommandSuccess))
	writePublishedManifest(t, overlayDir, "DIST gst-plugins-good-1.28.6.tar.xz 100 BLAKE2B ab SHA512 cd\n"+
		"DIST gst-plugins-good-1.29.2.tar.xz 200 BLAKE2B 99 SHA512 99\n")
	staged := stageCandidateFor(t, applier.StagingRoot(), overlayDir, candidateBody(t, overlayDir))
	writeStagedManifest(t, staged, "DIST gst-plugins-good-1.29.2.tar.xz 200 BLAKE2B 99 SHA512 99\n")

	inputs, err := applier.stagedInputsFor(pkg, "1.28.6", &PendingUpdate{Package: pkg, CurrentVersion: "1.28.6", NewVersion: "1.29.2"})
	if err != nil {
		t.Fatalf("stagedInputsFor: %v", err)
	}
	gates := provedRecord(validate.DepthConfigure, "", "").Gates
	applier.recordStagedProof(t.Context(), staged, pkg, "1.29.2", inputs, gates, validate.DepthConfigure, "", VendorOutcome{}, nil, "")

	rec, err := validate.ReadStageRecord(staged)
	if err != nil {
		t.Fatalf("ReadStageRecord: %v", err)
	}
	if rec.CandidateDistfileDigest == nil || *rec.CandidateDistfileDigest != "99" {
		t.Errorf("CandidateDistfileDigest = %v, want \"99\" (the candidate's archive only)", rec.CandidateDistfileDigest)
	}
	if rec.DistfileDigest != "ab,99" {
		t.Errorf("DistfileDigest = %q, want the whole-Manifest digest \"ab,99\" kept for older readers", rec.DistfileDigest)
	}
}

// provedLine is one record of a package that has several: its registry entry, the
// bump it proved and the archive that bump uses.
type provedLine struct {
	key, current, candidate string
	cfg                     registry.PackageConfig
	archive                 string
}

// provedLinesApplier publishes the current ebuild of each line of one package
// and leaves each bump proved, as a check does before either is published.
func provedLinesApplier(t *testing.T, tmp string, lines []provedLine) (a *Applier, updates []PendingUpdate, manifest string) {
	t.Helper()
	overlay, config, staging := filepath.Join(tmp, "overlay"), filepath.Join(tmp, "config"), filepath.Join(tmp, "staging")
	pending, err := NewPendingList(config)
	if err != nil {
		t.Fatal(err)
	}
	configs, pkg := map[string]registry.PackageConfig{}, PackageAtom(lines[0].key)
	for _, line := range lines {
		_, slot, _ := strings.Cut(line.key, ":")
		body := fmt.Sprintf("EAPI=8\nSLOT=%q\n# %s\n", cmp.Or(slot, "0"), line.key)
		createTestEbuildFileWithContent(t, overlay, pkg, line.current, body)
		line.cfg.URL, line.cfg.Parser = "https://example.com", "regex"
		configs[line.key] = line.cfg
		update := PendingUpdate{Package: line.key, CurrentVersion: line.current, NewVersion: line.candidate, Status: StatusPending}
		if err := pending.Add(update); err != nil {
			t.Fatal(err)
		}
		updates = append(updates, update)
		staged, err := validate.Stage(validate.StageRequest{
			Overlay: overlay, StagingRoot: staging, Key: line.key, Version: line.candidate, EbuildBytes: []byte(body),
		})
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, filepath.Join(staged, pkg, "Manifest"), line.archive)
		record := provedRecord(validate.DepthConfigure, digestOf(body), "62")
		record.CandidateDistfileDigest = new(string) // the published Manifest named none of its archives
		if err := validate.WriteStageRecord(staged, record); err != nil {
			t.Fatal(err)
		}
	}
	manifest = filepath.Join(overlay, pkg, "Manifest")
	writeTestFile(t, manifest, "DIST current.tar.xz 100 BLAKE2B 62 SHA512 62\n")
	a, err = NewApplier(overlay, config, WithApplierPendingList(pending), WithExecCommand(mockExecCommandSuccess),
		WithApplierStagingRoot(staging), WithApplierPackagesConfig(&registry.PackagesConfig{Packages: configs}))
	if err != nil {
		t.Fatal(err)
	}
	return a, updates, manifest
}

// webkitSlots is net-libs/webkit-gtk 2.54.6: two slots, one ebuild revision
// each, and one archive.
func webkitSlots(archive41, archive6 string) []provedLine {
	return []provedLine{
		{"net-libs/webkit-gtk:6", "2.54.5-r600", "2.54.6-r600", registry.PackageConfig{Revision: 600}, archive6},
		{"net-libs/webkit-gtk:4.1", "2.54.5-r410", "2.54.6-r410", registry.PackageConfig{Revision: 410}, archive41},
	}
}

// On 2026-12-24 both slots were proved before either was published. The first to
// be published wrote the archive's line in the Manifest they share, and the
// second was refused as "re-rolled upstream".
func TestApplierPromote_BothSlotsThatShareAnArchiveArePublished(t *testing.T) {
	const archive = "DIST webkitgtk-2.54.6.tar.xz 200 BLAKE2B e1 SHA512 e1\n"
	a, updates, manifest := provedLinesApplier(t, t.TempDir(), webkitSlots(archive, archive))
	for _, update := range updates {
		result, err := a.Apply(t.Context(), update.Package)
		if err != nil || !result.Success || result.ValidationSource != ValidationSourceStaged {
			t.Errorf("%s: success=%v source=%q err=%v, want its proof promoted", update.Package, result.Success, result.ValidationSource, err)
		}
	}
	if got, err := os.ReadFile(manifest); err != nil || strings.Count(string(got), archive) != 1 {
		t.Errorf("Manifest = %q (%v), want the shared archive once", got, err)
	}
}

// The same line with other bytes is a re-roll whichever slot brought it: the
// archive changed upstream between the two proofs. The refusal names what the
// gates read, not the nothing that was published then.
func TestApplierPromote_ASlotThatPublishedOtherBytesIsStillRefused(t *testing.T) {
	a, updates, _ := provedLinesApplier(t, t.TempDir(), webkitSlots(
		"DIST webkitgtk-2.54.6.tar.xz 200 BLAKE2B e1 SHA512 e1\n", "DIST webkitgtk-2.54.6.tar.xz 201 BLAKE2B f2 SHA512 f2\n"))
	if result, err := a.Apply(t.Context(), updates[0].Package); err != nil || !result.Success {
		t.Fatalf("the first slot was not published: %v", err)
	}
	result, err := a.Apply(t.Context(), updates[1].Package)
	if err == nil || result.Success || !strings.Contains(err.Error(), "was validated as e1 and the published Manifest now records f2") {
		t.Errorf("success=%v err=%v, want a refusal that names both digests", result.Success, err)
	}
}

// Two lines of one package are published at the same time into one Manifest.
// Without a lock on the directory about one round in ten lost a line, both
// applies reporting success.
func TestApplyAll_TwoLinesOfOnePackageKeepBothArchives(t *testing.T) {
	const stable, dev = "DIST bad-1.28.10.tar.xz 200 BLAKE2B e1 SHA512 e1\n", "DIST bad-1.29.2.tar.xz 200 BLAKE2B f2 SHA512 f2\n"
	for round := range 100 {
		a, updates, manifest := provedLinesApplier(t, filepath.Join(t.TempDir(), "overlay"), []provedLine{
			{"media-libs/gst-plugins-bad@stable", "1.28.9", "1.28.10", registry.PackageConfig{Series: `^1\.28\.`}, stable},
			{"media-libs/gst-plugins-bad@dev", "1.29.1", "1.29.2", registry.PackageConfig{Series: `^1\.29\.`}, dev},
		})
		results, failures := a.ApplyAll(t.Context(), updates, 2)
		if failures != 0 || !results[0].Success || !results[1].Success {
			t.Fatalf("round %d: %d failure(s), success = %v and %v", round, failures, results[0].Success, results[1].Success)
		}
		if got, err := os.ReadFile(manifest); err != nil || !strings.Contains(string(got), stable) || !strings.Contains(string(got), dev) {
			t.Fatalf("round %d: Manifest = %q (%v), want both archives", round, got, err)
		}
	}
}
