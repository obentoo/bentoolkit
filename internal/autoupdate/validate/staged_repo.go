package validate

import (
	"fmt"
	"path/filepath"
	"strings"
)

// StagedRepoSection returns the name Stage gave the staged tree of atom at
// version, and the repos.conf section that registers it at stagedRoot. A build
// environment that does not share this host's repository configuration
// registers the tree with it, under the same name the host would use.
func StagedRepoSection(stagedRoot, atom, version string) (name, section string, err error) {
	_, suffixedPkg, err := splitStagedAtom(atom)
	if err != nil {
		return "", "", err
	}
	location, err := filepath.Abs(stagedRoot)
	if err != nil {
		return "", "", fmt.Errorf("resolving the staged tree path %s: %w", stagedRoot, err)
	}
	name = stagedRepoNameAt(stagedRoot, suffixedPkg, version)
	return name, repoSection(name, location), nil
}

// repoSection is the repos.conf section that registers a tree of this run at
// location. The masters line is stage.go's own stagedMasters, taken apart
// rather than retyped: a section and the layout.conf written into the tree
// must not be able to name different masters.
func repoSection(name, location string) string {
	mastersKey, mastersValue, _ := strings.Cut(stagedMasters, "=")
	return fmt.Sprintf("[%s]\nlocation = %s\n%s = %s\n", name, location,
		strings.TrimSpace(mastersKey), strings.TrimSpace(mastersValue))
}
