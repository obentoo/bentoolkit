package mirror

import (
	"slices"
	"strings"
)

// Replay rebuilds a mirror Remirror refuses because it diverges in more than
// PYTHON_COMPAT: ::gentoo's newer ebuild with our declared divergences put back
// on it. It returns the rebuilt ebuild and the first line of each divergence
// it kept, for the operator to read.
//
// A divergence is declared when a comment of ours, one no ::gentoo ebuild of
// the package has, stands directly above the code that differs. It is put back
// only if ::gentoo left the lines it replaces as they were in in.Before, the
// ::gentoo ebuild our copy started from; anything else is a conflict. A
// difference without such a comment is taken from ::gentoo when our side of it
// is in.Before's text, and refused when it is not: on 2026-12-28 vim's `dosym`
// had become `dosym -r`, and our stale line looked like a change of ours. A line
// only another ::gentoo version has is ours too: qtwebengine-6.140.1 keeps a
// gcc-16 workaround ::gentoo has in its other versions.
//
// Every refusal wraps ErrRefused. KEYWORDS stay ::gentoo's.
func Replay(in Input) ([]byte, []string, error) {
	if in.Before == nil {
		return nil, nil, refuse(in, "no ::gentoo ebuild at or below our version is left to tell our changes from ::gentoo's")
	}
	ours, theirs := string(in.Ours), string(in.Theirs)
	widened := theirs
	if hasPythonCompat(ours) || hasPythonCompat(theirs) {
		added, err := addedTargets(in, ours, string(in.Before), theirs)
		if err != nil {
			return nil, nil, err
		}
		var ok bool
		if widened, ok = widenPythonCompat(theirs, added); !ok {
			return nil, nil, refuse(in, "::gentoo's PYTHON_COMPAT is not a single literal line")
		}
	}

	r := newReplayer(in)
	oursL, outL := splitLines(ours), splitLines(widened)
	match := lcsPairs(oursL, outL)
	var out, kept []string
	i, j := 0, 0
	for i < len(oursL) || j < len(outL) {
		if i < len(oursL) && match[i] == j {
			out = append(out, outL[j])
			i, j = i+1, j+1
			continue
		}
		oursEnd, outEnd := i, len(outL)
		for oursEnd < len(oursL) && match[oursEnd] < 0 {
			oursEnd++
		}
		if oursEnd < len(oursL) {
			outEnd = match[oursEnd]
		}
		lines, first, err := r.hunk(oursL[i:oursEnd], outL[j:outEnd])
		if err != nil {
			return nil, nil, err
		}
		out = append(out, lines...)
		if first != "" {
			kept = append(kept, first)
		}
		i, j = oursEnd, outEnd
	}
	return []byte(strings.Join(out, "")), kept, nil
}

// replayer holds what decides whose text a line is.
type replayer struct {
	in Input
	// gentoo has every line of every ::gentoo ebuild, comments included.
	gentoo map[string]bool
	// before, theirs and ours count each comparable line of those ebuilds.
	before, theirs, ours map[string]int
}

func newReplayer(in Input) *replayer {
	r := &replayer{in: in, gentoo: map[string]bool{}}
	for _, body := range append(slices.Clone(in.Others), in.Theirs, in.Before) {
		for line := range strings.Lines(string(body)) {
			r.gentoo[normalize(line)] = true
		}
	}
	r.before, r.theirs, r.ours = countLines(in.Before), countLines(in.Theirs), countLines(in.Ours)
	return r
}

func countLines(body []byte) map[string]int {
	n := map[string]int{}
	for _, line := range comparable(string(body)) {
		n[line]++
	}
	return n
}

// hunk merges one run of lines the two ebuilds do not share: ours and what
// ::gentoo's new ebuild has there. first is our first line of code when the
// run is a divergence that was kept.
func (r *replayer) hunk(ours, theirs []string) (lines []string, first string, err error) {
	comments, err := r.ownComments(ours)
	if err != nil {
		return nil, "", err
	}
	oursCode, theirsCode := comparable(strings.Join(ours, "")), comparable(strings.Join(theirs, ""))
	declared := len(oursCode) > 0 && r.commentedAbove(ours)

	if !declared {
		if i := slices.IndexFunc(comments, func(c string) bool {
			return strings.HasPrefix(strings.TrimSpace(c), divergenceTag) && !pythonOnlyTag(c)
		}); i >= 0 {
			return nil, "", refuse(r.in, "%s declares a divergence that is not directly below its comment (%q)", r.in.OursPath, strings.TrimSpace(comments[i]))
		}
		for _, line := range oursCode {
			if r.ours[line] > r.before[line] {
				return nil, "", refuse(r.in, "%s has a line the ::gentoo ebuild it started from lacks, with no comment of ours above it (%q)", r.in.OursPath, line)
			}
		}
		for _, line := range theirsCode {
			if r.ours[line] < r.before[line] {
				return nil, "", refuse(r.in, "%s lacks a line ::gentoo has always had, and no comment says why (%q)", r.in.OursPath, line)
			}
		}
		return append(slices.Clone(theirs), comments...), "", nil
	}

	for _, line := range theirsCode {
		if r.before[line] == 0 {
			return nil, "", refuse(r.in, "::gentoo changed the lines our divergence %q replaces (now %q)", oursCode[0], line)
		}
	}
	for _, line := range oursCode {
		if r.before[line] > 0 && r.theirs[line] == 0 {
			return nil, "", refuse(r.in, "::gentoo dropped a line inside our divergence %q (%q)", oursCode[0], line)
		}
	}
	for _, line := range theirs {
		if strings.HasPrefix(strings.TrimSpace(line), "#") {
			lines = append(lines, line)
		}
	}
	for _, line := range ours {
		n := normalize(line)
		if !strings.HasPrefix(n, "#") || slices.Contains(comments, line) {
			lines = append(lines, line)
		}
	}
	return lines, oursCode[0], nil
}

// commentedAbove reports whether the first line of code in ours stands under a
// comment that is not ::gentoo's.
func (r *replayer) commentedAbove(ours []string) bool {
	above := false
	for _, line := range ours {
		n := normalize(line)
		switch {
		case n == "#": // a blank line inside a comment is nobody's
		case n == "":
			above = false
		case strings.HasPrefix(n, "#"):
			above = !r.gentoo[n]
		default:
			return above
		}
	}
	return false
}

// ownComments returns the comment lines of ours that ::gentoo has nowhere. A
// KEYWORDS tag is left out, since the rebuilt ebuild has ::gentoo's; one whose
// text goes on below is refused, because half of it would stay behind.
func (r *replayer) ownComments(ours []string) ([]string, error) {
	var out []string
	for i, line := range ours {
		n := normalize(line)
		blankInOurs := n == "#" && i > 0 && len(out) > 0 && out[len(out)-1] == ours[i-1]
		if !strings.HasPrefix(n, "#") || r.gentoo[n] && !blankInOurs {
			continue
		}
		if strings.HasPrefix(n, divergenceTag+" KEYWORDS") {
			if i+1 < len(ours) {
				if next := normalize(ours[i+1]); strings.HasPrefix(next, "#") && !strings.HasPrefix(next, divergenceTag) {
					return nil, refuse(r.in, "%s explains its KEYWORDS over several lines (%q), which ::gentoo's KEYWORDS make wrong", r.in.OursPath, n)
				}
			}
			continue
		}
		out = append(out, line)
	}
	return out, nil
}
