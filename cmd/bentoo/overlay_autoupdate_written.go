package main

import (
	"context"
	"errors"
	"fmt"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/common/git"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/common/written"
)

// The autoupdate record: every bump `--apply` publishes leaves the list of
// paths it changed, so `bentoo overlay add --autoupdate` can stage that bump
// alone. A bare `overlay add` stages the whole checkout, and on 2026-10-24
// that put another session's unfinished work into three published autoupdate
// commits. Recording never changes what the Apply does: every failure here is
// a WARN and a summary line, never a failed bump.

// recordedApplier is the part of *autoupdate.Applier a one-package apply
// needs; tests pass a scripted one.
type recordedApplier interface {
	Apply(ctx context.Context, pkg string) (*autoupdate.ApplyResult, error)
}

// recordedBatchApplier is the part of *autoupdate.Applier `--apply all` needs.
type recordedBatchApplier interface {
	ApplyAll(ctx context.Context, updates []autoupdate.PendingUpdate, concurrency int) ([]*autoupdate.ApplyResult, int)
}

// recordSession holds what was read before the Apply: the record directory,
// the record as it stood (so an earlier Apply's own writes are not mistaken
// for someone else's) and the snapshot of the scope.
type recordSession struct {
	dir    string
	prior  written.Record
	scope  []string
	before written.State
}

// startRecord reads everything the record needs from before the Apply. An
// error here never stops the Apply; it only means the bump goes unrecorded.
func startRecord(ctx context.Context, g written.Git, scope []string) (*recordSession, error) {
	if len(scope) == 0 {
		return nil, errors.New("no valid package to record")
	}
	dir, err := written.Dir(ctx, g)
	if err != nil {
		return nil, err
	}
	prior, err := written.Load(dir)
	if err != nil {
		return nil, err
	}
	before, err := written.Snapshot(ctx, g, scope)
	if err != nil {
		return nil, err
	}
	return &recordSession{dir: dir, prior: prior, scope: scope, before: before}, nil
}

// finish snapshots the scope again and merges, for every published result,
// the paths inside its own package's scope that changed.
func (s *recordSession) finish(ctx context.Context, g written.Git, published []*autoupdate.ApplyResult) error {
	owners := make([]string, 0, len(published))
	for _, r := range published {
		owners = append(owners, r.Package)
	}
	return s.finishFor(ctx, g, owners)
}

// finishFor is finish for any writer: it merges, for every owner package, the
// paths inside its scope that changed since the session began.
func (s *recordSession) finishFor(ctx context.Context, g written.Git, owners []string) error {
	after, err := written.Snapshot(ctx, g, s.scope)
	if err != nil {
		return err
	}
	var entries []written.Entry
	for _, pkg := range owners {
		entries = append(entries, written.Diff(s.before.Restrict(pkg), after.Restrict(pkg), s.prior, pkg)...)
	}
	if len(entries) == 0 {
		return nil
	}
	return written.Merge(s.dir, entries)
}

// publishedBump reports whether result is a bump that reached the tree: not a
// failure, a rollback, or a refusal that kept the pending entry.
func publishedBump(result *autoupdate.ApplyResult) bool {
	return result != nil && result.Success && result.Error == nil &&
		!result.Unproven && !result.Held && !result.Obsolete && len(result.Waiting) == 0
}

// applyRecorded runs one Apply and records the paths a published bump wrote.
// It returns exactly what Apply returned; a recording failure only fills the
// result's RecordWarning and logs a WARN naming the package.
func applyRecorded(ctx context.Context, applier recordedApplier, g written.Git, pkg string) (*autoupdate.ApplyResult, error) {
	session, startErr := startRecord(ctx, g, written.Scope(pkg))
	return applyRecordedIn(ctx, session, startErr, applier, g, pkg)
}

// applyRecordedIn is applyRecorded under a session the caller began, so
// writes made before the Apply in the same run (the cooldown sweep) are
// recorded with the bump.
func applyRecordedIn(ctx context.Context, session *recordSession, startErr error, applier recordedApplier, g written.Git, pkg string) (*autoupdate.ApplyResult, error) {
	result, err := applier.Apply(ctx, pkg)
	if err != nil || !publishedBump(result) {
		return result, err
	}
	published := []*autoupdate.ApplyResult{result}
	if startErr != nil {
		noteNotRecorded(ctx, published, startErr)
		return result, nil
	}
	if ferr := session.finish(ctx, g, published); ferr != nil {
		noteNotRecorded(ctx, published, ferr)
	}
	return result, nil
}

