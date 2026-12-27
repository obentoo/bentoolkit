// Package report is the view model of one `overlay autoupdate` run: the
// packages it scanned, the validation it planned, what the gates answered, and
// the counts that summarize all of it.
//
// # It describes a run, it does not display one
//
// Nothing in this package is a rendering. It holds no ANSI escape sequence, no
// column width, no padding, no border character and no terminal dimension, and
// no field describes one. A renderer takes every value it shows from
// these types, so a fact the model does not carry is a fact no renderer can
// invent — and shortening a long string is always a rendering decision, never a
// loss of data.
//
// That separation is the defect this package exists to remove: the check path
// formatted each section at the moment it printed it, so nothing held "what
// this run found" as a value, and nothing could be rendered twice, exported,
// counted or tested without running the command again.
//
// # A Section is structure, and structure is not presentation
//
// Section, Table and Row live here, and at first that looks like the rule above
// being broken. It is not, and the distinction is worth stating because a later
// reader will ask.
//
// The rule forbids the model from holding PRESENTATION: escape sequences, column
// widths, padding, borders, terminal dimensions. A Section holds none of those.
// It holds STRUCTURE — this block is called X, it says these sentences, it has
// these rows, it notes these omissions. How wide a column is, whether a
// title is bold, what a border looks like: all still decided in
// internal/common/report/render, from its own Options.Width and its own
// lipgloss.Width measurement, neither of which has a field to land in here.
//
// The alternative preserves the letter of the rule and loses its purpose. If
// Section stayed in render, then render would need a translator per payload, so
// it would import every domain's types and every new kind of run would edit it
// — the very coupling this package exists to avoid. The rule exists to keep presentation out of
// the model; keeping Section in render would instead pull every model into
// presentation.
//
// # It does not depend on the producer
//
// The facts originate in internal/autoupdate and internal/autoupdate/validate,
// and this package imports neither: a package under internal/common depending
// on internal/autoupdate would invert the dependency direction. The model takes
// primitive facts — strings, bools, ints — and an adapter in cmd/bentoo
// converts the producer's types into them.
//
// # The model is built before anything is printed
//
// A run assembles the whole report first, so a run that fails to render,
// or that is interrupted, still holds a complete description of what it found.
// Run.Complete and Run.NotEvaluated are how such a run says so, and they sit on
// the ENVELOPE rather than on a payload: "the run reached the end of its plan"
// and "this many planned units were never reached" are answerable for a batch of
// packages, of subvolumes or of ebuilds alike, so a payload that carried them
// would be carrying them a second time.
package report

// Outcome is what a run managed to establish about one planned package.
//
// There are four values rather than three because "we could not evaluate this"
// and "you told us not to evaluate this" are different answers, and folding
// them together lets a defect in the toolkit hide behind the operator's own
// policy. Which of the four a package earns is decided from a typed cause
// carried by the validation result, never by matching text in a human-readable
// reason.
type Outcome string

const (
	// Proved means every deciding gate answered for the package and all of
	// them passed. It is the only value that stands for "this bump was
	// measured and it survived".
	Proved Outcome = "proved"
	// Errored means at least one deciding gate ran and failed. Something was
	// measured, and what it measured was wrong.
	Errored Outcome = "errored"
	// Inconclusive means no deciding gate answered because THE TOOLKIT could
	// not evaluate the package — an unsupported build system, an unpreparable
	// tree, a missing dependency. A package whose result records no
	// cause at all lands here too, so an unclassified case stays visible
	// instead of being absorbed into policy.
	Inconclusive Outcome = "inconclusive"
	// Skipped means no gate was run because POLICY said not to run one — a
	// configured depth of none, a package type the run excludes. It is
	// the operator's own decision reported back, not a limitation.
	Skipped Outcome = "skipped"
)

// Tally is the run's four counts, one per Outcome.
//
// It divides the third column of the earlier three-column tally: proved and
// errored are untouched and count exactly the packages they counted before.
// The invariant that column set protected is preserved — each planned package
// lands in exactly one column, and the columns sum to the number of planned
// packages (AutoupdateCheck.Reconciles).
type Tally struct {
	// Proved counts the packages whose deciding gates all passed.
	Proved int `json:"proved"`
	// Errored counts the packages with at least one failing deciding gate.
	Errored int `json:"errored"`
	// Inconclusive counts the packages the toolkit could not evaluate, plus
	// the ones whose results named no cause. Both are limitations of the
	// toolkit rather than choices of the operator.
	Inconclusive int `json:"inconclusive"`
	// Skipped counts the packages policy said not to evaluate. "Nothing was
	// said" is never folded into Proved.
	Skipped int `json:"skipped"`
}

// Total is how many planned packages the tally accounts for.
//
// Every column is summed, and that is the whole contract: a Total that forgot
// one would report a number the list above it cannot be reconciled with, which
// is the failure Reconciles exists to catch.
func (t Tally) Total() int {
	return t.Proved + t.Errored + t.Inconclusive + t.Skipped
}

