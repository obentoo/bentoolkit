package autoupdate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// ErrPinUnresolved is returned when a record's pin_pattern finds no commit in
// pin_url. It is an error rather than "up to date": a consumer that renamed its
// pin would otherwise hide every later move of it.
var ErrPinUnresolved = errors.New("pin_pattern found no commit")

// fullCommitRe is a whole commit hash; an abbreviated one could be contained in
// an unrelated value of the ebuild.
var fullCommitRe = regexp.MustCompile(`^[0-9a-f]{40}$`)

// holdsPinnedCommit reports whether pkg's current ebuild names the commit its
// consumer pins at pin_url. The whole ebuild is searched, since the variable
// holding the commit differs per package (GIT_COMMIT, TG_OWT_COMMIT).
//
// The record's headers are not sent: pin_url is another project's file, outside
// the record's credential scope.
func (c *Checker) holdsPinnedCommit(ctx context.Context, pkg string, cfg *registry.PackageConfig) (bool, error) {
	content, err := c.fetchContent(ctx, cfg.PinURL, nil, packageCredentialScope(cfg), c.operationTimeout(cfg))
	if err != nil {
		return false, fetchFailure(fmt.Errorf("pin %s: %w", cfg.PinURL, err))
	}
	re, err := regexp.Compile(cfg.PinPattern)
	if err != nil {
		return false, fmt.Errorf("invalid pin_pattern %q: %w", cfg.PinPattern, err)
	}
	m := re.FindSubmatch(content)
	if len(m) < 2 || !fullCommitRe.Match(m[1]) {
		return false, fmt.Errorf("%w: %q in %s", ErrPinUnresolved, cfg.PinPattern, cfg.PinURL)
	}
	current, err := ebuilds.SelectCurrentEbuild(c.logger(), c.overlayPath, pkg, c.seriesFor(pkg))
	if err != nil {
		return false, fmt.Errorf("finding the current ebuild of %s: %w", pkg, err)
	}
	body, err := os.ReadFile(current.Path)
	if err != nil {
		return false, fmt.Errorf("reading the current ebuild of %s: %w", pkg, err)
	}
	return bytes.Contains(body, m[1]), nil
}
