package autoupdate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/cooldown"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// A bump that stops at "vendor tarball upload pending" is not published, so it
// leaves no cooldown entry behind: the clock starts with the apply that
// publishes it, and the mask never names a version the tree does not hold.
// Both routes are covered: the apply that validates, and the apply that
// promotes the tree a check proved (2026-12-05: app-crypt/age, dev-util/shfmt).
func TestCooldownApply_UploadPendingLeavesNoEntry(t *testing.T) {
	for _, proved := range []bool{false, true} {
		name := "validated by the apply"
		if proved {
			name = "proved by a check"
		}
		t.Run(name, func(t *testing.T) {
			e := s090ApplyFixture(t, nil, false)
			maskPath := filepath.Join(e.overlay, "profiles", "package.mask")
			if err := os.MkdirAll(filepath.Dir(maskPath), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(maskPath, []byte(cooldownEmptyBlock), 0o644); err != nil {
				t.Fatal(err)
			}
			if proved {
				e.applier.validateUnproven = false
				e.applier.Validate(t.Context(), s090Pkg, validate.DepthCompile)
			}

			result, err := e.applier.Apply(t.Context(), s090Pkg)

			if !errors.Is(err, ErrVendorUploadPending) {
				t.Fatalf("Apply error = %v, want ErrVendorUploadPending", err)
			}
			if result == nil || result.Success || e.published() {
				t.Fatalf("an upload-pending bump was published (result %+v)", result)
			}
			if len(result.CooldownAdded) != 0 {
				t.Errorf("CooldownAdded = %+v, want none for an unpublished version", result.CooldownAdded)
			}
			if _, ok := entryFor(loadBlock(t, e.overlay), s090Pkg, "1.9.0"); ok {
				data, _ := os.ReadFile(maskPath)
				t.Errorf("the unpublished %s-1.9.0 is in the cooldown block:\n%s", s090Pkg, data)
			}
			if !proved {
				return
			}

			// The operator uploads the kept tarball; the apply that publishes
			// the version is the one that masks it.
			e.mu.Lock()
			e.uploaded = []byte(s090TarballBytes)
			e.mu.Unlock()
			result, err = e.applier.Apply(t.Context(), s090Pkg)
			if err != nil || result == nil || !result.Success || !e.published() {
				t.Fatalf("second Apply = (%+v, %v), want the bump published", result, err)
			}
			if _, ok := entryFor(loadBlock(t, e.overlay), s090Pkg, "1.9.0"); !ok || len(result.CooldownAdded) != 1 {
				t.Errorf("the published %s-1.9.0 is not masked (CooldownAdded %+v)", s090Pkg, result.CooldownAdded)
			}
		})
	}
}

func loadBlock(t *testing.T, overlay string) *cooldown.Block {
	t.Helper()
	block, err := cooldown.Load(overlay)
	if err != nil || block == nil {
		t.Fatalf("cooldown.Load = (%v, %v), want the block", block, err)
	}
	return block
}
