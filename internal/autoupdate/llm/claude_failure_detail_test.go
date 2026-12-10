package llm

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// invocationLines keeps the captured records of the invocation's own line.
func invocationLines(lines []string) []string {
	var out []string
	for _, l := range lines {
		if strings.HasPrefix(l, "claude CLI invocation finished") {
			out = append(out, l)
		}
	}
	return out
}

// TestRun_ANonZeroExitSaysItsCodeAndStderr: a review that failed in three
// seconds told the maintainer only "exited non-zero". The invocation's record
// is now a WARN carrying the exit code and what the CLI wrote on stderr, and
// the error carries both too.
func TestRun_ANonZeroExitSaysItsCodeAndStderr(t *testing.T) {
	warn := captureWarnLogs(t)
	info := captureInfoLogs(t)
	seam, _ := scriptedSeam(`echo "error: unknown option '--json-schema'" >&2; exit 7`)
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam),
		WithClaudeCodeLogger(slog.New(slog.NewMultiHandler(captureHandler{lc: info}, captureHandler{lc: warn}))), WithClaudeCodeTimeout(30*time.Second))

	_, err := c.run(t.Context(), "instr", []byte("content"), "")
	if !errors.Is(err, ErrClaudeExitedNonZero) {
		t.Fatalf("err = %v, want ErrClaudeExitedNonZero", err)
	}
	if want := "LLM API request failed: claude CLI failed: exit status 7: error: unknown option '--json-schema'"; err.Error() != want {
		t.Errorf("err = %q\nwant  %q", err.Error(), want)
	}
	got := invocationLines(warn.all())
	if len(got) != 1 {
		t.Fatalf("WARN records of the invocation = %q, want exactly one", warn.all())
	}
	for _, want := range []string{`outcome="exited-non-zero"`, "exit_code=7", `stderr_tail="error: unknown option '--json-schema'"`, "elapsed="} {
		if !strings.Contains(got[0], want) {
			t.Errorf("record %q lacks %s", got[0], want)
		}
	}
	if strings.Contains(got[0], "auth_failure") {
		t.Errorf("record %q calls a bad flag a login failure", got[0])
	}
	if n := len(invocationLines(info.all())); n != 0 {
		t.Errorf("a failed invocation was also recorded at INFO %d time(s)", n)
	}
}

// TestRun_ASuccessStaysAtInfoWithoutAnExitCode: the ordinary call is an event,
// not a degradation.
func TestRun_ASuccessStaysAtInfoWithoutAnExitCode(t *testing.T) {
	lines, log := captureRunLogs(t)
	seam, _ := scriptedSeam(`echo noise >&2; printf '%s' '{"type":"result","is_error":false,"result":"ok"}'`)
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam), WithClaudeCodeLogger(log), WithClaudeCodeTimeout(30*time.Second))
	if _, err := c.run(t.Context(), "instr", []byte("content"), ""); err != nil {
		t.Fatal(err)
	}
	got := invocationLines(lines())
	if len(got) != 1 || strings.Contains(got[0], "exit_code") || strings.Contains(got[0], "stderr_tail") {
		t.Errorf("records = %q, want one line without exit_code or stderr_tail", got)
	}
}

// TestRun_TheStderrTailIsBoundedAndSanitized: the tail is the END of stderr,
// one line, a few hundred runes at most, with terminal escapes removed and
// anything shaped like a credential masked, the client's own API key included.
func TestRun_TheStderrTailIsBoundedAndSanitized(t *testing.T) {
	const key = "sk-ant-api03-THE-CONFIGURED-KEY"
	t.Setenv("BENTOO_TEST_CLAUDE_KEY", key)
	warn := captureWarnLogs(t)
	script := `i=0; while [ $i -lt 400 ]; do echo "padding line $i" >&2; i=$((i+1)); done
printf '\033[31mfatal\033[0m: request rejected\n' >&2
echo "ANTHROPIC_API_KEY=sk-ant-oat01-LEAKED-VALUE Authorization: Bearer abc.def.ghi" >&2
echo "key in use: ` + key + `" >&2
echo "the last word" >&2
exit 2`
	seam, _ := scriptedSeam(script)
	c := newTestClient(t, LLMConfig{Bare: "true", APIKeyEnv: "BENTOO_TEST_CLAUDE_KEY"},
		WithClaudeCodeExecCommand(seam), WithClaudeCodeLogger(warn.logger()), WithClaudeCodeTimeout(30*time.Second))

	_, err := c.run(t.Context(), "instr", []byte("content"), "")
	if err == nil {
		t.Fatal("a non-zero exit returned no error")
	}
	got := invocationLines(warn.all())
	if len(got) != 1 {
		t.Fatalf("WARN records = %q, want one", warn.all())
	}
	for _, text := range []string{got[0], err.Error()} {
		for _, leak := range []string{"LEAKED-VALUE", "abc.def.ghi", "THE-CONFIGURED-KEY", "\x1b", "\n", "padding line 0 "} {
			if strings.Contains(text, leak) {
				t.Errorf("%q leaks or keeps %q", text, leak)
			}
		}
		for _, want := range []string{"fatal: request rejected", "the last word", "ANTHROPIC_API_KEY=***", "Authorization: ***"} {
			if !strings.Contains(text, want) {
				t.Errorf("%q lacks %q", text, want)
			}
		}
		if n := len([]rune(text)); n > claudeDetailMax+400 {
			t.Errorf("text is %d runes; the stderr tail is not bounded", n)
		}
	}
}

