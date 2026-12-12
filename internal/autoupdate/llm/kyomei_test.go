package llm

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// fakeKyomei scripts kyomei: each subcommand answers with the stdout, stderr
// and error registered for it, and every call is recorded.
type fakeKyomei struct {
	mu      sync.Mutex
	calls   [][]string
	answers map[string]fakeAnswer
}

type fakeAnswer struct {
	stdout, stderr string
	err            error
}

func newFakeKyomei() *fakeKyomei {
	return &fakeKyomei{answers: map[string]fakeAnswer{
		"list":    {stdout: `{"schemaVersion":1,"activeAccountNumber":2,"accounts":[{"number":1,"deliveries":[]},{"number":2,"deliveries":[]}]}`},
		"policy":  {},
		"deliver": {stdout: `{"schemaVersion":1,"delivered":{"account":2}}`},
	}}
}

func (f *fakeKyomei) run(_ context.Context, args ...string) ([]byte, []byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string(nil), args...))
	a := f.answers[args[0]]
	return []byte(a.stdout), []byte(a.stderr), a.err
}

func (f *fakeKyomei) callsOf(sub string) [][]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out [][]string
	for _, c := range f.calls {
		if c[0] == sub {
			out = append(out, c)
		}
	}
	return out
}

func testAccount(t *testing.T, cfg KyomeiConfig) (*KyomeiAccount, *fakeKyomei) {
	t.Helper()
	cfg.Enabled = true
	if cfg.ConfigDir == "" {
		cfg.ConfigDir = filepath.Join(t.TempDir(), "claude")
	}
	fake := newFakeKyomei()
	k := NewKyomeiAccount(cfg)
	k.run = fake.run
	return k, fake
}

func TestKyomeiAccount_DisabledIsNilAndInert(t *testing.T) {
	k := NewKyomeiAccount(KyomeiConfig{Account: "work"})
	if k != nil {
		t.Fatalf("a disabled config built an account: %#v", k)
	}
	dir, err := k.ConfigDir(t.Context())
	if dir != "" || err != nil {
		t.Fatalf("nil account: got (%q, %v), want (\"\", nil)", dir, err)
	}
}

func TestKyomeiAccount_NamedAccountIsDeliveredOnce(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{Account: "work"})
	for range 3 {
		dir, err := k.ConfigDir(t.Context())
		if err != nil {
			t.Fatalf("ConfigDir: %v", err)
		}
		if dir != k.cfg.ConfigDir {
			t.Fatalf("dir = %q, want %q", dir, k.cfg.ConfigDir)
		}
	}
	delivers := fake.callsOf("deliver")
	if len(delivers) != 1 {
		t.Fatalf("deliver ran %d times, want 1: %v", len(delivers), fake.calls)
	}
	want := []string{"deliver", "work", "--config-dir", k.cfg.ConfigDir, "--json"}
	if !slices.Equal(delivers[0], want) {
		t.Fatalf("deliver argv = %v, want %v", delivers[0], want)
	}
	if n := len(fake.callsOf("list")); n != 0 {
		t.Fatalf("a named account still listed kyomei %d times", n)
	}
	if n := len(fake.callsOf("policy")); n != 0 {
		t.Fatalf("no threshold configured, yet policy ran %d times", n)
	}
}

func TestKyomeiAccount_EmptyAccountKeepsTheDirectorysCurrentOne(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{})
	fake.answers["list"] = fakeAnswer{stdout: fmt.Sprintf(
		`{"activeAccountNumber":1,"accounts":[{"number":1,"deliveries":["/elsewhere"]},{"number":3,"deliveries":[%q]}]}`,
		k.cfg.ConfigDir)}
	if _, err := k.ConfigDir(t.Context()); err != nil {
		t.Fatalf("ConfigDir: %v", err)
	}
	if got := fake.callsOf("deliver")[0][1]; got != "3" {
		t.Fatalf("delivered REF %q, want 3: a run must not undo a swap kyomei made", got)
	}
}

func TestKyomeiAccount_EmptyAccountFallsBackToTheActiveOne(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{})
	if _, err := k.ConfigDir(t.Context()); err != nil {
		t.Fatalf("ConfigDir: %v", err)
	}
	if got := fake.callsOf("deliver")[0][1]; got != "2" {
		t.Fatalf("delivered REF %q, want the active account 2", got)
	}
}

