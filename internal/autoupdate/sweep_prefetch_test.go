package autoupdate

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/obentoo/bentoolkit/internal/autoupdate/vendor"
)

// prefetchServer serves path -> body; a path listed in fail answers 404, and
// one in hang blocks until the request ends. It records the peak number of
// requests in flight.
type prefetchServer struct {
	files    map[string]string
	fail     map[string]bool
	hang     map[string]bool
	delay    time.Duration
	inFlight atomic.Int32
	peak     atomic.Int32
	hits     atomic.Int32
}

func (p *prefetchServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.hits.Add(1)
	n := p.inFlight.Add(1)
	defer p.inFlight.Add(-1)
	for {
		old := p.peak.Load()
		if n <= old || p.peak.CompareAndSwap(old, n) {
			break
		}
	}
	if p.hang[r.URL.Path] {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("partial"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		return
	}
	time.Sleep(p.delay)
	body, ok := p.files[r.URL.Path]
	if !ok || p.fail[r.URL.Path] {
		http.NotFound(w, r)
		return
	}
	_, _ = w.Write([]byte(body))
}

func newPrefetchSweeper(t *testing.T, limits ManifestLimits, opts ...sweeperOption) *sweeper {
	t.Helper()
	client := fetch.NewRetryableHTTPClient()
	base := []sweeperOption{withSweeperHTTPClient(client), withSweeperManifestLimits(nil, limits)}
	return newSweeper(t.TempDir(), append(base, opts...)...)
}

func dirNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

func TestPrefetchPlan(t *testing.T) {
	fs := []vendor.Fetchable{
		{URI: "https://example.org/a-1.tar.gz", Name: "a-1.tar.gz"},
		{URI: "https://mirror.example.org/a-1.tar.gz", Name: "a-1.tar.gz"},
		{URI: "https://example.org/a-1.tar.gz", Name: "a-1.tar.gz"},
		{URI: "mirror://gnu/b-1.tar.gz", Name: "b-1.tar.gz"},
		{URI: "ftp://example.org/c.tar", Name: "c.tar"},
		{URI: "https://crates.io/api/v1/crates/serde/1.0.0/download", Name: "serde-1.0.0.crate"},
		{URI: "mirror+https://example.org/d.tar", Name: "d.tar"},
		{URI: "https://example.org/x", Name: "../escape"},
		{URI: "https://example.org/y", Name: ".hidden"},
	}
	got := prefetchPlan(fs, []string{"test?", "(", "test", ")"})
	want := []prefetchItem{
		{Name: "a-1.tar.gz", URIs: []string{"https://example.org/a-1.tar.gz", "https://mirror.example.org/a-1.tar.gz"}},
		{Name: "serde-1.0.0.crate", URIs: []string{"https://crates.io/api/v1/crates/serde/1.0.0/download"}},
		{Name: "d.tar", URIs: []string{"https://example.org/d.tar"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("prefetchPlan = %+v, want %+v", got, want)
	}
}

func TestPrefetchPlanFetchRestricted(t *testing.T) {
	fs := []vendor.Fetchable{
		{URI: "https://example.org/a.tar", Name: "a.tar"},
		{URI: "fetch+https://example.org/b.tar", Name: "b.tar"},
	}
	got := prefetchPlan(fs, []string{"fetch", "strip"})
	want := []prefetchItem{{Name: "b.tar", URIs: []string{"https://example.org/b.tar"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("prefetchPlan under RESTRICT=fetch = %+v, want %+v", got, want)
	}
}

func TestPrefetchDownloadsInParallel(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{}, delay: 50 * time.Millisecond}
	var items []prefetchItem
	ts := httptest.NewServer(srv)
	defer ts.Close()
	for i := range 12 {
		name := "crate-" + string(rune('a'+i)) + ".crate"
		srv.files["/"+name] = strings.Repeat(name, 10)
		items = append(items, prefetchItem{Name: name, URIs: []string{ts.URL + "/" + name}})
	}
	distdir := t.TempDir()
	s := newPrefetchSweeper(t, ManifestLimits{FetchJobs: 4})

	stats := s.prefetchDistfiles(context.Background(), "dev-util/x", distdir, items)
	if stats.Fetched != 12 || stats.Failed != 0 {
		t.Fatalf("stats = %+v, want 12 fetched, 0 failed", stats)
	}
	if peak := srv.peak.Load(); peak < 2 || peak > 4 {
		t.Errorf("peak concurrent downloads = %d, want between 2 and the 4 jobs", peak)
	}
	var want int64
	for _, it := range items {
		body := srv.files["/"+it.Name]
		want += int64(len(body))
		got, err := os.ReadFile(filepath.Join(distdir, it.Name))
		if err != nil || string(got) != body {
			t.Errorf("%s = %q, %v; want the served body", it.Name, got, err)
		}
	}
	if stats.Bytes != want {
		t.Errorf("bytes = %d, want %d", stats.Bytes, want)
	}
	if n := len(dirNames(t, distdir)); n != 12 {
		t.Errorf("distdir holds %d entries, want exactly the 12 files: %v", n, dirNames(t, distdir))
	}
}

func TestPrefetchPartialFailureFallsBack(t *testing.T) {
	srv := &prefetchServer{
		files: map[string]string{"/good.tar": "GOOD", "/mirror/second.tar": "SECOND"},
		fail:  map[string]bool{"/bad.tar": true},
	}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	items := []prefetchItem{
		{Name: "good.tar", URIs: []string{ts.URL + "/good.tar"}},
		{Name: "bad.tar", URIs: []string{ts.URL + "/bad.tar"}},
		// The first URI fails, the second answers: the next URI is tried.
		{Name: "second.tar", URIs: []string{ts.URL + "/missing", ts.URL + "/mirror/second.tar"}},
	}
	distdir := t.TempDir()
	s := newPrefetchSweeper(t, ManifestLimits{})

	stats := s.prefetchDistfiles(context.Background(), "dev-util/x", distdir, items)
	if stats.Fetched != 2 || stats.Failed != 1 {
		t.Fatalf("stats = %+v, want 2 fetched, 1 failed", stats)
	}
	got := dirNames(t, distdir)
	if !reflect.DeepEqual(got, []string{"good.tar", "second.tar"}) {
		t.Errorf("distdir = %v, want the two fetched files and no leftover of bad.tar", got)
	}
}

func TestPrefetchStoresUnderTheRenamedName(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{"/v1.2.3.tar.gz": "SRC"}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	fs, err := vendor.ParseSrcURI(ts.URL + "/v1.2.3.tar.gz -> foo-1.2.3.tar.gz")
	if err != nil {
		t.Fatal(err)
	}
	distdir := t.TempDir()
	s := newPrefetchSweeper(t, ManifestLimits{})
	stats := s.prefetchDistfiles(context.Background(), "dev-util/foo", distdir, prefetchPlan(fs, nil))
	if stats.Fetched != 1 {
		t.Fatalf("stats = %+v, want 1 fetched", stats)
	}
	if got := dirNames(t, distdir); !reflect.DeepEqual(got, []string{"foo-1.2.3.tar.gz"}) {
		t.Errorf("distdir = %v, want the renamed name only", got)
	}
}

func TestPrefetchSkipsPresentFiles(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{"/a.tar": "NEW", "/b.tar": "NEW"}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	distdir := t.TempDir()
	if err := os.WriteFile(filepath.Join(distdir, "a.tar"), []byte("OLD"), 0o644); err != nil {
		t.Fatal(err)
	}
	// A seeded symlink counts as present too, even when it dangles.
	if err := os.Symlink("/nonexistent/b.tar", filepath.Join(distdir, "b.tar")); err != nil {
		t.Fatal(err)
	}
	s := newPrefetchSweeper(t, ManifestLimits{})
	stats := s.prefetchDistfiles(context.Background(), "dev-util/x", distdir, []prefetchItem{
		{Name: "a.tar", URIs: []string{ts.URL + "/a.tar"}},
		{Name: "b.tar", URIs: []string{ts.URL + "/b.tar"}},
	})
	if stats.Present != 2 || stats.Fetched != 0 || srv.hits.Load() != 0 {
		t.Fatalf("stats = %+v, hits = %d; want both present and no request", stats, srv.hits.Load())
	}
	if got, _ := os.ReadFile(filepath.Join(distdir, "a.tar")); string(got) != "OLD" {
		t.Errorf("a.tar = %q, want it untouched", got)
	}
}

func TestPrefetchCancelRemovesTemporaryFiles(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{}, hang: map[string]bool{"/a.tar": true, "/b.tar": true}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer ts.CloseClientConnections()
	distdir := t.TempDir()
	s := newPrefetchSweeper(t, ManifestLimits{})
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for srv.inFlight.Load() < 2 {
			time.Sleep(5 * time.Millisecond)
		}
		cancel()
	}()
	stats := s.prefetchDistfiles(ctx, "dev-util/x", distdir, []prefetchItem{
		{Name: "a.tar", URIs: []string{ts.URL + "/a.tar"}},
		{Name: "b.tar", URIs: []string{ts.URL + "/b.tar"}},
	})
	if stats.Fetched != 0 || stats.Failed != 2 {
		t.Fatalf("stats = %+v, want 2 failed", stats)
	}
	if got := dirNames(t, distdir); len(got) != 0 {
		t.Errorf("distdir after cancel = %v, want empty", got)
	}
}

func TestPrefetchIdleDownloadIsAbandoned(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{}, hang: map[string]bool{"/slow.tar": true}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	defer ts.CloseClientConnections()
	distdir := t.TempDir()
	// The idle budget is half the stall timeout.
	s := newPrefetchSweeper(t, ManifestLimits{StallTimeout: 100 * time.Millisecond})
	start := time.Now()
	stats := s.prefetchDistfiles(context.Background(), "dev-util/x", distdir, []prefetchItem{
		{Name: "slow.tar", URIs: []string{ts.URL + "/slow.tar"}},
	})
	if stats.Failed != 1 {
		t.Fatalf("stats = %+v, want the stuck download abandoned", stats)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("abandoning took %s", d)
	}
	if got := dirNames(t, distdir); len(got) != 0 {
		t.Errorf("distdir = %v, want empty", got)
	}
}

// prefetchEgencache stands in for egencache: it writes md5 as the staged
// candidate's md5-cache entry.
type prefetchEgencache struct {
	mu    sync.Mutex
	path  string
	md5   string
	calls int
}

func (e *prefetchEgencache) fn(ctx context.Context, name string, arg ...string) *exec.Cmd {
	e.mu.Lock()
	defer e.mu.Unlock()
	if name == "egencache" {
		e.calls++
		if e.md5 != "" {
			_ = os.MkdirAll(filepath.Dir(e.path), 0o755)
			_ = os.WriteFile(e.path, []byte(e.md5), 0o644)
		}
	}
	return exec.CommandContext(ctx, "true")
}

func TestPrefetchStagedDistfilesReadsTheCandidate(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{"/foo-2.tar.gz": "SRC", "/serde.crate": "CRATE"}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	staged := t.TempDir()
	writeRepoSkeleton(t, staged, "gentoo")
	eg := &prefetchEgencache{
		path: filepath.Join(staged, "metadata", "md5-cache", "dev-util", "foo-2"),
		md5: "EAPI=8\nSRC_URI=" + ts.URL + "/foo-2.tar.gz " + ts.URL + "/serde.crate -> serde-1.0.crate mirror://gnu/x.tar\n" +
			"RESTRICT=test\n",
	}
	var logs bytes.Buffer
	s := newPrefetchSweeper(t, ManifestLimits{}, withSweeperExec(eg.fn), withSweeperLogger(slog.New(slog.NewJSONHandler(&logs, nil))))
	distdir := t.TempDir()

	s.prefetchStagedDistfiles(t.Context(), "dev-util/foo", "2", distdir, s.stagedDistfiles(t.Context(), staged, "dev-util/foo", "2"))

	if got := dirNames(t, distdir); !reflect.DeepEqual(got, []string{"foo-2.tar.gz", "serde-1.0.crate"}) {
		t.Errorf("distdir = %v, want both http distfiles and no mirror:// one", got)
	}
	if !strings.Contains(logs.String(), `"fetched":2`) {
		t.Errorf("log lacks the summary: %s", logs.String())
	}
}

func TestPrefetchStagedDistfilesSkipsFetchRestricted(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{"/foo-2.tar.gz": "SRC"}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	staged := t.TempDir()
	writeRepoSkeleton(t, staged, "gentoo")
	eg := &prefetchEgencache{
		path: filepath.Join(staged, "metadata", "md5-cache", "dev-util", "foo-2"),
		md5:  "SRC_URI=" + ts.URL + "/foo-2.tar.gz\nRESTRICT=fetch\n",
	}
	s := newPrefetchSweeper(t, ManifestLimits{}, withSweeperExec(eg.fn))
	distdir := t.TempDir()
	s.prefetchStagedDistfiles(t.Context(), "dev-util/foo", "2", distdir, s.stagedDistfiles(t.Context(), staged, "dev-util/foo", "2"))
	if srv.hits.Load() != 0 || len(dirNames(t, distdir)) != 0 {
		t.Errorf("a fetch-restricted package was prefetched (hits %d)", srv.hits.Load())
	}
}

func TestPrefetchStagedDistfilesNeverFailsTheRun(t *testing.T) {
	staged := t.TempDir()
	writeRepoSkeleton(t, staged, "gentoo")
	// egencache writes no entry: the prefetch steps aside.
	eg := &prefetchEgencache{path: filepath.Join(staged, "metadata", "md5-cache", "dev-util", "foo-2")}
	s := newPrefetchSweeper(t, ManifestLimits{}, withSweeperExec(eg.fn))
	distdir := t.TempDir()
	s.prefetchStagedDistfiles(t.Context(), "dev-util/foo", "2", distdir, s.stagedDistfiles(t.Context(), staged, "dev-util/foo", "2"))
	if eg.calls != 1 || len(dirNames(t, distdir)) != 0 {
		t.Errorf("egencache calls = %d, distdir = %v", eg.calls, dirNames(t, distdir))
	}

	// No HTTP client: nothing runs at all.
	bare := newSweeper(t.TempDir(), withSweeperExec(eg.fn))
	bare.prefetchStagedDistfiles(t.Context(), "dev-util/foo", "2", distdir, bare.stagedDistfiles(t.Context(), staged, "dev-util/foo", "2"))
	if eg.calls != 1 {
		t.Errorf("a sweeper without an HTTP client ran egencache")
	}
}

func TestEntryFetchablesReadsRestrict(t *testing.T) {
	fs, restrict, err := vendor.EntryFetchables(strings.NewReader("SRC_URI=https://e.org/a -> b\nRESTRICT=fetch mirror\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(fs, []vendor.Fetchable{{URI: "https://e.org/a", Name: "b"}}) || !reflect.DeepEqual(restrict, []string{"fetch", "mirror"}) {
		t.Errorf("EntryFetchables = %+v, %v", fs, restrict)
	}
	if _, _, err := vendor.EntryFetchables(strings.NewReader("EAPI=8\n")); err == nil {
		t.Error("an entry without SRC_URI= read without error")
	}
	if _, _, err := vendor.EntryFetchables(strings.NewReader("SRC_URI=a ->\n")); err == nil {
		t.Error("a dangling rename read without error")
	}
}

func TestStagedManifestFindsPrefetchedDistfiles(t *testing.T) {
	srv := &prefetchServer{files: map[string]string{"/foo-2.tar.gz": "SRC"}}
	ts := httptest.NewServer(srv)
	defer ts.Close()
	staged := t.TempDir()
	writeRepoSkeleton(t, staged, "gentoo")
	pkgDir := filepath.Join(staged, "dev-util", "foo")
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "foo-2.ebuild"), []byte("EAPI=8\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	eg := &prefetchEgencache{
		path: filepath.Join(staged, "metadata", "md5-cache", "dev-util", "foo-2"),
		md5:  "SRC_URI=" + ts.URL + "/foo-2.tar.gz\n",
	}
	var sawFile atomic.Bool
	run := func(ctx context.Context, name string, arg ...string) *exec.Cmd {
		if name == "pkgdev" {
			for i, a := range arg {
				if a == "--distdir" && i+1 < len(arg) {
					if b, err := os.ReadFile(filepath.Join(arg[i+1], "foo-2.tar.gz")); err == nil && string(b) == "SRC" {
						sawFile.Store(true)
					}
				}
			}
		}
		return eg.fn(ctx, name, arg...)
	}
	s := newPrefetchSweeper(t, ManifestLimits{}, withSweeperExec(run))
	distdir := t.TempDir()
	if _, err := s.runStagedManifestIn(context.Background(), distdir, pkgDir, "dev-util/foo", "2"); err != nil {
		t.Fatalf("runStagedManifestIn: %v", err)
	}
	if !sawFile.Load() {
		t.Error("pkgdev ran before the prefetched distfile was in its distdir")
	}
}
