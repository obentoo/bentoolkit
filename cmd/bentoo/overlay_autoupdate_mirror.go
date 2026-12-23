package main

import (
	"fmt"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/output"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// displayMirrorConversion warns about the half of a mirror conversion the
// applier cannot do: the header comment and the registry `patched` text are
// prose that still describes a same-version mirror. It prints nothing for a
// bump that did not leave ::gentoo behind, and names only the prose that
// exists: a bump of a package that never was a mirror (no header, no
// `patched` text) gets no such line. It also names the mirror guard lines the
// apply moved with the new version, and the package's guard lines still stale.
func displayMirrorConversion(result *autoupdate.ApplyResult) {
	for _, m := range result.MirrorGuardMoved {
		output.Info.Printf("    "+i18n.T("Mirror:  guard line moved to our version — %s")+"\n", m.String())
	}
	for _, g := range result.MirrorGuard {
		output.Warning.Printf("    "+i18n.T("Mirror:  guard line still stale, fix it by hand — %s")+"\n", g.String())
	}
	conv := result.MirrorConversion
	if conv == nil {
		return
	}
	switch {
	case conv.HeaderDescribesMirror && conv.PatchedDescribesMirror:
		output.Warning.Println("    " + i18n.T("Mirror:  this bump is past ::gentoo; its header comment and registry `patched` text still describe a same-version mirror — rewrite them"))
	case conv.HeaderDescribesMirror:
		output.Warning.Println("    " + i18n.T("Mirror:  this bump is past ::gentoo; its header comment still describes a same-version mirror — rewrite it"))
	case conv.PatchedDescribesMirror:
		output.Warning.Println("    " + i18n.T("Mirror:  this bump is past ::gentoo; its registry `patched` text still describes a same-version mirror — rewrite it"))
	}
	if conv.KeywordsNotRewritten {
		output.Warning.Println("    " + i18n.T("Mirror:  KEYWORDS not rewritten (not a single-line value) — set it to ~amd64 by hand"))
	}
}

// noteUnknownGentooTree says once per run that no local ::gentoo tree could
// be read, so no bump was checked for leaving ::gentoo behind and no mirror
// was converted. Without the line, an unsynced host would look like a run
// that found nothing to convert.
func (ar *autoupdateRun) noteUnknownGentooTree(result *autoupdate.ApplyResult) {
	if !result.GentooTreeUnknown || ar.gentooNoticeShown {
		return
	}
	ar.gentooNoticeShown = true
	output.Info.Println(i18n.T("Note: no local ::gentoo tree could be read (set BENTOO_GENTOO_REPO), so no bump was checked for leaving ::gentoo behind"))
}

// reportMirrors prints, after a check's report, the python3_15 mirrors
// ::gentoo overtook (Portage installs ::gentoo's version without python3_15)
// or made redundant, the ones whose python3_15 ::gentoo now lists but that
// are kept for a divergence of their own, the ones whose difference cannot be
// attributed because ::gentoo dropped the version they mirror, the ones whose
// ebuild ::gentoo edited in place, and the stale lines of the mirror guard
// block. only narrows it to one registry key's package, "" reports the whole
// overlay. Every finding is also a structured log record. It is best-effort: a
// sweep that fails is logged and the check's exit code is not touched.
func (ar *autoupdateRun) reportMirrors(overlayPath string, checked []autoupdate.CheckResult, only string) {
	sweep, err := autoupdate.SweepMirrors(overlayPath, gentooRepoPath(), loadPackagesConfigForApply(ar.log(), overlayPath))
	if err != nil {
		ar.log().Warn("mirror: the overlay's mirrors could not be measured against ::gentoo", "err", err)
		return
	}
	queued := map[string]bool{}
	for _, c := range checked {
		if c.Remirror {
			queued[c.Package] = true
		}
	}
	atom, _ := ebuilds.SplitPkgSlot(only)
	keep := func(f autoupdate.MirrorFinding) bool { return only == "" || f.Package == atom }

	var overtaken, redundant, kept, unattributed, stale []autoupdate.MirrorFinding
	for _, f := range sweep.Overtaken {
		if keep(f) {
			overtaken = append(overtaken, f)
			ar.log().Warn("mirror: overtaken by ::gentoo", "package", f.Package, "slot", f.Slot, "ours", f.Ours,
				"gentoo", f.Gentoo, "record", f.Record, "queued", queued[f.Record], "refused", f.Refused)
		}
	}
	for _, f := range sweep.Redundant {
		if keep(f) {
			redundant = append(redundant, f)
			ar.log().Info("mirror: redundant, ::gentoo lists python3_15", "package", f.Package, "slot", f.Slot, "ours", f.Ours, "gentoo", f.Gentoo)
		}
	}
	for _, f := range sweep.Kept {
		// An acknowledged mirror already carries the header and tags the
		// notice asks for (mirror.Acknowledges), so it is logged, not printed:
		// dev-qt/qtwebengine:6 was told to update them on every run.
		if keep(f) && f.Acknowledged {
			ar.log().Info("mirror: ::gentoo lists python3_15, mirror kept for its divergence, header and tags already acknowledge it",
				"package", f.Package, "slot", f.Slot, "ours", f.Ours, "gentoo", f.Gentoo, "kept_for", f.Kept)
			continue
		}
		if keep(f) {
			kept = append(kept, f)
			ar.log().Info("mirror: ::gentoo lists python3_15, mirror kept for its divergence", "package", f.Package, "slot", f.Slot,
				"ours", f.Ours, "gentoo", f.Gentoo, "kept_for", f.Kept)
		}
	}
	for _, f := range sweep.Unattributed {
		if keep(f) {
			unattributed = append(unattributed, f)
			ar.log().Warn("mirror: ::gentoo lists python3_15 above a mirror whose version it no longer carries, difference not attributable",
				"package", f.Package, "slot", f.Slot, "ours", f.Ours, "gentoo", f.Gentoo,
				"differs", f.Unattributed, "python_only_tags", f.PythonOnlyTags, "retire_candidate", f.PythonOnlyTags)
		}
	}
	for _, f := range sweep.Stale {
		if keep(f) {
			stale = append(stale, f)
			ar.log().Warn("mirror: ::gentoo edited its ebuild of the version we mirror", "package", f.Package, "slot", f.Slot,
				"ours", f.Ours, "gentoo_ebuild", f.GentooEbuild, "differs", f.Stale, "python_only_tags", f.PythonOnlyTags)
		}
	}
	var guard []string
	if only == "" {
		for _, g := range sweep.Guard {
			guard = append(guard, g.String())
			ar.log().Warn("mirror: stale guard entry", "line", g.Line, "entry", g.Text, "reason", g.Reason)
		}
	}
	if quiet || len(overtaken)+len(redundant)+len(kept)+len(unattributed)+len(stale)+len(guard) == 0 {
		return
	}
	printMirrorReport(overtaken, redundant, kept, guard, queued)
	printUnattributedMirrors(unattributed)
	printStaleMirrors(stale)
}

// printStaleMirrors lists the mirrors that read as up to date, version for
// version, while ::gentoo's ebuild has changed since we copied it.
func printStaleMirrors(stale []autoupdate.MirrorFinding) {
	if len(stale) == 0 {
		return
	}
	output.Warning.Printf(i18n.TCount("%d mirror(s) ::gentoo edited in place after we copied them, at the same version: re-derive each from ::gentoo's ebuild plus python3_15", len(stale))+"\n", len(stale))
	for _, f := range stale {
		note := ""
		if !f.PythonOnlyTags {
			note = " " + i18n.T("(no tag says what is ours)")
		}
		output.Warning.Printf("  %s:%s  %s — %s%s\n", f.Package, f.Slot, f.Ours, f.Stale, note)
	}
}

// printUnattributedMirrors lists the mirrors ::gentoo passed with python3_15
// after dropping the version they copy. What differs may be ::gentoo's own
// later edit, so each row offers the retirement and names what to compare; it
// never says the mirror is kept.
func printUnattributedMirrors(unattributed []autoupdate.MirrorFinding) {
	if len(unattributed) == 0 {
		return
	}
	output.Warning.Printf(i18n.TCount("%d mirror(s) ::gentoo passed with python3_15 after dropping the version they copy: what differs cannot be attributed to the overlay, so compare each with ::gentoo's ebuild and retire it unless something of ours remains", len(unattributed))+"\n", len(unattributed))
	for _, f := range unattributed {
		row := i18n.T("%s:%s  ours %s, ::gentoo %s — cannot tell whose change it is; differs by: %s")
		if f.PythonOnlyTags {
			row = i18n.T("%s:%s  ours %s, ::gentoo %s — retire candidate, its tags declare only python3_15; differs by: %s")
		}
		output.Warning.Printf("  "+row+"\n", f.Package, f.Slot, f.Ours, f.Gentoo, f.Unattributed)
	}
}

// printMirrorReport is reportMirrors' footer: one block per non-empty list.
func printMirrorReport(overtaken, redundant, kept []autoupdate.MirrorFinding, guard []string, queued map[string]bool) {
	fmt.Println()
	if len(overtaken) > 0 {
		output.Error.Printf(i18n.TCount("%d mirror(s) overtaken by ::gentoo: python3_15 profiles get ::gentoo's version, which lacks python3_15", len(overtaken))+"\n", len(overtaken))
		for _, f := range overtaken {
			output.Warning.Printf("  "+i18n.T("%s:%s  ours %s, ::gentoo %s — %s")+"\n", f.Package, f.Slot, f.Ours, f.Gentoo, mirrorDisposition(f, queued))
		}
	}
	if len(redundant) > 0 {
		output.Info.Printf(i18n.TCount("%d mirror(s) ::gentoo made redundant: it lists python3_15 at or above our version", len(redundant))+"\n", len(redundant))
		for _, f := range redundant {
			output.Info.Printf("  "+i18n.T("%s:%s  ours %s, ::gentoo %s — retire the mirror")+"\n", f.Package, f.Slot, f.Ours, f.Gentoo)
		}
	}
	if len(kept) > 0 {
		output.Info.Printf(i18n.TCount("%d mirror(s) kept although ::gentoo lists python3_15: they diverge from ::gentoo otherwise, so update their header and BENTOO-DIVERGENCE tags instead of retiring them", len(kept))+"\n", len(kept))
		for _, f := range kept {
			output.Info.Printf("  "+i18n.T("%s:%s  ours %s, ::gentoo %s — python3_15 now in ::gentoo; the mirror is kept for: %s")+"\n", f.Package, f.Slot, f.Ours, f.Gentoo, f.Kept)
		}
	}
	if len(guard) > 0 {
		output.Warning.Printf(i18n.TCount("%d stale line(s) in the mirror guard block of profiles/package.mask", len(guard))+"\n", len(guard))
		for _, line := range guard {
			output.Warning.Println("  " + line)
		}
	}
}

// mirrorDisposition says what the check did about an overtaken mirror.
func mirrorDisposition(f autoupdate.MirrorFinding, queued map[string]bool) string {
	switch {
	case queued[f.Record]:
		return i18n.T("re-mirror queued from ::gentoo's ebuild")
	case f.Refused == autoupdate.MirrorNoRecord:
		return i18n.T("no registry record, so nothing was queued: re-mirror it by hand")
	case f.Refused != "":
		return fmt.Sprintf(i18n.T("not queued: the record says %s"), f.Refused)
	}
	return i18n.T("not queued by this run: check the record, or upstream's own bump is above ::gentoo")
}

// lintMirrorGuard prints the stale lines of the mirror guard block for
// --lint and returns them. A package.mask it cannot read is an error, never
// an empty list: a lint that could not look must not say the block is clean.
func lintMirrorGuard(overlayPath string) ([]mirror.GuardIssue, error) {
	issues, err := mirror.StaleGuard(overlayPath)
	if err != nil {
		return nil, fmt.Errorf("reading the mirror guard block: %w", err)
	}
	for _, g := range issues {
		output.Error.Println("  " + g.String())
	}
	return issues, nil
}
