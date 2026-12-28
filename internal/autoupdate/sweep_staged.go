package autoupdate

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"sort"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/distfiles"
	"github.com/obentoo/bentoolkit/internal/common/procgroup"
	"github.com/obentoo/bentoolkit/internal/common/scratch"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

// runStagedManifestIn regenerates the Manifest of a STAGED package directory —
// the `<category>/<package>/` inside the single-package repo validate.Stage
// builds — without any shared directory of the host changing while it runs.
//
// It is not runManifest with another cmd.Dir: runManifest's LockFetch,
// Quarantine and RecordFetchScope guard a distdir the whole machine shares, and
// Quarantine would move aside the HOST'S distfiles a staged Manifest does not
// name yet. A private distdir has nothing for them to guard; only the cache
// seeding stays (seedStagedDistdir), re-pointed to read the shared directories only.
//
// suppliedDistdir "" creates a private distdir under fixSandboxRoot (not
// os.TempDir: /tmp may be a tmpfs, landing distfiles in RAM). A non-empty one —
// the post-fix re-check, given the directory the LLM fixer downloaded into — is
// used AS IT STANDS: no seeding, and `--force` so pkgdev recomputes the agent's
// digests rather than accepting its complete Manifest.
//
// The caller removes the returned distdir, on every path including errors: the
// same run's static gates read the fetched archive from it, and removing it here
// once let them read the shared distdir, report SKIPPED and publish unread.
func (s *sweeper) runStagedManifestIn(ctx context.Context, suppliedDistdir, stagedPkgDir, pkg, version string) (string, error) {
	// These two return suppliedDistdir rather than a literal "": on the ordinary
	// path it IS "", byte for byte what they always returned, and on the supplied
	// path the directory is known before the first check runs, so there is no
	// return here that could lose it.
	if _, _, ok := ebuilds.SplitPkgAtom(pkg); !ok {
		return suppliedDistdir, fmt.Errorf("%w: invalid package name format: %s", ErrManifestFailed, pkg)
	}
	if stagedPkgDir == "" {
		return suppliedDistdir, fmt.Errorf("%w: no staged package directory for %s-%s", ErrManifestFailed, pkg, version)
	}

	distdir := suppliedDistdir
	supplied := distdir != ""
	if !supplied {
		// The private distdir. Read through the fixSandboxRoot var, never through
		// distfiles.TempRoot directly: the production value asks the host a question
		// (PORTAGE_TMPDIR) and a test must be able to answer it without a portageq on
		// the machine running the suite. "" is a valid answer and means os.TempDir(),
		// which is what os.MkdirTemp already means by an empty root.
		sandboxRoot := fixSandboxRoot(ctx)
		var err error
		distdir, err = scratch.Make(sandboxRoot, scratchStagedDistfiles, s.log)
		if err != nil {
			return "", fmt.Errorf("%w: creating a private distdir for %s-%s under %q: %w",
				ErrManifestFailed, pkg, version, sandboxRoot, err)
		}
	}
	// From here down every return carries `distdir`, including the failing ones:
	// the directory now exists, and the caller cannot remove what it was not told
	// about. Removal stays mandatory — a sweep over forty packages keeping every
	// tarball would fill the scratch filesystem — it just happens in the caller,
	// after the gates have read.

	// The names this version is expected to need, derived from the PUBLISHED
	// package (see stagedExpectedDistfiles): the staged tree holds the candidate
	// ebuild alone, so it has nothing to derive from. The list is legitimately
	// empty (an upstream that renames its archive gives nothing to guess from),
	// and empty simply means nothing to reuse: pkgdev downloads as it would have.
	//
	// Not on a supplied directory, which arrives holding this run's own downloads:
	// seeding it would plant a symlink beside the bytes — a second claim that
	// dangles once its cache entry goes — rather than supply an answer.
	if !supplied {
		expected := s.stagedExpectedDistfiles(pkg, version)
		if len(expected) > 0 {
			for _, src := range s.stagedDistfileSources(ctx, distdir) {
				s.reportPrepopulated(pkg, src, s.seedStagedDistdir(pkg, version, distdir, src, expected))
			}
		}
	}

	// A download slot for everything below that fetches: the authenticated
	// prefetch, the vendor tarball and pkgdev itself. Waiting for it spends none
	// of the run's budget, because the watch starts once it is held.
	release, err := s.takeManifestSlot(ctx, pkg)
	if err != nil {
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s: %w", ErrManifestFailed, pkg, version, err)
	}
	defer release()

	// Serial-gated packages: pkgdev cannot fetch their distfile from SRC_URI, so
	// the vendor's download form is submitted with the serial and the file is put
	// where pkgdev will digest it. A package without a [meta] fetch block, and a
	// sweeper built without configs at all, are both no-ops. It writes into the
	// distdir — private either way, this call's or the caller's — and it needs no
	// cleanup branch of its own for the same reason nothing else here does: the
	// returned path carries it to the caller, whose removal covers every path.
	// It runs on the supplied path too: pkgdev, the agent's tool as well, cannot
	// fetch such a file, and `--force` re-digests from scratch, so it must be here.
	if err := s.prefetchAuthDistfile(ctx, pkg, version, distdir); err != nil {
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s: %w", ErrManifestFailed, pkg, version, err)
	}

	// A Go vendor tarball nobody serves yet is generated into the distdir here,
	// so pkgdev digests it rather than failing to fetch it. On the supplied path
	// the tarball a first run generated is already in the directory, so this
	// run produces nothing and the sink keeps the first outcome.
	stagedRoot := filepath.Dir(filepath.Dir(stagedPkgDir))
	vendored, err := s.prepareVendorDistfile(ctx, stagedRoot, pkg, version, distdir)
	if err != nil {
		return distdir, err
	}
	if (vendored.Generated || vendored.ProbeFailed) && s.vendorSink != nil {
		*s.vendorSink = vendored
	}

	// Bound the invocation exactly as the apply path does: a stalled distfile
	// fetch must not hang a gate forever, a slow one is not stopped while it
	// progresses, and cancelling either the parent (SIGINT) or the watch stops
	// pkgdev and every process it started, within procgroup.GracePeriod. The
	// distdir is private here, so its growth is this run's alone.
	opCtx, watch := withManifestWatch(ctx, s.manifestLimits, func() int64 { return distdirBytes(distdir) })
	defer watch.stop()

	// Before anything asks for them by their public address: a file only this
	// overlay publishes and nobody has uploaded yet ends the step here.
	planned := s.stagedDistfiles(opCtx, stagedRoot, pkg, version)
	if err := s.requireOwnDistfiles(opCtx, distdir, planned); err != nil {
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s: %w", ErrManifestFailed, pkg, version, err)
	}

	// Portage fetches one package's distfiles one after another, so the
	// missing ones are downloaded here in parallel first. Under the watch, so
	// both limits bound it and its bytes count as progress; after the seeding
	// and the vendor step, so it fetches only what is still absent. Best
	// effort: whatever it could not fetch, pkgdev fetches below.
	mirror, err := s.prefetchWithMirror(opCtx, pkg, version, distdir, planned)
	if err != nil {
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s: %w", ErrManifestFailed, pkg, version, err)
	}

	// `--force` ONLY where the caller supplied the directory. There it is the
	// whole point — a complete Manifest is not re-manifested without it, so the
	// re-check would accept the agent's digests and fetch nothing. The files are
	// already where pkgdev looks, so it re-digests rather than re-fetches.
	// Here it would be a demand to redo work pkgdev has correctly decided is
	// already done, so the ordinary path's argv stays exactly what it was.
	// An adopted repair tree is the other complete Manifest: forced too, or
	// pkgdev fetches nothing and the gates read no archive of the candidate.
	args := s.stagedManifestArgs(supplied, distdir)

	// pkgdev discovers the ebuild from its own working directory, so cmd.Dir is
	// what decides WHICH package is manifested. Anything but the staged directory
	// here would manifest the published one — the opposite of what staging is for.
	cmd := s.execCommand(opCtx, "pkgdev", args...)
	cmd.Dir = stagedPkgDir
	// Group mode, for the reason runManifest gives: pkgdev's fetchers hold the
	// output pipe, so stopping pkgdev alone would leave the gate waiting on them.
	// Group owns cmd.Cancel and cmd.WaitDelay; cmd.Stdin stays nil (/dev/null).
	procgroup.Group(cmd)

	// Streamed live as TaskLine events under the package's own task id, and
	// captured into the error's *ChildRunError, so a red gate says what pkgdev
	// said. The capture keeps the tail; the spill keeps everything for the
	// run's log file and is removed on every return. One writer for both
	// streams gives the child a single pipe, which keeps the bytes in the
	// order CombinedOutput would have them.
	sc := tui.NewStreamCapture(s.reporter, pkg, tui.StreamStdout)
	spill := s.openChildRunSpill()
	defer func() {
		if err := spill.discard(); err != nil {
			s.log.Warn("could not remove the child run's spill file; it holds unmasked output",
				"package", pkg, "error", err)
		}
	}()
	out := io.MultiWriter(spill.tee(sc), watch)
	cmd.Stdout = out
	cmd.Stderr = out
	// A lingering helper after a 0 exit is a success, not exec.ErrWaitDelay.
	runErr := procgroup.Result(cmd, cmd.Run())
	_ = sc.Close()
	if runErr != nil {
		// ErrManifestFailed first, because the promotion decision classifies on
		// that sentinel; the package and version next, because inside a sweep one
		// line of output has to say which of forty packages it belongs to. The
		// output travels in the *ChildRunError, not in the text: the text stays
		// one line, and the run's whole output is in its log file. A supplied
		// distdir is the post-fix re-check, so that is the run it names.
		label := childRunFirstManifest
		if supplied {
			label = childRunManifestRecheck
		}
		run := s.newChildRunError(label, pkg, version, sc.Captured(), spill, runErr)
		if fired := manifestLimitFired(ctx, opCtx); fired != nil {
			return distdir, fmt.Errorf("%w: staged manifest for %s-%s in %s: %w: %w",
				ErrManifestFailed, pkg, version, stagedPkgDir, fired, run)
		}
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s in %s: %w",
			ErrManifestFailed, pkg, version, stagedPkgDir, run)
	}
	// pkgdev digests whatever the server sent, and a new version has no
	// published digest to contradict it.
	if err := s.checkDistfileIdentity(pkg, version, distdir, planned); err != nil {
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s: %w", ErrManifestFailed, pkg, version, err)
	}
	if err := s.reportMirror(mirror, distdir); err != nil {
		return distdir, fmt.Errorf("%w: staged manifest for %s-%s: %w", ErrManifestFailed, pkg, version, err)
	}
	return distdir, nil
}

