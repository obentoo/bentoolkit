package validate

import "testing"

// Some upstreams spell every dot of the version as an underscore in the
// archive name: dev-libs/boost 1.93.0 ships boost_1_93_0.tar.bz2. On
// 2026-12-12 the options gate of the boost 1.93.0 repair SKIPPED with "the
// only distfile present ... is boost_1_93_0.tar.bz2, which does not belong to
// version 1.93.0", because no spelling of the version carried underscores.

func TestFindDistfile_UnderscoredVersionIsThisVersion(t *testing.T) {
	pkgDir, distdir := s089vFixture(t, []string{"boost_1_93_0.tar.bz2"}, []string{"boost_1_93_0.tar.bz2"})
	s089vChosen(t, pkgDir, distdir, "1.93.0", "boost_1_93_0.tar.bz2")
}

func TestFindDistfile_UnderscoredOtherVersionIsDeclined(t *testing.T) {
	pkgDir, distdir := s089vFixture(t, []string{"boost_1_92_0.tar.bz2"}, []string{"boost_1_92_0.tar.bz2"})
	s089vDeclined(t, pkgDir, distdir, "1.93.0", "boost_1_92_0.tar.bz2")
}

func TestFindDistfile_UnderscoredLongerVersionIsDeclined(t *testing.T) {
	// 1_93_01 and 11_93_0 contain 1_93_0 but are other releases: the token
	// boundaries must still hold for the underscored spelling.
	for _, name := range []string{"boost_1_93_01.tar.bz2", "boost_11_93_0.tar.bz2"} {
		pkgDir, distdir := s089vFixture(t, []string{name}, []string{name})
		s089vDeclined(t, pkgDir, distdir, "1.93.0", name)
	}
}

func TestFindDistfile_UnderscoredAmongSeveralPicksThisVersion(t *testing.T) {
	names := []string{"boost_1_92_0.tar.bz2", "boost_1_93_0.tar.bz2"}
	pkgDir, distdir := s089vFixture(t, names, names)
	s089vChosen(t, pkgDir, distdir, "1.93.0", "boost_1_93_0.tar.bz2")
}
