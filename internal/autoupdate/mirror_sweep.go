package autoupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
	"github.com/obentoo/bentoolkit/internal/gentoo/repo"
)

// MirrorFinding is one mirror the sweep found not to be current, with what the
// registry lets the check do about it.
type MirrorFinding struct {
	mirror.Assessment
	// Record is the registry key that owns the slot, "" when none does.
	Record string
	// Refused is why the check will not queue a re-mirror for it: the
	// record's "hold = true" or "enabled = false", or MirrorNoRecord.
	// Empty when a check of Record queues it.
	Refused string
}

// MirrorSweep is every python3_15 mirror of the overlay measured against
// ::gentoo, plus the stale lines of the mirror guard block.
type MirrorSweep struct {
	Overtaken []MirrorFinding
	Redundant []MirrorFinding
	// Kept is every declared mirror whose python3_15 ::gentoo now lists but
	// which still carries a divergence of its own (mirror.StateKept): not a
	// retirement, a stale header.
	Kept []MirrorFinding
	// Unattributed is every declared mirror whose python3_15 ::gentoo now
	// lists above a version it no longer carries, while our copy has lines or
	// files no ::gentoo ebuild has (mirror.StateUnattributed): nobody can say
	// whose change that is, so it is neither kept nor redundant.
	Unattributed []MirrorFinding
	// Stale is every declared mirror of the very version ::gentoo carries, still
	// without python3_15, whose ebuild ::gentoo edited after we copied it
	// (mirror.StateStale).
	Stale []MirrorFinding
	Guard []mirror.GuardIssue
}

// SweepMirrors measures every package of overlay against ::gentoo at gentoo
// (mirror.Assess) and reads the guard block (mirror.StaleGuard). cfg supplies
// each package's `patched` text and the hold and disabled decisions; nil
// means no registry. It reads both trees and writes nothing. An empty gentoo
// path measures nothing and still reads the guard.
func SweepMirrors(overlay, gentoo string, cfg *registry.PackagesConfig) (MirrorSweep, error) {
	var sweep MirrorSweep
	guard, err := mirror.StaleGuard(overlay)
	if err != nil {
		return sweep, err
	}
	sweep.Guard = guard
	if gentoo == "" {
		return sweep, nil
	}
	var records map[string]registry.PackageConfig
	if cfg != nil {
		records = cfg.Packages
	}
	categories, err := os.ReadDir(overlay)
	if err != nil {
		return sweep, fmt.Errorf("listing the overlay %s: %w", overlay, err)
	}
	for _, c := range categories {
		if !c.IsDir() || !repo.IsCategory(c.Name()) {
			continue
		}
		pkgs, err := os.ReadDir(filepath.Join(overlay, c.Name()))
		if err != nil {
			return sweep, fmt.Errorf("listing the overlay category %s: %w", c.Name(), err)
		}
		for _, p := range pkgs {
			if !p.IsDir() {
				continue
			}
			atom := c.Name() + "/" + p.Name()
			assessments, err := mirror.Assess(overlay, gentoo, c.Name(), p.Name(), patchedText(records, atom))
			if err != nil {
				return sweep, fmt.Errorf("measuring %s against ::gentoo: %w", atom, err)
			}
			for _, a := range assessments {
				f := MirrorFinding{Assessment: a}
				f.Record, f.Refused = recordFor(records, atom, a.Slot, a.Ours)
				if f.Refused == registry.RefusedHold && a.State == mirror.StateOvertaken && HoldAllowsRemirror(a.Ours, a.Gentoo) {
					// A revision-only overtake is re-mirrored despite the hold.
					f.Refused = ""
				}
				switch a.State {
				case mirror.StateOvertaken:
					sweep.Overtaken = append(sweep.Overtaken, f)
				case mirror.StateRedundant:
					sweep.Redundant = append(sweep.Redundant, f)
				case mirror.StateKept:
					sweep.Kept = append(sweep.Kept, f)
				case mirror.StateUnattributed:
					sweep.Unattributed = append(sweep.Unattributed, f)
				case mirror.StateStale:
					sweep.Stale = append(sweep.Stale, f)
				case mirror.StateCurrent:
				}
			}
		}
	}
	return sweep, nil
}

// patchedText joins the `patched` texts of every record of atom, its
// per-slot and "@label" records included: llvm-core/clang@22 and @23 are two
// series of one directory, and each declares its own mirror.
func patchedText(records map[string]registry.PackageConfig, atom string) string {
	var texts []string
	for key, record := range records {
		if recordAtom, _ := ebuilds.SplitPkgSlot(key); recordAtom == atom {
			texts = append(texts, record.Patched)
		}
	}
	slices.Sort(texts)
	return strings.Join(texts, "\n")
}

// recordFor names the record owning our version of atom in slot, and why a
// check of it would not queue a re-mirror. The per-slot key wins, then an
// "@label" record whose series matches version, then the bare atom.
//
// The series step exists because the LLVM records are keyed by series
// (llvm-core/clang@23, series '^23\.'), not by slot: on 2026-12-16 the
// 23.1.8 sweep reported nine of them as having no record at all and told the
// maintainer to re-mirror by hand, hiding that each one is held.
func recordFor(records map[string]registry.PackageConfig, atom, slot, version string) (key, refused string) {
	if k := atom + ":" + slot; hasRecord(records, k) {
		return k, registry.RefusedBy(records, k)
	}
	if k := seriesRecordFor(records, atom, slot, version); k != "" {
		return k, registry.RefusedBy(records, k)
	}
	if hasRecord(records, atom) {
		return atom, registry.RefusedBy(records, atom)
	}
	return "", MirrorNoRecord
}

func hasRecord(records map[string]registry.PackageConfig, key string) bool {
	_, ok := records[key]
	return ok
}

// seriesRecordFor returns the "@label" record of atom whose series matches
// version and whose slot, when the key names one, is slot. Keys are walked
// sorted so two matching records always resolve the same way; the registry
// validation already rejects two that select the same ebuilds.
func seriesRecordFor(records map[string]registry.PackageConfig, atom, slot, version string) string {
	keys := make([]string, 0, len(records))
	for k := range records {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if _, label := ebuilds.SplitPkgLabel(k); label == "" {
			continue
		}
		recordAtom, recordSlot := ebuilds.SplitPkgSlot(k)
		series := records[k].Series
		if recordAtom != atom || series == "" || (recordSlot != "" && recordSlot != slot) {
			continue
		}
		if ebuilds.NewSeriesMatcher(nil, series).Matches(version) {
			return k
		}
	}
	return ""
}

// MirrorNoRecord is MirrorFinding.Refused for a slot no registry record owns.
const MirrorNoRecord = "no registry record"
