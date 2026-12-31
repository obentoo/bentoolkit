package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/fatih/color"
	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/buildenv"
	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/ebuilds"
	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/config"
	"github.com/obentoo/bentoolkit/internal/common/distfiles"
	"github.com/obentoo/bentoolkit/internal/common/ebuild"
	"github.com/obentoo/bentoolkit/internal/common/filelock"
	"github.com/obentoo/bentoolkit/internal/common/fileutil"
	"github.com/obentoo/bentoolkit/internal/common/github"
	"github.com/obentoo/bentoolkit/internal/common/i18n"
	"github.com/obentoo/bentoolkit/internal/common/logging"
	"github.com/obentoo/bentoolkit/internal/common/output"
	"github.com/obentoo/bentoolkit/internal/common/provider"
	"github.com/obentoo/bentoolkit/internal/common/report/render"
	"github.com/obentoo/bentoolkit/internal/common/tui"
	"github.com/obentoo/bentoolkit/internal/overlay"
	"github.com/spf13/cobra"
)

// autoupdateOptions holds the values `overlay autoupdate` binds its flags to.
// One is allocated per newAutoupdateCmd call, so two command trees never share
// one: pflag writes a flag's default through its pointer when the flag is bound,
// so a shared target would let building a second tree reset what the first
// parsed.
//
// --ui, --all and --export are not here: they are root persistent flags every
// report-producing command honours, and stay package variables. --depth is not
// here either: it is read off the command.
type autoupdateOptions struct {
	// check triggers version checking
	check bool
	// list triggers listing pending updates
	list bool
	// apply specifies package to apply update
	apply string
	// force ignores cache when checking
	force bool
	// compile runs compile test after apply
	compile bool
	// requireIsolation is --require-isolation. The setting stays out of the
	// registry because a registry key is expensive to move once written; its
	// home is autoupdate.validate.require_isolation in config.yaml, where
	// an unknown key is a warning on stderr rather than a silently disabled
	// record. That key defaults to false, so this flag stays the way the
	// stricter behaviour is asked for on a run.
	requireIsolation bool
	// buildBackend is --build-backend: where the build gates run for this run.
	buildBackend string
	buildBudget  time.Duration
	// manifestConcurrency is --manifest-concurrency: how many manifest runs
	// download at once for this run (autoupdate.manifest.concurrency).
	manifestConcurrency int
	// clean removes the old ebuild after a successful apply, keeping
	// only the newly created version
	clean bool
	// concurrency bounds parallel version checks and the --apply all
	// worker pool (range [1,100])
	concurrency int
	// timeout overrides the per-request HTTP timeout in seconds
	// (0 = use config autoupdate.http_timeout, default 30)
	timeout int
	// only restricts --check to a package type ("bin" or "source")
	only string
	// reviveList reports disabled entries absent from the overlay (orphans
	// and retirements, never held ones) whose upstream version is newer than
	// ::gentoo — a passive scan, no mutation
	reviveList bool
	// revive performs the full revive for a single "category/pkg" or
	// "all": seed from ::gentoo, re-enable, then bump to the upstream version
	revive string
	// repair names the "category/pkg" whose kept staged tree is handed to an
	// interactive claude session, then re-validated and promoted. It is a mode
	// of its own and refuses every other mode beside it.
	repair string
	// urgent names packages (cat/pkg or record key) whose --apply or --revive
	// promotion skips the cooldown: a security fix must not wait. Each skip is
	// logged and shown in the run summary.
	urgent []string
	// cooldown, with --apply or --revive, switches the overlay's cooldown on
	// (or retunes it) with this many days before anything is promoted. 0 =
	// not passed: the overlay's block, or its absence, decides alone.
	cooldown int
	// cooldownSet records that --cooldown was passed, so --cooldown=0 is
	// refused rather than read as "not passed".
	cooldownSet bool
	// revivable, with --check, also reports revivable orphans and retirements
	// (disabled entries absent from the overlay whose upstream is newer than
	// ::gentoo) in the same pass — read-only, no mutation
	revivable bool
	// noTUI opts out of the live TUI during --apply, streaming plain
	// rate-limited output instead. It is one of the gate's opt-outs (alongside
	// NO_COLOR and BENTOO_NO_TUI); see tuiEnabledForApply.
	noTUI bool
	// lint checks the overlay's packages.toml against the record model
	// (every record closed by "# END", documented by a trailing comments field,
	// with no floating comments) and validates each record's fields. Read-only.
	lint bool
	// fix, with --lint, repairs in place the violations the linter
	// reports mechanically: the retired `binary` key, a redundant
	// `enabled = true`, and the canonical field order.
	//
	// It is a MODIFIER of --lint, never a mode of its own — what it repairs is
	// defined by what the linter reports — and it writes only behind the same
	// three gates that guard the version pins (see confirmLintRepair).
	fix bool
	// markAutoDisabled is the ONE-SHOT disable-origin migration: it
	// stamps disabled_by = "auto" on every entry the checker disabled before that
	// field existed, so the fail-safe — an absent origin means a human decided
	// — does not freeze them permanently.
	//
	// It is a MODE, not a modifier, and it writes packages.toml behind the same
	// gates --lint --fix uses (see confirmAutoDisableMigration). It is meant to be
	// run once per registry; a second run is a no-op by construction.
	markAutoDisabled bool
	// except, with --mark-auto-disabled, names the entries the
	// migration must NOT stamp: the deliberate pins a maintainer disabled on
	// purpose. Stamping one re-arms the exact defect the migration removes, so an
	// entry naming no record in the registry aborts the run rather than being
	// ignored — a typo here protects nothing and says nothing.
	except []string
	// yes approves the post-check registry reconciliation without a
	// prompt. It is REQUIRED for any non-interactive run: with it
	// absent and no terminal to prompt on, --check reports the divergences and
	// writes nothing at all.
	//
	// The default is false and MUST stay false. packages.toml is a published
	// artifact — the overlay it lives in auto-commits and pushes — so a flag that
	// defaulted to true would turn every piped or scripted --check into a release.
	yes bool
	// distdir is --distdir: the directory `pkgdev manifest` is given
	// as --distdir, under the same name and with the same meaning `overlay
	// manifest` uses. Empty means "not named", which lets
	// autoupdate.distdir and then the host's own DISTDIR answer instead.
	distdir string
	// distfilesCache is --distfiles-cache: the read-only cache
	// consulted before a download, again under `overlay manifest`'s name. Its
	// default IS that command's default; the empty string disables the lookup,
	// which is why the config key is only consulted when the flag was not
	// passed at all (see resolveAutoupdateDistfileDirs).
	distfilesCache string
	// noFetchCache turns OFF the per-run sharing of upstream responses. It is
	// an opt-OUT: the default is false, which leaves the deduplication ON. Its reason to exist is bisection — a
	// suspicious version can be re-checked against an un-deduplicated run to tell
	// a real upstream change from a sharing bug.
	noFetchCache bool
	// llm is --llm: the operator's consent to spend an agent on this
	// run. ONE flag enables BOTH staged-bump capabilities — the bump reviewer and
	// the build fixer — because two names to turn one feature on is a
	// tax on the operator, not a choice they wanted.
	//
	// Configuration only ever SUBTRACTS from it: `autoupdate.validate.review` or
	// `fix_on_failure` set to false switches that one back off, while
	// neither key can enable anything on a run where this flag is absent. The
	// direction matters — the flag is where the cost is consented to.
	llm bool
	// allowBehind lets a writing mode run from a checkout behind its
	// upstream (see guardOverlayUpstream); fetchUpstream refreshes the
	// remote-tracking ref before that check, and fetchUpstreamSet records
	// that --fetch was given, so its absence means the mode's default.
	allowBehind      bool
	fetchUpstream    bool
	fetchUpstreamSet bool
}

// autoupdateRun is everything one invocation resolved before its mode runs.
// It is built in runAutoupdate and passed down as the receiver of every mode;
// it is never stored in a package variable and holds no context.Context
// (containedctx): the run context is a parameter of each mode that needs one.
type autoupdateRun struct {
	opts *autoupdateOptions
	// gentooNoticeShown keeps the "no local ::gentoo tree" notice to one line
	// per run, however many bumps could not be decided.
	gentooNoticeShown bool
	// deps is the tree's dependencies: every seam a mode reaches is read
	// through it, never through a package variable.
	deps        *deps
	dirs        autoupdateDistfileDirs
	validate    autoupdateValidatePolicy
	validateCfg config.ValidateConfig
	// vendor is what the Applier's vendor step needs from the config: the
	// autoupdate.vendor block and the per-request HTTP timeout its client uses.
	vendor autoupdateVendorWiring
	// uiConfig is the configuration the apply path resolves its renderer
	// against. nil is legal and reads as "nothing configured".
	uiConfig *config.Config
	// lg is the invocation's logger; read it through log().
	lg *slog.Logger
	// secrets is the run's one unreadable-secrets warning, shared by every
	// token lookup the run makes. nil (a run built directly by a unit test)
	// leaves each Checker warning on its own.
	secrets *secretsWarning
	// behindReadOnly is set when the overlay checkout is behind its upstream
	// and --allow-behind was not given on a mode that only warns (--check):
	// every write that mode would make to the overlay or its registry is
	// skipped.
	behindReadOnly bool
	// upstream is the guard's measurement when the checkout was behind its
	// upstream, the zero value otherwise. --check names it under its
	// validation results, which were computed on that stale tree.
	upstream overlay.UpstreamStatus
}

// checkerSecretsOption routes a Checker's GitHub token resolution error to the
// run's shared secrets warning; without one it keeps the Checker's own warning.
func (ar *autoupdateRun) checkerSecretsOption() autoupdate.CheckerOption {
	if ar.secrets == nil {
		return autoupdate.WithGitHubTokenErrorSink(nil)
	}
	return autoupdate.WithGitHubTokenErrorSink(ar.secrets.note)
}

// log returns the invocation's logger, or a discarding one when the run was
// built without it (unit tests that construct an autoupdateRun directly).
func (ar *autoupdateRun) log() *slog.Logger { return logging.OrDiscard(ar.lg) }

// autoupdateDistfileDirs is the answer to "which directories does the Manifest
// step work in", resolved ONCE in runAutoupdate and read by every mode that can
// reach that step (--apply, --apply all, --revive, --clean).
//
// It is resolved there, and not at each call site, because the two inputs are
// only both in scope there: the parsed config (appCtx.Config) and the *cobra
// command, which is the only thing that can tell an unpassed --distfiles-cache
// from one explicitly set to the empty string. It is carried on the run
// (autoupdateRun.dirs), which every such mode receives.
//
// The zero value is the safe one: no distdir named (the host's own DISTDIR
// answers) and no cache (no directory is read).
type autoupdateDistfileDirs struct {
	// Distdir is the --distdir flag, the highest rung of the precedence.
	Distdir string
	// ConfiguredDistdir is autoupdate.distdir, consulted only when Distdir is
	// empty. The precedence itself lives in distfiles.Resolve, which is handed
	// both rungs — this type does not re-implement it.
	ConfiguredDistdir string
	// Cache is the effective read-only distfiles cache, already reduced to one
	// value because there is no second-chance rung below it: "" means the
	// lookup is off.
	Cache string
}

// autoupdateVendorWiring is resolved once in runAutoupdate and carried into every
// Applier by applierVendorOptions. The zero value is usable: the default vendor
// host, no upload command, and the client's own default request timeout.
type autoupdateVendorWiring struct {
	// Config is the autoupdate.vendor block, passed through unread.
	Config config.VendorConfig
	// HTTPTimeout is the per-request timeout of the vendor step's client,
	// resolved exactly as the check's (--timeout, else autoupdate.http_timeout).
	HTTPTimeout time.Duration
}

// autoupdateValidatePolicy is the staged-bump validation policy this run applies:
// the depth table translated out of config, plus the two switches that decide
// what an unproved bump means.
//
// It is resolved ONCE, in runAutoupdate, where both the config and the
// *cobra.Command are in scope — exactly as autoupdateRun.dirs is, and for the same
// reason: three Applier construction sites need the same answer, and a mode that
// silently missed it would validate nothing while looking like working software.
type autoupdateValidatePolicy struct {
	// Policy is the per-class depth table and the per-package overrides.
	Policy validate.DepthPolicy
	// Depth is --depth, nil when the operator did not type it. A POINTER because
	// `none` is a depth an operator may legitimately ask for, and a zero value
	// indistinguishable from "unset" is the one confusion that switches
	// validation off in silence.
	Depth *validate.Depth
	// RequireIsolation and RequireProof are the config keys behind
	// --require-isolation and the refusal to promote an unproved bump.
	RequireIsolation bool
	RequireProof     bool
	// ProofMaxAge is autoupdate.proof.max_age_days: how long a proof taken by
	// `--check --llm` lets `--apply` publish the bump it proved.
	ProofMaxAge time.Duration
	// Backend is where the build gates run: --build-backend, else
	// autoupdate.build.backend, else the host.
	Backend validate.BuildBackend
	// Environment names a backend that is a separate machine ("container",
	// "vm"), started only by a mode that builds; Backend stays the host until
	// then.
	Environment string
	// Container is autoupdate.build.container.
	Container config.BuildContainerConfig
	// VM is autoupdate.build.vm.
	VM config.BuildVMConfig
	// Budget is --build-budget, else autoupdate.build.budget, with this
	// host's build history read once; a zero Limit is no budget.
	Budget validate.BuildBudget
	// Manifest is autoupdate.manifest with --manifest-concurrency applied:
	// how many manifest runs download at once and when one is stopped.
	Manifest autoupdate.ManifestLimits
	// BuildConcurrency is autoupdate.build.concurrency: how many packages run
	// their build gates at once; 0 keeps the Applier's default.
	BuildConcurrency int
	// QAConcurrency is autoupdate.qa.concurrency: how many pkgcheck scans run
	// at once; 0 keeps the Applier's default.
	QAConcurrency int
}

