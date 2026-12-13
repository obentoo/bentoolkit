package main

import (
	"log/slog"
	"sort"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// buildDivergenceMap turns the registry into the per-atom view compare needs:
// one entry per bare "category/package" atom, saying whether any registry entry
// for that atom declares a divergence from ::gentoo and which entry said so. It
// lives in cmd/ because this is the only package that imports both halves —
// internal/overlay must never learn what TOML is, and internal/autoupdate must
// never learn what a comparison is.
//
// An unreadable registry yields (nil, err); the caller warns and compares with
// every package unknown, because packages.toml must not become a hard
// dependency of compare. Absence from the map IS the unknown state.
//
// Keys are split with ebuilds.SplitPackageKey, never by hand, so ":slot" and
// "@label" keys land on their bare atom; a key it rejects is skipped with a
// warning, so one bad key cannot blank the map. Any patched entry marks the
// atom — failing toward "patched" can only suppress a removal recommendation,
// never produce one. The key is only a map key, never a filesystem path
// (verification uses the scanned directory names), and nothing here sanitises
// it: keep it so. Which declaring entry speaks is trackedVersion's rule, and
// which line claims each version is recordLineClaims'.
func buildDivergenceMap(log *slog.Logger, overlayPath string) (map[string]overlay.Divergence, error) {
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		return nil, err
	}

	keys := make([]string, 0, len(cfg.Packages))
	for key := range cfg.Packages {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	divs := make(map[string]overlay.Divergence, len(keys))
	// tracked holds, per atom, the version tracked by the entry currently
	// speaking for it, so a later declaring entry can be ranked against it.
	tracked := make(map[string]string)
	for _, key := range keys {
		category, name, ok := ebuilds.SplitPackageKey(key)
		if !ok {
			log.Warn("registry key is not a category/package atom; skipping it", "key", key)
			continue
		}
		// Plain concatenation, not path.Join: this is a map key, not a path, and
		// Join would quietly normalise a key like "a/../b" into something the
		// scanner never produces — a difference that would only ever hide a
		// mismatch.
		atom := category + "/" + name

		// The zero value is "known to the registry, declares nothing", which is
		// what a silent entry must record — that is not the same as absent.
		div := divs[atom]
		// Trimmed because only a trimmed value distinguishes a stated reason
		// from a whitespace-only one — ValidatePackageConfig rejects the latter,
		// but LoadPackagesConfig never calls it, so this path is not protected
		// by it. The report caps this text when it prints it; what is printed
		// verbatim is the entry key, not the reason.
		if reason := strings.TrimSpace(cfg.Packages[key].Patched); reason != "" {
			if !div.Patched {
				div.Patched = true
				div.Reason = reason
				div.Entry = key
				tracked[atom] = trackedVersion(overlayPath, key, cfg.Packages[key].Series)
			} else if v := trackedVersion(overlayPath, key, cfg.Packages[key].Series); v != "" &&
				(tracked[atom] == "" || ebuild.CompareVersions(v, tracked[atom]) > 0) {
				div.Reason = reason
				div.Entry = key
				tracked[atom] = v
			}
		}
		divs[atom] = div
	}

	recordLineClaims(overlayPath, cfg.Packages, keys, divs)
	return divs, nil
}

// trackedVersion is the overlay version a registry entry tracks — the one its
// autoupdate bumps, resolved through ":slot" and `series` by
// SelectCurrentEbuild — or "" when no ebuild matches.
//
// It ranks the declaring entries of one atom: the entry tracking the newest
// ebuild speaks, because that is the version the row shows (LocalVersion).
// Sorted key order alone made the oldest line speak for the newest, putting
// llvm-core/clang@22's text on the 23.1.5 row and net-libs/nodejs:24's on the
// 26.13.0 one. An entry that resolves nothing ranks last and ties keep key
// order, so the choice is stable across runs. Only Entry and Reason depend on
// it, never Patched or the verdict.
//
// A failure is therefore not an error, and the series-regex warning is
// discarded: the checker already reports a bad series, and repeating it on
// every compare run would be noise.
func trackedVersion(overlayPath, key, series string) string {
	cand, err := ebuilds.SelectCurrentEbuild(nil, overlayPath, key, series)
	if err != nil {
		return ""
	}
	return cand.Version
}

// divergenceLineRank is one registry line's claim on a version, with what
// ranks it against another line claiming the same version.
type divergenceLineRank struct {
	claim overlay.LineClaim
	// narrowed is true for a key with a ":slot" or a `series`: it selects
	// some versions on purpose, where a bare key selects every one.
	narrowed bool
}

// outranks reports whether c should claim a version cur already claims: the
// narrower line first, then the one that declares (a tie fails toward
// "patched", which can only suppress a removal), then the earlier key.
func (c divergenceLineRank) outranks(cur divergenceLineRank) bool {
	if c.narrowed != cur.narrowed {
		return c.narrowed
	}
	return cur.claim.Reason == "" && c.claim.Reason != ""
}

// recordLineClaims fills Divergence.LineClaims for every atom some line
// declares `patched` for: which registry line claims each overlay version,
// through the same ":slot" and `series` filter autoupdate bumps by
// (ebuilds.LineVersions). Atoms nobody declares for get no claims, because
// applyLineClaim only reads them on a patched atom.
//
// A line whose versions cannot be listed claims nothing, so its rows fall back
// to the atom-level Entry, the behaviour from before claims existed.
func recordLineClaims(overlayPath string, entries map[string]registry.PackageConfig, sortedKeys []string, divs map[string]overlay.Divergence) {
	best := make(map[string]map[string]divergenceLineRank)
	for _, key := range sortedKeys {
		category, name, ok := ebuilds.SplitPackageKey(key)
		atom := category + "/" + name
		if !ok || !divs[atom].Patched {
			continue
		}
		entry := entries[key]
		versions, err := ebuilds.LineVersions(nil, overlayPath, key, entry.Series)
		if err != nil {
			continue
		}
		_, slot := ebuilds.SplitPkgSlot(key)
		cand := divergenceLineRank{
			claim:    overlay.LineClaim{Entry: key, Reason: strings.TrimSpace(entry.Patched)},
			narrowed: slot != "" || strings.TrimSpace(entry.Series) != "",
		}
		if best[atom] == nil {
			best[atom] = make(map[string]divergenceLineRank)
		}
		for _, v := range versions {
			if cur, seen := best[atom][v]; !seen || cand.outranks(cur) {
				best[atom][v] = cand
			}
		}
	}
	for atom, byVersion := range best {
		div := divs[atom]
		div.LineClaims = make(map[string]overlay.LineClaim, len(byVersion))
		for v, r := range byVersion {
			div.LineClaims[v] = r.claim
		}
		divs[atom] = div
	}
}
