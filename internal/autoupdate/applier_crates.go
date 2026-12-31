package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/distfiles"
	"github.com/obentoo/bentoolkit/internal/gentoo/cargocrates"
)

// maxCrateFindings caps how many crates of one kind the gate lists.
const maxCrateFindings = 20

// cratesGate compares the crates the staged candidate fetches with the ones
// its release's Cargo.lock requires. A bump copies CRATES and GIT_CRATES from
// the previous release, and nothing below compile notices that they are stale:
// cargo dies offline on the user's machine. ok is false for an ebuild that
// names no crate, which has no question to answer.
//
// Only a difference that was READ fails. What could not be read (no archive,
// no lock in it, no lock resembling the ebuild) is a SKIPPED: the release may
// ship no lock at all, as mesa does, and failing would hold every bump of such
// a package for good. It is logged as a WARN, or as INFO for that last case.
func (a *Applier) cratesGate(ctx context.Context, cand candidatePaths, pkg, version string) (validate.GateResult, bool) {
	content, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		// Every other gate reads this file and says so.
		return validate.GateResult{}, false
	}
	pn := filepath.Base(cand.pkgDir)
	pvr := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(cand.ebuildPath), pn+"-"), ".ebuild")
	ebuild := cargocrates.ParseEbuild(content, pn, pvr)

	names, namesErr := a.candidateDistNames(cand, pkg, version)
	bundles := crateBundles(names, ebuild)
	if len(ebuild.Crates) == 0 && len(ebuild.Git) == 0 && len(ebuild.Unresolved) == 0 && len(bundles) == 0 {
		return validate.GateResult{}, false
	}

	read, err := a.compareCrates(ctx, cand, ebuild, names, namesErr, bundles, pn, version)
	diff, member := read.diff, read.member
	if errors.Is(err, errNoCargoLock) {
		if res, ok := a.wrapCratesGate(ctx, read.archive, ebuild, pkg, version); ok {
			return res, true
		}
	}
	var partial *partialCratesError
	if err != nil && (!errors.As(err, &partial) || diff.Empty()) {
		level := slog.LevelWarn
		if errors.Is(err, errNoCargoLock) {
			// Nothing to fix and nothing to look at again: mesa says this on
			// every bump, and a daily WARN hides the ones that matter.
			level = slog.LevelInfo
		}
		a.logger().Log(ctx, level, "the crates were not checked against Cargo.lock", "package", pkg, "version", version, "err", err)
		return validate.GateResult{
			Gate:    validate.GateCrates,
			Outcome: validate.OutcomeSkipped,
			Reason:  fmt.Sprintf("the crates of %s-%s were not checked against its Cargo.lock: %v", pkg, version, err),
		}, true
	}
	if diff.Empty() {
		if res, low := a.rustMinimumGate(content, ebuild, read.distdir, pkg, version); low {
			return res, true
		}
		return validate.GateResult{
			Gate:    validate.GateCrates,
			Outcome: validate.OutcomePass,
			Reason:  fmt.Sprintf("%s-%s fetches every crate %s requires", pkg, version, member),
		}, true
	}
	findings := crateFindings(diff)
	return validate.GateResult{
		Gate:    validate.GateCrates,
		Outcome: validate.OutcomeFailed,
		Reason: fmt.Sprintf("%s-%s does not fetch what %s requires, so cargo would fail offline: %d missing in CRATES, %d stale and %d missing in GIT_CRATES (%s)",
			pkg, version, member, len(diff.MissingCrates), len(diff.StaleGit), len(diff.MissingGit), findings[0].Detail),
		Findings: findings,
		Declined: validate.DeclineCandidate,
	}, true
}

// errNoCargoLock says the release ships no lock, so no comparison exists.
var errNoCargoLock = errors.New("holds no Cargo.lock")

// partialCratesError says the crates were compared without part of the
// ebuild's list: a difference found is real, the absence of one proves nothing.
type partialCratesError struct{ cause error }

func (e *partialCratesError) Error() string { return e.cause.Error() }
func (e *partialCratesError) Unwrap() error { return e.cause }