// stagedManifestArgs is the pkgdev argv of the staged manifest step.
func (s *sweeper) stagedManifestArgs(supplied bool, distdir string) []string {
	args := []string{"manifest"}
	if (supplied || s.forceManifest) && !s.completeManifest {
		args = append(args, "--force")
	}
	return append(args, "--distdir", distdir)
}

// seedStagedDistdir puts the expected distfiles src holds into the private
// distdir and returns how many it placed. Failures are logged, never fatal:
// pkgdev downloads whatever is missing.
//
// A forced run gets regular-file COPIES, an ordinary run symlinks. Under
// --force pkgcore keeps the Manifest's size and verifies the distdir entry
// against it, and snakeoil measures size with lstat: a symlink reads as the
// length of its target path, "file is too small", so pkgcore re-fetches and
// fails even though the target is the right file. An ordinary run never
// verifies an entry the Manifest already lists, and digests a new one through
// the link. A copy, not a hardlink: protected_hardlinks refuses portage-owned
// cache files, and a shared inode would let a resumed wget write into the
// cache. CopyFromSources uses copy_file_range, a reflink on btrfs and XFS.
func (s *sweeper) seedStagedDistdir(pkg, version, distdir, src string, expected []string) int {
	if !s.forceManifest {
		return distfiles.PrepopulateFromCache(distdir, src, expected)
	}
	copied, failures := distfiles.CopyFromSources(distdir, []string{src}, expected)
	for _, f := range failures {
		s.log.Warn("could not copy a cached distfile into the staged distdir; pkgdev will download it",
			"package", pkg, "version", version, "file", f.Name, "source", f.Source, "error", f.Err)
	}
	return copied
}

