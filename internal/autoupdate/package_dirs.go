package autoupdate

import "sync"

// packageDirs holds one lock per package directory of the published overlay.
//
// Two records can follow one package (net-libs/nodejs:24 and :26), and a run
// applies them at the same time. Each merges its archives into the Manifest they
// share, sweeps old versions out of it, and puts the previous bytes back when a
// later step fails; without the lock, whichever wrote last dropped the other's
// line and both reported success.
type packageDirs struct{ locks sync.Map }

// lock takes the directory of the package that the registry key pkg names and
// returns what gives it back.
func (d *packageDirs) lock(pkg string) (unlock func()) {
	held, _ := d.locks.LoadOrStore(PackageAtom(pkg), &sync.Mutex{})
	mu := held.(*sync.Mutex) //nolint:forcetypeassert // only this function stores into locks
	mu.Lock()
	return mu.Unlock
}
