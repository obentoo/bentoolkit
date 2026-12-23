package validate

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

// net-wireless/mt7927-dkms-2.19 on 2026-12-23, trimmed. The report quoted the
// last twelve lines, eleven of them about hunks that applied, and never showed
// the one that did not.
const rejectedHunkLog = ">>> Unpacking source...\n" +
	">>> Source unpacked in /var/tmp/work\n" +
	">>> Preparing source in /var/tmp/work/mediatek-mt7927-dkms-2.19-1 ...\n" +
	" * Applying mt7927-wifi-03-add-starectxproc-tlv.patch ...\n" +
	" [ ok ]\n" +
	" * Applying mt7927-wifi-compat-nan-for-pre-7.1-kernels.patch ...\n" +
	"patching file mt7925/init.c\n" +
	"patching file mt7925/main.c\n" +
	"Hunk #1 FAILED at 976.\n" +
	"Hunk #2 succeeded at 999 with fuzz 2 (offset 9 lines).\n" +
	"Hunk #3 succeeded at 1272 (offset -21 lines).\n" +
	"Hunk #4 succeeded at 1413 (offset -21 lines).\n" +
	"Hunk #5 succeeded at 1422 (offset -21 lines).\n" +
	"Hunk #6 succeeded at 1441 (offset -21 lines).\n" +
	"Hunk #7 succeeded at 2156 (offset -36 lines).\n" +
	"Hunk #8 succeeded at 2596 (offset -35 lines).\n" +
	"1 out of 10 hunks FAILED -- saving rejects to file mt7925/main.c.rej\n" +
	"patching file mt7925/mcu.c\n" +
	"Hunk #2 succeeded at 2853 (offset -39 lines).\n" +
	"patching file mt7925/nan.c\n" +
	"Hunk #2 succeeded at 1149 (offset -158 lines).\n" +
	" [ !! ]\n" +
	" * ERROR: net-wireless/mt7927-dkms-2.19::bentoo-staging failed (prepare phase):\n" +
	" *   patch '-p1' failed with '/var/tmp/work/mt7927-wifi-compat-nan-for-pre-7.1-kernels.patch'\n" +
	" * \n * Call stack:\n"

func TestRunBuildGates_AFailedPatchQuotesTheHunkThatFailed(t *testing.T) {
	gates, err := RunBuildGates(context.Background(), buildRequestFor(t, DepthPatches),
		buildSeam(&buildSpy{}, rejectedHunkLog, errors.New("exit status 1")))
	if err != nil {
		t.Fatalf("RunBuildGates: %v", err)
	}
	var quoted []string
	for _, f := range gateNamed(t, gates, GatePatches).Findings {
		quoted = append(quoted, f.Detail)
	}
	all := strings.Join(quoted, "\n")
	for _, want := range []string{
		"Applying mt7927-wifi-compat-nan-for-pre-7.1-kernels.patch",
		"Hunk #1 FAILED at 976.",
		"1 out of 10 hunks FAILED -- saving rejects to file mt7925/main.c.rej",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the findings do not quote %q:\n%s", want, all)
		}
	}
	for _, noise := range []string{"succeeded at", "patching file", "[ ok ]", "[ !! ]", "starectxproc"} {
		if strings.Contains(all, noise) {
			t.Errorf("the findings quote %q, about a part that worked:\n%s", noise, all)
		}
	}
}

// A src_prepare that dies after its last patch died of something else.
func TestCauseLines_KeepsWhatFollowsTheLastPatch(t *testing.T) {
	got := causeLines([]string{"* Applying a.patch ...", "[ ok ]", "* Running eautoreconf in '/w' ...", "configure.ac:3: error: undefined macro"})
	want := []string{"* Applying a.patch ...", "* Running eautoreconf in '/w' ...", "configure.ac:3: error: undefined macro"}
	if !slices.Equal(got, want) {
		t.Errorf("causeLines = %q, want %q", got, want)
	}
}
