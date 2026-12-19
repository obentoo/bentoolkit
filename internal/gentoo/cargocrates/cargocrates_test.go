package cargocrates

import (
	"reflect"
	"strings"
	"testing"
)

const (
	oldRmcp = "f68d9017aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	newRmcp = "3a03a841bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

func lockText(entries ...string) []byte {
	return []byte("version = 4\n\n[[package]]\nname = \"self\"\nversion = \"1.0.0\"\n" + strings.Join(entries, ""))
}

func registry(name, version string) string {
	return "\n[[package]]\nname = \"" + name + "\"\nversion = \"" + version +
		"\"\nsource = \"registry+https://github.com/rust-lang/crates.io-index\"\n"
}

func git(name, version, commit string) string {
	return "\n[[package]]\nname = \"" + name + "\"\nversion = \"" + version +
		"\"\nsource = \"git+https://example.org/repo?rev=x#" + commit + "\"\n"
}

func mustLock(t *testing.T, entries ...string) Lock {
	t.Helper()
	lock, err := ParseLock(lockText(entries...))
	if err != nil {
		t.Fatal(err)
	}
	return lock
}

func TestParseLock(t *testing.T) {
	if _, err := ParseLock([]byte("[[package]\nname=")); err == nil {
		t.Fatal("a malformed lock parsed as an empty one")
	}
	other := "\n[[package]]\nname = \"inhouse\"\nversion = \"1.0.0\"\nsource = \"registry+https://example.org/index\"\n"
	got := mustLock(t, registry("wasip2", "1.0.3+wasi-0.2.9"), git("rmcp", "3.12.1", newRmcp), other)
	want := Lock{Registry: []string{"wasip2-1.0.3+wasi-0.2.9"}, Git: []GitCrate{{"rmcp", "3.12.1", newRmcp}}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("lock = %+v, want %+v (no path member, no foreign registry)", got, want)
	}
}

func TestParseEbuild(t *testing.T) {
	e := ParseEbuild([]byte(`# CRATES="commented@9.9.9"
MY_CRATES="
	other@1.0.0
"
CRATES="
	windows_x86_64_gnu@0.52.6
	unicode-ident-1.0.12
"
CRATES+=" ${EXTRA_CRATES}"
RMCP_COMMIT="`+newRmcp+`"
declare -A GIT_CRATES=(
	# [gone]='https://example.org/gone;`+oldRmcp+`;gone-%commit%'
	[rmcp]="https://example.org/sdk;${RMCP_COMMIT};sdk-%commit%/crates/rmcp"
	[odd]='https://example.org/odd;$(ver_cut 1);odd'
)
MY_P="foo-v${PV}"
SRC_URI="https://example.org/${MY_P}-crates.tar.xz ${P}-r.tar.gz"
`), "foo", "1.2.3-r1")
	if want := []string{"windows_x86_64_gnu-0.52.6", "unicode-ident-1.0.12"}; !reflect.DeepEqual(e.Crates, want) {
		t.Errorf("Crates = %v, want %v", e.Crates, want)
	}
	if want := map[string]string{"rmcp": newRmcp}; !reflect.DeepEqual(e.Git, want) {
		t.Errorf("Git = %v, want %v", e.Git, want)
	}
	if len(e.Unresolved) != 2 {
		t.Errorf("Unresolved = %v, want the variable and the substitution", e.Unresolved)
	}
	if !e.Mentions("foo-v1.2.3-crates.tar.xz") {
		t.Error("a name built through MY_P and PV was not expanded")
	}
	if e.Mentions(oldRmcp) {
		t.Error("a commented commit counts as named")
	}
}

func TestParseEbuildWithoutCrates(t *testing.T) {
	e := ParseEbuild([]byte("CRATES=\"\"\ninherit cargo\n"), "foo", "1")
	if len(e.Crates)+len(e.Git)+len(e.Unresolved) != 0 {
		t.Fatalf("ebuild = %+v, want no crate", e)
	}
}

func TestCompare(t *testing.T) {
	ebuild := func(git map[string]string, crates ...string) Ebuild { return Ebuild{Crates: crates, Git: git} }
	tests := []struct {
		name    string
		lock    []string
		ebuild  Ebuild
		bundled []string
		want    Diff
	}{
		{"covered, with a crate the lock dropped", []string{registry("a", "1.0.0")}, ebuild(nil, "a-1.0.0", "gone-0.1.0"), nil, Diff{}},
		{"watchexec 2.9.1: stale patch versions", []string{registry("rand", "0.10.5"), registry("a", "1.0.0")},
			ebuild(nil, "a-1.0.0", "rand-0.10.4"), nil, Diff{MissingCrates: []string{"rand-0.10.5"}}},
		{"ai-memory 3.7.4: an old tarball lacks one crate", []string{registry("a", "1.0.0"), registry("serde_json", "1.0.157")},
			ebuild(nil, "top-1.0.0"), []string{"a-1.0.0", "serde_json-1.0.150"}, Diff{MissingCrates: []string{"serde_json-1.0.157"}}},
		{"codex 0.179.0: stale pin", []string{git("rmcp", "3.12.1", newRmcp)},
			ebuild(map[string]string{"rmcp": oldRmcp}), nil, Diff{StaleGit: []Stale{{"rmcp", oldRmcp, newRmcp}}}},
		{"rustdesk 1.5.4: new git crate", []string{git("default-net", "0.1.0", newRmcp)},
			ebuild(map[string]string{"rmcp": oldRmcp}), nil, Diff{MissingGit: []GitCrate{{"default-net", "0.1.0", newRmcp}}}},
		{"a git crate carried by the tarball", []string{git("rmcp", "3.12.1", newRmcp)}, ebuild(nil), []string{"rmcp-3.12.1"}, Diff{}},
		{"one crate at two commits", []string{git("rmcp", "3.12.1", oldRmcp), git("rmcp", "3.12.2", newRmcp)},
			ebuild(map[string]string{"rmcp": newRmcp}), nil, Diff{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Compare(mustLock(t, tt.lock...), tt.ebuild, tt.bundled)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("diff = %+v, want %+v", got, tt.want)
			}
		})
	}
}

