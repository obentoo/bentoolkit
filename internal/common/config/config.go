package config

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/obentoo/bentoolkit/internal/common/secrets"
	yaml "go.yaml.in/yaml/v3"
)

var (
	ErrOverlayPathNotSet       = errors.New("overlay path is not configured")
	ErrOverlayPathNotFound     = errors.New("overlay path does not exist")
	ErrOverlayInvalidStructure = errors.New("overlay structure is invalid")
	ErrGitUserNotConfigured    = errors.New("git user is not configured: set user.name and user.email in ~/.gitconfig or bentoo config")
	// ErrOverrideMissingReason marks a per-package validation override that
	// states a depth but not why. It is a sentinel so a caller can
	// match the class of problem; the wrapped message always names the package.
	ErrOverrideMissingReason = errors.New("per-package validate override has no reason")
)

// Config represents the application configuration
type Config struct {
	Overlay      OverlayConfig          `yaml:"overlay"`
	Git          GitConfig              `yaml:"git"`
	Autoupdate   AutoupdateConfig       `yaml:"autoupdate,omitempty"`
	Repositories map[string]*RepoConfig `yaml:"repositories,omitempty"`
	// UI is the global rendering policy. It sits at the top level
	// rather than under `autoupdate` because it governs every command that
	// reports progress — `autoupdate` and `overlay manifest` today — and a key
	// that has to be repeated per command is a key that ends up set in one
	// place and forgotten in the other.
	UI UIConfig `yaml:"ui,omitempty"`
	// Notice configures `bentoo notice`.
	Notice NoticeConfig `yaml:"notice,omitempty"`
	// Tray configures bentoo-tray.
	Tray TrayConfig `yaml:"tray,omitempty"`
}

// NoticeConfig is the `notice:` block: where `bentoo notice` writes the site
// half of a notice.
type NoticeConfig struct {
	// SitePath is the site repository's root; the notice YAML goes under
	// <site_path>/src/content/notices/. Empty means "print the YAML instead".
	// A leading `~/` is expanded by GetNoticeSitePath.
	SitePath string `yaml:"site_path,omitempty"`
}

// UIConfig is the `ui:` block: how a long-running command renders itself.
type UIConfig struct {
	// Mode is the renderer to use: auto, plain, inline or fullscreen — the
	// same four words the --ui flag and the BENTOO_UI environment variable
	// accept, so a value that works in one works in the others.
	//
	// It is neither validated nor defaulted here, by design:
	//   - No validation: internal/common/report.ResolveMode owns the legal set
	//     and names it in its rejection message; a second list here would
	//     drift. The value is stored verbatim, and this package does not
	//     depend on report.
	//   - No default: the empty string means the operator said nothing, which
	//     must stay distinguishable from an explicit `mode: auto` so an
	//     unconfigured run behaves exactly as before this key existed.
	Mode string `yaml:"mode,omitempty"`
}

// OverlayConfig holds overlay-specific settings
type OverlayConfig struct {
	Path   string `yaml:"path"`
	Remote string `yaml:"remote"`
	// CommitTimeout bounds `overlay commit`'s git commit, the repository's
	// hooks included, in SECONDS. Unset or non-positive means the default
	// documented by git.CommitTimeout (30 minutes).
	CommitTimeout int `yaml:"commit_timeout,omitempty"`
	// FetchTTL is how long, in SECONDS, a fetch of the overlay remote stays
	// fresh enough for the upstream guard to skip its own fetch. A pointer so
	// that unset (DefaultFetchTTL) and an explicit 0 (always fetch) differ.
	FetchTTL *int `yaml:"fetch_ttl,omitempty"`
}

// DefaultFetchTTL is overlay.fetch_ttl when unset: 10 minutes, in seconds.
// Long enough that a few commands in a row ask for an ssh passphrase once;
// short enough that a run still counts against a remote seen recently.
const DefaultFetchTTL = 600

// GetFetchTTL returns overlay.fetch_ttl as a duration: DefaultFetchTTL when
// unset, and zero (always fetch) when set to zero or less.
func (c *Config) GetFetchTTL() time.Duration {
	if c == nil || c.Overlay.FetchTTL == nil {
		return DefaultFetchTTL * time.Second
	}
	if *c.Overlay.FetchTTL <= 0 {
		return 0
	}
	return time.Duration(*c.Overlay.FetchTTL) * time.Second
}

// GetCommitTimeout returns overlay.commit_timeout as a duration. Zero means
// unset: the git runner then applies its own default.
func (c *Config) GetCommitTimeout() time.Duration {
	if c.Overlay.CommitTimeout <= 0 {
		return 0
	}
	return time.Duration(c.Overlay.CommitTimeout) * time.Second
}

// GitConfig holds git user settings
type GitConfig struct {
	User  string `yaml:"user"`
	Email string `yaml:"email"`
}

// RepoConfig holds configuration for a custom repository.
//
// A per-repository auth token is no longer a field here: it now resolves from
// BENTOO_REPO_<NAME>_TOKEN via the secrets chain (see internal/common/secrets and
// cmd/bentoo's repoTokenName). A legacy `token:` key left in config.yaml is
// surfaced by the migration diagnostic in LoadFrom and otherwise ignored.
type RepoConfig struct {
	Provider string `yaml:"provider"` // "github", "gitlab", "git", or "local"
	URL      string `yaml:"url"`      // Full URL or org/repo for GitHub/GitLab/git (remote)
	Path     string `yaml:"path"`     // On-disk tree for provider "local" (read in place, no clone)
	Branch   string `yaml:"branch"`   // Branch to use (default: master/main)
}

