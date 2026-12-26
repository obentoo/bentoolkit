package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/vendor"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
)

// errPrefetchIdle cancels one prefetch download that received no byte for
// its idle budget.
var errPrefetchIdle = errors.New("prefetch download received no data")

// prefetchItem is one distfile the prefetch may download: the name it is
// stored under and the URIs it may come from, in SRC_URI order.
type prefetchItem struct {
	Name string
	URIs []string
}

// prefetchStats is what one prefetch did. Failures names each file it could
// not download and why, and Slowest the file whose download took longest, so
// a slow prefetch can be told apart from a failing one in the log file.
type prefetchStats struct {
	Wanted, Present, Fetched, Failed int
	Bytes                            int64
	Failures                         []string
	Slowest                          string
	SlowestDuration                  time.Duration
}

// maxPrefetchFailuresLogged bounds the failures the prefetch's summary line
// names; the count in Failed stays exact.
const maxPrefetchFailuresLogged = 8

// uriSet is a set of URLs safe for concurrent use, each with the failure that
// put it there. A nil set holds nothing and ignores additions.
type uriSet struct {
	mu sync.Mutex
	m  map[string]error
}

func newURISet() *uriSet { return &uriSet{m: make(map[string]error)} }

func (u *uriSet) add(uri string, why error) {
	if u == nil {
		return
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	u.m[uri] = why
}

func (u *uriSet) has(uri string) bool {
	_, ok := u.why(uri)
	return ok
}

// why returns the failure uri was added with, and whether it is in the set.
func (u *uriSet) why(uri string) (error, bool) { //nolint:revive // the error is the value looked up, not this call's failure
	if u == nil {
		return nil, false
	}
	u.mu.Lock()
	defer u.mu.Unlock()
	err, ok := u.m[uri]
	return err, ok
}

// prefetchPlan turns the candidate's SRC_URI members into the files the
// prefetch may download. It keeps only http and https URIs: mirror:// and
// every other scheme are left to pkgdev, which knows the mirror lists. Under
// RESTRICT=fetch only a URI marked "fetch+" (EAPI 8) is kept, because the
// rest must be supplied by hand. "mirror+" is dropped from a URI, since it
// only matters to Gentoo's mirrors. A name that is not a bare file name is
// skipped, so nothing is written outside the distdir.
func prefetchPlan(fetchables []vendor.Fetchable, restrict []string) []prefetchItem {
	fetchRestricted := slices.Contains(restrict, "fetch")
	index := make(map[string]int)
	var out []prefetchItem
	for _, f := range fetchables {
		uri, forced := strings.CutPrefix(f.URI, "fetch+")
		if fetchRestricted && !forced {
			continue
		}
		uri = strings.TrimPrefix(uri, "mirror+")
		u, err := url.Parse(uri)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			continue
		}
		if !bareName(f.Name) || strings.HasPrefix(f.Name, ".") {
			continue
		}
		i, ok := index[f.Name]
		if !ok {
			index[f.Name] = len(out)
			out = append(out, prefetchItem{Name: f.Name, URIs: []string{uri}})
			continue
		}
		if !slices.Contains(out[i].URIs, uri) {
			out[i].URIs = append(out[i].URIs, uri)
		}
	}
	return out
}

// stagedDistfiles reads what the staged candidate fetches from its expanded
// SRC_URI. It returns nil when that cannot be read: nothing is prefetched or
// checked then, and pkgdev downloads every file as it always has.
func (s *sweeper) stagedDistfiles(ctx context.Context, stagedRoot, pkg, version string) []prefetchItem {
	if s.httpClient == nil {
		return nil
	}
	category, pkgName, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil
	}
	entry, err := s.stagedMetadataEntry(ctx, stagedRoot, category, pkgName, version)
	if err != nil {
		s.log.Warn("prefetch: skipped; pkgdev downloads every distfile, and none is compared with its URI",
			"package", pkg, "version", version, "reason", "cannot read the candidate's fetchables", "error", err)
		return nil
	}
	fetchables, restrict, err := vendor.EntryFetchables(entry)
	_ = entry.Close() // read-only handle: a failed close cannot lose data
	if err != nil {
		s.log.Warn("prefetch: skipped; pkgdev downloads every distfile, and none is compared with its URI",
			"package", pkg, "version", version, "reason", "cannot parse the candidate's fetchables", "error", err)
		return nil
	}
	return prefetchPlan(fetchables, restrict)
}

