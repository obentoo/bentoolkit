package autoupdate

import (
	"maps"
	"slices"
	"strings"
	"testing"
)

// A coupled bump's --clean runs before its batch is done, so it still sees the
// version the batch then retires: the report must not call that one kept.
func TestCooldownClean_ARetiredCoupledVersionIsNotReportedKept(t *testing.T) {
	f := groupFixture(t, map[string]string{cdMesa: "1.0 1.1 1.2", cdClc: "1.0 1.1 1.2"},
		[]string{pairEntry(cdMesa, "1.1", 4), pairEntry(cdClc, "1.1", 4), pairEntry(cdMesa, "1.2", 1), pairEntry(cdClc, "1.2", 1)})
	for _, pkg := range []string{cdMesa, cdClc} {
		if err := f.pending.Add(PendingUpdate{Package: pkg, NewVersion: "1.3", Status: StatusPending}); err != nil {
			t.Fatal(err)
		}
	}

	for pkg, r := range applyAll(t, f) {
		if !r.Success || strings.Join(r.CooldownRetired, " ") != "1.2" {
			t.Fatalf("%s: success=%v retired=%v err=%v, want 1.2 retired", pkg, r.Success, r.CooldownRetired, r.Error)
		}
		if kept := slices.Sorted(maps.Keys(r.CleanKept)); slices.Contains(kept, "1.2") {
			t.Errorf("%s: 1.2 was removed in this run and is reported kept: %v", pkg, kept)
		}
	}
}