// AutoupdateCheck is everything one `overlay autoupdate check` run found. It is
// the Payload behind KindAutoupdateCheck.
//
// It is assembled in full before any output is produced. A run that is
// interrupted still produces one of these; that it WAS interrupted, and how much
// of its plan it never reached, is said by the Run around it and not here —
// those two facts are true of any batch, and a payload restating them would be a
// second place for a finished run to be described as a partial one.
//
// # Everything below predates the envelope, unchanged
//
// The field names, the JSON tags and Reconciles are exactly what they were when
// this type was called Report and sat at the document root. The rename is a move
// into the payload position, not a redesign: a consumer's `.tally.proved` became
// `.payload.tally.proved` when the envelope arrived, and nothing here moved it
// again.
type AutoupdateCheck struct {
	// Scanned is every package the run looked at, in the order it looked at
	// them, whether or not an update was found. It is what makes a package
	// that is up to date distinguishable from a package that was never
	// scanned.
	Scanned []PackageResult `json:"scanned"`
	// Plan is the pending updates the run intended to validate, including the
	// ones policy excluded. Dropping those would produce a reassuring tally
	// about the easy packages and say nothing about the rest. It is also the
	// denominator the tally is reconciled against.
	Plan []PlanEntry `json:"plan"`
	// Results is what the gates answered, one row per planned package the run
	// reached. For an interrupted run it covers only the packages reached
	// before the interrupt, and NotEvaluated is how many of the rest there
	// were.
	Results []ValidationRow `json:"results"`
	// Tally is the four counts taken over Plan. It stays HERE while Complete
	// and NotEvaluated moved up, and the asymmetry is the line between the two
	// halves: this check counts four validation outcomes, a manifest run counts
	// ok and failed, and one universal tally would either lose the four or
	// invent columns the other has no answer for.
	Tally Tally `json:"tally"`
	// States counts the same rows by State, so the operator reads at once
	// how many bumps an apply could publish and how many wait on someone.
	States StateTally `json:"states"`
	// DistfilesToFetch is how many packages this run has to hold a tarball
	// for: an upper bound per package, not a download count, since a distfile
	// the host already holds is not fetched again and a package with several
	// SRC_URI entries still counts once.
	//
	// It is the ONE run-level fact that could not be recomputed from anything
	// else here. It means "the packages this run takes past the shallowest
	// depth", and the model deliberately does not know the depth ladder's
	// ordering — Depth is a string spelled the way the flag spells it, with no
	// notion of which rung is deeper. So a renderer, or a reader of the JSON
	// export, cannot derive it from Plan: the producer must carry it across or
	// the number is lost.
	//
	// It matters because it is the figure an operator decides on. Every depth
	// above the shallowest reads the new archive, so on a metered connection
	// or a laptop this is what makes the answer no.
	DistfilesToFetch int `json:"distfiles_to_fetch"`
}

// Reconciles reports whether the tally accounts for every planned package
// exactly once.
//
// The denominator is the plan, not the result list: a package that produced no
// row still had to be counted somewhere, and comparing against the rows would
// make the check pass precisely when packages went missing.
//
// An interrupted run does not reconcile, and that is the honest answer rather
// than a bug — the packages it never reached are counted in no column, and the
// envelope's Complete and NotEvaluated are what say so.
func (r AutoupdateCheck) Reconciles() bool {
	return r.Tally.Total() == len(r.Plan)
}

// PackageResult is what the run learned about one scanned package, before any
// validation is planned.
//
// A scan reports ONE condition per package — orphaned, failed, not comparable,
// or an update found — so those four are mutually exclusive by construction
// even though nothing in the type says so, and all four false means the package
// was read and is already up to date. FromCache is orthogonal to them: it
// qualifies where the upstream answer came from, not what the answer was.
type PackageResult struct {
	// Package is the full atom, category/package.
	Package string `json:"package"`
	// Type is the tier the package resolved to, "bin" or "source". It is empty
	// when the current ebuild could not be read, and empty is meaningful:
	// nobody resolved it, so nothing may be assumed from it.
	Type string `json:"type"`
	// CurrentVersion is the version the overlay holds today.
	CurrentVersion string `json:"current_version"`
	// CandidateVersion is the version found upstream. It is present even when
	// it could not be ordered against CurrentVersion, because the unusable
	// value is exactly what a reader needs to fix the parser configuration.
	CandidateVersion string `json:"candidate_version"`
	// HasUpdate reports that CandidateVersion is newer than CurrentVersion. It
	// is false whenever the two could not be compared.
	HasUpdate bool `json:"has_update"`
	// NotComparable reports that the upstream value could not be ordered
	// against the current one. It is carried apart from HasUpdate so that a
	// broken parser is never read as "up to date".
	NotComparable bool `json:"not_comparable"`
	// Orphaned reports that the package no longer has any ebuild in the
	// overlay. When set, the version fields say nothing.
	Orphaned bool `json:"orphaned"`
	// FromCache reports that the upstream version was answered from cache
	// rather than fetched, which is why the run may not reflect a bump made in
	// the last few minutes.
	FromCache bool `json:"from_cache"`
	// Error is why the scan could not answer for this package, in full and
	// exactly as it was reported. It is empty when the scan succeeded, and a
	// string rather than an error because the model carries facts and has no
	// behaviour.
	Error string `json:"error"`
	// Requirements is the state of each package this bump requires (the
	// record's `requires`), in atom order, and empty for a record without them.
	// Always a key, like every field here: an absent key could not be told from
	// an unanswered one.
	Requirements []Requirement `json:"requirements"`
	// Held is the report line of a candidate the record's min_age_days gate
	// kept back: newer than the current version, too young to take, and not
	// queued. Empty when no gate held it.
	Held string `json:"held"`
	// ManualPromotion is set when upstream offers a version outside the
	// record's series. The entry needs a maintainer to move it; it is an
	// answer, not a failed scan. Empty otherwise.
	ManualPromotion string `json:"manual_promotion"`
	// Hold reports that the record carries hold = true: the package was
	// checked report-only. With HasUpdate it is a newer upstream nobody
	// queued, which the maintainer bumps by hand.
	Hold bool `json:"hold"`
	// Fixes are the advisory ids the candidate fixes, looked up only for an
	// update nobody queued (Hold or Held). Never null: empty means none was
	// found, or the package was not asked about.
	Fixes []string `json:"fixes"`
	// Unfixed are the advisory ids that affect the current version and name no
	// fixed version. Looked up with Fixes, and never null either.
	Unfixed []string `json:"unfixed"`
	// NoAdvisorySource is true when the lookup found nothing to ask behind the
	// record's url: an empty Fixes then proves nothing.
	NoAdvisorySource bool `json:"no_advisory_source"`
}

