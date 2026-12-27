package autoupdate

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/common/tui"
)

func TestGraduationURL(t *testing.T) {
	until := time.Date(2026, 11, 1, 9, 0, 0, 0, time.UTC)
	for raw, want := range map[string]string{
		"https://api.github.com/repos/o/r/commits?sha=main&per_page=50":                               "until=2026-11-01T09%3A00%3A00Z",
		"https://gitlab.freedesktop.org/api/v4/projects/mesa%2Fmesa/repository/commits?ref_name=main": "until=2026-11-01T09%3A00%3A00Z",
		"https://api.github.com/repos/o/r/commits?sha=main&until=2020-01-01T00:00:00Z":                "until=2026-11-01T09%3A00%3A00Z",
		"https://api.github.com/repos/o/r/commits/main":                                               "",
		"https://example.org/releases.json":                                                           "",
		"not a url":                                                                                   "",
	} {
		got, ok := graduationURL(raw, until)
		if want == "" {
			if ok {
				t.Errorf("graduationURL(%q) = %q, want refused", raw, got)
			}
			continue
		}
		if !ok || !strings.Contains(got, want) || strings.Count(got, "until=") != 1 {
			t.Errorf("graduationURL(%q) = %q (%v), want one %s", raw, got, ok, want)
		}
		if strings.Contains(raw, "mesa%2Fmesa") && !strings.Contains(got, "mesa%2Fmesa") {
			t.Errorf("graduationURL lost the escaped project path: %q", got)
		}
	}
}

// graduationServer answers a GitHub commit list: the HEAD commit, or, when
// asked with until=, the older commit — and records the until it was asked.
func graduationServer(t *testing.T, head, older []byte) (*httptest.Server, *string) {
	t.Helper()
	var mu sync.Mutex
	asked := new(string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if u := r.URL.Query().Get("until"); u != "" {
			mu.Lock()
			*asked = u
			mu.Unlock()
			_, _ = w.Write(older)
			return
		}
		_, _ = w.Write(head)
	}))
	t.Cleanup(srv.Close)
	return srv, asked
}

