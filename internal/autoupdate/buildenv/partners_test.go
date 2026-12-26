package buildenv

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/targets"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

const (
	clc     = "dev-util/mesa_clc-27.0.0"
	common  = "gui-libs/vte-common-0.84.4"
	siblRun = "bentoolkit-staging-siblings-1-run"
)

// fakePortage is an environment whose emerge resolves one candidate the way
// Portage does: a partner is found only while the siblings repository is there
// and registered, is skipped once it is provided, and cannot be built from the
// siblings repository; a dependency newer than the image is found only in this
// host's overlay. It stops at the first dependency it does not find. Files are
// written and unpacked for real, under root.
type fakePortage struct {
	t    *testing.T
	root string
	// siblings is where this host keeps the run's candidates.
	siblings string
	// overlay is this host's overlay, unmask what it masks the candidate with.
	overlay Overlay
	unmask  []string
	// newer is a dependency published after the image was made.
	newer string
	// build and runtime are the partners the candidate needs in each phase.
	build, runtime []string
	// lacks is a dependency nobody holds; broken is one that fails to build.
	lacks, broken string
	// stale is a binary package, as category/package-version, that asks for a
	// subslot the environment no longer has; it builds from source.
	stale string
	// buildOnlyFails makes the narrower resolve fail, buildAfter the install
	// that follows the partners being provided.
	buildOnlyFails bool
	failsWithout   string
	emerges        []string
}

func (f *fakePortage) Name() string                { return "fake" }
func (f *fakePortage) Identity() string            { return "fake-image" }
func (f *fakePortage) Start(context.Context) error { return nil }
func (f *fakePortage) Stop(context.Context) error  { return nil }

func (f *fakePortage) Command(ctx context.Context, argv, _ []string, _ string) *exec.Cmd {
	f.t.Helper()
	switch argv[0] {
	case "sh", "rm":
		moved := slices.Clone(argv)
		for i, arg := range moved {
			if strings.HasPrefix(arg, "/etc/portage/") || arg == overlayDir {
				moved[i] = f.root + arg
			}
		}
		return exec.CommandContext(ctx, moved[0], moved[1:]...)
	case "tar":
		return exec.CommandContext(ctx, "tar", "-C", filepath.Join(f.root, argv[2]), "-xf", "-")
	case "emerge":
		out, code := f.emerge(argv)
		return exec.CommandContext(ctx, "sh", "-c", `printf '%s' "$1"; exit "$2"`, "sh", out, code)
	}
	return exec.CommandContext(ctx, "true")
}

// emerge answers one run and records it as "<install|pretend> [build] [with
// siblings] [with overlay] [provided=…]".
func (f *fakePortage) emerge(argv []string) (out, code string) {
	pretend, buildOnly := slices.Contains(argv, "--pretend"), slices.Contains(argv, validate.BuildOnlyDependencies)
	_, err := os.Stat(f.root + f.siblings)
	visible := f.read(reposConf(siblRun)) != "" && err == nil
	overlaid := f.read(overlayConf) != ""
	if overlaid != slices.Contains(argv, "--useoldpkg-atoms=*/*") { // emerge's own spelling
		f.t.Errorf("emerge %q: this host's overlay is registered = %v, and only then are older binaries preferred", argv, overlaid)
	}
	provided := strings.Fields(f.read(providedDir + "/bentoolkit"))

	kind := "install"
	if pretend {
		kind = "pretend"
	}
	if buildOnly {
		kind += " build"
	}
	if visible {
		kind += " with siblings"
	}
	if overlaid {
		kind += " with overlay"
	}
	if len(provided) > 0 {
		kind += " provided=" + strings.Join(provided, ",")
	}
	for _, arg := range argv {
		if list, ok := strings.CutPrefix(arg, "--usepkg-exclude="); ok { // emerge's own spelling
			kind += " excluding=" + list
		}
	}
	f.emerges = append(f.emerges, kind)

	if buildOnly && f.buildOnlyFails {
		return "emerge: error: unrecognized arguments\n", "2"
	}
	if f.newer != "" && !overlaid {
		return `emerge: there are no ebuilds to satisfy ">=` + f.newer + `".` + "\n", "1"
	}
	if f.stale != "" {
		name, _, _ := targets.SplitPF(f.stale)
		if !strings.Contains(kind, "excluding="+name) {
			return staleBinaryOutput(f.stale), "1"
		}
	}
	needs := slices.Clone(f.build)
	if !buildOnly {
		needs = append(needs, f.runtime...)
	}
	list := "[ebuild  N    ] dev-libs/published-1\n"
	for _, cpv := range needs {
		switch {
		case slices.Contains(provided, cpv):
		case !visible:
			return `emerge: there are no ebuilds to satisfy "~` + cpv + `".` + "\n", "1"
		case !pretend:
			return "!!! No Manifest for " + cpv + "\n", "1"
		default:
			list += "[ebuild  N    ] " + cpv + "\n"
		}
	}
	if f.lacks != "" {
		return `emerge: there are no ebuilds to satisfy "` + f.lacks + `".` + "\n", "1"
	}
	if !pretend && f.broken != "" {
		return ">>> Failed to emerge " + f.broken + "\n", "1"
	}
	if !pretend && len(provided) > 0 && f.failsWithout != "" {
		return ">>> Failed to emerge " + f.failsWithout + "\n", "1"
	}
	return list, "0"
}