// newAutoupdateCmd builds `overlay autoupdate`. d is the tree's dependencies;
// every run of this command reads its seams through autoupdateRun.deps.
func newAutoupdateCmd(d *deps) *cobra.Command {
	// One options value per tree, never shared: see autoupdateOptions.
	o := &autoupdateOptions{}
	cmd := &cobra.Command{
		Use:         "autoupdate [package]",
		Annotations: map[string]string{cancellableAnnotation: "true"},
		Short:       i18n.N("Check and apply ebuild version updates"),
		Long: i18n.N(`Automatically check upstream sources for new versions and apply updates.

Distfiles (--apply, --revive and --clean, which all regenerate a Manifest):

  --distdir            Directory pkgdev downloads into and digests from. It
                       defaults to the DISTDIR this machine's own package
                       manager reports (portageq distdir, itself normally
                       /var/cache/distfiles) — NOT to a temporary directory, so
                       a distfile fetched here is a distfile the next run and
                       the package manager both reuse. Set it in the config file
                       as autoupdate.distdir; this flag wins over that key.
  --distfiles-cache    Read-only cache consulted before downloading: a file
                       already there is symlinked into the working distdir
                       instead of fetched again. Nothing is ever written back
                       to it. Defaults to /var/cache/distfiles, and passing ""
                       disables the lookup. Set it in the config file as
                       autoupdate.distfiles_cache; this flag wins over that key.

  The two default to the same directory, which makes the lookup a no-op — there
  is nothing to link when the cache IS the working distdir. They differ once you
  point --distdir somewhere else, and that is when the cache starts paying off.

  Both names, and both meanings, are the ones ` + "`bentoo overlay manifest`" + ` already
  uses.

Examples:
  bentoo overlay autoupdate --check              Check all packages for updates
  bentoo overlay autoupdate --check net-misc/foo Check specific package
  bentoo overlay autoupdate --check --force      Check ignoring cache
  bentoo overlay autoupdate --check --no-fetch-cache  Check with one request per read, not one per URL
  bentoo overlay autoupdate --check --yes        Check, then write the registry pins without prompting
  bentoo overlay autoupdate --check --only source Check only source packages
  bentoo overlay autoupdate --check --only bin    Check only binary packages
  bentoo overlay autoupdate --list               List pending updates
  bentoo overlay autoupdate --apply net-misc/foo Apply update for package
  bentoo overlay autoupdate --apply all          Apply all pending updates
  bentoo overlay autoupdate --apply net-misc/foo --compile  Apply and compile test
  bentoo overlay autoupdate --apply net-misc/foo --clean    Apply and remove the old ebuild
  bentoo overlay autoupdate --revive-list         List orphaned and retired packages with a newer upstream
  bentoo overlay autoupdate --check --revivable   Check active packages AND report revivable removals
  bentoo overlay autoupdate --revive net-misc/foo Revive an orphan: seed from ::gentoo and bump
  bentoo overlay autoupdate --revive all          Revive every revivable orphan
  bentoo overlay autoupdate --repair net-misc/foo Repair a failed bump in its staged tree with claude
  bentoo overlay autoupdate --lint                Check packages.toml against the record model
  bentoo overlay autoupdate --lint --fix          Repair what the linter can, after showing the diff
  bentoo overlay autoupdate --lint --fix --yes    Repair unattended (nothing is committed or pushed)
  bentoo overlay autoupdate --mark-auto-disabled --except dev-libs/icu-compat,media-libs/libjxl-compat
                                                  ONE-SHOT: unfreeze the entries the checker disabled before
                                                  disabled_by existed, sparing the two deliberate pins. Run it
                                                  once per registry; without --yes it prints the plan and stops
  bentoo overlay autoupdate --apply all --distdir /srv/distfiles   Download into a specific directory
  bentoo overlay autoupdate --apply all --distfiles-cache ""       Never reuse a cached distfile`),
		// A method value bound to this tree's own options, not a closure:
		// contextcheck follows a closure's call into runAutoupdate and would ask
		// every newRootCmd caller for a context it has no use for.
		RunE: func(cmd *cobra.Command, args []string) error {
			return runAutoupdate(cmd, args, o, d)
		},
	}
	cmd.Flags().BoolVar(&o.check, "check", false, i18n.N("Check for updates"))
	cmd.Flags().BoolVar(&o.list, "list", false, i18n.N("List pending updates"))
	cmd.Flags().StringVar(&o.apply, "apply", "", i18n.N("Apply update for specified package, or \"all\" for every pending update"))
	cmd.Flags().BoolVar(&o.force, "force", false, i18n.N("Ignore cache when checking"))
	cmd.Flags().BoolVar(&o.compile, "compile", false, i18n.N("Removed: builds run only in --check --llm, unprivileged, up to --depth=install; kept so that typing it says what to run instead"))
	_ = cmd.Flags().MarkHidden("compile")
	// --depth is read OFF THE COMMAND rather than bound to a package variable
	// (newValidateCmd's convention): the value is a rung of a ladder that has to
	// be parsed and rejected by name, and a package variable would carry one
	// invocation's depth into the next inside a single test binary.
	//
	// It is what gives the depth override a surface at all. Without it the resolver would
	// be answering a question nobody could ask, and `--compile` would be the only
	// way to reach a build gate.
	cmd.Flags().String("depth", "", i18n.N("With --apply: validate every bump to this rung of the ladder instead of the one its class and the config select — none, options, patches, configure, compile or install, each including every rung before it. This REPLACES classification, the package tier and configuration, in either direction, and it is the only input allowed to ask for less. Anything above \"options\" starts a build and therefore applies one package at a time"))
	cmd.Flags().DurationVar(&o.buildBudget, "build-budget", 0, i18n.N("Cap how deep a bump is built: a package whose average build on this host (qlop) is above this duration, or which has no build history, is taken no further than configure. Overrides autoupdate.build.budget for this run; give the same budget to --apply, or set the key, so the apply asks for the depth the check proved"))
	cmd.Flags().StringVar(&o.buildBackend, "build-backend", "", i18n.N("Where the build gates of --check --llm, --revive and --repair run: host (the default), vm or container. Overrides autoupdate.build.backend for this run; a backend that is not available stops the run before any work, it never falls back to host"))
	cmd.Flags().BoolVar(&o.requireIsolation, "require-isolation", false, i18n.N("SKIP the compile gate rather than run it without a verified network namespace. Without this an unisolated compile still runs, and its pass is labelled \"unverified isolation\" — creating the namespace needs privilege an ordinary user does not have, and Portage reports network-sandbox in FEATURES either way"))
	cmd.Flags().BoolVarP(&o.clean, "clean", "c", false, i18n.N("With --apply: sweep that package's directory after a successful apply. WITHOUT --apply: sweep the whole overlay — every package directory holding an ebuild no registry entry claims — optionally narrowed by a positional <category> or <category/package>. The full plan is printed BEFORE the confirmation, and the ebuilds, with the files/ entries only they used, are DELETED from the overlay's working tree, where the next commit and push publish the deletion, which is why an unattended sweep requires --yes. A directory whose entry has no version pin, or that no entry claims, is reported and left alone"))
	cmd.Flags().IntVar(&o.concurrency, "concurrency", autoupdate.DefaultConcurrency, i18n.N("max parallel checks/applies (1-100). A standalone --clean sweep does NOT take this default: it runs one directory at a time unless the flag is passed explicitly, because whether concurrent pkgdev manifest runs contend on DISTDIR or on pkgdev's own locking was never measured"))
	cmd.Flags().IntVar(&o.manifestConcurrency, "manifest-concurrency", 0, i18n.N("how many pkgdev manifest runs may download distfiles at once, whatever --concurrency is (0 = use config autoupdate.manifest.concurrency, default 4). A run waiting for a slot spends none of its time budget"))
	cmd.Flags().IntVar(&o.timeout, "timeout", 0, i18n.N("per-request HTTP timeout in seconds for --check, --revive and the vendor-tarball probe of --apply (0 = use config autoupdate.http_timeout, default 30)"))
	cmd.Flags().StringVar(&o.only, "only", "", i18n.N("Restrict --check to packages of this type: \"bin\" or \"source\""))
	cmd.Flags().BoolVar(&o.reviveList, "revive-list", false, i18n.N("List disabled packages absent from the overlay — orphans and retirements, never held ones — whose upstream is newer than ::gentoo"))
	cmd.Flags().StringSliceVar(&o.urgent, "urgent", nil, i18n.N("With --apply or --revive: promote these packages (cat/pkg or record key, comma-separated or repeated) without a cooldown entry, for a security fix that must not wait. Each skip is logged and listed in the Cooldown summary"))
	cmd.Flags().IntVar(&o.cooldown, "cooldown", 0, i18n.N("With --apply or --revive: switch the overlay's cooldown ON before anything is promoted, so every promoted version is masked for this many days (bare --cooldown = 7, range 1-3650) while the previous version stays installable. It writes the managed bentoo-cooldown block into the overlay's profiles/package.mask — PUBLISHED, so the mask reaches every host that syncs the overlay — and it is persistent: later runs mask without the flag. On an overlay already under cooldown it rewrites days= only"))
	cmd.Flags().Lookup("cooldown").NoOptDefVal = strconv.Itoa(cooldown.DefaultDays)
	cmd.Flags().StringVar(&o.revive, "revive", "", i18n.N("Revive a removed package by seeding from ::gentoo and bumping it, or \"all\" for every revivable orphan (a retirement is revived only by name)"))
	cmd.Flags().StringVar(&o.repair, "repair", "", i18n.N("Repair a failed bump interactively: show the repair bundle a failed apply left beside its kept staged tree, start a claude session there on confirmation, asking before every command, then re-validate the staged tree and promote it as --apply would. Several packages, comma-separated, share one session and are re-validated one after the other. Needs a terminal on stdin and stdout and the claude executable on PATH"))
	cmd.Flags().BoolVar(&o.revivable, "revivable", false, i18n.N("With --check, also report revivable orphans and retirements (disabled+absent, upstream newer than ::gentoo) in the same pass"))
	// --no-tui is DEPRECATED IN ITS HELP TEXT ONLY. Its behaviour is
	// untouched: it still disables the live TUI, it still answers to NO_COLOR
	// and BENTOO_NO_TUI, and it still outranks --ui and BENTOO_UI, because it is
	// applied as ModePlain at the flag layer rather than as a competing
	// mechanism.
	//
	// pflag's MarkDeprecated is deliberately NOT used. It hides the flag from
	// --help and prints a notice on every use, and both are behaviour changes —
	// the requirement asks for a word in the help text and explicitly not for a
	// change in what the flag does. A hidden flag is also the opposite of what a
	// deprecation is for: the operator who still passes it is exactly the reader
	// who needs to be told what replaced it.
	cmd.Flags().BoolVar(&o.noTUI, "no-tui", false, i18n.N("DEPRECATED, use --ui=plain instead. It is still honoured and its behaviour has not changed: it disables the live TUI and streams plain output, it is exactly --ui=plain, and it OUTRANKS both --ui and BENTOO_UI — so --no-tui --ui=fullscreen renders plain, because an opt-out a flag could override would not be an opt-out. The two environment variables it has always answered to, NO_COLOR and BENTOO_NO_TUI, are unchanged and mean the same thing as passing it"))
	cmd.Flags().BoolVar(&o.lint, "lint", false, i18n.N("Check packages.toml against the record model: layout (# END marker, comments field last, no floating comments), field set (unknown or retired keys, redundant enabled = true, canonical field order) and semantics (invalid or ambiguous entries, undeclared release lines, commit tracking with no base source)"))
	// No back-quoted words in this usage string: pflag reads the first one as the
	// flag's value placeholder and strips the quotes, which would render a bool
	// flag as "--fix binary".
	cmd.Flags().BoolVar(&o.fix, "fix", false, i18n.N("With --lint: repair in place the violations that have a mechanical fix (the retired binary key, a redundant enabled = true, the canonical field order). The unified diff is printed BEFORE the confirmation, and packages.toml is tracked in the overlay's git, so the write reaches origin with the next commit and push — which is why an unattended repair requires --yes. Findings no repair can guess (an entry tracking commits with no base source) are reported and left to a human"))
	// The presentation flags. All three change what this run SHOWS and none of
	// them changes what it does: the same packages are scanned, validated and
	// acted upon, and the exit status is the same, whichever way they are set.
	// Their variables live beside the plumbing that
	// consumes them, in overlay_autoupdate_ui.go.
	//
	// No back-quoted words in any of the three usage strings — see the --fix
	// note above: pflag reads the first one as the flag's value placeholder, so
	// a quoted ".md" here would render this as "--export .md".

	// No back-quoted words in either usage string below — see the --fix note
	// above: pflag reads the first one as the flag's value placeholder.
	cmd.Flags().BoolVar(&o.markAutoDisabled, "mark-auto-disabled", false, i18n.N("ONE-SHOT MIGRATION: stamp disabled_by = \"auto\" on every entry the checker disabled before that key existed, so the reconciliation is free to re-enable them when their ebuild returns. Without it those entries state no origin, which now reads as a deliberate decision and freezes them for good. An entry that is held, already stamped, still enabled, or named in --except is left alone, and a second run changes nothing. The full plan is printed BEFORE the confirmation, and packages.toml is tracked in the overlay's git, so the write reaches origin with the next commit and push — which is why an unattended migration requires --yes"))
	cmd.Flags().StringSliceVar(&o.except, "except", nil, i18n.N("With --mark-auto-disabled: the entries the migration must NOT stamp, comma-separated or repeated. These are the pins a maintainer disabled ON PURPOSE — for this overlay, dev-libs/icu-compat and media-libs/libjxl-compat — and stamping one hands it back to the reconciliation that re-enabled and bumped it before. An entry naming no record in packages.toml ABORTS the run: a typo protects nothing and would otherwise pass in silence"))
	cmd.Flags().BoolVarP(&o.yes, "yes", "y", false, i18n.N("Approve without prompting whatever this run would otherwise stop and ask about: the post-check registry reconciliation, a --lint --fix repair, a --mark-auto-disabled migration, and a standalone --clean sweep. REQUIRED for any non-interactive write — without it, a piped or scripted run prints what it would do and changes nothing. Note the reach: with --clean this DELETES ebuilds, and with --fix or --mark-auto-disabled it rewrites packages.toml; nothing is committed or pushed, but the next commit and push publish it"))

	// The two distfile directories. The names are byte-identical to `overlay
	// manifest`'s and so is what they mean; the DEFAULT of --distdir is not,
	// and cannot be, because the two commands genuinely differ there. An unset
	// --distdir on `overlay manifest` means a temporary directory discarded
	// after the run (that command needs no sudo, and its help says so). Here it
	// means the DISTDIR the host names, because a temporary one is the defect
	// this whole path was rewritten to remove: on the machine it was measured
	// on, /tmp is a tmpfs, so every distfile a bump fetched went into RAM.
	// Copying that command's help string verbatim would make this flag describe
	// behaviour this command does not have (one vocabulary, not one
	// sentence).
	// No back-quoted words in either usage string — see the --fix note above:
	// pflag reads the first one as the flag's value placeholder and strips the
	// quotes, so "portageq distdir" in back-quotes would render this as
	// "--distdir portageq distdir".
	cmd.Flags().StringVar(&o.distdir, "distdir", "", i18n.N("Distfiles directory used by pkgdev (default: the host's own DISTDIR, as reported by portageq distdir; overrides the autoupdate.distdir config key)"))
	cmd.Flags().StringVar(&o.distfilesCache, "distfiles-cache", distfiles.DefaultCache, i18n.N("Read-only distfiles cache consulted before download (\"\" disables; overrides the autoupdate.distfiles_cache config key)"))
	cmd.Flags().BoolVar(&o.noFetchCache, "no-fetch-cache", false, i18n.N("Fetch each URL per record instead of sharing one response across records that declare it"))
	cmd.Flags().BoolVar(&o.allowBehind, "allow-behind", false, i18n.N("Write even though the overlay checkout is behind its upstream. Without it --apply, --revive, --repair, --clean, --lint --fix and --mark-auto-disabled refuse before writing anything, and --check reports without writing to the overlay or packages.toml. Run 'bentoo overlay pull' instead whenever you can"))
	cmd.Flags().BoolVar(&o.fetchUpstream, "fetch", false, i18n.N("Fetch the overlay's remote (overlay.remote, bounded to 60 seconds) before checking whether the checkout is behind its upstream. On by default for --check and every mode that writes, unless the last fetch is younger than overlay.fetch_ttl (10 minutes by default); an explicit --fetch always fetches, --fetch=false skips it and reads the remote-tracking ref as the last fetch left it. A failed fetch warns and the run continues on that ref"))
	cmd.Flags().BoolVar(&o.llm, "llm", false, i18n.N("With --check: prove each pending bump in a staged tree — without it --check only reads versions. With --check or --revive: let the configured claude-code agent take part in validation. --apply only publishes what a check proved and refuses this flag. It enables BOTH agent capabilities — the bump reviewer, which reads what changed between the two versions and may ask for MORE validation than the depth policy chose, and the build fixer, which repairs the STAGED ebuild after a failed build and re-runs the same gate to decide. Set autoupdate.validate.review or fix_on_failure to false to switch one of them back off; neither key enables anything without this flag. Requires the claude CLI on PATH and provider = \"claude-code\" — otherwise the run warns once and the gates run without the agent"))
	return cmd
}

// resolveAutoupdateDistfileDirs decides which directories the Manifest step
// works in: the --distdir flag and autoupdate.distdir, handed on as the two
// rungs distfiles.Resolve consumes, plus the one effective read-only cache.
//
// An unset --distdir is the empty string and so is an explicit --distdir "";
// both mean "I am not naming one", so the config key can simply answer when the
// flag is empty. The cache is the opposite: "" is a MEANING there — it disables
// the lookup, which is how `overlay manifest` documents it — so "the flag is
// empty" cannot be read as "the flag is absent". pflag's Changed is the only
// thing that distinguishes them, and a flag that was passed always wins.
//
// Only the config values are validated. A relative path typed at a shell is
// unambiguous: it resolves against the
// directory the operator is standing in. The same string in a config file
// resolves against whatever directory the process happened to start in, which
// for a long-running sweep is arbitrary — so a relative autoupdate.distdir is
// rejected with a warning naming the key, rather than silently creating a
// download directory somewhere unpredictable. "~" is fine; it is expanded
// downstream.
func (o *autoupdateOptions) resolveAutoupdateDistfileDirs(log *slog.Logger, cfg *config.Config, cacheFlagWasSet bool) autoupdateDistfileDirs {
	dirs := autoupdateDistfileDirs{Distdir: o.distdir}

	var configuredCache string
	if cfg != nil {
		dirs.ConfiguredDistdir = sanitizeConfiguredDir(log, "autoupdate.distdir", cfg.Autoupdate.GetDistdir())
		configuredCache = sanitizeConfiguredDir(log, "autoupdate.distfiles_cache", cfg.Autoupdate.GetDistfilesCache())
	}

	switch {
	case cacheFlagWasSet:
		dirs.Cache = o.distfilesCache
	case configuredCache != "":
		dirs.Cache = configuredCache
	default:
		dirs.Cache = o.distfilesCache // the flag's own default
	}
	return dirs
}

// sanitizeConfiguredDir validates a directory path that arrived from the config
// file — external input reaching a filesystem operation. It returns the path, or
// "" (treated everywhere as "not configured") after warning which key was
// ignored and why. Silence would be the wrong outcome twice over: the operator
// would believe the key took effect, and the run would use a different directory
// from the one the file names.
func sanitizeConfiguredDir(log *slog.Logger, key, path string) string {
	if path == "" {
		return ""
	}
	if strings.HasPrefix(path, "~") || filepath.IsAbs(path) {
		return path
	}
	log.Warn("ignoring a configured directory: a directory in the config file must be an absolute path (or start with ~), because a relative one resolves against whatever directory this process was started in", "key", key, "path", path)
	return ""
}

// tuiEnabledForApply is the apply-path gate: the live region is on iff the mode
// this run resolved to draws one (autoupdateUsesTUI).
//
// It no longer calls tui.Enabled. The decision moved to report.ResolveMode so
// that one ui.mode governs this command AND `overlay manifest` instead of each
// deciding for itself. Nothing changes for an operator who configured nothing:
// with no ui.mode and no flags the resolution is `auto`, which yields inline on
// a terminal and plain off one — precisely the two answers tui.Enabled gave.
// All three opt-outs are still honoured, the --no-tui flag among them;
// resolveUIMode folds it together with NO_COLOR and BENTOO_NO_TUI.
func (ar *autoupdateRun) tuiEnabledForApply() bool {
	return ar.autoupdateUsesTUI() && liveRegionStdinOK(ar.log(), ar.deps)
}

// buildApplyReporter selects the apply backend per the gate (tuiEnabledForApply)
// and returns the extra ApplierOptions that wire its tui.Reporter into the
// Applier, and a finish func to run once the applies complete.
//
// Plain branch (non-TTY / opt-out): a rate-limited plainReporter streams the tail
// to stderr with NO ANSI; finish closes the batch.
//
// TUI branch: a Bubble Tea Program starts with ctx and cancel. Ctrl-C invokes
// cancel, killing the in-flight child (the orphan rollback follows); a
// cancelled ctx releases the live region as a normal end does. The extra
// options also route the in-UI y/n confirm and release the terminal for the
// compile step's sudo/doas prompt while teeing the child's output to a capture
// buffer the failure path still logs. finish stops the program, waits for it
// to exit, prints the history and releases the run's held logger.
//
// finish is idempotent (sync.Once): the caller defers it, so every early return
// closes the batch and restores the terminal, and also calls it before the
// summary, which must print after the TUI is gone. Its only file is the log
// file, never the overlay, so its order against the lock's release is free.
func (ar *autoupdateRun) buildApplyReporter(ctx context.Context, cancel context.CancelFunc, total int) ([]autoupdate.ApplierOption, func()) {
	return ar.buildLiveReporter(ctx, cancel, total, "")
}

// buildLiveReporter is buildApplyReporter with the live region's header set
// to title, for the runs that build without applying: the check and a repair's
// re-validation.
func (ar *autoupdateRun) buildLiveReporter(ctx context.Context, cancel context.CancelFunc, total int, title string) ([]autoupdate.ApplierOption, func()) {
	if !ar.tuiEnabledForApply() {
		r := tui.NewPlainReporter(os.Stderr, time.Second)
		r.BatchStart(total)
		return []autoupdate.ApplierOption{autoupdate.WithApplierReporter(r), autoupdate.WithApplierQuietGateOutput()}, sync.OnceFunc(func() { r.BatchDone("") })
	}

	releaseLog := ar.holdLogUnderRegion()
	prog, r := tui.NewTitled(ctx, cancel, os.Stdout, os.Stdin, title)
	prog.Start()
	r.BatchStart(total)
	extra := []autoupdate.ApplierOption{
		autoupdate.WithApplierReporter(r),
		// A failure that left a repair bundle names --repair on its row.
		autoupdate.WithApplierOutcomeHint(applyRepairHint),
		// A child that left its stdin nil gets the real terminal, while its
		// stdout+stderr are teed to a capture buffer the failure path still
		// saves (the applier's Output: %s contract). A child with its own stdin
		// never gets the terminal.
		autoupdate.WithApplierRunAttached(func(cmd *exec.Cmd) ([]byte, error) {
			var buf bytes.Buffer
			// Only a Stdin the caller left nil gets the terminal. A child that
			// set its own (a build gate's `ebuild`, in its own process group, where
			// reading the terminal stops it on SIGTTIN) is run captured while the
			// live region keeps drawing; its output written to the terminal
			// would tear the frame. The applier already routes such children to
			// the task tail, so this branch is the backstop, not the route.
			if cmd.Stdin != nil {
				cmd.Stdout = &buf
				cmd.Stderr = &buf
				err := cmd.Run()
				return buf.Bytes(), err
			}
			cmd.Stdout = io.MultiWriter(os.Stdout, &buf)
			cmd.Stderr = io.MultiWriter(os.Stderr, &buf)
			cmd.Stdin = os.Stdin
			err := tui.RunAttached(prog, cmd)
			return buf.Bytes(), err
		}),
	}
	finish := sync.OnceFunc(func() {
		r.BatchDone("")
		prog.Stop()
		// Wait for the program goroutine to exit so the terminal is restored
		// before the summary prints. An interrupt releases the region like a
		// normal end; only a program that did not exit within Wait's grace is
		// killed, which surfaces as tea.ErrProgramKilled — expected, not a
		// failure, so it is intentionally not escalated. Wait gives up on a
		// program that survives the kill, so a stuck terminal cannot hold the
		// exit; the manual TTY gate covers a program that never started cleanly.
		if err := prog.Wait(); err != nil && !errors.Is(err, tea.ErrProgramKilled) {
			ar.log().Debug("apply: live TUI program exited with error", "err", err)
		}
		// The live region folded the history to the terminal height and left
		// no history row on screen at exit, so the whole of it is printed here,
		// once, before the summary.
		if err := prog.PrintHistory(os.Stdout); err != nil {
			ar.log().Debug("apply: could not print the run history", "err", err)
		}
		// The terminal is the run's again: the records kept while the region
		// was up print below its history, before the summary.
		releaseLog()
	})
	return extra, finish
}