// AutoupdateConfig holds autoupdate-specific settings
type AutoupdateConfig struct {
	CacheTTL    int          `yaml:"cache_ttl"`    // Cache TTL in seconds (default: 3600)
	HTTPTimeout int          `yaml:"http_timeout"` // Per-request HTTP timeout in seconds (default: 30)
	LLM         LLMConfig    `yaml:"llm"`          // LLM provider configuration
	Search      SearchConfig `yaml:"search"`       // Search provider configuration
	// Distdir is the directory `pkgdev manifest` is given as --distdir on the
	// autoupdate path — the same name and the same meaning the `overlay
	// manifest` command's --distdir already has. Unset (the
	// default) means the host's own DISTDIR is used, which is what
	// `portageq distdir` reports.
	Distdir string `yaml:"distdir,omitempty"`
	// DistfilesCache is the read-only distfiles cache consulted before a
	// download, again under the name `overlay manifest` already uses.
	// Unset means the built-in default (/var/cache/distfiles).
	// The cache is only ever read from: files are symlinked into the working
	// distdir, never written back.
	DistfilesCache string `yaml:"distfiles_cache,omitempty"`
	// Validate is the staged-bump validation policy. It is nested
	// here rather than at the top level because everything it governs happens
	// during an autoupdate.
	Validate ValidateConfig `yaml:"validate,omitempty"`
	// Review is the budget one `overlay compare` divergence review runs
	// under. It is nested here rather than in a top-level `compare:`
	// block — where the name would fit better — because a top-level block has
	// to be mirrored into probeConfig by hand and a nested one inherits that
	// mirror for free. ReviewConfig carries the whole of that reasoning.
	Review ReviewConfig `yaml:"review,omitempty"`
	// Vendor governs the Go vendor-tarball step: which distfile hosts the
	// applier may regenerate a missing vendor tarball for, and the command that
	// publishes one.
	Vendor VendorConfig `yaml:"vendor,omitempty"`
	// Proof governs how long a proof taken by `--check --llm` lets an apply
	// publish the bump it proved.
	Proof ProofConfig `yaml:"proof,omitempty"`
	// Build says where the build gates run.
	Build BuildConfig `yaml:"build,omitempty"`
	// Manifest bounds the `pkgdev manifest` runs that download distfiles.
	Manifest ManifestConfig `yaml:"manifest,omitempty"`
	// QA bounds the pkgcheck scans of the QA gate.
	QA QAConfig `yaml:"qa,omitempty"`
}

// QAConfig is the autoupdate.qa block.
type QAConfig struct {
	// Concurrency is how many pkgcheck scans one batch (`--apply all`, a
	// `--check --llm` validation) runs at once, the manifest coverage scan
	// included. Unset means validate.DefaultQAConcurrency (2). A pointer, so
	// an explicit 0 is told apart from an unset key and refused by Validate.
	Concurrency *strictInt `yaml:"concurrency,omitempty"`
}

// strictInt is an int that only a YAML integer decodes into: the decoder
// otherwise turns 1.5 into 1 without a word.
type strictInt int

// UnmarshalYAML refuses any node but an integer scalar.
func (s *strictInt) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode || n.ShortTag() != "!!int" {
		return fmt.Errorf("line %d: %w: %q is not an integer", n.Line, errBadQAConcurrency, n.Value)
	}
	var v int
	if err := n.Decode(&v); err != nil {
		return fmt.Errorf("line %d: %w: %w", n.Line, errBadQAConcurrency, err)
	}
	*s = strictInt(v)
	return nil
}

// errBadQAConcurrency reports an autoupdate.qa.concurrency below 1.
var errBadQAConcurrency = errors.New("autoupdate.qa.concurrency must be an integer of at least 1")

// Validate refuses an autoupdate.qa.concurrency below 1: no scan could ever
// start, and every QA gate of the batch would wait until the run is cancelled.
func (q QAConfig) Validate() error {
	if q.Concurrency != nil && *q.Concurrency < 1 {
		return fmt.Errorf("%w: got %d; unset the key for the default of 2", errBadQAConcurrency, int(*q.Concurrency))
	}
	return nil
}

// GetConcurrency returns autoupdate.qa.concurrency, or 0 when it is unset so
// the caller keeps its own default.
func (q QAConfig) GetConcurrency() int {
	if q.Concurrency == nil {
		return 0
	}
	return int(*q.Concurrency)
}

// ManifestConfig is the autoupdate.manifest block. Every field is optional;
// unset or non-positive means the default the autoupdate package documents.
type ManifestConfig struct {
	// Concurrency is how many manifest runs may download at once, whatever
	// --concurrency is. --manifest-concurrency overrides it for one run.
	Concurrency int `yaml:"concurrency,omitempty"`
	// StallTimeout stops a run that shows no download progress for this many
	// SECONDS — the unit of http_timeout and validate.timeout.
	StallTimeout int `yaml:"stall_timeout,omitempty"`
	// Timeout is the absolute ceiling of one run, in seconds.
	Timeout int `yaml:"timeout,omitempty"`
	// FetchJobs is how many distfiles of one package are downloaded at once
	// before pkgdev manifest runs.
	FetchJobs int `yaml:"fetch_jobs,omitempty"`
}

// BuildConfig is the autoupdate.build block.
type BuildConfig struct {
	// Backend is where the build gates run: "host" (the default), "container"
	// or "vm". --build-backend overrides it for one run.
	Backend string `yaml:"backend,omitempty"`
	// Container configures the container backend.
	Container BuildContainerConfig `yaml:"container,omitempty"`
	// VM configures the vm backend.
	VM BuildVMConfig `yaml:"vm,omitempty"`
	// Budget caps how deep a bump is built: a package whose average build on
	// this host is above it, or which has no build history, is taken no
	// further than configure. A Go duration ("45m", "2h"); unset is no budget.
	// --build-budget overrides it for one run.
	Budget string `yaml:"budget,omitempty"`
	// Concurrency is how many packages of one batch (`--apply all`, a
	// `--check --llm` validation) may run their build gates at once. Unset or
	// below 1 means autoupdate.DefaultApplyBuildConcurrency (1): a build owns
	// the machine, while downloads and manifests overlap around it.
	Concurrency int `yaml:"concurrency,omitempty"`
}

// BuildVMConfig is the autoupdate.build.vm block.
type BuildVMConfig struct {
	// ISO is the Bentoo ISO the build VM boots; unset, Shidashi boots its
	// newest minimal ISO.
	ISO string `yaml:"iso,omitempty"`
	// Shidashi is the shidashi binary; unset, the one on PATH.
	Shidashi string `yaml:"shidashi,omitempty"`
	// Worker is the paired Shidashi build worker the VM runs on
	// (`vm start --dev --worker`); unset, Shidashi decides: this host, or the
	// worker SHIDASHI_DEV_WORKER names.
	Worker string `yaml:"worker,omitempty"`
}

// BuildContainerConfig is the autoupdate.build.container block.
type BuildContainerConfig struct {
	// Image is an image already loaded in Podman or Docker; bentoolkit never
	// pulls or imports one.
	Image string `yaml:"image,omitempty"`
	// Runtime is "podman" or "docker"; unset picks Podman, then Docker.
	Runtime string `yaml:"runtime,omitempty"`
	// CPUs caps each build container (`run --cpus`), such as "8"; unset is
	// uncapped. The container sees none of this host's MAKEOPTS, so this is
	// the only knob that holds a build to a host's CPU budget.
	CPUs string `yaml:"cpus,omitempty"`
	// Memory caps each build container (`run --memory`), such as "16g";
	// unset is uncapped.
	Memory string `yaml:"memory,omitempty"`
}

// GetBuildBackend returns autoupdate.build.backend with surrounding
// whitespace removed, or "" when it is unset.
func (c *AutoupdateConfig) GetBuildBackend() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.Build.Backend)
}

