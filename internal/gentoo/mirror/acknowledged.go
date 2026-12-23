package mirror

import (
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// AcknowledgedMarker is the header phrase by which a kept mirror says that
// ::gentoo listing python3_15 no longer is why it exists, as
// dev-qt/qtwebengine-6.140.0 does: "python3_15 is no longer a reason for it:
// ::gentoo lists it too". `grep -rn "python3_15 is no longer a reason"` lists
// every mirror that made the statement.
const AcknowledgedMarker = Target + " is no longer a reason"

// Acknowledges reports whether a kept mirror's ebuild already says what the
// kept notice asks for ("update its header and BENTOO-DIVERGENCE tags"), so the
// notice would only nag. The rule, both halves required:
//
//  1. a comment line of body contains AcknowledgedMarker; and
//  2. every divergence Assess reported is inside the span of a
//     BENTOO-DIVERGENCE tag that declares more than the python target. A span
//     runs from the tag line to the next blank line, the next tag or the end of
//     the file. line (the diverging ebuild line, "" when none) must be one of
//     its lines; each files/ entry (rel, as FilesDiverging names it) must be
//     referenced through ${FILESDIR} from one of its lines.
//
// A mirror with no divergence to cover acknowledges nothing: Assess calls it
// redundant, not kept.
func Acknowledges(body, pn, pvr, line string, files []string) bool {
	if (line == "" && len(files) == 0) || !acknowledgedInHeader(body) {
		return false
	}
	spans := taggedSpans(body)
	if line != "" && !slices.ContainsFunc(spans, func(span []string) bool { return slices.Contains(span, strings.TrimSpace(line)) }) {
		return false
	}
	var covered []string
	for _, span := range spans {
		covered = append(covered, ebuild.FilesRefs([]byte(strings.Join(span, "\n")), pn, pvr)...)
	}
	for _, f := range files {
		if !slices.Contains(covered, f) {
			return false
		}
	}
	return true
}

// acknowledgedInHeader reports whether a comment line of body carries
// AcknowledgedMarker.
func acknowledgedInHeader(body string) bool {
	for l := range strings.Lines(body) {
		if t := strings.TrimSpace(l); strings.HasPrefix(t, "#") && strings.Contains(t, AcknowledgedMarker) {
			return true
		}
	}
	return false
}

// taggedSpans returns, trimmed, the lines each beyond-the-target
// BENTOO-DIVERGENCE tag covers (see Acknowledges). A python-only tag covers
// nothing: it is the reason the acknowledgement says is gone.
func taggedSpans(body string) [][]string {
	var spans [][]string
	var cur []string
	open := false
	closeSpan := func() {
		if open {
			spans = append(spans, cur)
		}
		cur, open = nil, false
	}
	for l := range strings.Lines(body) {
		t := strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(t, divergenceTag):
			closeSpan()
			cur, open = []string{t}, !pythonOnlyTag(t)
		case t == "":
			closeSpan()
		case open:
			cur = append(cur, t)
		}
	}
	closeSpan()
	return spans
}