// Requirement is one package a bump requires and whether its version is
// available yet: "present" (the overlay or ::gentoo has it), "pending" (another
// pending bump will provide it) or "missing".
type Requirement struct {
	Package string `json:"package"`
	Version string `json:"version"`
	State   string `json:"state"`
}

// PlanEntry is one pending update the run intends to validate: the bump, the
// depth it earned, and the case for that depth.
//
// The plan is what the operator approves before any gate spends time or
// bandwidth, so an entry has to carry the case for its own cost. Reason is
// never expected to be empty: an entry whose reason went missing leaves a
// number nobody can check.
type PlanEntry struct {
	// Package is the full atom, category/package.
	Package string `json:"package"`
	// CurrentVersion and CandidateVersion are the two ends of the bump. Both
	// are carried because the depth follows the distance between them, and a
	// reader checking the plan against the policy needs the two values the
	// classifier saw.
	CurrentVersion   string `json:"current_version"`
	CandidateVersion string `json:"candidate_version"`
	// Class is how far the bump moved — how the version distance was
	// classified.
	Class string `json:"class"`
	// Depth is the resolved depth, spelled the way the --depth flag and the
	// config key spell it, so a plan line can be typed back as a flag.
	Depth string `json:"depth"`
	// Reason names the input that decided the depth, in full, and quotes an
	// override's stated justification where one exists. It is never shortened
	// here; a renderer that lacks the room wraps it under the row.
	Reason string `json:"reason"`
	// Skipped marks an entry no gate will run for, because policy said so — a
	// depth of none, or a package type the run excludes. It travels with the
	// entry rather than being derived when the entry is shown, because the
	// reason has to travel with it, and because it is what separates Skipped
	// from Inconclusive in the tally.
	Skipped bool `json:"skipped"`
}

// ValidationRow is what the gates had to say about one planned package.
//
// One row per package the run reached, and each row lands in exactly one column
// of the Tally.
type ValidationRow struct {
	// Package is the full atom, category/package.
	Package string `json:"package"`
	// CandidateVersion is the version that was evaluated.
	CandidateVersion string `json:"candidate_version"`
	// Outcome is the one verdict that stands for the whole package, across
	// every gate that spoke for it.
	Outcome Outcome `json:"outcome"`
	// State is who acts next on this bump, derived from Outcome and the
	// gates' recorded causes by StateOf.
	State State `json:"state"`
	// Depth is how far validation actually got, which is not always how far it
	// was asked to go — PlanEntry.Depth is the request. Both are needed to say
	// "compile was asked for, configure is as far as it got", because an
	// outcome has to name its own reach.
	Depth string `json:"depth"`
	// Reason is why this package earned this outcome, IN FULL: the gate's own
	// reason where there is one, otherwise the reason the run reported for the
	// depth or the plan. It is never shortened, never truncated and never
	// summarized in the model — that is a rendering decision, and doing it
	// here would make it a loss of data.
	//
	// A row that produced no verdict always carries a reason: a package
	// reported without one reads as a result.
	Reason string `json:"reason"`
	// SameReasonAsPlan reports that Reason repeats the plan entry's reason
	// word for word. The run sets it; a renderer uses it to print a reason
	// once instead of twice, and a differing reason is new information
	// that gets printed. It is computed where the two strings are both
	// in hand rather than by a renderer that would have to go looking for the
	// plan entry.
	SameReasonAsPlan bool `json:"same_reason_as_plan"`
	// Notes are facts about how the outcome was reached that no gate carries,
	// such as a vendor tarball generated for this check. They are printed with
	// the row whether or not its reason is.
	Notes []string `json:"notes"`
}
