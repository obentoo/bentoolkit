package buildenv

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// slotConflict is the shape of a real failed resolve: the cause is in the
// middle, and the last lines name nothing.
const slotConflict = `Unable to unshare: EPERM (for FEATURES="ipc-sandbox network-sandbox pid-sandbox")
[ebuild  N    ] dev-cpp/cpp-httplib-0.66.0

!!! Multiple package instances within a single package slot have been pulled
!!! into the dependency graph, resulting in a slot conflict:

dev-libs/openssl:0

  (dev-libs/openssl-4.1.1:0/4::gentoo, ebuild scheduled for merge) pulled in by
    dev-libs/openssl:0/3= required by (net-misc/rsync-3.5.1-2:0/0::gentoo, installed)

!!! The slot conflict(s) shown above involve package(s) which may need to
!!! be rebuilt in order to solve the conflict(s).

The following packages are causing rebuilds:

  (dev-libs/openssl-4.1.1:0/4::gentoo, ebuild scheduled for merge) causes rebuilds for:
    (net-misc/curl-8.23.0-r1:0/0::gentoo, ebuild scheduled for merge)

 * IMPORTANT: 23 news items need reading for repository 'gentoo'.
 * Use eselect news read to view new items.
`

// The resolves of 2026-12-25 that failed for a reason only the line below a
// heading gives, as emerge printed them.
const (
	maskedCandidate = `All ebuilds that could satisfy "=dev-util/mdds-4.1.0::staged" have been masked.
!!! One of the following masked packages is required to complete your request:
- dev-util/mdds-4.1.0::staged (masked by: package.mask)
/staging/dev-util/mdds/4.1.0/profiles/package.mask:
# The mdds 4 chain and LibreOffice 27.2 beta1 are masked together.


For more information, see the MASKED PACKAGES section in the emerge
man page or refer to the Gentoo Handbook.
`
	requiredUse = `!!! The ebuild selected to satisfy "=net-libs/webkit-gtk-2.54.6-r410::staged" has unmet requirements.
- net-libs/webkit-gtk-2.54.6-r410::staged USE="gstreamer introspection -X -wayland"

  The following REQUIRED_USE flag constraints are unsatisfied:
    any-of ( aqua wayland X )

`
	useChange = `The following USE changes are necessary to proceed:
 (see "package.use" in the portage(5) man page for more details)
# required by x11-libs/gtk+-3.24.52::gentoo
# required by =app-office/libreoffice-26.8.4.1::staged (argument)
>=media-libs/mesa-27.0.0_pre20261213 wayland

Use --autounmask-write to write changes to config files (honoring
`
)

func TestFailureLines(t *testing.T) {
	cases := []struct {
		name, out  string
		want, deny []string
	}{
		{"slot conflict", slotConflict,
			[]string{"resulting in a slot conflict:", "dev-libs/openssl:0"},
			[]string{"causing rebuilds", "news items", "unshare"}},
		{"no ebuild", "Calculating dependencies  ... done!\n\nemerge: there are no ebuilds to satisfy \"dev-go/x\".\n",
			[]string{`emerge: there are no ebuilds to satisfy "dev-go/x".`}, []string{"Calculating"}},
		{"autounmask", "The following keyword changes are necessary to proceed:\n (see \"package.accept_keywords\")\n",
			[]string{"The following keyword changes are necessary to proceed:"}, nil},
		{"masked candidate", maskedCandidate,
			[]string{`"=dev-util/mdds-4.1.0::staged" have been masked.`, "- dev-util/mdds-4.1.0::staged (masked by: package.mask)"},
			[]string{"LibreOffice", "Handbook"}},
		{"REQUIRED_USE", requiredUse, []string{"has unmet requirements.", "any-of ( aqua wayland X )"}, []string{"introspection"}},
		{"USE change", useChange, []string{">=media-libs/mesa-27.0.0_pre20261213 wayland"}, []string{"man page", "required by", "autounmask-write"}},
		{"build failure", " * ERROR: dev-util/x-1::gentoo failed (compile phase):\n *   emake failed\n>>> Failed to emerge dev-util/x-1\n",
			[]string{"* ERROR: dev-util/x-1::gentoo failed (compile phase):", ">>> Failed to emerge dev-util/x-1"}, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := strings.Join(failureLines([]byte(tc.out)), "\n")
			for _, want := range tc.want {
				if !strings.Contains(got, want) {
					t.Errorf("lacks %q:\n%s", want, got)
				}
			}
			for _, deny := range tc.deny {
				if strings.Contains(got, deny) {
					t.Errorf("quotes %q:\n%s", deny, got)
				}
			}
		})
	}
	if got := failureLines([]byte("something\nelse\n")); got != nil {
		t.Errorf("unrecognised output picked %q", got)
	}
	if got := failureLines([]byte(strings.Repeat("!!! one\n", 40))); len(got) != maxFailureLines+1 {
		t.Errorf("picked %d lines, want %d and an ellipsis", len(got), maxFailureLines)
	}
}

