package ebuild

import (
	"slices"
	"testing"
)

func TestFileRefs_ReadsEverySpellingAndLeavesOutWhatOnlyBashCanExpand(t *testing.T) {
	body := []byte(`
PATCHES=(
	"${FILESDIR}"/${PN}-9.6-gcc16.patch
	"${FILESDIR}/${P}-build.patch"
	$FILESDIR/$PN-plain.patch
	"${FILESDIR}"/${PF}-revision.patch
	"${FILESDIR}"/${PN}-9.6-gcc16.patch
	"${DISTDIR}/${PN}-9.6.2-PR290.patch"
)
	eapply "${FILESDIR}"/${PN}-*.patch
	eapply "${FILESDIR}"/${MY_P}-unknown.patch
	doins "${FILESDIR}"/../metadata.xml
	newconfd "${FILESDIR}"/openrc/${PN}.confd-${PV} ${PN}
	eapply "${DISTDIR}"/$PN-$PV.diff
`)
	files := []string{
		"vtk-9.6-gcc16.patch", "vtk-9.7.2-build.patch", "vtk-plain.patch", "vtk-9.7.2-r1-revision.patch", "openrc/vtk.confd-9.7.2",
	}
	if got := FilesRefs(body, "vtk", "9.7.2-r1"); !slices.Equal(got, files) {
		t.Errorf("files/ names\n  %q, want\n  %q", got, files)
	}
	if got, want := DistRefs(body, "vtk", "9.7.2-r1"), []string{"vtk-9.6.2-PR290.patch", "vtk-9.7.2.diff"}; !slices.Equal(got, want) {
		t.Errorf("distfiles %q, want %q", got, want)
	}
}
