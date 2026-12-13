package validate

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const depsPolicyTargets = "[required]\npython_targets = [\"python3_15\"]\npython_single_target = [\"python3_15\"]\n"

// depsPolicyOverlay writes an overlay with the python3_15 policy and the
// given ebuilds (path relative to the overlay → text).
func depsPolicyOverlay(t *testing.T, ebuilds map[string]string) string {
	t.Helper()
	overlay := t.TempDir()
	files := map[string]string{".autoupdate/targets.toml": depsPolicyTargets}
	for k, v := range ebuilds {
		files[k] = v
	}
	for rel, body := range files {
		path := filepath.Join(overlay, rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return overlay
}

// app-arch/rpm-6.1.1 (2026-12-13): python-single-r1 behind USE=python, so
// emerge prints the conditional form, which `overlay validate` called
// undetermined.
func TestPolicyExplainerConditionalRequiredUse(t *testing.T) {
	rpm := "EAPI=8\nLUA_COMPAT=( lua5-{3,4} )\nPYTHON_COMPAT=( python3_{11..14} )\ninherit cmake lua-single python-single-r1\n"
	overlay := depsPolicyOverlay(t, map[string]string{"app-arch/rpm/rpm-6.1.0.ebuild": rpm})
	target := ebuildTarget{atom: "app-arch/rpm", version: "6.1.1", dir: filepath.Join(overlay, "app-arch/rpm")}
	refusal := fmt.Errorf("the pretend resolve failed: %w", &RequiredUseError{Constraints: []string{
		"python? ( exactly-one-of ( python_single_target_python3_12 python_single_target_python3_13 python_single_target_python3_14 ) )",
	}, cause: ErrDependenciesUndetermined})

	reason, ok := policyExplainer(overlay, target, []byte(rpm))(nil, refusal)
	if !ok {
		t.Fatal("the conditional REQUIRED_USE refusal was not explained by the policy")
	}
	for _, w := range []string{"python_single_target: missing python3_15", "add python3_15 to PYTHON_COMPAT in the ebuild"} {
		if !strings.Contains(reason, w) {
			t.Errorf("reason %q does not carry %q", reason, w)
		}
	}
	if _, ok := policyExplainer(overlay, target, []byte(rpm))(nil, errors.New("emerge: not found")); ok {
		t.Error("a resolve that merely failed was explained")
	}
	if _, ok := policyExplainer(overlay, target, []byte(rpm))(nil, &RequiredUseError{Constraints: []string{"images? ( !minimal )"}}); ok {
		t.Error("a constraint outside the policy was explained")
	}
	widened := strings.Replace(rpm, "{11..14}", "{11..15}", 1)
	if _, ok := policyExplainer(overlay, target, []byte(widened))(nil, refusal); ok {
		t.Error("an ebuild offering python3_15 was blamed for the refusal")
	}
}

// media-plugins/gst-plugins-qt6-1.28.10: python-any-r1 and no python3_15, read
// as "install dev-lang/python-3.13.18_p1".
func TestPolicyExplainerAnyCompatGap(t *testing.T) {
	gst := "EAPI=8\nPYTHON_COMPAT=( python3_{11..13} )\ninherit meson python-any-r1\nBDEPEND=\"${PYTHON_DEPS}\"\n"
	missing := []string{"dev-lang/python-3.13.18_p1", "dev-qt/qtbase-6.12.1"}
	for name, tc := range map[string]struct {
		sibling string
		want    string
	}{
		"shared by the published version": {gst, "no published version offers a required implementation either"},
		"a regression":                    {strings.Replace(gst, "{11..13}", "{11..15}", 1), "another version of it offers one"},
	} {
		overlay := depsPolicyOverlay(t, map[string]string{"media-plugins/gst-plugins-qt6/gst-plugins-qt6-1.28.9.ebuild": tc.sibling})
		target := ebuildTarget{atom: "media-plugins/gst-plugins-qt6", version: "1.28.10", dir: filepath.Join(overlay, "media-plugins/gst-plugins-qt6")}
		reason, ok := policyExplainer(overlay, target, []byte(gst))(missing, nil)
		if !ok {
			t.Fatalf("%s: the PYTHON_COMPAT gap was not explained", name)
		}
		if !strings.Contains(reason, tc.want) || !strings.Contains(reason, "widen PYTHON_COMPAT in the ebuild to include python3_15") {
			t.Errorf("%s: reason %q, want %q and the ebuild edit", name, reason, tc.want)
		}
		if strings.Contains(reason, "install ") {
			t.Errorf("%s: reason %q tells the operator to install something", name, reason)
		}
	}
	if _, ok := policyExplainer(t.TempDir(), ebuildTarget{atom: "media-plugins/gst-plugins-qt6", version: "1.28.10"}, []byte(gst))(missing, nil); ok {
		t.Error("an overlay without a policy reworded the missing list")
	}
}
