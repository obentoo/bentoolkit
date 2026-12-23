package fixer

// manifest_fixer.go implements ManifestFixer, an *agentic* counterpart to the
// sandboxed ClaudeCodeClient (claude_code.go). Where that client runs the local
// `claude` CLI tool-free (--allowedTools "") and feeds it page content on stdin,
// the fixer drives the CLI as a working agent: it is scoped to a single package
// directory (--add-dir), allowed to read/edit the ebuild, to run `pkgdev manifest` as its
// only shell command and to probe upstream with WebFetch on named hosts, and
// asked to repair a SRC_URI/manifest breakage in place. The agent's edits ARE the side effect; the function returns
// only a short human-readable summary.
//
// The authoritative success check is NOT the agent's self-report: after the fixer
// returns, the Applier re-runs its own `pkgdev manifest` step and only treats the
// apply as recovered if THAT succeeds (see runManifestWithFix in applier.go).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/common/secrets"
)

// DefaultManifestFixTimeout bounds a single agentic `claude` fix invocation. The
// fixer performs a multi-turn agentic loop (read the ebuild, inspect the upstream,
// edit, self-verify with pkgdev), so it gets a far larger budget than the
// tool-free extraction path, which passes no timeout option and therefore runs
// under DefaultClaudeCodeTimeout. The contrast names that CONSTANT rather than
// quoting its value: a number repeated here would be a second place to change
// it, and nothing would report the two had diverged.
const DefaultManifestFixTimeout = 10 * time.Minute

// manifestFixMaxTurns caps the agent's internal tool-turn loop. It bounds cost and
// guarantees termination without an external retry loop in the Applier.
const manifestFixMaxTurns = 30

// manifestFixWaitDelay bounds how long cmd.Wait blocks draining I/O after the
// context is cancelled or the process exits. The agent spawns children (pkgdev)
// that may hold the stdout pipe open past a kill of `claude`; without this bound
// Wait could hang until those children exit on their own.
const manifestFixWaitDelay = 10 * time.Second

// manifestFixAllowedTools is the tool set handed to the agent. Read/Edit/Write
// let it rewrite the ebuild; `func agentPermissionArgs` scopes all three to the
// package directory. Bash is granted for `pkgdev manifest` alone, so the agent
// can self-verify the manifest without an open shell; the rest of pkgdev
// (commit, push, mask, ...) stays out of reach, because the agent reads
// untrusted text (pkgdev's own output quoting upstream URLs, upstream pages)
// and an injected `pkgdev commit` or `pkgdev push` would publish its edit. The
// CLI checks each part of a compound command on its own, so
// `pkgdev manifest . && pkgdev push` is refused too. WebFetch — scoped there to
// the package's upstream hosts — is how it confirms a real asset name. There
// is no curl, wget, cat or ls: the
// agent reaches the network only through WebFetch's host rules. Anything
// outside this set is refused by the CLI without an interactive prompt
// (dontAsk), which keeps the run non-interactive WITHOUT resorting to
// --dangerously-skip-permissions.
var manifestFixAllowedTools = []string{
	"Read",
	"Edit",
	"Write",
	"Bash(pkgdev manifest *)",
	"WebFetch",
}

// EbuildGuidance is appended to the agent's system prompt via
// --append-system-prompt so the fix is QA-aware even in --bare mode (where plugin
// sync and CLAUDE.md auto-discovery are skipped and the /bentoo skill may not
// resolve). It is a faithful condensation of the bentoo-dev "10 critical ebuild
// gotchas" reference — the same knowledge the /bentoo skill's ebuild-editor and
// qa-checker carry — so an edit to SRC_URI / S= / MY_P* does not silently
// introduce a QA regression. Kept terse on purpose: the agent reads the real
// ebuild for specifics. It is exported so the interactive repair session
// carries the same text verbatim.
const EbuildGuidance = `You are editing a Gentoo ebuild in the Bentoo overlay. Honour these critical QA rules (the "10 gotchas"):
1. eapply_user: if you override src_prepare(), call ` + "`default`" + ` (or eapply_user explicitly) or user patches are silently dropped.
2. || die: shell commands (cp, mv, sed, rm, find, chmod, mkdir) need ` + "`|| die`" + `; EAPI 8 builtins (econf/emake/dobin) auto-die.
3. Live ebuilds (PV=9999) must have KEYWORDS="" or no KEYWORDS line.
4. S= must match the directory the tarball extracts to (e.g. S="${WORKDIR}/${MY_P}"); a mismatch fails src_configure.
5. Rename non-informative distfiles with -> (e.g. ".../${COMMIT}.tar.gz -> ${P}.tar.gz") so distfiles never collide.
6. Prebuilt binaries need QA_PREBUILT and RESTRICT="strip mirror [bindist]".
7. Copyright header is line 1; EAPI is the first non-comment, non-blank line; bump the copyright year if you touch the header.
8. This overlay uses thin-manifests: the Manifest holds only DIST entries — regenerate with ` + "`pkgdev manifest`" + `, never hand-edit.
9. In src_prepare, ` + "`default`" + ` applies the PATCHES array AND eapply_user — never loop over PATCHES manually.
10. When upstream naming/versioning differs from ${PN}/${PV}, bridge it with MY_PN/MY_P/MY_PV (e.g. MY_PV="${PV/_rc/-rc}") rather than hardcoding.
Do NOT change PN or the version (PV) encoded in the ebuild filename. Prefer the smallest edit that fixes the fetch; preserve the ebuild's existing style.`