// ProofConfig is the autoupdate.proof block.
type ProofConfig struct {
	// MaxAgeDays is how many days a proof stays valid; an older one must be
	// taken again. Unset or non-positive means DefaultProofMaxAgeDays.
	MaxAgeDays int `yaml:"max_age_days,omitempty"`
}

// DefaultProofMaxAgeDays is how long a proof stays valid when
// autoupdate.proof.max_age_days is unset: long enough for a weekly check then
// apply, short enough that ::gentoo has not moved far under it.
const DefaultProofMaxAgeDays = 7

// GetProofMaxAge returns autoupdate.proof.max_age_days as a duration.
func (c *AutoupdateConfig) GetProofMaxAge() time.Duration {
	days := DefaultProofMaxAgeDays
	if c != nil && c.Proof.MaxAgeDays > 0 {
		days = c.Proof.MaxAgeDays
	}
	return time.Duration(days) * 24 * time.Hour
}

// DefaultVendorHost is the distfiles host the overlay serves its Go vendor
// tarballs from; it is the host list when autoupdate.vendor.hosts is absent.
const DefaultVendorHost = "distfiles.obentoo.org"

// errBadUploadCommand marks an upload_command element the loader refuses.
var errBadUploadCommand = errors.New("upload command element is invalid")

// uploadPlaceholder matches one {...} token inside an upload_command element.
var uploadPlaceholder = regexp.MustCompile(`\{[^}]*\}`)

// VendorConfig is the autoupdate.vendor block.
type VendorConfig struct {
	// Hosts lists the distfile hosts whose vendor tarballs the applier owns.
	// A configured list replaces the default rather than extending it, so the
	// default host can be taken out.
	Hosts []string `yaml:"hosts,omitempty"`
	// UploadCommand is the argv that publishes a generated tarball, run without
	// a shell. {path} is replaced by the tarball's absolute path and {file} by
	// its file name; no other placeholder exists. Unset means never upload.
	UploadCommand []string `yaml:"upload_command,omitempty"`
}

// EffectiveHosts returns the configured hosts lower-cased, or the default host
// when none is configured.
func (v VendorConfig) EffectiveHosts() []string {
	if len(v.Hosts) == 0 {
		return []string{DefaultVendorHost}
	}
	hosts := make([]string, 0, len(v.Hosts))
	for _, h := range v.Hosts {
		hosts = append(hosts, strings.ToLower(h))
	}
	return hosts
}

// Validate refuses an upload command whose first element is empty or whose
// elements carry a placeholder other than {path} and {file}. The error names
// the key and the offending element's index.
func (v VendorConfig) Validate() error {
	for i, elem := range v.UploadCommand {
		if i == 0 && elem == "" {
			return fmt.Errorf("autoupdate.vendor.upload_command[%d]: %w: the first element must name a program", i, errBadUploadCommand)
		}
		for _, tok := range uploadPlaceholder.FindAllString(elem, -1) {
			if tok != "{path}" && tok != "{file}" {
				return fmt.Errorf("autoupdate.vendor.upload_command[%d]: %w: unknown placeholder %q (only {path} and {file} exist)", i, errBadUploadCommand, tok)
			}
		}
	}
	return nil
}

// ValidateConfig is the staged-bump validation policy: how much of a bump is
// checked before publishing, and on whose stated authority a package gets less.
//
// It lives here, not in the overlay's packages.toml, where a key ahead of the
// installed binary silently disables its record; here a typo is a stderr line
// from the strict re-decode in LoadFrom and the run continues.
//
// Every default comes from a getter, never a struct literal, so an absent
// block, a half-written block and a nil pointer all resolve to:
//
//	depths.revision    options     depths.series     configure
//	depths.patch       options     depths.major      configure
//	require_isolation  false       require_proof     false
//	review             false       fix_on_failure    false
//	timeout            3600 (seconds)
//
// `compile` is never a default (only --depth/--compile or a reasoned override):
// validating everything at compile depth does not become expensive, it becomes
// ignored.
type ValidateConfig struct {
	// Depths is the per-class depth table, keyed by the bump classes
	// internal/autoupdate/validate.Classify produces. A class left unset
	// answers its documented default, never the empty string.
	Depths ValidateDepths `yaml:"depths,omitempty"`
	// RequireIsolation makes a compile gate SKIP rather than run unisolated,
	// so a pass never claims a fidelity it did not have. It defaults to false
	// because `unshare --net` is denied on ordinary hosts, and a default of
	// true would turn every build gate into a SKIPPED (the --require-isolation
	// default, unchanged now that it has a key).
	RequireIsolation bool `yaml:"require_isolation,omitempty"`
	// RequireProof refuses to publish a bump whose validation could not reach
	// the depth policy asked for. It defaults to false: an ordinary
	// workstation rarely holds every build dependency, so a default of true
	// would refuse most bumps for a reason that says nothing about them.
	// The unreached depth is reported either way.
	RequireProof bool `yaml:"require_proof,omitempty"`
	// Review and FixOnFailure are the two LLM capabilities, and they are
	// TRI-STATE on purpose. The capabilities are enabled by --llm; this
	// configuration can only SUBTRACT from that flag, never add to it.
	// A plain bool cannot express "leave it to the flag" and
	// "switch this one back off" as different things, so an unset key stays
	// nil and only an explicit `review: false` disables. GetReview reports the
	// configured value alone (false unless the file says true); the flag layer
	// combines the two through ReviewDisabled.
	Review *bool `yaml:"review,omitempty"`
	// FixOnFailure is the build fixer, tri-state for the same reason as
	// Review above.
	FixOnFailure *bool `yaml:"fix_on_failure,omitempty"`
	// Timeout bounds a single agent run, in SECONDS — the same unit and shape
	// as cache_ttl and http_timeout above, because YAML has no duration
	// literal and an int of seconds is what this file already speaks. It is
	// read by the reviewer and by the build fixer: an agent with no deadline
	// hangs an unattended sweep. Unset or non-positive means the default.
	Timeout int `yaml:"timeout,omitempty"`
	// Packages holds per-package overrides, keyed by category/name. An
	// override supplies the depth to use and the reason it is used; an
	// override with no reason is reported invalid, naming the package,
	// because an override is the one input that can quietly reduce how much a
	// bump is checked.
	//
	// The packages nobody wants to build from source ship AS ORDINARY ENTRIES
	// in this map (see DefaultPackageOverrides), not as a hardcoded tier list,
	// so the reason rules reach them exactly as they reach anything an
	// operator writes — and so the report that says why a bump was not
	// validated can quote their reason like any other.
	Packages map[string]ValidatePackageOverride `yaml:"packages,omitempty"`
}

