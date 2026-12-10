package main

import "github.com/obentoo/bentoolkit/internal/common/i18n"

// The notes below say what a write did about git, in one wording for every
// command. No bentoo command commits or pushes except `bentoo overlay commit`
// and `bentoo overlay push`: autoupdate (--apply, --clean, --revive, --lint
// --fix, the version pins), prune and cooldown only change the working tree.
// A message that says otherwise sends the maintainer away from an uncommitted
// tree, so each of these names what was not done and the commands that do it.

// noteNotPublished ends a command that wrote to the overlay. It asks for
// explicit paths: a bare `overlay add` stages whatever else the checkout holds.
func noteNotPublished() string {
	return i18n.T("Written to the working tree only: nothing was committed or pushed. Review with 'bentoo overlay diff', stage the paths you want with 'bentoo overlay add <path>', then run 'bentoo overlay commit' and 'bentoo overlay push'.")
}

// noteApplyNotPublished ends an apply, whose paths `overlay add --autoupdate`
// stages without taking what another session left in the checkout.
func noteApplyNotPublished() string {
	return i18n.T("Written to the working tree only: nothing was committed or pushed. Stage what the apply wrote with 'bentoo overlay add --autoupdate', then run 'bentoo overlay commit' and 'bentoo overlay push'.")
}

// noteDeletionNotPublished precedes the confirmation of a deletion.
func noteDeletionNotPublished() string {
	return i18n.T("These files are deleted from the overlay's working tree. This command commits and pushes nothing: the deletion is published by 'bentoo overlay commit' and 'bentoo overlay push'.")
}

// noteRegistryNotPublished precedes the confirmation of a packages.toml write.
func noteRegistryNotPublished() string {
	return i18n.T("packages.toml is tracked in the overlay's git. This command commits and pushes nothing: the write is published by the next 'bentoo overlay commit' and 'bentoo overlay push'.")
}
