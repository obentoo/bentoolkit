package autoupdate

import (
	"context"
	"strings"
	"sync"

	"github.com/obentoo/bentoolkit/internal/autoupdate/advisory"
	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// advisoryWorkers bounds the lookups in flight: a run asks about tens of
// versions and most of them are answered by the same API host.
const advisoryWorkers = 8

// advisoryQuestion asks whether candidate fixes an advisory that current, the
// version the users still get, is affected by.
type advisoryQuestion struct {
	pkg, url, current, candidate string
}

// lookupAdvisories answers every question, each bounded by
// advisoryLookupTimeout, in the order they were asked. A lookup that fails
// keeps whatever it did find and is handed to failed, which must be safe
// to call from several goroutines.
func lookupAdvisories(ctx context.Context, finder AdvisoryFinder, failed func(q advisoryQuestion, found string, err error), questions []advisoryQuestion) []advisory.Answer {
	found := make([]advisory.Answer, len(questions))
	slots := make(chan struct{}, advisoryWorkers)
	var wg sync.WaitGroup
	for i, q := range questions {
		wg.Go(func() {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				return
			}
			defer func() { <-slots }()
			lookupCtx, cancel := context.WithTimeout(ctx, advisoryLookupTimeout)
			defer cancel()
			answer, err := finder.Lookup(lookupCtx, q.url, q.current, q.candidate)
			if err != nil {
				failed(q, strings.Join(answer.Fixes, ","), err)
			}
			found[i] = answer
		})
	}
	wg.Wait()
	return found
}

// MarkHeldFixes fills Fixes, Unfixed and NoAdvisorySource on every result whose
// newer upstream nobody queued: a record on hold, or a candidate min_age_days
// kept back. Those wait for the maintainer, so the report has to say when the
// wait leaves a published vulnerability open. A nil finder leaves results untouched.
func (c *Checker) MarkHeldFixes(ctx context.Context, finder AdvisoryFinder, results []CheckResult) {
	var (
		questions []advisoryQuestion
		asked     []int
	)
	for i, r := range results {
		if !r.HasUpdate || (!r.Hold && r.HeldBy == "") {
			continue
		}
		if q, ok := c.advisoryQuestion(r.Package, r.CurrentVersion, r.UpstreamVersion); ok {
			questions, asked = append(questions, q), append(asked, i)
		}
	}
	for n, answer := range c.answer(ctx, finder, questions) {
		r := &results[asked[n]]
		r.Fixes, r.Unfixed, r.NoAdvisorySource = answer.Fixes, answer.Unfixed, answer.NoSource
	}
}

// MarkReviveFixes fills the same three fields on every candidate, comparing
// upstream with the version ::gentoo users get. A package retired because
// ::gentoo caught up is worth reviving at once when ::gentoo then lags behind a
// security release. A nil finder leaves candidates untouched.
func (c *Checker) MarkReviveFixes(ctx context.Context, finder AdvisoryFinder, candidates []ReviveCandidate) {
	var (
		questions []advisoryQuestion
		asked     []int
	)
	for i, r := range candidates {
		if q, ok := c.advisoryQuestion(r.Package, r.GentooVersion, r.UpstreamVersion); ok {
			questions, asked = append(questions, q), append(asked, i)
		}
	}
	for n, answer := range c.answer(ctx, finder, questions) {
		r := &candidates[asked[n]]
		r.Fixes, r.Unfixed, r.NoAdvisorySource = answer.Fixes, answer.Unfixed, answer.NoSource
	}
}

// advisoryQuestion is the lookup for one record, and false when nothing can
// answer it: no url, or a commit snapshot, whose version no advisory names.
func (c *Checker) advisoryQuestion(pkg, current, candidate string) (advisoryQuestion, bool) {
	cfg, ok := c.config.Packages[pkg]
	if !ok || cfg.URL == "" || cfg.Track == "commit" {
		return advisoryQuestion{}, false
	}
	return advisoryQuestion{pkg: pkg, url: cfg.URL, current: current, candidate: candidate}, true
}

// answer looks the questions up for a report. A failed lookup leaves the report
// silent about that package, so it is logged.
func (c *Checker) answer(ctx context.Context, finder AdvisoryFinder, questions []advisoryQuestion) []advisory.Answer {
	if finder == nil {
		return nil
	}
	log := logging.OrDiscard(c.log)
	return lookupAdvisories(ctx, finder, func(q advisoryQuestion, found string, err error) {
		log.Warn("security advisory lookup incomplete", "package", q.pkg, "version", q.candidate, "found", found, "err", err)
	}, questions)
}
