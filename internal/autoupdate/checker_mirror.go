package autoupdate

import (
	"fmt"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/parse"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// The overlay carries python3_15 mirrors of ::gentoo ebuilds. Upstream's
// version says nothing about them: on 2026-11-28 ::gentoo moved dev-debug/gdb
// from 18.1-r2 to -r3 and app-editors/vim from 9.2.1373 to 9.2.1421, both
// without python3_15, Portage picked ::gentoo's, and @world broke on
// python3_15 profiles while every check reported the two as up to date.

// considerRemirror measures the record's current ebuild against ::gentoo's
// best version in its SLOT. When ::gentoo overtook it without python3_15, the
// check queues ::gentoo's version as a re-mirror in place of whatever upstream
// offered, unless upstream's own candidate is above ::gentoo's: that bump
// overtakes ::gentoo back. A failed check, a commit-tracked record and a run
// without a ::gentoo tree are left as they are.
func (c *Checker) considerRemirror(pkg string, cfg *registry.PackageConfig, res *CheckResult, err error) (*CheckResult, error) {
	if err != nil || res == nil || res.Error != nil || c.gentooPath == "" || res.CurrentVersion == "" {
		return res, err
	}
	atom, _ := ebuilds.SplitPkgSlot(pkg)
	category, pn, ok := ebuilds.SplitPkgAtom(atom)
	if !ok {
		return res, err
	}
	assessments, aerr := mirror.Assess(c.overlayPath, c.gentooPath, category, pn, cfg.Patched)
	if aerr != nil {
		c.logger().Warn("mirror: could not measure the package against ::gentoo", "package", pkg, "err", aerr)
		return res, err
	}
	for i := range assessments {
		if assessments[i].Ours == res.CurrentVersion {
			res.Mirror = &assessments[i]
		}
	}
	// A held record is checked report-only: the overtaken mirror is reported
	// by the mirror sweep (refused by its hold), never queued here — unless
	// ::gentoo overtook it by a revision only (HoldAllowsRemirror).
	if res.Mirror == nil || res.Mirror.State != mirror.StateOvertaken || c.pending == nil {
		return res, err
	}
	if res.Hold && !HoldAllowsRemirror(res.CurrentVersion, res.Mirror.Gentoo) {
		return res, err
	}
	if c.upstreamOvertakesGentoo(pkg, cfg, res) {
		c.logger().Info("mirror: overtaken by ::gentoo, but upstream's candidate is above it", "package", pkg,
			"ours", res.CurrentVersion, "gentoo", res.Mirror.Gentoo, "upstream", res.UpstreamVersion)
		return res, err
	}
	update := PendingUpdate{
		Package:        pkg,
		CurrentVersion: res.CurrentVersion,
		NewVersion:     res.Mirror.Gentoo,
		Remirror:       true,
		Status:         StatusPending,
		DetectedAt:     time.Now(),
	}
	if perr := c.pending.Add(update); perr != nil {
		res.Error = fmt.Errorf("queueing the re-mirror of %s at ::gentoo's %s: %w", pkg, res.Mirror.Gentoo, perr)
		return res, res.Error
	}
	res.HasUpdate, res.NotComparable, res.Remirror = true, false, true
	// Hold means "reported, never queued" to every reader of the result, and
	// this one IS queued. Left set, the plan dropped sys-libs/glibc 2.44-r9 on
	// 2026-12-31, so no check ever proved it and every --apply asked for one.
	res.Hold = false
	res.UpstreamVersion, res.HeldBy, res.ManualPromotion = res.Mirror.Gentoo, "", ""
	c.logger().Warn("mirror: overtaken by ::gentoo without python3_15, re-mirror queued", "package", pkg,
		"ours", res.CurrentVersion, "gentoo", res.Mirror.Gentoo, "slot", res.Mirror.Slot, "gentoo_ebuild", res.Mirror.GentooEbuild)
	return res, err
}

// upstreamOvertakesGentoo reports whether the bump the check just queued for
// pkg targets a version above ::gentoo's best.
func (c *Checker) upstreamOvertakesGentoo(pkg string, cfg *registry.PackageConfig, res *CheckResult) bool {
	if !res.HasUpdate || res.HeldBy != "" || res.NotComparable || c.pending == nil {
		return false
	}
	entry, ok := c.pending.Get(pkg)
	if !ok || entry.Remirror {
		return false
	}
	target := ebuilds.ApplyRevision(parse.StripVersionPrefix(entry.NewVersion), cfg.Revision)
	return ebuild.CompareVersions(target, res.Mirror.Gentoo) > 0
}