// ValidateDepths is the per-class depth table under `autoupdate.validate.depths`.
//
// Each value is a rung spelled exactly as
// internal/autoupdate/validate.ParseDepth accepts it: none, options, patches,
// configure, compile, install — shallowest first, each including every rung
// before it. This package does not validate them; ParseDepth is the validator,
// and the import runs the other way.
//
// It is a struct and not a map[string]string so that a mistyped CLASS name
// ("revison:") is caught by the strict re-decode in LoadFrom and reported on
// stderr. A map would accept the typo silently and the class it was meant for
// would quietly keep its default — which is the packages.toml failure mode this
// block exists to avoid.
type ValidateDepths struct {
	Revision string `yaml:"revision,omitempty"`
	Patch    string `yaml:"patch,omitempty"`
	Series   string `yaml:"series,omitempty"`
	Major    string `yaml:"major,omitempty"`
}

// ValidatePackageOverride is one entry of autoupdate.validate.packages: the
// depth to use for this package and the reason for using it.
//
// Both fields are reported beside the outcome, so a bump validated at a
// shallower depth than its class calls for can always say on whose
// authority.
type ValidatePackageOverride struct {
	// Depth is a rung of the validation ladder, spelled exactly as
	// internal/autoupdate/validate.ParseDepth accepts it: none, options,
	// patches, configure, compile, install. It is stored and reported verbatim
	// — this package deliberately neither trims nor case-folds it, because
	// ParseDepth does not either, and a config layer that silently repaired
	// " Compile " would make the name in the file and the name in the report two
	// different strings.
	Depth string `yaml:"depth"`
	// Reason is why this package departs from its class depth. It is required:
	// see OverrideErrors.
	Reason string `yaml:"reason"`
}

// ReviewConfig is the `autoupdate.review` block: the budget one `overlay
// compare` divergence review runs under.
//
// It is not autoupdate.validate.review, the tri-state bool deciding WHETHER
// staged-bump validation asks a model at all; this block decides HOW LONG one
// review may take before it is cut off. Neither reads the other.
//
// It is not a top-level `compare:` block because probeConfig lists Config's
// top-level keys by hand, and a block missing there makes every command print
// "field <key> not found in type config.probeConfig" on stderr; probeConfig
// reuses AutoupdateConfig verbatim, so a nested key inherits the mirror. It is
// not under autoupdate.llm because the compare path deliberately ignores that
// block (cmd/bentoo's reviewLLMConfig), so a budget there would go unread.
//
// The default comes from a getter, never a struct literal, so an absent block,
// a half-written block and a nil pointer all resolve to:
//
//	timeout    DefaultReviewTimeout (seconds)
type ReviewConfig struct {
	// Timeout bounds one review invocation, in SECONDS — the same unit and
	// shape as cache_ttl, http_timeout and autoupdate.validate.timeout, because
	// YAML has no duration literal and an int of seconds is what this file
	// already speaks. Unset, zero or negative means the default: a budget of
	// zero seconds would kill every review the instant it started, which is
	// the failure this key exists to bound and not a way to configure it.
	Timeout int `yaml:"timeout,omitempty"`
}

// LLMConfig holds LLM provider configuration for autoupdate
type LLMConfig struct {
	Provider     string  `yaml:"provider"`                 // LLM provider name (e.g., "claude")
	APIKeyEnv    string  `yaml:"api_key_env"`              // Environment variable name for API key
	Model        string  `yaml:"model"`                    // Model name to use
	Bare         string  `yaml:"bare,omitempty"`           // CLI bare-mode selector: "auto" (default), "true", or "false"
	MaxBudgetUSD float64 `yaml:"max_budget_usd,omitempty"` // Optional spend cap passed to the CLI provider via --max-budget-usd
	// Kyomei hands the Claude account every spawned `claude` agent uses —
	// autoupdate's and `overlay compare`'s reviews alike — to the kyomei
	// keyring. Off by default.
	Kyomei KyomeiConfig `yaml:"kyomei,omitempty"`
}

// KyomeiConfig is the `autoupdate.llm.kyomei` block. When Enabled, bentoo asks
// kyomei to deliver an account into a Claude Code configuration directory of
// its own and starts every agent there; kyomei's timer then renews that login
// and, past a threshold, moves it to the account with the most quota left.
type KyomeiConfig struct {
	Enabled bool `yaml:"enabled,omitempty"`
	// Account is the kyomei REF (number, alias or team slot). Empty keeps the
	// directory's current account, else kyomei's active one.
	Account string `yaml:"account,omitempty"`
	// ConfigDir is the directory kyomei serves. Empty means
	// $XDG_DATA_HOME/bentoo/claude.
	ConfigDir string `yaml:"config_dir,omitempty"`
	// FiveHour and Weekly are the swap thresholds in percent; zero sets none.
	FiveHour int `yaml:"five_hour,omitempty"`
	Weekly   int `yaml:"weekly,omitempty"`
}

// SearchConfig holds search provider configuration for autoupdate
type SearchConfig struct {
	Provider  string `yaml:"provider"`    // Search provider name (e.g., "perplexity")
	APIKeyEnv string `yaml:"api_key_env"` // Environment variable name for API key
}

// ConfigPaths returns all possible config file paths in priority order
// 1. ~/.config/bentoo/config.yaml (XDG standard - priority)
// 2. ~/.bentoo/config.yaml (legacy fallback)
func ConfigPaths() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}

	// Check XDG_CONFIG_HOME first, fallback to ~/.config
	xdgConfig := os.Getenv("XDG_CONFIG_HOME")
	if xdgConfig == "" {
		xdgConfig = filepath.Join(home, ".config")
	}

	return []string{
		filepath.Join(xdgConfig, "bentoo", "config.yaml"),
		filepath.Join(home, ".bentoo", "config.yaml"),
	}, nil
}

// AutoupdateDir is where `overlay autoupdate` and `overlay analyze` keep their
// state: the pending list, the version cache, retained logs and staged trees.
// It sits beside config.yaml and follows the same rule — $XDG_CONFIG_HOME,
// else ~/.config — so a temporary XDG_CONFIG_HOME that points a run at another
// overlay also keeps that run's state away from the real one. It used to be
// hard-coded under $HOME, and a scratch run's pending entries landed in the
// user's live pending.json.
func AutoupdateDir() (string, error) {
	paths, err := ConfigPaths()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(paths[0]), "autoupdate"), nil
}

// DefaultConfigPath returns the default config file path (XDG standard)
func DefaultConfigPath() (string, error) {
	paths, err := ConfigPaths()
	if err != nil {
		return "", err
	}
	return paths[0], nil
}

