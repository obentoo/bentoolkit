package cooldown

import (
	"reflect"
	"testing"
)

func TestRelease(t *testing.T) {
	entries := func() []Entry {
		return []Entry{
			{Package: "a/x", Version: "1.0"}, {Package: "a/x", Version: "2.0"},
			{Package: "b/l", Version: "3", Group: "b/l,b/m"}, {Package: "b/m", Version: "4", Group: "b/l,b/m"},
		}
	}
	cases := []struct {
		name, pkg, version string
		want               []Lift
		left               int
	}{
		{"only the named version", "a/x", "2.0", []Lift{{"a/x", "2.0", "why"}}, 3},
		{"the whole group", "b/m", "4", []Lift{{"b/l", "3", "why"}, {"b/m", "4", "why"}}, 2},
		{"not in the block", "b/m", "5", nil, 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := &Block{Days: 7, Entries: entries()}
			if got := b.Release(tc.pkg, tc.version, "why"); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("Release = %+v, want %+v", got, tc.want)
			}
			if len(b.Entries) != tc.left {
				t.Errorf("%d entries left, want %d", len(b.Entries), tc.left)
			}
		})
	}
}