// holdLogUnderRegion replaces the run's logger with one that keeps the
// terminal copy of every record back (logging.Hold) while the log file still
// gets it at once, and returns the func that puts the original logger back and
// prints the kept records. A record written to the terminal under the live
// frame moves the cursor behind the renderer's back, and its next redraw leaves
// rows of the old frame on screen. The applier must be built after the hold so
// that it takes the held logger, which writes straight through once it is
// released.
func (ar *autoupdateRun) holdLogUnderRegion() (release func()) {
	orig := ar.lg
	held, releaseHeld := logging.Hold(ar.log())
	ar.lg = held
	return func() {
		ar.lg = orig
		releaseHeld()
	}
}

// applyRepairHint is the live ✗ row's pointer at --repair: the command that
// resumes a failed apply from the repair bundle it left, or "" when it left
// none (a success, or a failure that kept no staged tree).
func applyRepairHint(result *autoupdate.ApplyResult) string {
	if result == nil || result.Success || result.RepairBundle == "" {
		return ""
	}
	return fmt.Sprintf(i18n.T("(repair: bentoo overlay autoupdate --repair %s)"), result.Package)
}

// runAutoupdate is the RunE of `overlay autoupdate`: o holds the flags of the
// tree that allocated it, and d that tree's dependencies.
func runAutoupdate(cmd *cobra.Command, args []string, o *autoupdateOptions, d *deps) error {
	ar := &autoupdateRun{opts: o, deps: d, lg: logging.FromContext(commandContext(cmd))}
	// One unreadable-secrets warning per run, whatever the number of Checkers
	// and provider resolutions that read the file.
	ar.secrets = newSecretsWarning(ar.log())
	const (
		minConcurrency = 1
		maxConcurrency = 100
	)

	// --repair before every other flag check: it is the one mode that needs a
	// person at a terminal, so a conflict or a missing terminal is reported
	// first and before the config or the overlay lock is touched.
	if err := ar.refuseRepairMisuse(); err != nil {
		return err
	}

	// Validate --concurrency BEFORE any package work so a bad value fails fast
	// with a clear message and a non-zero exit. The accepted range
	// mirrors autoupdate.WithConcurrency's [1, 100] bound.
	if ar.opts.concurrency < minConcurrency || ar.opts.concurrency > maxConcurrency {
		return failWith(1, fmt.Errorf("--concurrency must be in range [%d, %d], got %d", minConcurrency, maxConcurrency, ar.opts.concurrency))
	}

	// Validate --timeout up front: a negative value is a typo, and 0 is the
	// sentinel for "use the configured/default value".
	if ar.opts.timeout < 0 {
		return failWith(1, fmt.Errorf("--timeout must be >= 0 seconds, got %d", ar.opts.timeout))
	}

	// Validate --only up front so a typo fails fast rather than silently
	// checking everything. Only "bin"/"source" (or unset) are accepted.
	switch ar.opts.only {
	case "", "bin", "source":
		// valid
	default:
		return failWith(1, fmt.Errorf("--only must be \"bin\" or \"source\", got %q", ar.opts.only))
	}

	// --fix repairs what --lint reports, so without --lint there is nothing for
	// it to repair. Validated here, beside the other flag checks and before any
	// config or network work, so `--check --fix` fails in a millisecond with a
	// message naming the command that works — rather than after a full check run,
	// or (worse) silently, leaving the operator believing the registry was
	// repaired when it was never even read.
	if ar.opts.fix && !ar.opts.lint {
		return failWith(1, fmt.Errorf("--fix repairs what --lint reports, so it is valid only together with it — run: bentoo overlay autoupdate --lint --fix"))
	}

	// The same reasoning one flag over: --except names what the migration must
	// spare, so without the migration it spares nothing and states nothing. The
	// failure mode it prevents is the expensive one — an operator who typed the
	// exclusion list but forgot the mode would read "nothing to do" and believe
	// their pins had been protected by a run that never looked at them.
	if len(ar.opts.except) > 0 && !ar.opts.markAutoDisabled {
		return failWith(1, fmt.Errorf("--except names the entries --mark-auto-disabled must not stamp, so it is valid only together with it — run: bentoo overlay autoupdate --mark-auto-disabled --except <atom>[,<atom>...]"))
	}

	// --lint and --mark-auto-disabled are both MODES, and the dispatch below is a
	// switch: given both, the first case wins and the other silently does
	// nothing. That is tolerable for a read-only mode and not for this one — the
	// migration runs ONCE, and an operator told "record model OK" would have no
	// way to notice that the ~90 entries they came to unfreeze are still frozen.
	// Refusing costs one re-run; the silent version costs a scan cycle nobody
	// knows was skipped.
	if ar.opts.markAutoDisabled && ar.opts.lint {
		return failWith(1, fmt.Errorf("--mark-auto-disabled and --lint are separate modes and only one runs per invocation — run them one after the other"))
	}

	// A build runs only in `--check --llm` now, unprivileged, and `--apply`
	// publishes what that check proved. The two flags that asked an apply to
	// build or to call an agent are refused before any work, with the command
	// that does it now.
	if err := ar.opts.removedApplyFlags(); err != nil {
		return failWith(1, err)
	}

	appCtx, err := loadAppContextNoValidation(cmd)
	if err != nil {
		return failWith(1, fmt.Errorf("loading config: %w", err))
	}

	overlayPath := appCtx.OverlayPath

	// Determine config directory for autoupdate
	configDir, err := autoupdateConfigDir()
	if err != nil {
		return failWith(1, err)
	}

	// The process-wide context (func commandContext): overlay autoupdate is
	// annotated cancellable, so the first SIGINT, SIGTERM or SIGHUP cancels
	// the run. The Checker threads it through every outbound HTTP/LLM call, so
	// the run aborts within ~2 s of a signal, and every child the modes
	// spawn in their own process group (git, pkgdev, the `claude` CLI, the
	// unprivileged ebuild) receives it, since no terminal signal reaches them.
	// It carries the run's secrets warning to resolveGentooProvider, which
	// deps reaches through a signature that has no room for it.
	runCtx := withSecretsWarning(commandContext(cmd), ar.secrets)

	// Compute the autoupdate cache TTL from config. GetCacheTTL
	// returns the user-configured value when positive, otherwise the
	// 3600-second default — so the duration here is always positive and safe
	// to pass to WithCacheTTL inside runCheck.
	cacheTTL := time.Duration(appCtx.Config.Autoupdate.GetCacheTTL()) * time.Second

	// Resolve the two distfile directories once, here, where both the config and
	// the *cobra.Command are in scope. Every mode that regenerates a
	// Manifest reads the result; a mode that does not (--check, --list, --lint)
	// simply never looks at it.
	ar.dirs = o.resolveAutoupdateDistfileDirs(ar.log(), appCtx.Config, cmd.Flags().Changed("distfiles-cache"))

	// --cooldown writes the published package.mask, so a misuse is refused
	// before the lock and before any package work.
	o.cooldownSet = cmd.Flags().Changed("cooldown")
	o.fetchUpstreamSet = cmd.Flags().Changed("fetch")
	if err := o.validateCooldownFlag(); err != nil {
		return err
	}

	// The staged-bump validation policy, resolved here for the same reason and in
	// the same place as the distfile directories above. A --depth that
	// does not name a rung is fatal BEFORE any package work: it is a typo the
	// operator must fix, and silently validating at the class depth instead would
	// be the run they did not ask for.
	ar.validate, err = o.resolveAutoupdateValidatePolicy(appCtx.Config, cmd)
	if err != nil {
		return failWith(1, err)
	}
	// The same block, unresolved, for the two --llm capabilities: their keys are
	// tri-state and only mean something next to the flag.
	ar.validateCfg = appCtx.Config.Autoupdate.Validate

	// The vendor step's inputs, resolved here so all four Applier construction
	// sites read one answer: a site that missed it would silently skip the
	// vendor tarball and fall back to a manifest that cannot fetch it.
	ar.vendor = autoupdateVendorWiring{
		Config:      appCtx.Config.Autoupdate.Vendor,
		HTTPTimeout: ar.resolveHTTPTimeout(appCtx.Config),
	}

	// The renderer, resolved here for the same reason and in the same place as
	// the two above: --ui, --no-tui and the ui.mode key are only all in scope
	// once the config is parsed. The ANSWER is not kept — resolveAutoupdateUIMode
	// is a pure function, so whoever needs the mode asks where it is used — but
	// the config it resolves against is parked here for the apply path's gate,
	// two call frames below runApply.
	//
	// This call no longer ends the run: the root already rejects an unusable
	// --ui, so every error left here is an AMBIENT one (BENTOO_UI or ui.mode),
	// which renders in plain and keeps the run's status. Exiting here once cost
	// the command its whole report, and replaced a real diagnostic with one
	// about a display key. It stays because resolving is what routes the
	// downgrade sentence to stderr BEFORE any package work; warnUIDowngrade keeps
	// it to one line however often the mode is resolved after this.
	ar.uiConfig = appCtx.Config

	if _, err := resolveAutoupdateUIMode(ar.log(), appCtx.Config, o.noTUI, ar.deps.uiIsTerminal); err != nil {
		// Debug, not Error, and that is deliberate rather than indifference. The
		// refusal is stated once per run, at Warn, by whoever produces a report
		// — presentCheckReport, through reportModeOrPlain — naming the source,
		// the value and the mode used instead. One typo must not be
		// answered in two voices. The line is
		// kept so a --verbose run can still see where the resolution first
		// failed, which is several frames earlier than where it is announced.
		ar.log().Debug("the ambient UI mode did not resolve before the package work", "err", err)
	}

	// A checkout behind its upstream is refused before the lock and before any
	// write: a bump proposed or a pin written from it lands on a stale base.
	if err := ar.guardOverlayUpstream(runCtx, appCtx.Config, overlayPath); err != nil {
		return failWith(1, err)
	}

	// One run per overlay: every mode that writes the overlay or
	// the registry holds <overlay>/.autoupdate.bentoo-lock until it returns, so
	// a cron run and a manual run never edit packages.toml and the ebuilds at
	// once. It is taken here, after the config resolved and before the mode
	// runs, so the registry-fix loop inside --check runs under it too.
	if ar.autoupdateNeedsOverlayLock() {
		lock, err := acquireOverlayLock(overlayPath)
		if err != nil {
			if errors.Is(err, filelock.ErrLocked) {
				return failWith(1, fmt.Errorf("another bentoo run holds the overlay: %w", err))
			}
			return failWith(1, fmt.Errorf("cannot take the overlay lock: %w", err))
		}
		// Released by the defer on every return, including after a signal
		// cancelled the mode's context: every mode returns its
		// outcome and func main ends the process only after this function has
		// returned. The registration with exitProcess stays as a second net;
		// Release is idempotent, so the two never conflict.
		unregister := registerExitCleanup(lock.Release)
		defer func() {
			unregister()
			lock.Release()
		}()
		sweepStaleTemps(ar.log(), overlayPath, configDir)
	}

	// One build session per machine: the build environment (this host's
	// Portage today, a VM or a container tomorrow) is shared by every overlay,
	// so a mode that may build takes this lock as well and refuses at once,
	// naming the session that holds it, instead of queueing behind it.
	release, err := ar.takeBuildSession(configDir)
	if err != nil {
		return failWith(1, err)
	}
	defer release()
	closeEnvironment, err := ar.openBuildEnvironment(runCtx, configDir)
	if err != nil {
		return failWith(1, err)
	}
	defer closeEnvironment()

	// Handle different modes. Each returns its outcome (func exitWith), which
	// is the command's: the deferred lock release runs before func main maps it
	// to the exit status.
	if len(ar.opts.urgent) > 0 && ar.opts.apply == "" && ar.opts.revive == "" {
		return fmt.Errorf("--urgent only applies to --apply or --revive: it names promotions that skip the cooldown")
	}
	if err := ar.enableCooldownFlag(overlayPath); err != nil {
		return err
	}
	switch {
	case ar.opts.repair != "":
		// First: refuseRepairMisuse already rejected every other mode beside it.
		return ar.runRepair(runCtx, overlayPath, configDir, appCtx.Config.Autoupdate)
	case ar.opts.lint:
		return ar.runLint(overlayPath)
	case ar.opts.markAutoDisabled:
		// Directly below --lint because it reads and writes the same file for the
		// same kind of reason: both are registry maintenance rather than a
		// version scan. The two can never both be true here — the guard above
		// rejects that combination before any file is opened — so the relative
		// order of these two cases is documentation, not behaviour.
		return ar.runMarkAutoDisabled(overlayPath)
	case ar.opts.check:
		return ar.runCheck(runCtx, overlayPath, configDir, args, cacheTTL, appCtx.Config, appCtx.Config.Autoupdate.LLM)
	case ar.opts.list:
		return ar.runList(configDir)
	case ar.opts.apply == "all":
		return ar.runApplyAll(runCtx, overlayPath, configDir, appCtx.Config.Autoupdate.LLM)
	case ar.opts.apply != "":
		return ar.runApply(runCtx, overlayPath, configDir, ar.opts.apply, appCtx.Config.Autoupdate.LLM)
	case ar.opts.reviveList:
		return ar.runReviveList(runCtx, overlayPath, configDir, cacheTTL, appCtx.Config, appCtx.Config.Autoupdate.LLM)
	case ar.opts.revive != "":
		return ar.runRevive(runCtx, overlayPath, configDir, ar.opts.revive, cacheTTL, appCtx.Config, appCtx.Config.Autoupdate.LLM)
	case ar.opts.clean:
		// MUST stay below both --apply cases: above them it would
		// convert every existing `--apply … --clean` invocation into an
		// overlay-wide sweep. With --apply present those cases match first and
		// --clean keeps meaning "sweep the directory this apply touched".
		// The concurrency decision is resolved HERE, where cmd is in scope:
		// reading the command from inside runSweep would mean handing it a
		// *cobra.Command only to ask it one question.
		return ar.runSweep(runCtx, overlayPath, args, ar.sweepConcurrency(cmd.Flags().Changed("concurrency")))
	default:
		return showAutoupdateHelp(cmd)
	}
}

// showAutoupdateHelp answers a run that named no action: it prints the help,
// and refuses the run when some flag WAS given — --ui, --force, --only — since
// every one of them only shapes an action. Printing the help and exiting 0 then
// read as a run that worked and showed nothing. A bare `overlay autoupdate` is
// a request for the help and exits 0.
func showAutoupdateHelp(cmd *cobra.Command) error {
	cmd.Help() //nolint:errcheck // help output failure is not actionable
	if cmd.Flags().NFlag() == 0 {
		return nil
	}
	return errors.New("no action was given, so nothing ran: pass one of --check, --list, --apply, --revive, --revive-list, --clean, --repair, --lint or --mark-auto-disabled")
}

// disableMissingEbuild auto-disables the entry of a package whose ebuild is
// gone from the overlay, unless the checkout is behind its upstream: there the
// ebuild may exist upstream, and the write would land on a stale base.
func (ar *autoupdateRun) disableMissingEbuild(checker *autoupdate.Checker, pkg string) {
	if ar.behindReadOnly {
		ar.log().Info("package has no ebuild in the overlay; packages.toml not written: the checkout is behind its upstream", "package", pkg)
		return
	}
	if rec, ok := checker.Config().Packages[pkg]; ok && rec.IsHeld() {
		ar.log().Info("package has no ebuild in the overlay; packages.toml not written: the record carries hold = true", "package", pkg)
		return
	}
	if err := checker.DisableOrphans([]string{pkg}); err != nil {
		ar.log().Warn("failed to disable orphaned package", "package", pkg, "err", err)
	}
	ar.log().Info("package has no ebuild in the overlay — disabled in packages.toml", "package", pkg)
}

// resolveHTTPTimeout resolves the per-request HTTP timeout for --check and the
// revive flows: the --timeout flag when positive, otherwise
// autoupdate.http_timeout from config (which itself falls back to a 30s default).
// The result is always a positive duration, safe to pass to WithHTTPRequestTimeout.
func (ar *autoupdateRun) resolveHTTPTimeout(cfg *config.Config) time.Duration {
	secs := ar.opts.timeout
	if secs <= 0 {
		secs = cfg.Autoupdate.GetHTTPTimeout()
	}
	return time.Duration(secs) * time.Second
}