func (f *fakePortage) read(path string) string {
	body, err := os.ReadFile(f.root + path)
	if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ENOTDIR) {
		f.t.Errorf("reading %s: %v", path, err)
	}
	return string(body)
}

// prepare readies the environment for a candidate coupled with partners, in a
// run whose siblings repository also holds an uncoupled one.
func (f *fakePortage) prepare(t *testing.T, s *Session, repo string, partners ...string) ([]string, error) {
	t.Helper()
	staged, _ := stagedFixture(t)
	f.siblings = filepath.Join(t.TempDir(), siblRun)
	if err := os.MkdirAll(f.siblings, 0o755); err != nil {
		t.Fatal(err)
	}
	cpvs := append([]string{"dev-libs/uncoupled-2"}, partners...)
	slices.Sort(cpvs)
	return s.Prepare(t.Context(), PrepareRequest{
		StagedRoot: staged, RepoName: repo, RepoSection: "[" + repo + "]\n", Atom: "=media-libs/mesa-27.0.0::" + repo,
		Partners: partners, Siblings: validate.Siblings{Root: f.siblings, CPVs: cpvs},
		Overlay: f.overlay, Unmask: f.unmask,
	})
}

func newFakePortage(t *testing.T) *fakePortage {
	t.Helper()
	return &fakePortage{t: t, root: t.TempDir()}
}

func TestPrepare_ACoupledPartnerIsLeftOutAndReported(t *testing.T) {
	const both = " provided=" + clc + "," + common
	for name, tc := range map[string]struct {
		build, runtime []string
		buildOnlyFails bool
		want           []string
		last           string
	}{
		"needed to build, the other one unused": {build: []string{clc}, want: []string{clc}, last: "install provided=" + clc},
		"needed only at run time":               {runtime: []string{common}, last: "install provided=" + common},
		"one of each":                           {build: []string{clc}, runtime: []string{common}, want: []string{clc}, last: "install" + both},
		"which phase needs it is not answered":  {build: []string{clc}, runtime: []string{common}, buildOnlyFails: true, want: []string{clc, common}, last: "install" + both},
		"no partner needed, nothing left out":   {last: "install"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakePortage(t)
			f.build, f.runtime, f.buildOnlyFails = tc.build, tc.runtime, tc.buildOnlyFails
			missing, err := f.prepare(t, NewSession(f), "staged", clc, common)
			if err != nil {
				t.Fatalf("the environment was refused: %v\nemerge ran: %q", err, f.emerges)
			}
			if !slices.Equal(missing, tc.want) {
				t.Errorf("missing at build time = %v, want %v", missing, tc.want)
			}
			if last := f.emerges[len(f.emerges)-1]; last != tc.last {
				t.Errorf("the last emerge was %q, want %q (all: %q)", last, tc.last, f.emerges)
			}
			if f.read(reposConf(siblRun)) != "" {
				t.Error("the siblings repository is still registered: emerge would try to build from it")
			}
		})
	}
}

