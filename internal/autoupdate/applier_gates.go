package autoupdate

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/distfiles"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/procgroup"
	"github.com/obentoo/bentoolkit/internal/common/scratch"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// This file is the validation pipeline Apply runs between the manifest step and
// promotion. Classification, the depth policy, staging, the static gates, the
// reviewer, the dependency pre-check and the build gates are inert until they
// sit HERE, on the path the operator's own `--apply` takes.
//
// # The whole pipeline is on the STAGED path and only there
//
// Every function below answers "nothing to do" for a candidate that was not
// staged. That is the contract WithApplierStagingRoot states: a caller with no
// staging root keeps the old behaviour — the candidate written straight into the
// overlay and rolled back on failure — and gates bolted onto that path would
// validate a file that is ALREADY published, the very inversion staging removes.
//
// # Why the reasons are so wordy
//
// Every SKIPPED outcome carries a sentence naming what stopped it and what the
// operator can do about it. A skip nobody can read is a pass (validate's own
// rule), and the failure mode to avoid is a green that claims more than it
// measured.

// gateDepths maps a gate back to the rung of the ladder it PROVES. It is the
// inverse of validate's own depth→gate table and exists for one question:
// "how far did validation actually get", which is answered by the
// deepest rung whose own gate passed.
//
// qa and review are absent, and their absence is the rule rather than an
// oversight: neither decides anything, so neither can be evidence
// that a rung was reached.
var gateDepths = map[string]validate.Depth{
	validate.GateOptions:   validate.DepthOptions,
	validate.GatePatches:   validate.DepthPatches,
	validate.GateConfigure: validate.DepthConfigure,
	validate.GateCompile:   validate.DepthCompile,
	validate.GateInstall:   validate.DepthInstall,
}

// RequiresBuildSlot reports whether an apply validating at depth d must hold
// one of the Applier's build slots while its build gates run.
//
// Every depth that STARTS A BUILD does: concurrent builds contend for CPU and
// for space under PORTAGE_TMPDIR, measured at 60 MB for one gst configure, so
// they are bounded below the --concurrency pool (DefaultApplyBuildConcurrency).
// Depths none and options only read files that are already on disk and take no
// slot.
func RequiresBuildSlot(d validate.Depth) bool {
	return d > validate.DepthOptions
}

// depthFor resolves how deep one bump is validated, and why.
//
// The classification goes through validate.ClassifyForDepth rather than
// Classify, so a version this package cannot read cannot be dropped on the floor
// by a reflexive `if err != nil { return }`: it answers ClassMajor for exactly
// that case, and losing the class would give the bump NO validation instead of
// the deepest — the precise inversion of what the fallback is for. The note
// travels into the reason so the report says why the deepest rung was chosen.
func (a *Applier) depthFor(pkg, currentVersion, newVersion string) validate.DepthDecision {
	class, note := validate.ClassifyForDepth(currentVersion, newVersion)

	decision := validate.ResolveDepth(validate.DepthRequest{
		Package: pkg,
		Class:   class,
		// The RESOLVED type, never PackageConfig.Type verbatim: that field is
		// empty for most records and the tier is auto-detected from the ebuild,
		// so a resolver reading the raw field would see "" for almost every
		// binary package in the registry and schedule a compile for a prebuilt
		// blob (validate.DepthRequest.ResolvedType).
		ResolvedType:     a.resolvedPackageType(pkg, currentVersion),
		BuildFilePatches: BuildFilePatches(a.overlayPath, pkg, currentVersion),
		Policy:           a.validatePolicy,
		FlagDepth:        a.flagDepth,
	})

	if note != "" {
		decision.Reason = note + "; " + decision.Reason
	}
	return a.buildBudget.Cap(pkg, decision)
}

// BuildFilePatches names the patches that pkg's ebuild at version, in the
// overlay at overlayPath, carries to a build file
// (validate.BuildFilePatches). A bump copies that ebuild, so these are the
// patches it carries too. An ebuild that cannot be read names none, and the bump
// keeps the depth of its class.
//
// It is exported for the plan of a check, which has to price the depth the run
// resolves here.
func BuildFilePatches(overlayPath, pkg, version string) []string {
	cand, err := publishedCandidate(overlayPath, pkg, version)
	if err != nil {
		return nil
	}
	body, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return nil
	}
	_, name, _ := ebuilds.SplitPkgAtom(pkg)
	return validate.BuildFilePatches(cand.pkgDir, body, name, version)
}

// resolvedPackageType classifies pkg as "bin" or "source", mirroring
// Checker.resolveType so that the tier a check reported and the tier an apply
// validates at cannot disagree about one package: an explicit config type wins,
// otherwise the current ebuild is read and auto-detected.
//
// An unreadable ebuild answers "source", which is the checker's own default and
// the safe one here too — a record whose type could not be read keeps every gate
// its class earns rather than being waved through as a prebuilt blob.
func (a *Applier) resolvedPackageType(pkg, currentVersion string) string {
	if declared := a.configs[pkg].Type; declared != "" {
		return declared
	}
	path := a.EbuildPath(pkg, currentVersion)
	if path == "" {
		return "source"
	}
	content, err := os.ReadFile(path) //nolint:gosec // the path is derived from the overlay this applier was constructed for
	if err != nil {
		return "source"
	}
	if ebuilds.DetectBinaryPackage(content) {
		return "bin"
	}
	return "source"
}

// runStaticGates runs the option gate and the advisory QA scan over the STAGED
// candidate, reusing validate's gate rather than reimplementing it.
//
// validate.Run gets the staged tree — a single-package repository holding
// exactly the candidate — as its overlay; a second copy of the distfile rules
// here would be the one that goes stale. A run that could not scan is ONE
// skipped option gate, not an error: a gate that cannot run is an outcome.
//
// # WHOSE archive this is
//
// validate answers "which tarball is this ebuild's" from the package Manifest.
// Without one the gate reports SKIPPED, and SKIPPED promotes — a bump published
// on a gate that read nothing, which is how obentoo/bentoo#33 reached the tree.
// So the names are decided HERE, per bump: a staged Manifest (the manifest child
// really ran) is parsed directly, since the published one describes the release
// being replaced; otherwise the PUBLISHED names travel through the seam as
// values, and nothing is written into the staged tree. The value rides the
// per-CALL Options, never an Applier field: ApplyAll runs applies concurrently,
// and a stored seam would hand package A's archive names to package B.
func (a *Applier) runStaticGates(ctx context.Context, cand candidatePaths, pkg, version string) []validate.GateResult {
	if !cand.staged {
		return nil
	}
	gates := a.scanStaticGates(ctx, cand, pkg, version)
	if res, ok := a.cratesGate(ctx, cand, pkg, version); ok {
		gates = append(gates, res)
	}
	if res, ok := a.requiredUseGate(cand, pkg, version); ok {
		gates = append(gates, res)
	}
	if res, ok := a.reverseBoundsGate(pkg, version); ok {
		gates = append(gates, res)
	}
	return gates
}

