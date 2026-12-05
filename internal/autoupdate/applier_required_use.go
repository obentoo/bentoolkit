package autoupdate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// requiredUseGate checks the staged candidate against the overlay's
// .autoupdate/targets.toml. ok is false when the overlay declares no policy:
// there is then nothing to report, and no gate is listed.
//
// Only a REGRESSION fails: an implementation the candidate drops while a
// published version of the same package offers it. A gap the published
// versions already have is a warning, because refusing the bump would keep the
// older version, which is no more installable — the sweep, `overlay targets`,
// is where that backlog is worked down.
func (a *Applier) requiredUseGate(cand candidatePaths, pkg, version string) (validate.GateResult, bool) {
	policy, err := targets.LoadPolicy(a.overlayPath)
	if errors.Is(err, targets.ErrNoPolicy) {
		return validate.GateResult{}, false
	}
	skip := func(format string, args ...any) (validate.GateResult, bool) {
		return validate.GateResult{
			Gate:    validate.GateRequiredUse,
			Outcome: validate.OutcomeSkipped,
			Reason:  fmt.Sprintf(format, args...),
		}, true
	}
	if err != nil {
		a.logger().Warn("the target policy could not be read", "package", pkg, "version", version, "err", err)
		return skip("the target policy could not be read, so %s-%s was not checked against it: %v", pkg, version, err)
	}

	atom := PackageAtom(pkg)
	content, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return skip("the staged ebuild of %s-%s could not be read: %v", pkg, version, err)
	}
	offered, err := targets.FromEbuild(content)
	if err != nil {
		return skip("what %s-%s offers could not be read from its text: %v", pkg, version, err)
	}

	gaps := policy.Check(atom, offered)
	if len(gaps) == 0 {
		return validate.GateResult{
			Gate:    validate.GateRequiredUse,
			Outcome: validate.OutcomePass,
			Reason:  fmt.Sprintf("%s-%s offers every implementation %s requires", pkg, version, targets.PolicyFile),
		}, true
	}

	published := a.publishedOffers(atom, cand.ebuildPath)
	var findings []validate.Finding
	regressed := false
	for _, g := range gaps {
		severity, detail := validate.SeverityWarning, fmt.Sprintf("%s; no published version offers it either", g)
		if lost := lostImpls(g, published); len(lost) > 0 {
			regressed = true
			severity = validate.SeverityError
			detail = fmt.Sprintf("%s; a published version offers %s, so this bump would take it away", g, strings.Join(lost, " "))
		}
		findings = append(findings, validate.Finding{Gate: validate.GateRequiredUse, Severity: severity, Detail: detail})
	}

	if !regressed {
		return validate.GateResult{
			Gate:     validate.GateRequiredUse,
			Outcome:  validate.OutcomePass,
			Reason:   fmt.Sprintf("%s-%s lacks a required implementation the published versions already lack; `bentoo overlay targets` lists it", pkg, version),
			Findings: findings,
		}, true
	}
	return validate.GateResult{
		Gate:    validate.GateRequiredUse,
		Outcome: validate.OutcomeFailed,
		Reason: fmt.Sprintf("%s-%s drops an implementation %s requires and a published version offers; widen its *_COMPAT before publishing",
			pkg, version, targets.PolicyFile),
		Findings: findings,
		Declined: validate.DeclineCandidate,
	}, true
}

// publishedOffers reads what every published ebuild of atom offers, skipping
// the one being replaced in place and any whose text cannot be read: an
// unreadable sibling only narrows what counts as a regression.
func (a *Applier) publishedOffers(atom, candidatePath string) []targets.Offered {
	paths, err := filepath.Glob(filepath.Join(a.overlayPath, atom, "*.ebuild"))
	if err != nil {
		return nil
	}
	var offers []targets.Offered
	for _, path := range paths {
		if filepath.Base(path) == filepath.Base(candidatePath) {
			continue
		}
		content, err := os.ReadFile(path) //nolint:gosec // G304: an ebuild of the overlay this applier was constructed for
		if err != nil {
			continue
		}
		if o, err := targets.FromEbuild(content); err == nil {
			offers = append(offers, o)
		}
	}
	return offers
}