// bentooEbuildGuidance is the name the unattended fixers build their argv
// with; it is EbuildGuidance itself, so their argv is unchanged.
const bentooEbuildGuidance = EbuildGuidance

// ManifestFixRequest carries everything the agent needs to repair a failed
// manifest step for a single package bump.
type ManifestFixRequest struct {
	// Package is the full "category/package" name (e.g. "dev-games/godot").
	Package string
	// Version is the already-normalized target PV (e.g. "4.7").
	Version string
	// PkgDir is the package directory in the overlay; it becomes the agent's cwd
	// and the sole --add-dir scope.
	PkgDir string
	// EbuildPath is the full path to the freshly-copied ebuild the agent must fix.
	EbuildPath string
	// ManifestError is the raw `pkgdev manifest` failure output (404 URL, etc.)
	// that motivates the fix.
	ManifestError string
	// DistDir is a writable temp distdir the agent can pass to
	// `pkgdev manifest --distdir` when self-verifying, so it never touches the
	// system DISTDIR.
	DistDir string
	// UpstreamURLs are the package's registry URL and FallbackURL, when the
	// caller holds a config for it. Their hosts, with the hosts of the http(s)
	// URLs in ManifestError, are the only ones the agent's WebFetch reaches.
	UpstreamURLs []string
	// Progress, when set, receives one line per tool call the agent makes and
	// per tool it was refused, as `llm-fix: <tool> <target>`. It is called
	// from a goroutine of its own and never holds up the agent: a line it is
	// too slow to take is dropped, and every line it takes is taken before the
	// call returns. A callback still blocked progressDrainGrace after the
	// agent's output ended is abandoned and gets no further line; the one call
	// already running then may finish after the call returns.
	Progress func(string)
	// LogPath, when set, is the file the agent's whole event stream is written
	// to, 0600, with every known secret masked.
	LogPath string
}

// ManifestFixResult reports the outcome of an agentic fix attempt. Summary is a
// short, human-readable description of what the agent changed (surfaced on the
// ApplyResult and in logs).
type ManifestFixResult struct {
	// Summary is the agent's one-line description of the change it made.
	Summary string
	// CostUSD is the reported spend for the invocation, when the CLI provides it.
	CostUSD float64
	// Model is the exact string this invocation passed to the CLI's --model.
	// It records what RAN, not what was configured: an empty
	// cfg.Model resolves to DefaultClaudeCodeModel and that resolved value is
	// what lands here.
	Model string
	// ModelIsAlias reports that Model is one of the CLI's aliases ("sonnet",
	// "opus") rather than a pinned identifier ("claude-opus-4-8"). It matters
	// because an alias resolves to a DIFFERENT model over time, so a record
	// that omits it implies a precision it does not have. Derived
	// from isModelAlias — the single rule shared with the registry fixer.
	ModelIsAlias bool
	// DeniedTools names the tools the CLI refused during a run that nonetheless
	// ended successfully — `WebFetch(host)` or a bare tool name, never the
	// refused call's input. A caller whose re-check then fails quotes them,
	// because a refusal is the likeliest reason the fix fell short.
	DeniedTools []string
}

// pinnedModelPrefix is the prefix every pinned Claude model identifier carries
// ("claude-opus-4-8", "claude-3-5-sonnet-20241022"). The CLI's aliases are bare
// words instead ("sonnet", "opus", "haiku"), which is what makes alias detection
// a property of the STRING rather than a lookup.
const pinnedModelPrefix = "claude-"

