package autoupdate

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/common/fileutil"
	"github.com/obentoo/bentoolkit/internal/gentoo/keywords"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// revisionSuffixRe is a Gentoo -rN revision at the end of a version. A bump
// is "past ::gentoo" by upstream version, so revisions on either side never
// make two versions differ or agree.
var revisionSuffixRe = regexp.MustCompile(`-r[0-9]+$`)

// pastGentoo reports whether a bump from oldPV to newPV leaves ::gentoo
// behind: ::gentoo carries category/pn at oldPV and not at newPV, both read
// without their -rN. Only then was the overlay copy a mirror that the bump
// turns into a version ::gentoo never keyworded.
//
// known is false when there is no ::gentoo tree to ask — an empty path, or one
// that does not exist. The caller must not read that as "::gentoo lacks the
// package": the command always passes a default path, so a missing tree is
// the production case, and guessing there would rewrite KEYWORDS on every
// bump of an unsynced host.
func pastGentoo(gentooPath, category, pn, oldPV, newPV string) (past, known bool) {
	carried, newBase, known := gentooCarried(gentooPath, category, pn, newPV)
	if carried == nil {
		return false, known
	}
	oldBase := revisionSuffixRe.ReplaceAllString(oldPV, "")
	return carried[oldBase] && !carried[newBase], true
}

// aheadOfGentoo reports whether newPV is a version ::gentoo does not carry, of
// a package ::gentoo does carry. A package ::gentoo lacks is overlay-only and
// keeps its own KEYWORDS; known has pastGentoo's meaning.
func aheadOfGentoo(gentooPath, category, pn, newPV string) (ahead, known bool) {
	carried, newBase, known := gentooCarried(gentooPath, category, pn, newPV)
	if len(carried) == 0 {
		return false, known
	}
	return !carried[newBase], true
}

// gentooCarried reads the base versions ::gentoo carries of category/pn, and
// newPV without its -rN. carried is nil when there is nothing to compare: no
// tree (known false), a live newPV, or a package ::gentoo does not have.
func gentooCarried(gentooPath, category, pn, newPV string) (carried map[string]bool, newBase string, known bool) {
	if gentooPath == "" {
		return nil, "", false
	}
	if info, err := os.Stat(gentooPath); err != nil || !info.IsDir() {
		return nil, "", false
	}
	newBase = revisionSuffixRe.ReplaceAllString(newPV, "")
	if strings.HasSuffix(newBase, "9999") {
		return nil, newBase, true
	}
	entries, err := os.ReadDir(filepath.Join(gentooPath, category, pn))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, newBase, true
	}
	if err != nil {
		return nil, newBase, false
	}
	carried = make(map[string]bool, len(entries))
	for _, e := range entries {
		version, ok := strings.CutPrefix(e.Name(), pn+"-")
		if !ok || e.IsDir() {
			continue
		}
		version, ok = strings.CutSuffix(version, ".ebuild")
		if !ok || version == "" || version[0] < '0' || version[0] > '9' {
			continue
		}
		carried[revisionSuffixRe.ReplaceAllString(version, "")] = true
	}
	return carried, newBase, true
}

// overlayBaselineKeywords is what a bump past ::gentoo is keyworded with: the
// overlay's platform baseline (bentoo CLAUDE.md), since no ::gentoo arch team
// ever reviewed the new version.
const overlayBaselineKeywords = "~amd64"

// keywordsDivergenceTag is written beside the copy's other divergence tags
// when its KEYWORDS is rewritten, so the next reader of the ebuild sees why it
// no longer matches ::gentoo's keywords.
const keywordsDivergenceTag = "# BENTOO-DIVERGENCE: KEYWORDS - ~amd64 only: a bump past ::gentoo is no longer a mirror, so it follows the overlay baseline (amd64, x86-64-v3)."

// convertMirrorKeywords rewrites a single-line KEYWORDS to the overlay
// baseline and adds the KEYWORDS divergence tag, unless one is already there.
// changed is false, and body is returned as it was, when there is nothing to
// rewrite: no KEYWORDS, one already at the baseline, or one that is not a
// single-line literal — tagging that last case "~amd64 only" would be false.
func convertMirrorKeywords(body []byte) ([]byte, bool) {
	rewritten, changed := keywords.Rewrite(body, overlayBaselineKeywords)
	if !changed {
		return body, false
	}
	return insertKeywordsTag(rewritten), true
}