// FindConfigPath returns the first existing config file path
// Returns the default path if no config file exists yet
func FindConfigPath() (string, error) {
	paths, err := ConfigPaths()
	if err != nil {
		return "", err
	}

	// Return first existing config file
	for _, path := range paths {
		if _, err := os.Stat(path); err == nil {
			return path, nil
		}
	}

	// No config exists, return default (XDG) path for creation
	return paths[0], nil
}

// Load reads configuration from the first available config file
// Priority: ~/.config/bentoo/config.yaml > ~/.bentoo/config.yaml
func Load() (*Config, error) {
	configPath, err := FindConfigPath()
	if err != nil {
		return nil, err
	}
	return LoadFrom(configPath)
}

// legacyRepo mirrors a repositories.* entry for the STRICT probe only. It
// retains the removed `token` key so the strict decode does not flag it as
// unknown; the migration diagnostic reports it with an actionable message
// instead. The other fields mirror RepoConfig so a real entry decodes cleanly.
type legacyRepo struct {
	Provider string `yaml:"provider"`
	URL      string `yaml:"url"`
	Path     string `yaml:"path"`
	Token    string `yaml:"token"`
	Branch   string `yaml:"branch"`
}

// probeConfig is the STRICT re-decode target. It deliberately does NOT inline
// Config: Config already carries a `repositories` field, and inlining it beside
// probeConfig's own legacyRepo `repositories` map makes go-yaml panic with
// "duplicated key 'repositories' in struct" (yaml.v3 re-panics that error out of
// Decode, which would crash LoadFrom). So Config's top-level keys are listed
// explicitly here, reusing Config's own sub-types so the strict decode stays
// exactly as strict as a Config decode. Two removed-but-retained keys —
// github.token and repositories.*.token — are kept so the strict decode does not
// report them as unknown; the migration diagnostic reports each with an
// actionable message instead.
//
// THE LIST BEING EXPLICIT MAKES IT A MAINTENANCE OBLIGATION: a new top-level
// key added to Config must be mirrored here, or every config file that uses the
// new key draws "field <key> not found in type config.probeConfig" on stderr on
// every command — the unknown-key warning, fired at a correct key. No test
// catches it, because LoadFrom prints the warning and loads the value anyway.
type probeConfig struct {
	Overlay      OverlayConfig         `yaml:"overlay"`
	Git          GitConfig             `yaml:"git"`
	Autoupdate   AutoupdateConfig      `yaml:"autoupdate,omitempty"`
	Repositories map[string]legacyRepo `yaml:"repositories,omitempty"`
	UI           UIConfig              `yaml:"ui,omitempty"`
	Notice       NoticeConfig          `yaml:"notice,omitempty"`
	Tray         TrayConfig            `yaml:"tray,omitempty"`
	GitHub       struct {
		Token string `yaml:"token"`
	} `yaml:"github"`
}

// repoTokenEnvName derives the environment variable that now supplies a custom
// repository's auth token: BENTOO_REPO_<NAME>_TOKEN, with NAME upper-cased and
// every rune outside [A-Z0-9] replaced by '_'. This mirrors the resolver's
// convention (duplicated with cmd/bentoo's repoTokenName in a different
// package, which is acceptable for this small normalization).
func repoTokenEnvName(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteRune('_')
		}
	}
	return "BENTOO_REPO_" + b.String() + "_TOKEN"
}

// secretDestination renders the "where this value belongs now" clause of a
// migration warning for the given env-var name.
//
// It resolves the target through secrets.UserPath rather than secrets.Paths()[0].
// Paths mirrors the resolution ORDER, so index 0 is the user-scope file only when
// one exists; with $HOME unresolvable the chain drops that entry and index 0
// becomes the root-owned /etc/bentoo/secrets, making the warning tell an
// unprivileged user to write a secret into a 0600 file they cannot open. Paths()
// is never empty, so that misdirection is silent (F-H). With no user-scope path
// the env var is named on its own instead.
func secretDestination(envName string) string {
	if path, ok := secrets.UserPath(); ok {
		return fmt.Sprintf("Move it to %s as `%s=<value>` (chmod 600)", path, envName)
	}
	return fmt.Sprintf("Set `%s=<value>` in the environment", envName)
}

// LoadFrom reads configuration from a specific file path
func LoadFrom(path string) (*Config, error) {
	data, err := os.ReadFile(path) //nolint:gosec // G304: path is the user's own config file (FindConfigPath: XDG or ~/.bentoo)
	if err != nil {
		if os.IsNotExist(err) {
			// Create default config
			cfg := &Config{
				Overlay: OverlayConfig{
					Path:   "",
					Remote: "origin",
				},
				Git: GitConfig{},
			}
			if saveErr := cfg.SaveTo(path); saveErr != nil {
				return nil, saveErr
			}
			// After the save, so the file this creates stays as small as it is
			// today while the returned config still carries the shipped
			// validation overrides: a host with no config.yaml must not be the
			// one host where an unattended sweep picks a build depth for
			// chromium.
			cfg.Autoupdate.Validate.normalize()
			return cfg, nil
		}
		return nil, err
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, err
	}

	// yaml.v3 silently drops keys that map to no struct field — e.g. a token
	// placed under `overlay:` (which has no `token` field) vanishes without a
	// trace. A strict re-decode surfaces such genuine typos as a warning to
	// stderr; it never blocks loading, so the lenient cfg above stays
	// authoritative. The decode target is probeConfig (not Config) so the
	// removed legacy `github.token` key is NOT reported here as unknown — the
	// migration diagnostic below reports it with an actionable message instead.
	var probe probeConfig
	pd := yaml.NewDecoder(bytes.NewReader(data))
	pd.KnownFields(true)
	if perr := pd.Decode(&probe); perr != nil {
		fmt.Fprintf(os.Stderr, "warning: %s: %v\n", path, perr)
	}
	// tray.monitors is a raw yaml.Node, which the strict decode accepts whole
	// without looking inside; its unknown keys are reported here instead.
	for _, unknown := range cfg.Tray.unknownMonitorKeys() {
		fmt.Fprintf(os.Stderr, "warning: %s: %s\n", path, unknown)
	}

	// Migration diagnostics: a config still carrying a secret that this
	// release no longer reads gets exactly one actionable warning per key,
	// emitted here in LoadFrom so it always precedes any later SaveTo that would
	// silently drop the key. The secret VALUE is never printed.
	if probe.GitHub.Token != "" {
		fmt.Fprintf(os.Stderr,
			"warning: %s: `github.token` is no longer read. %s, then delete the key. Until then, GitHub requests are unauthenticated.\n",
			path, secretDestination("GITHUB_TOKEN"))
	}
	// repositories.*.token is detected on the strict probe (probe.Repositories,
	// whose legacyRepo retains the removed `token` key) rather than on cfg, which
	// no longer carries a per-repo token field.
	for name, repo := range probe.Repositories {
		if repo.Token != "" {
			fmt.Fprintf(os.Stderr,
				"warning: %s: `repositories.%s.token` is no longer read. %s, then delete the key.\n",
				path, name, secretDestination(repoTokenEnvName(name)))
		}
	}

	cfg.Autoupdate.LLM.normalize()
	cfg.Autoupdate.Validate.normalize()

	// The hard refusals in an otherwise lenient loader. upload_command
	// drives a remote write, so a typo in it must stop the run instead of
	// becoming an argument the upload program receives verbatim.
	if err := cfg.Autoupdate.Vendor.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	// A QA concurrency below 1 would leave every QA gate waiting for a slot
	// that never frees, so it is refused here rather than at the first scan.
	if err := cfg.Autoupdate.QA.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}

	return &cfg, nil
}

