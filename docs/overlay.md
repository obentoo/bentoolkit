# Bentoolkit overlay commands

Back to the [README](../README.md).

### Overlay Commands

#### Initialize Configuration

Initialize the bentoo configuration:

```bash
bentoo overlay init
```

#### Check Status

View pending changes in your overlay, grouped by category and package:

```bash
bentoo overlay status
```

Example output:
```
www-client/firefox:
  [M] firefox-128.0.ebuild
  [A] firefox-129.0.ebuild

app-misc/hello:
  [A] hello-1.0.ebuild
  [A] Manifest
```

Status codes:
- `[A]` - Added (new file)
- `[M]` - Modified
- `[D]` - Deleted
- `[R]` - Renamed
- `[?]` - Untracked

#### Stage Changes

Add files to the staging area:

```bash
# Add current directory (default)
bentoo overlay add

# Add specific files
bentoo overlay add app-misc/hello/hello-1.0.ebuild

# Add multiple paths
bentoo overlay add app-misc/hello/ www-client/firefox/

# After `bentoo overlay autoupdate --apply`: stage only what the apply wrote
bentoo overlay add --autoupdate
```

**After an autoupdate, use `--autoupdate`, never a bare `add`.** A bare `add`
stages every change in the checkout, so whatever another session left modified
rides into the autoupdate commit under its message (it happened on 2026-10-24:
unrelated validator code was published inside three autoupdate commits).
Every bump `--apply` publishes, and every directory a standalone
`overlay autoupdate --clean` sweeps, records the paths it changed — the package
directory, its `metadata/md5-cache` entries, `.autoupdate/packages.toml` and
the cooldown block (`profiles/package.mask`, `.autoupdate/cooldown.unmask`,
including the cooldown release at the start of an apply) —
with their content hash, in `<git-dir>/bentoo/autoupdate-written.json` (one per
worktree, never tracked). `overlay add --autoupdate` stages exactly those paths
and lists every other change as left unstaged. It takes no paths, and exits 1
when:

- a recorded path changed since the apply (`changed-since-apply`) or already
  held uncommitted changes before it (`dirty-before-apply`): it is left
  unstaged and kept in the record, the others are staged — review it and stage
  it by hand if it is right;
- there is no record (`no autoupdate record`): nothing is staged;
- the index already holds a path the autoupdate did not write: nothing is
  staged — unstage it with `git restore --staged <path>` and run again.

#### Commit Changes

Commit staged changes with automatic message generation:

```bash
# Interactive commit with auto-generated message
bentoo overlay commit

# Provide custom message (skips auto-generation)
bentoo overlay commit -m "Custom commit message"
```

The tool automatically generates commit messages based on changes:

| Change Type | Message Format |
|-------------|----------------|
| New package | `add(category/package-version)` |
| Remove package | `del(category/package-version)` |
| Modify package | `mod(category/package-version)` |
| Version bump | `up(category/package-oldver -> newver)` |
| Version downgrade | `down(category/package-newver -> oldver)` |

Multiple changes are grouped:
```
add(www-client/{firefox-129.0, chrome-120.0}), up(app-misc/hello-1.0 -> 2.0)
```

Package variants (like `-bin` packages) are grouped with nested braces:
```
up(app-misc/{hello{,-bin}-1.0 -> 2.0})
```

The overlay's pre-commit hook runs inside `git commit`, and it can take more
than a minute when `profiles/` is staged (it resolves the profile matrix). The
commit therefore has its own time limit, `overlay.commit_timeout` in seconds
(default 1800 = 30 minutes), not the one-minute limit of the other local git
steps. When the limit fires, git, the hook and everything the hook started
get SIGTERM, and SIGKILL 5 s later, so nothing keeps running behind the error.

#### Push Changes

Push committed changes to the remote repository:

```bash
bentoo overlay push
```

#### Rename Ebuilds

