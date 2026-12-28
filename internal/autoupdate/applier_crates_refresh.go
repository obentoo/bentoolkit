package autoupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/procgroup"
	"github.com/obentoo/bentoolkit/internal/common/scratch"
	"github.com/obentoo/bentoolkit/internal/gentoo/cargocrates"
)

const (
	pycargoebuildTool = "pycargoebuild"
	// pycargoebuildTimeout bounds one run, which downloads the new crates one
	// after another.
	pycargoebuildTimeout = 10 * time.Minute
	// crateLicenseMarker is the comment pycargoebuild finds the crates'
	// LICENSE by. Without it the licences would go stale in silence.
	crateLicenseMarker = "# Dependent crate licenses\n"
	// maxToolOutput is how much of a failed run's output the note quotes.
	maxToolOutput = 600
)

// refreshCrates rewrites the staged ebuild's CRATES when it does not cover the
// release's Cargo.lock, and manifests the result. pycargoebuild does the
// rewriting because the crates' licences change with the list.
//
// It never fails the bump and never leaves a half-done edit: when the rewrite
// is not possible, or does not end in a list that covers the lock, the ebuild
// and its Manifest are put back, result.CratesNote says why, and the crates
// gate fails the candidate as it would have without this step.
//
// A tree the operator edited is taken as it stands.
func (a *Applier) refreshCrates(ctx context.Context, cand candidatePaths, pkg, version, distdir string, result *ApplyResult) {
	if !cand.staged || a.adoptedRoot != "" {
		return
	}
	cand.fetchedDistdir = distdir
	before, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return
	}
	pn := filepath.Base(cand.pkgDir)
	pvr := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(cand.ebuildPath), pn+"-"), ".ebuild")
	ebuild := cargocrates.ParseEbuild(before, pn, pvr)
	if len(ebuild.Crates) == 0 {
		return
	}
	names, namesErr := a.candidateDistNames(cand, pkg, version)
	bundles := crateBundles(names, ebuild)
	read, err := a.compareCrates(ctx, cand, ebuild, names, namesErr, bundles, pn, version)
	if err != nil || len(read.diff.MissingCrates) == 0 {
		// The gate reports what could not be compared; a stale git pin alone
		// is a person's to move.
		return
	}
	if err := a.refreshable(before, ebuild, read, bundles); err != nil {
		result.CratesNote = "CRATES was not rewritten: " + err.Error()
		return
	}

	manifestPath := filepath.Join(cand.pkgDir, "Manifest")
	manifest, err := os.ReadFile(manifestPath) //nolint:gosec // G304: the staged tree's own Manifest
	if err != nil {
		result.CratesNote = fmt.Sprintf("CRATES was not rewritten: %v", err)
		return
	}
	a.reporter.TaskStage(pkg, "crates")
	added, removed, err := a.rewriteCrates(ctx, cand, pkg, version, distdir, read, ebuild, result)
	if err != nil {
		result.CratesNote = fmt.Sprintf("CRATES was not rewritten: %v", err)
		a.logger().Warn("CRATES could not be rewritten from Cargo.lock", "package", pkg, "version", version, "err", err)
		if err := errors.Join(os.WriteFile(cand.ebuildPath, before, 0o644), //nolint:gosec // G306: an ebuild is world-readable
			os.WriteFile(manifestPath, manifest, 0o644)); err != nil { //nolint:gosec // G306: so is a Manifest
			a.logger().Error("the staged ebuild could not be put back", "package", pkg, "version", version, "err", err)
		}
		return
	}
	result.CratesNote = fmt.Sprintf("CRATES was rewritten from %s by %s: %d added, %d removed", read.member, pycargoebuildTool, added, removed)
	a.logger().Info("CRATES rewritten from Cargo.lock", "package", pkg, "version", version, "lock", read.member, "added", added, "removed", removed)
	a.reporter.Log("info", fmt.Sprintf(i18n.T("%s-%s: CRATES rewritten from Cargo.lock (%d added, %d removed)"), pkg, version, added, removed))
}

