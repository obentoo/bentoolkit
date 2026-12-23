package validate

import (
	"context"
	"fmt"
	"os/exec"
	"path"
	"regexp"
	"strings"
)

// eapplyDie is eapply's die message: patch(1)'s arguments and the file, each
// quoted by bash.
var eapplyDie = regexp.MustCompile(`(?m)^\s*\*\s+patch .*failed with '([^']+)'`)

// PatchFailureWithoutDependencies runs the candidate up to src_prepare on a
// host that lacks its build dependencies, and returns the gates of a candidate
// whose patch no longer applies. ok is false for every other outcome.
//
// Waiting for the dependencies hides that failure until they are installed,
// though nothing installed here can make a patch match the new sources: the
// sources and the patch both come with the candidate. Only eapply's own die
// message in the prepare phase counts. Any other death may be the missing
// dependency, and a run that got through src_prepare is not a PASS to report:
// a PASS beside declined gates would publish a bump this host never built.
func PatchFailureWithoutDependencies(ctx context.Context, req BuildRequest, deps BuildDeps) (gates []GateResult, ok bool) {
	depth := req.Depth
	if depth < DepthPatches {
		return nil, false
	}
	req.Depth = DepthPatches

	var transcript string
	run := deps.attachedRunner()
	deps.RunAttached = func(cmd *exec.Cmd) ([]byte, error) {
		out, err := run(cmd)
		transcript = stripANSI(string(out))
		return out, err
	}
	probed, err := RunBuildGates(ctx, req, deps)
	if err != nil {
		return nil, false
	}
	patch := failedPatch(transcript)
	if patch == "" {
		return nil, false
	}
	for _, failed := range probed {
		if failed.Gate != GatePatches || failed.Outcome != OutcomeFailed {
			continue
		}
		failed.Reason = fmt.Sprintf("%s no longer applies; %s", patch, failed.Reason)
		failed.Declined = DeclineCandidate
		gates = declinedGates(depth, fmt.Sprintf("not run: %s no longer applies (see the %s gate)", patch, GatePatches), DeclineCandidate)
		for i := range gates {
			if gates[i].Gate == GatePatches {
				gates[i] = failed
			}
		}
		return gates, true
	}
	return nil, false
}

// failedPatch is the name of the patch eapply died on in src_prepare, or "".
func failedPatch(transcript string) string {
	if !strings.Contains(transcript, "failed (prepare phase)") {
		return ""
	}
	m := eapplyDie.FindStringSubmatch(transcript)
	if m == nil {
		return ""
	}
	return path.Base(m[1])
}

// patchChatter is what patch and eapply print about the part that worked.
var patchChatter = regexp.MustCompile(`^(?:Hunk #\d+ succeeded at .*|patching file .*|\[ (?:ok|!!) \])$`)

// causeLines drops from a failed src_prepare's output everything about patches
// that applied: the announcements before the last one, and patchChatter. It used
// to take up most of the excerpt and push the hunk that failed out of it.
func causeLines(window []string) []string {
	first := 0
	for i, line := range window {
		if _, ok := appliedPatch(line); ok {
			first = i
		}
	}
	var kept []string
	for _, line := range window[first:] {
		if !patchChatter.MatchString(line) {
			kept = append(kept, line)
		}
	}
	return kept
}