// scanStaticGates is the validate.Run half of runStaticGates.
func (a *Applier) scanStaticGates(ctx context.Context, cand candidatePaths, pkg, version string) []validate.GateResult {

	opts := validate.Options{
		Overlay:  cand.repoRoot,
		Distdir:  a.staticGateDistdir(cand),
		Selector: scanSelector(pkg),
		Logger:   a.logger(),
		QASlots:  a.slots.qa,
	}
	if !stagedTreeNamesArchive(cand) {
		opts.DistNames = publishedDistNames(a.overlayPath, pkg, version)
	}

	report, err := validate.Run(ctx, opts)
	if err != nil {
		// Unstamped, and the cause is genuinely not one thing.
		// validate.Run returns an error for a run the operator INTERRUPTED — the
		// route refuseOnInterrupt exists for, and it says so at its own guard —
		// and for a staged tree ScanOverlay could not walk, which is this
		// machine's filesystem at least as often as it is the tree's contents.
		// All this site holds is the error; telling those apart would mean
		// classifying it by its text, which is never evidence.
		return []validate.GateResult{{
			Gate:    validate.GateOptions,
			Outcome: validate.OutcomeSkipped,
			Reason: fmt.Sprintf("the staged tree of %s-%s could not be scanned, so the static gates could not read it: %v",
				pkg, version, err),
		}}
	}

	for _, res := range report.Results {
		if res.Version == version {
			for _, gate := range res.Gates {
				if gate.NotApplicable {
					a.logger().Debug("static gate: not applicable",
						"package", pkg, "version", version, "gate", gate.Gate, "reason", gate.Reason)
				}
			}
			return res.Gates
		}
	}
	// Unstamped. The scan ran and reported no result for this
	// version, which is either the staged tree really not holding the candidate —
	// the candidate's — or this applier and the scan spelling the version
	// differently, say over a revision suffix, which is a fault in bentoo and not
	// in the ebuild. The two arrive here identically, and blaming a candidate for
	// the tool's own disagreement is the error DeclineCandidate is least able to
	// afford: it refuses a bump. Where the tree's failure to appear IS the
	// candidate's, the site that staged it already says so.
	return []validate.GateResult{{
		Gate:    validate.GateOptions,
		Outcome: validate.OutcomeSkipped,
		Reason: fmt.Sprintf("the staged tree of %s holds no ebuild for version %s, so the option gate had nothing to read",
			pkg, version),
	}}
}

// scanSelector is the bare category/package a registry key names. The key
// may carry `@label` or `:slot`, and validate matches its selector against a
// bare atom, so the full key matched nothing and every labelled or slotted
// record read as "holds no ebuild". A key that does not parse is passed as is.
func scanSelector(pkg string) string {
	if category, name, ok := ebuilds.SplitPkgAtom(pkg); ok {
		return category + "/" + name
	}
	return pkg
}

// staticGateDistdir names the directory the option gate reads archives from.
//
// The run's OWN fetch comes first: on a host that had not already fetched this
// release, the private directory the manifest step downloaded into holds the
// ONLY copy. Reading the shared distdir instead handed the gate the PREVIOUS
// release's archive, which it rightly declined — and the resulting SKIPPED
// promoted a bump nothing had read.
//
// The fall-back keeps this command's precedence: --distdir, then
// autoupdate.distdir, then the host's DISTDIR via validate.Run's own
// distfiles.Locate. Nothing is created or written on any branch — the gate only
// opens archives already on disk, hence Locate rather than Resolve, and the host
// DISTDIR is still only ever read.
//
// An EMPTY private directory means "nothing was fetched", not "nothing is
// there": it is created before the manifest step, so it exists even when the
// step brought nothing back (nothing to download, or stubbed out). Preferring
// it would hand the gate an empty room with the shared distdir, which does hold
// the archive, unread — so the fall-back triggers on it being empty.
func (a *Applier) staticGateDistdir(cand candidatePaths) string {
	if holdsAnyFile(cand.fetchedDistdir) {
		return cand.fetchedDistdir
	}
	if a.distdir != "" {
		return a.distdir
	}
	return a.configuredDistdir
}

