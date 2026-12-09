package autoupdate

// `--check --llm` now validates packages concurrently, so Validate must hold
// the same build slot Apply holds: without it the check pool would start as
// many builds as it has workers.

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

func TestValidateBoundsBuildsBySlots(t *testing.T) {
	for _, limit := range []int{1, 2} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			var builds s060Gauge
			b := newS060Batch(t, s060BatchSetup{
				bumps:  s060Bumps(4, "1.28.6", "1.29.2"),
				staged: true,
				opts:   []ApplierOption{WithApplierBuildConcurrency(limit)},
				onSpawnNamed: func(name string) {
					if name == "ebuild" {
						builds.enter(30 * time.Millisecond)
					}
				},
			})

			done := make(chan struct{})
			go func() {
				defer close(done)
				var wg sync.WaitGroup
				for _, u := range b.updates {
					wg.Go(func() { b.applier.Validate(t.Context(), u.Package, validate.DepthInstall) })
				}
				wg.Wait()
			}()
			waitReturned(t, "concurrent Validate", done)

			if !slices.Contains(b.spawnNames(), "ebuild") {
				t.Fatalf("fixture defect: no build was spawned: %v", b.spawnNames())
			}
			if peak := builds.maxSeen(); peak > limit {
				t.Errorf("%d builds ran at once, want at most %d", peak, limit)
			}
			if peak := builds.maxSeen(); peak < limit {
				t.Errorf("%d builds ran at once, want %d — the build slots went unused", peak, limit)
			}
		})
	}
}

func TestDefaultApplyBuildConcurrencyIsOne(t *testing.T) {
	if DefaultApplyBuildConcurrency != 1 {
		t.Errorf("DefaultApplyBuildConcurrency = %d; one build at a time is the maintainer's decision (2026-12-09)",
			DefaultApplyBuildConcurrency)
	}
}
