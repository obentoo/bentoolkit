package autoupdate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
	"github.com/obentoo/bentoolkit/internal/gentoo/mirror"
)

// TestCratesGateLiveOverlay runs the gate over every published ebuild of a real
// overlay, whose crate lists are known to build: a FAILED here is a false alarm.
//
//	BENTOO_LIVE_CRATES=/path/to/overlay BENTOO_LIVE_DISTDIR=/var/cache/distfiles \
//	  go test ./internal/autoupdate -run CratesGateLiveOverlay -v
func TestCratesGateLiveOverlay(t *testing.T) {
	t.Parallel()
	overlay, distdir := os.Getenv("BENTOO_LIVE_CRATES"), os.Getenv("BENTOO_LIVE_DISTDIR")
	if overlay == "" || distdir == "" {
		t.Skip("set BENTOO_LIVE_CRATES and BENTOO_LIVE_DISTDIR to run it")
	}
	paths, err := filepath.Glob(filepath.Join(overlay, "*/*/*.ebuild"))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range paths {
		dir := filepath.Dir(path)
		pkg := filepath.Base(filepath.Dir(dir)) + "/" + filepath.Base(dir)
		version := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), filepath.Base(dir)+"-"), ".ebuild")
		t.Run(pkg+"-"+version, func(t *testing.T) {
			t.Parallel()
			a := &Applier{overlayPath: overlay, distdir: distdir}
			cand := candidatePaths{staged: true, repoRoot: overlay, pkgDir: dir, ebuildPath: path}
			res, ok := a.cratesGate(t.Context(), cand, pkg, mirror.StripRevision(version))
			switch {
			case !ok:
				t.Skip("names no crate")
			case res.Outcome == validate.OutcomeFailed:
				t.Errorf("%s", res.Reason)
			default:
				t.Logf("%s: %s", res.Outcome, res.Reason)
			}
		})
	}
}