// holdsAnyFile answers whether a directory has anything in it at all.
//
// An unreadable or absent directory answers false rather than propagating an
// error: the caller is choosing between two directories, and "I could not look"
// and "there was nothing to see" lead to the same choice — read the other one.
func holdsAnyFile(dir string) bool {
	if dir == "" {
		return false
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	return len(entries) > 0
}

// stagedTreeNamesArchive answers whether the staged package directory already
// names an upstream archive of its own — which is to say whether the manifest
// step really wrote a Manifest there.
//
// It is the ONE place that rule is written, and it is deliberately "names an
// archive" rather than "a file called Manifest exists": a Manifest holding only
// AUX or EBUILD records names no tarball, so treating its presence as an answer
// would leave the gate with nothing to look for and no seam to ask instead.
func stagedTreeNamesArchive(cand candidatePaths) bool {
	return len(distfiles.ParseManifestDistFilenames(filepath.Join(cand.pkgDir, "Manifest"))) > 0
}

// publishedDistNames is the per-bump seam value the option gate reads its
// candidate archive names from when the staged tree names none of its own. It
// answers with BASENAMES — never Manifest lines.
//
// The published Manifest is a legitimate source of NAMES, never of hashes: the
// gate decides on the archive's CONTENTS, and selectDistfile still requires
// exactly one present name carrying THIS version before it reads a byte. It is
// the same record the bump reviewer's archive search and the manifest step's
// prefetch use.
// A DIST line ("<name> <size> BLAKE2B … SHA512 …") handed over verbatim would
// miss every os.Stat and report a silent SKIPPED, so the shared parser answers.
//
// An unreadable Manifest is an ERROR here, on purpose. A non-nil seam returning
// no names is AUTHORITATIVE — "this package publishes no archive" — and the gate
// answers on it without falling back, so swallowing a read error into an empty
// slice would report a claim nothing measured. The error travels instead, and
// validate turns it into a SKIPPED carrying namingFailure's words verbatim.
func publishedDistNames(overlayPath, pkg, version string) func(string) ([]string, error) {
	// The pkgDir the gate asks about is ignored: this value is built for ONE bump
	// and rides the Options of the one Selector-scoped run that validates it, so
	// the only directory it can ever be asked about is that candidate's.
	// Answering some other directory out of this package's Manifest is
	// exactly what the per-package func signature exists to prevent.
	return func(string) ([]string, error) {
		published, err := publishedCandidate(overlayPath, pkg, version)
		if err != nil {
			return nil, namingFailure(pkg, version,
				fmt.Errorf("naming the published package directory of %s: %w", pkg, err))
		}
		manifestPath := filepath.Join(published.pkgDir, "Manifest")
		// The parser asked here is the one that can SAY the file was unreadable.
		// ParseManifestDistFilenames answers a missing or unreadable Manifest with
		// an empty slice, which through this seam would be read as an answer rather
		// than as the failure to produce one it is; recovering the distinction used
		// to mean reading the file once to prove it readable and then parsing it
		// again, here and in cmd/bentoo's publishedManifestDistNames alike.
		// ReadManifestDistFilenames reports it from a single read, and the
		// sentence below is unchanged to the byte.
		names, err := distfiles.ReadManifestDistFilenames(manifestPath)
		if err != nil {
			return nil, namingFailure(pkg, version,
				fmt.Errorf("reading the published Manifest of %s: %w", pkg, err))
		}
		return names, nil
	}
}

// namingFailure is the sentence a producer failure reaches the operator in.
//
// It is preserved to the byte from the retired lend's own SKIPPED reason: the
// mechanism changed, the condition did not, and a
// report whose wording moves with a refactor costs a reader the ability to
// recognise a case they have seen before.
func namingFailure(pkg, version string, cause error) error {
	return fmt.Errorf("the staged tree of %s-%s names no upstream archive and none could be named for it, "+
		"so the option gate had nothing to read: %w", pkg, version, cause)
}

// refusalWithFindings turns PromotionDecision's verdict into the sentence the
// operator actually reads, by appending WHAT the failing gates found.
//
// PromotionDecision is pure and names only the gate — "not promoted: the options
// gate reported FAILED" — and that is right for a decision function: the findings
// are data on the report, and the standalone command renders them from there.
// An apply has no such report to render. Its whole outcome reaches the operator
// through one error string and one summary line, so a refusal that named only the
// gate would leave them to go and diff two tarballs by hand — the very work the
// gates exist to replace.
//
// Error findings only, and deduplicated: a warning or an info did not decide
// anything, and repeating one detail per gate that carried it would bury the
// option name under the repetition.
func refusalWithFindings(reason string, gates []validate.GateResult) error {
	var details []string
	seen := map[string]bool{}
	for _, gate := range gates {
		// The QA gate never decides, so its findings cannot be part of why
		// this bump was refused — PromotionDecision skipped it for the same reason.
		if gate.Gate == validate.GateQA || gate.Outcome != validate.OutcomeFailed {
			continue
		}
		for _, finding := range gate.Findings {
			detail := strings.TrimSpace(finding.Detail)
			if finding.Severity != validate.SeverityError || detail == "" || seen[detail] {
				continue
			}
			seen[detail] = true
			details = append(details, detail)
		}
	}
	if len(details) == 0 {
		// A gate can fail without a finding — a build gate reports its cause in
		// its Reason. The verdict alone is then the whole truth, and inventing a
		// colon with nothing after it would only look like a lost message.
		return errors.New(reason)
	}
	return fmt.Errorf("%s: %s", reason, strings.Join(details, "; "))
}

// reviewBump asks the optional LLM reviewer to read the two versions' build
// declarations and, where it sees a risk, to ask for MORE validation.
//
// # It can only ever raise the depth
//
// validate.Escalate applies the rule, and the rule is max(floor, proposed). A
// reviewer reads a diff; it does not carry the authority an operator's flag
// carries, so it may buy scrutiny and may never sell any. There is deliberately
// no path here by which a proposal below the floor takes effect.
//
// # A reviewer that could not run never fails a bump
//
// Its report is advisory: a skip becomes a SKIPPED review gate
// carrying the reviewer's own sentence, and the depth is untouched. Even the
// error return — reserved by the interface for a programming fault — is recorded
// as a skipped gate rather than surfaced as the apply's failure, because an
// advisory capability that broke must not stop a bump the deterministic gates
// would have passed.
func (a *Applier) reviewBump(ctx context.Context, cand candidatePaths, pkg, oldVersion, newVersion string, floor validate.DepthDecision, gates *[]validate.GateResult) validate.DepthDecision {
	if a.reviewer == nil || !cand.staged {
		return floor
	}

	a.reporter.TaskStage(pkg, fixer.StageBumpReview)
	if a.resolvedPackageType(pkg, oldVersion) == "bin" {
		a.logger().Debug("bump review: not applicable", "package", pkg, "version", newVersion, "cause", "binary package")
		*gates = append(*gates, reviewNotApplicable("binary package: there are no upstream build declarations to review"))
		return floor
	}
	newArchive, searched := a.candidateReviewArchive(ctx, cand, newVersion)
	if newArchive == "" {
		*gates = append(*gates, reviewSkipped(archiveNotFoundReason("candidate", pkg, newVersion, searched)))
		return floor
	}
	// Checked before the previous side is searched or fetched: a project this
	// reviewer cannot read is not worth a download.
	system, err := validate.ArchiveBuildSystem(ctx, newArchive)
	if err != nil {
		*gates = append(*gates, reviewSkipped(fmt.Sprintf("the candidate archive of %s-%s could not be read: %v", pkg, newVersion, err)))
		return floor
	}
	if system != "meson" {
		a.logger().Debug("bump review: not applicable",
			"package", pkg, "version", newVersion, "archive", newArchive, "build_system", system)
		*gates = append(*gates, reviewNotApplicable(notMesonReason(filepath.Base(newArchive), system)))
		return floor
	}
	oldArchive, searched := a.previousReviewArchive(ctx, pkg, oldVersion)
	if oldArchive == "" {
		fetched, dir, err := a.fetchPreviousArchive(ctx, pkg, oldVersion)
		defer removeStagedDistdir(a.logger(), dir)
		if err != nil {
			*gates = append(*gates, reviewSkipped(archiveNotFoundReason("previous", pkg, oldVersion, searched)+
				fmt.Sprintf("; fetching it failed: %v", err)))
			return floor
		}
		oldArchive = fetched
	}
	progress, progressDone := a.agentProgress(pkg)
	report, err := withSlot(ctx, a.slots.llm, func() (fixer.BumpReviewReport, error) {
		return a.reviewer.ReviewBump(ctx, fixer.BumpReviewRequest{
			Package:    pkg,
			OldVersion: oldVersion,
			NewVersion: newVersion,
			OldArchive: oldArchive,
			NewArchive: newArchive,
			Progress:   progress,
			LogPath:    a.agentLogPath(pkg, newVersion, fixer.StageBumpReview),
		})
	})
	progressDone()
	if err != nil {
		// Unstamped: the reviewer is an optional capability outside
		// this process, so a failure to ask it is a missing credential, a provider
		// that answered nothing, a transport that broke — none of them a fact
		// about the ebuild, and none of them "this machine cannot build it"
		// either. DeclineCause names two causes, the host's and the candidate's,
		// and this belongs to neither; inventing a third for an advisory gate is
		// not worth its cost. What it must NOT be is the candidate's:
		// PromotionDecision excludes only the QA gate, so a candidate stamp here
		// would let an unreachable reviewer refuse a bump the deterministic gates
		// never got to judge — authority an advisory reviewer must never have.
		reason := fmt.Sprintf("the bump reviewer could not be asked about %s-%s: %v", pkg, newVersion, err)
		a.logger().Debug("the bump reviewer could not be asked", "package", pkg, "version", newVersion, "err", err)
		*gates = append(*gates, validate.GateResult{Gate: validate.GateReview, Outcome: validate.OutcomeSkipped, Reason: reason})
		return floor
	}

	if report.Skipped {
		// Unstamped for the same reason and one of its own: this skip
		// is the REVIEWER's own answer, and the only account of why it declined is
		// the prose it chose for SkipReason. Deriving a cause from that string is
		// precisely what putting the cause on the producer exists to avoid — and
		// the producer here is behind an interface, so this file cannot know what
		// its implementations will decline for.
		*gates = append(*gates, validate.GateResult{Gate: validate.GateReview, Outcome: validate.OutcomeSkipped, Reason: report.SkipReason})
		return floor
	}

	// A review that ran is a PASS whatever it found: its findings are clamped to
	// info or warning, so the gate itself never decides — it reports.
	*gates = append(*gates, validate.GateResult{
		Gate:     validate.GateReview,
		Outcome:  validate.OutcomePass,
		Reason:   fmt.Sprintf("the bump reviewer read the build-declaration difference of %s-%s", pkg, newVersion),
		Findings: report.Risks,
	})

	if report.ProposedDepth == nil {
		// Proposing nothing and proposing `none` are different facts, which
		// is why ProposedDepth is a pointer. Nothing proposed leaves the policy
		// depth exactly as it was, uncommented — crediting a reviewer that decided
		// nothing would turn "escalated by review" into a count of agreements.
		return floor
	}

	// The proposal is weighed against the depth policy chose. Where our own
	// patches raised that depth, a reviewer that asks for less leaves the floor
	// theirs, and one that asks for configure as well makes it the reviewer's.
	chosen := floor.Depth
	if floor.ForBuildFiles {
		chosen = validate.DepthPatches
	}
	depth, reason := validate.Escalate(chosen, *report.ProposedDepth, report.Reason)
	if depth < floor.Depth {
		return floor
	}
	return validate.DepthDecision{Depth: depth, Reason: reason, SkippedByPolicy: floor.SkippedByPolicy && depth <= floor.Depth}
}

// archiveSearch records where one side's archive was looked for, and why the
// last directory tried did not settle on one, so a skip can say both.
type archiveSearch struct {
	dirs    []string
	lastErr error
}

// candidateReviewArchive finds the candidate's archive: first where the staged
// manifest step just downloaded it, then --distdir, then the distfiles cache.
// The names come from the staged Manifest, the only one that describes it yet.
func (a *Applier) candidateReviewArchive(ctx context.Context, cand candidatePaths, version string) (string, archiveSearch) {
	dirs := []string{cand.fetchedDistdir}
	if distdir, ok := distfiles.Locate(ctx, a.distdir, a.configuredDistdir); ok {
		dirs = append(dirs, distdir)
	}
	dirs = append(dirs, a.distfilesCache)
	return findReviewArchive(cand.pkgDir, version, dirs)
}

// previousReviewArchive finds the previous version's archive in --distdir, then
// the distfiles cache. The names come from the PUBLISHED Manifest, the only one
// that still describes that version.
func (a *Applier) previousReviewArchive(ctx context.Context, pkg, version string) (string, archiveSearch) {
	var dirs []string
	if distdir, ok := distfiles.Locate(ctx, a.distdir, a.configuredDistdir); ok {
		dirs = append(dirs, distdir)
	}
	dirs = append(dirs, a.distfilesCache)
	return findReviewArchive(filepath.Dir(a.EbuildPath(pkg, version)), version, dirs)
}

// findReviewArchive returns the archive the options gate's own selection
// settles on in the first directory that holds exactly one, passing over a
// directory that is unset, missing or ambiguous. A guess is never returned:
// the wrong release's tarball would produce a confident review of a difference
// nobody asked about.
func findReviewArchive(pkgDir, version string, dirs []string) (string, archiveSearch) {
	var searched archiveSearch
	seen := make(map[string]bool, len(dirs))
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		// --distdir and the distfiles cache are often one directory: searching
		// it twice changes nothing and printed "searched /var/cache/distfiles,
		// /var/cache/distfiles".
		clean := filepath.Clean(dir)
		if seen[clean] {
			continue
		}
		seen[clean] = true
		if info, err := os.Stat(dir); err != nil || !info.IsDir() {
			continue
		}
		searched.dirs = append(searched.dirs, dir)
		archive, err := validate.FindDistfile(pkgDir, dir, version)
		if err == nil {
			return archive, searched
		}
		searched.lastErr = err
	}
	return "", searched
}