// normalize fills in defaults and coerces invalid values for the LLM config.
//
// The `bare` field accepts only "auto", "true", or "false". An unset value
// resolves to "auto". Any other value is leniently coerced to "auto" rather
// than rejected: this project treats config normalization as best-effort and
// never hard-errors on a stray value here, keeping a typo from aborting a
// whole autoupdate run (a downstream feature, the bare-mode flag, can still
// surface a clearer signal if needed).
func (c *LLMConfig) normalize() {
	switch c.Bare {
	case "auto", "true", "false":
		// Valid value — preserve verbatim.
	default:
		// Empty or unrecognized — default/coerce to "auto" (lenient).
		c.Bare = "auto"
	}
}

// Save writes configuration to the default config file
func (c *Config) Save() error {
	configPath, err := DefaultConfigPath()
	if err != nil {
		return err
	}
	return c.SaveTo(configPath)
}

// SaveTo writes configuration to a specific file path
func (c *Config) SaveTo(path string) error {
	// Ensure directory exists
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}

	// The raw monitors node may hold aliases whose anchors live in typed
	// fields, which Marshal re-emits without their anchor; a copy with every
	// alias resolved keeps the saved file loadable.
	out := *c
	monitors, err := resolvedCopy(&c.Tray.Monitors)
	if err != nil {
		return fmt.Errorf("saving %s: %w", path, err)
	}
	out.Tray.Monitors = monitors
	data, err := yaml.Marshal(&out)
	if err != nil {
		return err
	}

	return os.WriteFile(path, data, 0600)
}

// GetOverlayPath returns the validated overlay path
func (c *Config) GetOverlayPath() (string, error) {
	return c.getOverlayPathWithValidation(true)
}

// GetOverlayPathNoValidation returns the overlay path without structure validation.
// Use this when you need the path but don't require a valid overlay structure
// (e.g., for overlay init command).
func (c *Config) GetOverlayPathNoValidation() (string, error) {
	return c.getOverlayPathWithValidation(false)
}

// getOverlayPathWithValidation returns the overlay path with optional structure validation
func (c *Config) getOverlayPathWithValidation(validate bool) (string, error) {
	if c.Overlay.Path == "" {
		return "", ErrOverlayPathNotSet
	}

	// Expand home directory if needed
	path := c.Overlay.Path
	if len(path) > 0 && path[0] == '~' {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, path[1:])
	}
	// Every consumer receives the canonical spelling: a trailing slash in the
	// config made llm.CheckAgentDir refuse the path and so every --repair
	// session, and two spellings of one overlay compare unequal.
	path = filepath.Clean(path)

	// Check if path exists
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", ErrOverlayPathNotFound
		}
		return "", err
	}

	if !info.IsDir() {
		return "", ErrOverlayPathNotFound
	}

	// Validate overlay structure if requested
	if validate {
		result := ValidateOverlayStructure(path)
		if !result.Valid {
			return "", &OverlayValidationError{
				Path:   path,
				Errors: result.Errors,
			}
		}
	}

	return path, nil
}

// GetNoticeSitePath returns notice.site_path with a leading `~/` expanded to
// the home directory, or "" when the key is unset. Only a leading
// `~/` is expanded: `~other/` names another user's home and a tilde anywhere
// else is an ordinary character, so both are returned unchanged.
func (c *Config) GetNoticeSitePath() (string, error) {
	path := c.Notice.SitePath
	rest, ok := strings.CutPrefix(path, "~/")
	if !ok {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("expanding notice.site_path %q: %w", path, err)
	}
	return filepath.Join(home, rest), nil
}

// GetGitUser returns the git user name and email.
// It first tries to read from ~/.gitconfig, then falls back to bentoo config.
func (c *Config) GetGitUser() (user, email string, err error) {
	// Try to read from ~/.gitconfig first
	gitconfigPath, err := defaultGitconfigPath()
	if err == nil {
		user, email, err = parseGitconfig(gitconfigPath)
		if err == nil && user != "" && email != "" {
			return user, email, nil
		}
	}

	// Fall back to bentoo config
	if c.Git.User != "" && c.Git.Email != "" {
		return c.Git.User, c.Git.Email, nil
	}

	// Neither source has complete user info
	return "", "", ErrGitUserNotConfigured
}

// defaultGitconfigPath returns the default gitconfig file path
func defaultGitconfigPath() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".gitconfig"), nil
}

// parseGitconfig reads user.name and user.email from a gitconfig file.
// The gitconfig file uses INI format.
func parseGitconfig(path string) (user, email string, err error) {
	file, err := os.Open(path) //nolint:gosec // G304: path is the user's ~/.gitconfig (defaultGitconfigPath)
	if err != nil {
		return "", "", err
	}
	defer file.Close() //nolint:errcheck // read-only handle: a failed close cannot lose data

	return ParseGitconfigContent(file)
}

// ParseGitconfigContent parses gitconfig content from an io.Reader.
// Exported for testing purposes.
func ParseGitconfigContent(r interface{ Read([]byte) (int, error) }) (user, email string, err error) {
	scanner := bufio.NewScanner(r)
	inUserSection := false

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())

		// Skip empty lines and comments
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}

		// Check for section header
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section := strings.ToLower(strings.Trim(line, "[]"))
			inUserSection = section == "user"
			continue
		}

		// Parse key-value pairs in user section
		if inUserSection {
			parts := strings.SplitN(line, "=", 2)
			if len(parts) != 2 {
				continue
			}
			key := strings.TrimSpace(strings.ToLower(parts[0]))
			value := strings.TrimSpace(parts[1])

			switch key {
			case "name":
				user = value
			case "email":
				email = value
			}
		}
	}

	if err := scanner.Err(); err != nil {
		return "", "", err
	}

	return user, email, nil
}

// OverlayValidationResult contains overlay validation results
type OverlayValidationResult struct {
	Valid    bool     // True if overlay structure is valid
	Errors   []string // Critical issues that prevent operation
	Warnings []string // Non-critical issues
}

