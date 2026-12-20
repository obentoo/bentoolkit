package autoupdate

import (
	"context"
	"log/slog"
	"strings"
	"sync"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// advisoryRecheckWorkers bounds the lookups in flight: a block holds tens of
// entries and most of them ask the same API host.
const advisoryRecheckWorkers = 8

// advisoryQuestion asks whether a masked version fixes an advisory the
// version its users still get is affected by.
type advisoryQuestion struct {
	entry        cooldown.Entry
	url, current string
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
	questions := advisoryQuestions(log, overlayPath, block, cfgs)
	found := make([][]string, len(questions))

	slots := make(chan struct{}, advisoryRecheckWorkers)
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
			ids, err := finder.Fixed(lookupCtx, q.url, q.current, q.entry.Version)
			if err != nil {
				log.Warn("cooldown: security advisory lookup incomplete", "package", q.entry.Package,
					"version", q.entry.Version, "found", strings.Join(ids, ","), "err", err)
			}
			found[i] = ids
		})
	}
	wg.Wait()

	var lifts []cooldown.Lift
	for i, q := range questions {
		if len(found[i]) > 0 {
			lifts = append(lifts, block.Release(q.entry.Package, q.entry.Version, advisoryReason(found[i]))...)
		}
	}
	return lifts
}

// advisoryQuestions builds the lookups of RecheckAdvisories.
func advisoryQuestions(log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig) []advisoryQuestion {
	masked := map[string][]string{}
	for _, e := range block.Entries {
		masked[e.Package] = append(masked[e.Package], e.Version)
	}
	var out []advisoryQuestion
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
			out = append(out, advisoryQuestion{entry: e, url: cfg.URL, current: current})
		}
	}
	return out
}
