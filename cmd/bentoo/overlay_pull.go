package main

import (
	"fmt"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/overlay"
	"github.com/spf13/cobra"
)

var (
	pullRebase bool
	pullMerge  bool
	pullDryRun bool
)

// newPullCmd builds `overlay pull`.
func newPullCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:         "pull",
		Annotations: map[string]string{cancellableAnnotation: "true"},
		// "sync" is the name this command shipped under. It stays as an alias so
		// existing scripts and muscle memory keep working.
		Aliases: []string{"sync"},
		Short:   i18n.N("Pull upstream changes into the overlay"),
		Long: i18n.N(`Fetch the configured remote and integrate the current branch's upstream.

By default the integration is fast-forward only: if the overlay has diverged
from its upstream, the pull refuses rather than writing a merge commit. Use
--rebase to replay local commits on top of the upstream, or --merge to accept
a merge commit.

Uncommitted changes do not stop a fast-forward unless the new commits write one
of the changed files. --rebase and --merge need a clean worktree. --autostash
sets the changes aside and puts them back afterwards, with any of the three.`),
		RunE: runPull,
	}
	cmd.Flags().BoolVar(&pullRebase, "rebase", false, i18n.N("Replay local commits on top of the upstream"))
	cmd.Flags().BoolVar(&pullMerge, "merge", false, i18n.N("Merge the upstream, allowing a merge commit"))
	cmd.Flags().BoolVarP(&pullDryRun, "dry-run", "n", false, i18n.N("Show what would be pulled without integrating"))
	cmd.Flags().Bool("autostash", false, i18n.N("Set uncommitted changes aside during the pull and put them back afterwards"))
	cmd.MarkFlagsMutuallyExclusive("rebase", "merge")
	return cmd
}

// pullModeFromFlags maps the flag pair to an integration mode. The flags are
// mutually exclusive at the cobra level, so at most one is set here.
func pullModeFromFlags(rebase, merge bool) overlay.PullMode {
	switch {
	case rebase:
		return overlay.PullRebase
	case merge:
		return overlay.PullMerge
	default:
		return overlay.PullFFOnly
	}
}

func runPull(cmd *cobra.Command, args []string) error {
	log := logging.FromContext(commandContext(cmd))
	ctx := commandContext(cmd)

	appCtx, err := loadAppContext(cmd)
	if err != nil {
		log.Error("loading config: failed", "err", err)
		return exitWith(1)
	}

	mode := pullModeFromFlags(pullRebase, pullMerge)

	autostash, err := cmd.Flags().GetBool("autostash")
	if err != nil {
		return fmt.Errorf("reading --autostash: %w", err)
	}
	var opts []overlay.PullOption
	if autostash {
		opts = append(opts, overlay.WithAutostash())
	}

	result, err := overlay.Pull(ctx, appCtx.Config, mode, pullDryRun, opts...)
	if err != nil {
		log.Error("pulling: failed", "err", err)
		return exitWith(1)
	}

	if !result.Success {
		log.Error("Pull failed", "message", result.Message)
		if len(result.Conflicts) > 0 {
			log.Error("Conflicting files:")
			for _, conflict := range result.Conflicts {
				log.Error("conflicting file", "file", conflict)
			}
			if mode == overlay.PullRebase {
				uiInfo(i18n.T("Resolve conflicts manually, then run 'git add' and 'git rebase --continue'"))
				uiInfo(i18n.T("Or abort the rebase with 'git rebase --abort'"))
			} else {
				uiInfo(i18n.T("Resolve conflicts manually, then run 'git add' and 'git commit'"))
				uiInfo(i18n.T("Or abort the merge with 'git merge --abort'"))
			}
		}
		return exitWith(1)
	}

	uiInfo(result.Message)
	if result.StashKept {
		// Exit 1: the commits are in, but the worktree no longer holds the
		// changes the user had, and a script must not go on as if it did.
		log.Error("local changes kept in the stash", "reason", "they conflict with the pulled commits")
		uiInfo(i18n.T("Your uncommitted changes conflict with the pulled commits and are safe in 'git stash list'."))
		uiInfo(i18n.T("Resolve the conflicts shown by 'git status', then run 'git stash drop'."))
		return exitWith(1)
	}
	return nil
}