// fetchPreviousArchive downloads the previous version's distfiles with
// Portage's own `ebuild <published ebuild> fetch` into a fresh private
// directory, so the published Manifest checks every checksum and nothing here
// expands SRC_URI. The caller owns dir and removes it; it is returned even on
// an error once created. Nothing is written to --distdir, the distfiles cache
// or the host DISTDIR: DISTDIR is the only destination the child is given.
func (a *Applier) fetchPreviousArchive(ctx context.Context, pkg, version string) (archive, dir string, err error) {
	ebuildPath := a.EbuildPath(pkg, version)
	if ebuildPath == "" {
		return "", "", fmt.Errorf("no published ebuild of %s-%s to fetch from", pkg, version)
	}
	dir, err = scratch.Make(fixSandboxRoot(ctx), scratchReviewDistfiles, a.logger())
	if err != nil {
		return "", "", fmt.Errorf("creating a private distdir for %s-%s: %w", pkg, version, err)
	}

	start := time.Now()
	cmd := a.execCommand(ctx, "ebuild", ebuildPath, "fetch")
	cmd.Dir = a.overlayPath
	cmd.Env = append(validate.AllowedBuildEnv(os.Environ()), "DISTDIR="+dir)
	cmd.Stdin = strings.NewReader("")
	procgroup.Group(cmd)
	if out, runErr := cmd.CombinedOutput(); runErr != nil {
		return "", dir, fmt.Errorf("ebuild fetch of %s-%s into %s: %w: %s", pkg, version, dir, runErr, lastOutput(out))
	}

	archive, err = validate.FindDistfile(filepath.Dir(ebuildPath), dir, version)
	if err != nil {
		return "", dir, fmt.Errorf("after fetching %s-%s: %w", pkg, version, err)
	}
	a.logger().Info("bump review: fetched the previous archive",
		"package", pkg, "version", version, "bytes", dirBytes(dir), "duration", time.Since(start))
	return archive, dir, nil
}

// lastOutput is the tail of a child's output, enough to name its failure.
func lastOutput(out []byte) string {
	const keep = 500
	text := strings.TrimSpace(string(out))
	if len(text) > keep {
		text = "…" + text[len(text)-keep:]
	}
	return text
}

// dirBytes sums the sizes of the regular files directly in dir.
func dirBytes(dir string) int64 {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	var total int64
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.Mode().IsRegular() {
			total += info.Size()
		}
	}
	return total
}

// archiveNotFoundReason says which side's archive is missing, for which
// version, and every directory that was searched for it.
func archiveNotFoundReason(side, pkg, version string, searched archiveSearch) string {
	where := "no directory to search was configured"
	if len(searched.dirs) > 0 {
		where = "searched " + strings.Join(searched.dirs, ", ")
	}
	reason := fmt.Sprintf("no archive of the %s version (%s) of %s was found, so there is no build-declaration difference to review; %s",
		side, version, pkg, where)
	if searched.lastErr != nil {
		reason += fmt.Sprintf(" (last: %v)", searched.lastErr)
	}
	return reason
}

// notMesonReason says why a candidate that is not a Meson project is not
// reviewed. system is validate.ArchiveBuildSystem's answer: a bare name
// ("cmake"), a phrase with its own article ("a configure script") or
// "undetermined", so it is never spliced in after an article.
func notMesonReason(archive, system string) string {
	if system == "undetermined" {
		return fmt.Sprintf("the candidate archive %s has no meson.build and no build system file this recognises; the bump reviewer reads Meson build options only", archive)
	}
	return fmt.Sprintf("the candidate archive %s is built with %s, not Meson; the bump reviewer reads Meson build options only", archive, system)
}

// reviewSkipped is the review gate of a bump the reviewer was not asked about.
func reviewSkipped(reason string) validate.GateResult {
	return validate.GateResult{Gate: validate.GateReview, Outcome: validate.OutcomeSkipped, Reason: reason}
}

// reviewNotApplicable is the review gate of a bump the reviewer has no reader
// for: a prebuilt package, or a project that is not Meson.
func reviewNotApplicable(reason string) validate.GateResult {
	gate := reviewSkipped(reason)
	gate.NotApplicable = true
	return gate
}

// hostDeclinedGates is validate.SkippedGates with the cause stamped on every
// gate: THIS HOST could not answer.
//
// The cause is data rather than prose because validate.PromotionDecision now
// REFUSES a bump whose every deciding gate declined over the CANDIDATE, and
// these two skips are the other side of that rule — the machine is missing
// something, the ebuild is not. Untagged they would read as "cause unrecorded",
// which keeps today's answer today; stating it is what keeps the applier right
// if the unrecorded default is ever tightened.
//
// It stamps the field rather than calling a validate-side constructor because
// SkippedGates' exported signature is fixed: outside callers hold it, and which
// gates a depth owes an outcome for must keep having exactly one definition.
//
// candidateDeclinedGates just below is its mirror for the other cause. The two
// are deliberately separate functions rather than one that takes the cause: see
// its own note for why merging them would put "stop publishing on every
// workstation that cannot build" one word away from a caller.
func hostDeclinedGates(depth validate.Depth, reason string) []validate.GateResult {
	gates := validate.SkippedGates(depth, reason)
	for i := range gates {
		gates[i].Declined = validate.DeclineHost
	}
	return gates
}

// candidateDeclinedGates is the other half of that pair: validate.SkippedGates
// with the cause stamped as THIS CANDIDATE's.
//
// It answers for a staged tree that could not be prepared and a manifest step
// that failed — faults OF THE BUMP: no gate ever opened the ebuild, which is the
// vacuity validate.PromotionDecision refuses. Unstamped, they would look like a
// host merely lacking a build dependency, which must keep promoting. validate's
// own core (run.go) already answers these two conditions with DeclineCandidate;
// a cause that depended on the route a bump took would be no cause at all.
//
// It refuses nothing TODAY (Validate serves only `--check`, the apply path
// returns through failApply first, and a StageRecord drops Declined). It is
// written anyway because the cause is known at the producer and nowhere else;
// downstream it could only be guessed from a Reason string.
//
// It is a second function, not one taking the cause, because the wrong argument
// is catastrophic one way: `candidate` where the host was meant stops `--apply`
// on every workstation lacking a bump's build dependencies. Here that mistake is
// a whole function away, not one word.
func candidateDeclinedGates(depth validate.Depth, reason string) []validate.GateResult {
	gates := validate.SkippedGates(depth, reason)
	for i := range gates {
		gates[i].Declined = validate.DeclineCandidate
	}
	return gates
}

