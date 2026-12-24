package buildenv_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/buildenv"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// containerImageEnv names a Gentoo image already loaded in Podman or Docker,
// and shidashiEnv a shidashi that has `vm start --dev`. Each test is skipped
// without its variable, so the suite never needs a runtime, an image or a VM;
// with it, the backend is proven against a real Portage.
const (
	containerImageEnv = "BENTOO_TEST_CONTAINER_IMAGE"
	shidashiEnv       = "BENTOO_TEST_SHIDASHI"
)

// TestContainerIntegration_TheBuildGatesRunInARealContainer drives the real
// container transport through realEnvironmentBuild.
func TestContainerIntegration_TheBuildGatesRunInARealContainer(t *testing.T) {
	realEnvironmentBuild(t, realContainer(t))
}

// TestContainerIntegration_ACoupledPartnerIsLeftOut drives the real container
// transport through realPartnerPreparation.
func TestContainerIntegration_ACoupledPartnerIsLeftOut(t *testing.T) {
	realPartnerPreparation(t, realContainer(t))
}

func realContainer(t *testing.T) buildenv.Transport {
	t.Helper()
	image := os.Getenv(containerImageEnv)
	if image == "" {
		t.Skipf("%s is not set: no image to run the container backend against", containerImageEnv)
	}
	transport, err := buildenv.NewContainer(t.Context(), os.Getenv("BENTOO_TEST_CONTAINER_RUNTIME"), image, buildenv.ContainerSeams{})
	if err != nil {
		t.Fatal(err)
	}
	return transport
}

// realVM is the VM transport; BENTOO_TEST_SHIDASHI_ISO picks the ISO and
// BENTOO_TEST_SHIDASHI_WORKER a paired build worker to run the VM on.
func realVM(t *testing.T) (transport buildenv.Transport, worker string) {
	t.Helper()
	shidashi := os.Getenv(shidashiEnv)
	if shidashi == "" {
		t.Skipf("%s is not set: no shidashi to run the vm backend against", shidashiEnv)
	}
	worker = os.Getenv("BENTOO_TEST_SHIDASHI_WORKER")
	transport, err := buildenv.NewVM(t.Context(), shidashi, os.Getenv("BENTOO_TEST_SHIDASHI_ISO"), worker, buildenv.VMSeams{})
	if err != nil {
		t.Fatal(err)
	}
	return transport, worker
}

// TestVMIntegration_ACoupledPartnerIsLeftOut drives the real VM transport
// through realPartnerPreparation.
func TestVMIntegration_ACoupledPartnerIsLeftOut(t *testing.T) {
	transport, _ := realVM(t)
	realPartnerPreparation(t, transport)
}

// TestVMIntegration_TheBuildGatesRunInARealVM drives the real VM transport
// through realEnvironmentBuild.
func TestVMIntegration_TheBuildGatesRunInARealVM(t *testing.T) {
	transport, worker := realVM(t)
	realEnvironmentBuild(t, transport)
	if !strings.Contains(transport.Identity(), ".iso") {
		t.Errorf("identity %q does not name the ISO the VM booted", transport.Identity())
	}
	if worker != "" && !strings.HasSuffix(transport.Identity(), " on worker "+worker) {
		t.Errorf("identity %q does not name the worker %s the VM ran on", transport.Identity(), worker)
	}
}