// isModelAlias reports whether model is one of the CLI's aliases rather than a
// pinned model identifier. It is the SINGLE rule behind the ModelIsAlias flag on
// both ManifestFixResult and RegistryFixResult and behind FormatModelUsed, so a
// stored flag and a log line rendered from the same model can never disagree.
//
// The rule: a model counts as PINNED only when it is confidently pinned — it
// carries the "claude-" prefix AND at least one digit, the version component
// every real identifier ends with. Everything else is reported as an alias.
//
// The asymmetry is deliberate. A false positive (calling a pinned id an alias)
// costs one over-cautious word in a log line. A false negative (calling an alias
// pinned) produces a record that implies more precision than it has — "opus"
// today and "opus" in six months are different models, and a record that did not
// say "alias" invites exactly the wrong conclusion when someone audits a bad
// edit months later. The second harm is the one that matters, so the predicate errs
// toward "alias".
func isModelAlias(model string) bool {
	m := strings.TrimSpace(model)
	if !strings.HasPrefix(m, pinnedModelPrefix) {
		return true
	}
	return !strings.ContainsAny(strings.TrimPrefix(m, pinnedModelPrefix), "0123456789")
}

// FormatModelUsed renders the model a fixer used as an operator-facing phrase.
// It is the library's contribution to logging and nothing more: the library
// RETURNS the string, `main` and the handlers decide to print it.
//
//	"claude-opus-4-8" -> `model "claude-opus-4-8"`
//	"opus"            -> `model alias "opus"`   (the word "alias" IS the point)
//	""                -> `model unknown`        (the fixer reported none)
//
// It derives the alias flag from isModelAlias itself instead of taking it as an
// argument, so the phrase can never contradict the ModelIsAlias flag on the
// result it was rendered from. The model string is its ONLY input, so no key,
// token or credential can reach its output.
func FormatModelUsed(model string) string {
	m := strings.TrimSpace(model)
	switch {
	case m == "":
		return "model unknown"
	case isModelAlias(m):
		return fmt.Sprintf("model alias %q", m)
	default:
		return fmt.Sprintf("model %q", m)
	}
}

// ManifestFixer is the optional capability an LLM provider may implement to repair
// an ebuild whose manifest step failed. It is intentionally separate from
// LLMProvider: only an agentic, file-editing provider (the claude-code CLI) can
// satisfy it, so the Applier discovers it by holding a ManifestFixer directly
// rather than by type-asserting every LLMProvider.
type ManifestFixer interface {
	// FixManifest drives an agent to repair the ebuild named in req so that a
	// subsequent `pkgdev manifest` succeeds. It returns a summary of the change on
	// success, or an error if the agent could not be run. A nil error does NOT by
	// itself guarantee the manifest now passes — the caller re-runs manifest to
	// confirm.
	FixManifest(ctx context.Context, req ManifestFixRequest) (ManifestFixResult, error)
}

// ClaudeCodeFixer implements ManifestFixer by driving the local `claude` CLI in
// agentic mode. It reuses the same auth/model resolution as ClaudeCodeClient but
// issues a very different invocation (scoped tools, --add-dir, many turns).
type ClaudeCodeFixer struct {
	// model is the resolved model name passed via --model.
	model string
	// apiKeyEnv is the environment variable name holding the Anthropic API key.
	// In non-bare mode it names an auth var to scrub from the child env; the
	// injected key VALUE is the pre-resolved apiKey (below), never re-read here.
	apiKeyEnv string
	// apiKey is the Anthropic API key resolved ONCE at construction via
	// secrets.Lookup(apiKeyEnv) (env → user file → system file). It drives both
	// the bare-mode decision and the child-env injection so a key present only in
	// a secrets file cannot flip bare on yet be missing from the spawned CLI. It
	// is injected solely via the child env in bare mode and never appears in
	// argv, logs, or returned errors.
	apiKey string
	// bareMode mirrors ClaudeCodeClient.bareMode: when true the CLI runs with
	// --bare and the API key is injected via the child environment.
	bareMode bool
	// maxBudgetUSD, when > 0, is passed as --max-budget-usd to cap spend.
	maxBudgetUSD float64
	// timeout bounds a single agentic invocation. Defaults to
	// DefaultManifestFixTimeout.
	timeout time.Duration
	// execCommand creates the *exec.Cmd bound to a context. Defaults to
	// exec.CommandContext and is injectable for testing.
	execCommand func(ctx context.Context, name string, arg ...string) *exec.Cmd
	// log receives the fixer's diagnostics; read it through logger().
	log *slog.Logger
	// authLatch fails every call after the first one the CLI refused for want
	// of a login, without spawning it again.
	authLatch llm.ClaudeAuthLatch

	// account is the kyomei-served Claude account, nil when the integration is
	// off; see llm.KyomeiAccount.
	account *llm.KyomeiAccount
}

