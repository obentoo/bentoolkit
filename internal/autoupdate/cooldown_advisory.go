package autoupdate

import (
	"context"
	"log/slog"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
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
// The comparison starts from the version the line's users get today: the
// newest unmasked one below the line's masked one. Entries the registry says
// nothing about are left alone — no line (a manual add), no URL, or a commit
// snapshot — and so are the ones whose lookup fails, for the reason
// advisoryExempt gives. It changes block and does not save it.
func RecheckAdvisories(ctx context.Context, log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig, finder AdvisoryFinder) []cooldown.Lift {
	if finder == nil || block == nil {
		return nil
	}
	log = logging.OrDiscard(log)
	masked := advisoryQuestions(log, overlayPath, block, cfgs)
	questions := make([]advisoryQuestion, len(masked))
	for i, m := range masked {
		questions[i] = m.ask
	}
	found := lookupAdvisories(ctx, finder, func(q advisoryQuestion, found string, err error) {
		log.Warn("cooldown: security advisory lookup incomplete", "package", q.pkg, "version", q.candidate, "found", found, "err", err)
	}, questions)

	var lifts []cooldown.Lift
	for i, q := range masked {
		if len(found[i].Fixes) > 0 {
			lifts = append(lifts, block.Release(q.entry.Package, q.entry.Version, advisoryReason(found[i].Fixes))...)
			continue
		}
		warnUnfixed(log, q.ask.pkg, q.ask.current, q.ask.candidate, found[i].Unfixed)
	}
	return lifts
}

// advisoryQuestions builds the lookups of RecheckAdvisories.
func advisoryQuestions(log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig) []maskedQuestion {
	masked := map[string][]string{}
	for _, e := range block.Entries {
		masked[e.Package] = append(masked[e.Package], e.Version)
	}
	var out []maskedQuestion
	for _, e := range block.Entries {
		cfg, ok := cfgs[e.Line]
		if e.Line == "" || !ok || cfg.URL == "" || cfg.Track == "commit" {
			continue
		}
		line, err := ebuilds.LineVersions(log, overlayPath, e.Line, cfg.Series)
		if err != nil {
			log.Warn("cooldown: security advisory lookup skipped", "package", e.Package, "version", e.Version, "err", err)
			continue
		}
		if current := linePredecessor(line, masked[e.Package]); current != "" {
			out = append(out, maskedQuestion{entry: e, ask: advisoryQuestion{pkg: e.Package, url: cfg.URL, current: current, candidate: e.Version}})
		}
	}
	return out
}
