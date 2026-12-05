package validate

import (
	"fmt"
	"strings"
)

// noEbuildsPrefix opens the line emerge prints when no ebuild in any visible
// repository matches an atom. The USE-constrained variant ("there are no
// ebuilds built with USE flags to satisfy") does not share it on purpose: that
// one depends on this host's USE, so it stays undetermined.
const noEbuildsPrefix = `emerge: there are no ebuilds to satisfy "`

// requiredByPrefix opens each line of the parent chain emerge prints under it.
const requiredByPrefix = `(dependency required by "`

// UnsatisfiableDependencyError is a pretend resolve that failed because one of
// the candidate's OWN dependencies matches no ebuild in any repository this host
// sees, the run's siblings included. No host can install the candidate, so it
// is the candidate's defect. Like RequiredUseError it still wraps
// ErrDependenciesUndetermined, so a caller that does not look for it keeps the
// old answer.
type UnsatisfiableDependencyError struct {
	// Atom is the dependency as emerge quoted it, e.g. app-emulation/libvirt:0/12.10.0.
	Atom string
	// Package is the category/package Atom names.
	Package string
	// Sibling is a candidate of this run for Package, or "" when the run has none.
	Sibling string
	cause   error
}

func newUnsatisfiableDependencyError(atom string, siblings Siblings, cause error) *UnsatisfiableDependencyError {
	pkg := packageOfAtom(atom)
	return &UnsatisfiableDependencyError{Atom: atom, Package: pkg, Sibling: siblings.CandidateOf(pkg), cause: cause}
}

func (e *UnsatisfiableDependencyError) Error() string {
	return fmt.Sprintf("no ebuild satisfies the dependency %s: %s", e.Atom, e.Partner())
}

func (e *UnsatisfiableDependencyError) Unwrap() error { return e.cause }

// Partner says what the package the dependency names offers instead.
func (e *UnsatisfiableDependencyError) Partner() string {
	if e.Sibling != "" {
		return fmt.Sprintf("this run's candidate %s does not match it either", e.Sibling)
	}
	return fmt.Sprintf("%s has no such version yet, in the repositories this host has synced or among this run's candidates", e.Package)
}

// unsatisfiableDependency returns the atom of the first "no ebuilds to satisfy"
// whose parent, the next line, is the candidate itself. A failure deeper in the
// graph is another package's dependency and is not reported here.
func unsatisfiableDependency(out, candidate string) (string, bool) {
	lines := strings.Split(out, "\n")
	for i, line := range lines {
		rest, found := strings.CutPrefix(strings.TrimSpace(line), noEbuildsPrefix)
		if !found {
			continue
		}
		atom, _, closed := strings.Cut(rest, `"`)
		if !closed || atom == "" || i+1 >= len(lines) {
			continue
		}
		parent, found := strings.CutPrefix(strings.TrimSpace(lines[i+1]), requiredByPrefix)
		if !found {
			continue
		}
		parent, _, _ = strings.Cut(parent, `"`)
		parent, _, _ = strings.Cut(parent, "[")
		if namesPackageUnderTest(parent, candidate) {
			return atom, true
		}
	}
	return "", false
}

// packageOfAtom is the category/package a dependency atom names:
// >=cat/pkg-1.0:0/1[use] gives cat/pkg.
func packageOfAtom(atom string) string {
	versioned := strings.TrimLeft(atom, "<>=~!")
	name, _, _ := strings.Cut(versioned, "[")
	name, _, _ = strings.Cut(name, ":")
	name = strings.TrimSuffix(name, "*")
	if versioned != atom {
		return packageOfCPV(name)
	}
	return name
}

// CandidateOf returns the run candidate of category/package pkg, "" when the
// run holds none.
func (s Siblings) CandidateOf(pkg string) string {
	for _, cpv := range s.CPVs {
		if packageOfCPV(cpv) == pkg {
			return cpv
		}
	}
	return ""
}

// pinNoteOpen and pinNoteClose bracket the atom an installed package pins the
// candidate's package to, in an unsatisfied entry (see installedPinsFrom).
const (
	pinNoteOpen  = " (installed, pins "
	pinNoteClose = ")"
)

// slotConflictMarker is in emerge's slot-conflict banner.
const slotConflictMarker = "resulting in a slot conflict"

// installedPinsFrom reads a slot conflict over the candidate's own slot whose
// other instance is the INSTALLED version, kept in the graph by installed
// packages that pin it:
//
//	(app-emulation/libvirt-12.9.0-2:0/12.9.0::bentoo, installed) USE="…" pulled in by
//	  app-emulation/libvirt:0/12.9.0 required by (dev-python/libvirt-python-12.9.0-1:0/0::bentoo, installed) USE="…"
//
// It returns each pinning package once, marked with the atom it pins, e.g.
// "dev-python/libvirt-python-12.9.0 (installed, pins app-emulation/libvirt:0/12.9.0)".
// Any other conflict returns nothing and stays undetermined.
func installedPinsFrom(out, candidate string) []string {
	if !strings.Contains(out, slotConflictMarker) {
		return nil
	}
	var pins []string
	seen := map[string]bool{}
	installedOfCandidate := false
	for line := range strings.Lines(out) {
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "":
			installedOfCandidate = false
		case strings.HasPrefix(trimmed, "("):
			// An instance header: "(cpv:slot::repo, installed) USE=… pulled in by".
			inner, _, _ := strings.Cut(strings.TrimPrefix(trimmed, "("), ")")
			cpv, state, _ := strings.Cut(inner, ", ")
			installedOfCandidate = state == "installed" && namesPackageUnderTest(installedCPV(cpv), candidate)
		case installedOfCandidate:
			atom, parent, found := strings.Cut(trimmed, " required by (")
			if !found {
				continue
			}
			inner, _, _ := strings.Cut(parent, ")")
			cpv, state, _ := strings.Cut(inner, ", ")
			if state != "installed" || strings.TrimSpace(atom) == "" {
				continue
			}
			entry := installedCPV(cpv) + pinNoteOpen + strings.TrimSpace(atom) + pinNoteClose
			if !seen[entry] {
				seen[entry] = true
				pins = append(pins, entry)
			}
		}
	}
	return pins
}

// installedCPV is the cat/pkg-version of an instance as emerge names it in a
// conflict: the repository, the slot and the binary build id
// ("libvirt-12.9.0-2", build id 2) are cut off.
func installedCPV(instance string) string {
	cpv, _, _ := strings.Cut(instance, "::")
	cpv, _, _ = strings.Cut(cpv, ":")
	if i := strings.LastIndex(cpv, "-"); i > 0 && isDigits(cpv[i+1:]) {
		if rest := cpv[:i]; packageOfCPV(rest) != rest {
			return rest
		}
	}
	return cpv
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// pinnedAction is DependencyAction's step for one installedPinsFrom entry, or
// false when entry is not one.
func pinnedAction(entry string) (string, bool) {
	cpv, rest, found := strings.Cut(entry, pinNoteOpen)
	atom, closed := strings.CutSuffix(rest, pinNoteClose)
	if !found || !closed {
		return "", false
	}
	return fmt.Sprintf("bump %s together with it (the installed %s pins %s)", packageOfCPV(cpv), cpv, atom), true
}