func newGraduationChecker(t *testing.T, pkg, current string, cfg registry.PackageConfig, mask string, now time.Time) *Checker {
	t.Helper()
	overlayDir := t.TempDir()
	if mask != "" {
		if err := os.MkdirAll(filepath.Join(overlayDir, "profiles"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(overlayDir, "profiles", "package.mask"), []byte(mask), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	c, err := NewChecker(overlayDir,
		WithConfigDir(t.TempDir()),
		WithPackagesConfig(&registry.PackagesConfig{Packages: map[string]registry.PackageConfig{pkg: cfg}}),
		WithRateLimiter(unlimitedRateLimiter()),
		WithNowFunc(func() time.Time { return now }),
	)
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	createTestEbuild(t, overlayDir, pkg, current)
	return c
}

// A commit-tracked line under the cooldown queues, beside its new candidate,
// the newest upstream commit at least the cooldown's days old.
func TestCheckPackageCommitTrack_QueuesTheGraduationTarget(t *testing.T) {
	const pkg = "media-libs/grad"
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	head := makeGHCommits(struct{ sha, date, msg string }{testSHA40, "2026-11-08T09:00:00Z", "head"})
	older := makeGHCommits(struct{ sha, date, msg string }{testSHA40b, "2026-11-01T08:00:00Z", "a week ago"})
	srv, asked := graduationServer(t, head, older)

	cfg := baseCommitCfg()
	cfg.URL = srv.URL + "/repos/o/r/commits?sha=main&per_page=50"
	c := newGraduationChecker(t, pkg, "27.0.0_pre20261030", cfg, cooldownEmptyBlock, now)

	result, err := c.CheckPackage(t.Context(), pkg, true)
	if err != nil || !result.HasUpdate {
		t.Fatalf("CheckPackage: result %+v err %v, want an update", result, err)
	}
	upd, ok := c.pending.Get(pkg)
	if !ok {
		t.Fatal("no pending entry")
	}
	if upd.NewVersion != "27.0.0_pre20261108" || upd.CommitHash != testSHA40 {
		t.Errorf("candidate = %s @ %s, want 27.0.0_pre20261108 @ HEAD", upd.NewVersion, upd.CommitHash)
	}
	if upd.GraduateVersion != "27.0.0_pre20261101" || upd.GraduateCommit != testSHA40b {
		t.Errorf("graduation = %s @ %s, want 27.0.0_pre20261101 @ the older commit", upd.GraduateVersion, upd.GraduateCommit)
	}
	if want := now.AddDate(0, 0, -7).Format(time.RFC3339); *asked != want {
		t.Errorf("asked until=%q, want %q (now minus the block's 7 days)", *asked, want)
	}
}

// No block, an exempt record, or an endpoint that cannot take until=: no
// graduation target, the candidate is queued exactly as before.
func TestCheckPackageCommitTrack_NoGraduationOutsideTheCooldown(t *testing.T) {
	const pkg = "media-libs/grad"
	now := time.Date(2026, 11, 8, 12, 0, 0, 0, time.UTC)
	head := makeGHCommits(struct{ sha, date, msg string }{testSHA40, "2026-11-08T09:00:00Z", "head"})
	older := makeGHCommits(struct{ sha, date, msg string }{testSHA40b, "2026-11-01T08:00:00Z", "older"})
	reason := "tracks a security branch"
	for name, tc := range map[string]struct {
		mask   string
		mutate func(*registry.PackageConfig, string)
	}{
		"no block": {mask: "", mutate: func(c *registry.PackageConfig, base string) { c.URL = base + "/repos/o/r/commits?sha=main" }},
		"exempt record": {mask: cooldownEmptyBlock, mutate: func(c *registry.PackageConfig, base string) {
			c.URL = base + "/repos/o/r/commits?sha=main"
			c.CooldownDays, c.CooldownReason = cooldownDaysOf(0), &reason
		}},
		"single commit": {mask: cooldownEmptyBlock, mutate: func(c *registry.PackageConfig, base string) { c.URL = base + "/repos/o/r/commits/main" }},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := graduationServer(t, head, older)
			cfg := baseCommitCfg()
			tc.mutate(&cfg, srv.URL)
			if strings.HasSuffix(cfg.URL, "/commits/main") {
				// The single-commit endpoint answers an object, not a list.
				cfg.Path, cfg.CommitSHAPath = "commit.committer.date", "sha"
				srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(`{"sha":"` + testSHA40 + `","commit":{"committer":{"date":"2026-11-08T09:00:00Z"}}}`))
				})
			}
			c := newGraduationChecker(t, pkg, "27.0.0_pre20261030", cfg, tc.mask, now)
			if _, err := c.CheckPackage(t.Context(), pkg, true); err != nil {
				t.Fatalf("CheckPackage: %v", err)
			}
			upd, ok := c.pending.Get(pkg)
			if !ok {
				t.Fatal("no pending entry")
			}
			if upd.GraduateVersion != "" || upd.GraduateCommit != "" {
				t.Errorf("graduation = %q @ %q, want none", upd.GraduateVersion, upd.GraduateCommit)
			}
		})
	}
}

