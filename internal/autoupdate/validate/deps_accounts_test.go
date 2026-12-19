package validate

import "testing"

func TestOnlyAccountsMissing(t *testing.T) {
	cases := []struct {
		name    string
		missing []string
		want    bool
	}{
		{"obscura, 2026-12-14", []string{"acct-group/obscura-0"}, true},
		{"group and user", []string{"acct-group/x-0", "acct-user/x-0-r1"}, true},
		{"nothing missing", nil, false},
		{"a real library too", []string{"acct-group/x-0", "dev-libs/foo-1.0"}, false},
		{"a sibling candidate", []string{"acct-user/x-0" + siblingNote}, false},
		{"a blocker", []string{"acct-group/x-0" + blockerNote}, false},
	}
	for _, c := range cases {
		if got := OnlyAccountsMissing(c.missing); got != c.want {
			t.Errorf("%s: OnlyAccountsMissing(%q) = %v, want %v", c.name, c.missing, got, c.want)
		}
	}
}