// prefetchStagedDistfiles downloads the items missing from distdir in parallel,
// before pkgdev manifest runs, so pkgdev finds them present and only digests
// them. It is best effort and never fails the package: a file it could not
// download is left absent, and pkgdev fetches it as it always has. A file only
// ever appears under its final name once it is complete. Nothing is checked
// here: checkDistfileIdentity reads the files after pkgdev, so it covers the
// ones pkgdev fetched too.
//
// ctx is the manifest run's own context, so the watch's stall timeout and
// ceiling bound the prefetch too, and the bytes it writes into distdir count
// as the run's progress.
func (s *sweeper) prefetchStagedDistfiles(ctx context.Context, pkg, version, distdir string, items []prefetchItem) {
	if len(items) == 0 {
		return
	}

	s.reporter.TaskStage(pkg, "prefetch")
	defer s.reporter.TaskStage(pkg, "manifest")
	start := time.Now()
	stats := s.prefetchDistfiles(ctx, pkg, distdir, items)
	if stats.Fetched == 0 && stats.Failed == 0 {
		s.log.Debug("prefetch: every distfile already present",
			"package", pkg, "version", version, "present", stats.Present)
		return
	}
	attrs := []any{"package", pkg, "version", version, "fetched", stats.Fetched, "bytes", stats.Bytes,
		"failed", stats.Failed, "present", stats.Present, "jobs", s.manifestLimits.withDefaults().FetchJobs,
		"duration_ms", time.Since(start).Milliseconds()}
	if stats.Slowest != "" {
		attrs = append(attrs, "slowest", stats.Slowest, "slowest_ms", stats.SlowestDuration.Milliseconds())
	}
	if len(stats.Failures) > 0 {
		attrs = append(attrs, "failures", stats.Failures)
	}
	s.log.Info("prefetch: downloaded distfiles before manifest", attrs...)
	if stats.Fetched > 0 {
		s.reporter.Log("info", fmt.Sprintf(i18n.TCount("prefetched %d distfile(s) in parallel for %s", stats.Fetched),
			stats.Fetched, pkg))
	}
}

// prefetchDistfiles downloads every item absent from distdir with a pool of
// FetchJobs workers and returns what happened. It returns once every worker
// has stopped, so no temporary file outlives it.
func (s *sweeper) prefetchDistfiles(ctx context.Context, pkg, distdir string, items []prefetchItem) prefetchStats {
	limits := s.manifestLimits.withDefaults()
	stats := prefetchStats{Wanted: len(items)}
	var missing []prefetchItem
	for _, it := range items {
		if _, err := os.Lstat(filepath.Join(distdir, it.Name)); err == nil {
			stats.Present++
			continue
		}
		missing = append(missing, it)
	}
	if len(missing) == 0 {
		return stats
	}

	var fetched, failed, total atomic.Int64
	var mu sync.Mutex // guards stats.Failures and stats.Slowest*
	work := make(chan prefetchItem)
	var wg sync.WaitGroup
	for range min(limits.FetchJobs, len(missing)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for it := range work {
				began := time.Now()
				n, err := s.prefetchOne(ctx, distdir, it, limits.StallTimeout/2)
				took := time.Since(began)
				mu.Lock()
				if took > stats.SlowestDuration {
					stats.Slowest, stats.SlowestDuration = it.Name, took
				}
				if err != nil && len(stats.Failures) < maxPrefetchFailuresLogged {
					stats.Failures = append(stats.Failures, it.Name+": "+prefetchFailureReason(err))
				}
				mu.Unlock()
				if err != nil {
					failed.Add(1)
					s.log.Debug("prefetch: download failed; pkgdev fetches it",
						"package", pkg, "distfile", it.Name, "duration_ms", took.Milliseconds(), "error", err)
					continue
				}
				fetched.Add(1)
				total.Add(n)
			}
		}()
	}
	for _, it := range missing {
		if ctx.Err() != nil {
			// Every file not handed out is pkgdev's; it fails on the same
			// context at once.
			failed.Add(1)
			continue
		}
		select {
		case work <- it:
		case <-ctx.Done():
			failed.Add(1)
		}
	}
	close(work)
	wg.Wait()
	stats.Fetched, stats.Failed, stats.Bytes = int(fetched.Load()), int(failed.Load()), total.Load()
	return stats
}