// logger returns the fixer's logger, or a discarding one when none
// was set.
func (f *ClaudeCodeFixer) logger() *slog.Logger {
	return logging.OrDiscard(f.log)
}

// Compile-time assertion that ClaudeCodeFixer satisfies the capability.
var _ ManifestFixer = (*ClaudeCodeFixer)(nil)

// ClaudeCodeFixerOption configures a ClaudeCodeFixer.
type ClaudeCodeFixerOption func(*ClaudeCodeFixer)

// WithFixerLogger sets the logger the fixer reports its diagnostics
// to. Nil keeps the default, which discards them.
func WithFixerLogger(l *slog.Logger) ClaudeCodeFixerOption {
	return func(f *ClaudeCodeFixer) {
		f.log = logging.OrDiscard(l)
	}
}

// WithFixerExecCommand overrides the context-aware exec.Command factory used to
// spawn `claude`. Mirrors exec.CommandContext so injected commands also observe
// context cancellation. Intended for tests (scripted seam).
func WithFixerExecCommand(fn func(ctx context.Context, name string, arg ...string) *exec.Cmd) ClaudeCodeFixerOption {
	return func(f *ClaudeCodeFixer) {
		f.execCommand = fn
	}
}

// WithFixerTimeout overrides the per-invocation timeout. A non-positive duration
// is ignored so the default (DefaultManifestFixTimeout) remains in effect.
func WithFixerTimeout(d time.Duration) ClaudeCodeFixerOption {
	return func(f *ClaudeCodeFixer) {
		if d > 0 {
			f.timeout = d
		}
	}
}

// NewClaudeCodeFixer constructs a ClaudeCodeFixer from configuration. Like
// NewClaudeCodeClient it requires the `claude` CLI on PATH (returns
// ErrClaudeCodeUnavailable otherwise) and resolves the model (defaulting to
// sonnet) and the bare/auth mode from cfg.
func NewClaudeCodeFixer(cfg llm.LLMConfig, opts ...ClaudeCodeFixerOption) (*ClaudeCodeFixer, error) {
	if !claudeAvailable() {
		return nil, llm.ErrClaudeCodeUnavailable
	}

	// Resolve the API key EXACTLY ONCE through the unified secrets chain (env →
	// user file → system file). This single value drives BOTH the bare-mode
	// decision and the child-env injection below, so a key present only in a
	// secrets file cannot flip bare on while the agentic `claude` is spawned
	// without a credential. A present-but-unreadable secrets file surfaces as
	// secrets.ErrUnreadable rather than silently degrading to an unauthenticated
	// run.
	//
	// An EMPTY api_key_env means no credential was requested at all — the
	// subscription shape. Skip the chain rather than resolving the empty name,
	// which would consult the secrets file and turn an unreadable one into a
	// spurious constructor failure (see NewClaudeCodeClient for the full note).
	var key string
	if cfg.APIKeyEnv != "" {
		resolved, _, err := secrets.Lookup(cfg.APIKeyEnv)
		if err != nil {
			return nil, err
		}
		key = resolved
	}

	model := cfg.Model
	if model == "" {
		model = llm.DefaultClaudeCodeModel
	}

	f := &ClaudeCodeFixer{
		model:        model,
		apiKeyEnv:    cfg.APIKeyEnv,
		apiKey:       key,
		bareMode:     llm.ResolveBare(cfg, key),
		account:      llm.NewKyomeiAccount(cfg.Kyomei),
		maxBudgetUSD: cfg.MaxBudgetUSD,
		timeout:      DefaultManifestFixTimeout,
		execCommand:  exec.CommandContext,
	}

	for _, opt := range opts {
		opt(f)
	}

	return f, nil
}

// manifestFixHosts are the hosts the agent's WebFetch reaches for req: those of
// the package's registry entry and of the URLs pkgdev printed. log receives the
// rejected ones; the instruction passes nil, so each is logged once.
func manifestFixHosts(log *slog.Logger, req ManifestFixRequest) []string {
	urls := append(append([]string(nil), req.UpstreamURLs...), llm.UpstreamURLsIn(req.ManifestError)...)
	return llm.UpstreamHosts(log, req.Package, urls...)
}

