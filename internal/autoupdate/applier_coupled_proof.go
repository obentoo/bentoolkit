package autoupdate

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/parse"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// A coupled pair whose members pin each other's version (media-libs/mesa on
// ~dev-util/mesa_clc-${PV}) could never be proved on a host without root: the
// dependent's build gates were declined until its partner was installed, the
// partner is installed only once published, and coupled bumps are published
// together or not at all. So when the ONLY dependencies this host lacks are
// coupled candidates of the same run, the build gates run the phases that do
// not need them installed (up to patches), the deeper ones stay declined over
// the host, and the proof records which candidates it must be published with.
//
// A container or VM is no different: it can install, but only what is
// published, so there the environment reports the partners it had to leave out
// (buildenv.Session.Prepare).

// coupledPartnersMissing is what the place a candidate builds in lacks when
// that is nothing but coupled candidates of the same run.
type coupledPartnersMissing struct {
	// cpvs are the candidates, as category/package-version, sorted.
	cpvs []string
	// where names the build environment; "" is this host.
	where string
}

// place is where the candidate builds, as a gate's reason names it.
func (m *coupledPartnersMissing) place() string {
	if m.where == "" {
		return "this host"
	}
	return m.where
}

// missingCoupledPartners returns the missing entries as coupled partners when
// every one of them is a candidate of this run of a package in partners (the
// cooldown_with of the package being built), and nil otherwise: a single
// dependency of any other kind keeps the build declined, as before.
//
// An installed package that blocks the candidate counts too when it is a
// partner with a candidate among siblings (the run's candidates, as
// category/package-version): publishing that candidate is what replaces the
// blocking copy. gst-plugins-va 1.28.10 waited on 2026-12-12 for the host to
// drop ::gentoo's gst-plugins-bad, which blocks the split va package, while the
// overlay's bad 1.28.10 was its coupled candidate in the same run and itself
// waited on va: neither could ever be proved.
func missingCoupledPartners(partners, missing, siblings []string) *coupledPartnersMissing {
	if len(partners) == 0 || len(missing) == 0 {
		return nil
	}
	cpvs := make([]string, 0, len(missing))
	for _, entry := range missing {
		cpv, ok := coupledPartnerOf(partners, siblings, entry)
		if !ok {
			return nil
		}
		cpvs = append(cpvs, cpv)
	}
	slices.Sort(cpvs)
	return &coupledPartnersMissing{cpvs: slices.Compact(cpvs)}
}

// coupledPartnerOf returns the run's candidate of a coupled partner an
// unsatisfied entry stands for: the entry itself when it is such a candidate,
// or the partner's candidate among siblings when the entry is that partner,
// installed, blocking.
func coupledPartnerOf(partners, siblings []string, entry string) (string, bool) {
	if cpv, sibling := validate.SiblingOfRun(entry); sibling {
		_, _, ok := splitPartnerCPV(partners, cpv)
		return cpv, ok
	}
	blocker, ok := validate.BlockerOfCandidate(entry)
	if !ok || !slices.Contains(partners, blocker) {
		return "", false
	}
	for _, cpv := range siblings {
		if atom, _, ok := splitPartnerCPV(partners, cpv); ok && atom == blocker {
			return cpv, true
		}
	}
	return "", false
}

// coupledCandidates returns the run's candidates, of siblings, that belong to a
// package in partners.
func coupledCandidates(partners, siblings []string) []string {
	var cpvs []string
	for _, cpv := range siblings {
		if _, _, ok := splitPartnerCPV(partners, cpv); ok {
			cpvs = append(cpvs, cpv)
		}
	}
	return cpvs
}

// splitPartnerCPV splits cpv into the partner atom it belongs to and its
// version; ok is false when it is no version of a package in partners.
func splitPartnerCPV(partners []string, cpv string) (atom, version string, ok bool) {
	for _, partner := range partners {
		if rest, found := strings.CutPrefix(cpv, partner+"-"); found && ebuild.IsValidVersion(rest) {
			return partner, rest, true
		}
	}
	return "", "", false
}