func TestKyomeiAccount_NoActiveAccountIsNamed(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{})
	fake.answers["list"] = fakeAnswer{stdout: `{"activeAccountNumber":0,"accounts":[]}`}
	_, err := k.ConfigDir(t.Context())
	if !errors.Is(err, ErrKyomeiFailed) || !strings.Contains(err.Error(), "kyomei add") {
		t.Fatalf("err = %v, want ErrKyomeiFailed naming `kyomei add`", err)
	}
	if n := len(fake.callsOf("deliver")); n != 0 {
		t.Fatalf("deliver ran %d times with no account to deliver", n)
	}
}

func TestKyomeiAccount_ThresholdsSetThePolicyBeforeDelivering(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{Account: "1", FiveHour: 90, Weekly: 85})
	if _, err := k.ConfigDir(t.Context()); err != nil {
		t.Fatalf("ConfigDir: %v", err)
	}
	if len(fake.calls) != 2 || fake.calls[0][0] != "policy" || fake.calls[1][0] != "deliver" {
		t.Fatalf("calls = %v, want policy then deliver", fake.calls)
	}
	want := []string{"policy", "--config-dir", k.cfg.ConfigDir, "--five-hour", "90", "--weekly", "85"}
	if !slices.Equal(fake.calls[0], want) {
		t.Fatalf("policy argv = %v, want %v", fake.calls[0], want)
	}
}

func TestKyomeiAccount_NeedsLoginIsAnAuthenticationFailure(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{Account: "work"})
	fake.answers["deliver"] = fakeAnswer{
		stdout: `{"error":{"code":"needs-login","account":4}}`,
		err:    errors.New("exit status 3"),
	}
	_, err := k.ConfigDir(t.Context())
	if !errors.Is(err, ErrClaudeNotAuthenticated) || !errors.Is(err, ErrLLMRequestFailed) {
		t.Fatalf("err = %v, want ErrClaudeNotAuthenticated and ErrLLMRequestFailed", err)
	}
	for _, want := range []string{"account 4", "kyomei add"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err %q does not mention %q", err, want)
		}
	}
	var latch ClaudeAuthLatch
	_ = latch.Observe(err)
	if latch.Err() == nil {
		t.Fatal("a needs-login answer did not trip the agents' auth latch")
	}
}

func TestKyomeiAccount_FailureIsQuotedAndRetried(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{Account: "work"})
	fake.answers["deliver"] = fakeAnswer{stderr: "kyomei: vault is locked\n", err: errors.New("exit status 1")}
	_, err := k.ConfigDir(t.Context())
	if !errors.Is(err, ErrKyomeiFailed) || !strings.Contains(err.Error(), "vault is locked") {
		t.Fatalf("err = %v, want ErrKyomeiFailed quoting kyomei's stderr", err)
	}
	if errors.Is(err, ErrClaudeNotAuthenticated) {
		t.Fatalf("a kyomei failure read as a missing login: %v", err)
	}
	fake.answers["deliver"] = fakeAnswer{}
	if _, err := k.ConfigDir(t.Context()); err != nil {
		t.Fatalf("the second call did not retry: %v", err)
	}
	if n := len(fake.callsOf("deliver")); n != 2 {
		t.Fatalf("deliver ran %d times, want 2", n)
	}
}

func TestKyomeiAccount_MissingBinaryIsNamed(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{Account: "work"})
	fake.answers["deliver"] = fakeAnswer{err: &exec.Error{Name: "kyomei", Err: exec.ErrNotFound}}
	_, err := k.ConfigDir(t.Context())
	if !errors.Is(err, ErrKyomeiFailed) || !strings.Contains(err.Error(), "not on PATH") {
		t.Fatalf("err = %v, want ErrKyomeiFailed saying kyomei is not on PATH", err)
	}
}