// The apply moves the line's unmasked snapshot to the graduation target,
// unmasked, then masks the new candidate beside the one that matures. The
// candidate's pending entry and pin are the candidate apply's, never the
// graduation's.
func TestCooldownApply_GraduatesTheInstallableSnapshotThenMasksTheCandidate(t *testing.T) {
	const pkg = "media-libs/cooldown-snap"
	const shaOld, shaCand, shaGrad, shaHead = "1111111111111111111111111111111111111111",
		"2222222222222222222222222222222222222222", "3333333333333333333333333333333333333333",
		"4444444444444444444444444444444444444444"
	ebuildText := func(sha string) string {
		return "EAPI=8\nDESCRIPTION=\"x\"\nHOMEPAGE=\"https://example.com\"\nGIT_COMMIT=\"" + sha +
			"\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
	}
	since := cooldownNow.Add(-24 * time.Hour).Format(time.RFC3339)
	mask := blockWith("# cooldown since=" + since + " origin=autoupdate line=" + pkg + "\n=" + pkg + "-1.0_p20261106\n")
	cfgs := map[string]registry.PackageConfig{pkg: {Track: "commit", URL: "https://api.github.com/repos/o/r/commits?sha=main"}}
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0_p20261106", "1.0_p20261107"}}, nil, cfgs, mask)
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261020", ebuildText(shaOld))
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261106", ebuildText(shaCand))
	if err := f.pending.Add(PendingUpdate{Package: pkg, CurrentVersion: "1.0_p20261106", NewVersion: "1.0_p20261107",
		CommitHash: shaHead, GraduateVersion: "1.0_p20261031", GraduateCommit: shaGrad, Status: StatusPending}); err != nil {
		t.Fatal(err)
	}

	r := applyOne(t, f, pkg)
	if !r.Success {
		t.Fatalf("the candidate apply failed: %v", r.Error)
	}
	if r.Graduated == nil || !r.Graduated.Success || r.Graduated.NewVersion != "1.0_p20261031" || r.Graduated.OldVersion != "1.0_p20261020" {
		t.Fatalf("graduation = %+v, want 1.0_p20261020 -> 1.0_p20261031 succeeded", r.Graduated)
	}
	b := f.block(t)
	if _, masked := entryFor(b, pkg, "1.0_p20261031"); masked {
		t.Errorf("the graduated snapshot is masked:\n%s", f.mask(t))
	}
	if e, masked := entryFor(b, pkg, "1.0_p20261107"); !masked || !e.Since.Equal(cooldownNow) {
		t.Errorf("candidate entry = %+v (masked %v), want masked now", e, masked)
	}
	if _, masked := entryFor(b, pkg, "1.0_p20261106"); !masked || !f.ebuildExists(pkg, "1.0_p20261106") {
		t.Errorf("the maturing snapshot is gone (masked %v):\n%s", masked, f.mask(t))
	}
	grad, err := os.ReadFile(filepath.Join(f.overlay, "media-libs", "cooldown-snap", "cooldown-snap-1.0_p20261031.ebuild"))
	if err != nil || !strings.Contains(string(grad), shaGrad) {
		t.Errorf("the graduated ebuild does not pin the graduation commit (err %v):\n%s", err, grad)
	}
	if _, ok := f.pending.Get(pkg); ok {
		t.Error("the candidate's pending entry is still queued after its successful apply")
	}
	if pin := f.pin(pkg); pin != "1.0_p20261107" {
		t.Errorf("registry pin = %q, want the candidate 1.0_p20261107", pin)
	}
}

// An apply that publishes only proven bumps has no proof for a graduation
// target: no check stages it. The graduation is skipped at DEBUG, never
// logged as a candidate "kept in pending" on every run (2026-12-05: mesa,
// obscura and the vulkan snapshots), and the proven candidate is still
// published and masked.
func TestCooldownApply_UnprovenGraduationIsSkippedQuietly(t *testing.T) {
	const pkg = "media-libs/cooldown-snap"
	const shaOld, shaCand, shaGrad, shaHead = "1111111111111111111111111111111111111111",
		"2222222222222222222222222222222222222222", "3333333333333333333333333333333333333333",
		"4444444444444444444444444444444444444444"
	ebuildText := func(sha string) string {
		return "EAPI=8\nDESCRIPTION=\"x\"\nHOMEPAGE=\"https://example.com\"\nGIT_COMMIT=\"" + sha +
			"\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
	}
	since := cooldownNow.Add(-24 * time.Hour).Format(time.RFC3339)
	mask := blockWith("# cooldown since=" + since + " origin=autoupdate line=" + pkg + "\n=" + pkg + "-1.0_p20261106\n")
	cfgs := map[string]registry.PackageConfig{pkg: {Track: "commit", URL: "https://api.github.com/repos/o/r/commits?sha=main"}}
	f := newCooldownFixture(t, []cooldownBump{{pkg, "1.0_p20261106", "1.0_p20261107"}}, nil, cfgs, mask,
		WithApplierRunCaptured(capturedFrom(func(*exec.Cmd) ([]byte, error) { return []byte(cleanCompile), nil })),
		WithApplierDistdir(t.TempDir(), ""))
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261020", ebuildText(shaOld))
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261106", ebuildText(shaCand))
	if err := f.pending.Add(PendingUpdate{Package: pkg, CurrentVersion: "1.0_p20261106", NewVersion: "1.0_p20261107",
		CommitHash: shaHead, GraduateVersion: "1.0_p20261031", GraduateCommit: shaGrad, Status: StatusPending}); err != nil {
		t.Fatal(err)
	}
	f.a.validateUnproven = false
	f.a.proofMaxAge = 7 * 24 * time.Hour
	f.a.Validate(t.Context(), pkg, validate.DepthCompile)

	r := applyOne(t, f, pkg)

	if !r.Success || r.Unproven {
		t.Fatalf("the proven candidate was not published: success=%v unproven=%q err=%v", r.Success, r.UnprovenReason, r.Error)
	}
	if r.Graduated != nil {
		t.Errorf("Graduated = %+v, want nil: nothing was attempted", r.Graduated)
	}
	if f.ebuildExists(pkg, "1.0_p20261031") {
		t.Error("the unproven graduation target was published")
	}
	if _, masked := entryFor(f.block(t), pkg, "1.0_p20261107"); !masked {
		t.Errorf("the candidate is not masked:\n%s", f.mask(t))
	}
	f.logs.mu.Lock()
	defer f.logs.mu.Unlock()
	debug := false
	for _, rec := range f.logs.records {
		if rec.attrs["version"] != "1.0_p20261031" {
			continue
		}
		if rec.level > slog.LevelDebug {
			t.Errorf("the graduation target is logged at %s: %q %v", rec.level, rec.msg, rec.attrs)
		}
		debug = debug || strings.Contains(rec.msg, "graduation target not proven")
	}
	if !debug {
		t.Error("no DEBUG line says the graduation target was not proven")
	}
}

