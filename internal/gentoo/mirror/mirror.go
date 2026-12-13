package mirror

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// The phrases that declare an ebuild a ::gentoo mirror, in its header comment
// or in its registry `patched` text.
const (
	// MirroredMarker opens the header of a same-version mirror.
	MirroredMarker = "Mirrored from ::gentoo"
	// BasedOnMarker opens the header of a mirror bumped ahead of ::gentoo.
	BasedOnMarker = "Based on ::gentoo's"
)

// Target is the interpreter the overlay's mirrors exist to add.
const Target = "python3_15"

// divergenceTag opens a declared divergence line.
const divergenceTag = "# BENTOO-DIVERGENCE:"

// Declared reports whether body or the registry's patched text declares the
// ebuild a ::gentoo mirror.
func Declared(body, patched string) bool {
	for _, marker := range []string{MirroredMarker, BasedOnMarker} {
		if strings.Contains(body, marker) || strings.Contains(patched, marker) {
			return true
		}
	}
	return false
}

// pythonCompatRe is one single-line PYTHON_COMPAT=( ... ) assignment.
var pythonCompatRe = regexp.MustCompile(`(?m)^([ \t]*PYTHON_COMPAT=\()([^)\n]*)(\).*)$`)

// braceRangeRe is a brace range such as python3_{11..15}.
var braceRangeRe = regexp.MustCompile(`^(.*)\{([0-9]+)\.\.([0-9]+)\}(.*)$`)

// braceListRe is a brace list such as python3_{13,14}.
var braceListRe = regexp.MustCompile(`^(.*)\{([^{}]*)\}(.*)$`)

// hasPythonCompat reports whether body assigns PYTHON_COMPAT at all, in any
// form; PythonTargets is what reads a single literal one.
func hasPythonCompat(body string) bool {
	return pythonCompatRe.MatchString(body)
}

// PythonTargets returns the implementations an ebuild's PYTHON_COMPAT names,
// brace ranges and lists expanded. ok is false when there is no single-line
// assignment, or more than one: a computed value cannot be read without bash.
func PythonTargets(body string) (targets []string, ok bool) {
	m := pythonCompatRe.FindAllStringSubmatch(body, -1)
	if len(m) != 1 || strings.ContainsAny(m[0][2], "$`") {
		return nil, false
	}
	for _, word := range strings.Fields(m[0][2]) {
		targets = append(targets, expandBraces(word)...)
	}
	return targets, true
}

// expandBraces expands one brace range or list; a word without one is itself.
func expandBraces(word string) []string {
	if m := braceRangeRe.FindStringSubmatch(word); m != nil {
		lo, errLo := strconv.Atoi(m[2])
		hi, errHi := strconv.Atoi(m[3])
		if errLo == nil && errHi == nil && lo <= hi && hi-lo < 100 {
			out := make([]string, 0, hi-lo+1)
			for n := lo; n <= hi; n++ {
				out = append(out, m[1]+strconv.Itoa(n)+m[4])
			}
			return out
		}
	}
	if m := braceListRe.FindStringSubmatch(word); m != nil {
		var out []string
		for item := range strings.SplitSeq(m[2], ",") {
			out = append(out, m[1]+item+m[3])
		}
		return out
	}
	return []string{word}
}

// ListsTarget reports whether the ebuild's PYTHON_COMPAT names target.
func ListsTarget(body, target string) bool {
	targets, ok := PythonTargets(body)
	return ok && slices.Contains(targets, target)
}

// widenPythonCompat adds each of added to body's PYTHON_COMPAT, widening a
// brace range that ends one below a pythonX_N target and appending the rest.
// ok is false when the assignment is not a single literal line.
func widenPythonCompat(body string, added []string) (string, bool) {
	m := pythonCompatRe.FindAllStringSubmatchIndex(body, -1)
	if len(m) != 1 {
		return body, false
	}
	value := body[m[0][4]:m[0][5]]
	if strings.ContainsAny(value, "$`") {
		return body, false
	}
	words := strings.Fields(value)
	for _, target := range added {
		if widenRange(words, target) {
			continue
		}
		words = append(words, target)
	}
	rebuilt := " " + strings.Join(words, " ") + " "
	return body[:m[0][4]] + rebuilt + body[m[0][5]:], true
}

// widenRange extends, in place, a word like python3_{11..14} to cover target
// python3_15. It reports whether a range was widened.
func widenRange(words []string, target string) bool {
	i := strings.LastIndexByte(target, '_')
	if i < 0 {
		return false
	}
	prefix := target[:i+1]
	n, err := strconv.Atoi(target[i+1:])
	if err != nil {
		return false
	}
	for j, word := range words {
		r := braceRangeRe.FindStringSubmatch(word)
		if r == nil || r[1] != prefix || r[4] != "" {
			continue
		}
		if hi, err := strconv.Atoi(r[3]); err == nil && hi == n-1 {
			words[j] = prefix + "{" + r[2] + ".." + strconv.Itoa(n) + "}"
			return true
		}
	}
	return false
}

// DivergenceTags returns the ebuild's `# BENTOO-DIVERGENCE:` lines, trimmed.
func DivergenceTags(body string) []string {
	var out []string
	for line := range strings.Lines(body) {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, divergenceTag) {
			out = append(out, t)
		}
	}
	return out
}

// pythonOnlyTag reports whether a divergence tag declares only the
// PYTHON_COMPAT change: it names PYTHON_COMPAT or a python target, and no
// other interpreter set.
func pythonOnlyTag(tag string) bool {
	lower := strings.ToLower(tag)
	if !strings.Contains(lower, "python") {
		return false
	}
	for _, other := range []string{"ruby", "lua"} {
		if strings.Contains(lower, other) {
			return false
		}
	}
	return true
}