// runCheck handles the --check flag. cacheTTL must be a positive duration —
// the caller resolves it from AutoupdateConfig.GetCacheTTL, which guarantees a
// positive value. A non-positive cacheTTL is treated as "use the
// Checker default" and the WithCacheTTL option is skipped, since WithCacheTTL
// rejects non-positive values at construction time.
func (ar *autoupdateRun) runCheck(ctx context.Context, overlayPath, configDir string, args []string, cacheTTL time.Duration, cfg *config.Config, llmCfg config.LLMConfig) error {
	// The batch progress counter rewrites one line with `\r` and no newline, so a
	// log record written to the terminal meanwhile lands glued to the counter.
	// Hold the terminal copy for as long as the counter is on screen; the log
	// file still gets every record at once. Taken BEFORE the options so the
	// Checker is built with the held logger.
	releaseLog := func() {}
	if !quiet && len(args) == 0 {
		releaseLog = ar.holdLogUnderRegion()
	}
	defer releaseLog()

	opts := []autoupdate.CheckerOption{
		autoupdate.WithConfigDir(configDir),
		autoupdate.WithConcurrency(ar.opts.concurrency),
		// Per-request HTTP timeout (flag > config > 30s default). The Checker
		// derives the larger per-operation budget so the retry attempts fit.
		autoupdate.WithHTTPRequestTimeout(ar.resolveHTTPTimeout(cfg)),
		// Restrict the batch to a package type when --only is set; empty is a
		// no-op (checks every package). Ignored on the single-package path.
		autoupdate.WithTypeFilter(ar.opts.only),
		// NewChecker authenticates api.github.com itself: it resolves the token
		// from GITHUB_TOKEN/GH_TOKEN via the secrets chain (github.ResolveToken)
		// and reports a failure to the run's secrets warning (checkerSecretsOption).
		// Tune per-host HTTP rate limits: GitHub ~10/s and GitLab ~3/s (the two
		// hosts that dominate packages.toml), every other host at the conservative
		// 6s default. Without this the uniform 1-req/6s-per-host limiter serialises
		// the ~220 GitHub/GitLab packages, making a large --concurrency pointless.
		autoupdate.WithRateLimiter(fetch.NewRateLimiter(fetch.WithTunedHostPolicies())),
		// Share one response across every record that declares the same URL — on
		// by default. --no-fetch-cache turns it off, restoring one request per
		// read, so a suspicious result can be compared against an
		// un-deduplicated run.
		autoupdate.WithFetchCache(!ar.opts.noFetchCache),
		autoupdate.WithLogger(ar.log()),
		ar.checkerSecretsOption(),
	}
	if cacheTTL > 0 {
		opts = append(opts, autoupdate.WithCacheTTL(cacheTTL))
	}

	// Wire an LLM provider into the check path. newConfiguredLLMProvider
	// returns (nil, nil) when no provider is configured, (provider, nil) on
	// success, and (typed-nil, err) on a construction failure. The error must be
	// the PRIMARY guard: a failed constructor boxes a nil concrete pointer into a
	// NON-nil interface, so we wire WithLLMClient only on err==nil AND p!=nil —
	// never a typed-nil (which would make fetchUpstreamVersion dereference a nil
	// receiver). On failure we Warn and continue; --check still runs, skipping LLM
	// extraction. WithLLMProviderConfigured records that a provider WAS requested
	// (provider != "") so the Checker suppresses its "unused llm_prompt" Warn
	// and we avoid a double-warn with the failure line just below.
	if p, err := newConfiguredLLMProvider(ar.log(), llmCfg); err != nil {
		ar.log().Warn("LLM provider unavailable; --check will skip LLM version extraction", "provider", llmCfg.Provider, "err", err)
	} else if p != nil {
		opts = append(opts, autoupdate.WithLLMClient(p))
	}
	opts = append(opts, autoupdate.WithLLMProviderConfigured(llmCfg.Provider != ""))
	opts = append(opts, autoupdate.WithGentooPath(gentooRepoPath()))
	if ar.behindReadOnly {
		opts = append(opts, autoupdate.WithoutRegistryWrites())
	}

	// Progress feedback for the batch scan: a live region when this run draws
	// one, else a one-line counter, else nothing under --quiet. Ctrl+C in the
	// region cancels scanCtx alone; scanAll tells that apart from a signal.
	scanCtx, cancelScan := context.WithCancel(ctx)
	defer cancelScan()
	scan := ar.newLiveScan(scanCtx, cancelScan, quiet || len(args) > 0)
	opts = append(opts, scanProgressOption(scan, quiet))

	// Capture the fully-assembled option set so the story-014 registry-fix
	// re-check can build a FRESH Checker that reloads packages.toml after an agent
	// edit (AD4: CheckPackage reads the config cached at NewChecker time, so there
	// is no in-place reload — a new Checker is required).
	newChecker := func() (*autoupdate.Checker, error) {
		return autoupdate.NewChecker(overlayPath, opts...)
	}

	checker, err := newChecker()
	if err != nil {
		return failWith(1, fmt.Errorf("failed to initialize checker: %w", err))
	}

	if len(args) > 0 {
		// Check specific package
		pkg := args[0]
		result, err := checker.CheckPackage(ctx, pkg, ar.opts.force)
		if err != nil {
			// A removed ebuild is not a hard error: auto-disable the orphaned
			// entry and report it as info so repeated runs stay quiet.
			if errors.Is(err, ebuilds.ErrNoEbuildFound) {
				ar.disableMissingEbuild(checker, pkg)
				return nil
			}
			return failWith(1, fmt.Errorf("failed to check package %s: %w", pkg, err))
		}
		if result.Skipped != "" {
			ar.log().Info("package skipped in packages.toml", "package", pkg, "skipped", result.Skipped)
			return nil
		}
		// The one package this run scanned, rendered as the batch path renders
		// its scan. With --llm it is validated exactly as a batch would
		// validate it: the advice every "unproven" result prints names this
		// command. Only the batch path reconciles the registry, so the return
		// below must stay ahead of it.
		checked := []autoupdate.CheckResult{*result}
		checker.MarkHeldFixes(ctx, ar.advisoryFinder(), checked)
		validated, planPrinted := ar.runPendingValidation(ctx, overlayPath, configDir, checked, llmCfg)
		single := checkReport(ar.log(), checked, validated)
		ar.presentCheckReport(single, planPrinted)
		ar.reportMirrors(overlayPath, checked, pkg)
		ar.reportMasterMasks(overlayPath, pkg)
		ar.offerRepairs(ctx, overlayPath, configDir, cfg.Autoupdate, validated)
		return nil
	}

	// Check all packages. CheckAll never returns a fatal error: every
	// per-package failure is captured in the BatchResult.
	result, err := ar.scanAll(ctx, scanCtx, checker, scan, quiet, releaseLog)
	if err != nil {
		return err
	}

	// Emit one stderr line per per-package failure. FormatFailures is called
	// only after CheckAll has fully completed, so the output is deterministic.
	//
	// It stays HERE, where it has always been, even though the scan it
	// qualifies is now drawn at the end of the run: these lines
	// therefore reach stderr BEFORE the report reaches stdout, where they used
	// to follow it. That is the lesser change. Moving them down beside the
	// report would put per-package failures AFTER the interactive registry-fix
	// prompt below — the prompt whose whole subject is those same failures —
	// and an operator would be asked to repair packages it had not yet been
	// told about.
	if result.HasFailures() {
		result.FormatFailures(os.Stderr)
	}

	// Offer an interactive LLM registry repair for the packages that failed
	// upstream-version extraction. Gated to a usable claude-code fixer
	// AND an interactive stdin. newConfiguredRegistryFixer returns a TRUE nil
	// interface for a non-claude provider; a construction error Warns and is
	// treated as absent — never box a nil pointer. When the gate is false
	// (non-claude provider, no claude CLI, or non-TTY stdin) the output and exit
	// code below are exactly as they are without the fixer.
	fixer, ferr := ar.deps.checkRegistryFixer(ar.log(), llmCfg)
	if ferr != nil {
		ar.log().Warn("LLM registry fixer unavailable; --check will not offer registry repair", "err", ferr)
		fixer = nil
	}
	if fixer != nil && ar.deps.checkInteractive() && !ar.behindReadOnly {
		result = withRepaired(result, promptRegistryFixes(ctx, overlayPath, fixer, result.Failures, os.Stdin, newChecker))
	}

	// A held update is never queued, so this report is the only place that can
	// say it closes a published vulnerability.
	checker.MarkHeldFixes(ctx, ar.advisoryFinder(), result.Items)

	// --revivable: in the same pass, also scan the disabled+absent entries
	// (orphans and retirements) and report those an autoupdate could revive
	// (upstream newer than ::gentoo), reusing the checker --check already built. Read-only and
	// best-effort — it never changes the check's exit code.
	if ar.opts.revivable {
		ar.reportRevivableOrphans(ctx, checker, cfg)
	}

	// Put every pending update through the gates at its resolved
	// depth, and publish none of it. It runs BEFORE the reconciliation below for
	// the same reason that one runs last: the reconciliation is the only prompt in
	// this command that can write to the overlay, and it must be the last thing on
	// screen rather than scrolled off by a validation report.
	validated, planPrinted := ar.runPendingValidation(ctx, overlayPath, configDir, result.Items, llmCfg)

	// The run's one report, built where both of its halves
	// are finally in hand — the scan above, and whatever the validation just
	// contributed — and drawn exactly once.
	//
	// It is drawn HERE rather than where the scan finished because a report
	// rendered there could not carry a result the gates had not produced yet:
	// everything that can contribute to this report has contributed by this
	// line. planPrinted travels into render.Options.SkipPlan so the plan the
	// operator read before the confirmation prompt is not drawn to them a
	// second time.
	//
	// "The run reached the end of its plan" needs no parameter of its own: it
	// is the envelope's fact, established by buildReport above and carried
	// inside the very value being joined here — so the screen and the export
	// state it once, from one place.
	joined := checkReport(ar.log(), scannedWithFailures(result), validated)
	ar.presentCheckReport(joined, planPrinted)
	ar.reportMirrors(overlayPath, result.Items, "")
	ar.reportMasterMasks(overlayPath, "")

	// The bumps left to the maintainer, offered a repair session each, after
	// the report they appear in and before the reconciliation below, whose
	// prompt can publish and must stay the last on screen.
	ar.offerRepairs(ctx, overlayPath, configDir, cfg.Autoupdate, validated)

	// Compare the registry against the overlay and, behind
	// ONE confirmation, write the pins back. It runs here, at the very end of the
	// batch path, for three reasons:
	//
	//   - it reads packages.toml from disk, and the LLM registry fixer above may
	//     have just rewritten it; running earlier would reconcile a file that no
	//     longer exists in that form;
	//   - the one prompt in this command that can PUBLISH must be the last thing
	//     on screen, not scrolled off by the revivable-orphan report;
	//   - it is best-effort, exactly like that report: it never changes the exit
	//     code, so a non-TTY run that writes nothing still exits 0.
	//
	// Only this batch path reconciles. The single-package path above returns
	// before reaching here on purpose — see reconcileRegistryAfterCheck.
	ar.reconcileRegistryAfterCheck(overlayPath)

	// Return the contract-defined code: 0 all-ok, 1 partial, 2 total fail.
	return exitWith(result.ExitCode())
}

// autoupdateNeedsOverlayLock reports whether the selected mode writes the
// overlay or its registry and so must hold the overlay lock. It mirrors the
// dispatch in runAutoupdate: --list, --lint without --fix and the help default
// only read and take no lock; every other mode takes it.
func (ar *autoupdateRun) autoupdateNeedsOverlayLock() bool {
	switch {
	case ar.opts.repair != "":
		// The only lock of the repair mode: it is held across the session and
		// the re-validation, and the mode never takes it a second time.
		return true
	case ar.opts.lint:
		return ar.opts.fix
	case ar.opts.markAutoDisabled, ar.opts.check:
		return true
	case ar.opts.list:
		return false
	case ar.opts.apply != "", ar.opts.reviveList, ar.opts.revive != "", ar.opts.clean:
		return true
	default:
		return false
	}
}

// acquireOverlayLock takes the overlay's exclusive lock, waiting up to
// filelock.Wait for a live holder and reaping one left by a dead run. A
// timeout wraps filelock.ErrLocked and names the lock path and holder's PID.
func acquireOverlayLock(overlayPath string) (*filelock.Lock, error) {
	return filelock.Acquire(filepath.Join(overlayPath, ".autoupdate.bentoo-lock"), "bentoo overlay autoupdate")
}

// sweepStaleTemps removes the temporary files killed runs left under the
// overlay (skipping .git) and directly in the autoupdate config dir, one Warn
// line per removed path. It runs with the overlay lock held, and
// only files whose writer's PID is dead are removed, so no live writer loses
// its file. A sweep failure is logged and the run proceeds: debris is a
// nuisance, not a reason to refuse the run.
func sweepStaleTemps(log *slog.Logger, overlayPath, configDir string) {
	for _, target := range []struct {
		root      string
		recursive bool
	}{{overlayPath, true}, {configDir, false}} {
		removed, err := fileutil.RemoveStaleTemps(target.root, target.recursive)
		for _, path := range removed {
			log.Warn("removed a temporary file left by a killed run", "path", path)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Warn("sweeping temporary files left by killed runs: failed", "root", target.root, "err", err)
		}
	}
}

// stdinIsTerminal reports whether standard input is an interactive terminal (a
// character device) rather than a pipe, regular file, or /dev/null. The
// registry-fix prompt is shown only when this is true, so a piped or
// CI run of --check keeps its existing non-interactive output and exit code.
// output.IsTerminal probes stdout; this probes stdin specifically.
func stdinIsTerminal() bool {
	fi, err := os.Stdin.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// stdinIsPollable reports whether the current stdin is a character device, a
// pipe or a socket — the kinds epoll accepts. A regular file, a directory or a
// stdin that cannot be stat'ed is not.
func stdinIsPollable() bool {
	fi, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return fi.Mode()&(os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0
}

// liveRegionStdinOK is the stdin half of the live-region gate: a stdin the
// terminal UI cannot poll sends the run to plain output instead.
func liveRegionStdinOK(log *slog.Logger, d *deps) bool {
	if d.stdinPollable == nil || d.stdinPollable() {
		return true
	}
	// Warn rather than Debug: the mode asked for a live region and this run
	// draws none, which a Debug record would leave the operator to guess at.
	// It shares the downgrade sentence's once-per-run guard, as the apply and
	// the check both ask this question.
	warnUIDowngrade(logging.OrDiscard(log), "stdin cannot be polled (a regular file?), so this run renders in plain")
	return false
}

// ---------------------------------------------------------------------------
// Post-check registry reconciliation
// ---------------------------------------------------------------------------

// reconcileRegistryAfterCheck is the post-check reconciliation: it compares the
// whole registry against the overlay, prints the three classes of disagreement,
// and — behind exactly one confirmation covering all of them — writes the
// repairable ones back in a single batch.
//
// A confirmation, because packages.toml is a published artifact: the overlay
// auto-commits and pushes, so a wrong pin is a released mistake. --yes writes
// unattended, an interactive terminal is asked, anything else prints the
// divergences and writes nothing.
//
// Only the batch path calls this: Reconcile walks the ENTIRE registry, so
// calling it from `--check <one-package>` would answer a question about one
// package with a prompt to write a few hundred pins, at the whole registry's
// directory-read cost.
//
// Every failure here is best-effort and non-fatal: an unreadable registry, a
// declined prompt and a failed write all leave the check's exit code alone. The
// check itself already succeeded; reconciliation is bookkeeping on top of it.
func (ar *autoupdateRun) reconcileRegistryAfterCheck(overlayPath string) {
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		// Nothing to reconcile against. The check has already reported whatever
		// this meant for the packages themselves, so this is a debug note, not a
		// second error line about the same file.
		ar.log().Debug("reconcile: skipped, no usable packages.toml", "err", err)
		return
	}

	divs := autoupdate.Reconcile(ar.log(), overlayPath, cfg.Packages)
	if len(divs) == 0 {
		// The report is conditional on divergences existing: with none, print nothing
		// at all and let the check's own output stand.
		return
	}

	pins := autoupdate.StalePinBatch(divs)
	displayDivergences(divs, len(pins))

	if len(pins) == 0 {
		// Every divergence is report-only (an unclaimed ebuild, an entry whose
		// directory is empty). There is no batch, so there is nothing to confirm:
		// asking "write 0 pins?" would train the operator to say yes.
		output.Info.Println("  " + i18n.T("Nothing to write: no entry's pin disagrees with the overlay."))
		return
	}

	if ar.behindReadOnly {
		// The pins were read from a stale tree; written, they would be
		// committed on top of it. The divergences above stay the report.
		output.Warning.Println("  " + i18n.T("Not written: the overlay checkout is behind its upstream. Run 'bentoo overlay pull', then --check again."))
		return
	}

	if !ar.confirmRegistryWrite(divs, len(pins)) {
		// Return WITHOUT calling the writer. Not "call it with an empty
		// map", not "call it and roll back" — the file is never opened, so it is
		// byte-identical by construction rather than by care.
		return
	}

	// One call, the whole batch. SetPackageVersions does one read and one
	// atomic rename, so a partially-written registry is never reachable.
	if err := ar.deps.registryWriter(overlayPath, pins); err != nil {
		// Reported, never swallowed — but not fatal: the check itself succeeded
		// and its exit code says so. The next run proposes the same batch again.
		ar.log().Error("reconcile: failed to write version pins to packages.toml", "pins", len(pins), "err", err)
		output.Error.Fprintf(os.Stderr, "  "+i18n.T("The registry was NOT updated: %v")+"\n", err)
		return
	}
	output.Success.Printf("  "+i18n.TCount("Wrote %d version pin(s) to packages.toml.", len(pins))+"\n", len(pins))
	output.Info.Println("  " + noteNotPublished())
}

// displayDivergences prints the three classes grouped, then the batch summary
// the confirmation is about. writable is the number of entries that would be
// written — the stale-pin count, never len(divs), because the other two classes
// are reported and left alone.
//
// The full list is printed, not a sample: the operator is approving one diff,
// and a truncated list hides exactly the line that is wrong.
func displayDivergences(divs []autoupdate.Divergence, writable int) {
	fmt.Println()
	output.Header.Println(i18n.T("Registry Reconciliation"))
	fmt.Println()
	output.Info.Printf("  "+i18n.TCount("The registry and the overlay disagree on %d point(s).", len(divs))+"\n\n", len(divs))

	// Counted up front, in their own loop, so the summary below cannot depend on
	// which groups happened to be printed or in what order.
	var firstTime, corrected int
	for _, d := range divs {
		if d.Kind != autoupdate.StalePin {
			continue
		}
		if d.Pin == "" {
			firstTime++
		} else {
			corrected++
		}
	}

	// Grouped by class, each group keeping Reconcile's order (sorted by key,
	// then by class, then in Gentoo version order) so two runs over an unchanged
	// overlay print the identical list.
	// Returns how many lines the group printed, so a caller can append a
	// follow-up line only to a group that actually appeared.
	//
	// The key column is measured per group, as the widest key IN THAT GROUP: a
	// typed width is wrong in both directions at once (too wide for short
	// registry keys, a few cells from overflowing on the longest atom), and the
	// right width depends on the keys THIS run produced. So the closure collects
	// the divergences rather than finished lines, measures, and hands each `line`
	// its key already padded. Per group rather than across all three, because
	// each group is a table under its own heading.
	printGroup := func(match func(d autoupdate.Divergence) bool, heading string, line func(d autoupdate.Divergence, key string) string) int {
		var members []autoupdate.Divergence
		var keys []string
		for _, d := range divs {
			if match(d) {
				members = append(members, d)
				keys = append(keys, d.Key)
			}
		}
		if len(members) == 0 {
			return 0
		}
		// Display cells, never bytes: the width and the padding are the
		// same measurement, so a key and the column holding it cannot disagree
		// about how wide it is. The space that separates the key from what
		// follows stays in each format string below, where it is a gap between
		// two columns and not part of either.
		width := render.ColumnWidth(keys)

		fmt.Printf("  "+i18n.T("%s (%d):")+"\n", heading, len(members))
		for _, d := range members {
			fmt.Printf("    %s\n", line(d, padColumn(d.Key, width)))
		}
		fmt.Println()
		return len(members)
	}

	_ = printGroup(divergenceOf(autoupdate.StalePin, false), i18n.T("Pins to write"), func(d autoupdate.Divergence, key string) string {
		if d.Pin == "" {
			return fmt.Sprintf(i18n.T("%s (no pin) → %s"), key, d.Disk)
		}
		return fmt.Sprintf("%s %s → %s", key, d.Pin, d.Disk)
	})
	unclaimed := printGroup(divergenceOf(autoupdate.UnclaimedEbuild, false), i18n.T("Ebuilds no entry claims — NOT written"), func(d autoupdate.Divergence, key string) string {
		return fmt.Sprintf("%s %s", key, d.Disk)
	})
	if unclaimed > 0 {
		// Naming the command that acts on the finding closes the loop: an
		// unclaimed ebuild is removed by a standalone sweep, which also reaches
		// a package already at its upstream version.
		output.Info.Println("  " + i18n.T("Remove them with: bentoo overlay autoupdate --clean"))
		fmt.Println()
	}
	// Held directories apart, worded as --clean words them: on 2026-12-12 the
	// unclaimed list above carried 41 held packages (libreoffice, rust,
	// bentoo-kernel) whose records exist, and the next --clean called them
	// Held and swept none of them.
	_ = printGroup(divergenceOf(autoupdate.UnclaimedEbuild, true), i18n.T("Held: older ebuilds kept on purpose (hold = true), never swept by --clean — NOT written"), func(d autoupdate.Divergence, key string) string {
		return fmt.Sprintf("%s %s", key, d.Disk)
	})
	_ = printGroup(divergenceOf(autoupdate.NoEbuild, false), i18n.T("Entries whose directory holds no ebuild — NOT written"), func(d autoupdate.Divergence, key string) string {
		if d.Pin == "" {
			return fmt.Sprintf(i18n.T("%s (no pin)"), key)
		}
		return fmt.Sprintf(i18n.T("%s pins %s"), key, d.Pin)
	})

	if writable == 0 {
		return
	}

	// A1: state the number of entries about to be written, and split it the way
	// the operator needs to read it. On the first run these are ~316 entries
	// gaining a pin they never had; on later runs the same number means
	// something very different, so the two are counted apart.
	switch {
	case corrected == 0:
		output.Warning.Printf("  "+i18n.TCount("About to write %d version pin(s) into packages.toml — all %d pinned for the FIRST time.", writable)+"\n", writable, firstTime)
	case firstTime == 0:
		output.Warning.Printf("  "+i18n.TCount("About to write %d version pin(s) into packages.toml — %d stale pin(s) corrected.", writable)+"\n", writable, corrected)
	default:
		output.Warning.Printf("  "+i18n.TCount("About to write %d version pin(s) into packages.toml — %d pinned for the FIRST time, %d stale pin(s) corrected.", writable)+"\n", writable, firstTime, corrected)
	}
	output.Warning.Println("  " + noteRegistryNotPublished())
}

// confirmRegistryWrite is the write gate. It reports whether the
// batch of `writable` pins may be written, and prints why whenever the answer is
// no — a run that silently declines to write is indistinguishable from one that
// wrote and failed to say so.
func (ar *autoupdateRun) confirmRegistryWrite(divs []autoupdate.Divergence, writable int) bool {
	if ar.opts.yes {
		// An explicit, in-so-many-words approval. Stdin is never read on
		// this path, so it works from a pipe, a cron job or a CI step.
		output.Warning.Printf("  "+i18n.TCount("--yes given: writing %d version pin(s) without a prompt.", writable)+"\n", writable)
		return true
	}
	if !ar.deps.registryPromptIsInteractive() {
		// The divergences above ARE the report; this run writes nothing.
		output.Warning.Println("  " + i18n.T("Not an interactive terminal and --yes was not given: nothing written."))
		output.Info.Printf("  "+i18n.TCount("Re-run with --yes to write these %d version pin(s) unattended.", writable)+"\n", writable)
		return false
	}
	// ONE question covering every divergence above, not one per entry.
	fmt.Println()
	return ar.deps.confirmRegistryWrite(fmt.Sprintf(
		i18n.TCount("Write %d version pin(s) to packages.toml? (%d divergence(s) reviewed)", writable), writable, len(divs)))
}

// reportRevivableOrphans is the --check --revivable add-on: it resolves the
// ::gentoo provider and appends the revivable-orphan report to a --check run. It
// is read-only and best-effort — a provider-resolution failure warns and returns
// without affecting the check's exit code. checker is the one --check already
// built, so its loaded packages.toml and token wiring are reused.
func (ar *autoupdateRun) reportRevivableOrphans(ctx context.Context, checker *autoupdate.Checker, cfg *config.Config) {
	prov, err := ar.deps.resolveGentooProvider(ctx, ar.log(), cfg)
	if err != nil {
		// Interrupted: the --check run reports its own interruption, and a
		// "skipped" warning here would only repeat it under another name.
		if errors.Is(err, context.Canceled) {
			return
		}
		ar.log().Warn("revivable-orphan scan skipped", "err", err)
		return
	}
	defer prov.Close() //nolint:errcheck // every provider Close is a no-op that returns nil; there is nothing to act on

	candidates, ferr := checker.FindRevivable(ctx, prov)
	if errors.Is(ferr, context.Canceled) {
		// Same as above: the run reports its own interruption, and a list
		// drawn now would claim "Nothing to revive" for a scan that stopped.
		return
	}
	if ferr != nil {
		ar.warnReviveSoftErrors(ferr)
	}
	checker.MarkReviveFixes(ctx, ar.advisoryFinder(), candidates)
	displayReviveCandidates(candidates, reviveLookupsFailed(ferr))
}

// runList handles the --list flag
func (ar *autoupdateRun) runList(configDir string) error {
	pending, err := autoupdate.NewPendingList(configDir)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to load pending list: %w", err))
	}

	updates := pending.List()
	displayPendingUpdates(ar.log(), updates)
	return nil
}

