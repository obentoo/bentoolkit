package validate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
)

// dependencyExplainer rewords unbuildableHereReason's answer when something
// other than the host explains it: the missing list on success, the resolve
// error otherwise. ok false keeps the host's own sentence. nil explains nothing.
type dependencyExplainer func(missing []string, err error) (string, bool)

// policyExplainer explains a dependency answer through the overlay's
// .autoupdate/targets.toml, as `overlay autoupdate` does (requiredUseResolveFailure
// and anyCompatGapGates there). Without it `overlay validate` told the operator
// to install an old Python for an ebuild whose PYTHON_COMPAT lacks the
// distribution's implementation, and called a REQUIRED_USE refusal on such a gap
// undetermined (app-arch/rpm-6.1.1 under python3_15, 2026-12-13).
//
// It only rewords: the skip stays declined as the host's, because this command
// judges published ebuilds and has no candidate to refuse.
func policyExplainer(overlay string, target ebuildTarget, content []byte) dependencyExplainer {
	return func(missing []string, err error) (string, bool) {
		policy, perr := targets.LoadPolicy(overlay)
		if perr != nil {
			return "", false
		}
		atom, _, _ := strings.Cut(target.atom, "@")
		if err != nil {
			return requiredUsePolicyReason(policy, atom, target.version, content, err)
		}
		gap, ok := policy.AnyCompatGapOf(atom, content, missing)
		if !ok {
			return "", false
		}
		if slices.ContainsFunc(siblingEbuilds(target), gap.OfferedBy) {
			return fmt.Sprintf("no build phase was run for %s-%s: its %s, while another version of it offers one; %s",
				atom, target.version, gap, gap.Remedy()), true
		}
		return targets.AnyCompatGapReason(atom, target.version, gap), true
	}
}

// requiredUsePolicyReason explains a REQUIRED_USE refusal whose every
// constraint on a required group is a gap the ebuild's text shows, which
// covers the conditional `python? ( exactly-one-of ( ... ) )` form
// python-single-r1 behind a USE flag prints as well as the bare one.
func requiredUsePolicyReason(policy *targets.Policy, atom, version string, content []byte, err error) (string, bool) {
	var rue *RequiredUseError
	if !errors.As(err, &rue) {
		return "", false
	}
	offered, oerr := targets.FromEbuild(content)
	if oerr != nil {
		return "", false
	}
	gaps := policy.Check(atom, offered)
	if len(gaps) == 0 {
		return "", false
	}
	explained := false
	for _, c := range rue.Constraints {
		if !policy.MentionsRequiredGroup(c) {
			continue
		}
		if !slices.ContainsFunc(gaps, func(g targets.Gap) bool { return strings.Contains(c, g.Group+"_") }) {
			return "", false
		}
		explained = true
	}
	if !explained {
		return "", false
	}
	described, remedies := make([]string, len(gaps)), make([]string, len(gaps))
	for i, g := range gaps {
		described[i], remedies[i] = g.String(), g.Remedy()
	}
	return fmt.Sprintf("no build phase was run for %s-%s: the pretend resolve refused its REQUIRED_USE on implementations %s requires (%s); "+
		"no host of this distribution can build it until the ebuild is fixed: %s",
		atom, version, targets.PolicyFile, strings.Join(described, "; "), strings.Join(remedies, "; ")), true
}

// siblingEbuilds reads the other ebuilds of target's package directory; one
// that cannot be read only narrows what counts as offered elsewhere.
func siblingEbuilds(target ebuildTarget) [][]byte {
	if target.dir == "" {
		return nil
	}
	paths, err := filepath.Glob(filepath.Join(target.dir, "*.ebuild"))
	if err != nil {
		return nil
	}
	var contents [][]byte
	for _, path := range paths {
		// By version, not by target.path: realign's target has no path, and its
		// candidate may replace a published file of the same name.
		if strings.HasSuffix(filepath.Base(path), "-"+target.version+".ebuild") {
			continue
		}
		if content, err := os.ReadFile(path); err == nil { //nolint:gosec // G304: an ebuild beside the one being validated
			contents = append(contents, content)
		}
	}
	return contents
}
