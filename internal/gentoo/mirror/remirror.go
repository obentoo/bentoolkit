package mirror

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// ErrRefused marks a mirror Remirror will not rebuild: our copy carries more
// than it can replay, so a person has to re-derive it.
var ErrRefused = errors.New("the mirror cannot be rebuilt from ::gentoo's ebuild mechanically")

// Input is what Remirror reads. Paths are only named in messages.
type Input struct {
	// Ours is our current mirror.
	Ours     []byte
	OursPath string
	// Theirs is ::gentoo's ebuild the mirror is rebuilt from.
	Theirs     []byte
	TheirsPath string
	// Base is ::gentoo's copy of our exact version, nil when ::gentoo no
	// longer carries it.
	Base     []byte
	BasePath string
	// Others is every ::gentoo ebuild of the package. Without Base, a line of
	// ours none of them has is a divergence nobody declared.
	Others [][]byte
	// Before is ::gentoo's ebuild closest below our version, or Base when there
	// is one: what Replay takes our copy to have started from.
	Before []byte
}

// refuse wraps ErrRefused with the reason, naming ::gentoo's ebuild.
func refuse(in Input, format string, args ...any) error {
	return fmt.Errorf("%w: %s; re-derive the mirror by hand from %s plus python3_15", ErrRefused, fmt.Sprintf(format, args...), in.TheirsPath)
}

// Remirror rebuilds our mirror from ::gentoo's newer ebuild: Theirs with our
// PYTHON_COMPAT additions and our comment lines (mirror header,
// BENTOO-DIVERGENCE tags) re-applied. KEYWORDS stay ::gentoo's.
//
// It refuses, wrapping ErrRefused, when our copy diverges in anything beyond
// PYTHON_COMPAT, KEYWORDS and comments: against Base when ::gentoo still
// carries our version, else when a tag declares another axis or a line of ours
// appears in no ::gentoo ebuild of the package. Guessing which side wrote a
// difference would drop our divergence or ::gentoo's fix.
func Remirror(in Input) ([]byte, error) {
	ours, theirs := string(in.Ours), string(in.Theirs)
	for _, tag := range DivergenceTags(ours) {
		if !pythonOnlyTag(tag) {
			return nil, refuse(in, "%s declares a divergence beyond PYTHON_COMPAT (%q)", in.OursPath, tag)
		}
	}
	ref := theirs
	if in.Base != nil {
		ref = string(in.Base)
	}
	if line := Divergence(in.Ours, in.Base, append(slices.Clone(in.Others), in.Theirs)); line != "" {
		if in.Base != nil {
			return nil, refuse(in, "%s differs from ::gentoo's %s beyond PYTHON_COMPAT, KEYWORDS and comments (first difference: %q)", in.OursPath, in.BasePath, line)
		}
		return nil, refuse(in, "::gentoo no longer carries our version, and %s has a line no ::gentoo ebuild of the package has (%q)", in.OursPath, line)
	}

	widened := theirs
	// A package with no PYTHON_COMPAT on any side (media-plugins/gst-plugins-*)
	// has no target to re-apply: the rebuild is ::gentoo's ebuild plus our
	// comments. Only when all three lack the line, so a copy that dropped it or
	// a ::gentoo release that gained it still refuses below.
	if !hasPythonCompat(ours) || !hasPythonCompat(ref) || !hasPythonCompat(theirs) {
		if hasPythonCompat(ours) || hasPythonCompat(ref) || hasPythonCompat(theirs) {
			return nil, refuse(in, "PYTHON_COMPAT is present in only some of %s, ::gentoo's base and ::gentoo's new ebuild", in.OursPath)
		}
	} else {
		added, err := addedTargets(in, ours, ref, theirs)
		if err != nil {
			return nil, err
		}
		var ok bool
		if widened, ok = widenPythonCompat(theirs, added); !ok {
			return nil, refuse(in, "::gentoo's PYTHON_COMPAT is not a single literal line")
		}
	}
	out, err := carryComments(in, ours, ref, widened)
	if err != nil {
		return nil, err
	}
	if _, differs := firstDifference(comparable(out), comparable(theirs)); differs {
		return nil, refuse(in, "the rebuilt ebuild would differ from ::gentoo's beyond PYTHON_COMPAT and comments")
	}
	return []byte(out), nil
}

// Divergence is the first line by which our ebuild departs from ::gentoo
// beyond PYTHON_COMPAT, KEYWORDS and comments, "" when it does not. With base,
// ::gentoo's copy of our exact version, any line that differs at the same
// position counts, either side's; without it, a line of ours that none of
// others (every ::gentoo ebuild of the package) has. It is the content half of
// Remirror's refusal, and what keeps Assess from calling a mirror redundant
// that carries something of its own.
func Divergence(ours, base []byte, others [][]byte) string {
	if base != nil {
		line, _ := firstDifference(comparable(string(ours)), comparable(string(base)))
		return line
	}
	return undeclaredLines(string(ours), others)
}

// EbuildBodies reads every ebuild of a package directory, the Others of
// Divergence and Input.
func EbuildBodies(dir string) ([][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("listing ::gentoo's %s: %w", dir, err)
	}
	var out [][]byte
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".ebuild") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name())) //nolint:gosec // G304: an entry of the ::gentoo package directory just listed
		if err != nil {
			return nil, fmt.Errorf("reading ::gentoo's %s: %w", filepath.Join(dir, e.Name()), err)
		}
		out = append(out, body)
	}
	return out, nil
}

