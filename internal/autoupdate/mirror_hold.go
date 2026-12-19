package autoupdate

// A record's hold = true guards upstream version bumps: "present, but never
// auto-bump". A re-mirror of a python3_15 mirror that ::gentoo overtook by a
// REVISION only (sys-libs/glibc 2.44-r6 -> 2.44-r7, PATCH_VER 6 -> 7,
// 2026-12-15) bumps nothing upstream: it copies ::gentoo's own ebuild of the
// same version and adds python3_15 to it, and publishRemirror still refuses it
// (HUMAN) when our copy diverges in anything but the declared python-compat
// lines. Holding it back only leaves python3_15 profiles on ::gentoo's newer
// revision, which lacks python3_15. So a hold does not block that re-mirror;
// a ::gentoo version overtake stays held, because it may carry exactly the
// change the hold exists for.

// HoldAllowsRemirror reports whether a held record may still re-mirror from
// oldVersion (ours) to newVersion (::gentoo's): both carry the same version
// and differ only in the -rN revision.
func HoldAllowsRemirror(oldVersion, newVersion string) bool {
	oldBase := revisionSuffixRe.ReplaceAllString(oldVersion, "")
	newBase := revisionSuffixRe.ReplaceAllString(newVersion, "")
	return oldBase != "" && oldBase == newBase && oldVersion != newVersion
}

// holdAllowsUpdate is HoldAllowsRemirror for a pending update: only a queued
// re-mirror qualifies.
func holdAllowsUpdate(update PendingUpdate) bool {
	return update.Remirror && HoldAllowsRemirror(update.CurrentVersion, update.NewVersion)
}

// HoldAllowsUpdate is holdAllowsUpdate, exported for `--apply all`, which
// leaves held records out of the batch before the applier sees them.
func HoldAllowsUpdate(update PendingUpdate) bool { return holdAllowsUpdate(update) }
