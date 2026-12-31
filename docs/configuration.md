# Bentoolkit configuration

Back to the [README](../README.md).

## Configuration

Bentoo reads `~/.config/bentoo/config.yaml` (or `$XDG_CONFIG_HOME/bentoo/config.yaml`).
The repository ships a fully commented [`config.example.yaml`](../config.example.yaml) —
copy it with `make install-config` (which never overwrites an existing config), or
create the file by hand:

```yaml
overlay:
  path: /var/db/repos/bentoo

git:
  user: your_username
  email: your_email@example.com

# A GitHub token (optional — it raises the API rate limits) is NOT stored here.
# Export GITHUB_TOKEN or add it to the secrets file; see "Secrets" below.

# Optional: custom repositories for compare command
repositories:
  my-overlay:
    provider: github  # github, gitlab, git, or local
    url: myuser/my-overlay
    branch: main

# Optional: autoupdate settings — the LLM provider lives under autoupdate.llm
autoupdate:
  llm:
    provider: claude        # claude, claude-code, openai, or ollama
    api_key_env: ANTHROPIC_API_KEY
    model: claude-haiku-4-5
    # claude-code only (drives the local `claude` CLI):
    bare: auto              # auto (default) | true | false
    max_budget_usd: 0.50    # optional per-call spend cap
    kyomei:                 # optional: let kyomei manage the Claude account
      enabled: true
      account: work         # kyomei REF; omit to keep the current/active one
      five_hour: 90         # optional: swap accounts at 90 % of the 5-hour window
      weekly: 90            # optional: ...or of the weekly window
```

### Configuration Options

