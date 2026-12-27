package validate

import (
	"fmt"
	"path"
	"sort"
)

// Severity ranks a finding. It is a string rather than an integer because it is
// rendered in a JSON document, where a number would force every consumer to
// carry the same mapping and get it right.
type Severity string

const (
	// SeverityError is a passed option the upstream source does not declare —
	// the failure class issue #33 belongs to. It is the only severity that
	// reaches the exit code.
	SeverityError Severity = "error"
	// SeverityWarning is an option name that cannot be resolved statically, or
	// a CMake -D the release never mentions (CMake ignores it). Reported, never
	// blocking.
	SeverityWarning Severity = "warning"
	// SeverityInfo is an option upstream declares and the ebuild never passes.
	// Useful to know, blocks nothing.
	SeverityInfo Severity = "info"
)

// Gate names which check produced a finding, and which check a GateResult
// answers for. It exists so Report.ExitCode can select on it: pkgcheck findings
// ride in the same report and must never move the exit code.
//
// # The names are the ladder's own names
//
// patches, configure, compile and install are spelled exactly as Depth.String
// spells the rungs they belong to. That is deliberate: a report saying
// `depth=configure` and a gate named `configure` are talking about the same
// thing, and an operator should not have to learn two vocabularies for one
// ladder.
//
// qa and review are the two that name no rung, because neither is one. pkgcheck
// runs beside the ladder and is advisory; the reviewer raises scrutiny and
// never decides. Their findings are reported like any other and are the
// only ones that cannot fail a bump.
const (
	GateOptions   = "options"
	GateQA        = "qa"
	GatePatches   = "patches"
	GateConfigure = "configure"
	GateCompile   = "compile"
	GateInstall   = "install"
	GateReview    = "review"
	// GateRequiredUse is outside the ladder too, but it decides: a candidate
	// that drops an implementation the overlay requires is uninstallable on a
	// system configured for that implementation, whatever depth it builds to.
	GateRequiredUse = "required-use"
	// GateDependencies is outside the ladder and decides, like
	// GateRequiredUse: it FAILS when the pretend resolve shows that one of the
	// candidate's own dependencies matches no ebuild anywhere, so no system
	// could install it.
	GateDependencies = "dependencies"
	// GateCrates is outside the ladder and decides, like GateRequiredUse: it
	// FAILS when the release's Cargo.lock requires a crate the candidate does
	// not fetch, which the default depth, configure, builds past without
	// noticing.
	GateCrates = "crates"
	// GateFetch is the one deciding gate a binary record has. There is no
	// source to unpack, patch or build, so the question a check can answer is
	// narrower: did the candidate's archives download, digest into a Manifest
	// and cover every SRC_URI file? A PASS here is the proof an apply reuses
	// for a prebuilt package; without it a binary bump could never be proved.
	GateFetch = "fetch"
	// GateRepairReview is outside the ladder and is no measurement: it is
	// SKIPPED on a bump whose gates passed only after an LLM edited the
	// candidate, and leaves the publication to the maintainer who reads that
	// edit. It is reported and never written to a stage record.
	GateRepairReview = "repair-review"
)

// Finding is one thing the gate has to say about an ebuild.
//
// The json tags are the wire contract — see EbuildResult for why they are
// written out rather than inherited from the Go field names.
type Finding struct {
	Gate     string   `json:"gate"`
	Severity Severity `json:"severity"`
	Detail   string   `json:"detail"`
}

