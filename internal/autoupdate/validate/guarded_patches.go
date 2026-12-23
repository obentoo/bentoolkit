package validate

import (
	"math/bits"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/obentoo/bentoolkit/internal/common/ebuild"
)

// guardedPatch is a patch that this build's USE left out.
type guardedPatch struct {
	name   string // relative to files/ or to the distdir
	when   string // the USE tests around it, as bash prints them
	guards []useGuard
}

func (p guardedPatch) String() string { return path.Base(p.name) + " (" + p.when + ")" }

// useGuard is a condition around a command of an ebuild's function.
type useGuard struct {
	text  string
	tests []useTest
	// not inverts the condition: the command runs when it fails.
	not bool
	// opaque marks a condition that tests anything but USE.
	opaque bool
}

// useTest is one `use flag`; or joins it to the tests before it with || and not
// with &&.
type useTest struct {
	flag    string
	not, or bool
}

// useTestText matches a test at the start of a condition, and what joins the
// next one.
var useTestText = regexp.MustCompile(`^(! )?use (!?)([A-Za-z0-9][\w@+-]*)(?: (&&|\|\|) |$)`)

func newUseGuard(cond string) useGuard {
	g := useGuard{text: cond}
	or := false
	for rest := cond; rest != ""; {
		m := useTestText.FindStringSubmatch(rest)
		if m == nil {
			g.opaque = true
			break
		}
		g.tests = append(g.tests, useTest{flag: m[3], not: (m[1] == "") != (m[2] == ""), or: or})
		or, rest = m[4] == "||", rest[len(m[0]):]
	}
	return g
}

// inverted is the guard of the other branch.
func (g useGuard) inverted() useGuard {
	g.text, g.not = "! ( "+g.text+" )", !g.not
	return g
}

// holds evaluates the condition as bash does: left to right, && and || alike.
func (g useGuard) holds(use []string) bool {
	ok := true
	for _, t := range g.tests {
		passes := slices.Contains(use, t.flag) != t.not
		if t.or {
			ok = ok || passes
		} else {
			ok = ok && passes
		}
	}
	return ok != g.not
}

// listGuard is the condition the list before a command puts on it: "use a && "
// or "use a || ".
func listGuard(head string) useGuard {
	and, or := strings.LastIndex(head, " && "), strings.LastIndex(head, " || ")
	switch {
	case or > and:
		return newUseGuard(head[:or]).inverted()
	case and >= 0:
		return newUseGuard(head[:and])
	}
	return newUseGuard("")
}

// environmentUSE is the USE Portage saved with a build.
var environmentUSE = regexp.MustCompile(`(?m)^declare -x USE="([^"]*)"$`)

// patchSource is where a command names the first patch it applies.
var patchSource = regexp.MustCompile(`\$\{?(?:FILES|DIST)DIR\b`)

// leftOutPatches lists the patches that env's functions apply, from files/ or
// from the distdir, only under USE tests the build's USE does not pass. A patch
// in applied is not listed, nor one whose condition tests anything else. It also
// returns that USE.
//
// env is the ${T}/environment Portage saves. Bash printed its functions, one
// command a line with no comment and no continuation, and elif as a nested if,
// so lines are enough. Only a heredoc can upset the count of open blocks, and
// that ends with the function.
func leftOutPatches(env, pn, pvr string, applied []string) (patches []guardedPatch, use []string) {
	m := environmentUSE.FindStringSubmatch(env)
	if m == nil {
		return nil, nil
	}
	use = strings.Fields(m[1])
	add := func(name string, guards []useGuard) {
		p := guardedPatch{name: name, guards: guards}
		if ext := path.Ext(name); ext != ".patch" && ext != ".diff" || slices.Contains(applied, path.Base(name)) ||
			p.selectedBy(use) || slices.ContainsFunc(guards, func(g useGuard) bool { return g.opaque }) ||
			slices.ContainsFunc(patches, func(o guardedPatch) bool { return o.name == name }) {
			return
		}
		var tests []string
		for _, g := range guards {
			if strings.Contains(g.text, "||") {
				tests = append(tests, "( "+g.text+" )")
			} else if g.text != "" {
				tests = append(tests, g.text)
			}
		}
		p.when = strings.Join(tests, " && ")
		patches = append(patches, p)
	}

	var open []useGuard
	for line := range strings.Lines(env) {
		line = strings.TrimSuffix(strings.TrimRight(line, " \n"), ";")
		cmd := strings.TrimSpace(line)
		word, rest, _ := strings.Cut(cmd, " ")
		switch {
		case strings.HasPrefix(line, "}"):
			open = nil
		case word == "if":
			cond, whole := strings.CutSuffix(rest, "; then")
			g := newUseGuard(cond)
			g.opaque = g.opaque || !whole
			open = append(open, g)
		case word == "case":
			open = append(open, useGuard{opaque: true})
		case word == "else" && len(open) > 0:
			open = append(slices.Clone(open[:len(open)-1]), open[len(open)-1].inverted())
		case word == "fi" || word == "esac" || word == "}":
			open = open[:max(len(open)-1, 0)]
		case strings.HasSuffix(cmd, "{"):
			open = append(open, listGuard(cmd))
		default:
			at := patchSource.FindStringIndex(cmd)
			if at == nil {
				continue
			}
			guards := append(slices.Clone(open), listGuard(cmd[:at[0]]))
			for _, name := range slices.Concat(ebuild.FilesRefs([]byte(cmd), pn, pvr), ebuild.DistRefs([]byte(cmd), pn, pvr)) {
				add(name, guards)
			}
		}
	}
	return patches, use
}

func (p guardedPatch) selectedBy(use []string) bool {
	return !slices.ContainsFunc(p.guards, func(g useGuard) bool { return !g.holds(use) })
}

// maxGuardFlags bounds the search selecting makes for one patch.
const maxGuardFlags = 8

// selecting returns the changes to use, as the USE variable spells them, that
// make an ebuild apply patches, each with the fewest flags. A patch that needs
// the opposite of an earlier one is passed over.
func selecting(patches []guardedPatch, use []string) []string {
	var changes []string
	for _, p := range patches {
		var flags []string
		for _, g := range p.guards {
			for _, t := range g.tests {
				if !slices.Contains(flags, t.flag) {
					flags = append(flags, t.flag)
				}
			}
		}
		if need := fewestChanges(p, flags, use); !slices.ContainsFunc(need, func(c string) bool {
			opposite, off := strings.CutPrefix(c, "-")
			if !off {
				opposite = "-" + c
			}
			return slices.Contains(changes, opposite)
		}) {
			for _, c := range need {
				if !slices.Contains(changes, c) {
					changes = append(changes, c)
				}
			}
		}
	}
	return changes
}

// fewestChanges is the smallest set of flags to flip in use for p to be applied,
// or nil when there is none, or too many flags to look.
func fewestChanges(p guardedPatch, flags, use []string) []string {
	if len(flags) > maxGuardFlags {
		return nil
	}
	for size := 1; size <= len(flags); size++ {
		for set := 1; set < 1<<len(flags); set++ {
			if bits.OnesCount(uint(set)) != size {
				continue
			}
			flipped := slices.Clone(use)
			var changes []string
			for i, flag := range flags {
				if set&(1<<i) == 0 {
					continue
				}
				if at := slices.Index(flipped, flag); at >= 0 {
					flipped = slices.Delete(flipped, at, at+1)
					changes = append(changes, "-"+flag)
				} else {
					flipped = append(flipped, flag)
					changes = append(changes, flag)
				}
			}
			if p.selectedBy(flipped) {
				return changes
			}
		}
	}
	return nil
}
