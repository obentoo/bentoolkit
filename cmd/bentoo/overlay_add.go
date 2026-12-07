package main

import (
	"fmt"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/overlay"
	"github.com/spf13/cobra"
)

// newAddCmd builds `overlay add`.
func newAddCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:         "add [paths...]",
		Annotations: map[string]string{cancellableAnnotation: "true"},
		Short:       i18n.N("Add files to the staging area"),
		Long: i18n.N(`Add files to the Git staging area in the overlay repository.
If no paths are specified, adds all changes (equivalent to "git add .").
After "overlay autoupdate --apply", use --autoupdate instead: a bare add also
stages whatever any other session left modified in the checkout.`),
		RunE: runAdd,
	}
	cmd.Flags().Bool(addAutoupdateFlag, false, i18n.N("Stage only the files autoupdate --apply recorded as written, and name every other change as left unstaged"))
	return cmd
}

func runAdd(cmd *cobra.Command, args []string) error {
	log := logging.FromContext(commandContext(cmd))
	ctx := commandContext(cmd)

	autoupdateOnly, err := cmd.Flags().GetBool(addAutoupdateFlag)
	if err != nil {
		return failWith(1, fmt.Errorf("reading --%s: %w", addAutoupdateFlag, err))
	}
	if autoupdateOnly {
		return runAddAutoupdate(cmd, args)
	}

	appCtx, err := loadAppContext(cmd)
	if err != nil {
		log.Error("loading config: failed", "err", err)
		return exitWith(1)
	}

	result, err := overlay.AddFiles(ctx, appCtx.Config, args...)
	if err != nil {
		log.Error("staging files: failed", "err", err)
		return exitWith(1)
	}

	// Display errors for individual files
	for _, e := range result.Errors {
		log.Error("staging a file: failed", "err", e)
	}

	// Display success message if any files were added.
	// Show only what is staged in the index — not the whole working tree — so
	// "overlay add <pkg>" reports just the package(s) the user staged.
	if len(result.Added) > 0 {
		statuses, err := overlay.StagedStatus(ctx, appCtx.Config)
		if err != nil {
			log.Error("getting status: failed", "err", err)
			return exitWith(1)
		}
		// Plain text, by the same call runStatus documents at length: the library
		// composes what was staged, this command shows it, and nothing here
		// re-applies the colour overlay.FormatStatus used to decide for it.
		uiInfo(overlay.FormatStatus(statuses))
	}

	// Exit with error if there were any failures
	if result.HasErrors() {
		return exitWith(1)
	}
	return nil
}