// graduationFixture is a commit-tracked line under the cooldown whose check
// queued the candidate 1.0_p20261107 and the graduation target 1.0_p20261031
// beside it. The line holds 1.0_p20261020 unmasked and, when maskedCandidate
// is set, the earlier candidate 1.0_p20261106 masked. The apply publishes only
// proven bumps, as in production.
func graduationFixture(t *testing.T, maskedCandidate bool) (*cooldownFixture, string) {
	t.Helper()
	const pkg = "media-libs/cooldown-snap"
	ebuildText := func(sha string) string {
		return "EAPI=8\nDESCRIPTION=\"x\"\nHOMEPAGE=\"https://example.com\"\nGIT_COMMIT=\"" + sha +
			"\"\nSRC_URI=\"\"\nLICENSE=\"MIT\"\nSLOT=\"0\"\nKEYWORDS=\"~amd64\"\n"
	}
	from, mask := "1.0_p20261020", blockWith()
	if maskedCandidate {
		since := cooldownNow.Add(-24 * time.Hour).Format(time.RFC3339)
		from, mask = "1.0_p20261106", blockWith("# cooldown since="+since+" origin=autoupdate line="+pkg+"\n="+pkg+"-1.0_p20261106\n")
	}
	cfgs := map[string]registry.PackageConfig{pkg: {Track: "commit", URL: "https://api.github.com/repos/o/r/commits?sha=main"}}
	f := newCooldownFixture(t, []cooldownBump{{pkg, from, "1.0_p20261107"}}, nil, cfgs, mask,
		WithApplierRunCaptured(capturedFrom(func(*exec.Cmd) ([]byte, error) { return []byte(cleanCompile), nil })),
		WithApplierDistdir(t.TempDir(), ""))
	createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261020", ebuildText("1111111111111111111111111111111111111111"))
	if maskedCandidate {
		createTestEbuildFileWithContent(t, f.overlay, pkg, "1.0_p20261106", ebuildText("2222222222222222222222222222222222222222"))
	}
	queueGraduation(t, f, pkg, from, time.Time{})
	f.a.validateUnproven = false
	f.a.proofMaxAge = 7 * 24 * time.Hour
	return f, pkg
}

const gradCommit = "3333333333333333333333333333333333333333"

