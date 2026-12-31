package mirror

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// The lines that delimit the stopgap block in the overlay's
// profiles/package.mask. Inside it, each `>cat/pkg-PVR:SLOT::gentoo` masks the
// ::gentoo versions above our mirror until the mirror is rebuilt.
const (
	GuardBegin = "# BEGIN bentoo-mirror-guard"
	GuardEnd   = "# END bentoo-mirror-guard"
)

// guardAtomRe is one guard line: >category/package-PVR:SLOT::gentoo.
var guardAtomRe = regexp.MustCompile(`^>([A-Za-z0-9+_.-]+/[A-Za-z0-9+_-]+)-([0-9][^:\s]*):([^:\s/]+)(::[A-Za-z0-9_-]+)?$`)

// GuardIssue is one stale or malformed line of the guard block.
type GuardIssue struct {
	// Line is the 1-indexed line in profiles/package.mask, 0 for the block.
	Line int
	// Text is the line as written.
	Text string
	// Reason says why it is stale, in one English sentence.
	Reason string
	// Package and Slot are the atom the line masks, "" when the line is not
	// of the guard's form.
	Package, Slot string
	// BelowMirror is set when the only fault is a bound below our mirror in
	// that SLOT: the next publish of that SLOT moves it (MoveGuardBounds).
	BelowMirror bool
}

// String renders the issue the way a linter prints one.
func (g GuardIssue) String() string {
	if g.Line == 0 {
		return "profiles/package.mask: mirror-guard: " + g.Reason
	}
	return fmt.Sprintf("profiles/package.mask:%d: mirror-guard: %s: %s", g.Line, g.Text, g.Reason)
}

// StaleGuard reads the guard block of overlay's profiles/package.mask and
// reports every entry that no longer guards a mirror: a package (or SLOT) the
// overlay no longer carries, so the mask hides ::gentoo's versions with nothing
// of ours to stand in; one whose best ebuild no longer lists python3_15; a
// bound below our mirror's version, so the guard was not moved with the
// mirror; and lines that are not of the guard's form. An overlay without the
// block has no issues.
func StaleGuard(overlay string) ([]GuardIssue, error) {
	path := filepath.Join(overlay, "profiles", "package.mask")
	raw, err := os.ReadFile(path) //nolint:gosec // G304: a fixed name under the configured overlay
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	var issues []GuardIssue
	inside, closed := false, false
	beginLine := 0
	for i, line := range strings.Split(string(raw), "\n") {
		t := strings.TrimSpace(line)
		switch {
		case !inside && t == GuardBegin:
			inside, beginLine = true, i+1
			continue
		case inside && t == GuardEnd:
			inside, closed = false, true
			continue
		case !inside, t == "", strings.HasPrefix(t, "#"):
			continue
		}
		if reason, below := staleEntry(overlay, t); reason != "" {
			issue := GuardIssue{Line: i + 1, Text: t, Reason: reason, BelowMirror: below}
			if m := guardAtomRe.FindStringSubmatch(t); m != nil {
				issue.Package, issue.Slot = m[1], m[3]
			}
			issues = append(issues, issue)
		}
	}
	if inside && !closed {
		issues = append(issues, GuardIssue{Line: beginLine, Text: GuardBegin, Reason: "the block has no " + GuardEnd + " line"})
	}
	return issues, nil
}

// guardMasks reports whether the guard block of overlay's
// profiles/package.mask masks ::gentoo's pvr of pkg in slot. An overlay without
// the block masks nothing.
func guardMasks(overlay, pkg, slot, pvr string) (bool, error) {
	path := filepath.Join(overlay, "profiles", "package.mask")
	raw, err := os.ReadFile(path) //nolint:gosec // G304: a fixed name under the configured overlay
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, fmt.Errorf("reading %s: %w", path, err)
	}
	inside := false
	for line := range strings.Lines(string(raw)) {
		switch t := strings.TrimSpace(line); {
		case t == GuardBegin:
			inside = true
		case t == GuardEnd:
			return false, nil
		case inside:
			m := guardAtomRe.FindStringSubmatch(t)
			if m != nil && m[1] == pkg && m[3] == slot && m[4] == "::gentoo" &&
				ebuild.IsValidVersion(m[2]) && ebuild.CompareVersions(pvr, m[2]) > 0 {
				return true, nil
			}
		}
	}
	return false, nil
}

// staleEntry is why one guard line is stale, "" when it still guards a mirror,
// and whether that reason is only a bound below our mirror.
func staleEntry(overlay, line string) (string, bool) {
	m := guardAtomRe.FindStringSubmatch(line)
	if m == nil || !ebuild.IsValidVersion(m[2]) {
		return "not of the form >category/package-PVR:SLOT::gentoo", false
	}
	pkg, bound, slot, repo := m[1], m[2], m[3], m[4]
	if repo != "::gentoo" {
		return "not qualified ::gentoo, so it masks the overlay's own ebuilds instead of ::gentoo's", false
	}
	category, pn, _ := strings.Cut(pkg, "/")
	vs, err := readVersions(overlay, category, pn)
	if err != nil {
		return fmt.Sprintf("the overlay's %s could not be read: %v", pkg, err), false
	}
	var inSlot []version
	for _, v := range vs {
		if v.slotOK && v.slot == slot {
			inSlot = append(inSlot, v)
		}
	}
	if len(inSlot) == 0 {
		return fmt.Sprintf("the overlay no longer carries %s:%s, so the mask hides every ::gentoo version above %s with nothing of ours in its place", pkg, slot, bound), false
	}
	top := best(inSlot)
	if !ListsTarget(top.body, Target) {
		return fmt.Sprintf("the overlay's %s-%s no longer lists %s, so the mask hides ::gentoo's versions above %s for nothing", pkg, top.pvr, Target, bound), false
	}
	if ebuild.CompareVersions(bound, top.pvr) < 0 {
		return fmt.Sprintf("the bound %s is below our mirror %s-%s: move it to our version or drop the line", bound, pkg, top.pvr), true
	}
	return "", false
}

// StaleGuardFor is StaleGuard narrowed to the lines that mask pkg's SLOT
// slot: what a re-mirror of that slot leaves to move.
func StaleGuardFor(overlay, pkg, slot string) ([]GuardIssue, error) {
	all, err := StaleGuard(overlay)
	if err != nil {
		return nil, err
	}
	var out []GuardIssue
	for _, g := range all {
		if g.Package == pkg && g.Slot == slot {
			out = append(out, g)
		}
	}
	return out, nil
}
