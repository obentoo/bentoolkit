package llm

import (
	"errors"
	"fmt"
	"log/slog"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/secrets"
)

// claudeDetailMax bounds, in runes, each piece of the CLI's own text quoted in
// a log record or an error: the end of stderr, or the envelope's words.
const claudeDetailMax = 300

// ansiEscapeRe is a terminal escape sequence: CSI ("ESC [ ... letter") or OSC
// ("ESC ] ... BEL").
var ansiEscapeRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07]*\x07`)

// namedCredentialRe is a credential by its name: an assignment or a header
// whose name says key, token, secret, password or authorization, and its
// value, quoted or not.
var namedCredentialRe = regexp.MustCompile(`(?i)\b([A-Za-z0-9_-]*(?:key|token|secret|passw(?:or)?d|authorization)[A-Za-z0-9_-]*)(\s*[=:]\s*)(?:bearer\s+)?(?:"[^"]*"|'[^']*'|\S+)`)

// bearerRe is a bearer credential not caught by its header name.
var bearerRe = regexp.MustCompile(`(?i)\b(bearer\s+)\S+`)

// tokenShapeRe is a credential by its shape, wherever it appears: Anthropic
// keys and OAuth tokens, and GitHub tokens.
var tokenShapeRe = regexp.MustCompile(`\b(?:sk-ant-[A-Za-z0-9_-]+|gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})`)

// sanitizeCLIText makes text the `claude` CLI printed safe and small enough for
// one log attribute or one error: every value of known is masked, then
// anything named or shaped like a credential; terminal escapes and control
// characters go, whitespace folds to single spaces, and only the last
// claudeDetailMax runes are kept, behind an ellipsis when the text was cut.
// The end is kept because a CLI states its failure last.
func sanitizeCLIText(text string, known []string) string {
	for _, v := range known {
		if strings.TrimSpace(v) != "" {
			text = secrets.Scrub(text, v)
		}
	}
	text = ansiEscapeRe.ReplaceAllString(text, "")
	text = strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t' || r == '\r':
			return ' '
		case r < 0x20 || r == 0x7f:
			return -1
		}
		return r
	}, text)
	text = namedCredentialRe.ReplaceAllString(text, "${1}${2}***")
	text = bearerRe.ReplaceAllString(text, "${1}***")
	text = tokenShapeRe.ReplaceAllString(text, "***")
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > claudeDetailMax {
		text = "…" + string(r[len(r)-claudeDetailMax:])
	}
	return text
}

// claudeExitDiagnosis is what one `claude` invocation that exited non-zero
// said about itself, already sanitized: the material of its log record and of
// the error the caller reports.
type claudeExitDiagnosis struct {
	// exitCode is the process's status, -1 when it has none to report.
	exitCode int
	// stderrTail is the end of stderr, "" when it wrote nothing.
	stderrTail string
	// said is the envelope's own account: its errors, else its result.
	said string
	// authReason is the CLI's line saying it has no usable login, "" when the
	// failure is not recognisably one.
	authReason string
}

// diagnoseClaudeExit reads a failed invocation. known lists secret values the
// client holds, masked wherever they appear.
func diagnoseClaudeExit(runErr error, env ClaudeCodeEnvelope, stderr string, known []string) claudeExitDiagnosis {
	d := claudeExitDiagnosis{exitCode: -1, stderrTail: sanitizeCLIText(stderr, known)}
	var exit *exec.ExitError
	if errors.As(runErr, &exit) {
		d.exitCode = exit.ExitCode()
	}
	if said := strings.Join(env.Errors, "; "); said != "" {
		d.said = sanitizeCLIText(said, known)
	} else {
		d.said = sanitizeCLIText(env.Result, known)
	}
	if reason, ok := ClaudeAuthFailure(env, stderr); ok {
		d.authReason = sanitizeCLIText(reason, known)
	}
	return d
}

// logClaudeInvocation records one finished invocation. An ordinary call is an
// INFO event with its outcome and duration. One that exited non-zero is a
// WARN, because the run it served degraded, and carries what explains it: the
// exit code, the end of stderr, the envelope's words, and for a missing login
// that fact and its remedy. It never carries argv, the environment or a key.
func logClaudeInvocation(log *slog.Logger, outcome claudeFailure, elapsed time.Duration, d *claudeExitDiagnosis) {
	if outcome != ClaudeExitedNonZero || d == nil {
		log.Info("claude CLI invocation finished", "outcome", outcome.String(), "elapsed", elapsed)
		return
	}
	attrs := []any{"outcome", outcome.String(), "elapsed", elapsed, "exit_code", d.exitCode}
	if d.stderrTail != "" {
		attrs = append(attrs, "stderr_tail", d.stderrTail)
	}
	if d.said != "" {
		attrs = append(attrs, "cli_said", d.said)
	}
	if d.authReason != "" {
		attrs = append(attrs, "auth_failure", true, "auth_reason", d.authReason, "remedy", claudeAuthRemedy)
	}
	log.Warn("claude CLI invocation finished", attrs...)
}

// exitedNonZeroError is the error for an invocation that ran and exited with
// a status. envelope reports whether stdout parsed as the CLI's JSON reply.
//
// A missing login outranks the exit framing: "exit 1 (success)" hides the one
// cause whose remedy is not in bentoo at all. Every other message names the
// status (runErr is "exit status N") and prefers the envelope's own account,
// its errors or else its result, over the end of stderr: an envelope with
// subtype "success" and the cause only in result used to read
// "failed (success): " and nothing more.
func (c *ClaudeCodeClient) exitedNonZeroError(runErr error, env ClaudeCodeEnvelope, envelope bool, diag claudeExitDiagnosis) error {
	if diag.authReason != "" {
		return withClaudeOutcome(c.authLatch.Observe(NotAuthenticatedError(diag.authReason)), ErrClaudeExitedNonZero)
	}
	if envelope && (len(env.Errors) > 0 || env.Subtype != "") {
		said := diag.said
		if said == "" {
			said = diag.stderrTail
		}
		if said == "" {
			return withClaudeOutcome(fmt.Errorf("%w: claude CLI failed (%s): %w", ErrLLMRequestFailed, env.Subtype, runErr), ErrClaudeExitedNonZero)
		}
		return withClaudeOutcome(fmt.Errorf("%w: claude CLI failed (%s): %w: %s", ErrLLMRequestFailed, env.Subtype, runErr, said), ErrClaudeExitedNonZero)
	}
	if diag.stderrTail != "" {
		return withClaudeOutcome(fmt.Errorf("%w: claude CLI failed: %w: %s", ErrLLMRequestFailed, runErr, diag.stderrTail), ErrClaudeExitedNonZero)
	}
	return withClaudeOutcome(fmt.Errorf("%w: claude CLI failed: %w", ErrLLMRequestFailed, runErr), ErrClaudeExitedNonZero)
}