// fetchHostsNote states the WebFetch grant to the agent. A refused call costs a
// turn, and an agent that finds out by refusal stops early.
func fetchHostsNote(hosts []string) string {
	return "WebFetch reaches only these hosts: " + strings.Join(hosts, ", ")
}

// buildFixArgs assembles the agentic CLI argument vector. The instruction is the
// value of -p; the per-package facts (paths, error) travel inside the instruction
// because they are bentoo-generated text, not untrusted page content. The agent is
// scoped to req.PkgDir via --add-dir and the permission block of
// `func agentPermissionArgs`: manifestFixAllowedTools with Read/Edit confined to
// that directory, and WebFetch to the package's upstream hosts plus GitHub. A
// PkgDir the rules cannot carry safely is an error, and nothing is spawned.
func (f *ClaudeCodeFixer) buildFixArgs(instruction string, req ManifestFixRequest) ([]string, error) {
	perms, err := llm.AgentPermissionArgs(llm.AgentPermissions{
		Agent: "manifest fixer",
		Dir:   req.PkgDir,
		Tools: manifestFixAllowedTools,
		Hosts: manifestFixHosts(f.logger(), req),
	})
	if err != nil {
		return nil, fmt.Errorf("manifest fixer for %s: %w", req.Package, err)
	}
	args := []string{
		"-p", instruction,
	}
	args = append(args, streamOutputArgs...)
	args = append(args, "--add-dir", req.PkgDir)
	args = append(args, perms...)
	args = append(args,
		"--append-system-prompt", bentooEbuildGuidance,
		"--max-turns", strconv.Itoa(manifestFixMaxTurns),
		"--model", f.model,
	)
	if f.bareMode {
		args = append(args, "--bare")
	}
	if f.maxBudgetUSD > 0 {
		args = append(args, "--max-budget-usd", strconv.FormatFloat(f.maxBudgetUSD, 'f', -1, 64))
	}
	return args, nil
}

// manifestErrorBudget bounds how much of the raw `pkgdev manifest` failure output
// is embedded into the agent's -p instruction. The output can balloon to many
// megabytes: wget's progress bar emits one dot per ~1KB of a distfile, so a
// multi-hundred-MB download dumps hundreds of thousands of progress lines. Since
// the instruction travels as a SINGLE argv element, a bloated error exceeds Linux's
// MAX_ARG_STRLEN (128 KiB per argument) and execve fails with E2BIG ("argument list
// too long") before the agent ever starts. The actionable diagnostic — the failing
// URI and the final "failed fetching" lines — lives at the head and tail, so we
// keep both ends and elide the noisy middle.
const manifestErrorBudget = 16 * 1024

// diagnosticsBudget bounds how much of any single captured diagnostic stream
// (the envelope result, the child's stderr, or — on a parse failure — its raw
// stdout) is embedded into a fixer error. Unlike the instruction path
// (manifestErrorBudget, which guards execve's MAX_ARG_STRLEN because the
// instruction travels as one argv element), these strings land in logs rather
// than argv, so E2BIG does not apply — but log bloat from a chatty agent run
// does. A few KiB per stream keeps the failure legible without flooding the log.
const diagnosticsBudget = 4 * 1024

// truncateMiddle bounds s to roughly budget bytes, preserving the head and tail
// and replacing the elided middle with a marker that names label and the elided
// byte count. It returns s unchanged when already within budget, and trims any
// partial UTF-8 runes left at the cut boundaries so the result is always valid
// UTF-8.
func truncateMiddle(s string, budget int, label string) string {
	if len(s) <= budget {
		return s
	}
	head := budget / 2
	tail := budget - head
	elided := len(s) - head - tail
	return strings.ToValidUTF8(s[:head], "") + elisionMarker(label, elided) + strings.ToValidUTF8(s[len(s)-tail:], "")
}

// elisionMarker is the line truncateMiddle puts where it elided n bytes.
func elisionMarker(label string, n int) string {
	return fmt.Sprintf("\n...[%s truncated: %d bytes elided]...\n", label, n)
}

// truncateManifestError bounds s to roughly manifestErrorBudget bytes, preserving
// the head and tail (where the failing URL and final error lines live) and
// replacing the elided middle with a marker. It returns s unchanged when already
// within budget, and trims any partial UTF-8 runes left at the cut boundaries so
// the result is always valid UTF-8.
func truncateManifestError(s string) string {
	return truncateMiddle(s, manifestErrorBudget, "manifest output")
}

