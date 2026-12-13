package report

import (
	"fmt"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/i18n"
)

// SharedFinding is one finding that holds, word for word, for many versions,
// stated once with the versions it holds for.
//
// It exists because a finding repeated per row is read once and skipped
// after: on 2026-12-13 "version X is ahead of ::gentoo but still shaped as a
// mirror: its KEYWORDS is not the ~amd64 baseline" sat on ~200 rows (whole
// GNOME and GStreamer stacks) and again on 70 more under the tables. A row
// carrying it also stops GroupKeep from collapsing that row, so the repeat
// both buried the other findings and kept the tables long.
type SharedFinding struct {
	// Reason is the finding, in English; a fixed sentence the adapter marked
	// for translation, so the renderer says it in the reader's language.
	Reason string `json:"reason"`
	// Members are the versions it holds for, in the adapter's order.
	Members []SharedMember `json:"members"`
}

// SharedMember is one version a SharedFinding holds for. The keys are not
// "package": a consumer walking the document for package rows must not
// mistake a member for one.
type SharedMember struct {
	Atom    string `json:"atom"`
	Version string `json:"version"`
}

// compareSharedSection states each shared finding once: the reason, how many
// versions it holds for and which. With none it returns the zero Section,
// which Sections drops.
func compareSharedSection(r CompareRun, opts SectionOptions) Section {
	if len(r.SharedFindings) == 0 {
		return Section{}
	}
	s := Section{Title: opts.t(i18n.N("Findings Shared by Many Versions"))}
	s.Lead = []string{opts.t(i18n.N("Each finding below holds for every version listed with it, so it is stated once here instead of on every row."))}
	for _, f := range r.SharedFindings {
		members := make([]string, 0, len(f.Members))
		for _, m := range f.Members {
			members = append(members, m.Atom+"-"+m.Version)
		}
		s.Notes = append(s.Notes, fmt.Sprintf(
			opts.count(i18n.NPlural("%s — %d version(s): %s", "%s — %d version(s): %s"), len(f.Members)),
			foldToOneLine(opts.t(f.Reason)), len(f.Members), strings.Join(members, ", ")))
	}
	return s
}
