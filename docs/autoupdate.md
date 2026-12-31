# Bentoolkit autoupdate

Back to the [README](../README.md).

### Autoupdate System

The autoupdate system automates version tracking by fetching upstream sources and comparing them against the overlay's current versions.

#### Schema Configuration (`packages.toml`)

Place a `packages.toml` file in the root of your overlay. Each entry — a
*record* — defines how to extract the version for a package:

```toml
["app-misc/hello"]
url = "https://api.github.com/repos/owner/hello/releases/latest"
parser = "json"
path = "tag_name"
comments = """
hello — GitHub release tag "vX.Y.Z" (the "v" is stripped before comparison).
"""
# END

["dev-libs/mylib"]
url = "https://example.com/releases"
parser = "regex"
pattern = 'mylib-([0-9.]+)\.tar\.gz'
comments = """
mylib — the download index; the pattern is anchored on the tarball name so a
changelog mention of an older version cannot win the first match.
"""
# END

["app-text/myapp"]
url = "https://example.com/downloads"
parser = "html"
selector = "a.release-tag"
comments = """
myapp — the download page's release badge; there is no JSON endpoint.
"""
# END
```

#### The record model

Two conventions hold the file together as it grows past a few hundred entries.
Both are checked by `bentoo overlay autoupdate --lint`.

**Every record ends with a `# END` line.** TOML has no block delimiter, and a
bare `[END]` table would not be one — it would parse as a package named `END`,
and repeated once per record, as a duplicate-table error that stops the whole
file from loading. A comment on the record's last line is the closest valid
equivalent, and it makes the boundary between two records explicit.

**Documentation lives in the `comments` field, never in a floating `#` line.**
This is not only tidiness. A comment sitting between two records belongs to
neither, so nothing says which one it describes; and comments do not survive a
rewrite — `bentoo overlay analyze --save` re-encodes the whole registry, which
used to erase every doc comment in it. As a field the text is data: it has an
owner, and it comes back out.

Write it as a TOML multi-line string starting with the package name, as the last
field of the record, and keep `[` off the start of any line inside it (the
raw-text editors that flip `enabled` scan for `[section]` headers and would read
such a line as one).

The one exception is the **file header**: the comment block before the first
record. It documents the model itself rather than any single package, so it can
live inside no record, and `--lint` leaves it alone. The exemption ends at the
first `[section]` header — a comment after that, between records or trailing the
last one, is reported as before.

##### Field order

Fields run bookkeeping → source → extraction → post-processing → transport →
classification → auxiliary substitution → doc. Omit what you do not need; never
invent a key — `PackageConfig` in
[`internal/autoupdate/registry/config.go`](../internal/autoupdate/registry/config.go) is the sole
authority on what parses, and a key it does not declare **fails the load**,
naming the record and the key. That is deliberate: `serie` instead of `series`
used to disable the release-line filter silently, which is exactly the failure
`series` exists to prevent.

The order below is not a style preference — it is the practice measured across
the overlay's records, encoded as `CanonicalFieldOrder` in
[`internal/autoupdate/registry/lint.go`](../internal/autoupdate/registry/lint.go). `--lint` reports a
record that deviates and `--lint --fix` reorders it, so this block and the
linter cannot disagree.

```toml
["category/package"]                # header: quoted, exactly as in the overlay; printable characters only
enabled = false                     # ONLY when false. Absent = enabled.
hold = true                         # ONLY when true. See "enabled vs hold".
track = "commit"                    # omit for tag/version tracking
url = "https://…"                   # REQUIRED — the endpoint being probed
mirrors = ["https://…"]             # same content as url, tried in order when it fails
parser = "json"                     # REQUIRED — json | regex | html | script
path = "tag_name"                   # REQUIRED for parser=json
pattern = 'name-([0-9.]+)\.tar\.xz' # REQUIRED for parser=regex (1 capture group)
selector = "a.release-tag"          # REQUIRED for parser=html (or xpath)
script = "@vendor.js"               # REQUIRED for parser=script (scripts/vendor.js)
transform = [['^v', ""]]            # ordered regex substitutions on the result
select = "max"                      # first (default) | max | last
min_age_days = 7                    # hold a candidate younger than this…
published_path = "time.{version}"   # …reading its publication time here (parser=json)
suffix = "_pre"                     # pre-release channel marker
suffix_when = '^26\.8\.'            # …applied only to a matching version
commit_sha_path = "[0].sha"         # REQUIRED with track="commit"
commit_message_path = "commit.message"
commit_version_pattern = 'sdk-([0-9.]+)'
base_from = "file"                  # where the base lives: file | tag | commit_message | none
base_url = "https://raw.…/VERSION"  # REQUIRED with base_from="file"
base_pattern = '^([0-9][0-9.]*)-devel'  # …1 capture group, the base version
base_tag_pattern = 'vulkan-sdk-([0-9.]+)'  # REQUIRED with base_from="tag"
pin_url = "https://raw.…/prepare.py"  # the consumer's file naming the commit it builds with…
pin_pattern = "fooRevision = '([0-9a-f]{40})'"  # …1 capture group; needs track="commit" and hold
headers = { "User-Agent" = "bentoo-autoupdate" }
timeout = 60                        # seconds, only for reliably slow hosts
meta = { fetch_url = "https://…" }  # authenticated fetch; NEVER a secret
type = "bin"                        # ONLY to override the -bin/RESTRICT heuristic
series = '^1\.28\.'                 # REQUIRED when the dir holds two release lines
aux_var = "MY_BUILD"                # free-text ebuild var kept in sync…
aux_pattern = 'esr-bb([0-9]+)'      # …always paired with aux_var
aux_url = "https://…/{version}/x"   # …read aux_pattern here instead of url
requires = { "dev-lang/dart" = { pattern = '…"{version}"…"([^"]+)"', pin = "~" } }  # pins moved with the bump
comments = """…"""                  # REQUIRED — the doc, always last
# END
```

There is no `binary` key. It was retired: nothing ever read it, and `type`
classifies. `--lint --fix` migrates a record still carrying it.

`meta` is **not** documentation-only, whatever an older comment may have said.
The applier reads a typed `fetch_*` sub-schema out of it for gated downloads,
and `--lint` validates it, because a typo in `fetch_serial_env` used to disable
the download without a word. The rule about secrets stands: reference an env
var, never the value.

A record may only send variables named `BENTOO_FETCH_*`: `fetch_serial_env` and
every variable in `fetch_form_env` must begin with that prefix and use only
letters, digits and underscore, or the record is refused before anything is
resolved — by the sweep, by `bentoo distfile` and
by `--lint`, with the same message. The rule reads the name only, so the error
is the same whether the secret exists or not. It is a namespace, not a binding:
a record sends its `BENTOO_FETCH_*` values to its own `fetch_url`, and any record
may name any `BENTOO_FETCH_*` variable. So when you review a `packages.toml`
change that sets or changes `fetch_url`, `fetch_serial_env` or `fetch_form_env`,
check that the `fetch_url` is a host you trust with those values.