| Option | Description | Required |
|--------|-------------|----------|
| `overlay.path` | Path to your local Bentoo overlay repository | Yes |
| `overlay.commit_timeout` | Seconds `overlay commit` lets `git commit` run, the overlay's pre-commit hook included (default 1800 = 30 minutes). When it fires, git and every process below it are stopped: SIGTERM, then SIGKILL 5 s later | No |
| `overlay.fetch_ttl` | Seconds a fetch of `overlay.remote` stays fresh for the "behind its upstream" check of `overlay autoupdate` and `overlay compare` (default 600 = 10 minutes). While the checkout's last fetch (the mtime of its `FETCH_HEAD`) is younger, the check reuses it instead of fetching again, so a passphrase-protected ssh key is asked for once per window, not on every command. `0` fetches every time; an explicit `--fetch` always fetches | No |
| `git.user` | Git username for commits (fallback if not in ~/.gitconfig) | No |
| `git.email` | Git email for commits (fallback if not in ~/.gitconfig) | No |
| `repositories.<name>` | Custom repository definitions for the compare command | No |
| `llm.provider` | LLM provider for autoupdate: `claude`, `claude-code`, `openai`, or `ollama` | No |
| `llm.api_key_env` | Name of the variable holding the LLM API key, resolved via env or the secrets file | No |
| `llm.model` | Model name (e.g. `claude-haiku-4-5`, `gpt-4o-mini`; `claude-code` defaults to the `sonnet` alias) | No |
| `llm.bare` | `claude-code` only: `auto` (default — `--bare`+API key when `api_key_env` resolves to a non-empty key via env or the secrets file, else the CLI login), `true` (force `--bare`+key), or `false` (force login/subscription) | No |
| `llm.max_budget_usd` | `claude-code` only: optional per-call spend cap passed to `claude --max-budget-usd` (unset = no cap) | No |
| `llm.kyomei.enabled` | Hand the Claude account of every spawned `claude` agent to [kyomei](https://github.com/zeo-workspace/kyomei), autoupdate's and `overlay compare`'s alike (default `false`). See [Claude account via kyomei](#claude-account-via-kyomei) | No |
| `llm.kyomei.account` | The kyomei REF to deliver: a number, an alias or a team slot (`t1`). Unset keeps the account already serving `config_dir`, else kyomei's active account | No |
| `llm.kyomei.config_dir` | The Claude Code configuration directory kyomei serves for bentoo (default `$XDG_DATA_HOME/bentoo/claude`, else `~/.local/share/bentoo/claude`). A leading `~/` is expanded | No |
| `llm.kyomei.five_hour` / `.weekly` | Swap thresholds in percent: bentoo records them as the directory's kyomei policy, and kyomei moves it to the account with the most room when a window reaches one. Both unset sets no policy and leaves one set by hand in place | No |
| `autoupdate.vendor.hosts` | Distfile hosts this overlay uploads its own files to. autoupdate generates the Go vendor tarballs (`<name>-vendor.tar.xz`) their URLs answer 404 for, and a bump that needs any other file they lack waits, naming it. A list here replaces the default `[distfiles.obentoo.org]`. See [Vendor tarballs](autoupdate.md#vendor-tarballs) | No |
| `autoupdate.vendor.upload_command` | Command `--apply` runs to publish a generated vendor tarball, as an argv list run without a shell: `{path}` becomes the tarball's absolute path and `{file}` its file name; any other `{...}` token is refused when the config loads. Credentials come from the command's own environment or profile. Unset: nothing is uploaded and the package stops as "upload pending". Example: `[npx, --yes, wrangler@4, r2, object, put, "obentoo-distfiles/{file}", "--file={path}", --content-type=application/x-xz, --remote]` | No |
| `autoupdate.manifest.concurrency` / `.stall_timeout` / `.timeout` / `.fetch_jobs` | How many `pkgdev manifest` runs download at once (default 4; `--manifest-concurrency` for one run), the seconds a run may go without download progress (default 300), its absolute ceiling in seconds (default 3600), and how many distfiles of one staged package are downloaded at once before `pkgdev` runs (default 8). See [Manifest runs](autoupdate.md#how-many-manifest-runs-download-at-once-and-when-one-is-stopped) | No |
| `autoupdate.qa.concurrency` | How many `pkgcheck scan` runs of the QA gate (and the manifest coverage scan) one batch runs at once (default 2). An integer of at least 1; `0`, a negative number or a non-integer stops the config from loading. See [The QA gate](autoupdate.md#the-qa-gate) | No |
| `autoupdate.build.concurrency` | How many packages of one batch (`--apply all`, `--check --llm`) run their build gates at once (default 1). Downloads, manifests and static gates overlap around the build regardless. See [Manifest runs](autoupdate.md#how-many-manifest-runs-download-at-once-and-when-one-is-stopped) | No |
| `notice.site_path` | Root of the site repository `bentoo notice` writes `src/content/notices/<id>.yaml` into. A leading `~/` is expanded. Unset: only the news item is written and the site YAML is printed | No |
| `ui.mode` | How long-running commands render themselves: `auto`, `plain`, `inline` or `fullscreen`. Unset falls through to `auto` (inline on a terminal, plain in a pipe), which is exactly today's behaviour. Overridden by `--ui <mode>` and `BENTOO_UI` | No |

The tool will automatically use your `~/.gitconfig` settings for user name and email if available.

**Which overlay a run uses.** `--overlay <path>` wins. Without it, a run
started inside another checkout of the configured overlay — a git worktree or
a second clone, recognised by the same `profiles/repo_name` — works on that
checkout and says so in an INFO line. Otherwise `overlay.path` applies. The
autoupdate state (`pending.json`, the version cache, logs, staged trees) lives
in `$XDG_CONFIG_HOME/bentoo/autoupdate` (else `~/.config/bentoo/autoupdate`),
beside `config.yaml`, and is shared by every checkout.

### Claude account via kyomei

kyomei is a credential keyring for Claude Code: it keeps each account's
single-use refresh token in its own vault and hands out only short-lived
access tokens ("badges"). With `autoupdate.llm.kyomei.enabled: true`:

1. The first `claude` agent of a run makes `config_dir` (mode 0700), records
   the policy when `five_hour`/`weekly` are set (`kyomei policy`), and asks
   for a badge: `kyomei deliver <account> --config-dir <dir> --json`.
2. Every agent then starts with `CLAUDE_CONFIG_DIR=<dir>`, replacing any
   inherited one, and never in bare mode — the delivered login is OAuth, so
   `bare` and any API key are ignored.
3. kyomei's own timer (`kyomei tick`, from its `contrib/systemd/`) renews that
   badge and, past a threshold, swaps the directory to another account while
   bentoo runs. bentoo never sees a refresh token.

When kyomei answers that the account needs a fresh login, the run fails fast
with `claude is not authenticated` and names the remedy (`kyomei add`); no
agent is started. Any other kyomei failure quotes kyomei's own message, and the
next agent retries the delivery. The directory is bentoo's alone: it carries no
settings, plugins or MCP servers of your own `~/.claude`.

### Secrets

bentoo never stores secrets in `config.yaml` or `snapshot.toml`. Every secret it
consumes is resolved at runtime through a single chain:

1. an **environment variable**, then
2. the **user secrets file** `$XDG_CONFIG_HOME/bentoo/secrets` (else
   `~/.config/bentoo/secrets`), then
3. the **system secrets file** `/etc/bentoo/secrets`.

The secrets file is `.env` style — `NAME=value`, `#` comments, an optional
`export ` prefix — one entry per line. Keep it private with
`chmod 600 ~/.config/bentoo/secrets` (bentoo warns once if the file is group- or
world-readable).

```bash
# ~/.config/bentoo/secrets
GITHUB_TOKEN=ghp_xxxxxxxxxxxx
BENTOO_REPO_MY_OVERLAY_TOKEN=ghp_xxxxxxxxxxxx
ANTHROPIC_API_KEY=sk-ant-xxxxxxxx
BENTOO_NTFY_TOKEN=tk_xxxxxxxxxxxx
BENTOO_SMTP_PASSWORD=your-smtp-password
```

| Secret | Name(s) looked up |
|--------|-------------------|
| GitHub API token | `GITHUB_TOKEN`, then `GH_TOKEN` |
| Per-repository token | `BENTOO_REPO_<NAME>_TOKEN` — `<NAME>` is the repository's config key uppercased, every character outside `[A-Z0-9]` replaced by `_` (e.g. `my-overlay` → `BENTOO_REPO_MY_OVERLAY_TOKEN`) |
| LLM API key | the value of `llm.api_key_env` (e.g. `ANTHROPIC_API_KEY`), itself resolved through this chain |
| Authenticated-fetch serial | the value of `fetch_serial_env` (e.g. `BENTOO_FETCH_FILEZILLA_PRO_KEY`), which must be a `BENTOO_FETCH_*` name spelled with letters, digits and underscore only; absent for a record that configures no serial |
| Authenticated-fetch form values | each variable `fetch_form_env` names (e.g. `BENTOO_FETCH_BMD_EMAIL`), each a `BENTOO_FETCH_*` name spelled with letters, digits and underscore only; absent for a record without `fetch_form_env` |
| ntfy auth token | `BENTOO_NTFY_TOKEN` |
| SMTP password | `BENTOO_SMTP_PASSWORD` — enables PLAIN auth together with `[notify.email.smtp] user`; unresolvable means the mail is sent unauthenticated |

`overlay autoupdate` and `overlay compare` try the next global GitHub token when GitHub
refuses one (HTTP 401), in the order above, and continue without a token once all were
refused. A `--token` or per-repository token is never replaced. Each refusal
is a warning that names where the token came from. Avoid
`export GITHUB_TOKEN="$(gh auth token)"` in a shell profile: `gh` renews its token, and
the exported copy goes stale while it still hides the one in the secrets file.

For `overlay compare` the GitHub token precedence is **`--token` flag >
per-repo `BENTOO_REPO_<NAME>_TOKEN` > global `GITHUB_TOKEN`/`GH_TOKEN`**. The global
one is sent to GitHub only: a `provider: gitlab` repository needs a token of its own, or
is read without one.

> **One deliberate exception:** `${VAR}` expansion in `packages.toml` request
> `headers` reads the **process environment only** (never the secrets file) —
> see [Headers and environment variables](behaviour.md#headers-and-environment-variables).

### Logging

bentoo writes its diagnostics — warnings about degraded paths, progress
detail, a failing command's cause — in two places on every run:

- **stderr**, one `key=value` line per diagnostic (`log/slog` text format,
  without a timestamp), for example
  `level=WARN msg="loading config: failed" err="..."`;
- **`$XDG_STATE_HOME/bentoo/logs/bentoo.log`** (`~/.local/state/bentoo/logs/bentoo.log`
  when `XDG_STATE_HOME` is unset), one JSON object per line with `time`,
  `level`, `msg` and the diagnostic's attributes, so a cron run can be read
  back with `jq`. The directory is created `0750` and the file `0600`; the
  file is appended to and never rotated (use `logrotate`).

The stderr level is set, in order of precedence, by `--quiet` (errors only),
`--verbose` (debug), then the `BENTOO_LOG_LEVEL` environment variable
(`debug`, `info`, `warn` or `error`, any case), and is `info` otherwise. The
file always records `info` and above — `debug` too when the stderr level is
`debug` — so `--quiet` never empties it.

Every secret bentoo resolved (see [Secrets](#secrets)) is replaced with `***`
in both places, as is the value of any attribute whose key names a credential
(`*_token`, `*_password`, `*_secret`, `*_api_key`, `*_authorization`). A
command's own output — results, reports, prompts — is not a diagnostic: it is
not written to `bentoo.log`.
