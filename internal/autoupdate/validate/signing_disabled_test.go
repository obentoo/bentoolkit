package validate

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// useEntries returns every USE assignment in env.
func useEntries(env []string) []string {
	var out []string
	for _, kv := range env {
		if strings.HasPrefix(kv, "USE=") {
			out = append(out, kv)
		}
	}
	return out
}

// A build gate never signs: sys-firmware/edk2 under a host USE=secureboot made
// every gate fail in pkg_setup on the host's db.key (0400 root:root), which an
// unprivileged gate can never read. USE outranks make.conf and package.use when
// it comes from the environment, so the opt-out must be in the child's env, on
// every depth, since the key is asked for in pkg_setup.
func TestRunBuildGates_ChildBuildsWithSigningDisabled(t *testing.T) {
	t.Setenv("USE", "secureboot this-must-not-cross")
	for _, depth := range []Depth{DepthPatches, DepthConfigure, DepthCompile, DepthInstall} {
		spy := &buildSpy{}
		log := map[Depth]string{
			DepthPatches: configureOKLog, DepthConfigure: configureOKLog,
			DepthCompile: compiledLog, DepthInstall: installOKLog,
		}[depth]
		if _, err := RunBuildGates(context.Background(), buildRequestFor(t, depth), buildSeam(spy, log, nil)); err != nil {
			t.Fatalf("%v: RunBuildGates: %v", depth, err)
		}
		entries := useEntries(spy.envAtSpawn)
		if want := []string{"USE=-secureboot -modules-sign"}; !slices.Equal(entries, want) {
			t.Errorf("%v: the build child got USE entries %v, want %v: the parent's USE is not allow-listed, "+
				"and the opt-out must be the only USE the child sees", depth, entries, want)
		}
	}
}

// The opt-out reaches the container and VM backends through cmd.Env (gateEnv
// keeps USE), and through the host sandbox, whose env rewrite keeps it too.
func TestSandboxEnvKeepsTheSigningOptOut(t *testing.T) {
	env := sandboxEnv(WithSigningDisabled([]string{"PATH=/usr/bin"}), "/tmp/x", "u", "g")
	if got := useEntries(env); len(got) != 1 || got[0] != "USE=-secureboot -modules-sign" {
		t.Errorf("the sandboxed child lost the signing opt-out: %v", got)
	}
}

// A PASS says signing was off, so a READY never reads as proof that signed
// artifacts were built.
func TestRunBuildGates_PassSaysSigningWasDisabled(t *testing.T) {
	spy := &buildSpy{}
	gates, err := RunBuildGates(context.Background(), buildRequestFor(t, DepthConfigure), buildSeam(spy, configureOKLog, nil))
	if err != nil {
		t.Fatalf("RunBuildGates: %v", err)
	}
	for _, name := range []string{GatePatches, GateConfigure} {
		g := gateNamed(t, gates, name)
		if g.Outcome != OutcomePass {
			t.Fatalf("%s: got %v, want PASS", name, g.Outcome)
		}
		if !strings.Contains(g.Reason, "signing was disabled for this proof") || !strings.Contains(g.Reason, "-secureboot -modules-sign") {
			t.Errorf("%s PASS does not say signing was disabled: %q", name, g.Reason)
		}
	}
}

// USE is incremental: the opt-out subtracts from what the caller set and
// leaves exactly one assignment, so the rest of the caller's USE survives.
func TestWithSigningDisabledComposesWithAnExistingUSE(t *testing.T) {
	got := WithSigningDisabled([]string{"USE=wayland", "PATH=/bin", "USE=X secureboot"})
	want := []string{"USE=X secureboot -secureboot -modules-sign", "PATH=/bin"}
	if !slices.Equal(got, want) {
		t.Errorf("WithSigningDisabled = %v, want %v", got, want)
	}
	if got := WithSigningDisabled(nil); !slices.Equal(got, []string{"USE=-secureboot -modules-sign"}) {
		t.Errorf("WithSigningDisabled(nil) = %v", got)
	}
}

// The dependency probe resolves with the build's USE, so it does not demand
// sbsigntools for a build that never signs.
func TestDependenciesSatisfied_ResolvesWithSigningDisabled(t *testing.T) {
	t.Setenv("USE", "secureboot")
	spy := &depsSeam{}
	if _, _, err := DependenciesSatisfied(context.Background(),
		t.TempDir(), "media-plugins/gst-plugins-qt6", "1.29.2", newDepsSeam(spy, emergeOnlyTheBump, false)); err != nil {
		t.Fatalf("DependenciesSatisfied: %v", err)
	}
	if spy.cmd == nil {
		t.Fatal("no command was captured")
	}
	if got := useEntries(spy.cmd.Env); !slices.Equal(got, []string{"USE=secureboot -secureboot -modules-sign"}) {
		t.Errorf("the pretend resolve got USE entries %v, want the caller's USE minus the signing flags", got)
	}
}
