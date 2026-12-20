package autoupdate

import (
	"context"
	"strings"
	"time"
)

// AdvisoryFinder answers whether upgrading a record's upstream from current to
// candidate fixes a published security advisory, returning the CVE/GHSA ids.
// advisory.Finder implements it; ids returned beside an error still count.
type AdvisoryFinder interface {
	Fixed(ctx context.Context, recordURL, current, candidate string) ([]string, error)
}

// advisoryLookupTimeout bounds one package's lookup (a few upstream
// requests; GStreamer may take up to 21). A slow upstream must not stall the promotion: on timeout the
// version is masked as usual, which is the safe outcome.
const advisoryLookupTimeout = 30 * time.Second

// WithApplierAdvisories makes the cooldown look up security advisories: a
// version that fixes one is promoted unmasked, the overlay's policy that a
// security fix must not wait (bentoo CLAUDE.md, "Security fixes skip the
// cooldown"). nil leaves the lookup off — --urgent stays the manual path.
func WithApplierAdvisories(f AdvisoryFinder) ApplierOption {
	return func(a *Applier) {
		a.advisories = f
	}
}

// advisoryExempt returns "security advisory <ids>" when the version about to
// be masked fixes a published advisory, else "".
//
// The lookup runs only when a mask would really be written — the overlay has
// a cooldown block — so an overlay without the cooldown pays no request. A
// commit-tracked line is skipped: a snapshot has no release notes and no
// patched version to compare. A failed lookup masks the version as usual and
// warns: failing open would let an unreachable upstream decide that a release
// skips the users' protection.
func (a *Applier) advisoryExempt(ctx context.Context, key, pkg, current, version string) string {
	if a.advisories == nil {
		return ""
	}
	cfg := a.configs[key]
	if cfg.URL == "" || cfg.Track == "commit" {
		return ""
	}
	a.cooldown.mu.Lock()
	block, err := a.cooldownLocked()
	a.cooldown.mu.Unlock()
	if err != nil || block == nil {
		return "" // cooldownMask reports the unreadable block; no block, no mask
	}
	lookupCtx, cancel := context.WithTimeout(ctx, advisoryLookupTimeout)
	defer cancel()
	ids, err := a.advisories.Fixed(lookupCtx, cfg.URL, current, version)
	if err != nil {
		a.logger().Warn("cooldown: security advisory lookup incomplete",
			"package", pkg, "version", version, "found", strings.Join(ids, ","), "err", err)
	}
	if len(ids) == 0 {
		return ""
	}
	return advisoryReason(ids)
}

// advisoryReason is why a version is unmasked, for the log and the summary.
func advisoryReason(ids []string) string { return "security advisory " + strings.Join(ids, ", ") }
