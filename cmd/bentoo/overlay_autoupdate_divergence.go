package main

import "github.com/obentoo/bentoolkit/internal/autoupdate"

// divergenceOf selects the divergences of one kind and hold state for one
// group of displayDivergences. Only UnclaimedEbuild ever carries Held, so the
// other kinds are selected with held false.
func divergenceOf(kind autoupdate.DivergenceKind, held bool) func(autoupdate.Divergence) bool {
	return func(d autoupdate.Divergence) bool { return d.Kind == kind && d.Held == held }
}