// lostImpls returns the missing implementations of g that some published
// version offers.
func lostImpls(g targets.Gap, published []targets.Offered) []string {
	var lost []string
	for _, impl := range g.Missing {
		for _, o := range published {
			if slices.Contains(o[g.Group], impl) {
				lost = append(lost, impl)
				break
			}
		}
	}
	return lost
}

// requiredUseResolveFailure answers a pretend resolve refused for REQUIRED_USE
// with the gate list the caller returns instead of running a build. ok is false
// when the refusal is not one the overlay's policy explains: no refused
// constraint involves a group the policy requires, so it is this host's USE and
// keeps the undetermined answer it always had.
//
// A refusal the policy explains has two readings:
//
//   - The candidate's gaps are all ones the published versions share — the very
//     gaps the static required-use gate tolerated with a warning. Emerge refuses
//     them because the policy's targets are enabled on this host, but the bump is
//     no worse than what is published, so it is declined as the HOST's, like a
//     missing build dependency: no build phase ran, and nothing a repair session
//     could edit would fix it, since the fix is upstream widening its *_COMPAT.
//     No second required-use gate is added: the static one already names the
//     gap, and a FAILED beside its PASS would contradict it.
//   - Anything else — a regression, or a refusal the static check did not
//     foresee — fails a second required-use gate on the candidate, as before.
func (a *Applier) requiredUseResolveFailure(cand candidatePaths, pkg, version string, depth validate.Depth, err error) ([]validate.GateResult, bool) {
	var rue *validate.RequiredUseError
	if !errors.As(err, &rue) {
		return nil, false
	}
	policy, perr := targets.LoadPolicy(a.overlayPath)
	if perr != nil {
		return nil, false
	}
	var findings []validate.Finding
	for _, c := range rue.Constraints {
		if policy.MentionsRequiredGroup(c) {
			findings = append(findings, validate.Finding{Gate: validate.GateRequiredUse, Severity: validate.SeverityError, Detail: c})
		}
	}
	if len(findings) == 0 {
		return nil, false
	}

	if tolerated := a.toleratedGaps(policy, cand, PackageAtom(pkg)); explainsAll(tolerated, findings) {
		described := make([]string, len(tolerated))
		for i, g := range tolerated {
			described[i] = g.String()
		}
		return hostDeclinedGates(depth, fmt.Sprintf(
			"no build phase was run for %s-%s: the pretend resolve refused its REQUIRED_USE on implementations %s requires "+
				"and no published version offers either (%s); it is no less installable than the published versions, "+
				"and upstream must widen its *_COMPAT before this host can build it (see the %s gate)",
			pkg, version, targets.PolicyFile, strings.Join(described, "; "), validate.GateRequiredUse)), true
	}

	return append(hostDeclinedGates(depth, fmt.Sprintf(
		"no build phase was run for %s-%s: the pretend resolve refused its REQUIRED_USE (see the %s gate)",
		pkg, version, validate.GateRequiredUse)), validate.GateResult{
		Gate:    validate.GateRequiredUse,
		Outcome: validate.OutcomeFailed,
		Reason: fmt.Sprintf("emerge refused %s-%s: its REQUIRED_USE cannot be met with the implementations %s requires",
			pkg, version, targets.PolicyFile),
		Findings: findings,
		Declined: validate.DeclineCandidate,
	}), true
}

// toleratedGaps returns the staged candidate's (atom's) gaps against policy when there
// is at least one and none is a regression — the case requiredUseGate passes
// with a warning. It returns nil otherwise, including when the candidate's text
// cannot be read: an unread candidate tolerates nothing.
func (a *Applier) toleratedGaps(policy *targets.Policy, cand candidatePaths, atom string) []targets.Gap {
	content, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return nil
	}
	offered, err := targets.FromEbuild(content)
	if err != nil {
		return nil
	}
	gaps := policy.Check(atom, offered)
	published := a.publishedOffers(atom, cand.ebuildPath)
	for _, g := range gaps {
		if len(lostImpls(g, published)) > 0 {
			return nil
		}
	}
	return gaps
}

// explainsAll reports whether every refused constraint involves a group one of
// the tolerated gaps is in.
func explainsAll(tolerated []targets.Gap, refused []validate.Finding) bool {
	if len(tolerated) == 0 {
		return false
	}
	for _, f := range refused {
		if !slices.ContainsFunc(tolerated, func(g targets.Gap) bool { return strings.Contains(f.Detail, g.Group+"_") }) {
			return false
		}
	}
	return true
}