// truncateDiagnostic bounds a captured diagnostic stream to diagnosticsBudget,
// mirroring truncateManifestError's head+tail+marker discipline at the smaller
// log-oriented budget. Used for the result/stderr/stdout embedded in fixer errors.
func truncateDiagnostic(s string) string {
	return truncateMiddle(s, diagnosticsBudget, "diagnostic")
}

// buildManifestFixInstruction renders the static-but-parameterized instruction
// handed to the agent in -p. It states the goal (make `pkgdev manifest` pass), the
// package facts, the failure output, and the guardrails (preserve PN/PV; don't
// invent URLs; verify the real upstream release path; finish with a one-line
// summary).
//
// The BUILD fixer (build_fixer.go) owns buildFixInstruction — "build" there
// names the failing gate, not the verb — so the manifest one is spelled out.
func buildManifestFixInstruction(req ManifestFixRequest) string {
	var sb strings.Builder
	sb.WriteString("You are fixing a Gentoo ebuild whose manifest generation failed during an automated version bump. ")
	sb.WriteString("Your goal: edit the ebuild so that `pkgdev manifest --distdir ")
	sb.WriteString(req.DistDir)
	sb.WriteString("` (run from the package directory) completes WITHOUT error.\n\n")

	sb.WriteString("Package: ")
	sb.WriteString(req.Package)
	sb.WriteString("\nTarget version (PV): ")
	sb.WriteString(req.Version)
	sb.WriteString("\nEbuild to fix: ")
	sb.WriteString(req.EbuildPath)
	sb.WriteString("\n\nThe manifest step failed with:\n")
	sb.WriteString(truncateManifestError(req.ManifestError))
	sb.WriteString("\n\nGuidelines:\n")
	sb.WriteString("- The most common cause is a SRC_URI whose path/naming convention changed between upstream versions ")
	sb.WriteString("(e.g. a '-stable' suffix, a renamed release asset, or a moved download host).\n")
	sb.WriteString("- Do NOT change PN or the version (PV) in the ebuild filename.\n")
	sb.WriteString("- Do NOT invent download URLs. Determine the correct one from the upstream release page/assets ")
	sb.WriteString("(you may fetch upstream release listings with WebFetch to confirm the real asset name).\n")
	sb.WriteString("- ")
	sb.WriteString(fetchHostsNote(manifestFixHosts(nil, req)))
	sb.WriteString(".\n")
	sb.WriteString("- Prefer minimal edits (SRC_URI and any helper variables that feed it, e.g. MY_PV/MY_P), ")
	sb.WriteString("but you may edit other parts of the ebuild if the upstream change requires it.\n")
	sb.WriteString("- If the `/bentoo` skill is available in this session, you may use it for ebuild edits and QA; ")
	sb.WriteString("otherwise edit the ebuild directly with the Read/Edit/Write tools. Either way, follow the ebuild QA rules in the system prompt.\n")
	sb.WriteString("- After editing, verify by running `pkgdev manifest --distdir ")
	sb.WriteString(req.DistDir)
	sb.WriteString("` and iterate until it succeeds.\n")
	sb.WriteString("- Bash runs one command only, `pkgdev manifest ...`, by itself and in the package directory you start in: ")
	sb.WriteString("a joined command line, a directory change or any other program is refused. Look at files with Read.\n")
	sb.WriteString("- When done, respond with ONLY a single short line describing what you changed (no prose, no markdown).")
	return sb.String()
}

// exitCodeString renders a process exit status for an error message by
// extracting the numeric code from an *exec.ExitError (errors.As +
// ExitCode). Both call sites sit behind the claudeExitedNonZero outcome, which
// classifyClaudeFailure returns only where couldNotStart was already false —
// so an ExitError is guaranteed present by the time
// this runs. The fallback keeps the cause text visible anyway rather than
// trusting that guarantee with a blank.
func exitCodeString(runErr error) string {
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		return strconv.Itoa(exitErr.ExitCode())
	}
	return fmt.Sprintf("%v", runErr)
}

