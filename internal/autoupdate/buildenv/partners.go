package buildenv

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// A candidate that pins a partner nobody has published yet (media-libs/mesa on
// ~dev-util/mesa_clc-${PV}) can never have its dependencies installed: the
// environment holds the published trees and this one candidate. The run's
// siblings repository does not close the gap, since its ebuilds have no
// Manifest to build from. It does let emerge name the partners, so they are
// declared provided and everything else is installed.

// providedDir is package.provided in its directory form, so what an image
// declares there itself stays.
const providedDir = "/etc/portage/profile/package.provided"

// installWithoutPartners is Prepare's second attempt, after failure: the
// dependencies are installed without the coupled partners that only this run
// holds. It returns the partners a build phase needs; one needed only at run
// time is left out of the answer, since no build phase misses it. failure
// stands when no partner explains it.
func (s *Session) installWithoutPartners(ctx context.Context, req PrepareRequest, failure error) ([]string, error) {
	if len(req.Partners) == 0 || ctx.Err() != nil {
		return nil, failure
	}
	// The resolve alone passes: a dependency failed to build, and no partner is
	// missing.
	if _, err := s.emergeLocked(ctx, req.Atom, "--pretend"); err == nil {
		return nil, failure
	}
	missing, atBuild, err := s.missingPartnersLocked(ctx, req)
	if err != nil {
		return nil, err
	}
	if len(missing) == 0 {
		return nil, failure
	}
	if err := s.provideLocked(ctx, missing); err != nil {
		return nil, err
	}
	if out, err := s.emergeLocked(ctx, req.Atom); err != nil {
		return nil, fmt.Errorf("%w: installing the build dependencies of %s without %s (coupled with it and not published yet): %w%s",
			ErrEnvironment, req.Atom, strings.Join(missing, ", "), err, s.emergeFailure(req.Atom, out))
	}
	return atBuild, nil
}

// missingPartnersLocked asks emerge, with the run's siblings repository
// visible, which partners an install would take, and which of them a build
// phase needs. The resolver answers, so a partner whose version, slot or USE
// does not match the candidate's dependency is not one of them. The repository
// is out of sight again on return.
func (s *Session) missingPartnersLocked(ctx context.Context, req PrepareRequest) (all, atBuild []string, err error) {
	if err := s.shipLocked(ctx, []string{req.Siblings.Root}); err != nil {
		return nil, nil, err
	}
	conf := reposConf(req.Siblings.Name())
	if err := s.writeLocked(ctx, conf, req.Siblings.RepoSection()); err != nil {
		return nil, nil, fmt.Errorf("%w: registering this run's candidates: %w", ErrEnvironment, err)
	}
	out, resolveErr := s.emergeLocked(ctx, req.Atom, "--pretend")
	// Unanswered, the narrower question costs depth, never correctness.
	buildOut := out
	if resolveErr == nil {
		if narrower, err := s.emergeLocked(ctx, req.Atom, "--pretend", validate.BuildOnlyDependencies); err == nil {
			buildOut = narrower
		}
	}
	if err := s.removeLocked(ctx, conf); err != nil {
		return nil, nil, fmt.Errorf("%w: hiding this run's candidates again: %w", ErrEnvironment, err)
	}
	if resolveErr != nil {
		return nil, nil, fmt.Errorf("%w: resolving the build dependencies of %s with this run's candidates visible: %w%s",
			ErrEnvironment, req.Atom, resolveErr, s.emergeFailure(req.Atom, out))
	}
	return partnersListed(req, out), partnersListed(req, buildOut), nil
}

// partnersListed returns the partners a pretend run's merge list names.
func partnersListed(req PrepareRequest, mergeList []byte) []string {
	return slices.DeleteFunc(req.Siblings.Listed(string(mergeList)), func(cpv string) bool {
		return !slices.Contains(req.Partners, cpv)
	})
}

// provideLocked has Portage take cpvs as installed for the next emerge. An
// image that keeps package.provided as a file keeps its entries beside ours.
func (s *Session) provideLocked(ctx context.Context, cpvs []string) error {
	script := `if [ -f "$1" ]; then mv "$1" "$1.image" && mkdir "$1" && mv "$1.image" "$1/image"; fi`
	if out, err := s.runLocked(ctx, []string{"sh", "-c", script, "sh", providedDir}, nil); err != nil {
		return fmt.Errorf("%w: opening %s: %w%s", ErrEnvironment, providedDir, err, tail(out))
	}
	if err := s.writeLocked(ctx, providedDir+"/bentoolkit", strings.Join(cpvs, "\n")+"\n"); err != nil {
		return fmt.Errorf("%w: declaring %s provided: %w", ErrEnvironment, strings.Join(cpvs, ", "), err)
	}
	return nil
}
