package targets

import (
	"fmt"
	"slices"
	"strings"
)

// pythonGroups are the groups whose implementations PYTHON_COMPAT lists.
var pythonGroups = []string{"python_targets", "python_single_target"}

// interpreterPackage is the package a CPython implementation is installed
// from; the resolve names it in the merge list as dev-lang/python-<version>.
const interpreterPackage = "dev-lang/python"

// AnyCompatGap is an ebuild whose PYTHON_COMPAT offers none of the Python
// implementations the policy requires, seen through the interpreter a pretend
// resolve asked this host to install.
//
// It exists because python-any-r1 generates no USE flag, so Check and the
// REQUIRED_USE refusal never see it: emerge resolves ${PYTHON_DEPS} to the
// newest interpreter PYTHON_COMPAT allows and lists it as a missing build
// dependency. Read as such, it told the operator to install an old Python
// (media-plugins/gst-plugins-qt6-1.28.10 asked for dev-lang/python-3.13.18_p1
// on a python3_15-only host), when the defect is the ebuild's PYTHON_COMPAT.
type AnyCompatGap struct {
	// Compat is the ebuild's PYTHON_COMPAT, brace-expanded.
	Compat []string `json:"compat"`
	// Required are the Python implementations the policy requires.
	Required []string `json:"required"`
	// Interpreters are the missing-dependency entries naming an interpreter
	// slot none of Required maps to.
	Interpreters []string `json:"interpreters"`
}

func (g AnyCompatGap) String() string {
	return fmt.Sprintf("PYTHON_COMPAT offers %s and none of %s, which %s requires, so the resolve pulled %s",
		strings.Join(g.Compat, " "), strings.Join(g.Required, " "), PolicyFile, strings.Join(g.Interpreters, ", "))
}

// Remedy is the edit that closes the gap, worded as the operator's next action.
func (g AnyCompatGap) Remedy() string {
	return "widen PYTHON_COMPAT in the ebuild to include " + strings.Join(g.Required, " ")
}

// AnyCompatGapReason is the skip reason for a candidate whose gap no published
// version shares a fix for, shared by `overlay autoupdate` and `overlay
// validate` so both commands say the same thing about the same ebuild.
func AnyCompatGapReason(pkg, version string, gap AnyCompatGap) string {
	return fmt.Sprintf("no build phase was run for %s-%s: its %s; no published version offers a required implementation either, "+
		"so it is no less installable than the published versions, and no host of this distribution can build it "+
		"until the ebuild is fixed: %s", pkg, version, gap, gap.Remedy())
}

// OfferedBy reports whether the ebuild text content offers one of the required
// implementations: a published sibling that does turns the gap into a
// regression of the candidate.
func (g AnyCompatGap) OfferedBy(content []byte) bool {
	compat, ok := pythonCompatOf(content)
	return ok && slices.ContainsFunc(g.Required, func(impl string) bool { return slices.Contains(compat, impl) })
}

// AnyCompatGapOf answers whether the interpreters among missing are explained
// by content's PYTHON_COMPAT lacking every Python implementation the policy
// requires of atom. ok is false when the policy requires no Python
// implementation of atom, when no missing entry is an interpreter outside the
// required ones, when PYTHON_COMPAT cannot be read literally, or when it does
// offer a required implementation — in each of those the missing list keeps
// its plain "install these" reading.
func (p *Policy) AnyCompatGapOf(atom string, content []byte, missing []string) (AnyCompatGap, bool) {
	var required []string
	for _, group := range pythonGroups {
		if p.exempted(atom, group) {
			continue
		}
		for _, impl := range p.Required[group] {
			if !slices.Contains(required, impl) {
				required = append(required, impl)
			}
		}
	}
	if len(required) == 0 {
		return AnyCompatGap{}, false
	}
	var slots []string
	for _, impl := range required {
		if slot, ok := interpreterSlot(impl); ok {
			slots = append(slots, slot)
		}
	}
	var interpreters []string
	for _, entry := range missing {
		if slot, ok := missingInterpreterSlot(entry); ok && !slices.Contains(slots, slot) {
			interpreters = append(interpreters, entry)
		}
	}
	if len(interpreters) == 0 {
		return AnyCompatGap{}, false
	}
	gap := AnyCompatGap{Required: required, Interpreters: interpreters}
	compat, ok := pythonCompatOf(content)
	if !ok || gap.OfferedBy(content) {
		return AnyCompatGap{}, false
	}
	gap.Compat = compat
	return gap, true
}

// pythonCompatOf reads PYTHON_COMPAT from ebuild text, false when it is absent
// or built from another variable, as FromEbuild refuses to guess there too.
func pythonCompatOf(content []byte) ([]string, bool) {
	m := compatAssignment["PYTHON_COMPAT"].FindStringSubmatch(string(content))
	if m == nil || strings.Contains(m[1], "$") {
		return nil, false
	}
	var compat []string
	for _, word := range strings.Fields(m[1]) {
		for _, impl := range ExpandBraces(strings.Trim(word, `"'`)) {
			if !slices.Contains(compat, impl) {
				compat = append(compat, impl)
			}
		}
	}
	return compat, len(compat) > 0
}

// interpreterSlot maps a CPython implementation to the dev-lang/python slot
// that provides it (python3_15 → 3.15, python3_15t → 3.15t); other
// implementations (pypy3_11) come from other packages and map to nothing.
func interpreterSlot(impl string) (string, bool) {
	rest, ok := strings.CutPrefix(impl, "python")
	if !ok {
		return "", false
	}
	major, minor, ok := strings.Cut(rest, "_")
	return major + "." + minor, ok && major != "" && minor != ""
}

// missingInterpreterSlot reads the major.minor of a missing-dependency entry
// naming dev-lang/python (`dev-lang/python-3.13.18_p1::gentoo`, with any note
// the resolve appended after a space).
func missingInterpreterSlot(entry string) (string, bool) {
	fields := strings.Fields(entry)
	if len(fields) == 0 {
		return "", false
	}
	spec, _, _ := strings.Cut(strings.TrimLeft(fields[0], "=<>~"), "::")
	version, ok := strings.CutPrefix(spec, interpreterPackage+"-")
	if !ok {
		version, ok = strings.CutPrefix(spec, interpreterPackage+":")
	}
	parts := strings.SplitN(version, ".", 3)
	// A numeric major keeps dev-lang/python-exec-2.4.10 from reading as one.
	if !ok || len(parts) < 2 || parts[1] == "" || strings.Trim(parts[0], "0123456789") != "" || parts[0] == "" {
		return "", false
	}
	minor, _, _ := strings.Cut(parts[1], "_")
	return parts[0] + "." + minor, true
}

// compatVariable is the ebuild variable a group's implementations come from,
// so a remedy names the line the maintainer edits.
func compatVariable(group string) string {
	switch {
	case strings.HasPrefix(group, "python_"):
		return "PYTHON_COMPAT"
	case strings.HasPrefix(group, "lua_"):
		return "LUA_COMPAT"
	default:
		return "USE_RUBY"
	}
}

// Remedy is the ebuild edit that closes the gap, worded as the operator's next
// action.
func (g Gap) Remedy() string {
	return fmt.Sprintf("add %s to %s in the ebuild", strings.Join(g.Missing, " "), compatVariable(g.Group))
}
