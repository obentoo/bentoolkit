package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// KyomeiConfig hands the Claude account every spawned `claude` agent uses to
// kyomei, a credential keyring for Claude Code. When Enabled, bentoo keeps a
// configuration directory of its own, asks kyomei to deliver a badge (an access
// token without its refresh token) into it, and starts every agent with
// CLAUDE_CONFIG_DIR pointing there. From then on kyomei's own timer renews the
// badge and, when a policy is set, moves the directory to the account with the
// most quota left: bentoo never touches a refresh token.
type KyomeiConfig struct {
	// Enabled turns the integration on. Off, the agents use whatever login
	// the inherited HOME or CLAUDE_CONFIG_DIR points at, as before.
	Enabled bool
	// Account is the kyomei REF to deliver (a number, an alias or a team slot
	// such as t1). Empty keeps the account the directory already has, and on
	// the first run takes kyomei's active account.
	Account string
	// ConfigDir is the Claude Code configuration directory kyomei serves.
	// Empty means DefaultKyomeiConfigDir.
	ConfigDir string
	// FiveHour and Weekly are the policy thresholds, in percent, at which
	// kyomei moves the directory to another account. Both zero sets no policy
	// and leaves any policy set by hand in place.
	FiveHour int
	Weekly   int
}

// ErrKyomeiFailed marks a kyomei invocation that could not deliver a badge for
// a reason other than a login the account needs.
var ErrKyomeiFailed = errors.New("kyomei could not deliver the claude account")

// kyomeiRemedy is the action that clears a needs-login answer from kyomei.
const kyomeiRemedy = "run `kyomei list` to see the account, `kyomei add` to log it in again, then re-run"

// kyomeiTimeout bounds one kyomei call. A delivery may renew the account over
// the network, which is the slow case it has to cover.
const kyomeiTimeout = 60 * time.Second

// kyomeiOutputMax bounds how much of kyomei's stderr is quoted in an error.
const kyomeiOutputMax = 300

// kyomeiRunner runs kyomei with args and returns stdout, stderr and the exit
// error. It is a seam so tests can script kyomei without one installed.
type kyomeiRunner func(ctx context.Context, args ...string) (stdout, stderr []byte, err error)