// applyAllRecorded is applyRecorded for `--apply all`. The Applies run
// concurrently and all rewrite .autoupdate/packages.toml, so per-package
// snapshots would capture each other's writes: one snapshot over the union of
// every candidate's scope is taken before the batch and one after, and each
// published package is given the changes inside its own scope.
func applyAllRecorded(ctx context.Context, applier recordedBatchApplier, g written.Git, updates []autoupdate.PendingUpdate, concurrency int) ([]*autoupdate.ApplyResult, int) {
	session, startErr := startRecord(ctx, g, batchScope(updates))
	return applyAllRecordedIn(ctx, session, startErr, applier, g, updates, concurrency)
}

// batchScope is the union of every update's scope.
func batchScope(updates []autoupdate.PendingUpdate) []string {
	pkgs := make([]string, 0, len(updates))
	for _, u := range updates {
		pkgs = append(pkgs, u.Package)
	}
	return packagesScope(pkgs)
}

// packagesScope is the union of the scopes of pkgs, always holding the shared
// files (written.SharedScope), so a session begun before anything is known
// to publish still sees the cooldown block change.
func packagesScope(pkgs []string) []string {
	scope := written.SharedScope()
	seen := map[string]bool{}
	for _, spec := range scope {
		seen[spec] = true
	}
	for _, pkg := range pkgs {
		for _, spec := range written.Scope(pkg) {
			if !seen[spec] {
				seen[spec] = true
				scope = append(scope, spec)
			}
		}
	}
	return scope
}

// applyAllRecordedIn is applyAllRecorded under a session the caller began.
func applyAllRecordedIn(ctx context.Context, session *recordSession, startErr error, applier recordedBatchApplier, g written.Git, updates []autoupdate.PendingUpdate, concurrency int) ([]*autoupdate.ApplyResult, int) {
	results, failures := applier.ApplyAll(ctx, updates, concurrency)
	var published []*autoupdate.ApplyResult
	for _, r := range results {
		if publishedBump(r) {
			published = append(published, r)
		}
	}
	if len(published) == 0 {
		return results, failures
	}
	if startErr != nil {
		noteNotRecorded(ctx, published, startErr)
		return results, failures
	}
	if ferr := session.finish(ctx, g, published); ferr != nil {
		noteNotRecorded(ctx, published, ferr)
	}
	return results, failures
}

// noteNotRecorded marks every result whose paths went unrecorded and logs one
// WARN per package, so `overlay add --autoupdate` refusing them later is
// explained in both the summary and the log.
func noteNotRecorded(ctx context.Context, results []*autoupdate.ApplyResult, err error) {
	for _, r := range results {
		r.RecordWarning = err.Error()
		logging.FromContext(ctx).Warn("autoupdate record not written; overlay add --autoupdate will not stage this bump",
			"package", r.Package, "err", fmt.Sprintf("%v", err))
	}
}

// recordOwners closes a session for writers that are not a published bump:
// the cooldown sweep at the start of an apply (owners are the packages whose
// mask it lifted) and the standalone `--clean` sweep (owners are the swept
// directories). A failure is a WARN: the writes stand, they are only not
// staged by `overlay add --autoupdate`.
func recordOwners(ctx context.Context, session *recordSession, startErr error, g written.Git, owners []string) {
	if len(owners) == 0 {
		return
	}
	err := startErr
	if err == nil {
		err = session.finishFor(ctx, g, owners)
	}
	if err != nil {
		logging.FromContext(ctx).Warn("autoupdate record not written; overlay add --autoupdate will not stage these writes",
			"packages", owners, "err", fmt.Sprintf("%v", err))
	}
}

// recordGit is the git the record runs through for overlayPath.
func (ar *autoupdateRun) recordGit(overlayPath string) written.Git {
	if ar.deps.writtenGit != nil {
		return ar.deps.writtenGit(overlayPath)
	}
	return git.NewGitRunner(overlayPath)
}
