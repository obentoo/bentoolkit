package main

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/obentoo/bentoolkit/internal/autoupdate/llm"
	"github.com/obentoo/bentoolkit/internal/autoupdate/repair"
)

// claudeConfigDirEnv names the directory claude keeps its login and its
// session transcripts in.
const claudeConfigDirEnv = "CLAUDE_CONFIG_DIR"

// claudeSessionID is the shape of a session id. The bundle is a plain file, and
// the id becomes part of a path and of claude's argv.
var claudeSessionID = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z_-]*$`)

// resumeFixerSession makes the repair session start where the build fixer's
// session is recorded. claude looks a session up in its own configuration
// directory, and with autoupdate.llm.kyomei the unattended agents have one of
// their own: `--resume` in the operator's ended at once with "No conversation
// found" and left nobody to repair the bump (netdata 2.13.2, 2026-12-29).
//
// It returns the bundle and the environment to start the session with. A
// transcript found nowhere, or a kyomei account that cannot be delivered,
// clears the session id: the session then starts from the bundle alone.
func (ar *autoupdateRun) resumeFixerSession(ctx context.Context, b repair.Bundle, env []string, kyomei llm.KyomeiConfig) (repair.Bundle, []string) {
	if b.FixerSession == "" {
		return b, env
	}
	if hasClaudeSession(operatorClaudeDir(env), b.FixerSession) {
		return b, env
	}
	fresh := b
	fresh.FixerSession = ""
	if !kyomei.Enabled || !hasClaudeSession(kyomeiClaudeDir(kyomei), b.FixerSession) {
		ar.log().Info("the build fixer's session is not on this host any more; the repair session starts from the bundle",
			"package", b.Package, "session", b.FixerSession)
		return fresh, env
	}
	dir, err := llm.NewKyomeiAccount(kyomei).ConfigDir(ctx)
	if err != nil {
		ar.log().Warn("the claude account of the build fixer's session could not be readied; the repair session starts from the bundle",
			"package", b.Package, "session", b.FixerSession, "err", err)
		return fresh, env
	}
	return b, append(repair.SessionEnv(env, []string{claudeConfigDirEnv}), claudeConfigDirEnv+"="+dir)
}

// kyomeiClaudeDir is the configuration directory kyomei serves, "" when it
// cannot be named.
func kyomeiClaudeDir(cfg llm.KyomeiConfig) string {
	if cfg.ConfigDir != "" {
		return cfg.ConfigDir
	}
	dir, err := llm.DefaultKyomeiConfigDir()
	if err != nil {
		return ""
	}
	return dir
}

// operatorClaudeDir is the configuration directory claude uses under env.
func operatorClaudeDir(env []string) string {
	home := ""
	for _, kv := range env {
		switch name, value, _ := strings.Cut(kv, "="); {
		case name == claudeConfigDirEnv && value != "":
			return value
		case name == "HOME":
			home = value
		}
	}
	if home == "" {
		return ""
	}
	return filepath.Join(home, ".claude")
}

// hasClaudeSession reports whether dir holds the transcript of session, under
// whichever project it was started in.
func hasClaudeSession(dir, session string) bool {
	if dir == "" || !claudeSessionID.MatchString(session) {
		return false
	}
	projects, err := os.ReadDir(filepath.Join(dir, "projects"))
	if err != nil {
		return false
	}
	for _, p := range projects {
		if info, err := os.Stat(filepath.Join(dir, "projects", p.Name(), session+".jsonl")); err == nil && info.Mode().IsRegular() {
			return true
		}
	}
	return false
}