// runKyomei is the real runner. The child gets the parent's environment: kyomei
// reads its vault and key through HOME and XDG_*, and it is our own tool, not
// an agent reading untrusted pages.
func runKyomei(ctx context.Context, args ...string) ([]byte, []byte, error) {
	cmd := exec.CommandContext(ctx, "kyomei", args...) //nolint:gosec // G204: a fixed binary and argument list built here from config values, never a shell
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

// DefaultKyomeiConfigDir is the configuration directory bentoo asks kyomei to
// serve when none is configured: $XDG_DATA_HOME/bentoo/claude, else
// ~/.local/share/bentoo/claude.
func DefaultKyomeiConfigDir() (string, error) {
	if xdg := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(xdg) {
		return filepath.Join(xdg, "bentoo", "claude"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolving the kyomei config dir: %w", err)
	}
	return filepath.Join(home, ".local", "share", "bentoo", "claude"), nil
}

// KyomeiAccount prepares the configuration directory one agent object spawns
// `claude` with. The first ConfigDir call delivers the badge; later calls
// return the same directory, because kyomei's timer keeps a delivered
// directory current on its own. A nil *KyomeiAccount is the disabled
// integration: ConfigDir returns "" and the inherited environment stands.
type KyomeiAccount struct {
	cfg KyomeiConfig
	run kyomeiRunner

	mu  sync.Mutex
	dir string
}

// NewKyomeiAccount returns the account for cfg, or nil when the integration is
// disabled, so a caller stores the result without a condition of its own.
func NewKyomeiAccount(cfg KyomeiConfig) *KyomeiAccount {
	if !cfg.Enabled {
		return nil
	}
	return &KyomeiAccount{cfg: cfg, run: runKyomei}
}

// ConfigDir returns the directory to start `claude` with, delivering the badge
// on the first call. A failure is not remembered, so a later call retries; a
// needs-login answer matches ErrClaudeNotAuthenticated, which the agents'
// ClaudeAuthLatch already turns into one fast failure for the rest of the run.
func (k *KyomeiAccount) ConfigDir(ctx context.Context) (string, error) {
	if k == nil {
		return "", nil
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.dir != "" {
		return k.dir, nil
	}
	dir, err := k.prepare(ctx)
	if err != nil {
		return "", err
	}
	k.dir = dir
	return dir, nil
}

// prepare creates the directory, sets the policy when one is configured, and
// delivers the account into it.
func (k *KyomeiAccount) prepare(ctx context.Context) (string, error) {
	dir := k.cfg.ConfigDir
	if dir == "" {
		def, err := DefaultKyomeiConfigDir()
		if err != nil {
			return "", err
		}
		dir = def
	}
	if !filepath.IsAbs(dir) {
		return "", fmt.Errorf("%w: config dir %q is not an absolute path", ErrKyomeiFailed, dir)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating the kyomei config dir %s: %w", dir, err)
	}

	ctx, cancel := context.WithTimeout(ctx, kyomeiTimeout)
	defer cancel()

	ref := k.cfg.Account
	if ref == "" {
		resolved, err := k.currentAccount(ctx, dir)
		if err != nil {
			return "", err
		}
		ref = resolved
	}
	// The policy goes in before the delivery, so the delivery already honours
	// it: kyomei hands a directory whose requested account is past a threshold
	// to the account with the most room instead.
	if k.cfg.FiveHour > 0 || k.cfg.Weekly > 0 {
		if err := k.setPolicy(ctx, dir); err != nil {
			return "", err
		}
	}
	if err := k.deliver(ctx, ref, dir); err != nil {
		return "", err
	}
	return dir, nil
}

// kyomeiList is the part of `kyomei list --json` an empty Account reads.
type kyomeiList struct {
	ActiveAccountNumber int `json:"activeAccountNumber"`
	Accounts            []struct {
		Number     int      `json:"number"`
		Deliveries []string `json:"deliveries"`
	} `json:"accounts"`
}

// currentAccount picks the REF for an empty Account: the account already
// serving dir, so a run never undoes a swap kyomei made, else the active one.
func (k *KyomeiAccount) currentAccount(ctx context.Context, dir string) (string, error) {
	stdout, stderr, err := k.run(ctx, "list", "--json")
	if err != nil {
		return "", kyomeiError("list", stderr, err)
	}
	var list kyomeiList
	if err := json.Unmarshal(stdout, &list); err != nil {
		return "", fmt.Errorf("%w: reading `kyomei list --json`: %w", ErrKyomeiFailed, err)
	}
	for _, a := range list.Accounts {
		if slices.Contains(a.Deliveries, dir) {
			return strconv.Itoa(a.Number), nil
		}
	}
	if list.ActiveAccountNumber <= 0 {
		return "", fmt.Errorf("%w: kyomei has no active account; set autoupdate.llm.kyomei.account or run `kyomei add`", ErrKyomeiFailed)
	}
	return strconv.Itoa(list.ActiveAccountNumber), nil
}

// setPolicy records the configured thresholds for dir.
func (k *KyomeiAccount) setPolicy(ctx context.Context, dir string) error {
	args := []string{"policy", "--config-dir", dir}
	if k.cfg.FiveHour > 0 {
		args = append(args, "--five-hour", strconv.Itoa(k.cfg.FiveHour))
	}
	if k.cfg.Weekly > 0 {
		args = append(args, "--weekly", strconv.Itoa(k.cfg.Weekly))
	}
	if _, stderr, err := k.run(ctx, args...); err != nil {
		return kyomeiError("policy", stderr, err)
	}
	return nil
}

// kyomeiDeliverError is the error half of `kyomei deliver --json`.
type kyomeiDeliverError struct {
	Error struct {
		Code    string `json:"code"`
		Account int    `json:"account"`
	} `json:"error"`
}

// deliver writes the badge for ref into dir.
func (k *KyomeiAccount) deliver(ctx context.Context, ref, dir string) error {
	stdout, stderr, err := k.run(ctx, "deliver", ref, "--config-dir", dir, "--json")
	if err == nil {
		return nil
	}
	var answer kyomeiDeliverError
	if json.Unmarshal(stdout, &answer) == nil && answer.Error.Code == "needs-login" {
		reason := fmt.Sprintf("kyomei account %d needs a fresh login", answer.Error.Account)
		return fmt.Errorf("%w: %w (%s): %s", ErrLLMRequestFailed, ErrClaudeNotAuthenticated, reason, kyomeiRemedy)
	}
	return kyomeiError("deliver "+ref, stderr, err)
}

// kyomeiError frames a failed kyomei call with its own words, bounded.
func kyomeiError(what string, stderr []byte, err error) error {
	if errors.Is(err, exec.ErrNotFound) {
		return fmt.Errorf("%w: the kyomei binary is not on PATH (autoupdate.llm.kyomei.enabled is true): %w", ErrKyomeiFailed, err)
	}
	text := strings.TrimSpace(string(stderr))
	if r := []rune(text); len(r) > kyomeiOutputMax {
		text = string(r[:kyomeiOutputMax]) + "…"
	}
	if text == "" {
		return fmt.Errorf("%w: kyomei %s: %w", ErrKyomeiFailed, what, err)
	}
	return fmt.Errorf("%w: kyomei %s: %w: %s", ErrKyomeiFailed, what, err, text)
}
