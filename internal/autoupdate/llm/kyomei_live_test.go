//go:build live

package llm

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestLiveKyomeiAccount runs one real `claude` call through ClaudeCodeClient
// on an account the real kyomei delivers into a scratch directory, then tells
// kyomei to forget that directory. It needs kyomei with at least one account
// and the claude CLI; set KYOMEI_LIVE_ACCOUNT to pick the REF (default: the
// active account).
func TestLiveKyomeiAccount(t *testing.T) {
	for _, bin := range []string{"kyomei", "claude"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("%s is not on PATH (%v)", bin, err)
		}
	}
	dir := filepath.Join(t.TempDir(), "claude")
	t.Cleanup(func() {
		if out, err := exec.Command("kyomei", "forget", "--config-dir", dir).CombinedOutput(); err != nil {
			t.Logf("kyomei forget %s: %v: %s", dir, err, out)
		}
	})
	c, err := NewClaudeCodeClient(LLMConfig{
		Model:  "haiku",
		Kyomei: KyomeiConfig{Enabled: true, Account: os.Getenv("KYOMEI_LIVE_ACCOUNT"), ConfigDir: dir},
	}, WithClaudeCodeTimeout(2*time.Minute))
	if err != nil {
		t.Fatalf("NewClaudeCodeClient: %v", err)
	}
	got, err := c.run(t.Context(), "Reply with exactly the word: kyomei-ok", []byte("-"), "")
	if err != nil {
		t.Fatalf("run on the kyomei account: %v", err)
	}
	if !strings.Contains(got, "kyomei-ok") {
		t.Fatalf("answer %q does not carry kyomei-ok", got)
	}
}
