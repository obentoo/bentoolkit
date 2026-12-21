package autoupdate

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

const s090VendorFile = "govulncheck-1.9.0-vendor.tar.xz"

// s090VendorRuns counts how often the vendor step ran: one `go mod vendor`
// and one HEAD probe of the vendor URI per run.
func (e *s090Apply) s090VendorRuns() (goRuns, heads int) {
	for _, r := range e.tr.requests() {
		if r.method == http.MethodHead && r.url == s090VendorOK {
			heads++
		}
	}
	return len(e.exec.named("go")), heads
}

func (e *s090Apply) s090Record(t *testing.T) validate.StageRecord {
	t.Helper()
	rec, err := validate.ReadStageRecord(e.stagedRoot)
	if err != nil {
		t.Fatalf("reading the stage record beside %s: %v", e.stagedRoot, err)
	}
	return rec
}

// s090ReapplyPromotes runs a second --apply over the retained tree and
// asserts it promoted that tree without running the vendor step again.
func (e *s090Apply) s090ReapplyPromotes(t *testing.T) (*ApplyResult, error) {
	t.Helper()
	goBefore, headBefore := e.s090VendorRuns()
	result, err := e.applier.Apply(t.Context(), s090Pkg)
	if result == nil {
		t.Fatalf("second Apply returned no result (err %v)", err)
	}
	if result.ValidationSource != ValidationSourceStaged {
		t.Errorf("ValidationSource = %q, want %q (reason %q)", result.ValidationSource, ValidationSourceStaged, result.DepthReason)
	}
	goAfter, headAfter := e.s090VendorRuns()
	if goAfter != goBefore || headAfter != headBefore {
		t.Errorf("the vendor step ran again: go %d -> %d, HEAD %d -> %d", goBefore, goAfter, headBefore, headAfter)
	}
	return result, err
}

// s090Kept is where a check or a failed apply keeps the unpublished tarball.
func (e *s090Apply) s090Kept() string {
	return filepath.Join(e.stagedRoot, vendorKeptDir, s090VendorFile)
}

