package autoupdate

import (
	"path/filepath"
	"sync"
	"testing"
)

// media-libs/mesa and dev-util/mesa_clc are promoted at the same time and share
// one archive: the second must wait for the first and find the file served.
func TestMirrorSharedByTwoPackagesIsUploadedOnce(t *testing.T) {
	e := mirrorFixture(t, s090UploadCmd, "")
	tarball := filepath.Join(t.TempDir(), mirrorFile)
	s090Write(t, tarball, s090SourceBytes)
	sum, err := fileSHA512(tarball)
	if err != nil {
		t.Fatal(err)
	}
	out := VendorOutcome{Generated: true, Mirror: true, File: mirrorFile, URI: mirrorURI, Tarball: tarball, SHA512: sum}

	var wg sync.WaitGroup
	for _, pkg := range []string{"media-libs/mesa", "dev-util/mesa_clc"} {
		wg.Go(func() {
			if err := e.applier.publishVendorDistfile(t.Context(), candidatePaths{}, pkg, "1.9.0", out, &ApplyResult{}); err != nil {
				t.Errorf("%s: %v", pkg, err)
			}
		})
	}
	wg.Wait()
	if len(e.uploads) != 1 {
		t.Errorf("%d uploads of one file, want 1", len(e.uploads))
	}
}