// runBuildGates runs the gates that need the sources unpacked — patches,
// configure, compile — at the selected depth, and reports one outcome per gate
// the depth covers.
//
// Portage is asked BEFORE anything is built. `ebuild … configure` never installs
// dependencies, so a bump whose dependencies are absent on this host would fail
// configure for a reason unrelated to the bump — a confident FAILED nobody can
// trust across a whole-registry sweep. The pretend resolve separates "the bump
// is broken" from "this host cannot build it": unsatisfied names the atoms to
// install, undetermined names the probe that could not answer.
//
// The error return means the APPLY failed, never that a gate reported FAILED (a
// FAILED gate is data PromotionDecision refuses on). A non-nil error is the
// build CHILD failing before any covered phase began; that must fail the apply
// rather than promote on a list of skips, as the shipped compile gate already
// does — a generalised gate must not be more permissive than the one it
// generalises.
//
// The caller then settles decision with WithoutPartners(result.PublishedWith).
func (a *Applier) runBuildGates(ctx context.Context, cand candidatePaths, pkg, version string, decision validate.DepthDecision, result *ApplyResult) ([]validate.GateResult, error) {
	depth := decision.Depth
	if !cand.staged || depth <= validate.DepthOptions {
		// Below DepthPatches nothing is built, so there is no build gate to
		// report — an empty list, not a hollow pass. It is the same threshold
		// RequiresBuildSlot reads, and deliberately so: the depths that start a
		// build are exactly the depths that hold a build slot.
		return nil, nil
	}

	// The SECOND host pre-check, and it sits AHEAD of the dependency
	// probe because it is both the cheaper refusal and the more certain one: the
	// probe spawns `emerge -p` to learn something about this host, while this
	// reads back something this host already wrote about itself. Ordering them
	// the other way would pay for a resolve whose answer cannot change the
	// outcome.
	//
	// It sits BELOW the early return for the mirror reason: at the depths above
	// it nothing is built, so there is no build to decline — an empty list is
	// the honest answer there, and a skip would be one more outcome the
	// promotion report has to explain about a gate that was never going to run.
	//
	// hostDeclinedGates, not candidateDeclinedGates: an unreadable key is this
	// MACHINE's, and the stamp is what makes the bump read as a package this
	// host could not measure rather than as an errored one, without the tally
	// logic learning a new case.
	if path, unmet := a.unmetPrecondition(pkg); unmet {
		return hostDeclinedGates(depth, preconditionDeclineReason(path, pkg, version)), nil
	}

	deps := a.buildDeps(nil)
	// Set when all that is missing where the candidate builds are coupled
	// candidates of this same run: the phases up to patches then run without
	// them.
	var partners *coupledPartnersMissing
	if env := a.environment(); env != nil {
		// One environment, shared: a fresh start for one package must not
		// pull the disk from under another's build.
		unlock := a.lockEnvironment()
		defer unlock()
		missing, err := a.prepareEnvironment(ctx, env, cand, pkg, version)
		if err != nil {
			return hostDeclinedGates(depth, fmt.Sprintf(
				"%s could not be readied for %s-%s, so no build phase was run: %v",
				a.environmentLabel(), pkg, version, err)), nil
		}
		if missing != nil {
			a.logger().Info("build gates: the environment lacks only coupled candidates of this run; running the phases up to patches without them",
				"package", pkg, "version", version, "missing_partners", missing.cpvs, "backend", a.buildBackend.Name(), "relation", "cooldown_with")
		}
		partners = missing
		// Isolation is measured where the build runs, not on this host.
		deps.IsolationProbe = func() (bool, string) { return env.Isolated(ctx) }
	}
	// Set when the target policy refused the candidate on a gap its published
	// versions share and the resolve passed on the newest implementation it
	// offers: the build runs with the same assignments.
	var targetEnv []string
	if a.environment() == nil {
		declined, stop, missing, env := a.hostDependencyGates(ctx, cand, pkg, version, depth, deps)
		if stop {
			return declined, nil
		}
		partners = missing
		targetEnv = env
	}

	// The child's own failure, captured through the runner seam. RunBuildGates
	// deliberately reports a failing build as gates plus a nil error, so the only
	// place the exit status is observable is the runner this applier supplies.
	attempt := buildAttempt{pkg: pkg}
	deps.RunAttached = a.recordingRunner(ctx, &attempt)
	deps.KeepSources = a.sourceKeeper(pkg, version, &attempt.sources)
	defer func() { attempt.sources.drop() }()

	req := a.buildRequest(ctx, cand, pkg, version, depth)
	req.TargetEnv = targetEnv
	if partners != nil {
		req.Depth = validate.DepthPatches
	}

	gates, err := validate.RunBuildGates(ctx, req, deps)
	if err != nil {
		// The REQUEST could not be attempted — a malformed atom, no version, no
		// staged tree. Reporting it as a failed bump would blame the ebuild for a
		// caller's bug, so it is wrapped and surfaced as this apply's own failure.
		return nil, fmt.Errorf("running the build gates for %s-%s: %w", pkg, version, err)
	}
	attempt.settle(gates)
	if partners != nil {
		// Never handed to the build fixer: with a dependency missing, a
		// failure is this host's, as buildFaultVerdict reads it.
		if attempt.err != nil {
			a.logger().Warn("build gates: the phases run without the coupled partners failed; the bump waits for them",
				"package", pkg, "version", version, "missing_partners", partners.cpvs, "err", attempt.err)
		} else {
			result.PublishedWith = partners.cpvs
			depth = decision.WithoutPartners(partners.cpvs).Depth
		}
		return partners.gates(gates, attempt.err, pkg, version, depth), nil
	}
	if attempt.err == nil {
		return gates, nil
	}

	fixed, fixErr := a.repairBuildGatesAndRerun(ctx, cand, pkg, version, req, deps, attempt, result)
	if fixErr != nil {
		return gates, fixErr
	}
	return fixed, nil
}

// buildRequest is the request every build of the staged candidate is made with.
func (a *Applier) buildRequest(ctx context.Context, cand candidatePaths, pkg, version string, depth validate.Depth) validate.BuildRequest {
	req := validate.BuildRequest{
		StagedRoot:       cand.repoRoot,
		Key:              pkg,
		Version:          version,
		Depth:            depth,
		RequireIsolation: a.requireIsolation,
		HostSandbox:      a.sandboxHostBuild(),
		LogDir:           a.logsDir,
		// The SAME directory the static gate reads, resolved by the same helper.
		// The question staticGateDistdir answers is "which distdir
		// holds this apply's archive" — the run's own fetch first, the shared one
		// when that fetch brought nothing back — and the build has exactly that
		// question: the manifest step downloaded the candidate's tarball into the
		// private directory, so a build pointed anywhere else would fetch it a
		// second time, or fail with the archive already on disk a directory away.
		// Two resolvers here would be the same decision made twice, and the first
		// run where they disagreed would gate a tarball the option gate never
		// read.
		Distdir: a.staticGateDistdir(cand),
	}
	if req.HostSandbox {
		// Asked only when a sandbox is built: it is a portageq round trip.
		req.SandboxTmpRoot = fixSandboxRoot(ctx)
	}
	return req
}

