package mirror

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

const replayBefore = `EAPI=8

PYTHON_COMPAT=( python3_{12..14} )
USE_RUBY="ruby32 ruby33"
inherit ruby-single

KEYWORDS="~amd64 ~arm64"

src_test() {
	local skip=(
		Test_a
	)
	if use X; then
		default
	fi
}

src_install() {
	# ::gentoo's own words
	dosym less.sh /usr/bin/vimpager
}
`

const replayOurs = `EAPI=8

# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.
PYTHON_COMPAT=( python3_{12..15} )
# BENTOO-DIVERGENCE: DEPEND - ruby34 added.
#
# Why it was added.
USE_RUBY="ruby32 ruby33 ruby34"
inherit ruby-single

# BENTOO-DIVERGENCE: KEYWORDS - ~amd64 only, ahead of ::gentoo.
KEYWORDS="~amd64"

src_test() {
	local skip=(
		# Hangs here.
		Test_hang
		Test_a
	)
	if use X; then
		default
	fi
}

src_install() {
	# ::gentoo's own words
	dosym less.sh /usr/bin/vimpager
}
`

func replay(before, ours, theirs string) (string, []string, error) {
	out, kept, err := Replay(Input{
		Ours: []byte(ours), OursPath: "ours.ebuild", Theirs: []byte(theirs), TheirsPath: "theirs.ebuild",
		Others: [][]byte{[]byte(before), []byte(theirs), []byte("elsewhere\n")}, Before: []byte(before),
	})
	return string(out), kept, err
}

func edit(t *testing.T, body string, pairs ...string) string {
	t.Helper()
	for i := 0; i < len(pairs); i += 2 {
		if strings.Count(body, pairs[i]) != 1 {
			t.Fatalf("setup: %q is not in the body once", pairs[i])
		}
		body = strings.Replace(body, pairs[i], pairs[i+1], 1)
	}
	return body
}

// ::gentoo's own changes come through, among them the one whose old text ours
// still had, and each declared divergence is back in its place.
func TestReplay_KeepsOursAndTakesGentoos(t *testing.T) {
	theirs := edit(t, replayBefore,
		"dosym less.sh", "dosym -r less.sh",
		"# ::gentoo's own words", "# ::gentoo's new words",
		"\tif use X; then\n\t\tdefault\n\tfi\n", "\tif use X; then\n\t\tdefault\n\tfi\n\tif use Y; then\n\t\tnew\n\tfi\n")
	got, kept, err := replay(replayBefore, replayOurs, theirs)
	if err != nil {
		t.Fatal(err)
	}
	want := edit(t, theirs,
		"PYTHON_COMPAT=( python3_{12..14} )\nUSE_RUBY=\"ruby32 ruby33\"\n",
		"# BENTOO-DIVERGENCE: IUSE - python3_15 added to PYTHON_COMPAT, nothing else.\nPYTHON_COMPAT=( python3_{12..15} )\n"+
			"# BENTOO-DIVERGENCE: DEPEND - ruby34 added.\n#\n# Why it was added.\nUSE_RUBY=\"ruby32 ruby33 ruby34\"\n",
		"\t\tTest_a\n", "\t\t# Hangs here.\n\t\tTest_hang\n\t\tTest_a\n")
	if got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if want := []string{`USE_RUBY="ruby32 ruby33 ruby34"`, "Test_hang"}; !slices.Equal(kept, want) {
		t.Errorf("kept %q, want %q", kept, want)
	}
}

func TestReplay_Refuses(t *testing.T) {
	// "elsewhere" is in ::gentoo's other versions only (Others of replay).
	for name, tc := range map[string]struct{ ours, theirs, why string }{
		"a line of another ::gentoo version": {
			edit(t, replayOurs, "\tdosym less.sh", "\telsewhere\n\tdosym less.sh"), replayBefore, "no comment of ours above it"},
		"::gentoo changed the replaced line": {
			replayOurs, edit(t, replayBefore, `"ruby32 ruby33"`, `"ruby33 ruby40"`), "changed the lines our divergence"},
		"a change of ours without a comment": {
			edit(t, replayOurs, "dosym less.sh", "dosym more.sh"), replayBefore, "no comment of ours above it"},
		"a line we dropped without a comment": {
			edit(t, replayOurs, "\tdosym less.sh /usr/bin/vimpager\n", ""), replayBefore, "no comment says why"},
		"a tag that names code elsewhere": {
			edit(t, replayOurs, "EAPI=8\n", "# BENTOO-DIVERGENCE: PATCHES - ours.\nEAPI=8\n"), replayBefore, "not directly below its comment"},
		"KEYWORDS explained over two lines": {
			edit(t, replayOurs, "ahead of ::gentoo.\n", "ahead of ::gentoo\n# since yesterday.\n"), replayBefore, "over several lines"},
		"::gentoo dropped a line we carry inside ours": {
			replayOurs, edit(t, replayBefore, "\t\tTest_a\n", ""), "dropped a line inside our divergence"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := replay(replayBefore, tc.ours, tc.theirs)
			if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), tc.why) || !strings.Contains(err.Error(), "theirs.ebuild") {
				t.Errorf("err = %v, want ErrRefused saying %q", err, tc.why)
			}
		})
	}
	if _, _, err := Replay(Input{Ours: []byte(replayOurs), Theirs: []byte(replayBefore)}); !errors.Is(err, ErrRefused) {
		t.Errorf("without a ::gentoo ebuild to compare with: err = %v, want ErrRefused", err)
	}
}
