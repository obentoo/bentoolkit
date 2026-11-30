package cooldown_test

import (
	"slices"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
)

func TestOutsideBlock(t *testing.T) {
	text := "# hand masks\n>=dev-util/mdds-4\n" +
		"# BEGIN bentoo-cooldown format=1 days=7\n" +
		"# cooldown since=2026-11-05T00:00:00Z origin=autoupdate\n" +
		"=app-misc/foo-2.0\n" +
		"# END bentoo-cooldown\n" +
		">=dev-libs/libixion-0.21\n"
	got := cooldown.OutsideBlock(text)
	want := []string{"# hand masks", ">=dev-util/mdds-4", ">=dev-libs/libixion-0.21", ""}
	if !slices.Equal(got, want) {
		t.Errorf("OutsideBlock = %q, want %q", got, want)
	}

	// A block with no END line runs to the end: nothing after BEGIN is a hand mask.
	if got := cooldown.OutsideBlock("=a/b-1\n# BEGIN bentoo-cooldown\n=c/d-2\n"); !slices.Equal(got, []string{"=a/b-1"}) {
		t.Errorf("unterminated block: OutsideBlock = %q", got)
	}
}