// A failure no partner explains is reported as it was before partners existed.
func TestPrepare_AFailureThatIsNotAPartnersStands(t *testing.T) {
	for name, tc := range map[string]struct {
		f        fakePortage
		partners []string
		want     string
		emerges  []string
	}{
		"the run has no partner": {
			fakePortage{build: []string{clc}}, nil, "~" + clc, []string{"install"},
		},
		"the missing candidate is not coupled": {
			fakePortage{build: []string{"dev-libs/uncoupled-2"}}, []string{clc}, "~dev-libs/uncoupled-2",
			[]string{"install", "pretend", "pretend with siblings", "pretend build with siblings"},
		},
		"a dependency fails to build": {
			fakePortage{broken: "dev-libs/broken-1"}, []string{clc}, "Failed to emerge dev-libs/broken-1",
			[]string{"install", "pretend"},
		},
		"another dependency is missing too": {
			fakePortage{build: []string{clc}, lacks: ">=x11-libs/libdrm-9"}, []string{clc}, ">=x11-libs/libdrm-9",
			[]string{"install", "pretend", "pretend with siblings"},
		},
		"the rest does not install": {
			fakePortage{build: []string{clc}, failsWithout: "dev-libs/broken-1"}, []string{clc}, "without " + clc,
			[]string{"install", "pretend", "pretend with siblings", "pretend build with siblings", "install provided=" + clc},
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := tc.f
			f.t, f.root = t, t.TempDir()
			missing, err := f.prepare(t, NewSession(&f), "staged", tc.partners...)
			if !errors.Is(err, ErrEnvironment) || !strings.Contains(err.Error(), tc.want) || missing != nil {
				t.Errorf("missing = %v, err = %v; want ErrEnvironment naming %q", missing, err, tc.want)
			}
			if !slices.Equal(f.emerges, tc.emerges) {
				t.Errorf("emerge ran %q, want %q", f.emerges, tc.emerges)
			}
			if f.read(reposConf(siblRun)) != "" {
				t.Error("the siblings repository is still registered")
			}
		})
	}
}

// An environment that built nothing is used again. What one candidate left in
// it must not answer for the next: neither its staged tree nor its partners.
func TestPrepare_TheNextCandidateStartsFromACleanConfiguration(t *testing.T) {
	f := newFakePortage(t)
	f.build = []string{clc}
	s := NewSession(f)
	if _, err := f.prepare(t, s, "first", clc); err != nil {
		t.Fatal(err)
	}
	if f.read(reposConf("first")) == "" || f.read(providedDir+"/bentoolkit") != clc+"\n" {
		t.Fatal("the first candidate left nothing behind, so the next one proves nothing")
	}

	if _, err := f.prepare(t, s, "second"); err == nil {
		t.Error("the first candidate's provided partner satisfied the second candidate")
	}
	if last := f.emerges[len(f.emerges)-1]; last != "install" {
		t.Errorf("the second candidate's emerge was %q, want no provided partner", last)
	}
	if f.read(reposConf("first")) != "" {
		t.Error("the first candidate's staged tree is still registered")
	}
	if f.read(reposConf("second")) == "" {
		t.Error("the second candidate's own tree was removed")
	}
}

// A replaced environment holds nothing of the last one, so nothing is removed
// from it.
func TestPrepare_AFreshEnvironmentHasNothingToRemove(t *testing.T) {
	f := newFakePortage(t)
	s := NewSession(f)
	if _, err := f.prepare(t, s, "first"); err != nil {
		t.Fatal(err)
	}
	s.Adapt(t.Context(), exec.Command("ebuild"))
	if err := s.Fresh(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(s.written) != 0 {
		t.Errorf("the fresh environment is said to hold %v", s.written)
	}
}

// An image may declare its own provided packages, in a plain file.
func TestPrepare_TheImagesOwnProvidedPackagesStay(t *testing.T) {
	f := newFakePortage(t)
	f.build = []string{clc}
	if err := os.MkdirAll(f.root+filepath.Dir(providedDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.root+providedDir, []byte("sys-kernel/own-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := f.prepare(t, NewSession(f), "staged", clc); err != nil {
		t.Fatal(err)
	}
	if got := f.read(providedDir + "/image"); got != "sys-kernel/own-1\n" {
		t.Errorf("the image's entries = %q, want them kept beside ours", got)
	}
	if got := f.read(providedDir + "/bentoolkit"); got != clc+"\n" {
		t.Errorf("our entries = %q, want %s", got, clc)
	}
}

// An interrupted run stops asking: each further emerge would fail for the
// interrupt alone and hide the first failure.
func TestInstallWithoutPartners_AnInterruptedRunKeepsTheFirstFailure(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f := newFakePortage(t)
	first := errors.New("the first failure")
	_, err := NewSession(f).installWithoutPartners(ctx, PrepareRequest{Partners: []string{clc}}, first)
	if !errors.Is(err, first) || len(f.emerges) != 0 {
		t.Errorf("err = %v after %q, want the first failure and no further emerge", err, f.emerges)
	}
}
