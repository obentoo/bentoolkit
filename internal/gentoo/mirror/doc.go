// Package mirror reads the overlay's ::gentoo mirrors: ebuilds that exist only
// to add python3_15 to ::gentoo's PYTHON_COMPAT, at ::gentoo's version or
// "based on ::gentoo's X, bumped ahead".
//
// A mirror breaks users the moment ::gentoo publishes a higher version or
// revision in the same SLOT without python3_15: Portage picks ::gentoo's.
// Assess finds those (overtaken) and the ones ::gentoo made unnecessary
// (redundant); Remirror rebuilds a mirror from ::gentoo's newer ebuild, or
// refuses when our copy diverges in more than PYTHON_COMPAT, KEYWORDS and
// comments; Guard reads the stopgap mask block in profiles/package.mask.
//
// It also holds the ebuild metadata reading both callers need (SLOT, KEYWORDS
// and package.mask, md5-cache first). internal/overlay and internal/autoupdate
// import it and never each other.
package mirror