// prefetchFailureReason is the short cause the prefetch summary gives for a
// file it could not download: the HTTP status when the server answered one,
// otherwise the error itself.
func prefetchFailureReason(err error) string {
	var se *httpStatusError
	if errors.As(err, &se) {
		return fmt.Sprintf("HTTP %d", se.status)
	}
	return err.Error()
}

// prefetchOne downloads one item from the first of its URIs that answers,
// into a temporary file renamed to the final name on success. A failure
// removes the temporary file. idle stops a download that receives no byte for
// that long, so a stuck transfer ends the prefetch before the run's stall
// timeout would stop the whole manifest run.
func (s *sweeper) prefetchOne(ctx context.Context, distdir string, it prefetchItem, idle time.Duration) (int64, error) {
	var errs []error
	for _, uri := range it.URIs {
		if ctx.Err() != nil {
			errs = append(errs, ctx.Err())
			break
		}
		n, err := s.prefetchFrom(ctx, distdir, it.Name, uri, idle)
		if err == nil {
			return n, nil
		}
		// Both are kept for the classification a failed manifest run gets: a
		// 404 is definite and not asked again, and a host that never answered
		// says nothing about the ebuild. The run's own cancellation is not the
		// host's doing.
		switch {
		case isNotFound(err):
			s.notFound.add(uri, err)
		case noServerAnswer(err) && ctx.Err() == nil:
			s.unreachable.add(uri, err)
		}
		errs = append(errs, err)
	}
	return 0, fmt.Errorf("prefetch %s: %w", it.Name, errors.Join(errs...))
}

// prefetchFrom downloads uri into distdir under name.
func (s *sweeper) prefetchFrom(ctx context.Context, distdir, name, uri string, idle time.Duration) (int64, error) {
	tmp, err := os.CreateTemp(distdir, "."+name+".prefetch-")
	if err != nil {
		return 0, fmt.Errorf("create temporary file: %w", err)
	}
	dctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	timer := time.AfterFunc(idle, func() { cancel(errPrefetchIdle) })
	defer timer.Stop()
	w := &idleWriter{f: tmp, timer: timer, idle: idle}

	err = s.getInto(dctx, uri, w)
	if cause := context.Cause(dctx); err != nil && errors.Is(cause, errPrefetchIdle) {
		err = fmt.Errorf("%w: %w", cause, err)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644) //nolint:gosec // G302: a distfile, world-readable like every other one
	}
	if err == nil {
		err = os.Rename(tmp.Name(), filepath.Join(distdir, name))
	}
	if err != nil {
		if rmErr := os.Remove(tmp.Name()); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			err = errors.Join(err, rmErr)
		}
		return 0, err
	}
	return w.n, nil
}

// idleWriter writes to f, counts the bytes and pushes the idle timer back on
// every write.
type idleWriter struct {
	f     *os.File
	timer *time.Timer
	idle  time.Duration
	n     int64
}

func (w *idleWriter) Write(p []byte) (int, error) {
	w.timer.Reset(w.idle)
	n, err := w.f.Write(p)
	w.n += int64(n)
	if err != nil {
		return n, fmt.Errorf("write %s: %w", w.f.Name(), err)
	}
	return n, nil
}