// runLint handles the --lint flag: it checks the overlay's packages.toml
// against the record model and prints one line per violation, grouped in file
// order. It exits non-zero when anything is reported, so the same command works
// as a pre-commit gate on the registry.
//
// With --fix it hands over to runLintFix after the report, which repairs what
// the rules above can repair and then owns the exit code — see there.
func (ar *autoupdateRun) runLint(overlayPath string) error {
	issues, err := registry.LintPackagesConfig(ar.log(), overlayPath)
	// Issues found by the text scan are printed even when the file then fails to
	// parse — a missing marker is worth reporting alongside the syntax error.
	for _, issue := range issues {
		output.Error.Println("  " + issue.String())
	}
	// The mirror guard lives in profiles/package.mask, not in packages.toml; a
	// stale line fails a plain --lint, and --fix moves the bounds it can.
	guard, guardErr := lintMirrorGuard(overlayPath)
	if err != nil {
		// --fix adds nothing on this path: a file that does not load cannot be
		// repaired either, and RepairPackagesConfig refuses to start on one.
		return failWith(1, fmt.Errorf("failed to lint packages.toml: %w", err))
	}
	if guardErr != nil {
		return failWith(1, fmt.Errorf("profiles/package.mask: %w", guardErr))
	}

	if len(issues) > 0 {
		printLintTally(issues)
	}

	if ar.opts.fix {
		// From here the repairs own the verdict: the exit code must describe the
		// registry and the guard as they stand AFTER the run, which the lists
		// above no longer do.
		guard = ar.fixMirrorGuard(overlayPath, guard)
		return ar.runLintFix(overlayPath, issues, len(guard))
	}

	if len(issues) == 0 && len(guard) == 0 {
		output.Success.Println(i18n.T("packages.toml: record model OK"))
		return nil
	}
	if len(issues) == 0 {
		return staleGuardFailure(len(guard))
	}
	return failWith(1, fmt.Errorf("packages.toml: %d issue(s)", len(issues)))
}

// printLintTally closes the report with a per-rule count: a registry
// mid-migration reports the same rule hundreds of times, so the detail lines
// above say WHERE and this says WHAT.
func printLintTally(issues []registry.LintIssue) {
	counts := make(map[string]int, len(issues))
	rules := make([]string, 0, len(issues))
	for _, issue := range issues {
		if counts[issue.Rule] == 0 {
			rules = append(rules, issue.Rule)
		}
		counts[issue.Rule]++
	}
	sort.Strings(rules)

	// The rule column is as wide as the widest rule name THIS run reported, in
	// display cells. The 26 that used to be typed here was a guess about
	// a vocabulary that belongs to internal/autoupdate's lint rules and not to
	// this printer: two cells past `bracket-line-in-comments`, the longest of
	// the thirteen, which makes it 15 cells of empty air on a tally that
	// reported only `field-order` and one longer rule name away from
	// overflowing without anyone here noticing. Every rule this run found is in
	// hand before the first line is printed, so there was never anything to
	// guess about.
	//
	// The single space in the format is the gap to the count beside it — the
	// air BETWEEN two columns, which nothing in a run's data can make wider, so
	// it is written down where a width is measured.
	width := render.ColumnWidth(rules)

	fmt.Println()
	for _, rule := range rules {
		fmt.Printf("  %s %d\n", padColumn(rule, width), counts[rule])
	}
	fmt.Println()
}

// displayPendingField returns s unchanged when every rune is printable, and
// quoted and escaped otherwise. --list reads the pending-updates file without
// loading packages.toml, so nothing upstream has checked what it prints: an
// apply error carries text from outside, and an entry recorded before the
// packages.toml key check may carry a hostile key.
func displayPendingField(s string) string {
	if strings.IndexFunc(s, func(r rune) bool { return !unicode.IsPrint(r) }) < 0 {
		return s
	}
	return strconv.Quote(s)
}

// displayPendingUpdates formats and displays pending updates
func displayPendingUpdates(log *slog.Logger, updates []autoupdate.PendingUpdate) {
	if len(updates) == 0 {
		log.Info("No pending updates")
		return
	}

	fmt.Println()
	output.Header.Println(i18n.T("Pending Updates"))
	fmt.Println()

	for _, u := range updates {
		statusColor := getStatusColor(u.Status)
		statusStr := output.Sprintf(statusColor, "[%s]", displayPendingField(string(u.Status)))

		output.Package.Printf("  %s\n", displayPendingField(u.Package))
		fmt.Printf("    "+i18n.T("Version: %s → %s")+"\n", displayPendingField(u.CurrentVersion), displayPendingField(u.NewVersion))
		fmt.Printf("    "+i18n.T("Status:  %s")+"\n", statusStr)
		if u.Error != "" {
			output.Error.Printf("    "+i18n.T("Error:   %s")+"\n", displayPendingField(u.Error))
		}
		fmt.Printf("    "+i18n.T("Detected: %s")+"\n", u.DetectedAt.Format("2006-01-02 15:04:05"))
		fmt.Println()
	}

	output.Info.Printf(i18n.TCount("Total: %d pending update(s)", len(updates))+"\n", len(updates))
	output.Info.Println(i18n.T("Use 'bentoo overlay autoupdate --apply <package>' to apply an update"))
	output.Info.Println(i18n.T("Or 'bentoo overlay autoupdate --apply all' to apply every pending update"))
}

// getStatusColor returns the appropriate color for an update status
func getStatusColor(status autoupdate.UpdateStatus) *color.Color {
	switch status {
	case autoupdate.StatusPending:
		return output.Warning
	case autoupdate.StatusValidated:
		return output.Success
	case autoupdate.StatusFailed:
		return output.Error
	case autoupdate.StatusApplied:
		return output.Info
	default:
		return output.Dim
	}
}

// loadPackagesConfigForApply loads the overlay's packages.toml so the applier
// can honour any [meta] authenticated-fetch instructions. It is best-effort: a
// missing or unparseable config is not fatal to --apply (only serial-gated
// packages need it), so it logs a debug note and returns nil, leaving the
// normal pkgdev-from-SRC_URI path intact for every package.
func loadPackagesConfigForApply(log *slog.Logger, overlayPath string) *registry.PackagesConfig {
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		log.Debug("apply: no usable packages.toml; authenticated fetch disabled", "err", err)
		return nil
	}
	return cfg
}

// applierFixerOption builds the optional LLM manifest-fixer option for --apply.
// The fixer is wired automatically whenever the configured provider supports
// agentic file editing (claude-code); for every other provider it is a no-op
// (WithApplierFixer(nil) is ignored). A configured-but-unconstructable fixer
// (e.g. the `claude` CLI is absent) is logged as a Warn and --apply proceeds with
// its original fail-fast manifest behaviour.
//
// The fixer needs no context of its own here: Apply threads the context it is
// given into FixManifest, so a SIGINT/SIGTERM already cancels an in-flight agent
// process.
func applierFixerOption(log *slog.Logger, llmCfg config.LLMConfig) autoupdate.ApplierOption {
	fixer, err := newConfiguredManifestFixer(log, llmCfg)
	if err != nil {
		log.Warn("LLM manifest fixer unavailable; --apply will not auto-fix failed manifests", "err", err)
		return autoupdate.WithApplierFixer(nil)
	}
	return autoupdate.WithApplierFixer(fixer)
}

// applierGentooPathOption carries the ::gentoo tree into every Applier this
// command builds, so the bump can re-read the copy it is about to rename past.
//
// One helper rather than four copies for the same reason applierDistfileOptions
// is one: a mode that silently missed it would go back to renaming our ebuild
// forward with nothing watching, which is precisely the failure this option
// exists to catch and which looks like working software.
//
// BENTOO_GENTOO_REPO overrides the path; empty disables the check. The default
// is where portage puts it, so the common case needs no configuration - a check
// nobody has to switch on is a check that is actually on.
func applierGentooPathOption() autoupdate.ApplierOption {
	return autoupdate.WithApplierGentooPath(gentooRepoPath())
}

// gentooRepoPath is the ::gentoo tree: BENTOO_GENTOO_REPO when it is set,
// else where Portage puts it. Set and empty means no ::gentoo tree, which every
// consumer reads as "skip the master" — the documented way to switch the
// ::gentoo checks off. The check report reads it too, to tell a required
// version that ::gentoo already ships from one nothing provides.
func gentooRepoPath() string {
	if path, set := os.LookupEnv("BENTOO_GENTOO_REPO"); set {
		return path
	}
	return "/var/db/repos/gentoo"
}

// applierDistfileOptions carries the resolved distfile directories into every
// Applier this command builds, so --apply, --apply all and --revive all reach
// the Manifest step with the same two directories. One helper rather
// than three copies of the same two lines: a mode that silently missed them
// would fall back to the host's DISTDIR with no cache, which looks like working
// software.
func (ar *autoupdateRun) applierDistfileOptions() []autoupdate.ApplierOption {
	return []autoupdate.ApplierOption{
		autoupdate.WithApplierDistdir(ar.dirs.Distdir, ar.dirs.ConfiguredDistdir),
		autoupdate.WithApplierDistfilesCache(ar.dirs.Cache),
	}
}

// applierVendorOptions hands an Applier the autoupdate.vendor block and a fresh
// HTTP client for its vendor step, built as the check builds its own: the
// retrying client, the run's logger, and the resolved per-request timeout.
// One helper for every construction site, for the reason applierDistfileOptions
// is one. The client is per Applier; under --apply all the worker pool shares
// it, which http.Client allows.
func (ar *autoupdateRun) applierVendorOptions() []autoupdate.ApplierOption {
	client := fetch.NewRetryableHTTPClient()
	client.SetLogger(ar.log())
	client.SetRequestTimeout(ar.vendor.HTTPTimeout)
	return []autoupdate.ApplierOption{
		autoupdate.WithApplierVendorConfig(ar.vendor.Config),
		autoupdate.WithApplierHTTPClient(client),
	}
}

// resolveAutoupdateValidatePolicy translates `autoupdate.validate` and the
// --depth flag into what the Applier reads.
//
// The translation lives here and not in validate because
// internal/autoupdate/validate deliberately knows nothing about the config
// package — the import already runs the other way — so the depth table crosses
// as validate's own types and the STRINGS are turned into rungs here, by
// validate.ParseDepth, which rejects a typo by name. Doing it anywhere else would
// put the ladder's vocabulary in two places and the copy would be the stale one.
//
// An unusable override is reported, never fatal. A per-package override with
// no reason, or with a depth that names no rung, is
// logged and DROPPED, which leaves that package at its class depth — the safe
// direction, since an override is the one input that can quietly reduce how much
// a bump is checked. One bad entry must not cost the operator the rest of the
// file, which is the treatment an unknown config key already gets.
//
// Only --depth is fatal: it is this invocation's explicit instruction, and
// running at some other depth than the one that was typed is a different run.
func (o *autoupdateOptions) resolveAutoupdateValidatePolicy(cfg *config.Config, cmd *cobra.Command) (autoupdateValidatePolicy, error) {
	log := logging.FromContext(commandContext(cmd))
	validateCfg := &cfg.Autoupdate.Validate

	policy := autoupdateValidatePolicy{
		Policy: validate.DepthPolicy{
			ByClass:   map[validate.Class]validate.Depth{},
			Overrides: map[string]validate.DepthOverride{},
		},
		// --require-isolation stays a flag OR the key: the flag came first, the
		// key gave the setting a home, and neither supersedes the other.
		RequireIsolation: o.requireIsolation || validateCfg.GetRequireIsolation(),
		RequireProof:     validateCfg.GetRequireProof(),
		ProofMaxAge:      cfg.Autoupdate.GetProofMaxAge(),
	}

	for class, name := range map[validate.Class]string{
		validate.ClassRevision: "revision",
		validate.ClassPatch:    "patch",
		validate.ClassSeries:   "series",
		validate.ClassMajor:    "major",
	} {
		// GetDepthForClass returns the configured value VERBATIM and never the
		// empty string, so a typo reaches ParseDepth and is rejected by name here
		// rather than silently repaired in the config layer.
		spelled := validateCfg.GetDepthForClass(name)
		depth, err := validate.ParseDepth(spelled)
		if err != nil {
			log.Warn("autoupdate.validate.depths entry is invalid; that class keeps its shipped default instead", "class", name, "err", err)
			continue
		}
		policy.Policy.ByClass[class] = depth
	}

	for _, err := range validateCfg.OverrideErrors() {
		log.Warn("autoupdate.validate.packages override is unusable", "err", err)
	}
	for pkg, override := range validateCfg.Packages {
		if strings.TrimSpace(override.Reason) == "" {
			continue // already reported by OverrideErrors above
		}
		depth, err := validate.ParseDepth(override.Depth)
		if err != nil {
			log.Warn("autoupdate.validate.packages override is invalid; the override is ignored and the package keeps its class depth", "package", pkg, "err", err)
			continue
		}
		policy.Policy.Overrides[pkg] = validate.DepthOverride{Depth: depth, Reason: override.Reason}
	}

	backendName := cfg.Autoupdate.GetBuildBackend()
	source := "autoupdate.build.backend"
	if cmd.Flags().Changed("build-backend") {
		backendName, source = strings.TrimSpace(o.buildBackend), "--build-backend"
	}
	backend, err := validate.NewBuildBackend(backendName)
	switch {
	case errors.Is(err, validate.ErrBackendIsAnEnvironment):
		policy.Backend, policy.Environment = validate.HostBackend{}, backendName
	case err != nil:
		return policy, fmt.Errorf("%s: %w", source, err)
	default:
		policy.Backend = backend
	}
	policy.Container = cfg.Autoupdate.Build.Container
	policy.VM = cfg.Autoupdate.Build.VM
	policy.BuildConcurrency = cfg.Autoupdate.Build.Concurrency
	policy.QAConcurrency = cfg.Autoupdate.QA.GetConcurrency()

	// The flag wins, so the key is not even read when the flag is given.
	var limit time.Duration
	if cmd.Flags().Changed("build-budget") {
		if limit = o.buildBudget; limit < 0 {
			return policy, errors.New("--build-budget: a budget cannot be negative")
		}
	} else if spelled := strings.TrimSpace(cfg.Autoupdate.Build.Budget); spelled != "" {
		if limit, err = time.ParseDuration(spelled); err != nil || limit < 0 {
			return policy, fmt.Errorf("autoupdate.build.budget: %q is not a duration such as 45m or 2h", spelled)
		}
	}
	if limit > 0 {
		policy.Budget = validate.BuildBudget{Limit: limit, History: readBuildHistory(contextOrBackground(cmd.Context()))}
	}

	manifestCfg := cfg.Autoupdate.Manifest
	policy.Manifest = autoupdate.ManifestLimits{
		Concurrency:  manifestCfg.Concurrency,
		StallTimeout: time.Duration(manifestCfg.StallTimeout) * time.Second,
		Timeout:      time.Duration(manifestCfg.Timeout) * time.Second,
		FetchJobs:    manifestCfg.FetchJobs,
	}
	if cmd.Flags().Changed("manifest-concurrency") {
		if o.manifestConcurrency < 1 {
			return policy, errors.New("--manifest-concurrency: at least one manifest run must be allowed")
		}
		policy.Manifest.Concurrency = o.manifestConcurrency
	}

	spelled, err := cmd.Flags().GetString("depth")
	if err != nil {
		return policy, fmt.Errorf("reading --depth: %w", err)
	}
	if spelled == "" {
		return policy, nil
	}
	depth, err := validate.ParseDepth(spelled)
	if err != nil {
		return policy, fmt.Errorf("--depth: %w", err)
	}
	policy.Depth = &depth
	return policy, nil
}

