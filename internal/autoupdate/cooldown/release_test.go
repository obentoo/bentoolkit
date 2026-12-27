package cooldown

import (
	"reflect"
	"testing"
	"time"
)

func TestRelease(t *testing.T) {
	entries := func() []Entry {
		return []Entry{
			{Package: "a/x", Version: "1.0"}, {Package: "a/x", Version: "2.0"},
			{Package: "b/l", Version: "3", Group: "b/l,b/m"}, {Package: "b/m", Version: "4", Group: "b/l,b/m"},
			{Package: "c/y", Version: "1.0", Line: "c/y"}, {Package: "c/y", Version: "1.1", Line: "c/y@lts"},
			{Package: "c/y", Version: "2.0", Line: "c/y"}, {Package: "c/y", Version: "3.0", Line: "c/y"},
		}
	}
	cases := []struct {
		name, pkg, version string
		want               []Lift
		left               int
	}{
		{"an unknown line is the same line", "a/x", "2.0", []Lift{{"a/x", "1.0", "superseded"}, {"a/x", "2.0", "why"}}, 6},
		{"the whole group", "b/m", "4", []Lift{{"b/l", "3", "why"}, {"b/m", "4", "why"}}, 6},
		{"not in the block", "b/m", "5", nil, 8},
		{"the older ones of its line go with it", "c/y", "2.0", []Lift{{"c/y", "1.0", "superseded"}, {"c/y", "2.0", "why"}}, 6},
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

// An advisory on the latest version of a coupled pair takes both of its members,
// and the maturing pair, which it made pointless.
func TestRelease_TheLatestOfAGroupTakesTheMaturingOnesWithIt(t *testing.T) {
	const group = "b/l,b/m"
	at := func(d int) time.Time { return time.Date(2026, 11, d, 0, 0, 0, 0, time.UTC) }
	pair := func() *Block {
		return &Block{Days: 7, Entries: []Entry{
			{Package: "b/l", Version: "1", Line: "b/l", Group: group, Since: at(1)}, {Package: "b/l", Version: "2", Line: "b/l", Group: group, Since: at(4)},
			{Package: "b/m", Version: "1", Line: "b/m", Group: group, Since: at(1)}, {Package: "b/m", Version: "2", Line: "b/m", Group: group, Since: at(4)},
		}}
	}
	b := pair()
	want := []Lift{{"b/l", "1", "superseded"}, {"b/l", "2", "why"}, {"b/m", "1", "superseded"}, {"b/m", "2", "why"}}
	if got := b.Release("b/l", "2", "why"); !reflect.DeepEqual(got, want) || len(b.Entries) != 0 {
		t.Errorf("Release(2) = %+v, left %+v; want %+v and nothing", got, b.Entries, want)
	}
	b = pair()
	want = []Lift{{"b/l", "1", "why"}, {"b/m", "1", "why"}}
	if got := b.Release("b/m", "1", "why"); !reflect.DeepEqual(got, want) || len(b.Entries) != 2 {
		t.Errorf("Release(1) = %+v, left %+v; want %+v and the newer pair", got, b.Entries, want)
	}
}