// recordingRunner runs the build child so its exit status and transcript
// survive RunBuildGates, which by design returns neither.
//
// A child that set its own stdin (the gates' `ebuild`, in a process group of its
// own) is run captured, under the package's task (runCaptured); only a child
// that left stdin nil goes through runAttached, which may hand it the terminal.
//
// It is a seam and not a field because the capture is scoped to ONE call: a
// shared field would make the attribution of a concurrent apply depend on which
// package finished last. RunBuildGates may run src_prepare again after a build
// that passed; the last failure is the one kept (buildAttempt.settle).
func (a *Applier) recordingRunner(ctx context.Context, into *buildAttempt) func(cmd *exec.Cmd) ([]byte, error) {
	return func(cmd *exec.Cmd) ([]byte, error) {
		cmd = a.adaptBuildChild(ctx, cmd)
		var output []byte
		var err error
		if cmd.Stdin != nil {
			output, err = a.runCapturedChild(cmd, into.pkg)
		} else {
			output, err = a.runAttached(cmd)
		}
		// The build runs in procgroup's group mode, whose WaitDelay also runs
		// after a NORMAL exit: a build that exited 0 while a helper it left behind
		// still held the output pipe comes back as exec.ErrWaitDelay. RunBuildGates
		// reads that as the success it is; recorded raw here, it would
		// send a passing build into repairBuildGatesAndRerun as a failure.
		err = procgroup.Result(cmd, err)
		into.transcript = string(output)
		if err != nil {
			// As compileOnce applies it: a build its context stopped
			// says nothing about the ebuild, so it is never labelled a compile
			// failure. RunBuildGates returns the interrupt as its own error before
			// anything reads this attempt; the label stays honest regardless.
			if ctxErr := ctx.Err(); ctxErr != nil {
				into.err = fmt.Errorf("the build was interrupted, so it says nothing about this ebuild: %w", ctxErr)
				return output, err
			}
			into.err = fmt.Errorf("%w: %w", ErrCompileFailed, err)
		}
		return output, err
	}
}

// runCapturedChild runs cmd with its stdout and stderr streamed into the task
// tail of pkg and kept whole for the caller, never handing it the terminal: a
// child released the terminal while the live region draws writes over it, and
// one in a background process group that reads it is stopped by SIGTTIN.
//
// The returned bytes are the WHOLE output, as the attached runner returns them,
// not the StreamCapture's bounded tail: the build verdict reads every phase
// marker of the transcript. One writer for both streams gives the child a single
// pipe, so the bytes are ordered as CombinedOutput would order them. The error
// is the runner's own, unwrapped, so an *exec.ExitError stays reachable.
func (a *Applier) runCapturedChild(cmd *exec.Cmd, pkg string) ([]byte, error) {
	var whole bytes.Buffer
	var w io.Writer = &whole
	var sc *tui.StreamCapture
	if !a.quietGateOutput {
		sc = tui.NewStreamCapture(a.reporter, pkg, tui.StreamStdout)
		w = io.MultiWriter(sc, &whole)
	}
	cmd.Stdout = w
	cmd.Stderr = w
	run := a.runCaptured
	if run == nil {
		run = (*exec.Cmd).Run
	}
	err := run(cmd)
	if sc != nil {
		if cerr := sc.Close(); cerr != nil {
			a.logger().Debug("gate capture close failed", "package", pkg, "error", cerr)
		}
	}
	return whole.Bytes(), err
}

// repairBuildGatesAndRerun is what happens after the build gates' child has
// failed once: the failure is attributed, and only if it is the EBUILD's does an
// agent get to see it — after which the SAME gates run again and that re-run is
// the verdict.
//
// It is repairBuildAndRerun's twin for the depth-driven gates rather than a
// second policy: the attribution rungs, their order and the refusal are the same
// functions, so a machine fault is diagnosed identically whether the build was
// reached through `--compile` or through a configure-depth policy. What differs
// is only what is re-run — RunBuildGates rather than one privileged `ebuild
// compile` — and that difference is the point: the gate that decides is the
// gate that failed.
func (a *Applier) repairBuildGatesAndRerun(ctx context.Context, cand candidatePaths, pkg, version string, req validate.BuildRequest, deps validate.BuildDeps, first buildAttempt, result *ApplyResult) ([]validate.GateResult, error) {
	// The free rung: the transcript this run already holds. Reported to every
	// operator, LLM or not, because the verdict is a fact about the failure and
	// not about the configuration.
	free := a.buildFaultEvidenceFor(ctx, first)
	if machineErr := a.refuseBuildFixOnMachineFault(pkg, version, first, free); machineErr != nil {
		return nil, machineErr
	}
	if a.buildFixer == nil {
		return nil, first.err
	}

	// The paid rungs, now that the alternative is a full agent invocation.
	// They ask this host's Portage and build directory, so a build that ran in
	// a separate environment skips them: that environment installed its own
	// dependencies, and its build directory is not this one.
	paid := free
	if a.environment() == nil {
		paid.deps = a.buildDependencyAnswer(ctx, cand, pkg, version)
		paid.buildTmpdir = fixSandboxRoot(ctx)
	}
	if machineErr := a.refuseBuildFixOnMachineFault(pkg, version, first, paid); machineErr != nil {
		return nil, machineErr
	}

	gate := cmp.Or(first.gate, gateForDepth(req.Depth))
	fixLine := fmt.Sprintf(i18n.T("the %s gate failed for %s-%s; invoking the LLM build fixer to repair the staged ebuild"), gate, pkg, version)
	a.logger().Info("gate failed; invoking the LLM build fixer to repair the staged ebuild",
		"gate", gate, "package", pkg, "version", version)
	a.substage(result, pkg, fixer.StageBuildFix)
	a.reporter.Log("info", fixLine)

	a.fetchEnvironmentSources(ctx, pkg, version, &first.sources)
	// Read to tell whether the fixer touched the ebuild; an unreadable one only
	// costs a Manifest run that changes nothing.
	ebuildBefore, beforeErr := os.ReadFile(cand.ebuildPath)
	if beforeErr != nil {
		a.logger().Debug("build fix: the staged ebuild could not be read before the repair", "package", pkg, "version", version, "err", beforeErr)
	}
	progress, progressDone := a.agentProgress(pkg)
	fixRes, fixErr := withSlot(ctx, a.slots.llm, func() (fixer.BuildFixResult, error) {
		return a.buildFixer.FixBuild(ctx, fixer.BuildFixRequest{
			Package:    pkg,
			Version:    version,
			Gate:       gate,
			StagedDir:  cand.repoRoot,
			EbuildPath: cand.ebuildPath,
			SourceDir:  first.sources.dir,
			BuildLog:   first.transcript,
			Attempt:    1,
			Progress:   progress,
			LogPath:    a.agentLogPath(pkg, version, fixer.StageBuildFix),
		})
	})
	progressDone()
	// Before the re-run unpacks its own: two trees of a browser fill a disk.
	first.sources.drop()
	deps.KeepSources = nil
	// Recorded whatever the attempt's outcome, for the repair bundle.
	if fixRes.SessionID != "" {
		result.FixerSession = fixRes.SessionID
	}
	if fixErr != nil {
		// No login means no repair was attempted: saying the attempt "failed"
		// would charge the ebuild with a fix nobody tried.
		if errors.Is(fixErr, llm.ErrClaudeNotAuthenticated) {
			return nil, fmt.Errorf("%w (the LLM build fixer was unavailable, so no repair was attempted: %w)", first.err, fixErr)
		}
		return nil, fmt.Errorf("%w (the LLM build fix attempt failed: %w)", first.err, fixErr)
	}
	appendRefusedTools(result, fixRes.DeniedTools)

	// An empty summary is the agent reporting NO CHANGE, and a re-run of an
	// untouched tree can only reproduce the failure it already produced — at the
	// price of a whole second build.
	summary := strings.TrimSpace(fixRes.Summary)
	if summary == "" {
		return nil, fmt.Errorf("%w (the build fixer reported no change, so the %s gate was not re-run)", first.err, gate)
	}

	// The authoritative re-run: bentoo's own build of the same gates, never
	// the agent's account of what it did.
	a.substage(result, pkg, "re-check")
	summary = strings.Join(append([]string{summary}, a.separateSharedFiles(cand, pkg, version)...), "; ")
	releaseDistdir, manifestErr := a.remanifestRepaired(ctx, &cand, pkg, version, ebuildBefore, result)
	defer releaseDistdir()
	if manifestErr != nil {
		return nil, fmt.Errorf("%w (the build fixer edited the staged ebuild and its Manifest could not be regenerated, so the %s gate was not re-run: %v)",
			first.err, gate, manifestErr) //nolint:errorlint // secondary error is context; the build failure is the cause
	}
	req.Distdir = a.staticGateDistdir(cand)
	// The verdict pass, in a fresh environment with the fixer's edit shipped in.
	if env := a.environment(); env != nil {
		missing, err := a.prepareEnvironment(ctx, env, cand, pkg, version)
		if err == nil && missing != nil {
			// The first pass built with everything installed, so it is the edit
			// that made the build need a partner nobody has published.
			err = fmt.Errorf("the edited ebuild needs %s to build, a candidate of this same run, so not published yet", strings.Join(missing.cpvs, ", "))
		}
		if err != nil {
			return hostDeclinedGates(req.Depth, fmt.Sprintf(
				"%s could not be readied for the re-run of %s-%s after the LLM fix: %v",
				a.environmentLabel(), pkg, version, err)), nil
		}
	}
	second := buildAttempt{pkg: pkg}
	deps.RunAttached = a.recordingRunner(ctx, &second)
	gates, err := validate.RunBuildGates(ctx, req, deps)
	if err != nil {
		return nil, fmt.Errorf("re-running the build gates for %s-%s after the LLM fix: %w", pkg, version, err)
	}
	second.settle(gates)
	if second.err != nil {
		return nil, fmt.Errorf("%w (the build fixer edited the staged ebuild and the %s gate still failed on the re-run: %v)",
			first.err, gate, second.err) //nolint:errorlint // secondary error is context; wrapping it would let errors.Is match it
	}

	result.Fixed = true
	result.FixSummary = summary
	repaired := fmt.Sprintf(i18n.T("LLM build fixer repaired %s-%s using %s: %s"), pkg, version, fixer.FormatModelUsed(fixRes.Model), summary)
	a.logger().Info("LLM build fixer repaired the staged ebuild",
		"package", pkg, "version", version, "model", fixer.FormatModelUsed(fixRes.Model), "summary", summary)
	a.reporter.Log("info", repaired)
	return gates, nil
}

