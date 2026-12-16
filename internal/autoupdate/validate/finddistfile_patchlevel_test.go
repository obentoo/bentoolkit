package validate

// A Gentoo _pN suffix is the upstream release number after a dash:
// www-client/librewolf 162.0.1_p1 ships librewolf-162.0.1-1.source.tar.gz. On
// 2026-12-16 the options gate of that bump reported "none of the 3 distfiles
// ... carries version 162.0.1_p1" with the archive sitting in the staged
// distdir, because no spelling of the version turned _p1 into -1.

import "testing"

func TestFindDistfile_PatchLevelAsDashIsThisVersion(t *testing.T) {
	name := "librewolf-162.0.1-1.source.tar.gz"
	pkgDir, distdir := s089vFixture(t, []string{name}, []string{name})
	s089vChosen(t, pkgDir, distdir, "162.0.1_p1", name)
}

func TestFindDistfile_PatchLevelOtherReleaseIsDeclined(t *testing.T) {
	for _, name := range []string{"librewolf-162.0.1-2.source.tar.gz", "librewolf-162.0.1-11.source.tar.gz"} {
		pkgDir, distdir := s089vFixture(t, []string{name}, []string{name})
		s089vDeclined(t, pkgDir, distdir, "162.0.1_p1", name)
	}
}
