package main

import (
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// `--apply all` does not queue a held record: it is left out of the batch (and
// so of the live region's N/N) and reported through a Held result instead.
func TestSplitHeldUpdates_LeavesHeldRecordsOutOfTheBatch(t *testing.T) {
	updates := []autoupdate.PendingUpdate{
		{Package: "dev-libs/liborcus", CurrentVersion: "0.21.0", NewVersion: "0.22.0"},
		{Package: "app-misc/free", CurrentVersion: "1", NewVersion: "2"},
		{Package: "dev-python/kgcss", CurrentVersion: "1.0", NewVersion: "1.1"},
		{Package: "app-misc/disabled", CurrentVersion: "1", NewVersion: "2"},
	}
	off := false
	cfg := &registry.PackagesConfig{Packages: map[string]registry.PackageConfig{
		"dev-libs/liborcus": {Hold: true},
		"dev-python/kgcss":  {Hold: true},
		"app-misc/free":     {},
		"app-misc/disabled": {Enabled: &off},
	}}

	queued, held := splitHeldUpdates(updates, cfg)

	if len(queued) != 2 || queued[0].Package != "app-misc/free" || queued[1].Package != "app-misc/disabled" {
		t.Errorf("queued = %+v, want the free and the disabled record (the applier decides enabled = false)", queued)
	}
	if len(held) != 2 {
		t.Fatalf("held = %+v, want two results", held)
	}
	for _, r := range held {
		if !r.Held || r.HoldReason != "hold = true" || r.NewVersion == "" || r.Success {
			t.Errorf("held result %+v, want Held with the reason and the pending versions", r)
		}
	}
	if q, h := splitHeldUpdates(updates, nil); len(q) != len(updates) || h != nil {
		t.Errorf("a nil config must queue everything, got %d queued and %v held", len(q), h)
	}
}