// stagedExpectedDistfiles names the distfiles a staged candidate of pkg at
// version is expected to need. It asks expectedDistfiles of the PUBLISHED
// package directory, never of the staged one: validate.Stage carries the
// candidate ebuild alone, so the staged tree has no Manifest and no older
// version to substitute from, and would yield nothing but the authenticated
// fetch's filename. The published directory is read, never written, and still
// holds the current version until promotion.
//
// An atom that does not split, or a published directory with no Manifest or no
// ebuild, yields what expectedDistfiles yields for it: at most the
// authenticated fetch's filename.
func (s *sweeper) stagedExpectedDistfiles(pkg, version string) []string {
	category, pkgName, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil
	}
	publishedDir := filepath.Join(s.overlayPath, category, pkgName)
	manifestNames := distfiles.ParseManifestDistFilenames(filepath.Join(publishedDir, "Manifest"))
	expected := s.expectedDistfiles(pkg, publishedDir, pkgName, manifestNames, []string{version})
	// Plus the published names that carry no version at all — the crates of a
	// Rust package, a data archive shared by every release. expectedDistfiles
	// keeps only names a version could be substituted into, so a new zed
	// re-downloaded its ~1450 crates with every one already in the cache. Only
	// here, where the names are only read FROM the shared directories into a
	// private one; on the published path they would widen the lock, the
	// quarantine and the cleanup scope over the host's DISTDIR.
	olds := otherEbuildVersions(publishedDir, pkgName, []string{version})
	free := versionFreeDistNames(manifestNames, olds)
	if len(free) == 0 {
		return expected
	}
	seen := make(map[string]bool, len(expected)+len(free))
	out := make([]string, 0, len(expected)+len(free))
	for _, name := range append(expected, free...) {
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	sort.Strings(out)
	return out
}

