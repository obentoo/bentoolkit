package autoupdate

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/buildenv"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// writeProfiles writes files of an overlay's profiles/.
func writeProfiles(t *testing.T, overlay string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(overlay, "profiles", name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// dev-util/mdds 4.1.0 and media-libs/vulkan-layers on 2026-12-25, on the vm
// backend: the overlay masks the line of the first by hand, and the second needs
// a version published after the ISO was made. Both waited on every run, for an
// answer this host has.
func TestBuildEnvironment_WhatThisHostsOverlayKnowsIsHandedIn(t *testing.T) {
	const (
		chain = "# The 1.29 line, masked together.\n" +
			">=media-plugins/gst-plugins-qt6-1.29\n>=media-libs/gstreamer-1.29\n"
		others = "# Not about the candidate.\n>=dev-libs/unrelated-2\n\n" +
			"# Below it, another slot of it, and ::gentoo's copy of it.\n" +
			"<media-plugins/gst-plugins-qt6-1.20\n>=media-plugins/gst-plugins-qt6-1:9\n" +
			">media-plugins/gst-plugins-qt6-1.28:0::gentoo\n>=dev-libs/beside-them-3\n"
		block = "# BEGIN bentoo-cooldown format=1 days=7\n" +
			"# cooldown since=2026-12-21T00:00:00Z origin=autoupdate\n=dev-libs/held-b-2\n" +
			"# cooldown since=2026-12-20T00:00:00Z origin=manual\n=dev-libs/held-a-3-r1\n" +
			"# END bentoo-cooldown\n"
	)
	for name, tc := range map[string]struct {
		profiles map[string]string
		unmask   []string
		overlay  string
	}{
		"nothing is masked": {profiles: map[string]string{"repo_name": "bentoo\n"}, overlay: "bentoo"},
		"masks that do not name the candidate stay": {
			profiles: map[string]string{"repo_name": "bentoo\n", "package.mask": others}, overlay: "bentoo"},
		"the candidate's own entry is lifted whole": {
			profiles: map[string]string{"repo_name": "bentoo\n", "package.mask": others + "\n" + chain},
			unmask:   []string{">=media-plugins/gst-plugins-qt6-1.29", ">=media-libs/gstreamer-1.29"}, overlay: "bentoo"},
		"so is what the cooldown holds": {
			profiles: map[string]string{"repo_name": "bentoo\n", "package.mask": chain + "\n" + block},
			unmask:   []string{">=media-plugins/gst-plugins-qt6-1.29", ">=media-libs/gstreamer-1.29", "=dev-libs/held-a-3-r1", "=dev-libs/held-b-2"},
			overlay:  "bentoo"},
		"an overlay without a name is not offered": {},
	} {
		t.Run(name, func(t *testing.T) {
			builds := 0
			a, pkg := scriptedBuildApplier(t, buildRun{output: cleanCompile}, &builds)
			a.runCaptured = func(cmd *exec.Cmd) error {
				_, err := cmd.Stdout.Write([]byte(cleanCompile))
				return err
			}
			writeProfiles(t, a.overlayPath, tc.profiles)
			env := newPartnerEnv(nil)
			WithApplierBuildBackend(env)(a)

			a.Validate(t.Context(), pkg, validate.DepthCompile)

			if len(env.asked) == 0 {
				t.Fatal("the environment was never readied")
			}
			req := env.asked[0]
			if !slices.Equal(req.Unmask, tc.unmask) {
				t.Errorf("unmasked %q, want %q", req.Unmask, tc.unmask)
			}
			want := buildenv.Overlay{Name: tc.overlay}
			if tc.overlay != "" {
				want.Root = a.overlayPath
			}
			if req.Overlay != want {
				t.Errorf("overlay = %+v, want %+v", req.Overlay, want)
			}
		})
	}
}

// Masks that cannot be read are not "no masks": the environment would refuse
// the candidate, and the reason given would be the mask instead of the file.
func TestBuildEnvironment_UnreadableMasksWait(t *testing.T) {
	builds := 0
	a, pkg := scriptedBuildApplier(t, buildRun{output: cleanCompile}, &builds)
	maskDir := filepath.Join(a.overlayPath, "profiles", "package.mask")
	if err := os.MkdirAll(maskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("absent", filepath.Join(maskDir, "chain")); err != nil {
		t.Fatal(err)
	}
	staged := t.TempDir()
	cand := candidatePaths{staged: true, repoRoot: staged, pkgDir: filepath.Join(staged, pkg)}

	_, err := a.prepareEnvironment(t.Context(), buildenv.NewSession(&envTransport{}), cand, pkg, "1.29.2")
	if !errors.Is(err, buildenv.ErrEnvironment) || !errors.Is(err, os.ErrNotExist) {
		t.Errorf("err = %v, want ErrEnvironment naming the mask that cannot be read", err)
	}
}
