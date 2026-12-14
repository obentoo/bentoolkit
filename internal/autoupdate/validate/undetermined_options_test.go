package validate

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/obentoo/bentoolkit/internal/common/report"
)

// The language and help packs app-office/libreoffice-l10n 27.2.0.0_beta1
// fetched on 2026-12-13: every name carries the version and none is the
// release's own source archive.
func l10nPacks() []string {
	var names []string
	for _, lang := range []string{"de", "fr", "pt-BR"} {
		names = append(names,
			fmt.Sprintf("LibreOffice_27.2.0.0.beta1_Linux_x86-64_rpm_langpack_%s.tar.gz", lang),
			fmt.Sprintf("LibreOffice_27.2.0.0.beta1_Linux_x86-64_rpm_helppack_%s.tar.gz", lang))
	}
	return names
}

func TestRun_AnArchiveThatCannotBeChosenIsUndetermined(t *testing.T) {
	names := l10nPacks()
	overlay := overlayWith(t, "app-office/libreoffice-l10n", "27.2.0.0_beta1", goldenEbuild, names[0])
	pkgDir := filepath.Join(overlay, "app-office", "libreoffice-l10n")
	manifestNaming(t, pkgDir, names...)
	distdir := t.TempDir()
	for _, name := range names {
		linkInto(t, buildTarGz(t, map[string]string{"x/meson.build": "project('x')\n"}), filepath.Join(distdir, name))
	}

	rep, err := Run(context.Background(), Options{Overlay: overlay, Distdir: distdir, Selector: "app-office/libreoffice-l10n"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(rep.Results) != 1 || len(rep.Results[0].Gates) == 0 {
		t.Fatalf("results = %+v, want one result", rep.Results)
	}
	gate := rep.Results[0].Gates[0]
	if gate.Gate != GateOptions || gate.Outcome != OutcomeSkipped || !gate.Undetermined {
		t.Fatalf("option gate = %+v, want SKIPPED and Undetermined", gate)
	}

	// Beside a passing patches gate, the depth the 2026-12-13 run selected, the
	// bump is no longer READY.
	gates := []GateResult{gate, {Gate: GatePatches, Outcome: OutcomePass}}
	facts := ReportGateFacts(gates, DepthPatches.String())
	if state := report.StateOf(report.Classify(false, facts), facts); state == report.Ready {
		t.Fatalf("state = %s: the option gate never ran, yet the bump was READY", state)
	}
}

// A missing archive keeps its old reading: an ordinary SKIPPED beside the
// selected pass, not an Undetermined gate.
func TestRun_AMissingArchiveIsNotUndetermined(t *testing.T) {
	names := l10nPacks()
	overlay := overlayWith(t, "app-office/libreoffice-l10n", "27.2.0.0_beta1", goldenEbuild, names[0])
	manifestNaming(t, filepath.Join(overlay, "app-office", "libreoffice-l10n"), names...)

	rep, err := Run(context.Background(), Options{Overlay: overlay, Distdir: t.TempDir(), Selector: "app-office/libreoffice-l10n"})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if gate := rep.Results[0].Gates[0]; gate.Outcome != OutcomeSkipped || gate.Undetermined {
		t.Fatalf("option gate = %+v, want an ordinary SKIPPED", gate)
	}
}