Bulk rename ebuilds from an old version to a new version across a package:

```bash
bentoo overlay rename <category>:<package-pattern>:<old-version> => <new-version>
```

Example:
```bash
bentoo overlay rename app-misc:hello:1.0 => 2.0
```

#### Regenerate Manifests

Regenerate `Manifest` files for one or more packages. By default the
existing `Manifest` is moved aside before `pkgdev` runs (clean regen),
and restored automatically if `pkgdev` fails. Runs as the current user —
no `sudo` required.

```bash
# Whole overlay
bentoo overlay manifest

# All packages in a category
bentoo overlay manifest app-editors

# Single package
bentoo overlay manifest app-editors/zed

# Preview only
bentoo overlay manifest --dry-run app-editors

# Skip the clean step (let pkgdev reconcile in place)
bentoo overlay manifest --keep app-editors/zed
```

Requires `dev-util/pkgdev`.

#### Show Diff

Show the diff of uncommitted or staged changes:

```bash
bentoo overlay diff

# Show diff for a specific path
bentoo overlay diff app-misc/hello/
```

#### Show Commit Log

Display the overlay's commit history:

```bash
bentoo overlay log
```

#### Pull Upstream Changes

Fetch the configured remote and integrate the current branch's upstream:

```bash
bentoo overlay pull
```

The integration is fast-forward only by default: if the overlay has diverged
from its upstream, the pull refuses rather than writing a merge commit. Pick a
strategy explicitly when it has:

```bash
bentoo overlay pull --rebase   # replay local commits on top of the upstream
bentoo overlay pull --merge    # accept a merge commit
bentoo overlay pull --dry-run  # report what would be integrated, change nothing
```

The upstream comes from the branch that is checked out, not from the remote's
default branch, so pulling on a work branch never drags `master` into it. A
branch with no upstream is an error, not a silent fallback.

Uncommitted changes do not stop a fast-forward: git refuses it, touching
nothing, only when the new commits write one of the changed files, and the error
names them. `--rebase` and `--merge` need a clean worktree, because a conflict
would mix with the local work. `--autostash` works with all three: git sets the
changes to tracked files aside, integrates, and puts them back. If they conflict
with what was pulled they stay in `git stash`, and the command says so and exits 1.

`bentoo overlay sync` remains as an alias for this command.

#### Compare with Upstream

Compare your overlay packages with upstream repositories to find outdated packages:

```bash
# Compare with official Gentoo (default)
bentoo overlay compare
bentoo overlay compare gentoo

# Compare with GURU (Gentoo User Repository)
bentoo overlay compare guru

# Use git clone instead of API (avoids rate limits)
bentoo overlay compare --clone
bentoo overlay compare guru --clone
```

This command will:
- Scan your local Bentoo overlay for all packages
- Query the specified upstream repository (via API or git clone)
- Compare versions using Gentoo's version comparison rules
- **Automatically ignore live ebuilds** (versions with `9999`)
- With the tree on disk (`--clone` or `provider: local`), measure each package
  only against the upstream versions it can honestly be compared with: a
  version with no `amd64`/`~amd64` keyword (a snapshot, an unkeyworded
  revision, a `9998` live ebuild), a version in another main `SLOT`, or one
  `profiles/package.mask` masks is set aside. Our `atkmm:0` 2.28 is therefore
  no longer "behind" ::gentoo's `atkmm:2.36`. The finding sentence names the
  version that was set aside, and when nothing survives the newest version is
  used, as before. The API providers carry no ebuild content and always compare
  against the newest version
- Display a table of outdated packages

**A checkout behind its upstream.** Before it scans, compare counts the commits
the checked-out branch lacks from its upstream (`HEAD..@{u}`, as `bentoo
overlay pull` does). When there are any, it warns on stderr, naming the count
and `bentoo overlay pull`: every verdict below describes the stale tree, so a
bump already merged upstream reads as "needs rebase". A plain compare only
warns. `--realign --depth`, which can publish realignments, is refused unless
`--allow-behind` is given.

