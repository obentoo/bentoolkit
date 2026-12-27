package autoupdate

import (
	"fmt"
	"log/slog"
	"maps"
	"slices"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/logging"
)

// CooldownLineFilter tells `cooldown status` which installed versions speak for
// a masked one: those of its own release line. Read by package name alone, an
// installed app-office/libreoffice-l10n 27.2.0.1_pre spoke for the masked
// 26.8.4.1 of the stable line (2026-12-24).
//
//   - An entry names its line, the registry key; the record's slot and series
//     decide.
//   - An entry with no line (a manual add) belongs to the lines whose versions
//     in the tree hold it. When none does, every version of the package counts;
//     when the tree cannot be read, none does.
//   - A labelled line ("@testing") whose record is gone, or whose registry
//     could not be read, has lost the series that told it apart: no installed
//     version speaks for it.
func CooldownLineFilter(log *slog.Logger, overlayPath string, cfgs map[string]registry.PackageConfig) cooldown.LineFilter {
	log = logging.OrDiscard(log)
	inLine := func(key, version, slot string) bool {
		cfg, known := cfgs[key]
		if _, label := ebuilds.SplitPkgLabel(key); label != "" && !known {
			return false
		}
		return ebuilds.NewLineFilter(log, key, cfg.Series).Holds(version, func() string { return slot })
	}
	return func(e cooldown.Entry, version, slot string) bool {
		if e.Line != "" {
			return inLine(e.Line, version, slot)
		}
		lines, err := linesHolding(log, overlayPath, e, cfgs)
		if err != nil {
			log.Warn("cooldown: the release line of a manual entry cannot be told; it reads as not installed", "package", e.Package, "version", e.Version, "err", err)
			return false
		}
		return len(lines) == 0 || slices.ContainsFunc(lines, func(key string) bool { return inLine(key, version, slot) })
	}
}

// ResolveCooldownLines tells block the release line of its entries that name
// none (a `cooldown add`, or an entry older than the line= key): the one record
// of the package whose versions in the tree hold the entry's. An entry no record
// holds, or that more than one does, belongs to no line, so nothing released in
// a line takes it along. A package without a record is left unknown: its
// versions are taken for one line.
func ResolveCooldownLines(log *slog.Logger, overlayPath string, block *cooldown.Block, cfgs map[string]registry.PackageConfig) {
	log = logging.OrDiscard(log)
	recorded := map[string]bool{}
	for key := range cfgs {
		recorded[PackageAtom(key)] = true
	}
	block.ResolveLines(func(e cooldown.Entry) (string, bool) {
		if !recorded[e.Package] {
			return "", false
		}
		lines, err := linesHolding(log, overlayPath, e, cfgs)
		if err != nil {
			log.Warn("cooldown: the release line of an entry without one cannot be told; no other version releases it", "package", e.Package, "version", e.Version, "err", err)
		}
		if err != nil || len(lines) != 1 {
			return "", true
		}
		return lines[0], true
	})
}

// linesHolding returns the registry keys, sorted, whose release line holds e's
// version in the overlay's tree.
func linesHolding(log *slog.Logger, overlayPath string, e cooldown.Entry, cfgs map[string]registry.PackageConfig) ([]string, error) {
	var keys []string
	for _, key := range slices.Sorted(maps.Keys(cfgs)) {
		if PackageAtom(key) != e.Package {
			continue
		}
		line, err := ebuilds.LineVersions(log, overlayPath, key, cfgs[key].Series)
		if err != nil {
			return nil, fmt.Errorf("reading the release line %s: %w", key, err)
		}
		if slices.Contains(line, e.Version) {
			keys = append(keys, key)
		}
	}
	return keys, nil
}