// cratesRead is one comparison of an ebuild with the Cargo.lock of its release.
type cratesRead struct {
	diff cargocrates.Diff
	// member names the lock compared, body is its text and lock its content.
	member string
	body   []byte
	lock   cargocrates.Lock
	// others are the archive's remaining locks.
	others []cargocrates.Lock
	// distdir is where the archive was found.
	distdir string
	// archive is set only when it holds no lock (errNoCargoLock).
	archive string
}

// wrapCratesGate answers for a release that ships no Cargo.lock but builds its
// crates with Meson, as mesa does: each subprojects/*-rs.wrap names the crate
// version the build looks for, and an ebuild that fetches another one fails
// offline. ok is false when the wraps cannot answer: none was read, or none is
// a crate the ebuild lists.
func (a *Applier) wrapCratesGate(ctx context.Context, archive string, ebuild cargocrates.Ebuild, pkg, version string) (validate.GateResult, bool) {
	body, err := validate.CrateWraps(ctx, archive)
	if err != nil {
		a.logger().Warn("the crate wraps were not read", "package", pkg, "version", version, "archive", archive, "err", err)
		return validate.GateResult{}, false
	}
	moved, matched := cargocrates.CompareWraps(cargocrates.ParseWraps(body), ebuild)
	switch {
	case len(moved) > 0:
		findings := crateFindings(cargocrates.Diff{MissingCrates: moved})
		return validate.GateResult{
			Gate:    validate.GateCrates,
			Outcome: validate.OutcomeFailed,
			Reason: fmt.Sprintf("%s-%s does not fetch what its subprojects/*-rs.wrap require, so meson would fail offline: %d missing in CRATES (%s)",
				pkg, version, len(moved), findings[0].Detail),
			Findings: findings,
			Declined: validate.DeclineCandidate,
		}, true
	case matched == 0 || matched < len(ebuild.Crates) || len(ebuild.Unresolved) > 0:
		return validate.GateResult{}, false
	}
	return validate.GateResult{
		Gate:    validate.GateCrates,
		Outcome: validate.OutcomePass,
		Reason:  fmt.Sprintf("the %d crates of %s-%s are at the versions its subprojects/*-rs.wrap name", matched, pkg, version),
	}, true
}

// compareCrates finds the candidate's archive, picks the Cargo.lock the ebuild
// was written from and compares them.
func (a *Applier) compareCrates(ctx context.Context, cand candidatePaths, ebuild cargocrates.Ebuild,
	names []string, namesErr error, bundles []string, pn, version string) (cratesRead, error) {
	var none cratesRead
	if namesErr != nil {
		return none, namesErr
	}
	distdir, ok := distfiles.Locate(ctx, a.staticGateDistdir(cand), "")
	if !ok {
		return none, errors.New("no distfile directory was found")
	}
	archive, err := validate.FindNamedDistfile(names, distdir, pn, version)
	if err != nil {
		return none, err
	}
	found, err := validate.CargoLocks(ctx, archive)
	if err != nil {
		return none, err
	}
	if len(found) == 0 {
		return cratesRead{archive: archive}, fmt.Errorf("%s %w", filepath.Base(archive), errNoCargoLock)
	}

	var partial error
	if len(ebuild.Unresolved) > 0 {
		partial = fmt.Errorf("the ebuild names crates this gate cannot evaluate: %s", strings.Join(ebuild.Unresolved, " "))
	}
	var bundled []string
	for _, name := range bundles {
		crates, err := bundledCrates(ctx, filepath.Join(distdir, name))
		if err != nil {
			partial = err
			continue
		}
		bundled = append(bundled, crates...)
	}

	var locks []cargocrates.Lock
	var parsed []validate.CargoLock
	for _, f := range found {
		lock, err := cargocrates.ParseLock(f.Body)
		if err != nil {
			// A test fixture may be malformed on purpose; the one built is not.
			a.logger().Debug("unreadable Cargo.lock", "archive", archive, "member", f.Member, "err", err)
			continue
		}
		locks = append(locks, lock)
		parsed = append(parsed, f)
	}
	at := cargocrates.Closest(locks, ebuild, bundled, partial != nil)
	if at < 0 {
		return none, fmt.Errorf("none of the %d Cargo.lock in %s resembles the ebuild's crates", len(found), filepath.Base(archive))
	}
	read := cratesRead{
		diff:    cargocrates.Compare(locks[at], ebuild, bundled),
		member:  parsed[at].Member,
		body:    parsed[at].Body,
		lock:    locks[at],
		others:  slices.Delete(slices.Clone(locks), at, at+1),
		distdir: distdir,
	}
	if partial != nil {
		// The unread part may hold any of these; a stale pin is stale anyway.
		read.diff.MissingCrates, read.diff.MissingGit = nil, nil
		return read, &partialCratesError{cause: partial}
	}
	return read, nil
}