// queueGraduation writes the candidate entry a check queues; a zero
// detectedAt is the pending list's now.
func queueGraduation(t *testing.T, f *cooldownFixture, pkg, from string, detectedAt time.Time) {
	t.Helper()
	if err := f.pending.Add(PendingUpdate{Package: pkg, CurrentVersion: from, NewVersion: "1.0_p20261107",
		CommitHash: "4444444444444444444444444444444444444444", GraduateVersion: "1.0_p20261031",
		GraduateCommit: gradCommit, Status: StatusPending, DetectedAt: detectedAt}); err != nil {
		t.Fatal(err)
	}
}

// checkBoth proves what a --check --llm proves for the line: the candidate,
// then the graduation target beside it.
func checkBoth(t *testing.T, f *cooldownFixture, pkg string) validate.EbuildResult {
	t.Helper()
	if cand := f.a.Validate(t.Context(), pkg, validate.DepthCompile); cand.WorstOutcome() == validate.OutcomeFailed {
		t.Fatalf("the candidate's check failed: %+v", cand.Gates)
	}
	return f.a.ValidateGraduation(t.Context(), pkg, validate.DepthCompile)
}

// The check proves the graduation target as it proves a candidate: staged
// under its own version from the line's newest unmasked one, pinned to the
// graduation commit, with an applier record beside it taken after the check
// queued it. Nothing is published and the candidate's entry is untouched.
func TestValidateGraduation_StagesTheTargetAndRecordsItsProof(t *testing.T) {
	f, pkg := graduationFixture(t, true)
	queued, _ := f.pending.Get(pkg)

	res := checkBoth(t, f, pkg)

	if res.WorstOutcome() == validate.OutcomeFailed || res.Gates[len(res.Gates)-1].Outcome != validate.OutcomePass {
		t.Fatalf("the graduation target's gates = %+v, want its deepest gate passed", res.Gates)
	}
	if res.Version != "1.0_p20261031" || !slices.Contains(res.Notes, GraduationTargetNote) {
		t.Errorf("result = %s notes %q, want 1.0_p20261031 with the graduation note", res.Version, res.Notes)
	}
	root, err := validate.StagedTreePath(f.a.stagingRoot, pkg, "1.0_p20261031")
	if err != nil {
		t.Fatal(err)
	}
	record, err := validate.ReadStageRecord(root)
	if err != nil {
		t.Fatalf("no record beside the target's staged tree: %v", err)
	}
	if record.ProducedBy != validate.ProducedByApplier || record.ValidatedDigest == "" || record.RecordedAt.Before(queued.DetectedAt) {
		t.Errorf("record = %+v, want the applier's proof of the validated bytes, taken after %s", record, queued.DetectedAt)
	}
	requested, err := validate.ParseDepth(res.DepthRequested)
	if err != nil {
		t.Fatal(err)
	}
	if proved, why := record.Proves(requested); !proved {
		t.Errorf("the record does not prove the requested depth %s: %s", requested, why)
	}
	staged, err := os.ReadFile(filepath.Join(root, "media-libs", "cooldown-snap", "cooldown-snap-1.0_p20261031.ebuild"))
	if err != nil || !strings.Contains(string(staged), gradCommit) {
		t.Errorf("the staged target does not pin the graduation commit (err %v):\n%s", err, staged)
	}
	if f.ebuildExists(pkg, "1.0_p20261031") {
		t.Error("the check published the graduation target")
	}
	if after, ok := f.pending.Get(pkg); !ok || after.NewVersion != "1.0_p20261107" || after.Status != StatusPending {
		t.Errorf("the candidate's pending entry changed: %+v", after)
	}
}