// insertKeywordsTag puts keywordsDivergenceTag directly above the first
// existing divergence tag, else above PYTHON_COMPAT= or the first inherit,
// else above the KEYWORDS assignment. A body that already carries a KEYWORDS
// tag, in any wording, is returned unchanged.
func insertKeywordsTag(body []byte) []byte {
	lines := strings.SplitAfter(string(body), "\n")
	anchor := -1
	for _, want := range []func(string) bool{
		func(l string) bool { return strings.HasPrefix(l, "# BENTOO-DIVERGENCE:") },
		func(l string) bool { return strings.HasPrefix(l, "PYTHON_COMPAT=") || strings.HasPrefix(l, "inherit ") },
		func(l string) bool { return strings.HasPrefix(strings.TrimLeft(l, " \t"), "KEYWORDS=") },
	} {
		for i, l := range lines {
			if strings.HasPrefix(l, "# BENTOO-DIVERGENCE: KEYWORDS ") {
				return body
			}
			if anchor < 0 && want(l) {
				anchor = i
			}
		}
		if anchor >= 0 {
			break
		}
	}
	if anchor < 0 {
		return body
	}
	out := make([]string, 0, len(lines)+1)
	out = append(out, lines[:anchor]...)
	out = append(out, keywordsDivergenceTag+"\n")
	out = append(out, lines[anchor:]...)
	return []byte(strings.Join(out, ""))
}

// convertMirrorBump applies convertMirrorKeywords to the candidate at
// ebuildPath when its new version is one ::gentoo does not carry, of a package
// ::gentoo does carry. The old version does not have to be a ::gentoo one:
// a copy already ahead kept ::gentoo's keywords bump after bump, which left
// 204 such versions in the overlay by 2026-12-21. The mirror header is only
// rewritten when the bump leaves a ::gentoo version behind, because its new
// wording names that version. An unknown ::gentoo (no tree) converts nothing;
// the apply summary says so once.
func (a *Applier) convertMirrorBump(ebuildPath, pkg string, update *PendingUpdate) error {
	category, pn, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return nil
	}
	if ahead, known := aheadOfGentoo(a.gentooPath, category, pn, update.NewVersion); !ahead || !known {
		return nil
	}
	body, err := os.ReadFile(ebuildPath) //nolint:gosec // G304: ebuildPath is the candidate applySubstitutions was handed, inside the overlay or its staged tree
	if err != nil {
		return fmt.Errorf("reading %s to convert its mirror KEYWORDS: %w", ebuildPath, err)
	}
	converted, changed := convertMirrorKeywords(body)
	if past, _ := pastGentoo(a.gentooPath, category, pn, update.CurrentVersion, update.NewVersion); past {
		if header, ok := rewriteMirrorHeader(converted, update.CurrentVersion, update.NewVersion); ok {
			converted, changed = header, true
		}
	}
	if !changed {
		return nil
	}
	if err := fileutil.WriteFileAtomic(ebuildPath, converted, 0o644); err != nil {
		return fmt.Errorf("writing the converted KEYWORDS of %s: %w", ebuildPath, err)
	}
	return nil
}

// mirrorHeaderTemplate is the header comment of a pure python3_15 mirror,
// exactly as the overlay writes it (117 ebuilds on 2026-12-15). Only this
// exact text is rewritten: any other wording was written by hand and may say
// something a mechanical rewrite would lose, so it keeps the warning.
var mirrorHeaderTemplate = []string{
	"# Mirrored from ::gentoo only to add python3_15: no code change is needed",
	"# for it. Drop this copy once ::gentoo lists python3_15.",
}

// mirrorPatchedTemplate is the registry `patched` text of the same mirrors.
const mirrorPatchedTemplate = "Mirrored from ::gentoo at the same version only to widen PYTHON_COMPAT to python3_15 " +
	"(BENTOO-DIVERGENCE tags in the ebuild); no code change. " +
	"Set enabled = false and remove the copy once ::gentoo lists python3_15."

// headerWidth is the column the rewritten header wraps at.
const headerWidth = 80

// rewriteMirrorHeader replaces mirrorHeaderTemplate, when body carries it
// exactly on two consecutive lines, with the "Based on ::gentoo's" form the
// overlay uses for a copy bumped ahead of ::gentoo. ok is false, and body is
// returned unchanged, when the template is not there.
func rewriteMirrorHeader(body []byte, oldVersion, newVersion string) ([]byte, bool) {
	lines := strings.SplitAfter(string(body), "\n")
	for i := 0; i+1 < len(lines); i++ {
		if strings.TrimRight(lines[i], "\n") != mirrorHeaderTemplate[0] || strings.TrimRight(lines[i+1], "\n") != mirrorHeaderTemplate[1] {
			continue
		}
		sentence := fmt.Sprintf("Based on ::gentoo's %s ebuild, bumped ahead of ::gentoo to %s with python3_15 added to PYTHON_COMPAT.",
			oldVersion, newVersion)
		out := make([]string, 0, len(lines)+1)
		out = append(out, lines[:i]...)
		for _, l := range wrapComment(sentence, headerWidth) {
			out = append(out, l+"\n")
		}
		out = append(out, lines[i+2:]...)
		return []byte(strings.Join(out, "")), true
	}
	return body, false
}