// gates turns what the build gates reported for the phases up to patches into
// the gate list of the depth the bump was asked to prove.
//
//   - The run failed: every build gate is declined over the host, as it was
//     before any phase was attempted without the partners, naming the failure.
//     With a dependency missing a failure is never read as the ebuild's.
//   - Otherwise the reported gates stand, each PASS noting what it ran
//     without, and the rungs past patches are declined over the host.
func (m *coupledPartnersMissing) gates(built []validate.GateResult, buildErr error, pkg, version string, depth validate.Depth) []validate.GateResult {
	names := strings.Join(m.cpvs, ", ")
	if buildErr != nil {
		cause := buildErr.Error()
		for _, gate := range built {
			if gate.Outcome == validate.OutcomeFailed && gate.Reason != "" {
				cause = gate.Reason
				break
			}
		}
		return hostDeclinedGates(depth, fmt.Sprintf(
			"%s does not hold the build dependencies of %s-%s; publish and install %s (a candidate of this same run, so not published yet) first to validate it there; "+
				"the phases up to %s were attempted without it and failed: %s",
			m.place(), pkg, version, names, validate.DepthPatches, cause))
	}

	out := make([]validate.GateResult, 0, len(built)+2)
	for _, gate := range built {
		if gate.Outcome == validate.OutcomePass {
			note := fmt.Sprintf("run without %s installed: coupled by cooldown_with, a candidate of this same run, published together with this bump", names)
			if gate.Reason != "" {
				note = gate.Reason + "; " + note
			}
			gate.Reason = note
		}
		out = append(out, gate)
	}
	if depth <= validate.DepthPatches {
		return out
	}
	deeper := fmt.Sprintf(
		"%s-%s was validated up to %s without %s installed (coupled by cooldown_with and a candidate of this same run, so not published yet); "+
			"the deeper build phases need it installed, so they were not run on %s",
		pkg, version, validate.DepthPatches, names, m.place())
	for _, gate := range hostDeclinedGates(depth, deeper) {
		if rung, ok := gateDepths[gate.Gate]; ok && rung > validate.DepthPatches {
			out = append(out, gate)
		}
	}
	return out
}

// partnersNotPublishedWith says why a proof that ran without the coupled
// candidates in publishedWith may not be promoted now, or "" when it may: each
// of them is already in the published overlay, or is a member of the barrier
// pkg meets in this wave at exactly that version, where coupled bumps are
// published together or not at all.
func (a *Applier) partnersNotPublishedWith(pkg string, publishedWith []string) string {
	partners := a.coupledPartners(pkg)
	for _, cpv := range publishedWith {
		atom, version, ok := splitPartnerCPV(partners, cpv)
		if !ok {
			return fmt.Sprintf("the retained tree was proved without %s installed, on the promise that it is published together with this bump, "+
				"and packages.toml no longer couples the two (cooldown_with), so nothing keeps that promise", cpv)
		}
		if a.partnerPublished(atom, version) || a.partnerMeetsAtBarrier(pkg, atom, version) {
			continue
		}
		return fmt.Sprintf("the retained tree was proved without %s installed, on the promise that it is published together with this bump, "+
			"and %s is neither in the overlay nor published with it in this run", cpv, cpv)
	}
	return ""
}

// partnerPublished reports whether the published overlay holds the ebuild of
// atom at version.
func (a *Applier) partnerPublished(atom, version string) bool {
	category, name, ok := ebuilds.SplitPkgAtom(atom)
	if !ok {
		return false
	}
	info, err := os.Stat(filepath.Join(a.overlayPath, category, name, name+"-"+version+".ebuild"))
	return err == nil && info.Mode().IsRegular()
}

// partnerMeetsAtBarrier reports whether a pending candidate of atom at version
// meets pkg at its coupled barrier in the current wave.
func (a *Applier) partnerMeetsAtBarrier(pkg, atom, version string) bool {
	run := a.coupledRunFor()
	for _, update := range a.pending.List() {
		if PackageAtom(update.Package) != atom || !run.meets(pkg, update.Package) {
			continue
		}
		candidate := parse.StripVersionPrefix(strings.TrimSpace(update.NewVersion))
		if a.candidateVersion(update.Package, candidate, &update) == version {
			return true
		}
	}
	return false
}

// meets reports whether pkg and partner are members of one barrier of the
// current wave.
func (c *coupledRun) meets(pkg, partner string) bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	g := c.groups[pkg]
	return g != nil && slices.Contains(g.members, partner)
}