// versionFreeDistNames returns the names in which none of the on-disk versions
// olds occurs (with the same digit boundaries substituteVersion uses). With no
// old version there is nothing to tell a versioned name from a free one, so it
// returns nothing.
func versionFreeDistNames(names, olds []string) []string {
	if len(olds) == 0 {
		return nil
	}
	var out []string
	for _, name := range names {
		versioned := false
		for _, old := range olds {
			if _, ok := replaceBounded(name, old, old); ok {
				versioned = true
				break
			}
		}
		if !versioned {
			out = append(out, name)
		}
	}
	return out
}

// stagedDistfileSources lists the directories a staged manifest may READ already
// downloaded distfiles out of, in precedence order: the configured
// --distfiles-cache first, because an operator named it, then the host's own
// DISTDIR.
//
// Every entry is a source and never a destination — seedStagedDistdir links or
// copies FROM these INTO distdir — so the host DISTDIR is read through the cache and
// never written. distfiles.Locate is the accessor that
// makes the read-only part true rather than merely intended: unlike Resolve it
// creates no directory and proves nothing writable by writing into it, and it
// answers "there is nothing here to read" instead of conjuring an empty
// directory.
//
// distdir itself is excluded, and so is a duplicate: linking a directory into
// itself is the case ResolveCache already refuses, and doing the host twice
// would report the same reuse twice.
func (s *sweeper) stagedDistfileSources(ctx context.Context, distdir string) []string {
	var out []string
	seen := map[string]bool{distdir: true}
	add := func(dir string) {
		if dir == "" || seen[dir] {
			return
		}
		seen[dir] = true
		out = append(out, dir)
	}

	add(distfiles.ResolveCache(s.distfilesCache, distdir))
	if host, ok := distfiles.Locate(ctx, s.distdir, s.configuredDistdir); ok {
		add(host)
	}
	return out
}