// formatFixerError builds the single, bounded error returned by every terminal
// failure path of FixManifest, so each failure carries a consistent, complete set
// of signals (one branch once forgot one and printed an empty
// "claude fixer failed (success): "). classifyClaudeFailure decides the first
// three cases; this function only supplies the fixer's words, and every sentence
// says "claude fixer" because it speaks for the fixers. In precedence order:
//
//   - ctxErr (cancelled or deadline elapsed), over any exit-code framing;
//   - a run error with no *exec.ExitError: the process could not start, so there
//     is no exit code to print ("could not start: <cause>");
//   - a non-zero exit with a self-reported success envelope, as an explicit
//     contradiction ("exited N but reported success"), never an empty tail;
//   - a generic non-zero exit, with the parsed subtype when available;
//   - an explicit error envelope (is_error) with its subtype;
//   - a parse failure (stdout without a result envelope).
//
// It then appends, each bounded by truncateDiagnostic, the envelope errors, the
// result, the stderr and, on a parse failure, the stdout as the caller kept it
// (masked, for a stream agent). It wraps ErrLLMRequestFailed; no key is input.
func formatFixerError(ctxErr, runErr error, env llm.ClaudeCodeEnvelope, jsonErr error, stdout, stderr string) error {
	var sb strings.Builder

	// One classification, consulted once, so the branches below choose only their
	// wording. claudeRanToCompletion — both errors nil — reaches neither of the
	// three cases that name it and falls through to the envelope/parse cases,
	// which is where a zero exit with a bad answer belongs.
	outcome := llm.ClassifyClaudeFailure(ctxErr, runErr)

	// A CLI that ran but has no usable login gets its own sentence and nothing
	// else: the exit framing ("exit 1 (subtype=success)") and the tail would
	// bury the one cause whose remedy is outside bentoo. A run cut short or
	// never started cannot have reported a login problem.
	if outcome != llm.ClaudeCutShort && outcome != llm.ClaudeCouldNotStart {
		if reason, ok := llm.ClaudeAuthFailure(env, stderr); ok {
			return llm.NotAuthenticatedError(reason)
		}
	}

	switch {
	case outcome == llm.ClaudeCutShort:
		// Cancellation or deadline takes precedence over exit framing.
		fmt.Fprintf(&sb, "claude fixer aborted: %v", ctxErr)
	case outcome == llm.ClaudeCouldNotStart:
		// The process never ran, so there is no exit code to print.
		// Rendering the raw error where a number was promised produced the
		// measured garble "failed: exit chdir …: no such file or directory" — an
		// operator reads that as a corrupted exit code, not as what it was. The
		// cause text stays visible; only the framing changes. It sits above the
		// contradiction case because a command that never started cannot have
		// reported anything: an envelope here would be stale bytes.
		fmt.Fprintf(&sb, "claude fixer could not start: %v", runErr)
	case outcome == llm.ClaudeExitedNonZero && jsonErr == nil && !env.IsError && env.Subtype == "success":
		// Non-zero exit but a self-reported success envelope.
		fmt.Fprintf(&sb, "claude fixer exited %s but reported success (subtype=%s)",
			exitCodeString(runErr), env.Subtype)
	case outcome == llm.ClaudeExitedNonZero:
		// Generic non-zero exit (envelope may or may not have parsed).
		fmt.Fprintf(&sb, "claude fixer failed: exit %s", exitCodeString(runErr))
		if jsonErr == nil && env.Subtype != "" {
			fmt.Fprintf(&sb, " (subtype=%s)", env.Subtype)
		}
	case env.IsError:
		// Explicit error envelope on a zero exit.
		fmt.Fprintf(&sb, "claude fixer reported error (subtype=%s)", env.Subtype)
	default:
		// Zero exit but stdout did not parse as JSON.
		sb.WriteString("claude fixer emitted non-JSON output")
	}

	if jsonErr != nil {
		fmt.Fprintf(&sb, ": parse error: %v", jsonErr)
	}
	if len(env.Errors) > 0 {
		sb.WriteString("; errors: ")
		sb.WriteString(strings.Join(env.Errors, "; "))
	}
	// The tools the CLI refused, by name — never by input. A refusal is the
	// likeliest reason a scoped agent stopped short, and nothing retries with
	// more: the operator widens nothing either, because no setting exists that
	// could.
	if labels := llm.RefusedToolLabels(env.PermissionDenials); len(labels) > 0 {
		sb.WriteString("; refused tools: ")
		sb.WriteString(strings.Join(labels, ", "))
	}
	if r := strings.TrimSpace(env.Result); r != "" {
		sb.WriteString("\nresult: ")
		sb.WriteString(truncateDiagnostic(r))
	}
	if s := strings.TrimSpace(stderr); s != "" {
		sb.WriteString("\nstderr: ")
		sb.WriteString(truncateDiagnostic(s))
	}
	// On a parse failure the raw stdout is the one artifact needed to see what the
	// CLI actually printed.
	if jsonErr != nil && strings.TrimSpace(stdout) != "" {
		sb.WriteString("\nstdout: ")
		sb.WriteString(truncateDiagnostic(stdout))
	}

	return fmt.Errorf("%w: %s", llm.ErrLLMRequestFailed, sb.String())
}

