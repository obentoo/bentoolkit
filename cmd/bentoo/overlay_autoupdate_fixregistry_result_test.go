package main

// A record the registry fixer repairs is checked again at once, and the rest of
// the run has to use that answer. On 2026-12-23 `--check` printed "fixed …
// (resolved upstream 11.2.0)" for app-emulation/qemu-guest-agent, then reported
// the package as "could not be checked" and exited 2.

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/fixer"
	"github.com/obentoo/bentoolkit/internal/common/config"
)

// answering starts a server whose every answer is one JSON field. Each server is
// a host of its own for the rate limit, so a check and its re-check do not wait
// the 6 s between two requests to one host.
func answering(t *testing.T, field, version string) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{field: version})
	}))
	t.Cleanup(server.Close)
	return server.URL
}

// rewrite replaces old, which must be in the file, with replacement.
func rewrite(t *testing.T, file, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(file)
	if err != nil {
		t.Errorf("read the registry: %v", err)
		return
	}
	if !bytes.Contains(data, []byte(old)) {
		t.Errorf("%q is not in the registry:\n%s", old, data)
		return
	}
	data = bytes.Replace(data, []byte(old), []byte(replacement), 1)
	if err := os.WriteFile(file, data, 0o644); err != nil {
		t.Errorf("write the registry: %v", err)
	}
}

// repairs gives d a registry fixer that points the record at moved to found, and
// an operator to ask.
func repairs(t *testing.T, d *deps, moved, found string) {
	d.checkInteractive = func() bool { return true }
	d.checkRegistryFixer = func(*slog.Logger, config.LLMConfig) (fixer.RegistryFixer, error) {
		return &fakeRegistryFixer{summary: "followed the move", onCall: func(req fixer.RegistryFixRequest) {
			rewrite(t, filepath.Join(req.ConfigDir, "packages.toml"), moved, found)
		}}, nil
	}
}

func TestCheck_ARepairedRecordCountsAsChecked(t *testing.T) {
	const broken, healthy = "app-misc/broken", "app-misc/healthy"
	for name, tc := range map[string]struct {
		field   string // what the address the fixer finds answers with
		answers string // the operator's, one line per question
		alone   bool   // no other record in the registry
		code    int
		checked bool // the report shows the broken record as checked
	}{
		"the only record is repaired":    {field: "version", answers: "y\n", alone: true, code: 0, checked: true},
		"one record of two is repaired":  {field: "version", answers: "y\n", code: 0, checked: true},
		"the edit fails and is reverted": {field: "other", answers: "y\nn\n", alone: true, code: 2},
		"the edit fails and is kept":     {field: "other", answers: "y\ny\n", code: 1},
		"the operator declines":          {field: "version", answers: "n\n", code: 1},
	} {
		t.Run(name, func(t *testing.T) {
			moved, found := answering(t, "other", "0"), answering(t, tc.field, "1.2.0")
			c := newTestCLI(t, withDeps(func(d *deps) { repairs(t, d, moved, found) }))

			pkgs := []string{broken}
			if !tc.alone {
				pkgs = []string{healthy, broken}
			}
			writeExitTestPackagesConfig(t, c.Overlay(), moved, pkgs)
			for _, pkg := range pkgs {
				writeExitTestEbuild(t, c.Overlay(), pkg, "0.9.0")
			}
			if !tc.alone {
				// healthy is the first record, so the first address is its own.
				rewrite(t, filepath.Join(c.Overlay(), ".autoupdate", "packages.toml"), moved, answering(t, "version", "0.9.0"))
			}
			feedStdin(t, tc.answers)

			stdout, stderr, code := c.Run("overlay", "autoupdate", "--check", "--force")

			if code != tc.code {
				t.Errorf("exit code = %d, want %d\nstderr: %s", code, tc.code, stderr)
			}
			_, report, _ := strings.Cut(stdout, "Version Check Results")
			for text, want := range map[string]bool{
				fmt.Sprintf("%d package(s) checked", len(pkgs)): true,
				"1.2.0":                tc.checked,
				"could not be checked": !tc.checked,
			} {
				if got := strings.Contains(report, text); got != want {
					t.Errorf("the report says %q: %v, want %v\n%s", text, got, want, stdout)
				}
			}
		})
	}
}

// TestCheck_ABumpARepairRevealsIsValidatedAtOnce: the record's first answer in
// weeks is usually an update, and the run that repaired it asked for the gates.
func TestCheck_ABumpARepairRevealsIsValidatedAtOnce(t *testing.T) {
	moved, found := answering(t, "other", "0"), answering(t, "version", "1.2.0")
	c := newTestCLI(t, withDeps(func(d *deps) {
		repairs(t, d, moved, found)
		d.newApplier = func(string, string, ...autoupdate.ApplierOption) (*autoupdate.Applier, error) {
			return nil, errors.New("the plan is all this test reads")
		}
	}))
	writeExitTestPackagesConfig(t, c.Overlay(), moved, []string{"app-misc/broken"})
	writeExitTestEbuild(t, c.Overlay(), "app-misc/broken", "0.9.0")
	feedStdin(t, "y\n")

	stdout, stderr, _ := c.Run("overlay", "autoupdate", "--check", "--force", "--llm", "--yes")

	_, plan, _ := strings.Cut(stdout, "Validation Plan")
	if want := "app-misc/broken 0.9.0 → 1.2.0"; !strings.Contains(plan, want) {
		t.Errorf("the validation plan does not hold %q\nstdout: %s\nstderr: %s", want, stdout, stderr)
	}
}

// TestPromptRegistryFixes_ReturnsWhatPassesNow: a record that passes again
// without an edit was the server's failure, and is as good an answer as a
// repaired one.
func TestPromptRegistryFixes_ReturnsWhatPassesNow(t *testing.T) {
	for name, tc := range map[string]struct {
		path, answers string
		want          string
	}{
		"passes again without an edit": {path: "version", answers: "y\n", want: "2.0.0"},
		"still fails without an edit":  {path: "nonexistent", answers: "y\n"},
		"declined":                     {path: "version", answers: "n\n"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newRegfixHarness(t)
			h.writeConfig(t, tc.path)

			got := promptRegistryFixes(t.Context(), h.overlayDir, &fakeRegistryFixer{summary: "nothing to edit"},
				h.failuresForFetchError(), strings.NewReader(tc.answers), h.newChecker)

			if tc.want == "" {
				if len(got) != 0 {
					t.Errorf("results = %+v, want none", got)
				}
				return
			}
			if len(got) != 1 || got[0].Package != h.pkg || got[0].UpstreamVersion != tc.want {
				t.Errorf("results = %+v, want %s at %s", got, h.pkg, tc.want)
			}
		})
	}
}
