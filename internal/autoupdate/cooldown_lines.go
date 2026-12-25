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

// CooldownLineFilter tells the cooldown which installed versions speak for a
// masked one: those of its own release line. Read by package name alone,
// app-office/libreoffice-l10n 27.2.0.1_pre, installed, released the masked
// 26.8.4.1 of the stable line after two of its seven days (2026-12-24).
//
//   - An entry names its line, the registry key; the record's slot and series
//     decide.
//   - An entry with no line (a manual add) belongs to the lines whose versions
//     in the tree hold it. When none does, every version of the package counts;
//     when the tree cannot be read, none does and time alone releases it.
//   - A labelled line ("@testing") whose record is gone, or whose registry
//     could not be read, has lost the series that told it apart: no installed
//     version speaks for it and time alone releases it.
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
			log.Warn("cooldown: the release line of a manual entry cannot be told; time alone releases it", "package", e.Package, "version", e.Version, "err", err)
			return false
		}
		return len(lines) == 0 || slices.ContainsFunc(lines, func(key string) bool { return inLine(key, version, slot) })
	}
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
