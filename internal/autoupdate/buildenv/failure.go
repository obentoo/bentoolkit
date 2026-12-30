package buildenv

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// useChangeHeading is what emerge prints when a dependency needs a USE setting
// the environment's image does not have.
const useChangeHeading = "The following USE changes are necessary to proceed:"

// useChangeHint is what to do about it: the image's USE is fixed, and a refusal
// for it says nothing about the candidate.
const useChangeHint = "the image of this build environment has another USE for the package above; if this host has it as asked, prove the bump here with --build-backend host"

// maxFailureLines bounds what an error message quotes of emerge's output.
const maxFailureLines = 12

// headingPrefix starts the heading of a list whose entries are the cause: the
// unmet REQUIRED_USE, the USE or keyword change a dependency asks for.
const headingPrefix = "The following "

// emergeReasons are what emerge starts the line naming a failure's cause with.
// The last lines of its output are no substitute: a slot conflict is followed
// by the list of rebuilds and the news reminder, which name nothing.
var emergeReasons = []string{
	"!!! ",
	"[blocks ",
	"* ERROR: ",
	"emerge: there are no ",
	"All ebuilds that could satisfy ",
	headingPrefix,
	">>> Failed to ",
	"error: ",
}

// emergeNoise are lines emergeReasons matches that name no cause.
var emergeNoise = []string{
	"The following packages are causing rebuilds",
}

// failureLines picks the lines of a failed emerge that say why it failed, the
// first maxFailureLines of them, or nil when none is recognised. A slot
// conflict names the slot alone on the line after its heading, so a bare
// "cat/pkg:slot" line counts too. What a picked heading lists counts up to the
// blank line that ends it, without emerge's own comments: the heading alone
// left webkit-gtk's report without the USE flag it lacked (2026-12-25).
func failureLines(out []byte) []string {
	var picked []string
	listing := false
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case isFailureLine(line):
			listing = strings.HasPrefix(line, headingPrefix)
		case line == "":
			listing = false
			continue
		case !listing, strings.HasPrefix(line, "#"), strings.HasPrefix(line, "(see "):
			continue
		}
		if len(picked) == maxFailureLines {
			return append(picked, "...")
		}
		picked = append(picked, line)
	}
	return picked
}

func isFailureLine(line string) bool {
	for _, noise := range emergeNoise {
		if strings.HasPrefix(line, noise) {
			return false
		}
	}
	for _, reason := range emergeReasons {
		if strings.HasPrefix(line, reason) {
			return true
		}
	}
	return isBareSlot(line) || isMaskedPackage(line)
}

// isMaskedPackage reports whether line is one of the masked packages emerge
// lists, "- cat/pkg-version::repo (masked by: package.mask)".
func isMaskedPackage(line string) bool {
	return strings.HasPrefix(line, "- ") && strings.Contains(line, " (masked by: ")
}

// isBareSlot reports whether line is only "cat/pkg:slot".
func isBareSlot(line string) bool {
	pkg, slot, ok := strings.Cut(line, ":")
	return ok && slot != "" && strings.Count(pkg, "/") == 1 && !strings.ContainsAny(line, " \t()[]=<>\"'") &&
		!strings.HasPrefix(slot, "/")
}

// emergeFailure is what an error message says about a failed dependency
// install: the lines naming the cause, or the last lines when none is
// recognised, then the file holding the whole output. An output that cannot be
// kept says so there: it must not hide the failure being reported.
func (s *Session) emergeFailure(atom string, out []byte) string {
	detail := tail(out)
	if lines := failureLines(out); len(lines) > 0 {
		detail = "\n" + strings.Join(lines, "\n")
	}
	if strings.Contains(string(out), useChangeHeading) {
		detail += "\n" + useChangeHint
	}
	if s.logDir == "" || len(out) == 0 {
		return detail
	}
	path, err := keepOutput(s.logDir, atom, out)
	if err != nil {
		return detail + fmt.Sprintf("\n(the whole output could not be kept: %v)", err)
	}
	return detail + "\nwhole output: " + path
}

// keepOutput writes out to a file of dir named after atom, replacing the one an
// earlier run of the same atom left.
func keepOutput(dir, atom string, out []byte) (string, error) {
	name, _, _ := strings.Cut(strings.TrimPrefix(atom, "="), "::")
	path := filepath.Join(dir, strings.ReplaceAll(name, "/", "_")+"-dependencies.log")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("creating %s: %w", dir, err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		return "", fmt.Errorf("writing %s: %w", path, err)
	}
	return path, nil
}