// emergeFails is a transport whose emerge prints out and exits 1.
type emergeFails struct{ out string }

func (emergeFails) Name() string                { return "fake" }
func (emergeFails) Identity() string            { return "fake-image" }
func (emergeFails) Start(context.Context) error { return nil }
func (emergeFails) Stop(context.Context) error  { return nil }
func (e emergeFails) Command(ctx context.Context, argv, _ []string, _ string) *exec.Cmd {
	if argv[0] == "emerge" {
		return exec.CommandContext(ctx, "sh", "-c", `printf '%s' "$1"; exit 1`, "sh", e.out)
	}
	return exec.CommandContext(ctx, "sh", "-c", "cat >/dev/null")
}

func TestSession_ADependencyFailureNamesItsCauseAndKeepsTheOutput(t *testing.T) {
	root, _ := stagedFixture(t)
	dir := filepath.Join(t.TempDir(), "logs")
	s := NewSession(emergeFails{slotConflict}, WithLogDir(dir))
	_, err := s.Prepare(t.Context(), PrepareRequest{StagedRoot: root, RepoName: "r", Atom: "=app-misc/demo-2.0::r"})
	if !errors.Is(err, ErrEnvironment) {
		t.Fatalf("err = %v, want ErrEnvironment", err)
	}
	path := filepath.Join(dir, "app-misc_demo-2.0-dependencies.log")
	for _, want := range []string{"slot conflict", "dev-libs/openssl:0", path} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the error lacks %q:\n%v", want, err)
		}
	}
	kept, rerr := os.ReadFile(path)
	if rerr != nil || string(kept) != slotConflict {
		t.Errorf("kept output = %q, %v; want the whole output", kept, rerr)
	}
}

// TestSession_AUseRefusalSaysHowToProveTheBump: parallel 20261222 waited on
// 2026-12-30 because the image's perl has no ithreads, which this host's has.
func TestSession_AUseRefusalSaysHowToProveTheBump(t *testing.T) {
	root, _ := stagedFixture(t)
	for out, want := range map[string]bool{useChange: true, slotConflict: false} {
		s := NewSession(emergeFails{out})
		_, err := s.Prepare(t.Context(), PrepareRequest{StagedRoot: root, RepoName: "r", Atom: "=app-misc/demo-2.0::r"})
		if err == nil {
			t.Fatal("err = nil, want the refusal")
		}
		if got := strings.Contains(err.Error(), "--build-backend host"); got != want {
			t.Errorf("names the host backend = %v, want %v:\n%v", got, want, err)
		}
	}
}

func TestSession_AnOutputThatCannotBeKeptStillReportsTheCause(t *testing.T) {
	root, _ := stagedFixture(t)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	s := NewSession(emergeFails{"unknown words\n"}, WithLogDir(file))
	_, err := s.Prepare(t.Context(), PrepareRequest{StagedRoot: root, RepoName: "r", Atom: "=app-misc/demo-2.0::r"})
	if err == nil || !strings.Contains(err.Error(), "unknown words") || !strings.Contains(err.Error(), "could not be kept") {
		t.Errorf("err = %v, want the output's tail and why it was not kept", err)
	}
}
