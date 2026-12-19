package autoupdate

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// TestReverseBoundsGate replays sci-ml/onnx 1.24.0 of 2026-12-19, READY while
// sci-libs/onnxruntime needed <sci-ml/onnx-1.24, and the bounds that must not
// hold a bump.
func TestReverseBoundsGate(t *testing.T) {
	const onnx = "sci-ml/onnx-1.23.2-r1"
	tests := []struct {
		name  string
		cache map[string]string // md5-cache entry → its lines beside SLOT=0
		want  string            // empty: the gate is not listed
	}{
		{"refused", map[string]string{onnx: "", "sci-libs/onnxruntime-1.32.0": "RDEPEND=>=sci-ml/onnx-1.23.2-r1[x] <sci-ml/onnx-1.24 python? ( a/b )"},
			"sci-libs/onnxruntime-1.32.0 needs <sci-ml/onnx-1.24"},
		{"slotted bound", map[string]string{onnx: "", "a/b-1": "DEPEND=<=sci-ml/onnx-1.23.9:0=[x]"}, "a/b-1 needs <=sci-ml/onnx-1.23.9"},
		{"nested plain group", map[string]string{onnx: "", "a/b-1": "RDEPEND=( x? ( c/d ) <sci-ml/onnx-1.24 )"}, "a/b-1 needs"},
		{"the bound allows it", map[string]string{onnx: "", "a/b-1": "RDEPEND=<sci-ml/onnx-2"}, ""},
		{"already broken before", map[string]string{onnx: "", "a/b-1": "RDEPEND=<sci-ml/onnx-1.20"}, ""},
		{"behind a USE flag", map[string]string{onnx: "", "a/b-1": "RDEPEND=x? ( ( <sci-ml/onnx-1.24 ) )"}, ""},
		{"one of several", map[string]string{onnx: "", "a/b-1": "RDEPEND=|| ( <sci-ml/onnx-1.24 c/d )"}, ""},
		{"only an older release bounds it", map[string]string{onnx: "", "a/b-1": "RDEPEND=<sci-ml/onnx-1.24", "a/b-2": "RDEPEND=sci-ml/onnx"}, ""},
		{"another package's name", map[string]string{onnx: "", "a/b-1": "RDEPEND=<sci-ml/onnx-extra-1.24"}, ""},
		{"a live ebuild", map[string]string{onnx: "", "a/b-9999": "RDEPEND=<sci-ml/onnx-1.24"}, ""},
		{"another slot stays", map[string]string{onnx: "", "sci-ml/onnx-1.22": "SLOT=1/2", "a/b-1": "RDEPEND=<sci-ml/onnx-1.24"}, ""},
		{"no md5-cache", nil, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			overlay := t.TempDir()
			createTestEbuild(t, overlay, "sci-ml/onnx", "1.23.2-r1")
			for entry, lines := range tt.cache {
				if !strings.Contains(lines, "SLOT=") {
					lines += "\nSLOT=0"
				}
				writeRequiredUseFile(t, filepath.Join(overlay, "metadata/md5-cache", entry), lines+"\n")
			}
			a := &Applier{overlayPath: overlay}

			res, ok := a.reverseBoundsGate("sci-ml/onnx", "1.24.0")

			if ok != (tt.want != "") {
				t.Fatalf("listed = %v (%+v), want %v", ok, res, tt.want != "")
			}
			if !ok {
				return
			}
			if !strings.Contains(res.Reason, tt.want) || !strings.Contains(res.Reason, "hold = true") {
				t.Errorf("reason = %q, want it to name %q and the hold", res.Reason, tt.want)
			}
			if res.Outcome != validate.OutcomeSkipped || res.Declined != validate.DeclineHost {
				t.Errorf("gate = %s declined %q, want a wait (SKIPPED, host)", res.Outcome, res.Declined)
			}
			// A build that passed does not answer for the refusal.
			if err := refuseUndetermined([]validate.GateResult{{Gate: validate.GateCompile, Outcome: validate.OutcomePass}, res}, "sci-ml/onnx", "1.24.0"); err == nil {
				t.Error("a refused bump could still be promoted")
			}
		})
	}
}

// TestRunStaticGatesListsReverseBounds pins the wiring: check and apply both
// read the gate through runStaticGates.
func TestRunStaticGatesListsReverseBounds(t *testing.T) {
	a, cand := cratesFixture(t, "", nil, nil)
	createTestEbuild(t, a.overlayPath, "dev-util/foo", "1.0")
	writeRequiredUseFile(t, filepath.Join(a.overlayPath, "metadata/md5-cache/dev-util/foo-1.0"), "SLOT=0\n")
	writeRequiredUseFile(t, filepath.Join(a.overlayPath, "metadata/md5-cache/a/b-1"), "RDEPEND=<dev-util/foo-1.1\nSLOT=0\n")
	for _, g := range a.runStaticGates(t.Context(), cand, "dev-util/foo", "1.1") {
		if g.Gate == validate.GateDependencies && strings.Contains(g.Reason, "a/b-1 needs <dev-util/foo-1.1") {
			return
		}
	}
	t.Error("runStaticGates does not list the reverse bound")
}