// refreshable says why the list must stay a person's to change, or nil.
func (a *Applier) refreshable(content []byte, ebuild cargocrates.Ebuild, read cratesRead, bundles []string) error {
	if len(bundles) > 0 {
		return fmt.Errorf("the ebuild also fetches a crates tarball (%s), which has to be built again", strings.Join(bundles, " "))
	}
	if len(read.diff.StaleGit) > 0 || len(read.diff.MissingGit) > 0 {
		return errors.New("its git dependencies moved too, and GIT_CRATES is changed by hand")
	}
	if !bytes.Contains(content, []byte(crateLicenseMarker)) {
		return fmt.Errorf("the ebuild lacks the comment %q above the crates' LICENSE+=", strings.TrimSpace(crateLicenseMarker))
	}
	if orphans := cargocrates.Orphans(ebuild, read.lock, read.others); len(orphans) > 0 {
		return fmt.Errorf("the ebuild lists crates of another Cargo.lock of the release (%s)", strings.Join(orphans[:min(len(orphans), 5)], " "))
	}
	if _, err := a.lookPath(pycargoebuildTool); err != nil {
		return fmt.Errorf("%s is not installed (app-portage/pycargoebuild)", pycargoebuildTool)
	}
	return nil
}

// rewriteCrates runs pycargoebuild on the staged ebuild, checks what it wrote
// and manifests the package again.
func (a *Applier) rewriteCrates(ctx context.Context, cand candidatePaths, pkg, version, distdir string,
	read cratesRead, old cargocrates.Ebuild, result *ApplyResult) (added, removed int, err error) {
	dir, err := scratch.Make(fixSandboxRoot(ctx), scratchCargoLock, a.logger())
	if err != nil {
		return 0, 0, fmt.Errorf("creating a directory for Cargo.lock: %w", err)
	}
	defer func() {
		if err := scratch.Remove(dir); err != nil {
			a.logger().Warn("could not remove a scratch directory", "dir", dir, "err", err)
		}
	}()
	// The tool reads a package's Cargo.toml only to find the lock beside it,
	// and refuses a workspace root. This one stands in for any layout.
	if err := errors.Join(
		os.WriteFile(filepath.Join(dir, "Cargo.toml"), []byte("[package]\nname = \"bentoo-crates\"\nversion = \"0.0.0\"\n"), 0o600),
		os.WriteFile(filepath.Join(dir, "Cargo.lock"), read.body, 0o600)); err != nil {
		return 0, 0, fmt.Errorf("writing Cargo.lock for %s: %w", pycargoebuildTool, err)
	}

	runCtx, cancel := context.WithTimeout(ctx, pycargoebuildTimeout)
	defer cancel()
	cmd := a.execCommand(runCtx, pycargoebuildTool, "--fill-crates", "--no-manifest",
		"--distdir", distdir, "--input", cand.ebuildPath, dir)
	procgroup.Group(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := procgroup.Result(cmd, cmd.Run()); err != nil {
		if runCtx.Err() != nil {
			err = runCtx.Err()
		}
		return 0, 0, fmt.Errorf("%s: %w: %s", pycargoebuildTool, err, outputTail(out.String()))
	}

	after, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return 0, 0, fmt.Errorf("reading the rewritten ebuild: %w", err)
	}
	pn := filepath.Base(cand.pkgDir)
	pvr := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(cand.ebuildPath), pn+"-"), ".ebuild")
	ebuild := cargocrates.ParseEbuild(after, pn, pvr)
	if diff := cargocrates.Compare(read.lock, ebuild, nil); !diff.Empty() || len(ebuild.Unresolved) > 0 {
		return 0, 0, fmt.Errorf("%s left %d crates of %s out", pycargoebuildTool, len(diff.MissingCrates)+len(diff.MissingGit)+len(diff.StaleGit), read.member)
	}
	if !maps.Equal(old.Git, ebuild.Git) {
		return 0, 0, fmt.Errorf("%s changed GIT_CRATES, which is changed by hand", pycargoebuildTool)
	}

	// The first manifest's records stand: only the new crates are digested, and
	// the tool checked each against the lock's own checksum.
	sw := a.sweeperFor(result)
	sw.completeManifest = true
	if _, err := a.runManifestForIn(ctx, sw, distdir, cand, pkg, version); err != nil {
		return 0, 0, fmt.Errorf("the rewritten ebuild has no Manifest: %w", err)
	}
	return notIn(ebuild.Crates, old.Crates), notIn(old.Crates, ebuild.Crates), nil
}