// gateForDepth names the deepest gate a depth runs, which is the gate a repair is
// asked to fix when none of them reports that it failed. It is spelled through
// the same table the reach calculation reads, so the gate NAMED to the fixer and
// the gate the authoritative re-run decides on cannot drift apart — a fixer told
// to fix configure followed by a re-run of a shallower phase would produce a
// green that proves nothing.
func gateForDepth(d validate.Depth) string {
	// The zero value is the gate of the shallowest rung that builds anything: a
	// depth below it reaches no build and therefore no repair, so this fallback
	// is unreachable from runBuildGates rather than a guess it relies on.
	gate, best := validate.GatePatches, validate.DepthNone
	for name, rung := range gateDepths {
		if rung <= d && rung > best {
			gate, best = name, rung
		}
	}
	return gate
}

// backendCommand is the command a build child runs as: the argv the gate built,
// wrapped by the build backend, through the applier's exec seam. Every child
// whose answer is evidence about the build (the gates, the dependency probe)
// goes through it, so the evidence comes from where the build runs.
func (a *Applier) backendCommand(ctx context.Context, name string, arg ...string) *exec.Cmd {
	name, arg = a.buildBackend.Wrap(name, arg)
	return a.execCommand(ctx, name, arg...)
}

// buildDeps assembles the seams the validate package's build gates run through,
// so no gate reaches exec.CommandContext or the real PATH on its own.
//
// runAttached is taken by the caller rather than set here: the build gates need
// the child's exit status, which RunBuildGates does not return, so the runner is
// the one seam each call wraps for itself (see recordingRunner).
func (a *Applier) buildDeps(runAttached func(cmd *exec.Cmd) ([]byte, error)) validate.BuildDeps {
	return validate.BuildDeps{
		ExecCommand:    a.backendCommand,
		RunAttached:    runAttached,
		LookPath:       a.lookPath,
		IsolationProbe: a.isolationProbe,
		SandboxProbe:   a.sandboxProbe,
	}
}

// recordDepthReached states, on the result, how far validation actually got and —
// when that is short of what was asked for — why.
//
// The "why" is the SKIPPED build gates' own reasons, deduplicated: one skip
// produces one sentence however many gates the cumulative ladder made it cover,
// and printing it three times would bury the atom the operator has to install.
func (a *Applier) recordDepthReached(result *ApplyResult, gates []validate.GateResult, requested validate.Depth) {
	reached := validate.DepthNone
	for _, gate := range gates {
		if gate.Outcome != validate.OutcomePass {
			continue
		}
		if rung, ok := gateDepths[gate.Gate]; ok && rung > reached && rung <= requested {
			reached = rung
		}
	}
	result.DepthReached = reached.String()

	if reasons := skippedBuildReasons(gates); reached < requested && len(reasons) > 0 {
		result.DepthReason += fmt.Sprintf("; %s was NOT reached: %s", requested, strings.Join(reasons, "; "))
	}
}

// refuseUnproved enforces require_proof: where configuration requires proof at
// the selected depth, a bump whose build gates were SKIPPED is refused instead
// of published with the unreached depth named.
//
// It names what stopped the gate, because without that the operator cannot make
// the bump publishable — "refused, proof required" alone would leave them with a
// sweep that stops and no way to unstick it.
func (a *Applier) refuseUnproved(gates []validate.GateResult, pkg, version string, depth validate.Depth) error {
	if !a.requireProof {
		return nil
	}
	reasons := skippedBuildReasons(gates)
	if len(reasons) == 0 {
		return nil
	}
	return fmt.Errorf("not promoted: proof at depth %s is required and the build gates of %s-%s did not run: %s",
		depth, pkg, version, strings.Join(reasons, "; "))
}

// refuseUndetermined refuses a bump one of whose gates had its question in
// hand and could not answer it (validate.GateResult.Undetermined): several
// archives of the version on disk and no telling which is the release's. A
// build gate's pass beside it does not answer that question, so publishing on
// it would publish a gate nobody ran as if it had passed.
func refuseUndetermined(gates []validate.GateResult, pkg, version string) error {
	for _, gate := range gates {
		if gate.Undetermined {
			return fmt.Errorf("not promoted: the %s gate of %s-%s could not run and no other gate answers for it: %s",
				gate.Gate, pkg, version, gate.Reason)
		}
	}
	return nil
}

// refuseOnInterrupt is the one invariant that dominates every published write:
// nothing derived from a cancelled context may be promoted.
//
// It exists because guarding the VERDICTS is what kept failing. Twice now an
// interrupt has reached promotion by a route the previous fix did not cover:
// through runStaticGates, which turns any validate.Run error — ctx.Err()
// included — into one SKIPPED option gate, and through DependenciesSatisfied,
// which turns a cancelled probe into SkippedGates with a nil error.
// PromotionDecision promotes on PASS-or-SKIPPED and cannot tell either list
// from a real one, because a gate list is the wrong shape for "you stopped me"
// — build.go states exactly that at its own guard.
//
// So the rule is enforced where the overlay is WRITTEN rather than where the
// verdict is reached. A future route that manufactures a promotable gate list
// out of a cancellation is then merely wrong, not publishing.
func (a *Applier) refuseOnInterrupt(ctx context.Context, pkg, version string) error {
	ctxErr := ctx.Err()
	if ctxErr == nil {
		return nil
	}
	return fmt.Errorf("not promoted: the run was interrupted before %s-%s reached the published overlay, "+
		"so nothing recorded here is a verdict on this candidate: %w", pkg, version, ctxErr)
}