// addedTargets is what our PYTHON_COMPAT adds to ref's and theirs lacks.
func addedTargets(in Input, ours, ref, theirs string) ([]string, error) {
	oursT, ok := PythonTargets(ours)
	if !ok {
		return nil, refuse(in, "%s has no single-line PYTHON_COMPAT", in.OursPath)
	}
	refT, okRef := PythonTargets(ref)
	theirsT, okTheirs := PythonTargets(theirs)
	if !okRef || !okTheirs {
		return nil, refuse(in, "::gentoo's PYTHON_COMPAT is not a single literal line")
	}
	var added []string
	for _, t := range oursT {
		if !slices.Contains(refT, t) && !slices.Contains(theirsT, t) {
			added = append(added, t)
		}
	}
	return added, nil
}

// normalize is the form two ebuild lines are matched in: trimmed, with the
// PYTHON_COMPAT and KEYWORDS assignments reduced to their names.
func normalize(line string) string {
	line = strings.TrimSpace(line)
	for _, name := range []string{"PYTHON_COMPAT=", "KEYWORDS="} {
		if strings.HasPrefix(line, name) {
			return name
		}
	}
	return line
}

// comparable is the ebuild's lines minus comments, blanks and the PYTHON_COMPAT
// and KEYWORDS assignments: what a mirror may not change.
func comparable(body string) []string {
	var out []string
	for line := range strings.Lines(body) {
		n := normalize(line)
		if n == "" || strings.HasPrefix(n, "#") || n == "PYTHON_COMPAT=" || n == "KEYWORDS=" {
			continue
		}
		out = append(out, n)
	}
	return out
}

// firstDifference returns the first line of a that b does not have at the
// same position (or b's, when a ran out).
func firstDifference(a, b []string) (string, bool) {
	for i := range max(len(a), len(b)) {
		switch {
		case i >= len(a):
			return b[i], true
		case i >= len(b) || a[i] != b[i]:
			return a[i], true
		}
	}
	return "", false
}

// undeclaredLines returns the first comparable line of ours that none of
// bodies has, "" when every line is ::gentoo's.
func undeclaredLines(ours string, bodies [][]byte) string {
	known := map[string]bool{}
	for _, b := range bodies {
		for _, line := range comparable(string(b)) {
			known[line] = true
		}
	}
	for _, line := range comparable(ours) {
		if !known[line] {
			return line
		}
	}
	return ""
}

// splitLines splits body into lines, each keeping its newline.
func splitLines(body string) []string {
	return slices.Collect(strings.Lines(body))
}

// lcsPairs matches a to b by longest common subsequence of their normalized
// lines: match[i] is b's index for a[i], or -1.
func lcsPairs(a, b []string) []int {
	na, nb := make([]string, len(a)), make([]string, len(b))
	for i, l := range a {
		na[i] = normalize(l)
	}
	for j, l := range b {
		nb[j] = normalize(l)
	}
	width := len(b) + 1
	table := make([]int32, (len(a)+1)*width)
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if na[i] == nb[j] {
				table[i*width+j] = table[(i+1)*width+j+1] + 1
			} else {
				table[i*width+j] = max(table[(i+1)*width+j], table[i*width+j+1])
			}
		}
	}
	match := make([]int, len(a))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case na[i] == nb[j]:
			match[i] = j
			i, j = i+1, j+1
		case table[(i+1)*width+j] >= table[i*width+j+1]:
			match[i] = -1
			i++
		default:
			j++
		}
	}
	for ; i < len(a); i++ {
		match[i] = -1
	}
	return match
}

// insertion is a run of our comment lines and where it goes in the result.
type insertion struct {
	lines []string
	at    int
}

// carryComments inserts into out (Theirs, PYTHON_COMPAT widened) each comment
// line ours has and ref does not, at the place its neighbours mark.
func carryComments(in Input, ours, ref, out string) (string, error) {
	oursL, refL, outL := splitLines(ours), splitLines(ref), splitLines(out)
	oursToRef := lcsPairs(oursL, refL)
	refToOut := make([]int, len(refL))
	if ref == string(in.Theirs) {
		for i := range refToOut {
			refToOut[i] = i
		}
	} else {
		refToOut = lcsPairs(refL, outL)
	}

	var inserts []insertion
	prevRef := -1
	for i := 0; i < len(oursL); {
		if oursToRef[i] >= 0 {
			prevRef = oursToRef[i]
			i++
			continue
		}
		var run []string
		for ; i < len(oursL) && oursToRef[i] < 0; i++ {
			if strings.HasPrefix(strings.TrimSpace(oursL[i]), "#") {
				run = append(run, oursL[i])
			}
		}
		nextRef := len(refL)
		if i < len(oursL) {
			nextRef = oursToRef[i]
		}
		if len(run) == 0 {
			continue
		}
		at, ok := placeAt(prevRef, nextRef, refToOut, len(outL))
		if !ok {
			return "", refuse(in, "our comment block %q has no place in ::gentoo's ebuild", strings.TrimSpace(run[0]))
		}
		inserts = append(inserts, insertion{lines: run, at: at})
	}
	for k := len(inserts) - 1; k >= 0; k-- {
		ins := inserts[k]
		outL = slices.Insert(outL, ins.at, ins.lines...)
	}
	return strings.Join(outL, ""), nil
}

// placeAt finds where, in the result, a run that sat between ref lines prev
// and next goes: before next's counterpart, else after prev's.
func placeAt(prev, next int, refToOut []int, outLen int) (int, bool) {
	switch {
	case next == len(refToOut):
		if prev < 0 || refToOut[prev] < 0 {
			return outLen, true
		}
		return refToOut[prev] + 1, true
	case refToOut[next] >= 0:
		return refToOut[next], true
	case prev < 0:
		return 0, true
	case refToOut[prev] >= 0:
		return refToOut[prev] + 1, true
	}
	return 0, false
}
