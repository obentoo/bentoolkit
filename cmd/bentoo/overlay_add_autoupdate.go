package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/overlay"
)

// addAutoupdateFlag selects the staging of the autoupdate record only.
const addAutoupdateFlag = "autoupdate"

// runAddAutoupdate is `overlay add --autoupdate`: it stages the paths the
// autoupdate record lists, prints what it staged, refused and left alone, and
// exits 1 whenever anything recorded was not staged or nothing could be.
func runAddAutoupdate(cmd *cobra.Command, args []string) error {
	if len(args) > 0 {
		return failWith(1, fmt.Errorf("--%s stages the recorded autoupdate files and takes no paths (got %s)", addAutoupdateFlag, strings.Join(args, " ")))
	}
	ctx := commandContext(cmd)
	log := logging.FromContext(ctx)

	appCtx, err := loadAppContext(cmd)
	if err != nil {
		log.Error("loading config: failed", "err", err)
		return exitWith(1)
	}

	result, err := overlay.AddAutoupdate(ctx, appCtx.Config)
	if result != nil {
		printAutoupdateAdd(result)
	}
	switch {
	case err == nil:
		return nil
	case errors.Is(err, overlay.ErrRefusedPaths):
		// The refusals were just printed with their reasons.
		return exitWith(1)
	case errors.Is(err, overlay.ErrForeignStaged):
		uiWarn(i18n.T("Unstage them with 'git restore --staged <path>', then run again."))
		return failWith(1, err)
	default:
		return failWith(1, fmt.Errorf("overlay add --%s: %w", addAutoupdateFlag, err))
	}
}

// printAutoupdateAdd lists, one path per line, what was staged, what was
// refused and why, and every other change left as it is.
func printAutoupdateAdd(r *overlay.AutoupdateAddResult) {
	if len(r.ForeignStaged) > 0 {
		uiWarn(i18n.T("Already staged, not written by autoupdate (nothing was staged):"))
		for _, p := range r.ForeignStaged {
			uiWarn("  " + p)
		}
	}
	if len(r.Staged) > 0 {
		uiInfo(i18n.T("Staged (written by autoupdate):"))
		for _, p := range r.Staged {
			uiInfo("  " + p)
		}
	}
	if len(r.Refused) > 0 {
		uiWarn(i18n.T("Not staged (kept in the autoupdate record):"))
		for _, f := range r.Refused {
			uiWarn(fmt.Sprintf("  %s (%s)", f.Path, f.Reason))
		}
	}
	if len(r.Foreign) > 0 {
		uiInfo(i18n.T("Left unstaged (not written by autoupdate):"))
		for _, p := range r.Foreign {
			uiInfo("  " + p)
		}
	}
}