// applierValidateOptions carries the resolved validation policy into every
// Applier this command builds, so --apply, --apply all and --revive all reach the
// gates with the same depth table, the same staging root and the same two
// switches.
//
// One helper rather than three copies of the same six lines: a mode that silently
// missed them would apply bumps with no gate at all, which — unlike a missing
// distdir — looks exactly like success.
//
// The staging root is <configDir>/staging. It is what turns the whole
// staged pipeline on: without it the candidate is written straight into the
// published overlay and no gate runs, which is every release before this one.
func (ar *autoupdateRun) applierValidateOptions(configDir string) []autoupdate.ApplierOption {
	opts := []autoupdate.ApplierOption{
		autoupdate.WithApplierStagingRoot(filepath.Join(configDir, stagingDirName)),
		autoupdate.WithApplierLogger(ar.log()),
		autoupdate.WithApplierValidatePolicy(ar.validate.Policy),
		autoupdate.WithApplierRequireIsolation(ar.validate.RequireIsolation),
		// Always on: the code a bump brings in never builds next to the
		// operator's files and secrets.
		autoupdate.WithApplierHostSandbox(true),
		autoupdate.WithApplierRequireProof(ar.validate.RequireProof),
		autoupdate.WithApplierBuildBackend(ar.validate.Backend),
		autoupdate.WithApplierBuildBudget(ar.validate.Budget),
		autoupdate.WithApplierManifestLimits(ar.validate.Manifest),
	}
	if ar.validate.BuildConcurrency > 0 {
		opts = append(opts, autoupdate.WithApplierBuildConcurrency(ar.validate.BuildConcurrency))
	}
	if ar.validate.QAConcurrency > 0 {
		opts = append(opts, autoupdate.WithApplierQAConcurrency(ar.validate.QAConcurrency))
	}
	if ar.validate.Depth != nil {
		opts = append(opts, autoupdate.WithApplierDepth(*ar.validate.Depth))
	}
	return opts
}

// stagingDirName is the ONE spelling of the staged-tree directory under the
// autoupdate config dir.
//
// Both entry points join it — `--apply` through applierValidateOptions and
// `overlay validate --depth` through autoupdateStagingRoot — because the path is
// where the retention and reuse rules are recorded. Two spellings
// would put the two commands' staged trees in different places, and a tree
// proved by one would silently never be found by the other.
const stagingDirName = "staging"

// autoupdateConfigDir is where this command keeps its state: the pending list,
// the retained logs and the staged trees.
//
// It is a function rather than four copies of the same filepath.Join so that
// `overlay validate --depth` and `overlay autoupdate --apply` cannot come to
// disagree about which directory that is.
func autoupdateConfigDir() (string, error) {
	dir, err := config.AutoupdateDir()
	if err != nil {
		return "", fmt.Errorf("failed to resolve the autoupdate state directory: %w", err)
	}
	return dir, nil
}

// autoupdateStagingRoot is the directory staged trees are prepared under.
//
// It is deliberately NOT under the overlay and NOT under os.TempDir():
// a tree under the overlay is an unclaimed ebuild that `--clean` deletes and
// `overlay validate` reports, and a tree under /tmp does not survive the run,
// which a failure needs so it can still be inspected afterwards.
func autoupdateStagingRoot() (string, error) {
	dir, err := autoupdateConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, stagingDirName), nil
}

// runApply handles the --apply flag. ctx is passed to Apply so a SIGINT/SIGTERM
// cancels the in-flight `pkgdev manifest`
// or compile child process within ~2 s. The existing orphan
// rollback path then removes the half-applied .ebuild.
func (ar *autoupdateRun) runApply(ctx context.Context, overlayPath, configDir, pkg string, llmCfg config.LLMConfig) error {
	// Derive a cancelable apply context from the signal-aware ctx so the TUI's
	// Ctrl-C (which invokes cancel) cancels the in-flight child Apply runs
	// under it and triggers the existing orphan rollback.
	applyCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// buildApplyReporter wires the reporter into extra (WithApplierReporter), so
	// the reporter value itself is not needed at this call site.
	// The record begins before the cooldown sweep; see runApplyAll.
	recGit := ar.recordGit(overlayPath)
	session, startErr := startRecord(ctx, recGit, packagesScope([]string{pkg}))

	// The cooldown releases what is due before anything is checked.
	cd, err := ar.cooldownApplyStart(ctx, overlayPath)
	if err != nil {
		return err
	}
	defer recordOwners(ctx, session, startErr, recGit, liftedPackages(cd))

	extra, finish := ar.buildApplyReporter(applyCtx, cancel, 1)
	// Every early return closes the batch and restores the terminal through
	// this; finish is idempotent (func buildApplyReporter), so the explicit
	// call before the summary below is the one that does the work there.
	defer finish()
	extra = append(extra, cd.option)
	extra = append(extra, ar.publishOnlyProvenOptions()...)
	// Naming the package is how the operator says the repair was read; the
	// batch leaves such a bump out.
	extra = append(extra, autoupdate.WithApplierRepairsReviewed())

	applier, err := ar.newSingleApplier(overlayPath, configDir, llmCfg, extra...)
	if err != nil {
		return err
	}

	// The applier's TaskStart now surfaces "applying <pkg>" through the reporter
	// (the plain backend prints a START line; the TUI shows the task), so the
	// previous output.Info Printf is intentionally gone.

	result, err := applyRecordedIn(applyCtx, session, startErr, applier, recGit, pkg)

	// Stop the TUI and restore the terminal BEFORE the summary so the inline run
	// history stays in scrollback and displayApplyResult prints to a clean line.
	finish()

	ar.displayApplyResult(result)
	displayCooldownSummary(cd, []*autoupdate.ApplyResult{result})
	// An unproven bump is not a failure of the bump, but the operator asked
	// for this one package to be published and it was not.
	if err != nil || (result != nil && result.Unproven) {
		return exitWith(1)
	}
	return nil
}

// publishOnlyProvenOptions makes an apply publish only what `--check --llm`
// proved, within autoupdate.proof.max_age_days. `--repair` does not take
// them: its adopted tree is promoted on the gates that run over it.
func (ar *autoupdateRun) publishOnlyProvenOptions() []autoupdate.ApplierOption {
	return []autoupdate.ApplierOption{autoupdate.WithApplierProofMaxAge(ar.validate.ProofMaxAge)}
}

// newSingleApplier builds the Applier a one-package apply runs with — the
// options --apply passes, followed by extra — or the exit-1 error naming why
// it could not.
func (ar *autoupdateRun) newSingleApplier(overlayPath, configDir string, llmCfg config.LLMConfig, extra ...autoupdate.ApplierOption) (*autoupdate.Applier, error) {
	opts := []autoupdate.ApplierOption{
		autoupdate.WithApplierClean(ar.opts.clean),
		autoupdate.WithApplierPackagesConfig(loadPackagesConfigForApply(ar.log(), overlayPath)),
		applierFixerOption(ar.log(), llmCfg),
	}
	opts = append(opts, applierGentooPathOption(), autoupdate.WithApplierUrgent(ar.opts.urgent), ar.applierAdvisoryOption())
	opts = append(opts, ar.applierDistfileOptions()...)
	opts = append(opts, ar.applierVendorOptions()...)
	opts = append(opts, ar.applierValidateOptions(configDir)...)
	opts = append(opts, applierLLMOptions(ar.log(), ar.opts.llm, llmCfg, ar.validateCfg)...)
	opts = append(opts, extra...)

	applier, err := ar.deps.newApplier(overlayPath, configDir, opts...)
	if err != nil {
		return nil, failWith(1, fmt.Errorf("failed to initialize applier: %w", err))
	}
	return applier, nil
}

// runApplyAll handles `--apply all`: it applies every pending update, reusing a
// single Applier so the pending list and logs directory are loaded once. ctx
// bounds every Apply so a SIGINT/SIGTERM cancels the in-flight `pkgdev manifest`
// or compile child process.
//
// The package list is snapshotted up front: Apply mutates the underlying
// pending list (a successful apply deletes its entry), so iterating over the
// live map would be unsafe. Each Apply is independent — a failure on one
// package never aborts the others — and the process exits non-zero when any
// package failed, matching the single-package --apply contract.
//
// The applies always run concurrently across a worker pool bounded by
// --concurrency, so the slow, network-bound steps of each package overlap. The
// expensive stages are bounded lower inside the Applier: builds, the elevated
// --compile step (one at a time, so its prompt and sudo invocation are not
// interleaved) and LLM agents. See (*autoupdate.Applier).ApplyAll.
func (ar *autoupdateRun) runApplyAll(ctx context.Context, overlayPath, configDir string, llmCfg config.LLMConfig) error {
	// Read the pending list up front so the reporter's batch denominator (and the
	// "nothing to do" short-circuit) are known before the TUI program starts. The
	// applier built below loads the same pending.json, and Apply mutates it as it
	// goes, so this snapshot is the count we iterate over (mirrors the existing
	// snapshot rationale).
	pending, err := autoupdate.NewPendingList(configDir)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to load pending list: %w", err))
	}
	updates := pending.List()

	// The record begins before the cooldown sweep, which rewrites the block's
	// files, so `overlay add --autoupdate` stages those writes too.
	recGit := ar.recordGit(overlayPath)
	session, startErr := startRecord(ctx, recGit, batchScope(updates))

	// The cooldown releases what is due before anything is checked,
	// with or without pending updates.
	cd, err := ar.cooldownApplyStart(ctx, overlayPath)
	if err != nil {
		return err
	}
	defer recordOwners(ctx, session, startErr, recGit, liftedPackages(cd))
	if len(updates) == 0 {
		ar.log().Info("No pending updates to apply")
		ar.closeApplyAll(ctx, overlayPath, cd, nil)
		return nil
	}

	// Derive a cancelable apply context from the signal-aware ctx so the TUI's
	// Ctrl-C (which invokes cancel) cancels the in-flight child Apply runs
	// under it and triggers the existing orphan rollback.
	applyCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	// A held record is not queued: nothing about it is attempted, so it must
	// neither count in the live region's denominator nor appear there as a
	// failed row. It still reaches the summary (Held: N) through its result.
	packagesCfg := loadPackagesConfigForApply(ar.log(), overlayPath)
	updates, heldResults := splitHeldUpdates(updates, packagesCfg)
	if len(updates) == 0 {
		ar.displayApplyAllResults(heldResults, 0)
		ar.closeApplyAll(ctx, overlayPath, cd, heldResults)
		return nil
	}

	extra, finish := ar.buildApplyReporter(applyCtx, cancel, len(updates))
	// Every early return closes the batch and restores the terminal through
	// this; finish is idempotent (func buildApplyReporter), so the explicit
	// call before the batch summary below is the one that does the work there.
	defer finish()

	opts := []autoupdate.ApplierOption{
		autoupdate.WithApplierClean(ar.opts.clean),
		autoupdate.WithApplierPackagesConfig(packagesCfg),
		// Reuse the pending list already loaded so the applier and this snapshot
		// share one in-memory source of truth.
		autoupdate.WithApplierPendingList(pending),
		applierFixerOption(ar.log(), llmCfg),
	}
	opts = append(opts, applierGentooPathOption(), autoupdate.WithApplierUrgent(ar.opts.urgent), ar.applierAdvisoryOption())
	opts = append(opts, ar.applierDistfileOptions()...)
	opts = append(opts, ar.applierVendorOptions()...)
	opts = append(opts, ar.applierValidateOptions(configDir)...)
	// One Applier serves the whole batch, so the two agents are constructed ONCE
	// here — a per-package construction would warn once per package on a host with
	// no claude CLI, and pay the PATH lookup as many times.
	opts = append(opts, applierLLMOptions(ar.log(), ar.opts.llm, llmCfg, ar.validateCfg)...)
	opts = append(opts, extra...)
	opts = append(opts, cd.option)
	opts = append(opts, ar.publishOnlyProvenOptions()...)

	applier, err := ar.deps.newApplier(overlayPath, configDir, opts...)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to initialize applier: %w", err))
	}

	// The applier's TaskStart surfaces each package through the reporter, so the
	// previous output.Info Printf per package is intentionally gone.
	results, failures := applyAllRecordedIn(applyCtx, session, startErr, applier, recGit, updates, ar.opts.concurrency)

	// Stop the TUI and restore the terminal BEFORE the summary so the inline run
	// history stays in scrollback and displayApplyAllResults prints cleanly.
	finish()

	results = append(results, heldResults...)
	ar.displayApplyAllResults(results, failures)
	ar.closeApplyAll(ctx, overlayPath, cd, results)

	if failures > 0 {
		return exitWith(1)
	}
	return nil
}

// splitHeldUpdates separates the pending updates whose record carries
// hold = true from the ones `--apply all` queues. A held update gets the
// result the applier's own refusal would have produced (Held, HoldReason and
// the pending versions), so the summary reports it exactly as before, but no
// task is opened for it. enabled = false is left to the applier, which may
// re-enable a record during the run.
func splitHeldUpdates(updates []autoupdate.PendingUpdate, cfg *registry.PackagesConfig) ([]autoupdate.PendingUpdate, []*autoupdate.ApplyResult) {
	if cfg == nil {
		return updates, nil
	}
	queued := make([]autoupdate.PendingUpdate, 0, len(updates))
	var held []*autoupdate.ApplyResult
	for _, update := range updates {
		if pc, ok := cfg.Packages[update.Package]; ok && pc.IsHeld() && !autoupdate.HoldAllowsUpdate(update) {
			held = append(held, &autoupdate.ApplyResult{
				Package:    update.Package,
				OldVersion: update.CurrentVersion,
				NewVersion: update.NewVersion,
				Held:       true,
				HoldReason: registry.RefusedBy(cfg.Packages, update.Package),
			})
			continue
		}
		queued = append(queued, update)
	}
	return queued, held
}

// displayApplyAllResults renders the per-package outcomes of `--apply all`
// followed by an aggregate summary line.
func (ar *autoupdateRun) displayApplyAllResults(results []*autoupdate.ApplyResult, failures int) {
	for _, result := range results {
		if isGroupedUnproven(result) {
			ar.noteUnknownGentooTree(result)
			continue
		}
		ar.displayApplyResult(result)
	}
	displayUnprovenGroups(groupUnproven(results))

	applied, obsolete, held, waiting, unproven, reviews, uploads, repairs := 0, 0, 0, 0, 0, 0, 0, 0
	for _, r := range results {
		switch {
		case r == nil:
		case r.Unproven:
			if r.NeedsReview {
				reviews++
			} else {
				unproven++
			}
		case r.Obsolete:
			obsolete++
		case len(r.Waiting) > 0:
			waiting++
		case r.Held:
			held++
		case r.Success:
			applied++
		case uploadPending(r):
			uploads++
		case repairPending(r):
			repairs++
		}
	}
	// A pending upload reaches here as an Apply that returned an error, so the
	// batch counted it; the bump did not fail, its tarball is owed a manual
	// upload, and it has its own line.
	// A kept repair session is counted the same way: the apply refused to
	// restage over it, which is the bump waiting on --repair, not failing.
	failures = max(failures-uploads-repairs, 0)

	fmt.Println()
	output.Header.Println(i18n.T("Apply All Summary"))
	output.Success.Printf("  "+i18n.T("Applied:  %d")+"\n", applied)
	if obsolete > 0 {
		output.Warning.Printf("  "+i18n.T("Obsolete: %d (pruned from pending)")+"\n", obsolete)
	}
	if held > 0 {
		output.Warning.Printf("  "+i18n.T("Held:     %d (hold = true; kept in pending)")+"\n", held)
	}
	if waiting > 0 {
		output.Warning.Printf("  "+i18n.T("Waiting:  %d (required version not available yet; kept in pending)")+"\n", waiting)
	}
	if unproven > 0 {
		output.Warning.Printf("  "+i18n.T("Unproven: %d (no valid proof; run --check --llm, kept in pending)")+"\n", unproven)
	}
	if reviews > 0 {
		output.Warning.Printf("  "+i18n.T("Repaired by the LLM: %d (review the repair, then run --apply <package>; kept in pending)")+"\n", reviews)
	}
	if uploads > 0 {
		output.Warning.Printf("  "+i18n.T("Upload pending: %d (upload the tarball, then run --apply again)")+"\n", uploads)
	}
	if repairs > 0 {
		output.Warning.Printf("  "+i18n.T("Repair pending: %d (run --repair <package>, kept in pending)")+"\n", repairs)
	}
	if failures > 0 {
		output.Error.Printf("  "+i18n.T("Failed:   %d")+"\n", failures)
	}
	if applied > 0 {
		output.Info.Println(noteApplyNotPublished())
	}
}

