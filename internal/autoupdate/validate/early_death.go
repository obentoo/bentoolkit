package validate

import "strings"

// EarlyDeathCause says in one line why a build died before src_prepare, in the
// words of what killed it: the message `die` was called with, plus the
// unpacker's own when an archive would not open, or, when no phase had begun,
// Portage's last `!!!` line, the USE it refused or the sandbox's refusal. ""
// when the transcript carries none of them.
func EarlyDeathCause(transcript string) string {
	var lines []string
	for line := range strings.Lines(stripANSI(transcript)) {
		if line = strings.TrimSpace(line); line != "" {
			lines = append(lines, line)
		}
	}

	at := dieBannerIndex(lines)
	if at < 0 {
		return portageRefusal(lines)
	}
	msg := dieMessage(lines[at+1:])
	for i, line := range msg {
		msg[i] = strings.TrimSpace(strings.TrimPrefix(line, "*"))
	}
	cause := strings.Join(msg, " ")
	if tool := unpackerSaid(lines[:at]); cause != "" && tool != "" {
		cause += " (" + tool + ")"
	}
	return cause
}

// unpackerSaid is the first line printed after the last `>>> Unpacking '…'`
// marker: tar and gzip name the damage first and its consequences after.
func unpackerSaid(before []string) string {
	for i := len(before) - 1; i >= 0; i-- {
		if strings.HasPrefix(before[i], ">>> Unpacking '") {
			if i+1 < len(before) {
				return before[i+1]
			}
			break
		}
	}
	return ""
}

// requiredUseRefusal is the line before the constraints a build's USE breaks.
const requiredUseRefusal = "The following REQUIRED_USE flag constraints are unsatisfied:"

// portageRefusal is the last thing Portage, or the sandbox around it,
// complained about before any phase began. A distdir it may not write to is no
// complaint here: the sandbox mounts it read-only and every build prints that
// line.
func portageRefusal(lines []string) string {
	last := ""
	for i, line := range lines {
		said, ok := strings.CutPrefix(line, "!!! ")
		switch {
		case line == requiredUseRefusal && i+1 < len(lines):
			last = "REQUIRED_USE is not met: " + lines[i+1]
		case strings.HasPrefix(line, sandboxBinary+": "):
			last = line
		case !ok || strings.HasPrefix(said, "No write access to"), strings.HasPrefix(said, "Got:"), strings.HasPrefix(said, "Expected:"):
		case strings.HasPrefix(said, "Reason:") && last != "":
			last += " " + said
		default:
			last = said
		}
	}
	return last
}
