package autoupdate

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/advisory"
	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// StubAdvisoryFinder stands in for advisory.Finder: it answers every lookup
// with answer (ids filling its Fixes) and err, and records what it was asked.
type StubAdvisoryFinder struct {
	ids    []string
	answer advisory.Answer
	err    error

	mu    sync.Mutex
	calls []string // "url current candidate"
}

func (s *StubAdvisoryFinder) Lookup(_ context.Context, recordURL, current, candidate string) (advisory.Answer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.calls = append(s.calls, recordURL+" "+current+" "+candidate)
	answer := s.answer
	answer.Fixes = append(answer.Fixes, s.ids...)
	return answer, s.err
}

// A version that fixes an advisory is promoted unmasked with the ids as the
// reason; no evidence or a failed lookup masks it as usual; a commit-tracked
// line and an overlay without the cooldown block are never looked up.
func TestCooldownApply_SecurityAdvisoryExemption(t *testing.T) {
	const pkg = "app-misc/cooldown-advisory"
	const upstream = "https://api.github.com/repos/acme/tool/releases/latest"
	cases := map[string]struct {
		finder    *StubAdvisoryFinder
		track     string
		mask      string
		wantWhy   string
		wantEntry bool
		wantCalls int
		wantWarn  bool
		wantLog   string // the start of a message the log must hold
	}{
		"advisory fixed": {
			finder:  &StubAdvisoryFinder{ids: []string{"CVE-2026-1111", "GHSA-2345-6789-cfgh"}},
			mask:    cooldownEmptyBlock,
			wantWhy: "security advisory CVE-2026-1111, GHSA-2345-6789-cfgh", wantCalls: 1,
		},
		"ids found beside a failed source still count": {
			finder:  &StubAdvisoryFinder{ids: []string{"CVE-2026-1111"}, err: errors.New("HTTP 401")},
			mask:    cooldownEmptyBlock,
			wantWhy: "security advisory CVE-2026-1111", wantCalls: 1, wantWarn: true,
		},
		"no evidence": {
			finder: &StubAdvisoryFinder{},
			mask:   cooldownEmptyBlock, wantEntry: true, wantCalls: 1,
		},
		"lookup failed: masked, warned": {
			finder: &StubAdvisoryFinder{err: errors.New("dial tcp: timeout")},
			mask:   cooldownEmptyBlock, wantEntry: true, wantCalls: 1, wantWarn: true,
		},
		"affected without a known fix: masked, warned": {
			finder: &StubAdvisoryFinder{answer: advisory.Answer{Unfixed: []string{"CVE-2026-1111"}}},
			mask:   cooldownEmptyBlock, wantEntry: true, wantCalls: 1, wantLog: "cooldown: an advisory lists the current version as affected",
		},
		"nobody to ask: masked, said": {
			finder: &StubAdvisoryFinder{answer: advisory.Answer{NoSource: true}},
			mask:   cooldownEmptyBlock, wantEntry: true, wantCalls: 1, wantLog: "cooldown: no advisory source",
		},
		"commit-tracked line is not looked up": {
			finder: &StubAdvisoryFinder{ids: []string{"CVE-2026-1111"}},
			track:  "commit", mask: cooldownEmptyBlock, wantEntry: true,
		},
		"no cooldown block, no lookup": {
			finder: &StubAdvisoryFinder{ids: []string{"CVE-2026-1111"}},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfgs := map[string]registry.PackageConfig{pkg: {URL: upstream, Track: tc.track}}
			f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.1"}}, nil, cfgs, tc.mask,
				WithApplierAdvisories(tc.finder))
			r := applyOne(t, f, pkg)
			if !r.Success {
				t.Fatalf("the apply failed: %v", r.Error)
			}
			if tc.mask != "" {
				if _, masked := entryFor(f.block(t), pkg, "1.1"); masked != tc.wantEntry {
					t.Errorf("masked = %v, want %v:\n%s", masked, tc.wantEntry, f.mask(t))
				}
			}
			if r.CooldownSkipped != tc.wantWhy {
				t.Errorf("CooldownSkipped = %q, want %q", r.CooldownSkipped, tc.wantWhy)
			}
			if len(tc.finder.calls) != tc.wantCalls {
				t.Fatalf("lookups = %v, want %d", tc.finder.calls, tc.wantCalls)
			}
			if tc.wantCalls > 0 && tc.finder.calls[0] != upstream+" 1.0 1.1" {
				t.Errorf("lookup = %q, want the record url with current and candidate", tc.finder.calls[0])
			}
			if got := advisoryWarned(f.logs); got != tc.wantWarn {
				t.Errorf("warned = %v, want %v", got, tc.wantWarn)
			}
			for _, msg := range []string{"cooldown: an advisory lists the current version as affected", "cooldown: no advisory source"} {
				if got := loggedPrefix(f.logs, msg); got != (msg == tc.wantLog) {
					t.Errorf("logged %q = %v, want %v", msg, got, msg == tc.wantLog)
				}
			}
		})
	}
}

// --urgent wins before any request is sent.
func TestCooldownApply_UrgentSkipsTheAdvisoryLookup(t *testing.T) {
	const pkg = "app-misc/cooldown-advisory-urgent"
	finder := &StubAdvisoryFinder{ids: []string{"CVE-2026-1111"}}
	cfgs := map[string]registry.PackageConfig{pkg: {URL: "https://pypi.org/pypi/x/json"}}
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0", "1.1"}}, nil, cfgs, cooldownEmptyBlock,
		WithApplierUrgent([]string{pkg}), WithApplierAdvisories(finder))
	r := applyOne(t, f, pkg)
	if !r.Success || r.CooldownSkipped != "urgent" || len(finder.calls) != 0 {
		t.Errorf("Success=%v CooldownSkipped=%q lookups=%v; want urgent with no lookup", r.Success, r.CooldownSkipped, finder.calls)
	}
}

// loggedPrefix reports whether the sink holds a message starting with prefix.
func loggedPrefix(s *cooldownLogSink, prefix string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if strings.HasPrefix(r.msg, prefix) {
			return true
		}
	}
	return false
}

// advisoryWarned reports whether the sink holds the lookup's WARN.
func advisoryWarned(s *cooldownLogSink) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.records {
		if r.level == slog.LevelWarn && r.msg == "cooldown: security advisory lookup incomplete" {
			return true
		}
	}
	return false
}