// repairPending reports a bump the apply left alone because its staged tree
// holds a --repair session's work (autoupdate.ErrRepairPending).
func repairPending(r *autoupdate.ApplyResult) bool {
	return r != nil && errors.Is(r.Error, autoupdate.ErrRepairPending)
}

// uploadPending reports a bump that stopped only because its generated vendor
// tarball waits for a manual upload.
func uploadPending(r *autoupdate.ApplyResult) bool {
	_, ok := autoupdate.VendorUploadAction(r.Error)
	return ok
}

// displayApplyResult formats and displays a single apply outcome.
// It is a no-op when result is nil. Otherwise it prints the package and
// version transition, then reports status (obsolete, held, success, or failure)
// plus any available details such as obsolete reason, LLM fix/QA summary,
// cleaned old-version info/warnings, and — on a failure — the log path and the
// staged tree the failed bump left behind.
func (ar *autoupdateRun) displayApplyResult(result *autoupdate.ApplyResult) {
	if result == nil {
		return
	}
	ar.noteUnknownGentooTree(result)

	fmt.Println()
	output.Header.Println(i18n.T("Apply Result"))
	fmt.Println()

	output.Package.Printf("  %s\n", result.Package)
	fmt.Printf("    "+i18n.T("Version: %s → %s")+"\n", result.OldVersion, result.NewVersion)

	if result.Obsolete {
		output.Warning.Println("    " + i18n.T("Status:  Obsolete (pruned from pending)"))
		if result.ObsoleteReason != "" {
			output.Info.Printf("    "+i18n.T("Reason:  %s")+"\n", result.ObsoleteReason)
		}
		return
	}

	if result.Unproven {
		output.Warning.Println("    " + i18n.T("Status:  Unproven (not published; kept in pending)"))
		output.Info.Printf("    "+i18n.T("Reason:  %s")+"\n", result.UnprovenReason)
		return
	}

	if len(result.Waiting) > 0 {
		output.Warning.Println("    " + i18n.T("Status:  Waiting (kept in pending)"))
		for _, w := range result.Waiting {
			output.Info.Printf("    "+i18n.T("Waiting: %s")+"\n", w)
		}
		return
	}

	if result.Held {
		output.Warning.Printf("    "+i18n.T("Status:  Held (%s; kept in pending)")+"\n", result.HoldReason)
		output.Info.Printf("    "+i18n.T("Reason:  bumped by hand — drop %q in packages.toml to automate it")+"\n", result.HoldReason)
		return
	}

	if result.Success {
		ar.displayApplySuccess(result)
	} else if action, ok := autoupdate.VendorUploadAction(result.Error); ok {
		// Not a failure of the bump: the tarball it needs exists and was
		// digested, and only its publication is owed by the operator.
		output.Warning.Println("    " + i18n.T("Status:  Upload pending"))
		output.Warning.Printf("    "+i18n.T("Action:  %s")+"\n", action)
		output.Info.Println("             " + i18n.T("(then re-run --apply: the served tarball is fetched, not regenerated)"))
		if result.StagedPath != "" {
			output.Info.Printf("    "+i18n.T("Staged:  %s")+"\n", result.StagedPath)
		}
	} else if repairPending(result) {
		// Not a failure either: a --repair session's tree is kept on purpose
		// and the apply refuses to restage over it (scrcpy 5.1, 2026-12-14).
		output.Warning.Println("    " + i18n.T("Status:  Repair pending (kept in pending)"))
		output.Warning.Printf("    "+i18n.T("Repair:  bentoo overlay autoupdate --repair %s")+"\n", result.Package)
		if result.StagedPath != "" {
			output.Info.Printf("    "+i18n.T("Staged:  %s")+"\n", result.StagedPath)
		}
	} else {
		displayApplyFailure(result)
	}
}

// displayApplySuccess prints the details of a bump that was applied.
func (ar *autoupdateRun) displayApplySuccess(result *autoupdate.ApplyResult) {
	output.Success.Println("    " + i18n.T("Status:  Success"))
	if result.Fixed {
		output.Warning.Printf("    "+i18n.T("Fixed:   manifest repaired by LLM — %s")+"\n", result.FixSummary)
	}
	if result.QASummary != "" {
		output.Warning.Printf("    "+i18n.T("QA:      pkgcheck findings after the fix — review before committing:")+"\n%s\n", result.QASummary)
	}
	displayCleanReport(result)
	if result.CleanWarning != "" {
		// The blocked-entry line arrives here and nowhere else: a plan
		// blocked by a pinless entry is returned as an error naming that
		// entry, which Apply stores in CleanWarning. ApplyResult carries no
		// sweepPlan and therefore no Blocked field, so this IS the line —
		// printing a second one would repeat the same entry name twice.
		output.Warning.Printf("    "+i18n.T("Clean:   %s")+"\n", result.CleanWarning)
	}
	if result.RegistryWarning != "" {
		// Its own label, deliberately not "Clean:". The pin is written on
		// every successful apply while the sweep runs only under --clean, so
		// filing a registry failure under the clean step would blame a step
		// that may not even have run.
		output.Warning.Printf("    "+i18n.T("Registry: %s")+"\n", result.RegistryWarning)
	}
	if result.MetadataCacheWarning != "" {
		output.Warning.Printf("    "+i18n.T("Cache:   %s")+"\n", result.MetadataCacheWarning)
	}
	if result.RecordWarning != "" {
		output.Warning.Printf("    "+i18n.T("Record:  paths not recorded, 'overlay add --autoupdate' will not stage them: %s")+"\n", result.RecordWarning)
	}
	displayMirrorConversion(result)
	output.Success.Println("\n" + i18n.T("✓ Update applied successfully"))
	output.Info.Println(noteApplyNotPublished())
}

// displayApplyFailure prints the error, log, staged tree and repair hint of a
// bump that failed.
func displayApplyFailure(result *autoupdate.ApplyResult) {
	output.Error.Println("    " + i18n.T("Status:  Failed"))
	if result.Error != nil {
		output.Error.Printf("    "+i18n.T("Error:   %v")+"\n", result.Error)
		displayChildRuns(result.Error)
	}
	if result.LogPath != "" {
		output.Info.Printf("    "+i18n.T("Log:     %s")+"\n", result.LogPath)
	}
	if result.StagedPath != "" {
		// The operator's end of staged-tree retention: the bump was
		// validated in a tree of its own outside the overlay, that tree is kept
		// when the bump is not promoted, and this line is what makes it findable.
		// Without it the tree still survives, but the only way to see the ebuild
		// the gates actually read is to run the whole bump again.
		//
		// Failure branch only, and that is not merely where it happens to sit: a
		// promoted bump clears StagedPath precisely so no success ever points at
		// a tree whose bytes are already in the overlay.
		output.Info.Printf("    "+i18n.T("Staged:  %s")+"\n", result.StagedPath)
		output.Info.Println("             " + i18n.T("(the tree the gates read — inspect it, or re-run a gate there by hand)"))
	}
	if result.RepairBundle != "" {
		output.Info.Printf("    "+i18n.T("Repair:  bentoo overlay autoupdate --repair %s")+"\n", result.Package)
	}
}

// displayCleanReport prints what the --clean sweep did to the package
// directory: every version it removed, and every version it kept together with
// the registry entry that claims it.
//
// ebuildBaseName is the package name an ebuild file of key is named after:
// the key's base with any ":slot" or "@label" dropped, so the line
// app-editors/zed@stable names zed-1.27.0.ebuild, the file on disk, and never
// zed@stable-1.27.0.ebuild, which does not exist. A key that is not an atom
// falls back to its base as it stands.
func ebuildBaseName(key string) string {
	if atom := autoupdate.PackageAtom(key); atom != "" {
		return filepath.Base(atom)
	}
	return filepath.Base(key)
}

// Naming the claiming entry is the point. "Kept 1.28.5" invites the question
// the report exists to answer — kept by whom, and may I delete it? — while
// "kept 1.28.5, claimed by media-plugins/gst-plugins-vpx@stable" says which
// record to edit if that is wrong. An empty claimant is not an omission: it
// means a RULE kept the file rather than an entry (a live -9999 ebuild, which no
// pin can ever name, or the floor that refuses to leave a directory with no
// release at all), and saying which rule is what stops it reading as a bug.
//
// It prints nothing when --clean did not run, since every field is then empty.
func displayCleanReport(result *autoupdate.ApplyResult) {
	pkgName := ebuildBaseName(result.Package)

	switch {
	case len(result.CleanRemoved) > 1:
		// The legacy one-version line below under-reports a multi-file sweep,
		// and under-reporting a deletion is the one direction this report must
		// not fail in. List every ebuild that went away.
		names := make([]string, 0, len(result.CleanRemoved))
		for _, v := range result.CleanRemoved {
			names = append(names, fmt.Sprintf("%s-%s.ebuild", pkgName, v))
		}
		fmt.Printf("    "+i18n.T("Removed: %s (%d ebuilds)")+"\n", strings.Join(names, ", "), len(names))
	case result.CleanedOldVersion != "":
		// The single-removal case keeps its original wording verbatim: it is by
		// far the common one and nothing about it changed.
		fmt.Printf("    "+i18n.T("Removed: %s-%s.ebuild (old version)")+"\n", pkgName, result.CleanedOldVersion)
	}
	displayRemovedFiles(result.CleanRemovedFiles)

	if len(result.CleanKept) == 0 {
		return
	}
	// Gentoo version order, the same order the sweep reports its removals in, so
	// the two lists about one directory never disagree about what "oldest" means.
	kept := make([]string, 0, len(result.CleanKept))
	for v := range result.CleanKept {
		kept = append(kept, v)
	}
	sort.SliceStable(kept, func(i, j int) bool {
		if c := ebuild.CompareVersions(kept[i], kept[j]); c != 0 {
			return c < 0
		}
		// Two versions the comparison calls equal ("1.0" and "1.0-r0") are still
		// two files; order them by text so the report is total and stable.
		return kept[i] < kept[j]
	})
	fmt.Println("    " + i18n.T("Kept:"))
	for _, v := range kept {
		if atom, masked := autoupdate.MaskHolderAtom(result.CleanKept[v]); masked {
			fmt.Printf("      "+i18n.T("%s-%s.ebuild — kept: newest unmasked, %s masked in profiles/package.mask")+"\n", pkgName, v, atom)
			continue
		}
		if key := result.CleanKept[v]; key != "" {
			fmt.Printf("      "+i18n.T("%s-%s.ebuild — claimed by %s")+"\n", pkgName, v, key)
		} else {
			fmt.Printf("      "+i18n.T("%s-%s.ebuild — kept by rule (live ebuild, or the last release standing)")+"\n", pkgName, v)
		}
	}
}

// reviveCheckerOptions builds the Checker option set shared by the revive modes.
// It mirrors runCheck's option set exactly — config dir, concurrency,
// type filter, tuned rate limiter, cache TTL, fetch-body sharing, and the same
// LLM wiring (with the err-first nil guard) — so a revived package's upstream
// check behaves identically to a normal --check. The GitHub token is not an
// option: NewChecker resolves it itself from GITHUB_TOKEN/GH_TOKEN via the
// secrets chain, reporting a failure to the run's shared secrets warning. The
// progress callback is omitted: the revive paths drive
// single-package CheckPackage calls, which never fire it.
func (ar *autoupdateRun) reviveCheckerOptions(configDir string, cacheTTL, httpTimeout time.Duration, llmCfg config.LLMConfig) []autoupdate.CheckerOption {
	opts := []autoupdate.CheckerOption{
		autoupdate.WithConfigDir(configDir),
		autoupdate.WithConcurrency(ar.opts.concurrency),
		autoupdate.WithTypeFilter(ar.opts.only),
		autoupdate.WithHTTPRequestTimeout(httpTimeout),
		autoupdate.WithRateLimiter(fetch.NewRateLimiter(fetch.WithTunedHostPolicies())),
		// Same escape hatch as runCheck. Setting it HERE is what
		// covers all three revive Checkers at once — both listing paths and the
		// apply path build their options through this helper — so the flag cannot
		// be honoured on --check and silently ignored on a revive.
		autoupdate.WithFetchCache(!ar.opts.noFetchCache),
		autoupdate.WithLogger(ar.log()),
		ar.checkerSecretsOption(),
	}
	if cacheTTL > 0 {
		opts = append(opts, autoupdate.WithCacheTTL(cacheTTL))
	}

	// Same err-first nil guard as runCheck: a failed constructor boxes a nil
	// concrete pointer into a NON-nil interface, so wire WithLLMClient only on
	// err==nil AND p!=nil. On failure Warn and continue (revive still runs,
	// skipping LLM extraction). WithLLMProviderConfigured suppresses the Checker's
	// "unused llm_prompt" Warn when a provider was requested.
	if p, err := newConfiguredLLMProvider(ar.log(), llmCfg); err != nil {
		ar.log().Warn("LLM provider unavailable; revive will skip LLM version extraction", "provider", llmCfg.Provider, "err", err)
	} else if p != nil {
		opts = append(opts, autoupdate.WithLLMClient(p))
	}
	opts = append(opts, autoupdate.WithLLMProviderConfigured(llmCfg.Provider != ""))

	return opts
}

// resolveGentooProvider resolves the ::gentoo provider the revive flow seeds
// from, mirroring `overlay compare`'s provider-resolution idiom: config repos >
// registry, with the GitHub token resolved from GITHUB_TOKEN/GH_TOKEN via the
// secrets chain (github.ResolveToken). forceClone is false so a user-configured
// local/clone repo is honoured; an API-only gentoo simply will not implement
// provider.PackageDirProvider, which runRevive detects and reports. The caller
// owns prov.Close() and decides whether a resolution error is fatal
// (runRevive/runReviveList exit non-zero; the --revivable add-on to --check only
// warns and skips the report).
func resolveGentooProvider(ctx context.Context, log *slog.Logger, cfg *config.Config) (provider.Provider, error) {
	// Every token lookup here reports to the run's secrets warning when ctx
	// carries one, and otherwise to one of its own, so an unreadable secrets
	// file is warned about once.
	sw := secretsWarningFrom(ctx, log)
	configRepos := convertConfigRepos(sw, cfg)

	registry, err := provider.NewRepositoryRegistry()
	if err != nil {
		return nil, fmt.Errorf("failed to initialize repository registry: %w", err)
	}

	repoInfo, err := provider.ResolveRepository(ctx, "gentoo", configRepos, registry)
	if err != nil {
		// An interrupted registry fetch is not a missing repository: say so, and
		// keep context.Canceled in the chain for the callers.
		if errors.Is(err, context.Canceled) {
			return nil, fmt.Errorf("%s: %w", registryInterruptedMsg, err)
		}
		return nil, fmt.Errorf("repository 'gentoo' not found: %w", err)
	}

	// Resolve the GitHub token from GITHUB_TOKEN/GH_TOKEN via the secrets chain
	// (github.ResolveToken); a resolution error is reported to sw and the run
	// continues with unauthenticated access. Only fill an empty repo token so a
	// per-repo one (BENTOO_REPO_<NAME>_TOKEN, resolved by convertConfigRepos)
	// still wins, and only for GitHub: a configured gitlab.gentoo.org is another
	// server.
	token, err := github.ResolveToken()
	sw.note(err)
	if token != "" && repoInfo.TakesGlobalGitHubToken() {
		repoInfo.Token = token
		repoInfo.GitHubTokens = globalGitHubTokens(log)
	}

	// forceClone=false: honour the resolved provider type so a configured local
	// git repo (the path that yields PackageDirProvider) is used as-is.
	prov, err := provider.NewProvider(repoInfo, false)
	if err != nil {
		return nil, fmt.Errorf("failed to create gentoo provider: %w", err)
	}
	return prov, nil
}

// runReviveList handles --revive-list: a passive report of disabled (orphaned)
// packages.toml entries whose upstream release is strictly newer than the highest
// version ::gentoo still carries. It mutates nothing — it only builds a Checker
// (the same option set as --check) and the ::gentoo provider, then prints the
// candidates FindRevivable returns as a PACKAGE | GENTOO | UPSTREAM table.
func (ar *autoupdateRun) runReviveList(ctx context.Context, overlayPath, configDir string, cacheTTL time.Duration, cfg *config.Config, llmCfg config.LLMConfig) error {
	checker, err := autoupdate.NewChecker(overlayPath, ar.reviveCheckerOptions(configDir, cacheTTL, ar.resolveHTTPTimeout(cfg), llmCfg)...)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to initialize checker: %w", err))
	}

	prov, err := ar.deps.resolveGentooProvider(ctx, ar.log(), cfg)
	if err != nil {
		return failWith(1, err)
	}
	defer prov.Close() //nolint:errcheck // every provider Close is a no-op that returns nil; there is nothing to act on

	// FindRevivable threads ctx into every upstream and ::gentoo lookup. Soft per-package errors are returned
	// alongside the candidates, so a partial scan still reports what it found.
	candidates, err := checker.FindRevivable(ctx, prov)
	if ctx.Err() != nil {
		// A list drawn now would claim "Nothing to revive" for a scan that
		// stopped.
		return failWith(1, err)
	}
	if err != nil {
		ar.warnReviveSoftErrors(err)
	}
	checker.MarkReviveFixes(ctx, ar.advisoryFinder(), candidates)

	displayReviveCandidates(candidates, reviveLookupsFailed(err))
	return nil
}

// warnReviveSoftErrors logs what a revive scan could not look up, one line per
// cause: joined in one, 37 failures of one host were a line of 10 000 characters.
func (ar *autoupdateRun) warnReviveSoftErrors(err error) {
	var soft *autoupdate.ReviveSoftErrors
	if !errors.As(err, &soft) {
		ar.log().Warn("revive scan completed with soft errors", "err", err)
		return
	}
	for _, line := range soft.Lines() {
		ar.log().Warn("revive scan: lookup failed", "err", line)
	}
}

// reviveLookupsFailed is how many packages a scan that returned err says nothing
// about.
func reviveLookupsFailed(err error) int {
	var soft *autoupdate.ReviveSoftErrors
	switch {
	case err == nil:
		return 0
	case errors.As(err, &soft):
		return len(soft.Failures)
	default:
		return 1
	}
}

// printReviveIncomplete says that a scan left packages out, after whatever it
// did find: "nothing to revive" over failed lookups would be a guess (31 of
// them failed on 2026-12-30, for a stale GitHub token).
func printReviveIncomplete(failed int) {
	if failed == 0 {
		return
	}
	output.Warning.Printf(i18n.TCount("The scan is incomplete: %d package(s) could not be looked up and may have something to revive (see the warnings above)", failed)+"\n", failed)
}