// notIn counts the entries of have that other lacks.
func notIn(have, other []string) int {
	n := 0
	for _, c := range have {
		if !slices.Contains(other, c) {
			n++
		}
	}
	return n
}

// outputTail is the end of a tool's output on one line.
func outputTail(s string) string {
	s = strings.ToValidUTF8(strings.Join(strings.Fields(s), " "), "")
	if len(s) > maxToolOutput {
		s = "…" + strings.ToValidUTF8(s[len(s)-maxToolOutput:], "")
	}
	return s
}

// withCratesNote adds what refreshCrates did to the reason of the crates gate.
func withCratesNote(gates []validate.GateResult, result *ApplyResult) []validate.GateResult {
	if result == nil || result.CratesNote == "" {
		return gates
	}
	for i := range gates {
		if gates[i].Gate == validate.GateCrates {
			gates[i].Reason += "; " + result.CratesNote
		}
	}
	return gates
}

// rustMinimumGate fails a candidate whose RUST_MIN_VER is older than the Rust a
// crate it builds declares: Portage would then accept a compiler that cargo
// refuses. low is false when the minimum holds or cannot be told, which is not
// this gate's to stop a bump for. A crate that cannot be read is logged.
func (a *Applier) rustMinimumGate(content []byte, ebuild cargocrates.Ebuild, distdir, pkg, version string) (res validate.GateResult, low bool) {
	have, declared, ok := cargocrates.EbuildRustMin(content)
	if !ok {
		return res, false
	}
	source := "RUST_MIN_VER is " + have.String()
	if !declared {
		gentoo := a.gentooPath
		if gentoo == "" {
			gentoo = defaultGentooRepo
		}
		eclass, err := os.ReadFile(filepath.Join(gentoo, "eclass", "cargo.eclass")) //nolint:gosec // G304: a fixed name under the configured ::gentoo
		if err != nil {
			return res, false
		}
		if have, ok = cargocrates.EclassRustMin(eclass); !ok {
			return res, false
		}
		source = "RUST_MIN_VER is not set and cargo.eclass's default is " + have.String()
	}

	want, by, unread := have, "", 0
	for _, crate := range ebuild.Crates {
		if !cargocrates.BuiltOnLinux(crate) {
			continue
		}
		v, ok, err := crateRustVersion(filepath.Join(distdir, crate+".crate"), crate)
		if err != nil {
			unread++
			a.logger().Debug("the crate's rust-version was not read", "package", pkg, "crate", crate, "err", err)
			continue
		}
		if ok && want.Less(v) {
			want, by = v, crate
		}
	}
	if unread > 0 {
		a.logger().Warn("the minimum Rust was compared without some crates", "package", pkg, "version", version, "unread", unread)
	}
	if by == "" {
		return res, false
	}
	detail := fmt.Sprintf("%s, but %s needs Rust %s: set RUST_MIN_VER=%q in the published ebuild, which the next check copies", source, by, want, want)
	return validate.GateResult{
		Gate:     validate.GateCrates,
		Outcome:  validate.OutcomeFailed,
		Reason:   fmt.Sprintf("%s-%s accepts a Rust its crates refuse: %s", pkg, version, detail),
		Findings: []validate.Finding{{Gate: validate.GateCrates, Severity: validate.SeverityError, Detail: detail}},
		Declined: validate.DeclineCandidate,
	}, true
}

func crateRustVersion(path, crate string) (cargocrates.RustVersion, bool, error) {
	f, err := os.Open(path) //nolint:gosec // G304: a crate of the ebuild in the run's own distdir
	if err != nil {
		return cargocrates.RustVersion{}, false, err
	}
	defer func() { _ = f.Close() }()
	return cargocrates.CrateRustVersion(f, crate)
}