// A retained tree whose record names a vendor tarball that was generated but
// not published is promoted only after the apply publishes the tarball the
// check kept in the tree; with no upload command it is left upload-pending,
// naming the kept file. A record without the field still reuses.
func TestRetainedTreeWithUnpublishedVendorIsPublishedThenPromoted(t *testing.T) {
	t.Run("check then apply uploads the kept tarball", func(t *testing.T) {
		e := s090ApplyFixture(t, s090UploadCmd, false)
		e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)
		rec := e.s090Record(t)
		if rec.VendorUnpublished != s090VendorFile || rec.VendorURI != s090VendorOK {
			t.Fatalf("the --check record names %q at %q as unpublished, want %q at %q",
				rec.VendorUnpublished, rec.VendorURI, s090VendorFile, s090VendorOK)
		}
		if data, err := os.ReadFile(e.s090Kept()); err != nil || string(data) != s090TarballBytes {
			t.Fatalf("the check did not keep the tarball at %s: %q, %v", e.s090Kept(), data, err)
		}

		result, err := e.s090ReapplyPromotes(t)
		if err != nil || !result.Success || !e.published() {
			t.Fatalf("Apply = (%+v, %v), want the bump promoted after its tarball was uploaded", result, err)
		}
		if len(e.uploads) != 1 || e.uploadPath != e.s090Kept() {
			t.Errorf("uploads %v from %q, want one from the kept tarball %q", e.uploads, e.uploadPath, e.s090Kept())
		}
	})

	t.Run("an apply that publishes only proofs does not loop", func(t *testing.T) {
		e := s090ApplyFixture(t, s090UploadCmd, false)
		e.applier.validateUnproven = false
		e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)

		result, err := e.applier.Apply(t.Context(), s090Pkg)
		if err != nil || result == nil || !result.Success || result.Unproven || !e.published() {
			t.Fatalf("Apply = (%+v, %v), want the proved bump published, not refused as unproven", result, err)
		}
	})

	t.Run("no upload command leaves it pending, then a manual upload promotes", func(t *testing.T) {
		e := s090ApplyFixture(t, nil, false)
		e.applier.validateUnproven = false
		e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)

		_, err := e.applier.Apply(t.Context(), s090Pkg)
		if !errors.Is(err, ErrVendorUploadPending) {
			t.Fatalf("Apply error = %v, want ErrVendorUploadPending", err)
		}
		if action, ok := VendorUploadAction(err); !ok || !strings.Contains(action, e.s090Kept()) || !strings.Contains(action, s090VendorOK) {
			t.Errorf("action %q does not name the kept tarball %s and %s", action, e.s090Kept(), s090VendorOK)
		}
		if e.published() {
			t.Fatal("a bump whose tarball was never uploaded was published")
		}

		e.mu.Lock()
		e.uploaded = []byte(s090TarballBytes)
		e.mu.Unlock()
		result, err := e.s090ReapplyPromotes(t)
		if err != nil || !result.Success || !e.published() {
			t.Fatalf("Apply = (%+v, %v), want the bump promoted once the URL serves the digested bytes", result, err)
		}
	})

	t.Run("an upload command does not re-upload a tarball already served", func(t *testing.T) {
		e := s090ApplyFixture(t, s090UploadCmd, false)
		e.applier.validateUnproven = false
		e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)

		// An earlier apply uploaded these bytes, then failed before promoting.
		e.mu.Lock()
		e.uploaded = []byte(s090TarballBytes)
		e.mu.Unlock()
		e.exec.uploadFail = true // expired credentials: an upload would fail

		result, err := e.s090ReapplyPromotes(t)
		if err != nil || !result.Success || !e.published() {
			t.Fatalf("Apply = (%+v, %v), want the bump promoted from the served tarball", result, err)
		}
		if len(e.uploads) != 0 {
			t.Errorf("uploads %v, want none: the URL already serves the digested bytes", e.uploads)
		}
	})

	t.Run("upload fails then apply", func(t *testing.T) {
		e := s090ApplyFixture(t, s090UploadCmd, false)
		e.exec.uploadFail = true
		if _, err := e.applier.Apply(t.Context(), s090Pkg); !errors.Is(err, ErrVendorUpload) {
			t.Fatalf("first Apply error = %v, want ErrVendorUpload", err)
		}
		if got := e.s090Record(t).VendorUnpublished; got != s090VendorFile {
			t.Fatalf("the failed-upload record names %q as unpublished, want %q", got, s090VendorFile)
		}

		e.exec.uploadFail = false
		result, err := e.s090ReapplyPromotes(t)
		if err != nil || !result.Success || !e.published() {
			t.Fatalf("second Apply = (%+v, %v), want the bump promoted after a successful upload", result, err)
		}
	})

	t.Run("a record that does not name the URL is not promoted", func(t *testing.T) {
		e := s090ApplyFixture(t, s090UploadCmd, false)
		e.applier.validateUnproven = false
		e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)
		rec := e.s090Record(t)
		rec.VendorURI = ""
		if err := validate.WriteStageRecord(e.stagedRoot, rec); err != nil {
			t.Fatal(err)
		}

		result, err := e.applier.Apply(t.Context(), s090Pkg)
		if err != nil || result == nil || !result.Unproven || e.published() {
			t.Fatalf("Apply = (%+v, %v), want an unproven refusal", result, err)
		}
		for _, want := range []string{"does not say where it is served from", "not published and kept in pending", "--check --llm " + s090Pkg} {
			if !strings.Contains(result.UnprovenReason, want) {
				t.Errorf("UnprovenReason %q lacks %q", result.UnprovenReason, want)
			}
		}
		if strings.Contains(result.UnprovenReason, "gates run in this run") || strings.Contains(result.UnprovenReason, "re-validating") {
			t.Errorf("UnprovenReason %q claims a validation the apply does not run", result.UnprovenReason)
		}
	})

	t.Run("record without the field still reuses", func(t *testing.T) {
		e := s090ApplyFixture(t, s090UploadCmd, false)
		e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)
		rec := e.s090Record(t)
		rec.VendorUnpublished = ""
		if err := validate.WriteStageRecord(e.stagedRoot, rec); err != nil {
			t.Fatal(err)
		}
		raw, err := os.ReadFile(validate.StageRecordPath(e.stagedRoot))
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(raw), "vendor_unpublished") {
			t.Fatalf("an unset field was written to the record: %s", raw)
		}

		goBefore, _ := e.s090VendorRuns()
		result, err := e.applier.Apply(t.Context(), s090Pkg)
		if err != nil || result == nil || !result.Success {
			t.Fatalf("Apply = (%+v, %v), want the retained tree promoted", result, err)
		}
		if result.ValidationSource != ValidationSourceStaged {
			t.Errorf("ValidationSource = %q, want %q (reason %q)", result.ValidationSource, ValidationSourceStaged, result.DepthReason)
		}
		if goAfter, _ := e.s090VendorRuns(); goAfter != goBefore {
			t.Errorf("the vendor step ran again for a record that names no unpublished tarball: go %d -> %d", goBefore, goAfter)
		}
	})
}