// FixManifest drives the agentic `claude` CLI to repair the ebuild in req. It
// builds a scoped, non-interactive invocation (cwd = req.PkgDir, --add-dir
// req.PkgDir, narrow tool allowlist), runs it under the configured timeout/budget,
// and returns the agent's one-line summary. The API key is injected only via the
// child environment in bare mode and never appears in argv or returned errors.
func (f *ClaudeCodeFixer) FixManifest(ctx context.Context, req ManifestFixRequest) (ManifestFixResult, error) {
	// A CLI already known to have no login is not started again.
	if err := f.authLatch.Err(); err != nil {
		return ManifestFixResult{}, err
	}

	// The account kyomei serves, delivered on the first call; "" when the
	// integration is off and the inherited login stands.
	claudeDir, err := f.account.ConfigDir(ctx)
	if err != nil {
		return ManifestFixResult{}, f.authLatch.Observe(err)
	}

	// Derive the per-call deadline from the caller's context so a cancelled parent
	// (SIGINT/deadline, threaded in from the Applier) kills the in-flight `claude`
	// process. Callers always supply a non-nil context (Apply passes the context it was given).
	runCtx, cancel := context.WithTimeout(ctx, f.timeout)
	defer cancel()

	instruction := buildManifestFixInstruction(req)
	args, err := f.buildFixArgs(instruction, req)
	if err != nil {
		return ManifestFixResult{}, err
	}

	cmd := f.execCommand(runCtx, "claude", args...)
	// cwd = the package directory so the agent's relative paths and pkgdev runs
	// resolve against the package it is repairing.
	cmd.Dir = req.PkgDir

	// Bound post-cancellation cleanup. The agent spawns its own children (pkgdev)
	// that can outlive a SIGKILL of `claude` while still holding the stdout
	// pipe open, which would block cmd.Wait() far past the timeout. WaitDelay makes
	// the runtime force-close the inherited pipes (and kill the process if still
	// running) a bounded time after the context is cancelled or the process exits,
	// so FixManifest always returns within timeout + manifestFixWaitDelay +
	// progressDrainGrace: the progress callback never blocks the output copy.
	cmd.WaitDelay = manifestFixWaitDelay

	// The child environment is the agent allow-list (childEnv), plus what pkgdev
	// needs and no other agent gets: the parent's PORTAGE_* and exactly one
	// DISTDIR, the writable one this request computed. Bare injects
	// the API key solely via env (never argv/logs); non-bare carries none, so the
	// CLI uses its logged-in session.
	cmd.Env = llm.ChildEnv(f.bareMode, f.apiKeyEnv, f.apiKey, llm.AgentEnvExtra{Portage: true, DistDir: req.DistDir, ClaudeConfigDir: claudeDir})

	run := runAgentStream(cmd, agentStreamSpec{
		stage:    StageManifestFix,
		progress: req.Progress,
		logPath:  req.LogPath,
		apiKey:   f.apiKey,
		pkg:      req.Package,
		log:      f.logger(),
	})
	env := run.env

	// Every terminal failure funnels through formatFixerError so each carries the
	// full, bounded set of signals (exit code or cancellation cause, subtype,
	// result, stderr, and the stream on a parse failure). runCtx.Err() captures both a timeout (DeadlineExceeded)
	// and a parent cancellation (Canceled), since runCtx derives from ctx.
	if run.runErr != nil || run.parseErr != nil || env.IsError {
		// The model record travels on the FAILURE path too: it records what
		// was invoked, and an invocation that failed still spent a model call and
		// may have left a half-finished edit behind.
		return ManifestFixResult{
			Model:        f.model,
			ModelIsAlias: isModelAlias(f.model),
		}, f.authLatch.Observe(formatFixerError(runCtx.Err(), run.runErr, env, run.parseErr, run.stdout, run.stderr))
	}

	return ManifestFixResult{
		Summary:      strings.TrimSpace(env.Result),
		CostUSD:      env.TotalCostUSD,
		Model:        f.model,
		ModelIsAlias: isModelAlias(f.model),
		DeniedTools:  llm.RefusedToolLabels(env.PermissionDenials),
	}, nil
}

// lookPath is the seam used to detect the `claude` binary. It defaults to
// exec.LookPath and is overridable in tests so construction is deterministic
// regardless of the host PATH.
var lookPath = exec.LookPath

// claudeAvailable reports whether the `claude` CLI is resolvable on PATH.
func claudeAvailable() bool {
	_, err := lookPath("claude")
	return err == nil
}