// candidateDistNames names the candidate's distfiles, from the staged Manifest
// when the manifest step wrote one and from the published one otherwise.
func (a *Applier) candidateDistNames(cand candidatePaths, pkg, version string) ([]string, error) {
	if stagedTreeNamesArchive(cand) {
		return distfiles.ReadManifestDistFilenames(filepath.Join(cand.pkgDir, "Manifest"))
	}
	return publishedDistNames(a.overlayPath, pkg, version)(cand.pkgDir)
}

// crateBundles returns the prebuilt crates tarballs the ebuild fetches. A
// Manifest covers every version of the package, so a name counts only when the
// ebuild's own text spells it; a name built by an expansion this cannot follow
// is taken when it is the only one.
func crateBundles(names []string, ebuild cargocrates.Ebuild) []string {
	var all, mine []string
	for _, name := range names {
		if !strings.Contains(name, "-crates.tar") {
			continue
		}
		all = append(all, name)
		if ebuild.Mentions(name) {
			mine = append(mine, name)
		}
	}
	if len(mine) == 0 && len(all) == 1 {
		return all
	}
	return mine
}

// bundledCrates returns the crates a prebuilt crates tarball holds, as
// "name-version".
func bundledCrates(ctx context.Context, archive string) ([]string, error) {
	seen := map[string]bool{}
	var crates []string
	err := validate.VisitArchiveNames(ctx, archive, func(name string) {
		if crate, ok := cargocrates.BundledCrate(name); ok && !seen[crate] {
			seen[crate] = true
			crates = append(crates, crate)
		}
	})
	if err != nil {
		return nil, err
	}
	if len(crates) == 0 {
		return nil, fmt.Errorf("%s names no crate in its index", filepath.Base(archive))
	}
	return crates, nil
}

// crateFindings lists a difference, stale pins first: each says what to write.
func crateFindings(d cargocrates.Diff) []validate.Finding {
	var findings []validate.Finding
	add := func(total int, what string, detail func(i int) string) {
		for i := range min(total, maxCrateFindings) {
			findings = append(findings, validate.Finding{Gate: validate.GateCrates, Severity: validate.SeverityError, Detail: detail(i)})
		}
		if total > maxCrateFindings {
			findings = append(findings, validate.Finding{Gate: validate.GateCrates, Severity: validate.SeverityError,
				Detail: fmt.Sprintf("and %d more %s", total-maxCrateFindings, what)})
		}
	}
	add(len(d.StaleGit), "stale in GIT_CRATES", func(i int) string {
		s := d.StaleGit[i]
		return fmt.Sprintf("GIT_CRATES %s: ebuild %s, Cargo.lock %s", s.Name, s.Have, s.Want)
	})
	add(len(d.MissingGit), "missing in GIT_CRATES", func(i int) string {
		return fmt.Sprintf("GIT_CRATES lacks %s at %s", d.MissingGit[i].Name, d.MissingGit[i].Commit)
	})
	add(len(d.MissingCrates), "missing in CRATES", func(i int) string {
		return "CRATES lacks " + d.MissingCrates[i]
	})
	return findings
}
