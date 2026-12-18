package autoupdate

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

const testTagObject = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

// tagGraduationServer serves a GitHub-shaped repository: the commit list (the
// HEAD commit, or the older one when asked with until=), the tag listing at
// /repos/o/r/git/refs/tags, and the annotated tag object testTagObject, which
// points at tagObjectCommit.
func tagGraduationServer(t *testing.T, head, older, tags []byte, tagObjectCommit string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/repos/o/r/git/refs/tags":
			_, _ = w.Write(tags)
		case r.URL.Path == "/repos/o/r/git/tags/"+testTagObject:
			_, _ = w.Write([]byte(`{"sha":"` + testTagObject + `","object":{"sha":"` + tagObjectCommit + `","type":"commit"}}`))
		case strings.HasSuffix(r.URL.Path, "/commits") && r.URL.Query().Get("until") != "":
			_, _ = w.Write(older)
		case strings.HasSuffix(r.URL.Path, "/commits"):
			_, _ = w.Write(head)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func tagGraduationCfg(base string) registry.PackageConfig {
	cfg := tagCfg()
	cfg.URL = base + "/repos/o/r/commits?sha=main&per_page=50"
	cfg.BaseURL = base + "/repos/o/r/git/refs/tags"
	return cfg
}

// The graduation commit predates the newest tag: it keeps the installable
// snapshot's base instead of adopting the tag that only exists upstream NOW.
// This is the 2026-12-18 vulkan-headers relabel (27673755 -> 1.4.372_p20261210).
func TestGraduationTarget_KeepsTheBaseWhenTheTagCameLater(t *testing.T) {
	const pkg = "dev-util/vulkan-headers"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	head := makeGHCommits(struct{ sha, date, msg string }{testSHA40, "2026-12-18T03:52:01Z", "Update for Vulkan-Docs 1.4.372"})
	older := makeGHCommits(struct{ sha, date, msg string }{testSHA40b, "2026-12-10T08:00:00Z", "older"})
	tags := mustJSON(t, []any{ghRef("v1.4.372", testSHA40, "commit"), ghRef("v1.4.371", "cccccccccccccccccccccccccccccccccccccccc", "commit")})
	srv := tagGraduationServer(t, head, older, tags, "")

	c := newGraduationChecker(t, pkg, "1.4.371_p20261201", tagGraduationCfg(srv.URL), cooldownEmptyBlock, now)
	if _, err := c.CheckPackage(t.Context(), pkg, true); err != nil {
		t.Fatalf("CheckPackage: %v", err)
	}
	upd, ok := c.pending.Get(pkg)
	if !ok {
		t.Fatal("no pending entry")
	}
	if upd.NewVersion != "1.4.372" {
		t.Errorf("candidate = %s, want 1.4.372 (HEAD is the tag)", upd.NewVersion)
	}
	if upd.GraduateVersion != "1.4.371_p20261210" || upd.GraduateCommit != testSHA40b {
		t.Errorf("graduation = %s @ %s, want 1.4.371_p20261210 @ the older commit", upd.GraduateVersion, upd.GraduateCommit)
	}
}

// A graduation commit that IS the newest tag is that release, so it adopts it.
func TestGraduationTarget_AdoptsAnExactTag(t *testing.T) {
	const pkg = "dev-util/vulkan-headers"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	head := makeGHCommits(struct{ sha, date, msg string }{testSHA40, "2026-12-18T03:52:01Z", "head"})
	older := makeGHCommits(struct{ sha, date, msg string }{testSHA40b, "2026-12-10T08:00:00Z", "Update for Vulkan-Docs 1.4.372"})
	tags := mustJSON(t, []any{ghRef("v1.4.372", testSHA40b, "commit")})
	srv := tagGraduationServer(t, head, older, tags, "")

	c := newGraduationChecker(t, pkg, "1.4.371_p20261201", tagGraduationCfg(srv.URL), cooldownEmptyBlock, now)
	if _, err := c.CheckPackage(t.Context(), pkg, true); err != nil {
		t.Fatalf("CheckPackage: %v", err)
	}
	upd, _ := c.pending.Get(pkg)
	if upd.GraduateVersion != "1.4.372" {
		t.Errorf("graduation = %s, want 1.4.372 (the older commit is the tag)", upd.GraduateVersion)
	}
}

// base_from = "file" reads the default branch as it is now, never the older
// commit: the graduation keeps the installable base.
func TestGraduationBase(t *testing.T) {
	for name, tc := range map[string]struct {
		from string
		info commitInfo
		want string
	}{
		"tag, not exact":   {from: "tag", info: commitInfo{NewBase: "1.4.372"}, want: ""},
		"tag, exact":       {from: "tag", info: commitInfo{NewBase: "1.4.372", BaseIsExactTag: true}, want: "1.4.372"},
		"file":             {from: "file", info: commitInfo{NewBase: "1.4.372"}, want: ""},
		"commit_message":   {from: "commit_message", info: commitInfo{NewBase: "1.4.372"}, want: "1.4.372"},
		"legacy, no field": {from: "", info: commitInfo{NewBase: "1.4.372"}, want: "1.4.372"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg := registry.PackageConfig{BaseFrom: tc.from}
			if got := graduationBase(&cfg, &tc.info); got != tc.want {
				t.Errorf("graduationBase = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSnapshotDate(t *testing.T) {
	for v, want := range map[string]string{
		"1.4.371_p20261210":    "20261210",
		"1.4.371_p20261210-r1": "20261210",
		"27.0.0_pre20261218":   "20261218",
		"1.4.372":              "",
		"3.26.6_p5":            "",
		"0.1.0_p20261204":      "20261204",
		"1.3.14_p20210810-r5":  "20210810",
		"2.0_pre20261218abc":   "",
	} {
		if got := snapshotDate(v); got != want {
			t.Errorf("snapshotDate(%q) = %q, want %q", v, got, want)
		}
	}
}

// A higher version whose commit is not newer is refused: the same commit
// renamed (vulkan-headers) or an older one (vulkan-loader), both 2026-12-18.
func TestGraduationSkip_TargetMustBeALaterSnapshot(t *testing.T) {
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		current, target string
		refused         bool
	}{
		"same commit, new base": {current: "1.4.371_p20261210", target: "1.4.372_p20261210", refused: true},
		"older commit":          {current: "1.4.371_p20261215", target: "1.4.372_p20261210", refused: true},
		"later commit":          {current: "1.4.371_p20261210", target: "1.4.371_p20261211", refused: false},
		"release target":        {current: "1.4.371_p20261210", target: "1.4.372", refused: false},
	} {
		t.Run(name, func(t *testing.T) {
			why := graduationSkip(dir, "dev-util/vulkan-loader", tc.current, PendingUpdate{GraduateVersion: tc.target})
			if tc.refused && !strings.Contains(why, "not a later snapshot") {
				t.Errorf("graduationSkip(%s -> %s) = %q, want refused as not a later snapshot", tc.current, tc.target, why)
			}
			if !tc.refused && why != "" {
				t.Errorf("graduationSkip(%s -> %s) = %q, want attempted", tc.current, tc.target, why)
			}
		})
	}
}

// The highest tag is annotated: its object is dereferenced, and a HEAD that is
// the tagged commit gets the bare release version (Vulkan-Headers v1.4.372).
func TestBaseFromTag_AnnotatedHighestTagIsDereferenced(t *testing.T) {
	const pkg = "dev-util/vulkan-headers"
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	head := makeGHCommits(struct{ sha, date, msg string }{testSHA40, "2026-12-18T03:52:01Z", "Update for Vulkan-Docs 1.4.372"})
	tags := mustJSON(t, []any{ghRef("v1.4.372", testTagObject, "tag")})

	for name, tc := range map[string]struct {
		objectCommit, want string
	}{
		"tag object points at HEAD":   {objectCommit: testSHA40, want: "1.4.372"},
		"tag object points elsewhere": {objectCommit: testSHA40b, want: "1.4.372_p20261218"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := tagGraduationServer(t, head, head, tags, tc.objectCommit)
			c := newGraduationChecker(t, pkg, "1.4.371_p20261201", tagGraduationCfg(srv.URL), "", now)
			result, err := c.CheckPackage(t.Context(), pkg, true)
			if err != nil {
				t.Fatalf("CheckPackage: %v", err)
			}
			if result.UpstreamVersion != tc.want {
				t.Errorf("UpstreamVersion = %q, want %q", result.UpstreamVersion, tc.want)
			}
		})
	}
}
