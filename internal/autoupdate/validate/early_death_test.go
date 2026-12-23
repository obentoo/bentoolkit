package validate

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// The transcripts below are trimmed from logs bentoo retained.
const (
	// dev-util/mesa_clc on 2026-12-23: the server sent a zip under a .tar.gz name.
	unpackDeathLog = "Appending /staging/dev-util/mesa_clc to PORTDIR_OVERLAY...\n" +
		"!!! No write access to '/var/tmp/bentoo-staged-distfiles-4132101631'\n" +
		" * Using python3.15 to build (via PYTHON_COMPAT iteration)\n" +
		">>> Unpacking source...\n" +
		">>> Unpacking 'mesa_clc-27.0.0_pre20261222.tar.gz' to /var/tmp/portage/dev-util/mesa_clc-27.0.0_pre20261222/work\n" +
		"gzip: stdin has more than one entry--rest ignored\n" +
		"gtar: Child returned status 2\n" +
		"gtar: Error is not recoverable: exiting now\n" +
		" \x1b[31;01m*\x1b[0m ERROR: dev-util/mesa_clc-27.0.0_pre20261222::bentoo-staging failed (unpack phase):\n" +
		" \x1b[31;01m*\x1b[0m   unpack: failure unpacking 'mesa_clc-27.0.0_pre20261222.tar.gz'\n" +
		" \x1b[31;01m*\x1b[0m \n" +
		" \x1b[31;01m*\x1b[0m Call stack:\n" +
		" \x1b[31;01m*\x1b[0m            ebuild.sh, line  161:  Called src_unpack\n"

	// sys-firmware/edk2 on 2026-11-23.
	setupDeathLog = " * Checking whether python3_15 is suitable ...\n" +
		" * ERROR: sys-firmware/edk2-202611::bentoo-staging failed (setup phase):\n" +
		" *   Secure Boot signing certificate or key not found or not PEM format.\n" +
		" * \n * Call stack:\n"

	// app-misc/hermes-agent on 2026-12-19: no phase began, so there is no banner.
	fetchDeathLog = "Appending /staging/app-misc/hermes-agent to PORTDIR_OVERLAY...\n" +
		"!!! No write access to '/var/cache/shidashi/distfiles'\n" +
		"!!! File .layout.conf.distfiles.gentoo.org isn't fetched but unable to get it.\n" +
		"!!! File hermes-agent-1.0.7.gh.tar.gz isn't fetched but unable to get it.\n"

	// app-portage/bentoolkit on 2026-12-19.
	digestDeathLog = "!!! No write access to '/tmp/bd'\n" +
		"!!! Fetched file: bentoolkit-0.60.1.tar.gz VERIFY FAILED!\n" +
		"!!! Reason: Insufficient data for checksum verification\n" +
		"!!! Got:      \n" +
		"!!! Expected: BLAKE2B SHA512\n"
)

func TestEarlyDeathCause(t *testing.T) {
	for _, tc := range []struct{ name, log, want string }{
		{"unpack", unpackDeathLog, "unpack: failure unpacking 'mesa_clc-27.0.0_pre20261222.tar.gz' (gzip: stdin has more than one entry--rest ignored)"},
		{"setup", setupDeathLog, "Secure Boot signing certificate or key not found or not PEM format."},
		{"fetch", fetchDeathLog, "File hermes-agent-1.0.7.gh.tar.gz isn't fetched but unable to get it."},
		{"digest", digestDeathLog, "Fetched file: bentoolkit-0.60.1.tar.gz VERIFY FAILED! Reason: Insufficient data for checksum verification"},
		{"the sandbox refused", "bwrap: Can't mount on symlink destination /var/cache/distfiles\n", "bwrap: Can't mount on symlink destination /var/cache/distfiles"},
		{"USE it cannot have", "Appending /s to PORTDIR_OVERLAY...\n\n  The following REQUIRED_USE flag constraints are unsatisfied:\n    test? ( !egl !gles2 )\n" +
			"\n  The above constraints are a subset of the following complete expression:\n    tk? ( python ) test? ( !egl !gles2 )\n",
			"REQUIRED_USE is not met: test? ( !egl !gles2 )"},
		{"a die without a message", " * ERROR: a/b-1::x failed (setup phase):\n * \n * Call stack:\n", ""},
		{"nothing Portage would say", "Killed\n", ""},
		{"empty", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := EarlyDeathCause(tc.log); got != tc.want {
				t.Errorf("EarlyDeathCause = %q\nwant %q", got, tc.want)
			}
		})
	}
}

// The gate that never ran is where the operator looks first.
func TestRunBuildGates_AnEarlyDeathNamesItsCause(t *testing.T) {
	gates, err := RunBuildGates(context.Background(), buildRequestFor(t, DepthConfigure),
		buildSeam(&buildSpy{}, unpackDeathLog, errors.New("exit status 1")))
	if err != nil {
		t.Fatalf("RunBuildGates: %v", err)
	}
	patches := gateNamed(t, gates, GatePatches)
	if patches.Outcome != OutcomeSkipped || !strings.Contains(patches.Reason, "failure unpacking 'mesa_clc") {
		t.Errorf("patches = %s %q, want SKIPPED naming the archive that would not unpack", patches.Outcome, patches.Reason)
	}
}