// skippedBuildReasons collects the reason of every SKIPPED BUILD gate, in gate
// order and without repeats.
//
// It is restricted to the build gates on purpose. The option gate skips whenever
// the archive is not on disk and the QA gate whenever pkgcheck is absent, and
// neither says anything about whether this bump was BUILT — folding them in would
// make `require_proof` refuse every bump on a host without pkgcheck.
func skippedBuildReasons(gates []validate.GateResult) []string {
	var reasons []string
	seen := map[string]bool{}
	for _, gate := range gates {
		if gate.Outcome != validate.OutcomeSkipped {
			continue
		}
		if rung, ok := gateDepths[gate.Gate]; !ok || rung < validate.DepthPatches {
			continue
		}
		if reason := strings.TrimSpace(gate.Reason); reason != "" && !seen[reason] {
			seen[reason] = true
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

// hostDependencyGates asks this host's Portage whether it holds the
// candidate's build dependencies, and returns the declined gates and true when
// no build may run here.
//
// The third value is set, with the build allowed, when everything this host
// lacks is a coupled candidate of this same run (missingCoupledPartners): the
// caller then runs the phases that do not need it installed.
//
// The fourth is set, with the build allowed, when the resolve refused the
// candidate's REQUIRED_USE on a gap its published versions share and passed
// again on the newest implementation the candidate offers
// (requiredUseFallbackEnv): the caller builds with the same assignments.
func (a *Applier) hostDependencyGates(ctx context.Context, cand candidatePaths, pkg, version string, depth validate.Depth, deps validate.BuildDeps) ([]validate.GateResult, bool, *coupledPartnersMissing, []string) {
	scope := a.resolveScope()
	answer, err := validate.ResolveDependenciesIn(ctx, cand.repoRoot, pkg, version, scope, deps)
	missing := answer.Build
	satisfied := len(missing) == 0
	if err == nil && satisfied && len(answer.Runtime) > 0 {
		a.logger().Info("build gates: only runtime dependencies are missing on this host; the build phases run without them",
			"package", pkg, "version", version, "missing_runtime", answer.Runtime)
	}
	if answer.RuntimeErr != nil {
		a.logger().Warn("build gates: the resolve with runtime dependencies failed; the build phases run on the build dependencies alone",
			"package", pkg, "version", version, "err", answer.RuntimeErr)
	}
	switch {
	case err != nil:
		if env := a.requiredUseFallbackEnv(cand, pkg, err); env != nil {
			if gates, stop, ok := a.fallbackDependencyGates(ctx, cand, pkg, version, depth, deps, scope, env); ok {
				if stop {
					return gates, true, nil, nil
				}
				return nil, false, nil, env
			}
		}
		if gates, ok := a.requiredUseResolveFailure(cand, pkg, version, depth, err); ok {
			return gates, true, nil, nil
		}
		if res, ok := unsatisfiableDependencyFailure(pkg, version, err); ok {
			return append(candidateDeclinedGates(depth, fmt.Sprintf(
				"no build phase was run for %s-%s: one of its dependencies matches no ebuild (see the %s gate)",
				pkg, version, validate.GateDependencies)), res), true, nil, nil
		}
		// UNDETERMINED. The caller still skips, but must NOT name a missing
		// dependency, because it does not know of one.
		//
		// Declined = host. Without it PromotionDecision would read this
		// all-SKIPPED list as a candidate nothing measured and REFUSE the bump —
		// conflating "this host cannot tell" with "the bump is unproven". The probe failing to
		// answer is this machine's problem, not the ebuild's.
		// A REQUIRED_USE refusal the policy does not explain lands here too: it
		// is this host's USE, and the reason names the package and constraint.
		return hostDeclinedGates(depth, validate.UndeterminedDependenciesReason(pkg, version, err)), true, nil, nil
	case !satisfied:
		if partners := missingCoupledPartners(a.coupledPartners(pkg), missing, scope.Siblings.CPVs); partners != nil {
			a.logger().Info("build gates: only coupled candidates of this run are missing; running the phases up to patches without them",
				"package", pkg, "version", version, "missing_partners", partners.cpvs, "relation", "cooldown_with")
			return nil, false, partners, nil
		}
		if gates, ok := a.anyCompatGapGates(cand, pkg, version, depth, missing); ok {
			return gates, true, nil, nil
		}
		// A missing system account matters from src_install on, so the phases
		// below it run without it (validate.OnlyAccountsMissing).
		if depth < validate.DepthInstall && validate.OnlyAccountsMissing(missing) {
			a.logger().Info("build gates: only acct-group/acct-user packages are missing, which no phase before src_install reads; running the build phases without them",
				"package", pkg, "version", version, "missing", missing, "depth", depth.String())
			return nil, false, nil, nil
		}
		// Determined and unsatisfied. The atoms are named because
		// they are the operator's next action, and the promotion report says the
		// depth this bump therefore did not reach.
		//
		// Declined = host, the plainest host case: the operator's next
		// action is `emerge` on THIS BOX. Refusing here would make
		// `overlay autoupdate --apply` inert on any workstation that does not
		// already hold the bump's build dependencies, which is most of them.
		reason := fmt.Sprintf(
			"this host does not hold the build dependencies of %s-%s, so no build phase was run; %s to validate it here%s",
			pkg, version, validate.DependencyAction(missing), validate.RuntimeOnlyNote(answer.Runtime))
		// Except for a patch that no longer applies: that is the candidate's
		// fault with or without the dependencies, so it must not read as WAIT.
		if gates, ok := a.patchFailureGates(ctx, cand, pkg, version, depth, deps); ok {
			return gates, true, nil, nil
		}
		return hostDeclinedGates(depth, reason), true, nil, nil
	}
	return nil, false, nil, nil
}

// patchFailureGates asks the one build question a host without the
// dependencies can answer: do the candidate's patches apply
// (validate.PatchFailureWithoutDependencies).
func (a *Applier) patchFailureGates(ctx context.Context, cand candidatePaths, pkg, version string, depth validate.Depth, deps validate.BuildDeps) ([]validate.GateResult, bool) {
	attempt := buildAttempt{pkg: pkg}
	deps.RunAttached = a.recordingRunner(ctx, &attempt)
	gates, ok := validate.PatchFailureWithoutDependencies(ctx, a.buildRequest(ctx, cand, pkg, version, depth), deps)
	if ok {
		a.logger().Info("build gates: a patch does not apply; the missing build dependencies do not change that",
			"package", pkg, "version", version)
	}
	return gates, ok
}

// unsatisfiableDependencyFailure turns a pretend resolve that found no ebuild
// for one of the candidate's own dependencies into a FAILED dependencies gate.
// Nothing on any host can install such a candidate, so it is the candidate's
// fault: read as undetermined it was a host-declined skip, which
// PromotionDecision promotes beside any PASS, as if this host merely lacked it
// (dev-python/libvirt-python-12.10.0 pins app-emulation/libvirt:0/12.10.0, which
// no repository carried).
func unsatisfiableDependencyFailure(pkg, version string, err error) (validate.GateResult, bool) {
	var ude *validate.UnsatisfiableDependencyError
	if !errors.As(err, &ude) {
		return validate.GateResult{}, false
	}
	return validate.GateResult{
		Gate:    validate.GateDependencies,
		Outcome: validate.OutcomeFailed,
		Reason: fmt.Sprintf("emerge found no ebuild for %s, a dependency of %s-%s: %s; publish a matching %s first, or bump them together",
			ude.Atom, pkg, version, ude.Partner(), ude.Package),
		Findings: []validate.Finding{{Gate: validate.GateDependencies, Severity: validate.SeverityError, Detail: ude.Error()}},
		Declined: validate.DeclineCandidate,
	}, true
}