A plain compare reads the remote-tracking ref as the last fetch left it, which
may itself be stale; the warning says so. `--fetch` refreshes it first
(`overlay.remote`, bounded to 60 seconds), and `--realign --depth` does so by
default (`--fetch=false` skips it); a failed fetch warns once and the count
uses the local ref. A fetch younger than `overlay.fetch_ttl` (default 10
minutes, read from the mtime of the checkout's `FETCH_HEAD`) is reused instead
of fetching again; an explicit `--fetch` always fetches, and `fetch_ttl: 0`
turns the reuse off. A diverged checkout (ahead and behind) counts as
behind. An overlay that is not the top of a git checkout, a detached `HEAD` and
a branch with no upstream skip the check (logged at DEBUG).

**Built-in Repositories:**

| Name | Description | Provider |
|------|-------------|----------|
| `gentoo` | Official Gentoo repository (default) | GitHub API |
| `guru` | Gentoo User Repository | GitHub API |

Example output:
```
Scanning Bentoo overlay at /var/db/repos/bentoo...
Found 142 packages in Bentoo overlay
Comparing with gentoo using GitHub API (gentoo/gentoo)...

Outdated Packages (Bentoo < Gentoo):
┌─────────────────────────┬──────────────┬────────────────┬────────────────┐
│ Package                 │ Category     │ Bentoo Version │ Gentoo Version │
├─────────────────────────┼──────────────┼────────────────┼────────────────┤
│ vscode                  │ app-editors  │ 1.107.1        │ 1.108.0        │
│ firefox                 │ www-client   │ 128.0          │ 129.0          │
└─────────────────────────┴──────────────┴────────────────┴────────────────┘

Total: 2 outdated packages
```

**Note:** Live ebuilds (versions containing `9999`) are automatically ignored, as they represent bleeding-edge/git versions and not stable releases.

**Pairs that are not compared.** The content check reads our changes only
against the same version upstream, so a package whose two versions differ
(local `1.30.2_pre`, ::gentoo `1.30.2`) is refused by design. Such a package
is listed under "Not Compared: Versions Differ" (`not_compared` in the
`--export` JSON) and does not make the run incomplete. "Run Incomplete" and
"Left Without an Answer" (`unanswered`, counted by `not_evaluated`) are kept
for what the run set out to establish and could not: a lookup that failed, a
review that did not return, an ebuild that could not be read, a package never
reached.

**Copies ahead of ::gentoo still shaped as mirrors.** With a local ::gentoo
tree (`provider: local` or `--clone`), compare reads every overlay version
::gentoo does not carry, of a package ::gentoo does carry, and adds a
`mirror-ahead` finding when its `KEYWORDS` promises more than `~amd64` (a
`-* ~amd64` binary counts as `~amd64`; ::gentoo's multi-arch `~` keywords do
not) or it still carries the "Mirrored from ::gentoo" header. A bump usually
moves a whole stack at once, so the finding is not repeated on each row: the
block "Findings Shared by Many Versions" states each reason once, with the
count and every `category/package-version` it holds for (`shared_findings` in
the `--export` JSON). It is a finding only: the verdict, the schema and the
exit status are unchanged. An API provider has no content to read and never
produces it.

**Which registry line speaks for a row.** An atom can carry several registry
lines (`dev-cpp/gtkmm@3.24`, `dev-cpp/gtkmm@4`), each selecting its versions by
`:slot` and `series`. A `patched` declaration is printed only on a row whose
version its own line selects: the gtkmm 4.24.0 row, selected by the silent
`@4` line, prints no declaration, although `@3.24` still keeps the package out
of the removal lists. A difference from ::gentoo on such a row is reported as
undeclared.

**What nobody read.** The first block says how many comparisons went unread
and why (`unread_by` in the JSON: not requested, versions differ, refused,
failed). The warning wording appears only when a review failed or the content
check could not read an equal pair; otherwise one neutral line says the content
review was not requested — it reads only undeclared differences and runs unless
`--no-review` is passed or the `claude` CLI is missing.

**The summary's verdict line.** Every scanned package gets a verdict, and a
package ::gentoo does not carry is always `keep`: nothing upstream could
replace it. A plain run lists no row for those packages, so the summary counts
them in their own column instead of inside `keep`:

```
639 scanned · 408 in both · 231 only here
keep 404 · redundant 3 · needs rebase 1 · unknown 0 · only here, kept without comparison 231
```

`keep` now matches the Keep block, and the five columns sum to the scanned
total. The `--export` JSON keeps `verdicts.keep` as the full count (635 here)
and adds `verdicts.keep_only_local` (231), the part of it with no comparison
behind it.

**Redundant includes undeclared divergence, on purpose.** `redundant` is a
verdict about versions: ::gentoo ships ours (or a newer one) and no registry
entry declares a reason to keep our copy. A copy that differs from ::gentoo's
without a declaration therefore stays in the Redundant block, with its
difference in the DIFF column (`+2/-0`) and on its row ("undeclared divergence
… no entry declares why"). It is not a separate group because the fix is one of
two decisions only a person can take: declare the change (`patched`, which
moves it to Keep) or drop it. `overlay prune` makes that split by content
before it removes anything (Identical against Diverging, below).

**python3_15 mirrors ::gentoo overtook.** With the same local tree, compare
measures every SLOT whose best overlay ebuild lists `python3_15` against
::gentoo's best `amd64`/`~amd64`, unmasked version in the **same SLOT**. When
::gentoo's is higher (version or revision) and lacks `python3_15`, Portage
installs it and a python3_15 profile loses the package: the row gets a
`mirror-overtaken` finding and the verdict becomes `needs-rebase`, whatever
the version columns say. A declared mirror (the "Mirrored from ::gentoo" or
"Based on ::gentoo's" header, or the registry's `patched` text) that ::gentoo
caught up with — it lists `python3_15` at our version or above — gets a
`mirror-redundant` finding when our ebuild carries nothing else (no line
beyond `PYTHON_COMPAT`, `KEYWORDS` and comments, no `files/` entry that is not
::gentoo's bytes): the mirror can be retired. When it does carry more, the
finding is `mirror-kept` ("python3_15 now in ::gentoo; the mirror is kept
for: ..."): update the header and tags, never remove it. That needs the
difference to be ours beyond doubt — ::gentoo still carries our version, or a
`BENTOO-DIVERGENCE` tag declares it. A kept mirror that already did both
asks for nothing: when a comment line carries "python3_15 is no longer a
reason" and every reported divergence (the differing line, each `files/`
entry) sits in the span of a `BENTOO-DIVERGENCE` tag that declares more than
the python target — from the tag to the next blank line or tag — the detail
says the header and tags already say so, and `autoupdate --check` only logs
it at INFO. When ::gentoo dropped the version we
copied and lists `python3_15` in a higher one, a line of ours missing from
its ebuilds may be ::gentoo's own later edit: the finding is
`mirror-unattributed`, a retire candidate (or "cannot tell" for an ebuild
with no tag) to compare by hand. When both sides carry the same version and
::gentoo edited its ebuild after we copied it, the row still reads
`up-to-date`, and the finding is `mirror-stale`: it names the line only one
side has, and the mirror is to be re-derived from ::gentoo's ebuild. A newer
version in another SLOT is not an overtake. `bentoo overlay autoupdate --check` reports
the same and queues the re-mirror (see
[When ::gentoo overtakes a mirror](autoupdate.md#when-gentoo-overtakes-a-mirror)).

**Copies whose exit condition is met.** A `patched` text often says when the
copy can go: "once ::gentoo ships >=1.4.0", "once it ships the version carried
here with python3_15". With the local tree, compare checks that sentence: when
::gentoo's best visible version in the same SLOT is at or above both the
version named and ours (and lists `python3_15`, if asked), the row gets an
`exit-condition-met` finding. The verdict stays `keep`, because the copy may
have gained another reason since: compare the two, then retire it. A condition
with more to it ("with Signalsmith handled", ", unless …") is left to you.

**Copies kept for users of stable keywords.** A security fix backported to an
old line is below ::gentoo's newest version on purpose: users who accept only
stable keywords cannot install that one. Say so in the `patched` text with the
words "for users of stable keywords", and compare checks it against the local
tree. While our ebuild is `amd64` and ::gentoo's best `amd64` version in the same
SLOT is below it, the verdict is `keep` instead of `needs-rebase`, with a
`kept-for-stable` finding that names both versions. Once ::gentoo stabilises our
version or a newer one, the finding is `exit-condition-met`. A `~amd64` version
does not meet an exit condition written in the same text.

**Options:**

| Flag | Description | Default |
|------|-------------|---------|
| `--clone` | Use git clone instead of API | false |
| `--cache-dir` | Directory to cache data | `~/.cache/bentoo/compare` |
| `--no-cache` | Disable caching | false |
| `--timeout` | HTTP request timeout (seconds) | 30 |
| `--token` | Auth token for API provider | - |

**API vs Git Clone:**

| Mode | Pros | Cons |
|------|------|------|
| API (default) | Fast, no disk space | Rate limited (60/hour or 5000/hour with token) |
| Clone (`--clone`) | No rate limits, always fresh | Slower first run, uses disk space |

**Rate Limits (API mode):**
- Without token: 60 requests/hour
- With token: 5,000 requests/hour

**Using a GitHub Token:**

You can provide a token three ways, in **priority order** (`--token` >
per-repo > global):

1. **Command line flag** (highest priority):
   ```bash
   bentoo overlay compare --token ghp_xxxxxxxxxxxx
   ```

2. **Per-repository secret** — `BENTOO_REPO_<NAME>_TOKEN` for a custom
   repository (`<NAME>` = the repo's config key uppercased, every character
   outside `[A-Z0-9]` replaced by `_`). See [Secrets](configuration.md#secrets).

3. **Global token** — the `GITHUB_TOKEN` (or `GH_TOKEN`) environment variable,
   or a matching line in the secrets file:
   ```bash
   export GITHUB_TOKEN=ghp_xxxxxxxxxxxx
   bentoo overlay compare
   ```

`config.yaml` no longer holds a token — the value is resolved once through the
secrets chain (see [Secrets](configuration.md#secrets)).

To create a token: Go to GitHub Settings → Developer settings → Personal access tokens and generate a new token. No scopes are required (public repository access only).

**Custom Repositories:**

You can define custom repositories in your configuration file:

```yaml
# ~/.config/bentoo/config.yaml
repositories:
  # GitLab repository
  gentoo-gitlab:
    provider: gitlab
    url: https://gitlab.gentoo.org/repo/gentoo
    branch: master

  # Custom GitHub overlay. For a private repo, put the token in the secrets
  # file as BENTOO_REPO_MY_OVERLAY_TOKEN — it is never stored in config.
  my-overlay:
    provider: github
    url: myuser/my-overlay

  # Generic git repository
  local-mirror:
    provider: git
    url: https://git.example.com/overlay.git
    branch: main

  # Local on-disk tree (read in place, no clone) — required by
  # `overlay autoupdate --revive`, which seeds a base ebuild off ::gentoo
  gentoo:
    provider: local
    path: /var/db/repos/gentoo
```

`url` is required for `github`, `gitlab` and `git`; `path` for `local`. For
`github` it is `org/repo` or `https://github.com/org/repo`. A repository without
one is refused before anything is compared.

With `provider: git` or `--clone` the repository is downloaded once, before the
first package is compared, into `~/.cache/bentoo/repos/<name>`, and updated when
that copy is more than a day old. If the download fails, compare stops there and
exits 1.

Then use them:
```bash
bentoo overlay compare my-overlay
bentoo overlay compare gentoo-gitlab --clone
```

#### Prune Redundant Packages

`overlay compare` recommends; `overlay prune` acts on the recommendation — but
never on the recommendation alone.

```bash
# Plan the whole overlay. Removes nothing.
bentoo overlay prune

# Restrict the plan
bentoo overlay prune app-editors
bentoo overlay prune app-editors/zed

# Carry the plan out
bentoo overlay prune --apply
```

**The verdict does not authorise the removal.** A verdict is a statement about
*versions*: "::gentoo ships the same or more". Whether deleting our copy loses
anything is a statement about *content*. Measured on the live overlay: of the 74
packages `compare` calls `redundant`, **8 carry real local changes nobody
declared** — `kwin`, `plasma-desktop` and `nodejs` among them. A prune driven by
the verdict alone deletes work.

So the verdict only selects the candidates, and a byte comparison decides: every
version the two trees share must match, and the whole `files/` tree with it.
`Manifest` and `metadata.xml` are never compared — the first holds distfile
hashes that differ by revision, the second differs by maintainer on every
package we carry.

The plan prints three groups, and every package in them carries its reason:

| Group | What it is | Removed by |
|---|---|---|
| Identical | our copy holds nothing of ours | `--apply` |
| Diverging | an **undeclared** difference the byte comparison found | `--apply --include-patched` |
| Refused | no flag on this command removes these | nothing |

**A package whose registry entry declares `patched` is Refused, not Diverging.**
The declaration already makes `overlay compare` call it `keep` rather than
`redundant`, and this command never removes a package the verdict refused —
`--include-patched` does not reach it. If such a copy is genuinely obsolete,
clear its declaration first; that is `overlay analyze`'s business, and it leaves
a record of the decision.

**Options:**

| Flag | Description | Default |
|------|-------------|---------|
| `--apply` | Carry out the plan | false (plan only) |
| `--include-patched` | Also remove undeclared divergence, discarding that work | false |
| `--keep-registry` | Leave `.autoupdate/packages.toml` untouched | false |
| `--delete-registry` | Delete the removed packages' registry entries instead of disabling them | false |
| `--yes` | Skip the identical batch's confirmation | false |

The provider flags (`--clone`, `--cache-dir`, `--no-cache`, `--timeout`,
`--token`, `--sync`) are inherited from `overlay compare`.

**`--yes` does not cover `--include-patched`.** The two batches are two
decisions, and `--apply` asks about them separately. `--yes` answers for the
identical batch, which loses nothing — every byte is already in ::gentoo, so the
worst case is a re-sync. It does **not** answer for the diverging batch, and a
session with no terminal is refused there outright, `--yes` or not: that flag
exists so a scripted run can proceed unattended, and discarding the only copy of
something is not a decision a script may take on its own.

A removal deletes the whole package directory and then **disables** every
`.autoupdate/packages.toml` entry of that atom — all of them, since 90 of the
registry's 321 atoms carry more than one, and a half-disabled atom keeps updating
a package that is gone. Each entry gets `enabled = false` and
`disabled_by = "auto"`, the pair `--check` writes when an ebuild vanishes: the
overlay's rule is that a removed package's record is never deleted, because it
is the probe somebody already verified, and `"auto"` lets the reconciliation
re-enable it on its own if the package comes back. `--delete-registry` deletes
the entries instead; `--keep-registry` leaves the file untouched. The registry edit runs **after** the removals and only
for the packages whose directory actually went, so the file never claims a
removal that did not happen. One failed removal does not stop the rest; the run
reports it and exits non-zero.

**A local ::gentoo tree is required.** An API provider has no content to
authorise anything with, and fetching it would cost one rate-limited request per
package. Such a run refuses everything and says so, rather than comparing ~300
packages to reach a refusal that was certain beforehand:

```yaml
# ~/.config/bentoo/config.yaml
repositories:
  gentoo:
    provider: local
    path: /var/db/repos/gentoo
```

Nothing here commits or pushes. The overlay's own automation publishes, and a
prune that also committed would remove the window in which a wrong removal is
still local.

#### Autoupdate

Check for new upstream versions and apply them automatically:

```bash
# Check all packages configured in packages.toml
bentoo overlay autoupdate

# Check a specific package
bentoo overlay autoupdate app-misc/hello

# Check the registry itself against the record model (read-only)
bentoo overlay autoupdate --lint

# …and repair what has a mechanical fix (prints the diff, then asks)
bentoo overlay autoupdate --lint --fix
```

`--lint` reports every record missing its `# END` marker or its `comments`
field, every comment left floating outside a record, every record whose fields
are semantically invalid, and every deviation from the closed field set — an
unknown or retired key, a redundant `enabled = true`, fields out of the
canonical order, an entry tracking commits with no `base_from` (whose base
version can freeze unnoticed), or an enabled entry that probes
`gitweb.gentoo.org` with no `fallback_url` (it answered 502 for days in
December 2026, and a gitweb outage then turns the check into an error; the
`gentoo/<repo>` GitHub mirror carries the same tags). It exits non-zero, so it doubles as a pre-commit
gate on the registry.

It also reads the mirror guard block of `profiles/package.mask` (`# BEGIN
bentoo-mirror-guard` … `# END bentoo-mirror-guard`) and fails on a stale line:
a package or SLOT the overlay no longer mirrors (the mask hides ::gentoo's
versions with nothing of ours in their place), a mirror that no longer lists
`python3_15`, a bound below our current mirror, a line not qualified
`::gentoo`, or one not of the form `>cat/pkg-PVR:SLOT::gentoo`.

`--fix` repairs one kind of guard line: a bound below our mirror is moved to
our best version in its SLOT, the move an apply makes when it publishes (see
[the mirror guard follows the bump](autoupdate.md#the-mirror-guard-follows-the-bump)).
It prints each line before and after, and writes behind the same gate as the
registry repair: `--yes`, or a yes at an interactive terminal. Every other
stale line needs a person and is left as written. The exit code describes the
block after the run: a line `--fix` could not or did not move still fails with
`profiles/package.mask: N stale mirror guard line(s)`, and no `OK` line is
printed.

`--fix` repairs the deviations that have one right answer: the retired `binary`
key becomes `type = "bin"` (or is dropped where `type` is already there), a
redundant `enabled = true` goes, and fields are reordered. It never guesses —
an unknown key and a missing `base_from` are reported and left to a human,
because a wrong name may be a misspelling or a concept that does not exist, and
choosing between `base_from = "file"`, `"tag"`, `"commit_message"` and `"none"`
depends on where upstream versions itself — or whether it versions itself at
all.

The repair is textual: your quoting, spacing and every `comments` block come
through byte for byte. Before writing it reparses the result and compares it
record by record against the original, aborting without writing on any
difference outside those transformations. **The write is gated behind the diff
and a confirmation** — `packages.toml` is tracked in the overlay's git, so a
repair written unattended reaches origin with the next commit and push. bentoo
itself does not commit or push it (see
[What autoupdate commits and pushes](autoupdate.md#what-autoupdate-commits-and-pushes)).
Use `--yes` only when you mean that; a piped or scripted run without it prints the diff and writes nothing.

The autoupdate system reads version schemas from `packages.toml` in your overlay root, fetches upstream sources, and updates ebuilds when a new version is found.

#### Required Interpreter Targets

An overlay that moves to a new interpreter — `PYTHON_SINGLE_TARGET="python3_15"`
and nothing else — can no longer install a `python-single-r1` package whose
`PYTHON_COMPAT` omits it: every `python_single_target_*` flag is off and emerge
stops with "The following REQUIRED_USE flag constraints are unsatisfied".
Declare the implementations the overlay requires in `.autoupdate/targets.toml`:

```toml
[required]
python_targets = ["python3_15"]
python_single_target = ["python3_15"]
# also: lua_targets, lua_single_target, ruby_targets

[[exempt]]
atom = "dev-python/example"
groups = ["python_targets"]
reason = "upstream fails on 3.15: <link>; reopen when it is fixed"
```

A group a package does not use is never checked, and every exemption needs a
reason. Two consumers read the file:

```bash
# Every package whose best visible version (overlay or ::gentoo) lacks one
bentoo overlay targets
bentoo overlay targets --all     # every ::gentoo package, not only those the overlay carries
bentoo overlay targets --json
```

A row that says `overtaken` means ::gentoo published a higher version than the
overlay's mirror and that version drops the implementation: Portage picks it,
so the fix is to bump the mirror. Only versions keyworded `amd64`/`~amd64`
count; masks are not read. The command exits `1` while any package has a gap.

`overlay autoupdate --apply` runs a `required-use` gate on every staged
candidate. It **fails** — the bump is not promoted — when the candidate drops
an implementation a published version of the same package offers. A gap the
published versions already have is a warning, not a refusal: refusing would
keep an older version that is no more installable. The gate also reads the
dependency pre-check: an `emerge -p` refused for a REQUIRED_USE constraint on a
required group fails the gate instead of counting as "could not be determined".
The exception is a refusal caused only by gaps the published versions share:
the bump is no worse than what is published, so it is not failed but waits
(`WAIT`, no build ran on this host), with the gap named in the reason. Upstream
must widen its `*_COMPAT` before a host enabling the required targets can build
it; the reason names the ebuild edit (`add python3_15 to PYTHON_COMPAT in the
ebuild`). The conditional form python-single-r1 prints behind a USE flag
(`python? ( exactly-one-of ( ... ) )`) reads the same way.

python-any-r1 generates no USE flag, so its gap never reaches REQUIRED_USE:
emerge picks the newest interpreter `PYTHON_COMPAT` allows and lists it as a
missing build dependency. When a missing `dev-lang/python` is outside the
required implementations and the candidate's `PYTHON_COMPAT` offers none of
them, the reason says so and names the edit (`widen PYTHON_COMPAT in the ebuild
to include python3_15`) instead of "install dev-lang/python-3.13…". The outcome
follows the same two readings: `WAIT` when the published versions share the
gap, a failed `required-use` gate when one of them offers a required
implementation. `overlay validate` words both cases the same way and keeps
them declined as the host's.


Use an LLM to analyze a package's upstream source and generate an autoupdate schema:

```bash
# Analyze a package and suggest a schema
bentoo overlay analyze app-misc/hello

# Provide a hint to guide the analysis
bentoo overlay analyze app-misc/hello --hint "version is in the releases page JSON"
```

The analysis output can be pasted into `packages.toml` as a starting schema for `autoupdate`.

### Typical Overlay Workflow

```bash
# Navigate to overlay
cd /var/db/repos/bentoo

# Create new ebuild
cp app-misc/hello/hello-1.0.ebuild app-misc/hello/hello-2.0.ebuild
# Edit the ebuild...

# Update manifest
ebuild app-misc/hello/hello-2.0.ebuild manifest

# Check status
bentoo overlay status

# Stage changes
bentoo overlay add app-misc/hello/

# Commit with auto-generated message
bentoo overlay commit
# Shows: "up(app-misc/hello-1.0 -> 2.0)"
# Press 'y' to confirm, 'e' to edit, 'c' to cancel

# Push to remote
bentoo overlay push
```