// OverlayValidationError represents an overlay validation failure
type OverlayValidationError struct {
	Path   string
	Errors []string
}

func (e *OverlayValidationError) Error() string {
	msg := "overlay validation failed for " + e.Path + ":"
	for _, err := range e.Errors {
		msg += "\n  - " + err
	}
	msg += "\n\nSuggestion: run 'bentoo overlay init' or check the overlay path configuration"
	return msg
}

// ValidateOverlayStructure checks if a path is a valid Gentoo overlay.
// A valid overlay must have:
// - profiles/ directory
// - metadata/ directory
func ValidateOverlayStructure(path string) *OverlayValidationResult {
	result := &OverlayValidationResult{
		Valid:    true,
		Errors:   []string{},
		Warnings: []string{},
	}

	// Check for profiles/ directory
	profilesPath := filepath.Join(path, "profiles")
	if _, err := os.Stat(profilesPath); os.IsNotExist(err) {
		result.Valid = false
		result.Errors = append(result.Errors, "missing profiles/ directory")
	}

	// Check for metadata/ directory
	metadataPath := filepath.Join(path, "metadata")
	if _, err := os.Stat(metadataPath); os.IsNotExist(err) {
		result.Valid = false
		result.Errors = append(result.Errors, "missing metadata/ directory")
	}

	return result
}

// DefaultCacheTTL is the default cache TTL in seconds (1 hour)
const DefaultCacheTTL = 3600

// GetCacheTTL returns the cache TTL in seconds, using the default if not configured.
func (c *AutoupdateConfig) GetCacheTTL() int {
	if c.CacheTTL <= 0 {
		return DefaultCacheTTL
	}
	return c.CacheTTL
}

// DefaultHTTPTimeout is the default per-request HTTP timeout in seconds.
const DefaultHTTPTimeout = 30

// GetHTTPTimeout returns the per-request HTTP timeout in seconds, using the
// default when unset or non-positive. This is the cap on a single outbound
// attempt; the autoupdate checker derives the overall per-operation budget from
// it so the retry attempts fit within the deadline.
func (c *AutoupdateConfig) GetHTTPTimeout() int {
	if c.HTTPTimeout <= 0 {
		return DefaultHTTPTimeout
	}
	return c.HTTPTimeout
}

// GetDistdir returns autoupdate.distdir with surrounding whitespace removed, or
// "" when the key is unset.
//
// Whitespace is stripped rather than preserved because this value becomes a
// DIRECTORY that distfiles are downloaded into: " /var/cache/distfiles" is a
// typo in a hand-edited YAML file, not a request for a directory whose name
// begins with a space. "" is returned unchanged and means "not configured" —
// the caller then falls through to the next rung of the precedence, never to a
// path this function invented.
func (c *AutoupdateConfig) GetDistdir() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.Distdir)
}

// GetDistfilesCache returns autoupdate.distfiles_cache with surrounding
// whitespace removed, or "" when the key is unset.
//
// Unlike GetCacheTTL and GetHTTPTimeout this deliberately does NOT substitute a
// default: the flag layer owns that decision, because there the difference
// between "unset" and "set to the empty string" is observable (pflag's Changed)
// and the empty string is the documented way to DISABLE the cache. Answering
// with a default here would make a config file unable to express anything the
// flag can.
func (c *AutoupdateConfig) GetDistfilesCache() string {
	if c == nil {
		return ""
	}
	return strings.TrimSpace(c.DistfilesCache)
}

// The default depth for each bump class. revision and patch are the
// cheap, frequent bumps and stop at the static gate; series and major cross a
// boundary upstream chose to mark, so they earn a configure. No class defaults
// to compile — see ValidateConfig's doc comment.
//
// THEY DID NOT MOVE WHEN THE INSTALL RUNG WAS ADDED, and that is a decision
// rather than an omission. Adding a rung is a capability; promoting
// a default is a cost decision belonging to whoever pays for the hours, and an
// operator who upgrades the binary without reading the changelog must find
// yesterday's sweep costing what it cost yesterday. `install` is reached by
// --depth=install or by an explicit key here, never by default.
const (
	DefaultDepthRevision = "patches"
	DefaultDepthPatch    = "patches"
	DefaultDepthSeries   = "configure"
	DefaultDepthMajor    = "configure"
)

// DefaultValidateTimeout is the default per-agent budget in seconds (1 hour),
// bounding the reviewer and the build fixer.
const DefaultValidateTimeout = 3600

// GetDepthForClass returns the configured depth for a bump class, falling back
// to that class's documented default.
//
// It NEVER returns the empty string, for any input: the resolver downstream
// always has a depth to work with, and an unrecognized class is answered as the
// riskiest known one (major) rather than as "no validation", because failing to
// classify a bump is not evidence that the bump is small.
//
// The class name is matched case-insensitively and trimmed — it is a lookup key
// this package chooses, not a value it reports. The configured VALUE is
// returned verbatim, so a typo in a depth name reaches validate.ParseDepth and
// is rejected there by name instead of being silently repaired here.
func (c *ValidateConfig) GetDepthForClass(class string) string {
	depths := c.depths()

	switch strings.ToLower(strings.TrimSpace(class)) {
	case "revision":
		return depthOrDefault(depths.Revision, DefaultDepthRevision)
	case "patch":
		return depthOrDefault(depths.Patch, DefaultDepthPatch)
	case "series":
		return depthOrDefault(depths.Series, DefaultDepthSeries)
	default:
		// "major" and anything unrecognized.
		return depthOrDefault(depths.Major, DefaultDepthMajor)
	}
}

// depths reads the depth table through a possibly nil receiver.
func (c *ValidateConfig) depths() ValidateDepths {
	if c == nil {
		return ValidateDepths{}
	}
	return c.Depths
}

// depthOrDefault treats an unset key and an empty value alike: both mean "not
// configured". A depth of "none" — not "" — is how a class is switched off.
func depthOrDefault(configured, fallback string) string {
	if configured == "" {
		return fallback
	}
	return configured
}

// GetRequireIsolation reports whether a compile gate must SKIP rather than run
// unisolated. False by default, and false through a nil receiver: this is the
// --require-isolation default, unchanged now that it also has a key.
func (c *ValidateConfig) GetRequireIsolation() bool {
	return c != nil && c.RequireIsolation
}

// GetRequireProof reports whether a bump whose validation could not reach the
// policy depth must be refused rather than published with the unreached depth
// named. False by default.
func (c *ValidateConfig) GetRequireProof() bool {
	return c != nil && c.RequireProof
}

// enabledExplicitly reports a tri-state key written as true. An unset key reads
// as not enabled, which is what every default in this block is.
func enabledExplicitly(v *bool) bool {
	return v != nil && *v
}