func TestKyomeiAccount_RelativeConfigDirIsRefused(t *testing.T) {
	k, fake := testAccount(t, KyomeiConfig{Account: "work", ConfigDir: "rel/claude"})
	_, err := k.ConfigDir(t.Context())
	if !errors.Is(err, ErrKyomeiFailed) {
		t.Fatalf("err = %v, want ErrKyomeiFailed", err)
	}
	if len(fake.calls) != 0 {
		t.Fatalf("kyomei ran for a relative dir: %v", fake.calls)
	}
}

func TestDefaultKyomeiConfigDir(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", "/xdg/data")
	if got, _ := DefaultKyomeiConfigDir(); got != "/xdg/data/bentoo/claude" {
		t.Errorf("with XDG_DATA_HOME: %q", got)
	}
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "relative")
	t.Setenv("HOME", home)
	if got, _ := DefaultKyomeiConfigDir(); got != filepath.Join(home, ".local/share/bentoo/claude") {
		t.Errorf("with a relative XDG_DATA_HOME: %q", got)
	}
}

func TestResolveBare_KyomeiNeverBare(t *testing.T) {
	cfg := LLMConfig{Bare: "true", APIKeyEnv: "ANTHROPIC_API_KEY", Kyomei: KyomeiConfig{Enabled: true}}
	if ResolveBare(cfg, "sk-test") {
		t.Fatal("kyomei enabled, yet bare mode was chosen: the delivered login would be ignored for a key")
	}
}

func TestChildEnv_KyomeiDirReplacesTheParents(t *testing.T) {
	t.Setenv("CLAUDE_CONFIG_DIR", "/parent/claude")
	env := ChildEnv(false, "", "", AgentEnvExtra{ClaudeConfigDir: "/kyomei/claude"})
	if got := envValuesOf(env, "CLAUDE_CONFIG_DIR"); !slices.Equal(got, []string{"/kyomei/claude"}) {
		t.Fatalf("CLAUDE_CONFIG_DIR values = %v, want exactly the kyomei dir", got)
	}
	env = ChildEnv(false, "", "", AgentEnvExtra{})
	if got := envValuesOf(env, "CLAUDE_CONFIG_DIR"); !slices.Equal(got, []string{"/parent/claude"}) {
		t.Fatalf("without kyomei, CLAUDE_CONFIG_DIR values = %v, want the parent's", got)
	}
}

func TestClaudeCodeClient_SpawnsInTheKyomeiDir(t *testing.T) {
	setHostileParentEnv(t)
	seam, spy := agentSeam(printEnvelopeScript(okEnvelope))
	c := newTestClient(t, LLMConfig{Bare: "false"}, WithClaudeCodeExecCommand(seam))
	k, _ := testAccount(t, KyomeiConfig{Account: "work"})
	c.account = k
	if _, err := c.run(t.Context(), "instr", []byte("content"), ""); err != nil {
		t.Fatalf("run: %v", err)
	}
	if got := envValuesOf(spy.last().Env, "CLAUDE_CONFIG_DIR"); !slices.Equal(got, []string{k.cfg.ConfigDir}) {
		t.Fatalf("child CLAUDE_CONFIG_DIR = %v, want %q", got, k.cfg.ConfigDir)
	}
	assertCleanAgentEnv(t, "text client on kyomei", spy.last(), false)
}

func TestClaudeCodeClient_KyomeiNeedsLoginStartsNoAgent(t *testing.T) {
	seam, spy := agentSeam(printEnvelopeScript(okEnvelope))
	c := newTestClient(t, LLMConfig{Bare: "false"}, WithClaudeCodeExecCommand(seam))
	k, fake := testAccount(t, KyomeiConfig{Account: "work"})
	fake.answers["deliver"] = fakeAnswer{stdout: `{"error":{"code":"needs-login","account":1}}`, err: errors.New("exit status 3")}
	c.account = k
	for range 2 {
		if _, err := c.run(t.Context(), "instr", []byte("content"), ""); !errors.Is(err, ErrClaudeNotAuthenticated) {
			t.Fatalf("run: %v, want ErrClaudeNotAuthenticated", err)
		}
	}
	if spy.spawns() != 0 {
		t.Fatalf("claude was spawned %d times without a login", spy.spawns())
	}
	if n := len(fake.callsOf("deliver")); n != 1 {
		t.Fatalf("deliver ran %d times; the latch should stop the second", n)
	}
}
