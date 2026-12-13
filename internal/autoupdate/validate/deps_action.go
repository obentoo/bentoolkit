package validate

import "strings"

// blockerNote marks an unsatisfied entry that names a package in the
// candidate's way rather than one to install.
const blockerNote = " (blocks the candidate)"

// siblingNote marks an unsatisfied entry that is another candidate of the same
// run: it resolved from the siblings repository, so it is not published yet.
const siblingNote = " (a candidate of this run)"

// SiblingOfRun returns the category/package-version of an unsatisfied
// entry that is another candidate of the same run, and false for any other
// entry.
func SiblingOfRun(entry string) (cpv string, ok bool) {
	return strings.CutSuffix(entry, siblingNote)
}

// BlockerOfCandidate returns the package an unsatisfied entry names as
// standing in the candidate's way (see blockersFrom), and false for an entry
// of any other kind.
func BlockerOfCandidate(entry string) (pkg string, ok bool) {
	return strings.CutSuffix(entry, blockerNote)
}

// cooldownNote marks an unsatisfied entry that is an overlay version the
// cooldown masks ON THIS HOST: the resolve was refused over it.
const cooldownNote = " (held by the cooldown)"

// cooldownUnmaskedNote marks an unsatisfied entry the cooldown holds back from
// users but this host resolved anyway, because it links cooldown.unmask. The
// cooldown is not what stands in the way here; the version is only not
// installed (mesa_clc on 2026-12-04).
const cooldownUnmaskedNote = " (unmasked on this host)"

// annotateUnsatisfied marks each entry of a SUCCESSFUL resolve that is a
// sibling candidate or a cooldown-held version, so DependencyAction can name
// the right next step. A sibling wins over the cooldown: a candidate is never
// in the block yet. A held version listed here was resolved, so it gets
// cooldownUnmaskedNote, never cooldownNote.
func annotateUnsatisfied(entries []string, scope ResolveScope) []string {
	for i, entry := range entries {
		cpv, _, _ := strings.Cut(entry, "::")
		switch {
		case scope.Siblings.Holds(cpv):
			entries[i] = cpv + siblingNote
		case scope.CooldownHeld[cpv]:
			entries[i] = cpv + cooldownUnmaskedNote
		}
	}
	return entries
}

// cooldownMaskedFrom reads the masked-package list a refused resolve prints —
//
//   - dev-util/vulkan-utility-libraries-1.4.369_p20261123::bentoo (masked by: package.mask)
//
// — and returns, marked with cooldownNote, every listed version the cooldown
// holds. A version masked for any other reason is not returned: the cooldown
// releasing would not make it installable.
func cooldownMaskedFrom(out string, held map[string]bool) []string {
	if len(held) == 0 {
		return nil
	}
	var found []string
	seen := map[string]bool{}
	for line := range strings.Lines(out) {
		rest, listed := strings.CutPrefix(strings.TrimSpace(line), "- ")
		if !listed || !strings.Contains(rest, "(masked by:") || !strings.Contains(rest, "package.mask") {
			continue
		}
		fields := strings.Fields(rest)
		if len(fields) == 0 {
			continue
		}
		cpv, _, _ := strings.Cut(fields[0], "::")
		if held[cpv] && !seen[cpv] {
			seen[cpv] = true
			found = append(found, cpv+cooldownNote)
		}
	}
	return found
}

// DependencyAction is the operator's next step for an unsatisfied list:
// install what is missing, remove what blocks. Saying "install" for a blocker
// would send the operator the wrong way.
//
// A sibling candidate and a cooldown-held version are named as what they are:
// "install X" for a version no host can install yet would send the operator
// looking for a package that is not published, or is masked on purpose.
//
// `bentoo overlay cooldown confirm` is never offered: it releases the version
// to every user, which a local validation is no reason to do.
func DependencyAction(missing []string) string {
	var install, remove, siblings, held, unmasked, pinned []string
	for _, entry := range missing {
		if step, ok := pinnedAction(entry); ok {
			pinned = append(pinned, step)
			continue
		}
		if atom, ok := strings.CutSuffix(entry, blockerNote); ok {
			remove = append(remove, atom)
			continue
		}
		if atom, ok := strings.CutSuffix(entry, siblingNote); ok {
			siblings = append(siblings, atom)
			continue
		}
		if atom, ok := strings.CutSuffix(entry, cooldownNote); ok {
			held = append(held, atom)
			continue
		}
		if atom, ok := strings.CutSuffix(entry, cooldownUnmaskedNote); ok {
			unmasked = append(unmasked, atom)
			continue
		}
		install = append(install, entry)
	}
	var steps []string
	if len(install) > 0 {
		steps = append(steps, "install "+strings.Join(install, ", "))
	}
	if len(siblings) > 0 {
		steps = append(steps, "publish and install "+strings.Join(siblings, ", ")+
			" (a candidate of this same run, so not published yet) first")
	}
	if len(unmasked) > 0 {
		steps = append(steps, "install "+strings.Join(unmasked, ", ")+
			" (still under the cooldown for users; this host unmasks it)")
	}
	if len(held) > 0 {
		steps = append(steps, "install "+strings.Join(held, ", ")+
			" (an overlay version the cooldown masks on this host: link the overlay's"+
			" .autoupdate/cooldown.unmask into /etc/portage/package.unmask, see docs/autoupdate.md,"+
			" or validate the bump in a lab VM)")
	}
	if len(remove) > 0 {
		steps = append(steps, "remove "+strings.Join(remove, ", ")+", which blocks it,")
	}
	steps = append(steps, pinned...)
	return strings.Join(steps, " and ")
}