// A record without a graduation target, or one the line already holds, is
// reported SKIPPED and stages nothing; GraduationUpdates plans neither.
func TestValidateGraduation_NothingToGraduate(t *testing.T) {
	for name, mutate := range map[string]func(*PendingUpdate){
		"no target (a line outside the cooldown, a release-tracked record)": func(u *PendingUpdate) {
			u.GraduateVersion, u.GraduateCommit = "", ""
		},
		"the installable snapshot is already past it": func(u *PendingUpdate) { u.GraduateVersion = "1.0_p20261010" },
		"the target is the line's masked candidate":   func(u *PendingUpdate) { u.GraduateVersion = "1.0_p20261106" },
	} {
		t.Run(name, func(t *testing.T) {
			f, pkg := graduationFixture(t, true)
			upd, _ := f.pending.Get(pkg)
			mutate(upd)
			if err := f.pending.Add(*upd); err != nil {
				t.Fatal(err)
			}
			if got := GraduationUpdates(nil, f.overlay, f.a.configs, []PendingUpdate{*upd}); len(got) != 0 {
				t.Errorf("GraduationUpdates = %+v, want none", got)
			}
			res := f.a.ValidateGraduation(t.Context(), pkg, validate.DepthCompile)
			if len(res.Gates) != 1 || res.Gates[0].Outcome != validate.OutcomeSkipped {
				t.Errorf("gates = %+v, want one SKIPPED", res.Gates)
			}
			if entries, _ := os.ReadDir(f.a.stagingRoot); len(entries) != 0 {
				t.Errorf("something was staged: %v", entries)
			}
		})
	}
}

// GraduationUpdates plans the target from the line's newest unmasked version
// and leaves an update without one alone.
func TestGraduationUpdates_PlansTheTargetFromTheUnmaskedVersion(t *testing.T) {
	f, pkg := graduationFixture(t, true)
	upd, _ := f.pending.Get(pkg)
	plain := PendingUpdate{Package: "dev-libs/plain", CurrentVersion: "1.0", NewVersion: "1.1"}

	got := GraduationUpdates(nil, f.overlay, f.a.configs, []PendingUpdate{plain, *upd})

	if len(got) != 1 || got[0].Package != pkg || got[0].CurrentVersion != "1.0_p20261020" ||
		got[0].NewVersion != "1.0_p20261031" || got[0].CommitHash != gradCommit || got[0].GraduateVersion != "" {
		t.Errorf("GraduationUpdates = %+v, want one bump 1.0_p20261020 -> 1.0_p20261031 @ the graduation commit", got)
	}
}

// What the check proved is graduated: the installable snapshot moves to the
// target, unmasked, at INFO, and the candidate is still published and masked
// on its own proof. Without a masked candidate the graduation raises the
// line's newest version, and the candidate's proof (taken from the version
// before it) must still hold.
func TestCooldownApply_GraduatesTheTargetTheCheckProved(t *testing.T) {
	for name, maskedCandidate := range map[string]bool{"masked candidate in the line": true, "no masked version": false} {
		t.Run(name, func(t *testing.T) {
			f, pkg := graduationFixture(t, maskedCandidate)
			checkBoth(t, f, pkg)

			r := applyOne(t, f, pkg)

			if !r.Success || r.Unproven {
				t.Fatalf("the proven candidate was not published: unproven=%q err=%v", r.UnprovenReason, r.Error)
			}
			g := r.Graduated
			if g == nil || !g.Success || g.OldVersion != "1.0_p20261020" || g.NewVersion != "1.0_p20261031" ||
				g.ValidationSource != ValidationSourceStaged {
				t.Fatalf("graduation = %+v, want 1.0_p20261020 -> 1.0_p20261031 promoted from the check's tree", g)
			}
			b := f.block(t)
			if _, masked := entryFor(b, pkg, "1.0_p20261031"); masked {
				t.Errorf("the graduated snapshot is masked:\n%s", f.mask(t))
			}
			if _, masked := entryFor(b, pkg, "1.0_p20261107"); !masked {
				t.Errorf("the candidate is not masked:\n%s", f.mask(t))
			}
			if maskedCandidate && !f.ebuildExists(pkg, "1.0_p20261106") {
				t.Error("the maturing snapshot is gone from the tree")
			}
			grad, err := os.ReadFile(filepath.Join(f.overlay, "media-libs", "cooldown-snap", "cooldown-snap-1.0_p20261031.ebuild"))
			if err != nil || !strings.Contains(string(grad), gradCommit) {
				t.Errorf("the graduated ebuild does not pin the graduation commit (err %v):\n%s", err, grad)
			}
			if pin := f.pin(pkg); pin != "1.0_p20261107" {
				t.Errorf("registry pin = %q, want the candidate", pin)
			}
			if !f.logged(slog.LevelInfo, "cooldown: graduated", "1.0_p20261031") {
				t.Error("no INFO line says the line graduated")
			}
		})
	}
}

