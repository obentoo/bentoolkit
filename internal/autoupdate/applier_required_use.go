package autoupdate

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode"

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

// publishedOffers reads what every published ebuild of atom offers (see
// publishedEbuilds); a sibling whose offer cannot be read is skipped.
func (a *Applier) publishedOffers(atom, candidatePath string) []targets.Offered {
	var offers []targets.Offered
	for _, content := range a.publishedEbuilds(atom, candidatePath) {
		if o, err := targets.FromEbuild(content); err == nil {
			offers = append(offers, o)
		}
	}
	return offers
}

// publishedEbuilds reads the text of every published ebuild of atom, skipping
// the one being replaced in place and any that cannot be read: an unreadable
// sibling only narrows what counts as a regression.
func (a *Applier) publishedEbuilds(atom, candidatePath string) [][]byte {
	paths, err := filepath.Glob(filepath.Join(a.overlayPath, atom, "*.ebuild"))
	if err != nil {
		return nil
	}
	var contents [][]byte
	for _, path := range paths {
		if filepath.Base(path) == filepath.Base(candidatePath) {
			continue
		}
		content, err := os.ReadFile(path) //nolint:gosec // G304: an ebuild of the overlay this applier was constructed for
		if err == nil {
			contents = append(contents, content)
		}
	}
	return contents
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
		described, remedies := make([]string, len(tolerated)), make([]string, len(tolerated))
		for i, g := range tolerated {
			described[i], remedies[i] = g.String(), g.Remedy()
		}
		return hostDeclinedGates(depth, fmt.Sprintf(
			"no build phase was run for %s-%s: the pretend resolve refused its REQUIRED_USE on implementations %s requires "+
				"and no published version offers either (%s); it is no less installable than the published versions, "+
				"and upstream must widen its *_COMPAT before this host can build it: then %s (see the %s gate)",
			pkg, version, targets.PolicyFile, strings.Join(described, "; "), strings.Join(remedies, "; "), validate.GateRequiredUse)), true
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

// anyCompatGapGates answers a resolve whose missing build dependencies are
// explained by the candidate's PYTHON_COMPAT lacking every Python
// implementation the policy requires (targets.AnyCompatGap: python-any-r1,
// which REQUIRED_USE never catches). ok is false when the gap does not explain
// them, and the missing list keeps its "install these" reading.
//
// The two readings are requiredUseResolveFailure's, for the same reasons: a gap
// the published versions share is declined as the host's (the bump is no less
// installable than what is published), one a published version does not have
// fails the candidate. Either way the reason names the ebuild edit, never the
// old interpreter, which no host of this distribution is meant to install.
func (a *Applier) anyCompatGapGates(cand candidatePaths, pkg, version string, depth validate.Depth, missing []string) ([]validate.GateResult, bool) {
	policy, err := targets.LoadPolicy(a.overlayPath)
	if err != nil {
		return nil, false
	}
	content, err := os.ReadFile(cand.ebuildPath)
	if err != nil {
		return nil, false
	}
	atom := PackageAtom(pkg)
	gap, ok := policy.AnyCompatGapOf(atom, content, missing)
	if !ok {
		return nil, false
	}
	if !slices.ContainsFunc(a.publishedEbuilds(atom, cand.ebuildPath), gap.OfferedBy) {
		return hostDeclinedGates(depth, targets.AnyCompatGapReason(pkg, version, gap)), true
	}
	return append(hostDeclinedGates(depth, fmt.Sprintf(
		"no build phase was run for %s-%s: its PYTHON_COMPAT offers no implementation %s requires (see the %s gate)",
		pkg, version, targets.PolicyFile, validate.GateRequiredUse)), validate.GateResult{
		Gate:    validate.GateRequiredUse,
		Outcome: validate.OutcomeFailed,
		Reason: fmt.Sprintf("%s-%s drops every Python implementation %s requires while a published version offers one; %s before publishing",
			pkg, version, targets.PolicyFile, gap.Remedy()),
		Findings: []validate.Finding{{Gate: validate.GateRequiredUse, Severity: validate.SeverityError, Detail: gap.String()}},
		Declined: validate.DeclineCandidate,
	}), true
}

// requiredUseFallbackEnv returns the USE_EXPAND assignments that let a
// REQUIRED_USE refusal requiredUseResolveFailure reads as tolerated be
// resolved and built anyway: each tolerated gap's group set to the newest
// implementation the candidate offers (PYTHON_SINGLE_TARGET=python3_14). It
// returns nil for any other refusal, which keeps its old reading.
//
// Declining a tolerated gap as the host's left the bump waiting until upstream
// widened its *_COMPAT, and the published version, with the very same gap,
// stayed what users got: dev-python/conda 26.11.0 waited on python3_15 on
// 2026-12-18 while 26.10.0 offered no python3_15 either. Proving the candidate
// on what it does offer is the proof the published version was held to.
func (a *Applier) requiredUseFallbackEnv(cand candidatePaths, pkg string, err error) []string {
	var rue *validate.RequiredUseError
	if !errors.As(err, &rue) {
		return nil
	}
	policy, perr := targets.LoadPolicy(a.overlayPath)
	if perr != nil {
		return nil
	}
	var refused []validate.Finding
	for _, c := range rue.Constraints {
		if policy.MentionsRequiredGroup(c) {
			refused = append(refused, validate.Finding{Gate: validate.GateRequiredUse, Detail: c})
		}
	}
	if len(refused) == 0 {
		return nil
	}
	tolerated := a.toleratedGaps(policy, cand, PackageAtom(pkg))
	if !explainsAll(tolerated, refused) {
		return nil
	}
	return targetFallbackEnv(tolerated)
}

// fallbackDependencyGates asks the resolve again with env (see
// requiredUseFallbackEnv). ok is false when that resolve cannot answer either,
// so the caller keeps the original refusal's reading. Otherwise stop reports
// whether the build is declined, with gates naming what this host lacks for
// the fallback implementation.
func (a *Applier) fallbackDependencyGates(ctx context.Context, cand candidatePaths, pkg, version string, depth validate.Depth, deps validate.BuildDeps, scope validate.ResolveScope, env []string) (gates []validate.GateResult, stop, ok bool) {
	scope.TargetEnv = env
	satisfied, missing, err := validate.DependenciesSatisfiedIn(ctx, cand.repoRoot, pkg, version, scope, deps)
	if err != nil {
		a.logger().Info("build gates: the resolve on the candidate's newest implementation failed too; the REQUIRED_USE refusal stands",
			"package", pkg, "version", version, "env", env, "err", err)
		return nil, false, false
	}
	if !satisfied {
		return hostDeclinedGates(depth, fmt.Sprintf(
			"this host does not hold the build dependencies of %s-%s built with %s, the newest implementation it offers "+
				"(%s requires one that neither it nor any published version offers), so no build phase was run; %s to validate it here",
			pkg, version, strings.Join(env, " "), targets.PolicyFile, validate.DependencyAction(missing))), true, true
	}
	a.logger().Info("build gates: REQUIRED_USE refused on a gap the published versions share; building on the newest implementation the candidate offers",
		"package", pkg, "version", version, "env", env)
	return nil, false, true
}

// targetFallbackEnv returns one assignment per group of gaps, the group's
// variable (python_single_target -> PYTHON_SINGLE_TARGET) set to the newest
// implementation the gap's package offers. A gap offering nothing adds none.
func targetFallbackEnv(gaps []targets.Gap) []string {
	seen := map[string]bool{}
	var env []string
	for _, g := range gaps {
		impl := newestImpl(g.Offered)
		if impl == "" || seen[g.Group] {
			continue
		}
		seen[g.Group] = true
		env = append(env, strings.ToUpper(g.Group)+"="+impl)
	}
	return env
}

// newestImpl returns the highest of impls by their numeric parts, so
// python3_10 outranks python3_9 (a lexical sort says otherwise). Empty when
// impls is.
func newestImpl(impls []string) string {
	newest := ""
	for _, impl := range impls {
		if newest == "" || compareImpl(impl, newest) > 0 {
			newest = impl
		}
	}
	return newest
}

// compareImpl orders two implementation names: their non-numeric prefixes
// first, then each run of digits as a number.
func compareImpl(a, b string) int {
	pa, na := splitImpl(a)
	pb, nb := splitImpl(b)
	if c := strings.Compare(pa, pb); c != 0 {
		return c
	}
	return slices.Compare(na, nb)
}

// splitImpl splits python3_14 into "python" and [3 14], lua5-4 into "lua" and
// [5 4].
func splitImpl(impl string) (string, []int) {
	i := strings.IndexFunc(impl, unicode.IsDigit)
	if i < 0 {
		return impl, nil
	}
	var nums []int
	for _, f := range strings.FieldsFunc(impl[i:], func(r rune) bool { return !unicode.IsDigit(r) }) {
		n, err := strconv.Atoi(f)
		if err != nil {
			continue
		}
		nums = append(nums, n)
	}
	return impl[:i], nums
}
