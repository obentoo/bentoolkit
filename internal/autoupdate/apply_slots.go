package autoupdate

import (
	"context"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// DefaultApplyBuildConcurrency bounds how many packages of one batch — an
// `--apply all` or a `--check --llm` validation — run their build gates at
// once. The rest of each package — fetch, `pkgdev manifest`, staging, the
// static gates — keeps the full --concurrency pool; only the build is
// narrowed, because concurrent builds contend for CPU and for space under
// PORTAGE_TMPDIR (60 MB measured for one gst configure). One, by the
// maintainer's decision of 2026-12-09: a build owns the machine, while the
// downloads around it overlap. autoupdate.build.concurrency raises it.
const DefaultApplyBuildConcurrency = 1

// DefaultApplyLLMConcurrency bounds how many LLM agents (manifest fixer, build
// fixer, bump reviewer) one Applier runs at once. Each agent is a long-lived
// claude child with its own token budget, so a pool of --concurrency of them
// would spend the budget and the provider's rate limit many times over.
const DefaultApplyLLMConcurrency = 2

// applySlots are the per-stage limits an Applier enforces inside Apply, so a
// batch can run every package concurrently and still hold the expensive stages
// to fewer. A nil channel means unbounded, which is what an Applier built as a
// struct literal in a test gets.
type applySlots struct {
	// build bounds the build gates selected by the depth policy.
	build chan struct{}
	// llm bounds the LLM agents.
	llm chan struct{}
	// manifest bounds the manifest runs downloading distfiles; the sweepers
	// an Applier builds share it (manifest_limits.go).
	manifest chan struct{}
	// qa bounds the pkgcheck scans (validate.DefaultQAConcurrency, or
	// autoupdate.qa.concurrency).
	qa chan struct{}
}

func newApplySlots(build, llm, manifest, qa int) applySlots {
	return applySlots{
		build:    make(chan struct{}, max(build, 1)),
		llm:      make(chan struct{}, max(llm, 1)),
		manifest: make(chan struct{}, max(manifest, 1)),
		qa:       make(chan struct{}, max(qa, 1)),
	}
}

// WithApplierBuildConcurrency sets how many applies may run their build gates
// at once (default DefaultApplyBuildConcurrency; values below 1 mean 1).
func WithApplierBuildConcurrency(n int) ApplierOption {
	return func(a *Applier) { a.buildLimit = n }
}

// WithApplierLLMConcurrency sets how many LLM agents may run at once (default
// DefaultApplyLLMConcurrency; values below 1 mean 1).
func WithApplierLLMConcurrency(n int) ApplierOption {
	return func(a *Applier) { a.llmLimit = n }
}

// WithApplierQAConcurrency sets how many pkgcheck scans may run at once
// (default validate.DefaultQAConcurrency; values below 1 mean 1).
func WithApplierQAConcurrency(n int) ApplierOption {
	return func(a *Applier) { a.qaLimit = n }
}

// QAConcurrency reports how many pkgcheck scans this Applier runs at once. The
// command reads it to prove autoupdate.qa.concurrency reached the Applier.
func (a *Applier) QAConcurrency() int { return cap(a.slots.qa) }

// withSlot runs fn while holding one slot of slots. A free slot is taken at
// once, even on a done ctx, so an uncontended stage behaves exactly as it did
// unbounded and fn's own cancellation handling still decides. Only the wait for
// a busy slot gives up when ctx ends: fn never runs and ctx's error is returned
// with T's zero value. A nil slots runs fn at once.
func withSlot[T any](ctx context.Context, slots chan struct{}, fn func() (T, error)) (T, error) {
	if slots != nil {
		select {
		case slots <- struct{}{}:
		default:
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				var zero T
				return zero, ctx.Err()
			}
		}
		defer func() { <-slots }()
	}
	return fn()
}

// runBuildGatesInBuildSlot runs the build gates holding a build slot, but only
// at a depth that starts a build: below it runBuildGates returns at once, and
// taking a slot there would make cheap bumps queue behind real builds. Apply and
// Validate both come through here, so a parallel check builds under the same
// bound as a parallel apply.
func (a *Applier) runBuildGatesInBuildSlot(ctx context.Context, cand candidatePaths, pkg, version string, depth validate.DepthDecision, result *ApplyResult) ([]validate.GateResult, error) {
	run := func() ([]validate.GateResult, error) {
		return a.runBuildGates(ctx, cand, pkg, version, depth, result)
	}
	if !cand.staged || !RequiresBuildSlot(depth.Depth) {
		return run()
	}
	return withSlot(ctx, a.slots.build, run)
}