// Only the proof the check that queued the target took graduates it. A proof
// from an earlier check of the same version (the entry was queued again after
// it, by a check that proved nothing) is skipped quietly, and the candidate is
// published as usual.
func TestCooldownApply_GraduationProofFromAnEarlierCheckIsSkippedQuietly(t *testing.T) {
	f, pkg := graduationFixture(t, true)
	checkBoth(t, f, pkg)
	queueGraduation(t, f, pkg, "1.0_p20261106", time.Now().Add(time.Hour))
	f.logs.mu.Lock()
	f.logs.records = nil
	f.logs.mu.Unlock()

	r := applyOne(t, f, pkg)

	if !r.Success || r.Unproven {
		t.Fatalf("the proven candidate was not published: unproven=%q err=%v", r.UnprovenReason, r.Error)
	}
	if r.Graduated != nil {
		t.Errorf("Graduated = %+v, want nil: the target's proof is older than the check that queued it", r.Graduated)
	}
	if f.ebuildExists(pkg, "1.0_p20261031") {
		t.Error("the graduation target was published on an earlier check's proof")
	}
	f.logs.mu.Lock()
	defer f.logs.mu.Unlock()
	stale := false
	for _, rec := range f.logs.records {
		if rec.attrs["version"] != "1.0_p20261031" {
			continue
		}
		if rec.level > slog.LevelDebug {
			t.Errorf("the graduation target is logged at %s: %q %v", rec.level, rec.msg, rec.attrs)
		}
		stale = stale || strings.Contains(rec.attrs["reason"], "before the check that queued this version")
	}
	if !stale {
		t.Error("no DEBUG line says the target's proof predates the check that queued it")
	}
}

// logged reports whether a record at level with msg names version.
func (f *cooldownFixture) logged(level slog.Level, msg, version string) bool {
	f.logs.mu.Lock()
	defer f.logs.mu.Unlock()
	for _, rec := range f.logs.records {
		if rec.level == level && rec.msg == msg && rec.attrs["version"] == version {
			return true
		}
	}
	return false
}

// idRecorder records the task id of every call.
type idRecorder struct{ ids, labels []string }

func (r *idRecorder) BatchStart(int) {}
func (r *idRecorder) TaskStart(id, label string) {
	r.ids, r.labels = append(r.ids, id), append(r.labels, label)
}
func (r *idRecorder) TaskStage(id, _ string)                             { r.ids = append(r.ids, id) }
func (r *idRecorder) TaskProgress(id string, _ float64)                  { r.ids = append(r.ids, id) }
func (r *idRecorder) TaskLine(id string, _ tui.Stream, _ string, _ bool) { r.ids = append(r.ids, id) }
func (r *idRecorder) TaskDone(id string, _ bool, _, _ string)            { r.ids = append(r.ids, id) }
func (r *idRecorder) Log(string, string)                                 {}
func (r *idRecorder) BatchDone(string)                                   {}

// The graduation target's task is its own row in the live region: every call
// about the candidate's package id moves to the graduation id, others pass.
func TestRelabelledReporter_MovesOnlyThePackagesTask(t *testing.T) {
	rec := &idRecorder{}
	r := &relabelledReporter{inner: rec, from: "a/b", id: "a/b@graduation", label: "a/b (graduation to 2)"}
	r.BatchStart(1)
	r.TaskStart("a/b", "a/b")
	r.TaskStage("a/b", "manifest")
	r.TaskProgress("a/b", 0.5)
	r.TaskLine("a/b", tui.Stream(0), "x", true)
	r.TaskDoneHint("a/b", true, "READY", "", "")
	r.TaskSkipped("a/b", "skipped", "")
	r.TaskDone("c/d", true, "", "")
	r.Log("info", "x")
	r.BatchDone("")
	want := []string{"a/b@graduation", "a/b@graduation", "a/b@graduation", "a/b@graduation", "a/b@graduation", "a/b@graduation", "c/d"}
	if !slices.Equal(rec.ids, want) || !slices.Equal(rec.labels, []string{"a/b (graduation to 2)"}) {
		t.Errorf("ids = %v labels = %v, want %v", rec.ids, rec.labels, want)
	}
}