| Key | Required | Meaning |
|---|---|---|
| `fetch_url` | **yes** — it is the trigger | The form action / endpoint. Without it the whole block is inert, which is why `--lint` refuses a `fetch_*` key beside a missing or blank one. Must be an absolute `http(s)://` URL with a fixed host. May carry `{id}` (see the id lookup below) — in the path or query only, so an upstream value can never choose the host |
| `fetch_filename` | **yes** | Destination name, `{version}` substituted. Must equal the basename the ebuild's `SRC_URI` expects, or the Manifest will not match |
| `fetch_method` | no — defaults to `post` | `post` or `get` |
| `fetch_body` | no — defaults to `form` | `form` (urlencoded) or `json`. In `json` the values of `fetch_form` become a JSON object: exactly the literals `true` and `false` become booleans, **everything else stays a string** (so a postcode is not silently turned into a number) |
| `fetch_form` | no | The other fields, always written urlencoded (`platform=linux&submit=Go`) whichever encoding is sent. A repeated key is refused under `fetch_body = "json"`, since a JSON object holds each key once |
| `fetch_response` | no — defaults to `file` | `file` (the reply IS the distfile) or `url` (the reply is the address to download from) |
| `fetch_content_type` | no | Content type the **finished** file must carry, e.g. `application/zip` |
| `fetch_min_bytes` | no | Smallest believable size for the finished file. Checked on the bytes actually written, so a truncated transfer fails too |
| `fetch_serial_env` | no — **but only together with** `fetch_serial_field` | Name of the env var holding the serial. Must begin with `BENTOO_FETCH_` and use only letters, digits and underscore; an unprefixed name refuses the record, naming the `BENTOO_FETCH_` name to rename it to, and any other character refuses it as not a variable name |
| `fetch_serial_field` | no — **but only together with** `fetch_serial_env` | Form field the serial is submitted in |
| `fetch_id_url` | no — **but only together with** `fetch_id_pattern` | Where the vendor publishes the per-release download id (`{version}` substituted). Same rule as `fetch_url`: absolute `http(s)://`, `{version}` in the path or query only |
| `fetch_id_pattern` | no — **but only together with** `fetch_id_url` | Regex over that body with **1 capture group**, the id. `{version}` is substituted **quoted**, so `21.1` matches `21.1` and not `2101` |
| `fetch_form_env` | no | Form fields whose VALUES come from the [secrets](configuration.md#secrets) chain, written `field=VARIABLE_NAME` and urlencoded like `fetch_form`. Refused with `fetch_method = "get"`, and refused for a field `fetch_form` or `fetch_serial_field` already claims. Every variable must begin with `BENTOO_FETCH_` and use only letters, digits and underscore; the refusal lists each other name with its field |
| `fetch_timeout` | no — defaults to 300 | Seconds for the whole download |

##### When the form asks for a person, not a credential

A vendor may gate the download behind a *registration* form: name, e-mail,
telephone, address. None of that can go in `fetch_form` — `packages.toml` lives
in the overlay, and the overlay is public. `fetch_form_env` states the field
names and, for each, the **name of the variable** holding the value:

```toml
fetch_form_env = "firstname=BENTOO_FETCH_BMD_FIRSTNAME&lastname=BENTOO_FETCH_BMD_LASTNAME&email=BENTOO_FETCH_BMD_EMAIL&phone=BENTOO_FETCH_BMD_PHONE&street=BENTOO_FETCH_BMD_STREET&city=BENTOO_FETCH_BMD_CITY&state=BENTOO_FETCH_BMD_STATE&zip=BENTOO_FETCH_BMD_ZIP"
```

Each value is resolved at fetch time through the same chain as the serial —
environment variable, then `~/.config/bentoo/secrets`, then `/etc/bentoo/secrets`
— so every operator sends their own details and the record carries none. All of
them are resolved **before** the first request goes out, so a missing variable
is reported naming both the variable and the field it belongs to, rather than
halfway through a submission the vendor has already recorded.

Resolved values are removed from any error text the download produces, the
serial always and the rest once they are at least four characters long: a
two-character value identifies nobody on its own, and substituting it would
blank out fragments of the very message you need.

The combination with `fetch_method = "get"` is **refused**, not discouraged: a
GET puts every field in the query string, where the vendor's access log, every
proxy in between and your own shell history all keep it.

##### When the reply is a URL and not the file

Some endpoints answer the form with a short `text/plain` body holding a signed
CDN address, not with the archive. Written to disk as-is that becomes a
few-hundred-byte "`.zip`" that `pkgdev` digests without complaint — **a green
Manifest for a file that is a sentence**. `fetch_response = "url"` is what turns
that reply into a second request for the real file.

Independently of the setting, the finished response is guarded: a textual
content type (`text/*`, `application/json`, `application/xml`) is never a
distfile and is refused, naming `fetch_response` as the fix. Signed URLs are
short-lived — three hours on the endpoint this was built against — so the two
legs always run back to back; a refusal from the CDN says so rather than
blaming the serial.

The address in the reply is the vendor's word, so it must be `https://` and
must not lead to this machine, a private network or a link-local address
(`169.254.169.254`, the cloud metadata service, among them). The URL is checked
as written, again at every redirect, and, without a proxy, against the address
its name resolves to when the connection opens.

##### When the endpoint id changes every release

A vendor that mints a fresh download id per release makes a hardcoded
`fetch_url` correct until the next bump, and then quietly serves the *previous*
version's installer under the new version's name. `fetch_id_url` +
`fetch_id_pattern` resolve the id at fetch time and substitute it into `{id}`:

```toml
# One line: TOML inline tables do not wrap, and `--lint` reads this record model.
meta = { fetch_url = "https://vendor.example/api/register/us/download/{id}", fetch_body = "json", fetch_response = "url", fetch_content_type = "application/zip", fetch_min_bytes = "1000000000", fetch_filename = "Example_{version}_Linux.zip", fetch_form = "product=Example&platform=Linux&policy=true", fetch_id_url = "https://vendor.example/api/support/us/downloads.json", fetch_id_pattern = '"Linux":\[\{"downloadId":"([^"]+)","downloadTitle":"Example {version}"' }
```

Read it in order: look the id up in the catalogue, `POST` the form as JSON to the
endpoint that id names, treat the reply as the URL of the real file, and refuse
anything that comes back which is not a zip of at least a gigabyte.

A redirect is also refused on the form leg, and deliberately: a `301`/`302`/`303`
makes every HTTP client reissue the `POST` as a `GET` **and drop the body**, so
the vendor sees a request carrying none of the form. The old error blamed the
serial for that, which was wrong in both fact and remedy; `307`/`308` preserve
the body and are followed normally.

The serial pair is optional because not every gated download is gated by a
*credential*: a vendor may hand the file to whoever submits the form. Declaring
**one half alone is an error**, and deliberately so — it describes a request
that cannot be built (an env var with no field to carry it, or a field with no
value to put in it), and letting it pass would submit the form without the
credential it was configured to carry. A gated endpoint answers that with its
login page, which is a 200-response body, not an error.

A record carrying these keys is also what makes
[`bentoo distfile fetch`](distfiles.md#fetch-a-gated-distfile) work for the *user* of the
package, not just for the maintainer's sweep.

##### Rules that are not obvious from the field list

- **Regex values** (`pattern`, `aux_pattern`, `commit_version_pattern`,
  `base_pattern`, and the left side of every `transform` rule) use TOML
  **literal** strings `'…'`. A basic string `"…"` rejects `\.` and `\d`
  outright. Replacements use basic strings.
- **Where the base version comes from** (`track = "commit"` only). The
  `_p<date>`/`_pre<date>` suffix is derived from the current ebuild, but the
  `X.Y.Z` in front of it needs a source, and `base_from` names it:
  - `"file"` — fetch `base_url`, apply `base_pattern`. **Prefer this.** One
    request, no window, no pagination; use it whenever upstream versions itself
    in-tree (`crates/zed/Cargo.toml`, mesa's `VERSION`, `meson.build`,
    `CMakeLists.txt`). Go anchors `^`/`$` to the whole body, so a version
    declared mid-file needs `(?m)`.
  - `"tag"` — fetch a tag listing (`…/git/refs/tags` on GitHub,
    `…/repository/tags` on GitLab) and take the highest version matching
    `base_tag_pattern`. Use it when the scheme **the ebuild uses** exists only
    as tags: glslang and spirv-\* version themselves `2026.3`/`1.5.5` in-tree
    while the overlay tracks `vulkan-sdk-X.Y.Z.W`. Always anchor the pattern to
    one tag family — these repos carry four or more at once, and an unfiltered
    ranking picks `khronos-master-20141209` for vulkan-loader.
  - `"commit_message"` — the older scan via `commit_version_pattern`. Correct
    only when upstream announces releases in commit titles **and** commits
    slowly enough that the bump stays inside the fetch window. That window is
    measured in commits, not days: `per_page=50` covers ten months of
    Vulkan-Headers but 1.3 days of zed.
  - `"none"` — the upstream publishes no version at all: no usable tag, nothing
    in-tree, nothing in the commit titles. The base is a constant you chose
    (conventionally `0`) and only the snapshot suffix moves. It resolves nothing
    at check time, so `base_url`, `base_pattern`, `base_tag_pattern` and
    `commit_version_pattern` must all be absent — declaring one alongside it is
    a contradiction, not dead weight.

    Say it out loud rather than leaving `base_from` off. The two read
    identically to the checker but not to a human, and `--lint` cannot tell
    "nobody declared the source" from "there is no source to declare" unless the
    second says so: `sci-ml/ik_llama-cpp` (one tag, `t0002`, a prerelease a year
    behind an active HEAD) and `sys-apps/asus-ec-sensors` (one stale `v0.1.0`,
    board support landing as plain commits) were the only two records the rule
    reported across 411, and both were right all along.
  - Absent — the legacy form of `"none"`, kept working for registries written
    before the field existed. It behaves identically; it just cannot say whether
    that was the intent, which is why `--lint` reports it.

  A declared source that resolves nothing is now a **check failure**, not a
  fallback. Six of the seven entries that carried a `commit_version_pattern`
  matched nothing — the pattern had been copied to sibling repos that never
  write it — and their bases froze up to seven releases behind while the
  `_p<date>` kept advancing, so the versions looked alive and were not.
  Pick the source that matches the scheme **the ebuild** uses: spirv-tools
  publishes `v2026.3` in `CHANGES`, but the overlay versions it on the
  `vulkan-sdk` scheme, so that file is the wrong source even though it parses.
- **`enabled` vs `hold`.** `enabled` is *bookkeeping the checker flips on its
  own*: it writes `enabled = false` when the ebuild vanishes from the overlay,
  and **deletes that line** when it reappears. The deletion is the point —
  enabled is the default, spelled by the key's absence, so writing
  `enabled = true` would state nothing the file did not already say and `--lint`
  reports it as redundant. `hold` is a *maintainer decision* ("present, but
  never auto-bump") that reconciliation never touches. A package needing manual
  work each release (patchset, pinned SHA, bootstrap compiler) takes `hold` —
  `enabled = false` would be silently reverted.

  The two differ at `--check` too. `enabled = false` skips the fetch entirely.
  `hold = true` on an enabled record does **not**: the record is fetched and
  compared like any other, **report-only**. When upstream is ahead, the row
  reads `on hold` with `hold = true: bump by hand`, and a note under the table
  counts them; nothing is queued, so no validation or build runs and
  `--apply` never sees it. An entry queued before the hold was set is dropped
  from `pending.json` by the next check; until then `--apply` refuses it
  (`Held:`). Upstream equal to the current version is plain up to date. A
  failed fetch is a check failure like any other, and the check never writes
  the record: a held package whose ebuild is gone is reported orphaned but not
  auto-disabled. A hold used to skip the fetch as well, so upstream's
  `net-im/telegram-desktop` 7.5.2 appeared in no report at all.

  `hold` also stops a revive: a removed package whose record keeps
  `hold = true` (with `enabled = false`) is a *declined* package, so
  `--revive-list`, `--check --revivable` and `--revive all` never list it, and
  `--revive <pkg>` reports it skipped without seeding anything. Drop `hold` to
  revive it on purpose.

  Every other removed package (disabled, no ebuild left in the overlay) is
  either an *orphan* or a *retirement*. It is an orphan only when the checker
  disabled it itself (`disabled_by = "auto"`). A record whose `disabled_by`
  states a reason ("::gentoo caught up"), or states none, is a retirement.
  `--revive-list` and `--check --revivable` list both, but only when
  upstream is ahead of ::gentoo's highest version: orphans under
  "Revivable Orphans", retirements under "Retired, Upstream Ahead of ::gentoo"
  with the recorded reason under each row. A retirement's reason ("::gentoo
  caught up") stops being true when upstream moves ahead again, and the list
  says so. `--revive all` revives orphans only: for each retirement it prints
  the exact `bentoo overlay autoupdate --revive <pkg>` command instead.
  `--revive <pkg>` revives either kind, since naming the package is the
  decision, and logs the reason it reverses. A revive that fails puts the
  package directory and `packages.toml` back as they were; one that succeeds
  keeps the new version only, not the ::gentoo ebuild it was bumped from.
  A scan with failed lookups ends with "The scan is incomplete" and how many
  packages it says nothing about, never with "Nothing to revive".
- **`min_age_days` is a minimum release age, not a hold.** The record is still
  fetched and compared; a candidate younger than `min_age_days` is reported
  `held` with its publication and eligibility times, and nothing is queued. It
  becomes a bump on the first run after it ages in, with no edit. Use it for a
  dependency that must not be adopted in the first days after it ships, when a
  broken or compromised release is usually caught and pulled.
- **The cooldown is not `min_age_days`.** `min_age_days` runs at `--check`,
  against the *upstream* release date, and keeps a young version out of the
  queue. The [cooldown](#the-autoupdate-cooldown) runs at `--apply`, against the
  date the version reached *this overlay*, and lets it in masked. A record can
  have both: the age gate holds first, and what passes it is still masked for
  the cooldown's days. They report differently — `held by min_age_days: …` in
  `--check`, the `Cooldown:` section in `--apply`.
- **User-Agent** is required by `api.github.com` and `crates.io` — always the
  literal `"bentoo-autoupdate"`. A browser UA is a last resort for a
  Cloudflare-fronted host, and the reason belongs in `comments`.
- **Regex returns capture group 1 of the FIRST match** on the raw body; anchor
  it so a page listing several releases cannot yield an older one, or use
  `select = "max"`.
- **Verify before committing.** Probe the real endpoint with
  `bentoo overlay autoupdate --check <category/package> --force`; never
  hand-write a record from a guessed URL shape.

#### Several release lines of one package (`series`)

An overlay routinely carries more than one ebuild per package, and **one entry
cannot track them all**: the scan takes the directory's highest version, so the
other lines are never bumped.

The `:slot` key suffix already covers the case where the lines are separate
SLOTs — see [Multi-slot packages](#multi-slot-packages). `series` covers the
other half: lines that **share a SLOT** and differ by version. `libreoffice`
keeps the stable 26.2 series beside the testing 26.8 one, both `SLOT=0`;
`zed-bin` keeps 1.13.1 stable beside 1.14.1_pre.

What the absence of it costs is worth stating plainly. With `zed-bin-1.13.1` and
`zed-bin-1.14.1_pre` both present and one entry tracking the stable channel, the
scan returns `1.14.1_pre` as "current" — so every stable release below `1.14.1`
compares *older* and reports "up to date". The stable line stops being updated,
and the silence looks like success.

Give each line its own entry, distinguished by an `@label` in the key, and let
`series` say which versions belong to it:

```toml
["app-office/libreoffice@stable"]
url = "https://downloadarchive.documentfoundation.org/libreoffice/old/"
parser = "regex"
pattern = 'href="([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)/"'
select = "max"
series = '^26\.2\.'
comments = """…"""
# END

["app-office/libreoffice@testing"]
url = "https://downloadarchive.documentfoundation.org/libreoffice/old/"
parser = "regex"
pattern = 'href="([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)/"'
select = "max"
series = '^26\.8\.'
suffix = "_pre"
comments = """…"""
# END
```

`series` narrows **both ends** of the comparison: which ebuild counts as the
entry's current version, and which upstream candidates survive selection. An
extraction path that yields a single value (first match, `script`, fallback,
LLM) never compares a version outside the series against an ebuild the entry
does not track. `--check` reports that package as **manual promotion**, with the
version upstream offers: the line moved on, and moving the entry with it is the
maintainer's call. Nothing is queued, and it is an answer rather than a failed
scan, so it leaves the exit code alone.

The `@label` is identity only — it makes the key unique and never reaches a
filesystem path or a `SLOT=` lookup. `@` rather than `:` because `:` already
means SLOT; both may appear (`net-libs/webkit-gtk:4.1@lts`). Two entries for one
package must differ by slot **or** series: a label alone filters nothing, and
`--lint` rejects it.

Note that with `series` the `suffix_when` below becomes unnecessary — the series
already delimits the line, so a plain `suffix = "_pre"` says the rest.

#### Pre-release channels (`suffix`)

Upstream numbering rarely says a release is a pre-release. LibreOffice publishes
`26.8.0.1` in its **testing** channel with a version string indistinguishable
from a stable one, so the bare value lands in the overlay as if it were a
finished release — and a bump silently drops the `_pre` the ebuild carried.

`suffix` declares the truth, and with it the ordering. Gentoo sorts `_pre` below
the bare version, so `26.8.0.1_pre` stays *older* than the eventual `26.8.0.1`
and the bump fires exactly when upstream promotes the release:

```toml
["app-office/libreoffice"]
url = "https://downloadarchive.documentfoundation.org/libreoffice/old/"
parser = "regex"
pattern = 'href="([0-9]+\.[0-9]+\.[0-9]+\.[0-9]+)/"'
select = "max"
suffix = "_pre"
suffix_when = '^26\.8\.'
comments = """
libreoffice — old/ lists the stable 26.2 line and the testing 26.8 one in one
index, and select=max always returns the latter, so suffix_when marks that line
(and only it) as _pre. The ebuild strips it back out for SRC_URI via
MY_PV="${MY_PV/_pre/}". When 26.8 is promoted to stable, drop suffix_when or
point it at the next development line.
"""
# END
```

`suffix_when` is what makes one endpoint serving several release lines
workable. Omit it when the probed URL **is** the pre-release channel: then every
version it yields is a pre-release and the suffix applies unconditionally.

The suffix is applied after `transform` and before comparison, so `select = "max"`
orders the values that will actually become the PV. It is idempotent — a version
upstream already marked (`2.0.0_rc1`) is left alone — and it cannot be combined
with `track = "commit"`, whose `_p<date>` snapshot suffix comes from the current
ebuild instead.

Valid values are the Gentoo suffixes, optionally numbered: `_alpha`, `_beta`,
`_pre`, `_rc`, `_p`. The ebuild must be able to strip the suffix when building
`SRC_URI`, since upstream's filenames do not carry it.

**Every version source is `https://`.** A `url`, mirror, `fallback_url`,
`aux_url` or `base_url` that is plain `http://` fails that package's check:
anyone on the network path could answer it and choose the version. A redirect
from https to http is refused too, with or without a credential. Only loopback
(`localhost`, `127.0.0.1`, `::1`) may be http.

**Supported parsers:**

| Parser | Required fields | Description |
|--------|----------------|-------------|
| `json` | `path` | JSON path to the version field (e.g. `tag_name`, `data.version`, `[0].name`): field names joined by `.`, array indexes as `[N]` with plain digits. A malformed path (`a..b`, `a[0]b`, `a[+1]`, a stray `]`) is refused when the registry loads and reported by `--lint`; the same rule applies to `commit_sha_path` and `versions_path`, where a leading `[*]` takes every item of an array |
| `regex` | `pattern` | Regex with one capture group matching the version |
| `html` | `selector` or `xpath` | CSS selector or XPath to the element containing the version |
| `script` | `script` | JavaScript evaluated against the rendered page (inline, or `@file.js` from `.autoupdate/scripts/`); its string result is the version. Needs a binary built with `-tags chromedp` and a Chrome or Chromium executable on `PATH` |

> **Regex parser caveat:** `regex` returns the **first** match in the response
> body, not the highest version. On a page that lists several releases (e.g. a
> directory listing), an unanchored pattern can capture an *older* version and
> cause the check to silently report "up to date". Prefer a JSON API endpoint
> that exposes the latest version directly, or anchor the pattern tightly to the
> single element that always holds the newest release.

> **Non-comparable versions:** before comparing, the extracted value is
> normalized (whitespace trimmed, a leading `v`/`version-`/etc. prefix
> stripped). If the result is still not a well-formed Gentoo-style version
> (e.g. an upstream tag like `INKSCAPE_1_4_4`, or `latest`), the check reports a
> **warning** and skips the package instead of treating it as "up to date" —
> this prevents a bad parser config from silently masking a real update. Fix the
> schema so it extracts a bare version string (e.g. add a `regex` that captures
> the digits, or point `path` at a cleaner field).

**Optional fields:**

| Field | Description |
|-------|-------------|
| `mirrors` | List of URLs serving the same content as `url`, tried in order when the one before fails and before `fallback_url`. Each is probed with the whole record (parser, `script`, `series`, `select`…) with `url` swapped. Credential headers are never sent to a mirror. A mirror that repeats `url` or an earlier mirror is refused, comparing scheme and host case-insensitively and ignoring one trailing `/`. Only the version fetch uses them: `base_url`, `commit_sha_path`, `aux_pattern` and `track = "commit"` still read `url`. A failure counts as a network failure (no registry repair offered) only when every source failed in transport. |
| `requires` | Packages this record pins at a version upstream publishes beside its own, as one inline table keyed by `category/package` (no version, slot or label): `requires = { "dev-lang/dart" = { pattern = '"version": "{version}",\s+"dart_sdk_version": "([^"]+)"', pin = "~" } }`. `pattern` has exactly one capture group; `{version}` is replaced by the detected version, which anchors the capture to the same release object. An optional `url` (with `{version}` only in the path or query; no credential header is sent) is read instead of the record's own. `pin` is `~`, `=` or `>=`. `--check` records the captured version and reports it as `present`, `pending` or `missing` (`waits for …`). `--apply` rewrites every atom of that package carrying that operator in the new ebuild — other operators and comments are left alone, and an ebuild with no such atom fails the bump — and waits, keeping the pending entry, while neither the overlay nor ::gentoo (`BENTOO_GENTOO_REPO`) holds the version. `--apply all` applies a required pending bump before the bump that needs it. |
| `aux_url` | Where `aux_pattern` reads `aux_var`'s value when it is not on the version page (a `latest.txt`, the release's `Cargo.lock` or `package.json`, a tag's commit). `{version}` is replaced by the detected upstream version and may appear only in the path or query. Credential headers are not sent to it. Requires `aux_var` and `aux_pattern`. The value `aux_pattern` captures, from either page, must be a plain token (letters, digits, `.`, `_`, `+`, `-`; at most 128 characters), and a `commit_sha_path` value a 40-character hex hash; anything else is the package's check error, never written into an ebuild. |
| `fallback_url` | Secondary URL to try if the primary fails. It keeps the record's `timeout`, `series`, `suffix`, `suffix_when` and non-credential headers. When it answers, the run logs a WARN naming both URLs and the primary's error, so a dead primary does not hide behind a green row |
| `fallback_parser` | Parser type for the fallback URL |
| `fallback_pattern` | Pattern/path for the fallback parser |
| `llm_prompt` | Instruction used to extract the version via an LLM. Consumed by `bentoo overlay analyze`, and by `bentoo overlay autoupdate --check` when an `llm.provider` is configured (the LLM is tried after the primary/fallback parsers). When no provider is configured, `--check` logs a Warn and skips LLM extraction. |
| `headers` | Custom HTTP headers. `${VAR}` is expanded only for allow-listed auth headers and allow-listed variables, and each credential is sent only to the hosts it is bound to (a mismatch fails that package's check) — see [Headers and environment variables](behaviour.md#headers-and-environment-variables). Example: `Authorization = "Bearer ${BENTOO_MY_TOKEN}"` |
| `timeout` | Per-operation budget (seconds) for **this** package — the total time spent fetching its version across all retry attempts. Use it for a reliably slow host so it gets extra retry headroom without slowing the whole batch. Absent/`0` uses the global budget derived from `autoupdate.http_timeout`. See [Timeouts](behaviour.md#timeouts). |
| `type` | `"bin"` for a binary package (validated by the `fetch` gate only), `"source"` for a source-built one. Only to **override** the auto-detection, which already reads the ebuild: `RESTRICT="bindist"`, or a `SRC_URI` that names a `-bin` archive (`${PN}-bin`, `-bin-`) of a binary format. A `-bin` dependency atom elsewhere in the ebuild is not evidence. Replaces the retired `binary` key; `--lint --fix` migrates a record still carrying it. |
| `series` | Regex restricting the entry to one release line — which ebuild counts as current, and which upstream candidates are eligible. For a package whose parallel ebuilds share a SLOT; see [Several release lines](#several-release-lines-of-one-package-series). |
| `suffix` | Gentoo pre-release suffix (`_alpha`, `_beta`, `_pre`, `_rc`, `_p`, each optionally numbered) appended to the detected version — see [Pre-release channels](#pre-release-channels-suffix). |
| `suffix_when` | Regex gating `suffix`: the suffix is appended only to a version matching it. Omit when the probed URL *is* the pre-release channel. |
| `min_age_days` | Minimum age, in days, of the upstream release before it is offered as a bump. A younger candidate is kept back: the current version stays, `--check` reports the package as `held` with the line `held by min_age_days: <version> published <time>, eligible <time>`, and nothing is queued. Only the newest version is considered — the gate never steps down to an older release that would pass. Requires `published_path`; absent/`0` means no gate. |
| `published_path` | JSON path, in the same response the version came from, to the candidate's publication time as an RFC 3339 string. `{version}` is replaced by the candidate and stays one member name even when the version holds dots, so npm's registry document reads `"time.{version}"`. A missing, non-string or unparseable time **holds** the candidate and the report says why. Requires `min_age_days` and `parser = "json"`. |
| `pin_url`, `pin_pattern` | For a library whose commit is chosen by the package that uses it. `pin_url` is that package's file naming the commit, `pin_pattern` a regex whose one capture group is the full 40-character hash. While the current ebuild holds that commit, the record is up to date, however far the library's branch has moved; once the pin moves, the update is reported `on hold` as before. A pattern that finds no full hash is the package's check error, never "up to date". Need each other, `track = "commit"` and `hold = true`: the bump is made by hand, to the pinned commit and not to the version shown, which is the branch's. The record's `headers` are not sent to `pin_url`. |
| `cooldown_with` | Packages (bare `category/package`, sorted, never the record itself) masked and released **together** with this one by the [cooldown](#the-autoupdate-cooldown): a pair that cannot be installed apart, such as `sys-apps/ai-jail` and `sys-apps/ai-jail-bin`. `--apply` also **publishes** the group together or not at all: a bump whose partner has a pending candidate this run does not publish stays WAIT, naming that partner, and `--clean` keeps a version the partner's newest ebuild, or its newest installable one, shares. Every target needs a record, and the relation is a clique — each member lists every other member — so the load and `--lint` fail naming both records of the first missing link. |
| `cooldown_days` | The [cooldown](#the-autoupdate-cooldown)'s delay for this record's release line, overriding the block's `days=`: `0` takes the package out of the cooldown (its promotions land unmasked), `1` to `3650` sizes the wait. Written on each entry as `days=N`. Members of one `cooldown_with` group must share the same value, and `0` cannot be combined with `cooldown_with` (a group is released whole). Set it with `bentoo overlay cooldown set` and drop it with `unset` instead of editing the file (see the cooldown commands below). It replaced `cooldown_exempt`, which now fails the load naming its replacement. |
| `cooldown_reason` | Why the record does not wait the block's days. Required with any `cooldown_days`, and refused without one — a shorter wait trades away the users' protection, so the registry records why. |
| `vendor_subdir` | Directory, relative to the source archive's top directory, holding `go.mod`, for a Go module below its repository root. The generated vendor tarball holds `<top>/<vendor_subdir>/vendor`. A clean relative path; absent means `go.mod` is at the top. |
| `mirror_distfile` | `true` makes `--apply` upload the bump's source archive to this overlay's distfile host before it publishes the ebuild. For an upstream that does not always serve the same bytes for one version. See [Mirrored archives](#mirrored-archives). |
| `comments` | The record's documentation, as its last field — see [The record model](#the-record-model). |
| `revision` | The `-rN` suffix to write on a freshly bumped ebuild. Only for multi-slot packages that use the revision to tell their SLOTs apart — see [Multi-slot packages](#multi-slot-packages). Absent/`0` writes a plain PV, which is what an ordinary package wants. |

#### The autoupdate cooldown

An overlay opts in by carrying a managed block in `profiles/package.mask`.
From then on every version `--apply` promotes lands **masked** and stays so
until it is released, so a broken bump never reaches a user's `emerge -u` before
someone has built it:

```text
# BEGIN bentoo-cooldown format=1 days=7
# Managed by `bentoo overlay autoupdate`. Edit with `bentoo overlay cooldown`, never by hand.
# cooldown since=2026-11-07T07:10:00Z origin=autoupdate group=sys-apps/ai-jail,sys-apps/ai-jail-bin line=sys-apps/ai-jail first=2026-11-07T07:10:00Z
=sys-apps/ai-jail-3.2.0
# cooldown since=2026-11-07T07:10:02Z origin=autoupdate group=sys-apps/ai-jail,sys-apps/ai-jail-bin line=sys-apps/ai-jail-bin first=2026-11-07T07:10:00Z
=sys-apps/ai-jail-bin-3.2.0
# cooldown since=2026-11-06T09:00:00Z origin=autoupdate line=app-editors/zed@preview
=app-editors/zed-1.28.0_pre
# cooldown since=2026-11-11T09:00:00Z origin=autoupdate line=app-editors/zed@preview
=app-editors/zed-1.28.3_pre
# END bentoo-cooldown
```

- **The block is the switch.** No BEGIN line, no cooldown: an overlay without
  the block is never touched. `--apply` or `--revive` with `--cooldown[=N]`
  writes it (bare `--cooldown` is `days=7`) before anything is promoted, so
  that run's bumps are already masked; on an overlay already under cooldown it
  rewrites `days=` only. Because the block lives in the overlay, it reaches
  every host that syncs it, and later runs keep masking without the flag. `format=1` versions the block — a bentoolkit
  that meets another format refuses it, naming it — and `days=` (1 to 3650) is
  the policy. Every entry is two lines, sorted by package then version, and the
  atom is bare (Portage stamps `::<repo>` on it). Bytes outside the block are
  never rewritten.
- **`.autoupdate/cooldown.unmask`** lists the same atoms in `package.unmask`
  syntax. It is outside `profiles/` on purpose: a host that wants the fresh
  versions now links it once,
  `ln -s /var/db/repos/<overlay>/.autoupdate/cooldown.unmask /etc/portage/package.unmask/<overlay>-cooldown`.
- **Promotion fails closed.** The entry is written *before* the ebuild reaches
  the overlay. If the block cannot be read or the write fails, the promotion is
  refused and the rest of the run continues — the one step of `--apply` that is
  not warn-only, because an unmasked bump is exactly what the cooldown exists to
  prevent. A record with `cooldown_days = 0` needs no entry and is promoted even
  under a malformed block.
- **Only a published version keeps its entry.** When the apply stops after the
  entry was written and before the ebuild is published — a vendor tarball left
  "upload pending" or whose upload failed, a promotion that failed and was
  rolled back — the entry is withdrawn (`cooldown: entry withdrawn, the version
  was not published`), so the clock never starts before publication and the
  mask never names a version the tree does not hold. The apply that publishes
  the version later adds the entry with its own time. An entry whose ebuild a
  failed rollback left in the tree is kept.
- **Two masked versions per release line: one maturing, one latest.** A line is
  the registry record (`line=` is its key, so `app-editors/zed@stable` and
  `@preview` are two lines). The version masked first keeps its clock, whatever
  is bumped after it. A newer version is masked beside it, and the next one
  **replaces** only that latest: once its promotion completed, the replaced
  ebuild is removed (Manifest and md5-cache with it) and its entry dropped. When
  the maturing version's days are over it is released, and the latest takes its
  place with the time it was masked at. In the example above, 1.28.1 and 1.28.2
  came and went while 1.28.0 waited; 1.28.0 is released on the 13th and 1.28.3 on
  the 18th. So an upstream that releases every day delays nobody, and a line's
  users wait less than twice `days` for its next version. Until its promotion
  completed a replaced version stays masked, so a failed one never leaves it
  visible. The tree then holds three versions of the line: the installable one and
  the two masked ones. The summary lists the replaced atoms. A `cooldown_with`
  group keeps two sets of versions instead (below).
- **A maturing version users are already past is retired.** When the newest
  installable version of the line is above a masked one — a graduation passed it,
  or a newer bump was committed without a mask — nobody waits for the masked one,
  and the next bump removes it too. An ebuild without `KEYWORDS`, or masked by
  hand, is not installable. Two kinds stay: a version added with `cooldown add`,
  and one of a `cooldown_with` group whose set another member still waits in.
- **A version masked by hand belongs to its line too.** `cooldown add` writes no
  `line=`, so the registry says which record's line holds the version (`:slot`,
  `series`). It can be the one that matures, and a release of a newer version of
  that line takes it along. A masked bump never replaces it, since somebody asked for it,
  so a line can hold it beside its own two. A version that no record, or more than
  one, holds belongs to no line and leaves on its own; in a `cooldown_with` group it
  counts as one more member (below), so it can delay the set that matures.
- **A version released ahead of its time takes the older ones with it.** With
  `--urgent`, a security advisory, or the same version in ::gentoo, users get the
  new version at once, so the line's older masked versions have nobody left to
  wait for: a promotion removes their ebuilds and entries, and an advisory found
  later lifts their entries (reason **superseded**), which leaves the ebuilds to
  `--clean`. An ebuild without `KEYWORDS` gives users nothing, so it replaces
  nothing. In a `cooldown_with` group the exemption reaches only the package it
  names: a partner's bump is still masked, and the older versions whose set the
  partner waits in stay on both sides and leave with that set. When one run releases
  every member that way, the older versions of all of them go, except one of the group
  masked by hand, which waits its days. Name every member in `--urgent` when the new
  version needs its partner's.
- **The registry is read again before the release rules.** An entry keeps the
  `cooldown_days` of the day it was masked unless the registry changes it: at
  the start of every `--apply` and in `bentoo overlay cooldown sweep`, an entry
  whose line (`line=`) now has `cooldown_days = 0` is lifted with reason
  **registry**, and one whose line's `cooldown_days` changed takes the new
  `days=` (dropping the key returns it to the block's). An entry with no line
  (a `cooldown add`) and a line with no record are left as they are. A registry
  that cannot be read skips this step with one warning; the rules below still run.
- **Release rules**, applied at the start of every `--apply` (with or without
  pending bumps) and by `bentoo overlay cooldown sweep`, each entry once, in this
  order: **stale** (its ebuild is gone), **manual** (`cooldown confirm`: the
  version named and the older ones of its line, or its set and the older one),
  **elapsed** (the entry's own `since` is `days` old). No version leaves by time
  before its own days. The versions of one set of a `cooldown_with` group leave
  together, when the last of them has aged.
- **A `cooldown_with` group waits in two sets.** The **maturing** set is released
  first; the **latest** set holds what was bumped since. Which set a version is in is
  decided when it is masked and recorded as `first=`, the time the set was opened;
  version numbers decide nothing. What one run masks stays together, and a
  `cooldown add` counts as a run of its own. A run's versions go:
  - with nothing masked, into a new maturing set;
  - when they bring a member the maturing set lacks, into that set, which then holds
    the newest masked version of every member. An older one goes with the next bump of
    its member, or leaves with the set. The set now waits for its newest version,
    so a group bumped in separate runs can wait longer than twice `days`: up to `days`
    more for each member that was missing;
  - otherwise into the latest set, where they replace the versions of the same members.
    The maturing set keeps its versions and its date, unless a run with a wrong
    clock dated it more than a day ahead: then the next bump replaces it.

  A member is a release line, so a group of two packages followed on two lines each
  has four.
- **A set leaves as it was masked, whole or not.** A member it lacks is the one users
  have installed, the state the overlay had when the set was masked. bentoo does not
  check that the versions match: when a run masks mesa 26.2 with mesa_clc 26.1, which
  was late, they leave together, and mesa_clc 26.2, masked a day later, leaves on its own
  date. Until then a member pinned to the other's exact version cannot be updated;
  `--clean` keeps an older version both have (below).
- **Older blocks need no migration, and older versions read new blocks.** The
  format is still `format=1`. bentoolkit up to 0.67 kept one version per line and
  wrote `first=`, when the line started waiting, to release the current version
  after three times `days` even if it was a day old. That key releases nothing now:
  the next write drops it, except in a `cooldown_with` group, where it names the set.
  A group from an older block holds one version per member and is read as one set.
  bentoolkit 0.66 and 0.67 read a line with two versions and release each on its
  own date (a group only as a whole, and by their old limit at the latest), but
  their next `--apply` of that line replaces both, so run the bumps with one version
  of bentoolkit.
- **Having a version installed does not release it.** The host that runs the
  autoupdate usually links `cooldown.unmask`, so it installs a bump the day it
  is masked, and one host running it is not the wait everybody else was
  promised. `bentoo overlay cooldown confirm =cat/pkg-N` releases a version that
  has proved itself sooner.
- **Snapshots graduate.** A `track = "commit"` line whose URL is a commit list
  (GitHub `/repos/…/commits`, GitLab `…/repository/commits`) need not wait for
  its maturing version: `--check` also asks the list for the newest commit at
  least `days` old (`until=`) and queues it beside the candidate, and `--apply` first bumps the line's newest
  unmasked version to it, **unmasked**, through the full apply (staging, gates,
  promotion), then masks the new candidate. The installable snapshot then moves
  at every apply and is always at least `days` old; the candidate is the latest
  commit. The maturing version, normally newer than the target, stays; one the
  graduation passed is removed by the next candidate's apply, this run's or, if
  that one fails, a later one's. A failed graduation never fails the candidate, and the summary lists
  `graduated` atoms. `--apply` publishes only what a check proved, so
  `--check --llm` proves the graduation target too: it is planned right after
  its candidate (its plan reason starts `graduation target of the cooldown`,
  priced and counted like any bump, under the same budget and confirmation),
  staged under its own version from the line's newest unmasked version with
  the graduation commit, and its row in the report carries its own verdict
  (READY, WAIT, HUMAN…) and a graduation note. One extra validation per
  graduating line per check; it is not planned when the line has no unmasked
  version, is already at or past the target, or already holds the target (an
  earlier candidate, still masked: it is released when its own days are over). `--apply` graduates
  only on **that check's** proof: a record taken before the check queued the
  target (the pending entry's `detected_at`) is refused, even for the same
  version, besides the usual `proof.max_age_days`. A graduation is logged at
  INFO (`cooldown: graduated`); one without such a proof is skipped, logged
  only at DEBUG (`cooldown: graduation target not proven`), and the candidate
  is applied as usual. The candidate keeps the proof its check took: it is
  staged from the version resolved before the graduation, and the graduation
  never runs `--clean` (the candidate's apply does). A single-commit endpoint
  (`/commits/<ref>`) cannot be asked for an older commit: its line relies on the
  maturing version alone.
- **Automatic exemptions.** A version is promoted unmasked, with the reason in
  the log and the summary, when `--urgent <pkg>` names it (a security fix that
  must not wait; `cat/pkg` or a record key, repeatable, only with `--apply` or
  `--revive`), when ::gentoo ships the very same version and our ebuild is
  ::gentoo's copy plus only comments, `PYTHON_COMPAT` and `KEYWORDS` (a mirror
  that only widens `PYTHON_COMPAT` adds no release its users do not already
  get; a copy carried forward from our previous version is masked as usual), or when
  its ebuild assigns no `KEYWORDS` (Portage already refuses it without `**`).
- **Security fixes skip it.** Before writing an entry, `--apply` asks the
  record's upstream whether the version fixes a published advisory, and
  promotes one that does unmasked, with the ids as the reason
  (`security advisory CVE-…, GHSA-…`) in the log and the Cooldown summary.
  Only identifiers count, so every skip names something to look up. What is
  read depends on the record's `url`: on GitHub, the repository's published
  security advisories whose patched version lies between the current version
  (exclusive) and the candidate (inclusive), then the candidate's release
  notes; on GitLab (`/api/v4/projects/` urls), the candidate's release notes,
  or its tag message where the project has releases turned off;
  on download.gnome.org, the candidate's `.news` file; on PyPI, npm and
  crates.io, the [OSV](https://osv.dev) advisories that affect the current
  version and not the candidate. Six vendors are read on their own
  pages: php.net's ChangeLog, Wireshark's release notes, the Chrome Releases
  blog for the chromium tarballs and for Brave (through the Chromium version its
  notes name), Mozilla's Firefox advisories for LibreWolf,
  and GStreamer's security advisories. A commit-tracked line gets no lookup, and
  any other upstream has no advisories to read: the version is masked and the log
  says `cooldown: no advisory source`, since "nobody could be asked" is not
  "nothing was found". The lookup runs only when an entry would be written (the
  block exists and nothing above exempted the version), takes at most 30 s, and
  a failure masks the version as usual with a WARN (`cooldown: security
  advisory lookup incomplete`): an unreachable upstream must not decide that a
  release skips the users' protection. `BENTOO_ADVISORY_LOOKUP=off` turns it
  off for a run without network. `--urgent` remains the manual path for a fix
  no upstream document names.
- **An advisory without a fixed version is not a fix.** GitHub lets a repository
  publish an advisory and leave its patched version empty (or "None", "TBD").
  When its vulnerable range covers the current version, that version is listed as
  affected and no fix is known, even where the candidate is outside the range:
  upstream has not said that the candidate is fixed. The version stays masked and
  the log warns `cooldown: an advisory lists the current version as affected and
  names no fixed one`; read the advisory, and pass `--urgent` when the new version
  is the fix. Some upstreams never fill the fixed version in after fixing it
  (redis has eleven such advisories), so the line asks for a look, it does not
  prove that users are exposed. The range must be readable: comparisons (`>= 1.0, <= 1.4`), one version, or
  `all`. An advisory whose range is prose or a commit is not reported.
- **An advisory published later releases the mask.** Upstreams often publish the
  advisory days after the release that fixes it. `--apply` therefore repeats the
  lookup at its start for every version already masked, comparing with the newest
  installable version of the same line, and lifts the ones that fix something
  (reason `security advisory …`; the versions of a `cooldown_with` group that go
  with it are lifted too). The older masked version of a line is asked about
  first. Once it is lifted the newer one is compared with it, so it keeps waiting
  unless it fixes something more. Manual
  entries, commit-tracked lines and failed lookups keep their mask.
- **Updates nobody queues are asked about too.** A held record (`hold = true`,
  or `min_age_days`) and a retired or orphaned one (`--revivable`,
  `--revive-list`, `--revive all`) wait for the maintainer, so the report adds
  `security: fixes CVE-…` under each whose upstream version fixes an advisory.
  It also says `security: 1.2 is listed as affected, no fix known: CVE-…` for an advisory
  without a fixed version, and `security: no advisory source` when the record's
  `url` leads to none, so check that upstream by hand. A retired package is
  compared with the version ::gentoo ships. The lines only inform: nothing is
  queued or revived because of them. The JSON report carries them for a checked
  package as `fixes`, `unfixed` and `no_advisory_source`.
- **`--apply all --clean` also sweeps what the cooldown released.** The version a
  mask was holding back has no claimant once the mask is lifted, and no bump
  visits that package again. The sweep's own rules decide what may go. A
  one-package `--apply <pkg> --clean` touches only that package.
- **`--clean` and `sweep` keep what is held**: every masked version, the highest
  unmasked version below the newest masked one, and — for each release line
  (`:slot`, `series`) holding a masked version — the newest installable version of
  that line, even above a version that still matures. So `--clean` never takes
  away the version users can install while a newer one waits. For a `cooldown_with`
  group it also keeps the newest version, a revision aside, that is installable in
  the package and in each partner, and in all of them, so members pinned to each
  other's version stay installable after one was released without the other. A group
  whose members have version numbers of their own (openshot 4.4, libopenshot 1.4) has
  no such version to find: after an `--urgent` on one member, or when its members are
  always bumped in separate runs, the last versions that fit together can be removed
  while newer ones still wait. Bump such a group with `--apply all`. `--check`
  does not report held versions as unclaimed. A block that cannot be read stops
  the sweep instead of guessing.
- **Commands** (`bentoo overlay cooldown …`): `status [--json]` lists the entries
  and takes no lock; its JSON is an array of objects with exactly `package`,
  `version`, `since`, `eligible` (RFC 3339 UTC), `group` (array), `origin` and
  `installed` (bool, or `null` when `/var/db/pkg` cannot be read): whether this
  host has that version, or a newer one of the same release line, from the
  overlay. With `app-office/libreoffice-l10n@stable` and `@testing` both
  followed, an installed 27.2 says nothing about a masked 26.8.4.1; an entry
  that names no line (a `cooldown add`) is of the lines its ebuild belongs to,
  and a labelled line (`@testing`) reads `false` while the registry cannot be
  read or once its record is gone. `status --pkgdb-root DIR` reads another
  root's `/var/db/pkg`. `confirm =cat/pkg-N…` releases that version and every
  older one of its line (for a grouped package, its set and the older one) and fails naming
  an atom not in the block. `add =cat/pkg-PVR` masks an ebuild already in the overlay
  (`origin=manual`). `sweep [--dry-run]` runs the release rules outside an
  apply.
  `set <record-key>... --days N --reason TEXT` writes `cooldown_days` and
  `cooldown_reason` on registry records, and `unset <record-key>...` removes
  both (the record waits the block's `days=` again). They edit
  `packages.toml` in place: only the two lines change, an absent key lands at
  its canonical position, and every other line — `comments` blocks included —
  is left as it was. A key is the exact record key (`cat/pkg`, `cat/pkg@series`,
  `cat/pkg:slot`); a bare `cat/pkg` that is not itself a key but matches several
  records fails listing them, unless `--all-lines` takes them all. A record in a
  `cooldown_with` group brings **the whole group** (its members share one wait),
  said in the output, and `--days 0` on a group is refused naming the members.
  The values follow the loader's rules (`0` to `3650`, a reason is required);
  the rewrite must decode to the old registry with only those fields changed and
  lint with no new finding before it is written, and the file is linted again
  after the write and restored if that fails. The output lists each record's
  old → new values; `--dry-run` prints the diff and writes nothing; `--sweep`
  runs the sweep right after the write. Like the other registry writers they
  only edit the file: review it with `bentoo overlay diff`. The change acts on
  versions already masked at the next `--apply` or `sweep`. The writing
  subcommands take the apply's overlay lock and exit 1 naming its holder while
  an apply runs.
- Every add and lift is one structured log record (`package`, `version`,
  `reason`), and `--apply` ends with `Cooldown: N added, N replaced, N
  graduated, N lifted, N unmasked`.

#### Versions masked by hand

A mask a maintainer writes in `profiles/package.mask`, outside the cooldown
block (`>=dev-util/mdds-4` while LibreOffice cannot build against it), is read
by `--clean` too, both the standalone sweep and `--apply --clean`:

- a kept version that such a line masks keeps the newest unmasked version below
  it, in its own main SLOT when there is one;
- a sweep never leaves only masked versions behind: when every kept version is
  masked and none has an unmasked one below it, the newest unmasked one stays.

The plan says why: `3.2.1 — kept: newest unmasked, >=dev-util/mdds-4 masked in
profiles/package.mask`. `--check` does not report that version as unclaimed.
Every operator (`>=`, `>`, `<=`, `<`, `=`, `=…*`, `~`) and a bare atom are
read, with `-rN` and `:SLOT[/SUB]` as Portage compares them; a line qualified
with another repository (`::gentoo`, the mirror guard's) masks nothing in the
overlay. A `package.mask` that cannot be read leaves the directory unplanned.

#### The `files/` entries of a swept ebuild

`--clean`, standalone or with `--apply`, deletes with each ebuild the `files/`
entries only it used (a patch, an init script). The plan lists them before the
confirmation, and the report after it:
`files/1.0/0001-fix.patch (used by no other ebuild)`. In doubt an entry stays:

- it goes only when a swept ebuild names it, or a directory above it, as a
  `${FILESDIR}` path the version alone expands (`${P}`, `${PV}`, `${PN}`, ...);
- it stays when an ebuild that remains could need it: a glob, a variable or a
  directory that reaches it, its name anywhere in that ebuild, or a
  `README.gentoo*` under `readme.gentoo-r1`.

An entry no swept ebuild names is never touched, so what sweeps before this
rule left behind has to be deleted by hand.

#### Multi-slot packages

Some packages ship several SLOTs out of one directory, distinguished by the
revision suffix rather than by the version. `net-libs/webkit-gtk` is the
canonical case: `-r410`/`-r411` are SLOT `4.1` and `-r600`/`-r601` are SLOT `6`,
all sharing the same PV series.

A single entry cannot express that. Taking the directory's highest version picks
whichever slot happens to be ahead, so one slot is bumped forever and the other
never is — and naming the destination from the bare upstream PV aims it at the
*other* slot's filename.

Give each slot its own entry by suffixing the key with `:slot`, and declare the
slot's base revision:

```toml
["net-libs/webkit-gtk:4.1"]
url = "https://www.webkitgtk.org/releases/"
parser = "regex"
pattern = 'webkitgtk-(2\.52\.[0-9]+)\.tar\.xz'
select = "max"
revision = 410

["net-libs/webkit-gtk:6"]
url = "https://www.webkitgtk.org/releases/"
parser = "regex"
pattern = 'webkitgtk-(2\.52\.[0-9]+)\.tar\.xz'
select = "max"
revision = 600
```

Each entry then resolves its current version by reading every ebuild's `SLOT=`
and considering only its own slot, keeps its own pending and cache records, and
writes its bump as `<pv>-r<revision>`.

Two things to know:

- **`revision` is the slot's base, not the source ebuild's.** Bumping
  `webkit-gtk-2.52.3-r411` yields `webkit-gtk-2.52.5-r410`, matching ::gentoo:
  `r411` was a revbump *within* the old PV, and a PV change resets it. Set
  `revision` to the value the slot's first ebuild of a new version carries.
- **Omit `revision` for a slot whose ebuilds carry no suffix.** If your overlay's
  SLOT 6 ebuild is `webkit-gtk-2.52.5.ebuild` rather than `-r600`, leave the
  field out for that entry so the plain PV is written.

The `:slot` suffix is part of the entry's identity only — it never appears in a
filesystem path. If a bump would ever land on an ebuild that already exists, the
apply fails with `destination ebuild already exists` and touches nothing.

#### Supported LLM Providers

The `analyze` command uses an LLM for schema generation. `bentoo overlay autoupdate --check` also uses the LLM to extract a version when an `llm.provider` is configured and a package sets `llm_prompt` (tried after the primary and fallback parsers); with no provider configured it logs a Warn and skips LLM extraction.

| Provider | Config value | API key env var | Notes |
|----------|-------------|-----------------|-------|
| Anthropic Claude (HTTP API) | `claude` | `ANTHROPIC_API_KEY` | Default model: `claude-haiku-4-5` |
| Claude Code (local CLI) | `claude-code` | `ANTHROPIC_API_KEY` (bare mode) | Drives the local `claude` CLI headlessly. Default model: `sonnet` alias. Hybrid auth via `llm.bare`; honors `llm.max_budget_usd`. Degrades to a Warn + fallback when the CLI is missing or unauthenticated. |
| OpenAI | `openai` | `OPENAI_API_KEY` | Default model: `gpt-4o-mini` |
| Ollama (local) | `ollama` | *(none)* | Default model: `llama3`, runs locally |

Configure in `~/.config/bentoo/config.yaml`:

```yaml
llm:
  provider: claude
  api_key_env: ANTHROPIC_API_KEY
  model: claude-haiku-4-5
```

The Claude endpoint can be overridden via `CLAUDE_API_ENDPOINT` environment variable (useful for testing or proxies).

##### `claude-code` provider (local CLI)

The `claude-code` provider drives your locally-installed `claude` CLI (Claude Code) headlessly instead of calling the HTTP API, reusing your existing Claude Code login or an API key:

```yaml
llm:
  provider: claude-code
  api_key_env: ANTHROPIC_API_KEY   # used in bare mode
  model: sonnet                    # optional; defaults to the `sonnet` alias (latest Sonnet)
  bare: auto                       # auto | true | false
  max_budget_usd: 0.50             # optional per-call spend cap
```

Authentication is hybrid, selected by `llm.bare`:

- `auto` (default): resolve `api_key_env` **once** through the secrets chain (env → user file → system file); if that yields a non-empty key, run `claude --bare` with it, otherwise use the CLI's logged-in session (subscription). The single resolved value drives both the bare-mode choice and the credential handed to the child `claude`.
- `true` / `false`: force bare (`--bare` + key) or login/subscription mode respectively, regardless of key presence.

> **Cost note.** `sonnet` in login/subscription mode is billed per call (a large page context of ~74k tokens is roughly $0.09+/call). The cheap path is `--bare` + an API key. Set a conservative `max_budget_usd` when running `--check` across many packages. If the `claude` CLI is missing or not authenticated, both `analyze` and `--check` log a Warn and fall back (heuristic schema / skip extraction) — they never fail because of the LLM.

**An expired or missing login is named, once.** When the `claude` CLI answers that it is not authenticated (for example `Failed to authenticate: OAuth session expired`), bentoo reports "claude is not authenticated", quotes the CLI's line and tells you to log in by running `claude` (or to check the configured Anthropic API key) and re-run, instead of printing an exit code. A package whose build or Manifest fix hit it reads "the LLM build fixer was unavailable, so no repair was attempted", and each fixer, reviewer and the `overlay compare` review client stop starting `claude` for the rest of the run after the first such answer.

**A `claude` call that exits non-zero says why.** Its log record is a WARN,
`claude CLI invocation finished outcome=exited-non-zero`, carrying
`exit_code`, `stderr_tail` (the end of what the CLI wrote on stderr) and
`cli_said` (the errors or result of its JSON reply), plus `auth_failure=true`
with the remedy when the cause is a missing login. The error bentoo reports
names the exit status and the same text. Each quoted piece is one line of at
most 300 characters with terminal escapes removed, and anything named or
shaped like a credential (`*KEY=…`, `Authorization: …`, `sk-ant-…`) is
masked; the command line and the environment are never logged. In
`bentoo overlay compare`, the "Left Without an Answer" row of a failed review
ends with that error: `review failed (exited non-zero): … exit status 1: …`.
A call that finished normally stays an INFO record.

#### Files named for the old version

A bump renames the ebuild and nothing in `files/`. When the ebuild builds a
`${FILESDIR}` path from a version variable (`${P}`, `${PV}`, `${PF}`, `${MY_P}`,
`${MY_PV}`) and `files/` holds a file named for the version being left behind,
`--check` and `--apply` print a stage line naming the file and the name the new
ebuild will look for. It does not rename: the previous ebuild may still use
the old name, and a copy the new ebuild never reads is litter. Like the
::gentoo advisory, it never blocks the bump.

#### The md5-cache after a bump

When the overlay keeps `metadata/md5-cache`, a successful `--apply` runs
`egencache --update` for the bumped package against the checkout (through
`--repositories-configuration`, never the synced copy Portage reads). The new
version gets its entry, and versions whose ebuild is gone, `--clean` included,
lose theirs. It needs `egencache` and `::gentoo` at `BENTOO_GENTOO_REPO` (default
`/var/db/repos/gentoo`). A failure is printed on a `Cache:` line and never
undoes the bump; that includes a missing entry after `egencache` exited 0,
which it does when it fails on a version.

#### When ::gentoo ships the version being bumped

A bump copies the overlay's own ebuild to the new version; it never starts
from ::gentoo's copy. So when ::gentoo ships the exact version being left behind and its
copy differs from ours, `--check` and `--apply` print a stage line naming both
files, for example:

```text
::gentoo also ships 26.3.0 and its copy differs — the bump carried OUR 26.3.0 forward without re-reading it; diff /var/db/repos/gentoo/media-libs/mesa/mesa-26.3.0.ebuild …
```

It is advisory: it never blocks or changes the bump. It stays silent when
::gentoo does not ship that version (most of the overlay is ahead by design) and
when the two copies are identical. The tree is read from `/var/db/repos/gentoo`;
set `BENTOO_GENTOO_REPO` to another path, or to an empty value to switch off
every check that reads ::gentoo: this warning, the distfile digest
cross-check below, and the requirement and target lookups that consult the
master.

A same-version mirror (an ebuild whose header says `Mirrored from ::gentoo`,
or whose registry `patched` text does) is the exception. When ::gentoo already
ships the candidate version (revisions ignored), the mirror's base is
::gentoo's copy, not ours, so a candidate that differs from ::gentoo's copy in
anything but comments, `PYTHON_COMPAT` and `KEYWORDS` is refused before any
gate: the bump is HUMAN, nothing is published, and the reason names
::gentoo's ebuild to re-derive it from, with the declared `BENTOO-DIVERGENCE`
changes. Carried forward, mail-client/thunderbird-161.0 kept firefox-160's
patchset and 160's Rust and NSS floors. A mirror whose ebuild never names its
version passes, since carrying it forward already gives ::gentoo's copy.

#### When a bump leaves ::gentoo behind

Many overlay ebuilds are same-version mirrors of ::gentoo that only widen
`PYTHON_COMPAT`, and they keep ::gentoo's `KEYWORDS`. When a bump moves a
copy of a package ::gentoo carries to a version ::gentoo does not (revisions
ignored on both sides), the copy is no longer a mirror, so the applier converts
its mechanical half. This holds whether or not the old version was a ::gentoo
one: a copy already ahead used to keep ::gentoo's keywords bump after bump.

- a single-line `KEYWORDS="…"` becomes `KEYWORDS="~amd64"`, the overlay
  baseline;
- a `# BENTOO-DIVERGENCE: KEYWORDS - ~amd64 only: …` tag is added beside the
  other divergence tags, unless a KEYWORDS tag is already there;
- when the old version is one ::gentoo carries, the overlay's template header, exactly `# Mirrored from ::gentoo only to add
  python3_15: no code change is needed` / `# for it. Drop this copy once
  ::gentoo lists python3_15.`, becomes `# Based on ::gentoo's <old> ebuild,
  bumped ahead of ::gentoo to <new> with python3_15 added to PYTHON_COMPAT.`;
- the template `patched` text, exactly `Mirrored from ::gentoo at the same
  version only to widen PYTHON_COMPAT to python3_15 (BENTOO-DIVERGENCE tags in
  the ebuild); no code change. Set enabled = false and remove the copy once
  ::gentoo lists python3_15.`, becomes `Based on ::gentoo's <old> ebuild,
  bumped ahead of ::gentoo to <new> with python3_15 added to PYTHON_COMPAT and
  KEYWORDS reduced to ~amd64 (…)` (the KEYWORDS clause only when the tag was
  added).

Any other wording was written by hand and may say something a rewrite would
lose, so it is left to you, and the apply summary says so — naming only
the prose that exists (a header comment that says "Mirrored from ::gentoo",
a registry `patched` text that does), and staying silent for a bump of a
package that has neither:

```text
    Mirror:  this bump is past ::gentoo; its header comment and registry `patched` text still describe a same-version mirror — rewrite them
```

A multi-line or computed `KEYWORDS` is never edited; the summary adds
"KEYWORDS not rewritten" for it. A bump to a version ::gentoo also carries, a
package ::gentoo does not carry at all, and a live `9999` ebuild are left
alone. The decision needs the local ::gentoo tree (`BENTOO_GENTOO_REPO`); when
it cannot be read, nothing is converted and the run says so once.
`bentoo overlay compare` reports copies already in this state (see
[Compare with Upstream](overlay.md#compare-with-upstream)).

#### When ::gentoo overtakes a mirror

About 90 overlay ebuilds exist only to add `python3_15` to ::gentoo's
`PYTHON_COMPAT`. Upstream's version says nothing about them: when ::gentoo
publishes a higher version or revision in the same SLOT without
`python3_15` (dev-debug/gdb 18.1-r2 → -r3 and app-editors/vim 9.2.1373 →
9.2.1421 on 2026-11-28), Portage installs ::gentoo's and a python3_15 profile
loses the package, while upstream still reports ours up to date.

`--check` therefore measures each checked record's current ebuild, when it
lists `python3_15`, against ::gentoo's best `amd64`/`~amd64`, unmasked version
in the same SLOT (`BENTOO_GENTOO_REPO`; md5-cache first for SLOT and
KEYWORDS):

- **overtaken** — ::gentoo is higher and lacks `python3_15`. The check queues a
  **re-mirror** at ::gentoo's exact version, revision included, unless
  upstream's own candidate is already above ::gentoo's (that bump overtakes it
  back). A record with `enabled = false` is not queued, nor one with
  `hold = true` that ::gentoo overtook by a version; the report still lists
  it and says why. A held record overtaken by a **revision only**
  (sys-libs/glibc 2.44-r6 → -r7, which changes only `PATCH_VER`) is queued
  and applied anyway: `hold` guards upstream bumps, and a re-mirror copies
  ::gentoo's own ebuild of the same version, still refused (HUMAN) when our
  copy carries a divergence that cannot be put back on it (see below).
- **redundant** — a declared mirror (header or `patched` text) whose ::gentoo
  version lists `python3_15` at ours or above, and whose ebuild does not
  diverge from ::gentoo's beyond `PYTHON_COMPAT`, `KEYWORDS` and comments:
  retire the mirror. Nothing is queued. The divergence is read like a
  re-mirror's refusal — against ::gentoo's copy of our exact version when it
  has one, else as a line of ours no ::gentoo ebuild of the package has — and
  every `files/` entry our ebuild uses must be byte-identical in ::gentoo's.
- **kept** — the same, except ours still diverges (dev-debug/rr-5.10.0 installs
  an OpenRC initd ::gentoo's lacks). The mirror stays; the report says
  `python3_15 now in ::gentoo; the mirror is kept for: <divergence>` so its
  header and `BENTOO-DIVERGENCE` tags can be updated. Nothing is queued. Kept
  is claimed only when the difference is known to be ours: ::gentoo still
  carries our exact version to compare with, or a `BENTOO-DIVERGENCE` tag
  declares more than the python target.
- **unattributed** — ::gentoo lists `python3_15` above our version and no
  longer carries the version we copied, and ours has a line or a `files/`
  entry no ::gentoo ebuild has, with no tag declaring it. Nobody can tell our
  divergence from ::gentoo's own later edit: sys-auth/polkit-128 was a pure
  mirror, and ::gentoo's 128-r1 rewrote the `inherit` line our copy still
  had. The report never says "kept". It says **retire candidate** when the
  ebuild's tags declare only the python target, and **cannot tell** when it
  has no tag; either way it names the first differing line, so compare our
  copy with ::gentoo's ebuild and retire the mirror unless something of ours
  remains. Nothing is queued.
- **stale** — a declared mirror of the very version ::gentoo carries, still
  without `python3_15` there, whose ebuild (beyond `PYTHON_COMPAT`, `KEYWORDS`
  and comments) or `files/` entries ::gentoo edited after we copied it. The
  version numbers cannot show that: llvm-core/llvm-23.1.8 read as up to date
  while ours lacked the patchset ::gentoo had added. The report names the
  first line each side alone has. Re-derive the mirror from ::gentoo's ebuild
  plus `python3_15`; with no `BENTOO-DIVERGENCE` tag, compare the two first. A
  mirror whose tags declare more than the python target is not measured, since
  a line that differs may be either side's. Nothing is queued.

The candidate of a re-mirror is **::gentoo's new ebuild**, never our copy
carried forward: its `PYTHON_COMPAT` widened with what ours adds, and our
comment lines (the mirror header, `BENTOO-DIVERGENCE` tags) carried to the
same place. KEYWORDS stay ::gentoo's. It then runs the normal gates, and the
cooldown exempts it as the same version ::gentoo ships.

When our copy differs from ::gentoo's in more than that (vim's `USE_RUBY`, a
skipped test), each **declared** divergence is put back on ::gentoo's new ebuild
too. A divergence is declared when a comment of ours stands directly above the
code that differs. bentoo compares three ebuilds: ours, ::gentoo's new one, and
::gentoo's highest one at or below our version, which ours is taken to come from.

| The difference | What happens |
|----------------|--------------|
| Ours, under our comment, and ::gentoo left those lines alone | Put back; the log names it (`our declared divergences were put back`). |
| Ours has ::gentoo's older text, without a comment | ::gentoo's new text is taken. |
| ::gentoo changed the lines our divergence replaces | Refused. |
| Ours, without a comment above it, or a tag that is not above its code | Refused. |
| A `KEYWORDS` tag | Dropped, since KEYWORDS become ::gentoo's; refused when its text goes over several lines. |

A refused re-mirror is HUMAN: nothing is published, and the reason names
::gentoo's ebuild and the line. It is also refused when ::gentoo's ebuild uses a `files/` entry ours
lacks or holds with other bytes. The new version's md5-cache entry is deleted
and regenerated, never renamed.

An ordinary bump is built the same way when ::gentoo **already ships the
target version**: if our copy differs from ::gentoo's in nothing beyond
`PYTHON_COMPAT`, `KEYWORDS` and comments, the candidate is ::gentoo's ebuild of
that version (our python targets and comments re-applied, ::gentoo's
KEYWORDS), not our previous ebuild renamed. A package with no `PYTHON_COMPAT`
on any side (the gst-plugins-* family) qualifies too, and so does a copy whose
other divergences can be put back as above. When they cannot, or ::gentoo needs
`files/` we lack, the bump falls back to carrying our ebuild forward, as before,
and the log says why.

After the check's report, a sweep of the whole overlay lists every overtaken,
redundant, kept, unattributed and stale mirror, with what the check did about
each, and the stale lines of the mirror guard block (see
[`--lint`](overlay.md)).

#### The mirror guard follows the bump

Every apply that publishes a version (a bump, a re-mirror, a revive, with or
without `--clean`) moves the guard with it: each line of the guard block for
the published package and SLOT whose bound is below our best version there is
rewritten to that version, so `>media-libs/vulkan-layers-1.4.369_p20261123:0::gentoo`
becomes `>media-libs/vulkan-layers-1.4.369_p20261126:0::gentoo` with the bump.
The move runs after `--clean`, so it sees the versions the directory keeps, and
it is written in the same write as the cooldown block when the file has one.
Nothing else in `package.mask` changes: no comment, no hand mask, no line of
another package or SLOT.

The bound follows our best ebuild in the SLOT, the same one `--lint` checks,
including a version still under cooldown. It is never raised past that
version, and it moves only while that version lists `python3_15`: a bump that
dropped `python3_15` leaves the line as written, because moving the guard onto
an ebuild that is no longer a mirror would hide ::gentoo's versions for
nothing, and dropping it is the maintainer's call (retire the mirror or
restore `python3_15`). The apply summary names each move, and each guard line
of the package still stale after the apply:

```text
    Mirror:  guard line moved to our version — profiles/package.mask:623: mirror-guard: >media-libs/vulkan-layers-1.4.369_p20261123:0::gentoo -> >media-libs/vulkan-layers-1.4.369_p20261126:0::gentoo
    Mirror:  guard line still stale, fix it by hand — profiles/package.mask:624: mirror-guard: >dev-debug/gdb-18.1-r2:0::gentoo: the overlay's dev-debug/gdb-18.1-r3 no longer lists python3_15, so the mask hides ::gentoo's versions above 18.1-r2 for nothing
```

A guard that cannot be moved (an unreadable `package.mask`, a cooldown block
that cannot be saved) is logged and reported; the apply stays a success.
`bentoo overlay autoupdate --lint --fix` makes the same move for a line left
behind (see [`--lint`](overlay.md)).

#### When ::gentoo masks an ebuild of ours

Portage applies the `package.mask` of a master repository to the ebuilds of the
overlays below it, so an entry ::gentoo adds for its own copy takes ours away
too. `--check` compares ::gentoo's `profiles/package.mask`
(`BENTOO_GENTOO_REPO`) with every ebuild of the overlay and lists the hidden ones
after its report; `--check <package>` looks at that package only:

```text
1 mask(s) of ::gentoo hide ebuilds of this overlay, because its package.mask applies here too: …
  dev-python/seaborn 0.13.2 — masked by dev-python/seaborn (/var/db/repos/gentoo/profiles/package.mask)
```

Add the atom to the overlay's `profiles/package.unmask` to keep shipping the
version, or mask or drop it to follow ::gentoo. Either answer ends the warning,
and so does a `-atom` line in our `package.mask`. A mask of the cooldown is not an
answer, because ::gentoo's stays after it ends. Live ebuilds are left out. The
exit code does not change. Only the masks of the repository are read, not those of
a profile, and a package whose *dependency* is masked is not listed.

#### When ::gentoo already digested the same archive

The Manifest the manifest step writes describes whatever the upstream URL
served at that moment, so a compromised release or download host would get
its archive digested and published. When ::gentoo's Manifest for the same
package lists a file of the same name, bentoo compares the two after the
manifest step, on `--check`, `--apply` and `--revive` alike. A different size,
or a different digest of a type both record (BLAKE2B, SHA512), stops the bump:

```text
a distfile's digest differs from ::gentoo's Manifest (/var/db/repos/gentoo/app-misc/hello/Manifest): hello-2.12.3.tar.gz: BLAKE2B 0bad… here, 649c… in ::gentoo; …
```

One of the two downloads is not the upstream release: verify the archive by
hand before trusting either. The LLM manifest fixer is not called for it,
since no ebuild edit can make a mismatched archive genuine. A file ::gentoo
does not list is not compared, which is the common case for a package the
overlay carries ahead of ::gentoo. The tree is the one `BENTOO_GENTOO_REPO`
names, else `/var/db/repos/gentoo`.

#### When a bump fetches the previous version again

An ebuild that takes its archive from a pinned commit, tag or build number and
names it after `${P}` downloads the old source under the new version's name. The
file digests, builds and installs, so no later gate notices. After the manifest
step bentoo compares the candidate's Manifest with the published one, and stops
when every file named for the new version has the bytes of a file already
published under another name:

```text
the bump fetches the previous version's distfile under a new name: pods-3.0.0.gh.tar.gz = pods-2.4.0.gh.tar.gz; either SRC_URI takes its content from something the bump does not move …
```

Give the record an `aux_var` for the pin, or write the archive's URI with
`${PV}`. The bump goes ahead when any other file is new, such as a main archive
beside a test archive that did not change; a new `.crate` and the vendor tarball
the run generated do not count, because they follow the ebuild's own lists. Not
compared: a revision of the same version, and a record with `track = "commit"` or
`aux_var`, whose check resolved the source, so equal bytes there mean upstream
tagged the snapshot the overlay already had.

#### How deep a bump is validated

`--check --llm` runs the build phases of each bump in order and stops at a
depth. Each depth includes the ones before it:

| Depth | What it runs |
|---|---|
| `none` | no gate |
| `options` | compares the build options the release declares with the ones the ebuild passes |
| `patches` | unpacks the sources and applies the patches |
| `configure` | runs the build system's own checks |
| `compile` | builds the sources |
| `install` | runs `src_install` into a scratch directory |

Five things decide the depth, each one over the ones above it:

1. **The size of the step**: `patches` for a new revision or patch version,
   `configure` for a new series or major version. `autoupdate.validate.depths`
   changes these.
2. **A binary record** has nothing to build: `none`.
3. **A patch to a build file** takes a bump that would stop at `patches` on to
   `configure`.
4. **An entry for the package** in `autoupdate.validate.packages`, with its
   reason.
5. **`--depth`**, for the whole run.

The third is there because `patches` only shows that a patch applies. What the
patch writes into a build file is read for the first time by `configure`:
media-plugins/gst-plugins-opencv 1.28.10 was published with a patch that applied
and a `meson.build` that stopped at `Unknown variable name "use_wayland"`. The
plan lists such a bump at `configure`, and its reason names the patch:

```text
policy: a patch bump is validated to patches; raised to configure: gst-plugins-bad-1.28.6-use-system-libs-opencv.patch edits a build file, which nothing reads before configure
```

The patches are the `.patch` and `.diff` files the current ebuild takes from
`files/`. A build file is one `configure` evaluates: `meson.build`,
`meson.options`, `CMakeLists.txt`, `*.cmake`, `configure`, `configure.ac`,
`Makefile.am`, `Makefile.in`, `*.m4`, `*.gn`, `*.gni`, `*.pro`, `*.pri`,
`wscript`, `Makefile.PL` and the like. A hand-written `Makefile`, `Cargo.toml` or
`setup.py` is not one, because only `compile` reads it.

A coupled bump gives that `configure` up while its partner is missing (see "A
coupled sibling does not stop the patches depth" under
[the host backend](#the-host-backends-dependency-resolve)). To keep a package at
`patches`, say why in the config file:

```yaml
autoupdate:
  validate:
    packages:
      app-misc/example:
        depth: patches
        reason: its configure needs a service this host does not run
```

#### What `--check --llm` reports

Each planned bump ends in one of four states, shown in the STATE column of
"Validation Results" and counted on the summary's "Next:" line:

| State | Meaning | What to do |
|---|---|---|
| READY | proven at the depth the policy asked for | `--apply` may publish it |
| WAIT | only the environment stood in the way: a missing or blocking package, an upstream timeout or 5xx, a host that does not answer, a file upstream has not published yet or served wrong, a file of this overlay's own nobody has uploaded, a full disk, another bump this one requires | run the check again later, or do what the reason asks: upload the file, fix the host |
| HUMAN | a gate failed, the candidate itself could not be read, or nothing recorded whose fault it was | look at the ebuild or the registry entry |
| EXCLUDED | the policy asked for no gate (`depth = none`) | nothing was proven; raise the depth to validate it |

A binary record (`type = "bin"`, resolved or declared) is validated at depth
`none` and is not EXCLUDED: there is nothing to build, so its one deciding
gate is `fetch`. The check stages the candidate, runs the manifest step
(download and digest every archive) and passes `fetch` when the Manifest
covers every `SRC_URI` file; `required-use` runs too when the overlay declares
targets. That record is the proof `--apply` reuses. `depth = none` on a source
record, by override or by `--depth=none`, still runs no gate and is EXCLUDED.

The same state is written into the `.bentoo-stage-record.json` beside the
retained staged tree, with the backend (`host`), the `::gentoo` sync time the
gates ran against, and when they answered.

`--apply` publishes only what such a record proves: the retained tree must
match the bump byte for byte, carry the state READY (a record the check
reported as WAIT, HUMAN or EXCLUDED is never promoted, even beside a passing
gate), prove the depth the policy asks for, and be no
older than `autoupdate.proof.max_age_days` (7 by default). The published
Manifest must also record the same digests for the archives the candidate
uses. A re-digested archive of the candidate invalidates a proof; pruning
another version (`--clean`) does not, nor does another slot of the package that
published the same archive first. Anything else is
reported as **Unproven** and left in the pending list; `--apply` runs no gate,
fetches nothing and regenerates no Manifest for it. `--apply all` lists the
unproven bumps in one "Not proven" section, grouped by reason, with the next
step (`--check --llm <package>`) said once. A bump an LLM repaired is listed
there too, although its proof holds: see
[Reviewing an LLM repair](#reviewing-an-llm-repair). `--repair` proves the
tree it adopts the same way and publishes nothing either. `--revive` proves the revived bump first, the way the check does, and then
publishes it, unless an LLM repaired it.

An apply publishes the ebuild, its Manifest and the files under `files/` that the
ebuild uses and only the staged tree has. Such a file is published with the bytes
the gates read, or not at all: the proof holds its digest. It never overwrites a
file. So it refuses a proven ebuild that uses a file whose staged copy differs
from the published one, and names the `cp` that publishes it. When a published
ebuild may use the current copy too, it says to publish the change under a new
name instead.

A bump that requires another bump of the same batch (`requires`) is proved
only once that one is published: the first check reports it as WAIT, the
apply publishes what it waited for, and the next check proves it.

The same holds for a bump that merely depends on another candidate of the run
(sci-ml/amd-gaia on `>=dev-python/openai-3.68.0` with openai 3.68.0 bumped in
the same run): the resolve sees the candidate's staged ebuild (see the host
backend's dependency resolve below), but the build needs it installed, so the
dependent is WAIT until openai is published and installed, and a WAIT bump is
never published. Its reason also says what the candidate it waits on ended as
in this run: `[dev-python/openai-3.68.0 is itself WAIT in this run, so --apply
does not publish it either: <openai's reason>]`, or, when that candidate is
READY, that `--apply` publishes it and it then has to be installed.

#### When another overlay package refuses the bump

The host resolve asks what the candidate needs, not who refuses it. So every
check also reads the newest ebuild of each other package from the overlay's
`metadata/md5-cache` and looks for a `<` or `<=` bound on the candidate. A bump
that breaks one is WAIT, with the `dependencies` gate naming it:

    sci-ml/onnx-1.24.0 is refused by another package of this overlay:
    sci-libs/onnxruntime-1.32.0 needs <sci-ml/onnx-1.24; …

Only an unconditional bound counts, and only when the version being replaced
meets it and no ebuild of another slot does. `=` and `~` pins are left to
`cooldown_with` and `requires`. Bump the other package first, or set
`hold = true` until it moves. An overlay without an md5-cache is not checked.

#### What the crates gate reads

Portage builds without network, so a Rust ebuild has to fetch every crate the
release's `Cargo.lock` names. A bump copies `CRATES` and `GIT_CRATES` from the
previous release, and a build that stops at `configure` does not notice that
they are stale. The `crates` gate runs before any build, for an ebuild that
names crates or fetches a `-crates.tar.*`, and compares the two offline:

| In the release's `Cargo.lock` | The gate fails when |
|---|---|
| a crates.io crate | that version is neither in `CRATES` nor in the `-crates` tarball |
| a git crate | its commit differs from the one in `GIT_CRATES`, or the ebuild names neither the crate nor the commit |

Each finding says what to write (`GIT_CRATES rmcp: ebuild f68d9017…,
Cargo.lock 3a03a841…`). A crate the ebuild still lists and the lock dropped is
not reported: it costs a download, not a build.

An archive can hold several `Cargo.lock` files (examples, bundled components).
The one compared is the one whose crate names resemble the ebuild's most, not
the largest or the topmost. When there is no archive, no readable lock, none
that resembles the ebuild, or a `-crates` tarball that cannot be read, the gate
is SKIPPED with a WARN and the bump goes on.

A release without a `Cargo.lock` that builds its crates with Meson, as mesa
does, is read from its `subprojects/*-rs.wrap` instead: the gate fails when a
crate the ebuild lists is there at another version. A wrap crate the ebuild does
not list is not reported, because a release also carries wraps for drivers the
ebuild never builds; a crate mesa starts to need is still found by the build.

The gate does not check `-vendor` tarballs or pins kept in other variables,
such as a git submodule's commit.

##### Stale CRATES are rewritten

With `app-portage/pycargoebuild` installed, a stale `CRATES` is rewritten in the
staged copy right after the manifest step: the tool gets the release's
`Cargo.lock`, downloads the new crates, checks each against the lock's checksum
and updates `CRATES` and the crates' `LICENSE+=`. The package is then manifested
again and the gate compares the result. Its reason says what changed
(`CRATES was rewritten from …/Cargo.lock by pycargoebuild: 51 added, 51
removed`), and such a bump needs no review of its own.

The list stays as it was, and the gate fails with the reason, when:

- a git dependency moved too: `GIT_CRATES` is changed by hand;
- the ebuild fetches a `-crates` tarball, which has to be built again;
- the ebuild lacks the line `# Dependent crate licenses` above the crates'
  `LICENSE+=`, so their licences could not be updated;
- the ebuild lists crates of a second `Cargo.lock` of the release;
- `pycargoebuild` is not installed or fails (10 minutes at most), or the new
  Manifest cannot be made.

A tree kept for `--repair` is never rewritten. To do it by hand, run
`pycargoebuild -i <ebuild> <extracted source dir>`.

##### The minimum Rust

A list that covers the lock is also compared with `RUST_MIN_VER`, or with
`cargo.eclass`'s default when the ebuild sets none. The gate fails when a crate
declares a newer `rust-version`: Portage would accept a compiler that cargo then
refuses. The finding names the crate and the value to write
(`faster-hex-2.1.0 needs Rust 1.95.0: set RUST_MIN_VER="1.95.0"`). Set it in the
published ebuild and run the check again: a bump copies it. Crates that only
build on another platform (`windows-*`, `winapi`, `wasip*`…) do not count, and
crates inside a `-crates` tarball are not read.

#### What the option gate reads

The `options` gate compares the `-DNAME=` an ebuild passes with what the
release's own build files declare, without unpacking the archive:

| Build system | Read from | A name the ebuild passes that upstream does not know | An option the ebuild does not pass |
|---|---|---|---|
| Meson | `meson.options` / `meson_options.txt` at each project root | **error**: Meson refuses it and the configure fails | info |
| CMake | every `CMakeLists.txt` and `*.cmake` | **warning**: CMake ignores it, so the switch has no effect | info, for `option()` and `cmake_dependent_option()` |

For CMake a name counts as known when any CMake file of the release, or a
patch in the package's `files/`, mentions it; CMake's and `find_package()`'s
own variables (`CMAKE_*`, `BUILD_TESTING`, `*_DIR`, ...) and names the release
assembles at configure time (`BUILD_PLUGIN_${NAME}`) are never reported. A
`-D` on a compiler flag line (`append-cppflags -DFOO=1`) is a preprocessor
define, not an option. Other build systems are reported as out of scope, and
so is a prebuilt archive (`.deb`, `.rpm`, AppImage), which is recognised by
name rather than handed to `tar`.

A gate that does not apply to the package (the option gate over such an
archive, the bump reviewer over a project that is not Meson or over a binary
package) adds nothing to the row's reason in "Validation Results": the reason
is what stopped the bump, such as `this host does not hold the build
dependencies of …`. Its sentence is printed only when nothing else explains
the row, and is always in `--json`, the stage record and the debug log
(`static gate: not applicable`, `bump review: not applicable`). When several
gates have something to say, the build gates come first and the option gate
and the reviewer after them.

On the screen, a failed package folds the info findings into a count; the
JSON report lists each one.

An ebuild whose `src_configure` is a no-op (`src_configure() { :; }`) passes
no configure option, so the gate is not applicable there and no archive is
read: app-office/libreoffice-l10n ships only language and help packs.

The gate reads one archive: the release's own. Among several that carry the
version it sets aside bundles (`-vendor`, `-crates`, ...), signatures and names
with no archive extension, then prefers a plain `<pn>-<version>.<ext>`, and
among several plain ones the one named after the package
(`libreoffice-27.2.0.0.beta1.tar.xz` over `libreoffice-help-27.2.0.0.beta1.tar.xz`).
When it still cannot tell which archive is the release's
(app-office/libreoffice-l10n ships only 180 language and help packs), the gate
is SKIPPED with `cannot tell which of N distfiles …`, and that skip is not one
a deeper pass covers: the bump is not READY on a passing `patches` or
`configure` gate beside it (the check reports it HUMAN, naming the option
gate), and `--apply` does not publish it (`not promoted: the options gate of …
could not run`). An archive that is simply not on disk keeps the older reading:
a skip beside the selected depth's pass.

#### Patches behind a USE flag

A build applies the patches this host's USE selects and says nothing about the
others: sci-libs/vtk-9.7.2 was published with five patches upstream had already
merged, and `src_prepare` stopped for whoever enabled `gdal` or `cuda`. So after
a build that passed on the host backend, the gates look in its `src_prepare` for
patches that only `use` tests kept out (`use cuda && eapply …`, `if use vtkm;
then …`) and run `src_prepare` once more with the USE that selects them. Nothing
is configured or compiled again.

- A patch that does not apply there fails the `patches` gate, which names the
  flags: `with USE="gdal", which this host leaves off, src_prepare failed for …`.
  The bump is not published, and the build fixer gets that run's log.
- Otherwise the pass says what it covered: `with USE="cuda vtkm" it applied
  vtk-9.6.2-cccl-3.0.patch as well`.
- A run that stops for any other reason, such as a dependency the flag needs,
  fails nothing. The reason lists the patches it leaves unproven under `this
  pass does not cover …`, with the cause.

All of them go in one run. When those flags cannot be set together, each
condition gets its own, up to 6 runs in total. A condition that tests anything
but USE (`[[ ${CHOST} == *-darwin* ]]`) is not evaluated, and its patches are not
mentioned.

#### The QA gate

The `qa` gate runs `pkgcheck scan` on the staged package and never decides a
verdict. pkgcheck already uses every CPU, so a batch runs at most two scans at
once (`autoupdate.qa.concurrency`, an integer of at least 1), whatever
`--concurrency` is; each waits for a slot, and its two-minute budget starts
once it holds one. A scan stopped by that budget is retried
once, and if it times out again the gate is SKIPPED with `pkgcheck timed out
after 2m0s for … on each of 2 attempts … this is not a QA finding`, distinct
from a pkgcheck that ran and failed. The manifest coverage scan shares the same
slots.

#### Where the build gates run

`autoupdate.build.backend` (or `--build-backend` for one run) says where the
build gates of `--check --llm`, `--revive` and `--repair` run:

| Backend | Where | Status |
|---|---|---|
| `host` (default) | this machine's Portage | available |
| `container` | a disposable container started from a local image | available |
| `vm` | a disposable Bentoo VM started by Shidashi | available |

A run never falls back to the host in silence. The backend that proved a bump
is written into its stage record.

##### The host backend's dependency resolve

Before a build gate runs on the host, `emerge -p` resolves the candidate from
its own staged repository (`bentoolkit-staging-<pkg>-<ver>`), registered
through `PORTAGE_REPOSITORIES` next to this host's repositories. Nothing is
written to `/etc/portage`. Whatever the resolve lists beyond the candidate is a
dependency this host lacks, and the build gates are declined (WAIT) naming it.

- **Only build dependencies block a build gate.** No gate merges or runs the
  package, so only `DEPEND` and `BDEPEND` have to be installed. When the full
  resolve lists something, a second one with `--onlydeps
  --onlydeps-with-rdeps=n` separates the build-time closure; what only the
  full resolve lists (`RDEPEND`, `PDEPEND`) is runtime-only, does not decline
  any gate, and is named after the build ones (`also missing, but needed only
  at run time …`) when the build is declined anyway. A second resolve that
  cannot answer keeps the old reading: everything listed blocks. When the full
  resolve itself fails for a run-time cause, the build-time one decides alone
  and the log says so. The same-run check for bumps without build gates still
  reads both classes, because it asks whether the published bump could be
  installed.
- **A patch that no longer applies is FAILED, not WAIT.** Before declining for a
  missing build dependency, the run goes up to `patches`. The sources and the
  patches both come with the candidate, so `eapply` failing there is the
  ebuild's fault whatever this host has installed, and the gate names the patch.
  Any other outcome of that run, a pass included, changes nothing: the bump
  waits for its dependencies. `overlay validate` does the same.
- **A missing account alone does not stop the build phases.** When every
  build dependency missing is an `acct-group/*` or `acct-user/*` package, the gates
  below `install` (patches, configure, compile) still run: an account is only
  needed once files are installed with its owner. The `install` depth is still
  declined naming the account, and the log says the build phases ran anyway.
- **Candidates of the same run see each other.** Before the first candidate is
  validated, `--check --llm` and `--apply` stage every candidate of the run into
  one more repository, `bentoolkit-staging-siblings-<id>-run`, at `priority =
  -1`: below the candidate's own tree, above gentoo. A bump that pins another
  candidate's exact version, like `media-libs/mesa` on
  `~dev-util/mesa_clc-${PV}`, then resolves instead of failing with "there are
  no ebuilds to satisfy". It is built once and only read while the candidates
  run, so the result does not depend on which worker staged what first. It
  holds only the ebuilds, copied from the current ebuild as each candidate's
  own tree is, and it is removed when the run ends. The build still needs the
  sibling installed, so the bump stays WAIT with `publish and install
  <sibling> (a candidate of this same run, so not published yet) first`.
- **A coupled sibling does not stop the patches depth.** When everything the
  host lacks is a candidate of this run that the record names in
  `cooldown_with` (`media-libs/mesa` lacking only `dev-util/mesa_clc` at the
  same snapshot), waiting would never end: the partner is installed only once
  published, and coupled bumps are published together or not at all. The build
  gates then run the phases that do not need it installed, up to `patches`:
  - a bump whose policy asks for `patches` is READY, with the note `validated
    up to patches without <partner> installed … --apply publishes this bump
    only together with it`. So is one that a patch to a build file would take
    to `configure`: its reason ends in `back to patches`;
  - a bump whose policy asks for `configure` or deeper reaches `patches` and
    stays WAIT, the deeper gates declined naming the partner: those phases need
    it installed, and nothing installs it before it is published, a container or
    VM included. To publish such a pair, give the bump that waits an entry with
    `depth: patches` and a `reason` in `autoupdate.validate.packages`;
  - when those phases fail, the bump stays WAIT as before, the reason quoting
    the failure; with a dependency missing the failure is never read as the
    ebuild's, and the LLM fixer is not called.

  The stage record lists the partner under `published_with`, and `--apply`
  promotes that tree only when each listed version is already in the overlay
  or is published together with the bump in the same run; otherwise it is
  **Unproven**, naming the partner. A sibling that is not coupled
  (`requires`, or an undeclared dependency) still waits for its dependency to
  be published and installed.

  The `container` and `vm` backends do the same. They install dependencies, but
  only from published trees, which hold no candidate of the run. When that
  install fails, emerge is asked again with the run's candidates visible. The
  coupled partners it then names are declared in the environment's
  `package.provided`, and everything else is installed. On every backend, only a
  partner the build needs limits the depth; one needed at run time alone
  (`gui-libs/vte-common` for `gui-libs/vte`) does not.
- **A bump that builds nothing still waits for a same-run dependency.** A
  binary record (depth `none`) or a source record held at `options` runs no
  build gate, so the resolve above never ran for it. When the run has
  siblings it now does: a dependency on another candidate of the run that is
  not a `cooldown_with` partner adds a declined `dependencies` gate, and the
  bump is WAIT with `depends on <cpv> (a candidate of this same run, so not
  published yet); published before it, this bump could not be installed`.
  `net-vpn/nordvpn-gui-bin` pins `~net-vpn/nordvpn-bin-${PV}`: without this it
  was READY on its fetch gate and `--apply all` could publish it while
  nordvpn-bin waited. A coupled partner is left to the barrier below, and
  everything else the resolve says (a runtime dependency this host lacks, a
  resolve that cannot answer) changes nothing: a prebuilt package is not
  built here.
- **Versions held by the cooldown are named as such.** A dependency the
  overlay's cooldown block masks is an overlay version waiting for time, not a
  broken one. A host that links `.autoupdate/cooldown.unmask` resolves it and
  only lacks it installed: the reason is a plain `install <atom>`, noting that
  users still wait for it. A host that does not link it gets a refused resolve,
  which is read as the same answer rather than "could not be determined", and
  the reason says how to unmask it on this host (link `cooldown.unmask` into
  `/etc/portage/package.unmask`) or to validate the bump in a lab VM.
  `bentoo overlay cooldown confirm` is never suggested: it releases the
  version to every user, and a local validation is no reason to do that.
- **A REQUIRED_USE refusal is this host's USE configuration.** When the
  resolve stops at `The following REQUIRED_USE flag constraints are
  unsatisfied` and `.autoupdate/targets.toml` does not explain it, the build
  gates wait on the host and the reason names the package emerge refused and
  the constraint, instead of "could not be determined":
  `this host's USE configuration does not satisfy the REQUIRED_USE of
  media-gfx/zbar-0.23.93-r3::gentoo, a dependency of
  media-plugins/gst-plugins-zbar@stable-1.28.10 (introspection? ( gtk ))`.
  Changing that package's USE in `/etc/portage/package.use` lets this host
  build the bump.
- **A USE change asked for in a VM or container is about its image.** When the
  dependency install there stops at `The following USE changes are necessary to
  proceed`, the reason quotes the change and says to prove the bump with
  `--build-backend host` if this host already has that USE. `sys-process/parallel`
  needs `dev-lang/perl[perl_features_ithreads]`, which the image's perl lacks.
- **A dependency no ebuild satisfies is the candidate's defect.** When the
  resolve stops at `there are no ebuilds to satisfy "<atom>"` and the package
  requiring `<atom>` is the candidate itself, no repository this host has
  synced and no candidate of the run carries a matching version, so no system
  could install the bump. The `dependencies` gate reports FAILED (HUMAN) naming
  the atom, and the run's candidate of that package when it has one at another
  version; the bump is not published. A partner such as
  `dev-python/libvirt-python`, which pins `app-emulation/libvirt:0/${PV}`, has
  to be published after, or with, the matching version of the package it pins.
- **Coupled bumps are published together.** Members of one `cooldown_with`
  group applied in the same run meet right before promotion: when any of them
  ends without reaching it (unproven, waiting, failed, held), every other one
  is held too and stays WAIT with `<partner> (coupled by cooldown_with and not
  published in this run; …)`. A member whose partner has a pending candidate
  that the run does not apply at all (a single `--apply <pkg>`) waits the same
  way, so apply such a pair with `--apply all`. A held member that passed its
  gates keeps its proof, so the next run publishes both once the partner is
  proven. Members ordered into different waves by `requires` are not held
  for each other, and the run logs a warning naming them.
- **An installed package pinning the old version is named.** When the resolve
  ends in a slot conflict because an installed package pins the candidate's
  previous version, the bump stays WAIT with `bump <package> together with it
  (the installed <cpv> pins <atom>)` instead of the raw emerge output.

##### The host backend's sandbox

A build runs code the bump brought in: configure scripts, build systems,
test suites. On the host backend, bentoo runs `ebuild` inside
[bubblewrap](https://github.com/containers/bubblewrap) (`bwrap`, from
`sys-apps/bubblewrap`), so that code cannot read your files or reach your
network. Inside the sandbox:

- the system is visible read-only;
- `/home`, `/root`, `/tmp`, `/var/tmp`, `/run` and `/etc/bentoo` are empty,
  which hides your files and keys, other builds, and the host's sockets
  (ssh-agent, D-Bus, `docker.sock`, the DNS resolver's);
- the network holds only loopback, and IPC and process IDs are separate;
- the staged tree and the distdir are readable (a `DISTDIR` that is a symbolic
  link is resolved first), and a private `PORTAGE_TMPDIR`, created under the
  host's own and removed after the build, is the only writable place;
- Portage runs as your user and group (`PORTAGE_USERNAME`,
  `PORTAGE_GRPNAME`), and `ccache` is off, because a build that could write
  the shared cache could plant objects a later, real build links.

Because the network is cut, a sandboxed pass counts as isolated, and
`--require-isolation` is satisfied on a host whose Portage cannot create a
network namespace by itself.

The network stays cut even for an ebuild that declares
`RESTRICT="network-sandbox"` (one that fetches during the build, such as a Go
package running `go mod download` in `src_unpack`): such a build could only
die offline. Its build gates are not run on the host backend; they are SKIPPED
over the candidate, naming the restriction, so the bump is HUMAN and never
published unbuilt. Prove it with the `container` or `vm` backend, where
Portage's own sandbox honours the restriction, or remove the network need (for
a Go package, a vendor tarball).

When `bwrap` is missing, or the kernel does not let it create user
namespaces, the build is not run: every build gate is SKIPPED with the reason,
as a host cause, and nothing runs unsandboxed. Install `sys-apps/bubblewrap`,
or use the `container` or `vm` backend. The container and VM backends are
separate machines and are not wrapped.

The sandbox covers the build gates of `overlay autoupdate`, `overlay validate`
and `overlay compare`. It does not cover `pkgdev manifest` (which fetches the
distfiles and needs the network) or the generation of a Go vendor tarball.

##### Build gates never sign

Every build gate, on every backend, builds with `USE="-secureboot
-modules-sign"`. Signing says nothing about whether a bump builds, and the
key it needs is the host's private Secure Boot or module signing key
(`/var/lib/sbctl/keys/db/db.key`, `MODULES_SIGN_KEY`), which an
unprivileged gate cannot read and should not. Both eclasses
(`secureboot`, `linux-mod-r1`/`kernel-build`) skip every signing step,
key lookup included, when the flag is off. USE from the environment outranks
`make.conf` and `package.use`, so a host-wide `USE=secureboot` does not reach
the gate; the dependency resolve uses the same USE. Every PASS says so —
`signing was disabled for this proof` — so a READY never means signed
artifacts were built.

When a build still fails in `pkg_setup` on a file it cannot read, the next
run declines the gate and names the path instead of paying for the same
failure. For a plain file the advice is to make it readable by the `portage`
group. For anything that looks like key material it never is: the ebuild then
signs regardless of its USE flag, so prove the bump in a lab VM
(`autoupdate.build.backend: vm`), or make the signing depend on the flag. A
record written by an earlier release, whose gates still signed,
is dropped on the next run and the gate builds again.

##### The container backend

```yaml
autoupdate:
  build:
    backend: container
    container:
      image: localhost/bentoo-build:2026.11.12   # required
      runtime: podman                            # optional: podman, then docker
      cpus: 8                                    # optional: run --cpus
      memory: 16g                                # optional: run --memory
```

`cpus` and `memory` cap every build container (`run --cpus`, `run --memory`);
unset, the container may use the whole host. The container gets none of this
host's environment, so `MAKEOPTS` or `GOMAXPROCS` set here never reach the
build: the image's own `make.conf` sizes it, and an image made on a larger
machine (the 2026.11.12 one carries `MAKEOPTS="-j32 -l32"`) would take every
core. Set `cpus` to the host's budget, and give the image a `MAKEOPTS` to match,
so make does not start more jobs than the cap lets run. A value that is not a
positive number of CPUs, or a size with `b`, `k`, `m` or `g`, stops the run
before any work, naming the key.

One container is started at the first build and removed at the end of the
run. For every bump, bentoo:

1. replaces a container that has already built with a new one, so the pass
   whose verdict is recorded never inherits an earlier build's disk;
2. sends the staged tree and the archives its Manifest names into the
   container by `tar`, at the same absolute paths;
3. registers the staged tree in the container's `repos.conf`, in place of the
   previous bump's;
4. installs the build dependencies with
   `emerge -1 --onlydeps --with-bdeps=y --getbinpkg`, from this host's overlay
   when the image's own is too old (see
   [below](#masks-and-dependencies-newer-than-the-image)). A failure here is the
   environment's: the bump is WAIT and the LLM fixer is not called. A coupled
   partner that is a candidate of the same run is left out instead (see "A
   coupled sibling does not stop the patches depth" under
   [the host backend](#the-host-backends-dependency-resolve));
5. runs the build gates inside, with the gate's own environment and none of
   this host's `PATH` or `HOME`.

Manifests, git and the LLM agents stay on the host. bentoo **never pulls or
imports an image**: an image missing from the runtime's store stops every
mode that builds before any work, saying how to load one.

Isolation is measured inside the container, not on the host. Under rootless
Podman the container gets `CAP_SYS_ADMIN` and `CAP_NET_ADMIN`, bounded by its
user namespace, so Portage's network, IPC and PID sandbox works and a pass is
not labelled `unverified isolation`. Docker and rootful Podman get neither,
because there the capabilities would reach the host; their passes say
`unverified isolation`.

The image must carry a Portage tree: `::gentoo`, and `::bentoo` too, so that
most bumps resolve with the trees the image's binary packages were built from. A
Bentoo live ISO can be turned into such an image without root:

```sh
bsdtar -xf bentoo-<date>-minimal-systemd-v3.iso LiveOS/squashfs.img
sqfs2tar LiveOS/squashfs.img | podman import - localhost/bentoo-base:<date>
cat > Containerfile <<'END'
FROM localhost/bentoo-base:<date>
COPY --from=gentoo . /var/db/repos/gentoo
COPY --from=bentoo . /var/db/repos/bentoo
END
podman build --build-context gentoo=/var/db/repos/gentoo \
  --build-context bentoo=/var/db/repos/bentoo -t localhost/bentoo-build:<date> .
```

The ISO's own trees are empty, which is why the second layer copies the
host's.

##### The vm backend

```yaml
autoupdate:
  build:
    backend: vm
    vm:
      iso: /var/tmp/shidashi-isos/bentoo-2026.11.12-minimal-systemd-v3.iso  # optional
      shidashi: /usr/bin/shidashi                                           # optional
      worker: bentoo-lab                                                    # optional
```

Each build VM is `shidashi vm start --dev`: the ISO's own pinned `::gentoo`
and `::bentoo` trees, a work disk created anew for `/var/tmp` and the
distfiles, and the binhost the ISO was built against. What Shidashi warns of
while it starts, such as a binhost that does not answer, is logged as a WARN:
without it, every dependency is compiled. Without `iso`, Shidashi
boots its newest minimal ISO. The steps are the container's (fresh VM before
each pass, `tar`, `repos.conf`, `emerge --onlydeps`, build inside), and
commands run with `shidashi vm run --stream --timeout 0`: no time limit, the
output passed through as it is written. The build runs as root in the guest,
where Portage's sandbox works, so its passes are isolated.

`worker` runs every build VM on that paired Shidashi build worker
(`shidashi vm start --dev --worker`, Shidashi 0.4.0 or newer): Shidashi boots
it there and relays each `vm run` and `vm stop` over ssh, so the builds load
the worker, not this host. `iso` is still a file on this host: Shidashi
sends it to the worker with rsync, and again only when it changed. With no
`worker`, the VM runs on this host, or on the worker `SHIDASHI_DEV_WORKER`
names. Either way the proof record ends with `on worker <name>` when the VM
ran on one.

A Shidashi without `vm start --dev`, a `worker` with a Shidashi that cannot
relay to one, an `iso` that is not a file, or no ISO at all stops every mode
that builds before any work.

##### Masks and dependencies newer than the image

An image or an ISO knows the overlay as it was on the day it was made. For both
backends, bentoo hands in what this host knows since:

- **A mask does not stop a proof.** A mask asks users to wait; the proof is what
  they wait for. The environment accepts every atom of the
  `profiles/package.mask` entry that masks the candidate, and the versions the
  cooldown holds, as a host that links `.autoupdate/cooldown.unmask` does. The
  whole entry counts, because versions masked together need each other: mdds 4,
  libixion 0.21, liborcus 0.22 and the LibreOffice built with them. So keep such
  a chain in one entry, with no blank line inside it. A dependency that another
  entry masks stays masked, since no user could install the bump either.
- **This host's overlay stands in when the image's trees do not resolve.**
  `media-libs/vulkan-layers` may need a `vulkan-utility-libraries` published
  after the ISO was made. The overlay is then sent in, without its hidden
  entries (`.git`, `.autoupdate`), registered in the place of the image's copy
  for that one candidate, and the install is tried once more. Uncommitted
  changes go with it, as they do on the host backend. `::gentoo` stays the
  image's, and an older binary package that satisfies a dependency is taken over
  a newer ebuild, so the newer overlay does not have everything compiled again.
- **A binary package that no longer fits is built from source.** A binary
  package remembers the versions it was built against. When the environment
  cannot provide one of them, the resolve fails although the same package builds
  from source: `dev-cpp/libcmis`, built against an older boost, kept
  `app-office/libreoffice` waiting. Emerge names the binary package at fault, and
  the install is tried again without it. A slot conflict names none, so it still
  waits.

##### What the proof records, and a lost environment

The stage record names what the gates ran against: the container image and
its id, or the ISO and its tree pin (`bentoo-2026.11.12-minimal-systemd-v3.iso
(p20261101.28ad071a)`). On the host it is the `::gentoo` sync time. When this
host's overlay stood in for the image's, the name ends with
`, with this host's bentoo`; when a dependency was built from source because
its binary package did not fit, the name says which.

When a build fails in a container or VM, bentoo asks the environment to run a
no-op before blaming the ebuild. An environment that no longer answers (a VM
that died, a container that was removed) failed the build: the bump is WAIT
and the LLM fixer is not called. The checks that read this host's Portage and
build directory are skipped for such a build, because the environment
installed its own dependencies and built in its own directory.

#### A build budget

`autoupdate.build.budget` (or `--build-budget` for one run) is a duration such
as `45m` or `2h`. A bump whose depth would compile (`compile` or `install`) is
taken no further than `configure` when its package averages more than the
budget on this host, or has no build history here; the plan shows the capped
depth and the reason per package:

```text
www-client/chromium  configure  ...; capped at configure by the 30m0s build budget: it averages 1h44m29s over 29 merge(s) here
sys-libs/zlib        install    ...; within the 30m0s build budget: it averages 7s over 4 merge(s) here
```

The history is `qlop -a -M`, read once per run and shared by the plan and the
run, so the depth you confirm is the depth that runs. A host where `qlop`
cannot answer has no history, so every package counts as expensive, and the
run says so. The budget caps `--depth` too, and is the operator's own
instruction: a capped bump is not counted as skipped by policy.

The history is this host's even when the gates run in a container or VM, so it
is an estimate of relative cost, not of the time there. `--apply` resolves the
depth the same way: with the budget in the config file, it asks for the depth
the check proved; a budget given only to `--check` makes `--apply` ask for the
uncapped depth and report the bump Unproven. Pass the same `--build-budget` to
both, or set the key.

Only one run uses the build environment at a time: a second `--check --llm`,
`--revive` or `--repair` exits at once, naming the PID and start time of the
run that holds `build-session.bentoo-lock` in the autoupdate state directory.

#### How many manifest runs download at once, and when one is stopped

`--apply all` and the validation of `--check --llm` both run `--concurrency`
packages at once (default 10). Inside that pool each expensive stage has its
own bound: downloads (below), builds (`autoupdate.build.concurrency`, default
1: a build owns the machine), pkgcheck scans (`autoupdate.qa.concurrency`,
default 2) and LLM agents (2). So the next package's
distfiles download while the current one builds, instead of waiting for it.
A graduation target still runs right after its own candidate.

The manifest step downloads the bump's distfiles before it digests them.
However many packages `--concurrency` runs at once, only
`autoupdate.manifest.concurrency` of them (default 4; `--manifest-concurrency`
for one run) download together; the others wait for a slot, and the wait
costs them none of their time. Forty runs downloading over one link each got
a fortieth of it, so a large archive (zed's crates, vtk) could not finish in
any fixed budget.

A run is stopped by progress, not by the clock:

- **Stall** — no output from `pkgdev` or its fetcher and no byte added to the
  distdir for `autoupdate.manifest.stall_timeout` seconds (default 300). On
  the host's shared DISTDIR another run's download counts as progress too,
  which can only keep a run going longer.
- **Ceiling** — `autoupdate.manifest.timeout` seconds (default 3600), however
  steadily the run progresses.

The error names the limit that fired and the key that raises it, for example
`manifest step timed out: no download progress for 5m0s
(autoupdate.manifest.stall_timeout raises it)`. Either one is the
environment's failure, not the ebuild's: the bump is WAIT and the LLM
manifest fixer is not called.

**A file upstream has not published yet.** Upstreams often tag a release
before every archive is uploaded (a GitHub release with half its assets, a
vendor page ahead of its CDN, a fork's crates tarball). When a staged
manifest fails, the check probes (HEAD) each candidate distfile the run could
not fetch, and the bump is WAIT, with the LLM manifest fixer not called, when:

1. the file's URL answers `404`;
2. a published version of the package fetched a URL of the **same shape**:
   identical once every run of digits is ignored, read from the overlay's
   committed md5-cache and listed in the published Manifest. One SRC_URI
   template gives that for two versions, however the version is spelled
   (`v${PV}`, or a derived `MY_PV`);
3. that published URL still answers `200`.

The reason names both URLs:

```text
dev-util/goose-bin-1.62.0: upstream has not published goose-bin-1.62.0-amd64.tar.bz2 yet: https://github.com/aaif-goose/goose/releases/download/v1.62.0/goose-x86_64-unknown-linux-gnu.tar.bz2 answers HTTP 404, while https://github.com/aaif-goose/goose/releases/download/v1.61.1/goose-x86_64-unknown-linux-gnu.tar.bz2 of the published 1.61.1 still answers; retry later, …
```

**A host that does not answer.** The bump is also WAIT, with the fixer not
called, when a distfile is missing because the host of its first SRC_URI
address gave no answer: a connection refused or dropped, a timeout, a DNS
server that failed. No ebuild edit brings a server back, and the fixer asked
anyway rewrote the correct SRC_URI of sci-libs/vtk while `gitlab.kitware.com`
was down. The first address decides because it is upstream's own; a fallback that
is down says nothing about the ebuild. A host name that does not exist, a refused
certificate and every HTTP status are left to the rules around this one.

Any other 404 still goes to the fixer, which can point SRC_URI elsewhere: a
URL no published version used (a changed template), or a published URL that
fails too (the host moved). So does any other status, a probe that could not
answer, or a run with no published md5-cache entry to compare with. At most
16 URLs are probed per failure. The probe cannot tell a late upload from an
asset upstream renamed for good: both read as WAIT, and a WAIT that repeats
over several days for the same URL means the SRC_URI needs a hand edit.

When the package's registry `url` is a GitHub releases API endpoint
(`https://api.github.com/repos/<owner>/<repo>/releases…`), the check also
reads that release and looks for an asset named exactly like the missing
distfile. When it finds one, the reason says the file **is** published and
where, and that SRC_URI should point there; the bump is still WAIT, nothing
rewrites SRC_URI, and the fixer is not called:

```text
app-arch/rpm-6.1.1: upstream HAS published rpm-6.1.1.tar.bz2, at https://github.com/rpm-software-management/rpm/releases/download/rpm-6.1.1-release/rpm-6.1.1.tar.bz2 (an asset of the release https://api.github.com/repos/rpm-software-management/rpm/releases/latest lists), but SRC_URI fetches https://ftp.osuosl.org/pub/rpm/releases/rpm-6.1.x/rpm-6.1.1.tar.bz2, which answers HTTP 404; point the ebuild's SRC_URI at the release asset by hand …
```

**A file of this overlay's own that is not uploaded.** Some distfiles exist only
because this overlay makes them: a `node_modules` archive, or a vendor tarball
the [vendor step](#vendor-tarballs) cannot build. A distfile is one of those when
every address `SRC_URI` gives for it is on a host of `autoupdate.vendor.hosts`; a
copy kept beside upstream's address is not. Before the manifest step downloads
anything, the check asks that host for each such file it does not have here. A
`404` ends the bump there, WAIT, and the reason names every file to upload:

```text
dev-util/basedpyright-1.40.3: … this overlay's own distfile is not served: HTTP 404 from https://distfiles.obentoo.org/basedpyright-node_modules-1.40.3.tar.xz; generate and upload it, waiting does not bring it …
```

The question goes past the CDN's cache, so it leaves no 404 there for the users
of the file. When the host holds the file and only its CDN still answers `404`,
left by a request older than the upload, the reason asks for that address to be
purged instead. Any other answer, or none, stops nothing.

**A file that is not the one its address names.** A new version has no digest to
compare with, so whatever the server sent would be digested and published, and
users who later download the right file would fail on it. After `pkgdev
manifest`, the bump is WAIT with `upstream served a different file than the URI
names` when a distfile:

- opens as another format than its extension promises (a `.tar.gz` that is
  bzip2, an archive that is an HTML page); or
- is a GitLab source archive (`/-/archive/<ref>/…`) whose top directory is not
  the one GitLab gives that ref, or is not a plain name (it holds `..` or a
  character that does not print; the message does not repeat it).

`gitlab.freedesktop.org` did the first two from 2026-12-22: it finds a generated
archive in its cache by commit alone, so the address of a commit can return the
archive of a branch, or another compression. The answer changes within hours, so
running the check again later is the way out. Nothing in the ebuild is wrong and
the fixer is not called. Contents the check does not recognise are left to the
gates.

Portage downloads one package's distfiles one after another, so a staged
manifest first downloads the missing ones itself, in parallel:
`autoupdate.manifest.fetch_jobs` at a time (default 8). The list is the
candidate's own expanded SRC_URI, read with egencache; renamed files
(`uri -> name`) are stored under their name. It skips files already in the
distdir (linked from the cache, or produced by the vendor step), `mirror://`
and other non-http(s) URIs, and every file of a `RESTRICT=fetch` package
except a `fetch+` URI. Each file is written under a temporary name and renamed
once complete. The step is best effort: a file it cannot download (an error,
no byte for half the stall timeout, an interrupted run) is removed and left
for `pkgdev`, which still verifies every digest. It runs under the stall
timeout and the ceiling, and its bytes count as progress. The published
`pkgdev manifest` on the host DISTDIR (`overlay sweep`) does not prefetch.

Each file is asked for once: a prefetch download is never retried, so an HTTP
404 fails at once and a 5xx or a reset is left to `pkgdev`'s own fetch. A URL
that answered 404 is remembered for the rest of that package's apply, so the
"not published yet" probe above does not ask for it again. The
`prefetch: downloaded distfiles before manifest` line in the log file names
the slowest file (`slowest`, `slowest_ms`) and each file it could not
download with its cause (`failures`, for example
`td-setup-linux-x64-7.5.3.tar.xz: HTTP 404`). A long `duration_ms` with a
404 among the failures is the other files' transfer time, not the 404.

A staged manifest also links the published Manifest's version-free distfiles
(a Rust package's crates, a data archive every release shares) from the
distfiles cache or the host DISTDIR, so a bump downloads only what changed.
A forced staged manifest (the `--repair` re-validation) copies every cached
distfile instead of linking it: under `--force` pkgcore checks the size of the distdir entry
itself, and a symlink's size is the length of its target path. On btrfs and
XFS the copy is a reflink and takes no space.

#### When an upstream host stops answering

Five failures in a row open the host's circuit breaker: for 30 seconds every
request to that host is refused without being sent, so one dead server does not
hold the whole run. The packages it refused are not lost. After the pass they are
checked again one at a time, in up to three rounds, after 32, 64 and 128 seconds.
Each round stops at the host's first new refusal, and the next one starts with
another package, so one address that always fails cannot speak for its host. The
revive scan does the same, without waiting again for a host that stayed silent
through all three rounds.

What still fails is reported with the reason the host's last request failed, on one
line per host:

```text
ERROR download.gnome.org: 21 packages not checked, the host kept failing (last failure: server error: status 503): app-crypt/libsecret, dev-cpp/mm-common, …
```

#### What `--check --llm` prints while it builds

On a terminal, `--check --llm` draws a live region while its gates build,
headed "Validating updates" (a `--repair` re-validation's is "Re-validating the
repair"). A row is ✓ only for a READY bump; any other state is ✗ and named on
the row, and a HUMAN bump that left a repair bundle names `--repair` there.
Ctrl+C in the region stops the build in flight. The region keeps to the
terminal exactly as `--apply`'s does, below.

#### What `--apply` prints

On a terminal, `--apply` draws a live region;
[Live output](behaviour.md#live-output) says when it does and how to turn it
off. The region keeps to the terminal:

- Every row is cut to the terminal width minus one column and ends in `…` when
  cut, except a log line bentoo routes into the region (a `warn:` line, for
  example): it is wrapped onto as many rows as it needs, so a URL or path it
  names stays whole. The region is redrawn when the terminal is resized, so
  the terminal itself never wraps a row.
- When the region would be taller than the terminal minus one row, the oldest
  finished packages fold into one line, `… N earlier package(s) finished`;
  if that is not enough, the running packages' output tails lose their oldest
  lines. The header and the row of each running package are never dropped.
  Log lines bentoo routes into the region fold the same way, oldest first,
  into `… N earlier log line(s)`, after the finished packages and before any
  tail is cut; the run summary and a confirmation prompt are never dropped.
- A pending entry the overlay already satisfies is pruned, not failed: its
  row is marked `–` (`SKIP` in plain output), like the summary's `Obsolete`
  count.
- A failed package's `✗` row shows only the first line of its error. When the
  failure left a repair bundle (see
  [Repairing a failed bump](#repairing-a-failed-bump)), the row ends with
  `(repair: bentoo overlay autoupdate --repair <cat/pkg>)`;
  on a narrow terminal the error text is what gets cut, so the hint stays
  readable.
- A build gate's `ebuild` streams its output into its package's tail instead
  of writing to the terminal. Only the compile step's `sudo`/`doas` password
  prompt still gets the terminal.

When the run ends, the region is released and every finished package's
`✓`/`✗` row is printed once below it, oldest first, neither folded nor cut.
A `Ctrl-C` or an interrupted run releases the region the same way, so its rows
are printed once too; the package still running at that moment is reported in
the Apply Result.

Without the live region (plain mode), each package event is a
`[<cat/pkg>] …` line on stderr, as before. A build gate's output is not
streamed there; it is captured for the build verdict and the failure.

##### The output of a failed manifest run

When the staged Manifest step failed, the Apply Result prints the error on
one line, then the output of each failed `pkgdev manifest` run once, under its
label: `first manifest run`, then `re-check after LLM fix` when the manifest
fixer ran and the check after it failed too.

```text
    first manifest run output:
      … 212 earlier line(s) omitted
      <the last 40 lines>
      Full log: ~/.config/bentoo/autoupdate/logs/dev-go/govulncheck/1.9.0/first-manifest-run.log
```

At most the last 40 lines are shown. Blank lines and `wget` dot-progress rows
are dropped before counting, and the `… N earlier line(s) omitted` line
appears only when lines were cut. The run's log, with every resolved secret
masked, is written in mode 0600 to
`<logs>/<category>/<package>/<version>/first-manifest-run.log` (or
`re-check-after-llm-fix.log`), where `<logs>` is the `logs` directory of the
autoupdate state (`$XDG_CONFIG_HOME/bentoo/autoupdate/logs`, else
`~/.config/bentoo/autoupdate/logs`). A later run of the same version replaces
it. No flag or config key moves it. While the run is going, its output is kept
in a hidden `.childrun-spill-*.log` file in `<logs>`, removed when the run
ends; a spill older than one hour, left by a run that was killed, is removed
when the next `--apply` starts.

The Manifest step of an apply that does not stage its tree still prints the
run's output inside the error, with no log file.

##### What the LLM agents are doing

The manifest fixer (`llm-fix`), the build fixer (`llm-build-fix`) and the bump
reviewer (`review`) run `claude` with `--output-format stream-json --verbose`
and report as they go. Each tool call adds a line to the package's tail:

```text
llm-fix: Read <staged package dir>/govulncheck-1.9.0.ebuild
llm-fix: Bash pkgdev
llm-fix: WebFetch go.dev
llm-fix: WebFetch(proxy.golang.org) denied
```

The target is the file path, else the first word of the command (leading
`NAME=value` assignments are skipped), else the URL's host; it is masked for
known secrets and capped at 160 characters. Each tool the agent was refused
adds a `<stage>: <tool> denied` line when its run ends. The model's text is
never shown. The lines are best-effort: a burst faster than the region takes
them can lose some, and bentoo then logs one warning with the package, the
stage and how many were dropped. No line is added once the agent's run has
returned. In plain mode they are `[<cat/pkg>] …` lines on stderr.

Each agent that may fetch is told which hosts it reaches: the package's own
(for the registry fixer, the record's and those of the ebuild's `HOMEPAGE` and
`SRC_URI`), the site one level above each, and GitHub; see
[SECURITY.md](../SECURITY.md#llm-agents).

The build fixer also reads what the failed build on the host backend left
unpacked: the rejected hunks of a patch (`*.rej`), `config.log`, the file a
patch was cut against. It cannot change those sources, and they are deleted when
it returns.

The manifest fixer's only shell command is `pkgdev manifest`. It reads text it
cannot trust (pkgdev's output quoting upstream URLs, upstream pages), so the
rest of pkgdev is refused: an injected `pkgdev commit` or `pkgdev push` would
publish its edit. The CLI checks each part of a compound command on its own.

The whole event stream is kept in
`<logs>/<category>/<package>/<version>/<stage>-agent.jsonl` (mode 0600), with
every known secret masked, JSON-escaped forms included. bentoo never writes it
through a symlink. The registry fixer still uses plain JSON output and reports
no lines.

The registry fixer reads upstream pages, so its edit is checked against its
task in code rather than trusted. Before the re-check, the whole `.autoupdate`
directory is compared with a snapshot taken before the agent ran. The edit is
reverted, and the package is reported with "registry fix reverted: edit
outside the failed package's entry" and what changed, when it:

- adds, removes or changes any other entry of `packages.toml` (values are
  compared, so a comment or blank line elsewhere is not a change);
- changes the failed entry's `meta` block, whose `fetch_url` receives the
  operator's secrets;
- adds or changes a header of the failed entry whose value expands `${VAR}`;
- creates, changes or deletes any other file under `.autoupdate`, `scripts/`
  included.

An agent that leaves `packages.toml` as it was fixed nothing, even when the
re-check passes because the server answers again: it is counted as skipped, not
as fixed, with `no edit made` or `passes again without an edit`.

A record that passes the re-check, edited or not, counts as checked in the run
that repaired it: the report shows its version, `--llm` validates the bump it
reveals, and it no longer makes the exit code 1 or 2. Its `ERROR` line stays on
stderr, printed before the question was asked.

#### Reviewing an LLM repair

A passing gate proves that a repaired ebuild builds, not that the repair is
right: a `sed` that matches nothing passes every gate. So a bump whose gates
pass only after the build or Manifest fixer edited it is reported HUMAN, by a
`repair-review` gate that says what the fixer changed and which `diff -ru` shows
it. Its proof is kept. Once you have read the repair, publish it by name:

```bash
bentoo overlay autoupdate --apply <cat/pkg>
```

`--apply all` leaves such a bump out, and `--revive` leaves it pending. To change
the repair first, use `--repair <cat/pkg>`: a bump that passes after your own
session needs no second review. Running `--check --llm` again discards the
repaired tree and starts over.

The fixer can only read and edit files, so bentoo completes its repair before the
gates run again:

- When the fixer edited a file under `files/` that a published ebuild uses too,
  bentoo saves the edit under a name with the new version
  (`netdata-2.13.0-system-libs.patch` becomes `netdata-2.13.2-system-libs.patch`),
  points the candidate at it and puts the original back. The repair's summary names
  the file, and `--apply` publishes it. A name the ebuild builds from anything but
  a literal, `${PN}` or `$PN` is left as the fixer wrote it.
- When the fixer edited the ebuild, its Manifest is regenerated, since `SRC_URI` may
  name other archives now.

The fixer reads the sources of the failed build, rejected hunks included. When
the build ran in a VM or container they are copied to this host for as long as
the fixer runs: regular files only, up to 4 GiB. A larger tree, or a copy that
fails, is logged as a WARN, and the fixer works from the build log alone.

#### Repairing a failed bump

When `--check --llm` leaves a bump to the maintainer (HUMAN), the staged tree
is kept and a repair bundle, `.bentoo-repair.json`, is written at its root
(mode 0600); the next step is
`bentoo overlay autoupdate --repair <cat/pkg>`.

An interactive check offers that step itself, after its report and before
the registry reconciliation. One HUMAN bump with a bundle goes through the
`--repair` flow below. Several go through **one** session for all of them,
the same flow as `--repair <a>,<b>,…`: every bundle is shown, one question is
asked (`n` skips them all), and once the session exits every tree is
re-validated in the run's order with nothing more to answer, ending with a
summary of which are proven. Each tree gets its own `[i/N] <cat/pkg>` block,
whose verdict is headed `Re-validation: [i/N] <cat/pkg>`, and each one not
proven is listed in the summary with why: its state (`HUMAN`, `WAIT`), or
`not re-validated` with the cause printed in its block, as when the run is
stopping. A repair's outcome is printed and never changes
the check's exit code. Nothing is offered under `--yes`, to a run without a
terminal on both stdin and stdout, or without `claude` on `PATH`.

The shared session runs in the staging root with one `--add-dir` per staged
tree, the same permission mode, deny rules and environment as a single
repair, and a prompt carrying every bundle. It resumes no fixer session:
claude resumes one at most, so each bump's failure text is in the prompt
instead. A bundle the session cannot take (refused as `--repair` refuses it)
is reported and left out; the others still share the session.

The bundle (schema 1) records the package, the current and candidate versions,
the failed stage (`manifest`, `llm-fix`, `llm-build-fix`, `re-check`,
`gate:<name>`, `adopt`, …), the failure text (passed through the same secret
redaction as the log, last 16 KiB), the tools the unattended agent was refused,
the staged tree, the candidate ebuild, the upstream URLs, the claude session
of the unattended build fixer that tried it (`fixer_session_id`), and its
creation time. The staged sweep (`bentoo overlay staged`) keeps any tree that carries a
bundle. After a `--repair` that did not pass, the bundle carries a
`repaired_at` mark, and a later `--apply` or `--check` of that package does not
restage over the tree: it refuses the package with `staged tree kept for
repair: bentoo overlay autoupdate --repair <cat/pkg>, or delete <bundle> to
give the repair up`, leaving the tree, its bundle and the pending entry as they
were. A bundle without the mark, as a plain failed check writes it, is restaged
over as before. That mark is the only part of the bundle `--apply`
and `--check` read; everything else in it is for `--repair` and for you.

Staged trees live under `<autoupdate>/staging/<category>/<package>/<version>`.
Each holds the candidate ebuild with the package's `files/` and `metadata.xml`,
plus the overlay's `eclass/` and `profiles/`, so pkgcheck there (the QA gate,
and the QA note after an LLM fix) reads the same remote-ids and USE flag
descriptions as in the published overlay.
For a slotted key the package directory writes the slot's `:` as `.`
(`net-libs/nodejs:26` → `staging/net-libs/nodejs.26/…`), because the staged
tree is the build fixer's own directory and a `:` cannot appear in its
permission rules; a label keeps its `@` (`zed@stable`). `--repair` still takes
the key as written in `packages.toml`. Trees staged by 0.50.3 or older under
`<package>:<slot>` are no longer looked up: rerun `--check` to restage the
bump, then delete the old directory by hand (`bentoo overlay staged` keeps a
tree that carries a repair bundle).

To give a repair up, delete the tree's `.bentoo-repair.json`. With the bundle
gone, the next `--check` restages the package from scratch, and the staged
sweep treats the tree like any other.

`--repair <cat/pkg>[,<cat/pkg>…]` takes one package or a comma-separated list
repaired in one shared session (above); a list is exit 0 only when every
bump in it ends proven. It cannot be combined with another mode and needs a terminal
on stdin and stdout and `claude` on `PATH`. It refuses, with exit 1 and before
asking anything, when no bundle exists (it lists the packages that have one),
when the bundle does not parse or names a tree that is gone or is not the
directory it sits in, and when the package's pending candidate is not the
bundle's version. It takes the overlay lock for the whole run, so a concurrent
`--apply` reports the lock as held.

It prints the bundle and asks `Start an interactive claude session in <dir>?
[y/N]`. `--yes` never answers this question; anything but `y` or `yes` exits 0
and changes nothing. On `y`, `claude` runs in the foreground in the staged
package directory, seeded with the bundle. When the bundle names the build
fixer's session, that session is resumed as a fork (`--resume <id>
--fork-session`), so the conversation starts from what the fixer already read
and tried, and the fixer's own record is left as it was. With
`autoupdate.llm.kyomei` that session is recorded in the directory kyomei serves,
so the repair session runs with that `CLAUDE_CONFIG_DIR`, account and settings. A
session that is no longer recorded, or whose account kyomei cannot deliver, is not
resumed: the repair session starts from the bundle, in your own directory:

- permission mode `default`: every command, fetch and edit is asked for;
  `--dangerously-skip-permissions`, `bypassPermissions`, `acceptEdits` and
  `dontAsk` are never passed;
- deny rules for editing anything under the published overlay and for reading
  or editing the secrets files; bentoo adds deny rules only, never allow rules,
  and your own claude settings, plugins and `CLAUDE.md` apply;
- the environment is yours minus every `BENTOO_*` variable, `GITHUB_TOKEN`,
  `GH_TOKEN`, `GITLAB_TOKEN` and the variables named by `llm.api_key_env` and
  the search provider's `api_key_env`;
- Ctrl+C and SIGQUIT belong to the session; bentoo is not stopped by them.

When the session exits, with any status, bentoo proves the edited tree the way
`--check` does — manifest (forced, since the kept tree's Manifest is already
complete and would otherwise fetch nothing for the gates to read), then the gates, at no less than the depth recorded
for the tree, and at `--depth=compile` when the bundle failed at the compile
gate — with no LLM agent, and publishes nothing. A READY tree gets a proof
record and its bundle is removed; publish it with
`bentoo overlay autoupdate --apply <cat/pkg>`, which promotes exactly the
repaired ebuild the proof names. Any other verdict rewrites the bundle with the
new stage, the failure text and the `repaired_at` mark, and exits 1. Two cases skip the re-validation, leave the
tree as the session left it and mark the bundle, exit 1: bentoo received
SIGTERM or SIGHUP during the session (run `--repair` again), or the run was
interrupted before it.

A `--repair` session is stricter than an LLM repair. One that changes
or adds a file under `files/`, or changes `metadata.xml`, in the staged tree
cannot be adopted until the published package directory carries the same
bytes. So once the session has ended, and before the re-validation, `--repair`
lists every such path for each package with the `cp` (or `mkdir -p`) that
carries it into the published package directory, and asks `Copy N path(s)
into <dir> now? [y/N]`, once per package; `--yes` never answers it. On `y` it
copies them and never writes through a symbolic link; on anything else it
copies nothing and the re-validation refuses the tree, naming the same `cp`
lines. A file whose published copy another ebuild may use is listed without a
`cp` and never overwritten: the change was made for the new version, and the
older one would get it too. Rename the staged file, point the candidate at the
new name and repair again. In a batch every copy is asked for first, so the re-validations still
run with nothing more to answer. The copied files are ordinary changes in the
overlay checkout: they are committed with the ebuild when you commit the
`--apply`. The session is told this up front and is given each package's
published directory, the overlay checkout bentoo publishes from, never
`/var/db/repos`.

A repair that only REMOVES a file (a patch upstream merged) is adopted: the
overlay keeps its copy for the older ebuilds that name it, and the candidate was proven without it. The exception is a
removed file that a `${FILESDIR}` path of the candidate would still pick up: a
glob that matches it (`"${FILESDIR}"/*.patch`) or a directory above it handed
whole to `eapply` or `doins -r`. That removal is refused like a change. A glob
elsewhere does not count: `"${FILESDIR}"/descriptors/*.json` never picks up a
patch at the top of `files/`.

When a staged tree cannot be adopted, or its manifest step fails, every gate
is declined with the same cause. The re-validation prints that cause once and
the other gates point at the first one; the report keeps each gate's full
reason.

A re-validation that ends WAIT says so and names what would prove it: only the
host stood in the way, so install what the gates name, or prove the tree where
it is installed (a lab VM), before running `--repair` again.

#### Vendor tarballs

A Go ebuild in the overlay usually fetches two distfiles: upstream's source
archive and a `<name>-vendor.tar.xz` holding the `go mod vendor` tree, which
the overlay serves from its own host. Upstream never publishes the second one,
so a bump that carries `${P}` into its name points at a URL that does not
exist yet, and the staged Manifest fails on a 404. The vendor step builds that
tarball before the Manifest is written.

**When it runs.** For a staged bump whose ebuild inherits `go-module` and whose
`SRC_URI` holds exactly two distfiles: one source archive, and one
`<name>-vendor.tar.xz` fetched from a host listed in `autoupdate.vendor.hosts`
(default `distfiles.obentoo.org`; see
[Configuration Options](configuration.md#configuration-options)). The name
must start with a letter or a digit. `SRC_URI` is read from the md5-cache entry
`egencache` writes for the staged tree, so eclass and variable expansion has
already happened. An entry that cannot be read is logged as a WARN and the bump
continues the old way; any other ebuild is left alone.

A HEAD request to the vendor URL then decides what happens:

| Answer | What the step does |
|--------|--------------------|
| `404` | Generates the tarball into the run's private distdir, so `pkgdev manifest` digests a local file instead of fetching it. The task's stage reads `vendor` meanwhile. |
| `200`, and the name carries the new version | Nothing: the tarball is already served. |
| `200`, and the name is pinned to another version | Compares the served tarball's `vendor/modules.txt` with one regenerated from the new source. If they differ the package fails with `… does not match the vendor tree of PV X; point the ebuild's vendor distfile at ${P}-vendor.tar.xz` — that ebuild edit stays manual. If the served tarball cannot be downloaded, the comparison is skipped with a WARN. |
| `5xx`, a timeout or a transport error | The probe failed: a WARN names the package, version and URL, and nothing is generated. Whether the tarball is served is unknown, so the manifest failure that follows is returned as is and the LLM manifest fixer is not invoked. |
| anything else (e.g. `403`) | Not owned: the bump takes the old path, LLM manifest fixer included. |

**How the tarball is built.** The source archive is downloaded into the
distdir when it is not there yet (each distfile download has its own 30-minute
limit), unpacked, and `go mod vendor` runs in it with
`GOFLAGS=-modcacherw GOTOOLCHAIN=local`. A module whose `go.mod` is not at the
archive's top directory (`dev-lang/typescript` keeps it in `tsc/`) sets
`vendor_subdir = "tsc"` in its record: `go mod vendor` then runs in
`<top>/tsc` and the tarball holds `<top>/tsc/vendor`. The vendor tree is packed with the
recipe of the overlay's `scripts/go-vendor.sh`: entries sorted by name, owner
and group `0`, mtime `0`, `XZ_OPT=-9T0`. The same source and the same host
tools give the same bytes. It needs network access to the Go module proxy and
is stopped after 10 minutes. A failure here fails the package, and the LLM
manifest fixer is never run for a failure the vendor step owns: no ebuild edit
can produce a tarball.

**`--check`** runs the validation gates on the generated tarball and never
uploads it. It keeps the tarball at `<staged tree>/.bentoo-vendor/<file>` and
records its name and URL beside the tree. The package's validation row carries
the note `vendor tarball generated locally, not uploaded; …`, which the JSON
report also holds in the row's `notes`.

**`--apply`** publishes the tarball before the bump is promoted, because a
Manifest that digests a tarball nobody can download breaks every user's
fetch.

- **With `autoupdate.vendor.upload_command`**, the command runs as an argv list,
  without a shell, with `{path}` and `{file}` replaced once, and is stopped
  after 5 minutes. Credentials come from the command's own environment or
  profile, never from bentoo. INFO lines name only the program and the URL; the
  full argv and the command's output are logged at debug level only (argv
  values are masked in the output), and never reach the error. bentoo then
  downloads the URL with `Cache-Control: no-cache`, up to 3 times 2 seconds
  apart, and its SHA512 must equal the generated tarball's. Otherwise the
  package fails and nothing is published; a different digest means the
  uploaded object must be removed or replaced before the next run.
- **Without it**, nothing is published. The tarball is kept at
  `<staged tree>/.bentoo-vendor/<file>`, and the Apply Result reads:

  ```text
      Status:  Upload pending
      Action:  upload <path> to <uri>
  ```

  The pending entry is marked failed with that reason and the exit status
  counts it as a failure. The "Apply All Summary" counts it on a line of its
  own, `Upload pending: N (upload the tarball, then run --apply again)`, not
  under `Failed`. Upload the file, then run `--apply` again: the URL is
  served by then, so the tarball is fetched, not regenerated.

A retained staged tree whose record says it digested a tarball that was never
published is promoted only after `--apply` publishes the kept tarball, as
above: with `upload_command` it is uploaded and its served bytes are compared
with the staged Manifest's SHA512; without it, a URL that already serves those
bytes (a manual upload) is accepted, and otherwise the result is
`Upload pending` naming the kept file. No gate runs again. A tree whose record
does not name the URL (written by an older release), or whose tarball is no
longer kept, is not promoted: run `--check --llm <cat/pkg>` again.

**A CDN can keep answering 404 after the upload.** Cloudflare in front of
`distfiles.obentoo.org` was measured caching a GET 404 for a year
(`max-age=31536000`) and ignoring `no-cache`, so a tarball that was requested
before it existed stays unreachable. When the URL still answers 404 but the
origin, reached with a cache-busting query string, serves the right bytes, the
error says to purge that URL from the CDN cache and re-run `--apply`. A cache
rule that does not cache 404s avoids the purge.

To keep a run from creating that cached 404 itself, every request made before
the tarball is known to exist carries a fresh `?bentoo-verify=<n>` query string:
the `--check` probe that decides to generate the tarball, its question for any
other file of this overlay's own
([above](#how-many-manifest-runs-download-at-once-and-when-one-is-stopped)), and
the `--apply` check for a manual upload. The bare URL, the one users fetch, is
asked only after the origin has served the right bytes.

`--timeout` (see [Timeouts](behaviour.md#timeouts)) also bounds the HEAD probe
of an `--apply` run.

Out of scope: npm and cargo vendoring, packages that need another generator
first, and the ebuild edit for a stale pinned tarball.

#### Mirrored archives

GitLab keeps one snapshot archive per commit and can serve it with different
bytes from one day to the next. The Manifest then no longer matches, and every
user's fetch fails until the archive heals. A second address that holds the
digested bytes avoids that: Portage tries the next one when a file does not
verify.

A record with `mirror_distfile = true` keeps that copy up to date. The ebuild
must list the archive at both addresses, under one name, in every version:

```bash
SRC_URI="https://gitlab.freedesktop.org/mesa/mesa/-/archive/${GIT_COMMIT}/mesa-${GIT_COMMIT}.tar.gz -> ${MY_P}-${GIT_COMMIT:0:10}.tar.gz
	https://distfiles.obentoo.org/${MY_P}-${GIT_COMMIT:0:10}.tar.gz"
```

Put both the version and the commit in the name of a snapshot:

- **The commit**, because two snapshots of one day share a version. Under one name
  the second finds the first one's archive on the host and is refused.
- **The version**, because the `options` check looks for it in the file name. Without
  it the verdict is `HUMAN` and `--apply` does not publish the bump.

The hosts are those of `autoupdate.vendor.hosts` and the upload is
`autoupdate.vendor.upload_command`, as for a vendor tarball.

| The host… | What happens |
|-----------|--------------|
| already serves the file | It is downloaded from there and is what the Manifest digests. Two packages built from one archive (`mesa`, `mesa_clc`) therefore agree, and only the first uploads. |
| answers 404 | The archive comes from upstream. `--check` keeps it in the staged tree and says it is not mirrored yet; `--apply` uploads it, downloads it again, compares the SHA512 and only then publishes. Without an upload command the result is `Upload pending`. |
| serves other bytes when `--apply` comes to upload | Nothing is overwritten and nothing is published. Run `--check --llm --force <cat/pkg>` again, which validates the served file. |
| gives no answer when `--apply` comes to upload | Nothing is uploaded or published. |

When upstream serves a wrong archive (a zip under a `.tar.gz` name, another
commit) or none, and the copy is not on the host yet, the archive is built from
git instead: the commit is fetched from the project's repository and packed with
the directory name GitLab uses. The commit id proves the content, and the upload
makes these bytes the ones users get. It works for a `.tar.gz` of a full commit id
whose file is named `<project>-<commit>`; any other bump waits, as before.

If upstream does not serve the archive, it cannot be built from git and nobody
uploaded it, the manifest step fails without asking for the copy, which would leave a 404 in the CDN's
cache. An ebuild that does not list exactly one archive at both addresses is
bumped as if the field were absent, with a WARN.

When `--clean` removes the last ebuild that used a copy, its address is
printed. bentoo never deletes it.

#### A checkout behind its upstream

Every mode that reads the overlay first counts the commits the checked-out
branch lacks from its upstream (`HEAD..@{u}`, the count `bentoo overlay pull`
uses). A run from a stale checkout proposes bumps that are already published
and writes onto a base the next push has to reconcile, so:

- `--apply`, `--revive`, `--repair`, `--clean`, `--lint --fix` and
  `--mark-auto-disabled` **refuse before writing anything** (before the overlay
  lock is taken), with an error naming the count and `bentoo overlay pull`.
- `--check` warns on stderr and then runs **without writing**: the orphan
  auto-disable and re-enable of `packages.toml`, the LLM registry fixer, the
  repair sessions offered after the report and the registry reconciliation's
  pin writes are all skipped. The reconciliation still prints its
  divergences.
- `--check --llm` prints, under its validation results, that they were
  computed on a checkout N commit(s) behind: a READY row there can be a bump
  upstream already made, which `--apply` (after `bentoo overlay pull`) prunes
  as obsolete.
- `--lint` only warns. `--list` (which reads `pending.json` alone) and
  `--revive-list` (which compares disabled entries with ::gentoo) are not
  checked.

`--allow-behind` runs the mode anyway, with a one-line warning. Prefer `bentoo
overlay pull`.

`--check` and every mode that writes fetch `overlay.remote` first, bounded to
60 seconds, so the count is against the remote as it is now: on 2026-11-29 a
count against the last fetch let `--check` write pins and `--clean` sweep while
origin held two commits nobody had fetched. A failed fetch (offline) logs one
WARN, the warning says the fetch failed, and the count uses the local
remote-tracking ref, so a network outage never fails the run. `--fetch=false`
skips the fetch; `--lint` without `--fix` fetches only with `--fetch`.

A fetch is reused for `overlay.fetch_ttl` seconds (default 600 = 10 minutes):
while the checkout's last fetch or pull (the mtime of its `FETCH_HEAD`) is
younger than that, the count uses the remote-tracking ref it left, and a
warning or refusal says "fetched 3m12s ago" instead of "just fetched". Several
commands in a row therefore ask for an ssh key passphrase once, not each time.
An explicit `--fetch` always fetches; `overlay.fetch_ttl: 0` fetches every
time. A diverged checkout
(ahead and behind) counts as behind. An overlay that is not the top of a git
checkout, a detached `HEAD` and a branch with no upstream skip the check
(logged at DEBUG).

#### What autoupdate commits and pushes

Nothing. `bentoo overlay autoupdate` only changes the working tree of the
overlay checkout, in every mode that writes: `--apply` (with or without
`--clean` and `--cooldown`), a standalone `--clean`, `--revive`, `--repair`,
`--lint --fix`, `--mark-auto-disabled` and the version pins `--check` writes.
The same holds for `bentoo overlay prune` and `bentoo overlay cooldown`. No
configuration key and no outcome of a run (every bump passing, no bump
failing) changes that: the only commands that run `git commit` and `git push`
are `bentoo overlay commit` and `bentoo overlay push`.

So after a run that wrote something, the tree is uncommitted until you
publish it:

```bash
bentoo overlay diff                 # review
bentoo overlay add --autoupdate     # stage exactly what --apply wrote
bentoo overlay commit
bentoo overlay push
```

`add --autoupdate` covers what `--apply` and a standalone `--clean` recorded,
including the cooldown block (`profiles/package.mask`,
`.autoupdate/cooldown.unmask`) that `--cooldown` rewrites; stage anything else
a run changed (a repaired `packages.toml`) by path with
`bentoo overlay add <path>`. Every command says so when it ends: `Written to
the working tree only: nothing was committed or pushed`, with these steps.
Where this page says a bump is "published", it means written into the overlay
checkout, as opposed to the staged copy the gates read.

If something else commits or pushes the checkout (a script, a timer, another
session), it publishes whatever these commands left in the tree. That is why
deletions and `packages.toml` writes ask for a confirmation or `--yes`.

#### Example Autoupdate Workflow

```bash
# 1. Analyze a new package to generate its schema
bentoo overlay analyze www-client/myapp
# → Outputs suggested packages.toml entry

# 2. Add the schema to packages.toml
# ... edit packages.toml ...

# 3. Run autoupdate to check for new versions
bentoo overlay autoupdate www-client/myapp
# → Fetches upstream, applies version bump if found

# 4. Review and commit — stage only the files the apply wrote
bentoo overlay status
bentoo overlay add --autoupdate
bentoo overlay commit
# → "up(www-client/myapp-1.0 -> 1.1)"
```

`overlay add --autoupdate` stages the paths `--apply` recorded and nothing else
another session left in the checkout; see "Stage Changes" in
[overlay.md](overlay.md) for its refusals and exit codes.