// displayReviveCandidates renders the revive report as fixed-width
// PACKAGE | GENTOO | UPSTREAM tables, reusing truncatePkgName for column
// alignment (as `overlay compare` does): the orphans first, then the
// retirements, each of those with the reason a revive would reverse. An empty
// set prints a "nothing to revive" note instead of an empty table, unless
// failed lookups leave that open.
func displayReviveCandidates(candidates []autoupdate.ReviveCandidate, failed int) {
	defer printReviveIncomplete(failed)
	orphans, retired := splitRetired(candidates)
	if len(orphans)+len(retired) == 0 {
		if failed > 0 {
			return
		}
		output.Success.Println(i18n.T("Nothing to revive — no orphaned or retired package has an upstream newer than ::gentoo"))
		return
	}

	if len(orphans) > 0 {
		printReviveTable(i18n.T("Revivable Orphans"), orphans)
		output.Info.Printf(i18n.TCount("Found %d revivable orphan(s)", len(orphans))+"\n", len(orphans))
		output.Info.Println(i18n.T("Use 'bentoo overlay autoupdate --revive <package>' to revive one, or '--revive all' for every candidate"))
	}
	if len(retired) > 0 {
		printReviveTable(i18n.T("Retired, Upstream Ahead of ::gentoo"), retired)
		output.Info.Printf(i18n.TCount("Found %d retired package(s) whose upstream is ahead of ::gentoo", len(retired))+"\n", len(retired))
		output.Info.Println(i18n.T("A retirement is a recorded decision: '--revive all' leaves it, 'bentoo overlay autoupdate --revive <package>' reverses it"))
	}
}

// printReviveTable prints one titled PACKAGE | GENTOO | UPSTREAM table, with
// the recorded reason under each retired row.
func printReviveTable(title string, candidates []autoupdate.ReviveCandidate) {
	fmt.Println()
	output.Header.Println(title)
	fmt.Println()

	// The headings are padded in display cells, not truncated by bytes: a
	// translated heading may be wider in bytes than on screen.
	output.Dim.Printf("  %s %s %s\n",
		padColumn(i18n.T("PACKAGE"), 40), padColumn(i18n.T("GENTOO"), 16), i18n.T("UPSTREAM"))
	for _, c := range candidates {
		output.Package.Printf("  %s ", truncatePkgName(c.Package, 40))
		fmt.Printf("%s %s\n", truncatePkgName(c.GentooVersion, 16), c.UpstreamVersion)
		if c.Retired {
			output.Dim.Printf("    "+i18n.T("retired: %s")+"\n", retiredReason(c))
		}
		printReviveAdvisories(c)
	}
	fmt.Println()
}

// splitRetired separates the orphans `--revive all` takes from the
// retirements it leaves to the maintainer, keeping the scan's order.
func splitRetired(candidates []autoupdate.ReviveCandidate) (orphans, retired []autoupdate.ReviveCandidate) {
	for _, c := range candidates {
		if c.Retired {
			retired = append(retired, c)
		} else {
			orphans = append(orphans, c)
		}
	}
	return orphans, retired
}

// retiredReason is a retirement's recorded disabled_by, or a note that the
// record states none.
func retiredReason(c autoupdate.ReviveCandidate) string {
	if c.Reason == "" {
		return i18n.T("no reason recorded")
	}
	return c.Reason
}

// printRetiredCommands names the retirements `--revive all` did not revive,
// each with the exact command that would: reversing a recorded decision takes
// naming the package.
func printRetiredCommands(retired []autoupdate.ReviveCandidate) {
	if len(retired) == 0 {
		return
	}
	fmt.Println()
	output.Warning.Printf(i18n.TCount("%d retired package(s) have an upstream ahead of ::gentoo and were not revived: a retirement is revived only by naming it", len(retired))+"\n", len(retired))
	for _, c := range retired {
		fmt.Printf("  bentoo overlay autoupdate --revive %s\n", c.Package)
		output.Dim.Printf("    "+i18n.T("retired: %s")+"\n", retiredReason(c))
		printReviveAdvisories(c)
	}
}

// printReviveAdvisories names the advisories a revive would fix for ::gentoo's
// users, what turns "upstream is ahead" into "revive this now", and the ones
// without a known fix. A record nobody can be asked about says so.
func printReviveAdvisories(c autoupdate.ReviveCandidate) {
	if len(c.Fixes) > 0 {
		output.Warning.Printf("    "+i18n.T("security: fixes %s")+"\n", strings.Join(c.Fixes, ", "))
	}
	if len(c.Unfixed) > 0 {
		output.Warning.Printf("    "+i18n.T("security: %s is listed as affected, no fix known: %s")+"\n", c.GentooVersion, strings.Join(c.Unfixed, ", "))
	}
	if c.NoAdvisorySource {
		output.Dim.Println("    " + i18n.T("security: no advisory source"))
	}
}

// reviveApplierOptions is the option set the --revive Applier is built with.
// It is a method so the revive wiring can be tested as it ships.
func (ar *autoupdateRun) reviveApplierOptions(overlayPath, configDir string, pending *autoupdate.PendingList) []autoupdate.ApplierOption {
	reviveOpts := []autoupdate.ApplierOption{
		autoupdate.WithApplierClean(ar.opts.clean),
		autoupdate.WithApplierPackagesConfig(loadPackagesConfigForApply(ar.log(), overlayPath)),
		autoupdate.WithApplierPendingList(pending),
	}
	reviveOpts = append(reviveOpts, ar.applierDistfileOptions()...)
	reviveOpts = append(reviveOpts, ar.applierVendorOptions()...)
	// The ::gentoo tree too, as on the apply paths: a revived package whose
	// `requires` is met only by ::gentoo would otherwise always read as waiting.
	reviveOpts = append(reviveOpts, applierGentooPathOption(), autoupdate.WithApplierUrgent(ar.opts.urgent), ar.applierAdvisoryOption())
	// R3 reaches the revive path through the same option block as the two apply
	// paths, which is what keeps a second entry point from growing a second,
	// gate-free way into the published overlay.
	reviveOpts = append(reviveOpts, ar.applierValidateOptions(configDir)...)

	return reviveOpts
}

// runRevive handles --revive <pkg|all>: it resurrects each target orphan by
// seeding the current ::gentoo ebuild into the overlay, re-enabling the entry,
// and bumping it to the upstream version via the normal CheckPackage+Apply flow.
//
// The ::gentoo provider must expose an on-disk package directory
// (provider.PackageDirProvider); an API-only gentoo cannot seed a base ebuild, so
// that case aborts ONCE up front with a clear, actionable error. Each package is
// independent: a failure on one never aborts the others; outcomes are accumulated
// and the process exits non-zero when any package failed.
func (ar *autoupdateRun) runRevive(ctx context.Context, overlayPath, configDir, target string, cacheTTL time.Duration, cfg *config.Config, llmCfg config.LLMConfig) error {
	prov, err := ar.deps.resolveGentooProvider(ctx, ar.log(), cfg)
	if err != nil {
		return failWith(1, err)
	}
	defer prov.Close() //nolint:errcheck // every provider Close is a no-op that returns nil; there is nothing to act on

	// The revive seed copies the ::gentoo package dir off disk; an API-only
	// provider cannot do that. Detect it ONCE, before the checker, the orphan scan
	// and the applier, and bail with an actionable hint (mirrors `overlay
	// compare`'s local-repo guidance). Kept ahead of `--revive all`'s orphan scan
	// so its "Nothing to revive" exit 0 can never mask the hint and exit 1.
	if err := autoupdate.CanRevive(prov); err != nil {
		// One record: a multi-line YAML snippet split over several records
		// would reach stderr quoted line by line and could not be pasted.
		ar.log().Error("the resolved gentoo provider has no local package directory; revive needs an on-disk ::gentoo tree.",
			"hint", reviveLocalTreeHint)
		return exitWith(1)
	}

	// Build the initial Checker (shared option set) to resolve the target list.
	httpTimeout := ar.resolveHTTPTimeout(cfg)
	checker, err := autoupdate.NewChecker(overlayPath, ar.reviveCheckerOptions(configDir, cacheTTL, httpTimeout, llmCfg)...)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to initialize checker: %w", err))
	}

	// Resolve the target package list: an explicit "category/pkg", or "all"
	// (every candidate FindRevivable reports).
	// "all" takes the orphans only: a retirement is a recorded decision, and
	// naming the package is what reverses it, so each one left is printed with
	// the command that would.
	var (
		targets       []string
		retired       []autoupdate.ReviveCandidate
		lookupsFailed int
	)
	if target == "all" {
		candidates, ferr := checker.FindRevivable(ctx, prov)
		if ctx.Err() != nil {
			return failWith(1, ferr)
		}
		if ferr != nil {
			ar.warnReviveSoftErrors(ferr)
		}
		checker.MarkReviveFixes(ctx, ar.advisoryFinder(), candidates)
		var orphans []autoupdate.ReviveCandidate
		orphans, retired = splitRetired(candidates)
		lookupsFailed = reviveLookupsFailed(ferr)
		if len(orphans) == 0 {
			if lookupsFailed == 0 {
				output.Success.Println(i18n.T("Nothing to revive — no orphaned package has an upstream newer than ::gentoo"))
			}
			printRetiredCommands(retired)
			printReviveIncomplete(lookupsFailed)
			return nil
		}
		for _, c := range orphans {
			targets = append(targets, c.Package)
		}
	} else {
		targets = []string{target}
		ar.warnRevivingADecision(overlayPath, target)
	}

	// One shared pending list for the whole revive run. CheckPackage (which
	// writes the pending entry) and applier.Apply (which reads it) run in the
	// SAME process here — unlike the separate `--check` / `--apply` invocations
	// that each reload pending.json from disk. PendingList.Get reads its in-memory
	// map, so without a shared instance the applier (loaded before the check)
	// would never see the freshly-written entry and Apply would fail with
	// ErrPackageNotInPending. Injecting one instance into both makes the in-memory
	// state the single source of truth.
	pending, err := autoupdate.NewPendingList(configDir)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to initialize pending list: %w", err))
	}

	reviveOpts := ar.reviveApplierOptions(overlayPath, configDir, pending)

	applier, err := ar.deps.newApplier(overlayPath, configDir, reviveOpts...)
	if err != nil {
		return failWith(1, fmt.Errorf("failed to initialize applier: %w", err))
	}

	// Each target is re-checked on a FRESH Checker so it loads the re-enabled
	// packages.toml; it shares the applier's pending list so the entry
	// CheckPackage writes is visible to Apply (same in-memory map, same process).
	newChecker := func() (*autoupdate.Checker, error) {
		return autoupdate.NewChecker(overlayPath,
			append(ar.reviveCheckerOptions(configDir, cacheTTL, httpTimeout, llmCfg), autoupdate.WithPendingList(pending))...)
	}
	reviver, err := autoupdate.NewReviver(overlayPath, applier, prov, newChecker)
	if err != nil {
		return failWith(1, err)
	}

	outcomes := make([]autoupdate.ReviveOutcome, 0, len(targets))
	for _, pkg := range targets {
		output.Info.Printf(i18n.T("Reviving %s...")+"\n", pkg)
		outcomes = append(outcomes, reviver.Revive(ctx, pkg))
	}

	failures := displayReviveSummary(outcomes)
	printRetiredCommands(retired)
	printReviveIncomplete(lookupsFailed)
	if failures > 0 {
		return exitWith(1)
	}
	return nil
}

// displayReviveSummary prints per-package revive outcomes followed by an
// aggregate (revived / skipped / failed) and returns the failure count so the
// caller can set the exit code.
func displayReviveSummary(outcomes []autoupdate.ReviveOutcome) int {
	fmt.Println()
	output.Header.Println(i18n.T("Revive Summary"))
	fmt.Println()

	var revived, skipped, failed int
	for _, o := range outcomes {
		switch o.Status {
		case autoupdate.ReviveRevived:
			revived++
			output.Success.Printf("  ✓ %s: %s\n", o.Package, o.Detail)
		case autoupdate.ReviveSkipped, autoupdate.ReviveWaiting:
			// A waiting revive is not a failure: the entry is re-enabled and its
			// bump stays pending until the required version exists.
			skipped++
			output.Warning.Printf("  - %s: %s\n", o.Package, o.Detail)
		default:
			failed++
			output.Error.Printf("  ✗ %s: %s\n", o.Package, o.Detail)
		}
	}

	fmt.Println()
	output.Success.Printf("  "+i18n.T("Revived: %d")+"\n", revived)
	if skipped > 0 {
		output.Warning.Printf("  "+i18n.T("Skipped: %d")+"\n", skipped)
	}
	if failed > 0 {
		output.Error.Printf("  "+i18n.T("Failed:  %d")+"\n", failed)
	}
	if revived > 0 {
		output.Info.Println(noteNotPublished())
	}

	return failed
}

// reviveLocalTreeHint tells the operator how to give revive an on-disk
// ::gentoo tree.
const reviveLocalTreeHint = "configure a local gentoo repository in ~/.config/bentoo/config.yaml " +
	"(repositories.gentoo.provider: local, repositories.gentoo.path: /var/db/repos/gentoo), " +
	"or force a clone-backed provider so the package tree is available on disk"

// removedApplyFlags refuses the flags that asked `--apply` (or a revive or a
// repair) to build or to call an agent, naming the command that does it now.
func (o *autoupdateOptions) removedApplyFlags() error {
	if o.compile {
		return errors.New("--compile was removed: a build runs only in the check, unprivileged — " +
			"run: bentoo overlay autoupdate --check --llm --depth=compile <package>, then --apply <package>")
	}
	if o.llm && o.apply != "" {
		return errors.New("--apply publishes what a check proved and runs no agent, so it takes no --llm — " +
			"run: bentoo overlay autoupdate --check --llm <package>, then --apply <package>")
	}
	return nil
}

// warnRevivingADecision names the reason recorded on a retirement an explicit
// `--revive <package>` is about to reverse. Naming the package is the
// operator's decision, so the revive proceeds; `--revive all` never picks such
// a record (FindRevivable marks it Retired, and runRevive prints its command).
func (ar *autoupdateRun) warnRevivingADecision(overlayPath, pkg string) {
	cfg, err := registry.LoadPackagesConfig(overlayPath)
	if err != nil {
		return // the revive itself reports an unreadable registry
	}
	rec, ok := cfg.Packages[pkg]
	if !ok || rec.IsEnabled() || rec.IsHeld() || rec.DisabledBy == registry.DisabledByAuto {
		return
	}
	ar.log().Warn("revive reverses a recorded retirement", "package", pkg, "disabled_by", rec.DisabledBy)
}

// buildSessionLockName is the build session lock, in the autoupdate state
// directory: one per machine, whatever overlay the run works on.
const buildSessionLockName = "build-session.bentoo-lock"

// needsBuildSession reports whether the mode may run build gates: a check
// with --llm, a revive, or a repair's re-validation.
func (ar *autoupdateRun) needsBuildSession() bool {
	return (ar.opts.check && ar.opts.llm) || ar.opts.revive != "" || ar.opts.repair != ""
}

// buildBackendName names the resolved build backend, the host when none was
// resolved.
func (ar *autoupdateRun) buildBackendName() string {
	if ar.validate.Environment != "" {
		return ar.validate.Environment
	}
	if ar.validate.Backend == nil {
		return validate.BackendHost
	}
	return ar.validate.Backend.Name()
}

// takeBuildSession takes the build session lock when the mode may build, and
// returns the func that gives it up (a no-op when it was not taken). A held
// lock is refused at once, naming its holder.
func (ar *autoupdateRun) takeBuildSession(configDir string) (release func(), err error) {
	if !ar.needsBuildSession() {
		return func() {}, nil
	}
	// A first run on a fresh install has no state directory yet.
	if err := os.MkdirAll(configDir, 0o750); err != nil {
		return nil, fmt.Errorf("creating the autoupdate state directory %s for the build session lock: %w", configDir, err)
	}
	session, err := filelock.TryAcquire(filepath.Join(configDir, buildSessionLockName),
		"bentoo build session ("+ar.buildBackendName()+")")
	if err != nil {
		if errors.Is(err, filelock.ErrLocked) {
			return nil, fmt.Errorf("another bentoo run is using the build environment: %w", err)
		}
		return nil, fmt.Errorf("cannot take the build session lock: %w", err)
	}
	unregister := registerExitCleanup(session.Release)
	return func() {
		unregister()
		session.Release()
	}, nil
}

// openBuildEnvironment starts nothing yet, but builds the environment backend
// a mode that builds will use, and returns the func that stops it, also run on
// the way out of an interrupted run. A mode that does not build keeps the host
// backend and needs no image.
func (ar *autoupdateRun) openBuildEnvironment(ctx context.Context, configDir string) (closeEnv func(), err error) {
	if ar.validate.Environment == "" || !ar.needsBuildSession() {
		return func() {}, nil
	}
	var transport buildenv.Transport
	switch ar.validate.Environment {
	case validate.BackendContainer:
		var c *buildenv.Container
		c, err = buildenv.NewContainer(ctx, ar.validate.Container.Runtime, ar.validate.Container.Image, buildenv.ContainerSeams{})
		if err == nil {
			err = c.WithLimits(ar.validate.Container.CPUs, ar.validate.Container.Memory)
		}
		transport = c
	case validate.BackendVM:
		transport, err = buildenv.NewVM(ctx, ar.validate.VM.Shidashi, ar.validate.VM.ISO, ar.validate.VM.Worker, buildenv.VMSeams{Log: ar.log()})
	default:
		err = fmt.Errorf("no environment is built for backend %q", ar.validate.Environment)
	}
	if err != nil {
		return nil, fmt.Errorf("the %s build backend cannot run: %w", ar.validate.Environment, err)
	}
	session := buildenv.NewSession(transport, buildenv.WithLogDir(filepath.Join(configDir, "logs")))
	ar.validate.Backend = session
	stop := func() {
		if err := session.Close(context.WithoutCancel(ctx)); err != nil {
			ar.log().Warn("the build environment could not be stopped", "backend", session.Name(), "err", err)
		}
	}
	unregister := registerExitCleanup(stop)
	return func() {
		unregister()
		stop()
	}, nil
}

// buildHistoryTimeout bounds the one qlop call a budgeted run makes.
const buildHistoryTimeout = 30 * time.Second

// readBuildHistory is this host's average build time per package, from
// `qlop -a -M`. It is read once, before the plan, and shared by the plan and
// the run. A host where qlop cannot answer has no history: every package then
// counts as expensive, which is said once here.
func readBuildHistory(ctx context.Context) map[string]validate.BuildEstimate {
	ctx, cancel := context.WithTimeout(ctx, buildHistoryTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, "qlop", "-a", "-M").Output()
	if err != nil {
		output.Warning.Printf("  "+i18n.T("The build budget has no history to read (qlop -a -M: %v); every package counts as expensive.")+"\n", err)
		return map[string]validate.BuildEstimate{}
	}
	return validate.ParseBuildHistory(out)
}