// realEnvironmentBuild drives a real transport and the real build gates: a
// staged tree and its distfile are shipped in, the staged repository is
// registered, the build dependencies are installed by emerge, and one ebuild
// run up to install happens inside. Nothing is mocked. The environments this
// runs against can isolate a build (rootless Podman, a VM), so Portage's
// sandbox must work and no pass may read as unverified.
func realEnvironmentBuild(t *testing.T, transport buildenv.Transport) {
	t.Helper()
	ctx := t.Context()
	session := buildenv.NewSession(transport)
	t.Cleanup(func() {
		if err := session.Close(context.Background()); err != nil {
			t.Errorf("closing the environment: %v", err)
		}
	})

	stagedRoot, distdir := probeTree(t, "")
	name, section, err := validate.StagedRepoSection(stagedRoot, "app-misc/bentoo-probe", "1")
	if err != nil {
		t.Fatal(err)
	}
	_, err = session.Prepare(ctx, buildenv.PrepareRequest{
		StagedRoot:  stagedRoot,
		Distfiles:   []string{filepath.Join(distdir, probeArchive)},
		RepoName:    name,
		RepoSection: section,
		Atom:        "=app-misc/bentoo-probe-1::" + name,
	})
	if err != nil {
		t.Fatalf("preparing the environment: %v", err)
	}

	var ranIn []string
	gates, err := validate.RunBuildGates(ctx, validate.BuildRequest{
		StagedRoot: stagedRoot,
		Key:        "app-misc/bentoo-probe",
		Version:    "1",
		Depth:      validate.DepthInstall,
		LogDir:     t.TempDir(),
		Distdir:    distdir,
	}, validate.BuildDeps{
		IsolationProbe: func() (bool, string) { return session.Isolated(ctx) },
		RunAttached: func(cmd *exec.Cmd) ([]byte, error) {
			cmd = session.Adapt(ctx, cmd)
			ranIn = append(ranIn, strings.Join(cmd.Args, " "))
			var out bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &out
			err := cmd.Run()
			t.Logf("build transcript:\n%s", out.String())
			if strings.Contains(out.String(), "Unable to unshare") || strings.Contains(out.String(), "Unable to configure loopback") {
				t.Error("Portage could not create its sandbox namespaces in the container")
			}
			return out.Bytes(), err
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ranIn) != 1 || !strings.Contains(ranIn[0], " exec ") {
		t.Fatalf("want one build child moved into the container, ran %q", ranIn)
	}
	for _, g := range gates {
		if g.Outcome != validate.OutcomePass {
			t.Errorf("gate %s = %s: %s", g.Gate, g.Outcome, g.Reason)
		}
		if isolated, _ := session.Isolated(ctx); isolated && strings.Contains(g.Reason, "unverified isolation") {
			t.Errorf("gate %s is labelled unverified in an isolated environment: %s", g.Gate, g.Reason)
		}
	}
	if !session.LastPassFresh() {
		t.Error("the only pass did not count as a fresh environment")
	}
}

// realPartnerPreparation proves, against a real Portage, what Prepare assumes of
// it: a partner only this run holds is found through the siblings repository,
// with the slot and USE the candidate asks for, and a provided one satisfies
// that same dependency. app-misc/bentoo-probe builds against one partner and
// runs with another; neither can be installed.
func realPartnerPreparation(t *testing.T, transport buildenv.Transport) {
	t.Helper()
	ctx := t.Context()
	session := buildenv.NewSession(transport)
	t.Cleanup(func() {
		if err := session.Close(context.Background()); err != nil {
			t.Errorf("closing the environment: %v", err)
		}
	})

	const builds, runs = "app-misc/bentoo-builds-1", "app-misc/bentoo-runs-1"
	siblings := probeSiblings(t, map[string]string{
		"app-misc/bentoo-builds": "SLOT=\"3/3.1\"\nIUSE=\"+flag\"\n",
		"app-misc/bentoo-runs":   "SLOT=\"0\"\n",
	})
	prepare := func(depend, rdepend string) (string, string, []string, error) {
		t.Helper()
		stagedRoot, distdir := probeTree(t, "DEPEND+=\" "+depend+"\"\nRDEPEND=\""+rdepend+"\"\n")
		name, section, err := validate.StagedRepoSection(stagedRoot, "app-misc/bentoo-probe", "1")
		if err != nil {
			t.Fatal(err)
		}
		missing, err := session.Prepare(ctx, buildenv.PrepareRequest{
			StagedRoot:  stagedRoot,
			Distfiles:   []string{filepath.Join(distdir, probeArchive)},
			RepoName:    name,
			RepoSection: section,
			Atom:        "=app-misc/bentoo-probe-1::" + name,
			Partners:    []string{builds, runs},
			Siblings:    siblings,
		})
		return stagedRoot, distdir, missing, err
	}

	// A partner whose slot is not the one the candidate asks for is no answer,
	// though its name and version are.
	if _, _, missing, err := prepare("~app-misc/bentoo-builds-1:4", ""); !errors.Is(err, buildenv.ErrEnvironment) {
		t.Fatalf("a partner in the wrong slot was left out as if it matched: missing = %q, err = %v", missing, err)
	}

	stagedRoot, distdir, missing, err := prepare("~app-misc/bentoo-builds-1:3/3.1[flag(+)]", "~app-misc/bentoo-runs-1")
	if err != nil {
		t.Fatalf("preparing the environment: %v", err)
	}
	if !slices.Equal(missing, []string{builds}) {
		t.Fatalf("missing = %q, want the one partner a build phase needs, %s", missing, builds)
	}
	gates, err := validate.RunBuildGates(ctx, validate.BuildRequest{
		StagedRoot: stagedRoot, Key: "app-misc/bentoo-probe", Version: "1",
		Depth: validate.DepthPatches, LogDir: t.TempDir(), Distdir: distdir,
	}, validate.BuildDeps{
		IsolationProbe: func() (bool, string) { return session.Isolated(ctx) },
		RunAttached:    func(cmd *exec.Cmd) ([]byte, error) { return session.Adapt(ctx, cmd).CombinedOutput() },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(gates) == 0 {
		t.Error("no gate ran in an environment that lacks only a partner")
	}
	for _, g := range gates {
		if g.Outcome != validate.OutcomePass {
			t.Errorf("gate %s = %s: %s", g.Gate, g.Outcome, g.Reason)
		}
	}
}

// probeSiblings stages a run's siblings repository holding version 1 of each
// package, with the given lines in its ebuild.
func probeSiblings(t *testing.T, packages map[string]string) validate.Siblings {
	t.Helper()
	req := validate.SiblingsRequest{Overlay: t.TempDir(), Parent: t.TempDir()}
	for key, lines := range packages {
		req.Candidates = append(req.Candidates, validate.SiblingCandidate{Key: key, Version: "1", EbuildBytes: []byte(`EAPI=8
DESCRIPTION="bentoolkit coupled partner probe"
HOMEPAGE="https://example.invalid/"
LICENSE="MIT"
KEYWORDS="~amd64"
S="${WORKDIR}"
` + lines)})
	}
	siblings, err := validate.StageSiblings(req)
	if err != nil {
		t.Fatal(err)
	}
	return siblings
}

const probeArchive = "bentoo-probe-1.tar.gz"

// probeTree writes a staged repository holding app-misc/bentoo-probe-1, whose
// archive is a local file and whose build dependency is already in any Gentoo
// stage, and returns the tree and the directory holding the archive. extra are
// further lines of its ebuild. Both live under t.TempDir, the same private
// (0700) kind of directory a real run stages into.
func probeTree(t *testing.T, extra string) (stagedRoot, distdir string) {
	t.Helper()
	stagedRoot, distdir = t.TempDir(), t.TempDir()
	archive := probeTarball(t)
	if err := os.WriteFile(filepath.Join(distdir, probeArchive), archive, 0o644); err != nil {
		t.Fatal(err)
	}
	sum := sha512.Sum512(archive)
	files := map[string]string{
		"profiles/repo_name": "bentoo-staging-probe\n",
		"metadata/layout.conf": "masters = gentoo\nthin-manifests = true\n" +
			"manifest-hashes = SHA512\nmanifest-required-hashes = SHA512\n",
		"app-misc/bentoo-probe/Manifest": "DIST " + probeArchive + " " +
			strconv.Itoa(len(archive)) + " SHA512 " + hex.EncodeToString(sum[:]) + "\n",
		"app-misc/bentoo-probe/bentoo-probe-1.ebuild": `EAPI=8
DESCRIPTION="bentoolkit container backend probe"
HOMEPAGE="https://example.invalid/"
SRC_URI="https://example.invalid/${P}.tar.gz"
LICENSE="MIT"
SLOT="0"
KEYWORDS="~amd64"
RESTRICT="mirror"
DEPEND="app-arch/zstd"
` + extra + `
src_compile() {
	cat greeting > built || die
}

src_install() {
	insinto /usr/share/${PN}
	doins built
}
`,
	}
	for rel, body := range files {
		p := filepath.Join(stagedRoot, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	privateAsStaged(t, stagedRoot)
	return stagedRoot, distdir
}

// privateAsStaged gives root the modes validate stages a tree with -- 0750
// directories, 0600 files (validate.stagedDirMode, stagedFileMode) -- so the
// probe reaches the environment as a real candidate does. Written 0644 here,
// it hid the 2026-11-16 failure: a staged ebuild Portage could not read inside
// the VM, as the portage user.
func privateAsStaged(t *testing.T, root string) {
	t.Helper()
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.Chmod(path, 0o750)
		}
		return os.Chmod(path, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func probeTarball(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := []byte("hello from the container\n")
	for _, h := range []*tar.Header{
		{Name: "bentoo-probe-1/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "bentoo-probe-1/greeting", Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(body))},
	} {
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			if _, err := tw.Write(body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}
