package autoupdate

import (
	"context"
	"log/slog"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// maskedQuestion is the lookup for one masked version, with the entry it
// releases.
type maskedQuestion struct {
	entry cooldown.Entry
	ask   advisoryQuestion
}

// RecheckAdvisories asks again, for every version already masked in block,
// whether it fixes a published security advisory, and releases the ones that
// do. The question asked when a version is promoted is not enough: upstreams
// often publish the advisory days after the release that fixes it, and the fix
// would then wait out the whole cooldown.
//
// The comparison starts from the version the line's users get today, and a line
// is asked about its oldest masked version first. Once that one is released it is
// what users get, so the next one is asked about from there: it is released only
// for what it fixes itself, and otherwise keeps waiting. Entries the registry says
// nothing about are left alone — no line (a manual add), no URL, or a commit
// snapshot — and so are the ones whose lookup fails, for the reason
// advisoryExempt gives. It changes block and does not save it.
func RecheckAdvisories(ctx context.Context, log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig, finder AdvisoryFinder) []cooldown.Lift {
	if finder == nil || block == nil {
		return nil
	}
	log = logging.OrDiscard(log)
	ResolveCooldownLines(log, overlayPath, block, cfgs)

	var lifts []cooldown.Lift
	asked := map[string]bool{}
	for {
		masked := advisoryQuestions(log, overlayPath, block, cfgs, asked)
		if len(masked) == 0 {
			return lifts
		}
		questions := make([]advisoryQuestion, len(masked))
		for i, m := range masked {
			questions[i] = m.ask
		}
		found := lookupAdvisories(ctx, finder, func(q advisoryQuestion, found string, err error) {
			log.Warn("cooldown: security advisory lookup incomplete", "package", q.pkg, "version", q.candidate, "found", found, "err", err)
		}, questions)
		for i, q := range masked {
			if len(found[i].Fixes) > 0 {
				lifts = append(lifts, block.Release(q.entry.Package, q.entry.Version, advisoryReason(found[i].Fixes))...)
				continue
			}
			warnUnfixed(log, q.ask.pkg, q.ask.current, q.ask.candidate, found[i].Unfixed)
		}
	}
}

// advisoryQuestions builds the next lookups of RecheckAdvisories: for each
// release line, its oldest masked version not in asked, which it records there.
func advisoryQuestions(log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig, asked map[string]bool) []maskedQuestion {
	masked := maskedInBlock(block)
	inRound := map[string]bool{}
	var out []maskedQuestion
	for _, e := range block.Entries { // by package, then version
		cfg, ok := cfgs[e.Line]
		if e.Line == "" || !ok || cfg.URL == "" || cfg.Track == "commit" || inRound[e.Line] || asked[e.Atom()] {
			continue
		}
		asked[e.Atom()] = true
		line, err := ebuilds.LineVersions(log, overlayPath, e.Line, cfg.Series)
		if err != nil {
			log.Warn("cooldown: security advisory lookup skipped", "package", e.Package, "version", e.Version, "err", err)
			continue
		}
		current := lineInstallable(log, overlayPath, e.Package, line, masked[e.Package])
		if current == "" || ebuild.CompareVersions(current, e.Version) >= 0 {
			continue // nothing to compare with, or users are past it already
		}
		inRound[e.Line] = true
		out = append(out, maskedQuestion{entry: e, ask: advisoryQuestion{pkg: e.Package, url: cfg.URL, current: current, candidate: e.Version}})
	}
	return out
}