// Compare subtracts the two option sets and returns the findings. It is pure —
// no I/O, no clock, no filesystem — so every case is a table row, not a fixture.
//
//   - A project option the archive does not declare is an `error`: it is what
//     `-Daalib=` became when upstream removed the option at 1.29.
//   - A declared option the ebuild never passes is `info` — upstream gained
//     something we have not adopted. Useful, never blocking.
//   - Each unresolved name is a `warning` quoting the text as written, because a
//     name the gate could not read is a gap in its own answer.
//
// Built-ins are never compared: Meson defines them and no option file declares
// them, so comparing one would manufacture an error out of a correct ebuild.
// Matching happens WITHIN a namespace: `sub:foo` is checked against `sub`'s
// declarations, never the root's, or every legitimate subproject option would
// surface as undeclared. Every Detail names its source (the ebuild line for a
// passed option, the archive member for a declared one) so a finding can be
// traced without grepping.
func Compare(d Declared, p Passed, pkg, version string) []Finding {
	var findings []Finding

	declared := declaredIndex(d)
	passed := make(map[string]bool, len(p.Project))

	// Passed but undeclared — the error case. For CMake, "declared" is any
	// mention in the release's CMake files, and CMake's own variables are not
	// the project's to declare (see cmakeFromArchive).
	for _, o := range p.Project {
		passed[o.Qualified()] = true
		if d.System == systemCMake {
			passed[cmakeName(o)] = true
		}
		if declared[o.Qualified()] {
			continue
		}
		if d.System == systemCMake {
			if !d.cmakeKnows(cmakeName(o)) {
				findings = append(findings, cmakeUnknownFinding(o, pkg, version))
			}
			continue
		}
		findings = append(findings, Finding{
			Gate:     GateOptions,
			Severity: SeverityError,
			Detail: fmt.Sprintf("%s passes -D%s= but upstream %s does not declare it (%s)",
				pkg, o.Qualified(), version, o.Source),
		})
	}

	// Declared but never passed — the info case.
	for _, o := range declaredOptions(d) {
		if passed[o.Qualified()] {
			continue
		}
		findings = append(findings, Finding{
			Gate:     GateOptions,
			Severity: SeverityInfo,
			Detail: fmt.Sprintf("upstream %s declares %s, which the ebuild does not pass (%s)",
				version, o.Qualified(), o.Source),
		})
	}

	// Names built at runtime — the warning case. The line number is what makes
	// this one actionable; without it the operator is told something is wrong
	// somewhere in a file they then have to search.
	for _, u := range p.Unresolved {
		findings = append(findings, Finding{
			Gate:     GateOptions,
			Severity: SeverityWarning,
			Detail: fmt.Sprintf("%s builds an option name at runtime: %s (%s:%d) — it cannot be checked statically",
				pkg, u.Text, ebuildName(pkg, version), u.Line),
		})
	}

	return findings
}

// declaredIndex flattens Declared into a set keyed the way an ebuild addresses
// an option, so the lookup and the report cannot disagree about a name.
func declaredIndex(d Declared) map[string]bool {
	index := make(map[string]bool, len(d.Root))
	for _, o := range declaredOptions(d) {
		index[o.Qualified()] = true
	}
	return index
}

// declaredOptions returns every declared option, root first and then each
// subproject's, in the order OptionsFromArchive assembled them — which is file
// order within a file and name order across subprojects, so two runs over one
// archive render alike.
func declaredOptions(d Declared) []Option {
	out := make([]Option, 0, len(d.Root))
	out = append(out, d.Root...)

	// Sorted, because ranging a map is randomised: without this the info
	// findings would come out in a different order on every run, and a report
	// that reshuffles itself cannot be diffed between two runs.
	names := make([]string, 0, len(d.Subproject))
	for name := range d.Subproject {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		for _, o := range d.Subproject[name] {
			// Trust the namespace the map is keyed by rather than the field on
			// the option: a hand-built Declared may leave Subproject unset, and
			// a mismatch there would silently move an option to the root.
			o.Subproject = name
			out = append(out, o)
		}
	}
	return out
}

// ebuildName reconstructs the ebuild's file name from the atom and version,
// which is the naming rule an overlay enforces anyway. It exists so an
// unresolved warning can name the file its line number belongs to without
// Compare having to take a path it needs for nothing else.
func ebuildName(pkg, version string) string {
	return path.Base(pkg) + "-" + version + ".ebuild"
}

// cmakeName is the variable a CMake -D sets. -DNAME:TYPE=value carries a type
// after the colon, which the ebuild reader, written for Meson, read as a
// subproject prefix.
func cmakeName(o Option) string {
	if o.Subproject != "" {
		return o.Subproject
	}
	return o.Name
}

// cmakeUnknownFinding reports a -D the release's CMake files never mention.
//
// It is a warning, not the error Meson's case is: Meson refuses an unknown
// option and the configure fails, while CMake ignores one ("Manually-specified
// variables were not used") and the build succeeds with the switch doing
// nothing. Measured over the overlay's 49 readable CMake packages, every such
// name was real, and some had been dead for years (graphite2's
// GRAPHITE2_NSEGCACHE); as an error each would have kept its package from ever
// being proven.
func cmakeUnknownFinding(o Option, pkg, version string) Finding {
	return Finding{
		Gate:     GateOptions,
		Severity: SeverityWarning,
		Detail: fmt.Sprintf("%s passes -D%s= but no CMake file of upstream %s mentions %s, so CMake ignores it and it has no effect (%s)",
			pkg, o.Qualified(), version, cmakeName(o), o.Source),
	}
}