// disabledExplicitly reports a tri-state key written as false — the only way a
// config file can SUBTRACT a capability from a run started with --llm. An unset
// key is not a disabled key, which is the whole reason these two are *bool.
func disabledExplicitly(v *bool) bool {
	return v != nil && !*v
}

// GetReview reports the CONFIGURED value of the reviewer capability, which is
// false unless the file says otherwise. It is not the effective value: the
// capabilities are switched on by --llm and configuration only subtracts, so
// the flag layer combines this with ReviewDisabled.
func (c *ValidateConfig) GetReview() bool {
	return c != nil && enabledExplicitly(c.Review)
}

// ReviewDisabled reports an explicit `review: false`, which is the only way a
// config file can switch the reviewer back off for a run started with --llm.
func (c *ValidateConfig) ReviewDisabled() bool {
	return c != nil && disabledExplicitly(c.Review)
}

// GetFixOnFailure reports the CONFIGURED value of the build-fixer capability.
// See GetReview for why this is not the effective value.
func (c *ValidateConfig) GetFixOnFailure() bool {
	return c != nil && enabledExplicitly(c.FixOnFailure)
}

// FixOnFailureDisabled reports an explicit `fix_on_failure: false`. See
// ReviewDisabled.
func (c *ValidateConfig) FixOnFailureDisabled() bool {
	return c != nil && disabledExplicitly(c.FixOnFailure)
}

// GetTimeout returns the per-agent budget as a duration, defaulting to
// DefaultValidateTimeout when unset or non-positive. The stored key is an int
// of seconds; the duration is what the callers (the reviewer and the build
// fixer) actually need.
func (c *ValidateConfig) GetTimeout() time.Duration {
	if c == nil || c.Timeout <= 0 {
		return DefaultValidateTimeout * time.Second
	}
	return time.Duration(c.Timeout) * time.Second
}

// OverrideErrors reports every per-package override that is invalid, one error
// per package, in a stable (sorted) order so a diagnostic does not reshuffle
// between runs.
//
// The rule enforced here: an override must state its reason. It is
// reported, never fatal — the same treatment an unknown key gets — so one bad
// entry cannot cost the operator the rest of the file.
//
// The depth STRING is deliberately not validated here. validate.ParseDepth owns
// that vocabulary and rejects an unknown rung by name; duplicating the ladder in
// this package would put the same list in two places, and the copy would be the
// one that goes stale.
func (c *ValidateConfig) OverrideErrors() []error {
	if c == nil || len(c.Packages) == 0 {
		return nil
	}

	names := make([]string, 0, len(c.Packages))
	for name := range c.Packages {
		names = append(names, name)
	}
	sort.Strings(names)

	var errs []error
	for _, name := range names {
		if strings.TrimSpace(c.Packages[name].Reason) == "" {
			errs = append(errs, fmt.Errorf(
				"autoupdate.validate.packages.%s: %w; an override is the only input that can quietly reduce how much a bump is checked, so state why",
				name, ErrOverrideMissingReason))
		}
	}
	return errs
}

// DefaultPackageOverrides returns the per-package overrides bentoolkit ships
// with, as a fresh map the caller may keep and edit.
//
// These are the packages whose from-source build costs hours that an unattended
// sweep would otherwise spend without being asked. They are ORDINARY overrides
// carrying ordinary reasons — not a hardcoded tier list — so the reason is
// reported beside the outcome and is required, exactly as for anything an
// operator writes, and so an operator overrides one by
// writing the same package key with a depth and a reason of their own.
func DefaultPackageOverrides() map[string]ValidatePackageOverride {
	return map[string]ValidatePackageOverride{
		"www-client/chromium": {
			Depth:  "none",
			Reason: "a from-source build costs hours of machine time; the overlay carries no patches for it, so a bump is a version and a hash",
		},
		"app-office/libreoffice": {
			Depth:  "none",
			Reason: "hours of machine time for a bump the overlay does not patch",
		},
		"net-libs/webkit-gtk": {
			Depth:  "none",
			Reason: "one of the longest builds in the tree, and every reverse dependency pays for it again",
		},
		"dev-lang/ghc": {
			Depth:  "none",
			Reason: "bootstraps its own compiler, so even a configure gate pulls in the full toolchain build",
		},
	}
}

// normalize materializes the shipped per-package overrides that the loaded file
// does not already carry.
//
// Only Packages is materialized: every scalar default is answered by its getter,
// so an absent block and a nil pointer stay indistinguishable from a written
// one. A map cannot do that — Packages is read as a field by anything that
// enumerates the policy — so the shipped entries are merged in here, per key, and
// a key the operator wrote always wins whole (their entry replaces the shipped
// one; it is never patched with the shipped reason, or a reasonless override
// would inherit an excuse it never gave).
func (c *ValidateConfig) normalize() {
	if c == nil {
		return
	}
	shipped := DefaultPackageOverrides()
	if c.Packages == nil {
		c.Packages = make(map[string]ValidatePackageOverride, len(shipped))
	}
	for name, override := range shipped {
		if _, ok := c.Packages[name]; !ok {
			c.Packages[name] = override
		}
	}
}

// DefaultReviewTimeout is the default budget for one `overlay compare`
// divergence review, in seconds.
//
// This, not internal/autoupdate's DefaultClaudeCodeTimeout, governs the
// review: the client uses any positive caller budget and GetTimeout never
// returns anything else. Tune this constant, or the key that defaults to it.
//
// 300 is measured: `bentoo overlay compare --realign` over a 268-package
// overlay with the budget raised to 1800s gave 126 invocations, 122 successes,
// none reaching the deadline. The successes spread, in seconds:
//
//	min 7.4 · p50 14.3 · p90 64.8 · p95 76.6 · p99 112.0 · max 124.6
//
// The old 120s cut off the 124.6s review. 300 is 2.4x the largest success,
// headroom for a skewed long tail; it stays finite so a hung review still ends.
// It is NOT established that 300 fixes the earlier case of undeclared-
// divergence reviews all dying at the deadline: the run was mostly cheap
// realignment reviews, and the duration log does not record the package.
const DefaultReviewTimeout = 300

// GetTimeout returns the review budget as a duration, defaulting to
// DefaultReviewTimeout when unset or non-positive. The stored key is an int of
// seconds and the duration is what the caller needs; this getter is the one
// place the conversion happens.
//
// A nil receiver answers the default exactly as an absent block does: the
// config is threaded through call sites that predate this block, and a getter
// that panicked there would turn an unwritten key into a crash.
func (c *ReviewConfig) GetTimeout() time.Duration {
	if c == nil || c.Timeout <= 0 {
		return DefaultReviewTimeout * time.Second
	}
	return time.Duration(c.Timeout) * time.Second
}