// TestRun_AnErrorEnvelopeWithoutErrorsQuotesItsResult: exit 1 with subtype
// "success" and the cause only in result used to read "claude CLI failed
// (success): " and nothing else.
func TestRun_AnErrorEnvelopeWithoutErrorsQuotesItsResult(t *testing.T) {
	warn := captureWarnLogs(t)
	seam, _ := scriptedSeam(`printf '%s' '{"type":"result","subtype":"success","is_error":true,"result":"API Error: 429 rate_limit_error: this request would exceed your rate limit"}'; exit 1`)
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam), WithClaudeCodeLogger(warn.logger()), WithClaudeCodeTimeout(30*time.Second))

	_, err := c.run(t.Context(), "instr", []byte("content"), "")
	if !errors.Is(err, ErrClaudeExitedNonZero) || errors.Is(err, ErrClaudeNotAuthenticated) {
		t.Fatalf("err = %v, want a plain non-zero exit", err)
	}
	if want := "LLM API request failed: claude CLI failed (success): exit status 1: API Error: 429 rate_limit_error: this request would exceed your rate limit"; err.Error() != want {
		t.Errorf("err = %q\nwant  %q", err.Error(), want)
	}
	got := invocationLines(warn.all())
	if len(got) != 1 || !strings.Contains(got[0], "exit_code=1") || !strings.Contains(got[0], `cli_said="API Error: 429 rate_limit_error`) {
		t.Errorf("records = %q, want exit_code=1 and the CLI's own words", got)
	}
}

// TestRun_ALoginFailureIsNamedInTheRecord: an expired login is the one cause
// whose remedy is outside bentoo, so the record says so and names the remedy.
func TestRun_ALoginFailureIsNamedInTheRecord(t *testing.T) {
	warn := captureWarnLogs(t)
	seam, _ := scriptedSeam("printf '%s' '" + authExpiredEnvelope + "'; exit 1")
	c := newTestClient(t, LLMConfig{}, WithClaudeCodeExecCommand(seam), WithClaudeCodeLogger(warn.logger()), WithClaudeCodeTimeout(30*time.Second))

	_, err := c.run(t.Context(), "instr", []byte("content"), "")
	if !errors.Is(err, ErrClaudeNotAuthenticated) {
		t.Fatalf("err = %v, want ErrClaudeNotAuthenticated", err)
	}
	got := invocationLines(warn.all())
	if len(got) != 1 {
		t.Fatalf("WARN records = %q, want one", warn.all())
	}
	for _, want := range []string{"exit_code=1", "auth_failure=true", "OAuth session expired", "log in by running `claude`"} {
		if !strings.Contains(got[0], want) {
			t.Errorf("record %q lacks %q", got[0], want)
		}
	}
}

func TestSanitizeCLIText(t *testing.T) {
	for in, want := range map[string]string{
		"  plain\ttext \n":                                     "plain text",
		"a\x1b[1;31mred\x1b[0m b\x07":                          "ared b",
		"token: ghp_abcdefghijklmnopqrstuvwxyz0123456789":      "token: ***",
		"export CLAUDE_CODE_OAUTH_TOKEN='sk-ant-oat01-xyz' ok": "export CLAUDE_CODE_OAUTH_TOKEN=*** ok",
		"x-api-key: sk-ant-api03-zzz":                          "x-api-key: ***",
		"see sk-ant-api03-AbC_dEf-123 in the header":           "see *** in the header",
		"": "",
	} {
		if got := sanitizeCLIText(in, nil); got != want {
			t.Errorf("sanitizeCLIText(%q) = %q, want %q", in, got, want)
		}
	}
	long := strings.Repeat("é", claudeDetailMax*3) + "END"
	got := sanitizeCLIText(long, nil)
	if n := len([]rune(got)); n != claudeDetailMax+1 || !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "END") {
		t.Errorf("a long text became %d runes (%q…), want the last %d behind an ellipsis", n, got[:8], claudeDetailMax)
	}
	if got := sanitizeCLIText("my secret-value here", []string{"secret-value", ""}); got != "my *** here" {
		t.Errorf("a known secret value was not masked: %q", got)
	}
}