// The crates of one repository share a checkout, so a sibling whose commit the
// ebuild already pins under another name is covered.
func TestCompareGitSibling(t *testing.T) {
	e := ParseEbuild([]byte("declare -A GIT_CRATES=(\n\t[rmcp]='https://example.org/sdk;"+newRmcp+";sdk'\n)\n"), "codex", "1")
	if d := Compare(mustLock(t, git("rmcp-macros", "3.12.1", newRmcp)), e, nil); !d.Empty() {
		t.Fatalf("diff = %+v, want none", d)
	}
}

func TestClosest(t *testing.T) {
	ours := mustLock(t, registry("a", "1.0.1"), registry("b", "2.0.0"), registry("c", "1.0.0"))
	var many []string
	for _, n := range strings.Fields("a b d e f g h i j k l m") {
		many = append(many, registry(n, "1.0.0"))
	}
	larger := mustLock(t, many...)
	example := mustLock(t, registry("z", "1.0.0"))
	e := Ebuild{Crates: []string{"a-1.0.0", "b-2.0.0", "c-1.0.0"}}

	// telegram-desktop: the largest lock belongs to another component.
	if got := Closest([]Lock{larger, example, ours}, e, nil, false); got != 2 {
		t.Errorf("Closest = %d, want the lock naming the ebuild's crates", got)
	}
	if got := Closest([]Lock{example, larger}, e, nil, false); got != -1 {
		t.Errorf("Closest = %d, want none: neither lock is the ebuild's", got)
	}
	stale := mustLock(t, registry("a", "9.0.0"), registry("b", "9.0.0"), registry("c", "9.0.0"))
	if got := Closest([]Lock{stale, ours}, e, nil, false); got != 1 {
		t.Errorf("Closest = %d, want the one sharing versions when names tie", got)
	}
	// With the crates tarball unread, only the pins tell the locks apart.
	pins := Ebuild{Git: map[string]string{"rmcp": oldRmcp}}
	big := mustLock(t, append(many, git("rmcp", "1.0.0", newRmcp))...)
	if got := Closest([]Lock{example, big}, pins, nil, true); got != 1 {
		t.Errorf("Closest = %d, want the lock holding the pinned crate", got)
	}
	if got := Closest([]Lock{big}, pins, nil, false); got != -1 {
		t.Errorf("Closest = %d, want none when the list is complete and shares one name", got)
	}
}

func TestBundledCrate(t *testing.T) {
	tests := map[string]string{
		"cargo_home/gentoo/aws-lc-rs-1.18.1/src/rsa/signature.rs": "aws-lc-rs-1.18.1",
		"./vendor/wasip2-1.0.3+wasi-0.2.9/Cargo.toml":             "wasip2-1.0.3+wasi-0.2.9",
		"foo-1.2.3-crates/serde-1.0.0.crate":                      "serde-1.0.0",
		"cargo_home/gentoo/":                                      "",
		"-1.2.3/x":                                                "",
	}
	for member, want := range tests {
		if got, ok := BundledCrate(member); got != want || ok != (want != "") {
			t.Errorf("BundledCrate(%q) = %q, %v, want %q", member, got, ok, want)
		}
	}
}