// wrapComment word-wraps text into "# "-prefixed lines of at most width
// columns (a single word longer than that gets a line of its own).
func wrapComment(text string, width int) []string {
	var lines []string
	line := "#"
	for _, word := range strings.Fields(text) {
		if len(line) > 1 && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = "#"
		}
		line += " " + word
	}
	return append(lines, line)
}

// mirrorPatchedRewrite is the `patched` text that replaces
// mirrorPatchedTemplate on a bump past ::gentoo, in the form the overlay's
// hand-converted records use. keywordsTagged adds the KEYWORDS clause when
// the published ebuild carries keywordsDivergenceTag.
func mirrorPatchedRewrite(oldVersion, newVersion string, keywordsTagged bool) string {
	keywordsClause := ""
	if keywordsTagged {
		keywordsClause = " and KEYWORDS reduced to " + overlayBaselineKeywords
	}
	return fmt.Sprintf("Based on ::gentoo's %s ebuild, bumped ahead of ::gentoo to %s with python3_15 added to PYTHON_COMPAT%s "+
		"(BENTOO-DIVERGENCE tags in the ebuild). "+
		"Set enabled = false and remove the copy once ::gentoo ships the current version with python3_15.",
		oldVersion, newVersion, keywordsClause)
}

// MirrorConversion describes a published bump that left ::gentoo behind.
type MirrorConversion struct {
	// HeaderDescribesMirror is true when the published ebuild still carries
	// the "# Mirrored from ::gentoo" header, and PatchedDescribesMirror when
	// the registry's `patched` text still says so: the prose to rewrite. Both
	// false means there is no such prose, so nothing to warn about.
	HeaderDescribesMirror  bool
	PatchedDescribesMirror bool
	// KeywordsNotRewritten is true when the ebuild's KEYWORDS is not a
	// single-line literal, so it was left as it was and still needs the
	// overlay baseline by hand.
	KeywordsNotRewritten bool
}

// noteMirrorConversion records on result whether the published bump left
// ::gentoo behind. It reads the PUBLISHED ebuild rather than trusting the
// staging run: `--apply` usually promotes a tree an earlier `--check` staged,
// so the conversion happened in another process and only the file remains.
func (a *Applier) noteMirrorConversion(pkg string, result *ApplyResult) {
	category, pn, ok := ebuilds.SplitPkgAtom(pkg)
	if !ok {
		return
	}
	past, known := pastGentoo(a.gentooPath, category, pn, result.OldVersion, result.NewVersion)
	if !known {
		result.GentooTreeUnknown = true
		return
	}
	if !past {
		return
	}
	conv := &MirrorConversion{}
	path := a.EbuildPath(pkg, result.NewVersion)
	body, err := os.ReadFile(path) //nolint:gosec // G304: path is EbuildPath of the package just published in this applier's overlay
	if err != nil {
		// The bump is published either way; only the "KEYWORDS not rewritten"
		// note is lost, so this degrades the summary rather than the apply.
		a.logger().Debug("mirror conversion: published ebuild unreadable", "package", pkg, "path", path, "err", err)
	} else {
		if _, singleLine, present := keywords.Read(body); present && !singleLine {
			conv.KeywordsNotRewritten = true
		}
		conv.HeaderDescribesMirror = commentMentions(body, mirror.MirroredMarker)
	}
	patched := a.configs[pkg].Patched
	if strings.TrimSpace(patched) == mirrorPatchedTemplate {
		// The record's text is the mechanical template, so it is rewritten
		// like the header was; any other wording is left for the maintainer.
		rewritten := mirrorPatchedRewrite(result.OldVersion, result.NewVersion, strings.Contains(string(body), keywordsDivergenceTag))
		if err := registry.ReplacePatchedText(a.overlayPath, pkg, mirrorPatchedTemplate, rewritten); err != nil {
			a.logger().Warn("mirror conversion: could not rewrite the record's patched text",
				"package", pkg, "err", err)
		} else {
			patched = rewritten
		}
	}
	conv.PatchedDescribesMirror = strings.Contains(patched, mirror.MirroredMarker)
	result.MirrorConversion = conv
}

// commentMentions reports whether a comment line of body contains phrase.
func commentMentions(body []byte, phrase string) bool {
	for line := range strings.Lines(string(body)) {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "#") && strings.Contains(t, phrase) {
			return true
		}
	}
	return false
}
