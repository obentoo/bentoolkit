package validate

import (
	"fmt"
	"path/filepath"
	"strings"
)

// stagedSlotSeparator replaces the ':' of a ":slot" suffix in the directory a
// key's staged trees live under.
//
// The ':' cannot stay: the staged tree is the build fixer's own directory, and
// that path is spliced into Claude Code permission rules, whose alphabet
// (llm.CheckAgentDir) refuses ':' because it has a meaning of its own in a Bash
// rule ("Bash(npm:*)"). Every slotted key — net-libs/nodejs:26,
// net-libs/webkit-gtk:4.1 — was refused its build fixer (2026-12-02).
//
// '.' keeps the name unambiguous: PMS allows only [A-Za-z0-9+_-] in a package
// name, so the first '.' before any '@' can only be the slot separator, and
// stagedDirName refuses a package name that carries one. '@' already separates
// a label and passes the rule alphabet unchanged.
const stagedSlotSeparator = "."

// stagedDirName turns the suffixed package half of a registry key ("nodejs:26",
// "webkit-gtk:4.1@lts", "zed@stable") into the directory name its staged trees
// live under ("nodejs.26", "webkit-gtk.4.1@lts", "zed@stable").
func stagedDirName(suffixedPkg string) (string, error) {
	head, label, hasLabel := strings.Cut(suffixedPkg, "@")
	name, slot, hasSlot := strings.Cut(head, ":")
	if strings.Contains(name, stagedSlotSeparator) {
		return "", fmt.Errorf("the package name %q contains %q, which PMS does not allow and which would make its staging directory ambiguous with a slotted key's",
			name, stagedSlotSeparator)
	}
	dir := name
	if hasSlot {
		dir += stagedSlotSeparator + slot
	}
	if hasLabel {
		dir += "@" + label
	}
	return dir, nil
}

// StagedPackageDir is the directory holding every staged tree of one registry
// key: <stagingRoot>/<category>/<package directory>, where the package
// directory is the key's package half with a ":slot" written as ".slot".
// StagedTreePath adds the version below it; the repair bundle lookup lists it.
func StagedPackageDir(stagingRoot, key string) (string, error) {
	category, suffixedPkg, err := splitStagedAtom(key)
	if err != nil {
		return "", err
	}
	dir, err := stagedDirName(suffixedPkg)
	if err != nil {
		return "", fmt.Errorf("staging %q: %w", key, err)
	}
	return filepath.Join(stagingRoot, category, dir), nil
}

// StagedKeyFromDir is StagedPackageDir read backwards: the registry key whose
// staged trees live under <category>/<dirName>. It reports false for a
// directory written by bentoolkit 0.50.3 or older, whose name still carries the
// slot's ':' — that layout is no longer looked up, because a tree under it
// cannot host the build fixer anyway; rerunning --check restages the bump
// under the current name.
func StagedKeyFromDir(category, dirName string) (string, bool) {
	head, label, hasLabel := strings.Cut(dirName, "@")
	if strings.Contains(head, ":") {
		return "", false
	}
	head = strings.Replace(head, stagedSlotSeparator, ":", 1)
	key := category + "/" + head
	if hasLabel {
		key += "@" + label
	}
	return key, true
}
