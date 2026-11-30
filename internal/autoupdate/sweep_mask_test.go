package autoupdate

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
)

// The overlay as it stood on 2026-11-29: mdds 4 and libixion 0.21 are masked
// by hand (LibreOffice 27.2 does not build against the mdds 4 API) while
// packages.toml already pins them. The sweep kept the masked 4.0.0 and deleted
// 3.2.1, the only version a host could install.
const mddsHandMask = "# LibreOffice 27.2 breaks on the mdds 4 API.\n" +
	">=dev-util/mdds-4\n" +
	">=dev-libs/libixion-0.21\n\n"

var (
	mddsTree = map[string][]string{
		"dev-util/mdds":     {"3.1.0", "3.2.1", "4.0.0"},
		"dev-libs/libixion": {"0.20.0", "0.21.0"},
	}
	mddsCfgs = map[string]registry.PackageConfig{
		"dev-util/mdds":     {Version: "4.0.0"},
		"dev-libs/libixion": {Version: "0.21.0"},
	}
)

func TestPlanOverlaySweep_KeepsTheUnmaskedPredecessorOfAHandMaskedPin(t *testing.T) {
	overlay := sweepOverlay(t, mddsTree, mddsHandMask)

	batch, err := PlanOverlaySweep(nil, overlay, mddsCfgs, "")
	if err != nil {
		t.Fatalf("PlanOverlaySweep: %v", err)
	}

	mdds := planFor(t, batch, "dev-util/mdds")
	if !slices.Equal(mdds.Remove, []string{"3.1.0"}) {
		t.Errorf("mdds: planned removals %v, want [3.1.0]", mdds.Remove)
	}
	if got := mdds.Keep["3.2.1"]; got != maskHolderPrefix+">=dev-util/mdds-4" {
		t.Errorf("mdds: 3.2.1 kept by %q, want the package.mask line", got)
	}
	if got := mdds.Keep["4.0.0"]; got != "dev-util/mdds" {
		t.Errorf("mdds: 4.0.0 kept by %q, want its entry", got)
	}

	// libixion's 0.20.0 is the fallback of its masked pin, so the directory
	// holds nothing unclaimed and is not a candidate at all.
	for _, d := range batch.Dirs {
		if d.Atom == "dev-libs/libixion" {
			t.Errorf("libixion planned (%v); 0.20.0 is the only unmasked version", d.Remove)
		}
	}
	plan, err := planSweep(nil, overlay, mddsCfgs, "dev-libs/libixion")
	if err != nil {
		t.Fatalf("planSweep: %v", err)
	}
	if atom, ok := MaskHolderAtom(plan.Keep["0.20.0"]); !ok || atom != ">=dev-libs/libixion-0.21" || len(plan.Remove) != 0 {
		t.Errorf("libixion: 0.20.0 kept by %q, removals %v", plan.Keep["0.20.0"], plan.Remove)
	}
	if batch.TotalRemove != 1 {
		t.Errorf("TotalRemove = %d, want 1", batch.TotalRemove)
	}

	t.Run("control: no mask, swept as before", func(t *testing.T) {
		overlay := sweepOverlay(t, mddsTree, "")
		batch, err := PlanOverlaySweep(nil, overlay, mddsCfgs, "")
		if err != nil {
			t.Fatalf("PlanOverlaySweep: %v", err)
		}
		if got := planFor(t, batch, "dev-util/mdds").Remove; !slices.Equal(got, []string{"3.1.0", "3.2.1"}) {
			t.Errorf("mdds: planned removals %v, want [3.1.0 3.2.1]", got)
		}
	})
}

func TestReconcile_DoesNotReportTheMaskFallbackAsUnclaimed(t *testing.T) {
	overlay := sweepOverlay(t, mddsTree, mddsHandMask)

	var unclaimed []string
	for _, d := range Reconcile(nil, overlay, mddsCfgs) {
		if d.Kind == UnclaimedEbuild {
			unclaimed = append(unclaimed, d.Key+"-"+d.Disk)
		}
	}
	if !slices.Equal(unclaimed, []string{"dev-util/mdds-3.1.0"}) {
		t.Errorf("unclaimed = %v, want [dev-util/mdds-3.1.0]", unclaimed)
	}
}

func TestMaskProtected_Operators(t *testing.T) {
	const pkg = "app-misc/foo"
	for _, c := range []struct {
		name     string
		mask     string
		versions []string
		pin      string
		series   string
		want     map[string]string // version -> masking line; nil = nothing protected
		remove   []string
	}{
		{"bare atom masks everything: nothing unmasked to keep", "app-misc/foo\n", []string{"1.0", "2.0"}, "2.0", "", nil, []string{"1.0"}},
		{">=", ">=app-misc/foo-2\n", []string{"1.0", "1.5", "2.0"}, "2.0", "", map[string]string{"1.5": ">=app-misc/foo-2"}, []string{"1.0"}},
		{">", ">app-misc/foo-1.5\n", []string{"1.0", "1.5", "2.0"}, "2.0", "", map[string]string{"1.5": ">app-misc/foo-1.5"}, []string{"1.0"}},
		{"=", "=app-misc/foo-2.0\n", []string{"1.0", "1.5", "2.0"}, "2.0", "", map[string]string{"1.5": "=app-misc/foo-2.0"}, []string{"1.0"}},
		{"= with -r", "=app-misc/foo-2.0-r1\n", []string{"1.5", "2.0", "2.0-r1"}, "2.0-r1", "", map[string]string{"2.0": "=app-misc/foo-2.0-r1"}, []string{"1.5"}},
		{"~ covers every revision", "~app-misc/foo-2.0\n", []string{"1.5", "2.0", "2.0-r1"}, "2.0-r1", "", map[string]string{"1.5": "~app-misc/foo-2.0"}, []string{"2.0"}},
		{"=* glob", "=app-misc/foo-2*\n", []string{"1.5", "2.0", "2.1"}, "2.1", "", map[string]string{"1.5": "=app-misc/foo-2*"}, []string{"2.0"}},
		{"< masks below: newest unmasked kept", "<app-misc/foo-2\n", []string{"1.0", "3.0"}, "1.0", `^1\.`, map[string]string{"3.0": "<app-misc/foo-2"}, nil},
		{"<= masks below: newest unmasked kept", "<=app-misc/foo-2.0\n", []string{"1.0", "2.0", "3.0"}, "2.0", `^[12]\.`, map[string]string{"3.0": "<=app-misc/foo-2.0"}, []string{"1.0"}},
		{"unmasked pin needs nothing", ">=app-misc/foo-3\n", []string{"1.0", "2.0", "3.0"}, "2.0", "", nil, []string{"1.0"}},
		{"own repository qualifier is honoured", ">=app-misc/foo-2::bentoo\n", []string{"1.0", "2.0"}, "2.0", "", map[string]string{"1.0": ">=app-misc/foo-2::bentoo"}, nil},
		{"another repository's line masks nothing here", ">app-misc/foo-1.0:0::gentoo\n", []string{"1.0", "2.0"}, "2.0", "", nil, []string{"1.0"}},
		{"a prefix-named package is not this one", ">=app-misc/foo-bin-2\n", []string{"1.0", "2.0"}, "2.0", "", nil, []string{"1.0"}},
		{"cooldown block lines are the cooldown's", cooldownEmptyBlockWith("=app-misc/foo-9.0"), []string{"1.0", "2.0"}, "2.0", "", nil, []string{"1.0"}},
		{"slot that does not match masks nothing", ">=app-misc/foo-2:5\n", []string{"1.0", "2.0"}, "2.0", "", nil, []string{"1.0"}},
		{"matching slot masks", ">=app-misc/foo-2:0\n", []string{"1.0", "2.0"}, "2.0", "", map[string]string{"1.0": ">=app-misc/foo-2:0"}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			overlay := sweepOverlay(t, map[string][]string{pkg: c.versions}, c.mask)
			if err := os.WriteFile(filepath.Join(overlay, "profiles", "repo_name"), []byte("bentoo\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			plan, err := planSweep(nil, overlay, map[string]registry.PackageConfig{pkg: {Version: c.pin, Series: c.series}}, pkg)
			if err != nil {
				t.Fatalf("planSweep: %v", err)
			}
			got := map[string]string{}
			for v, holder := range plan.Keep {
				if atom, ok := MaskHolderAtom(holder); ok {
					got[v] = atom
				}
			}
			if len(got) != len(c.want) {
				t.Errorf("mask-kept %v, want %v", got, c.want)
			}
			for v, line := range c.want {
				if got[v] != line {
					t.Errorf("mask-kept %v, want %v", got, c.want)
				}
			}
			if !slices.Equal(plan.Remove, c.remove) {
				t.Errorf("Remove = %v, want %v", plan.Remove, c.remove)
			}
		})
	}
}

// cooldownEmptyBlockWith is a cooldown block holding atom, which belongs to
// the cooldown and not to the hand masks.
func cooldownEmptyBlockWith(atom string) string {
	return strings.Replace(cooldownEmptyBlock, "# END bentoo-cooldown\n",
		"# cooldown since=2026-11-05T00:00:00Z origin=autoupdate\n"+atom+"\n# END bentoo-cooldown\n", 1)
}

// A masked kept version keeps the newest unmasked version of its own SLOT,
// not a newer one of another SLOT that happens to sort above it.
func TestMaskProtected_PrefersTheMaskedVersionsSlot(t *testing.T) {
	const pkg = "app-misc/foo"
	overlay := writeSweepOverlay(t, pkg, []sweepEbuild{
		{version: "1.5", slot: "1"},
		{version: "2.0", slot: "2"},
		{version: "2.5", slot: "1"},
	})
	if err := os.MkdirAll(filepath.Join(overlay, "profiles"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(overlay, "profiles", "package.mask"), []byte("=app-misc/foo-2.5\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	plan, err := planSweep(nil, overlay, map[string]registry.PackageConfig{pkg: {Version: "2.5"}}, pkg)
	if err != nil {
		t.Fatalf("planSweep: %v", err)
	}
	if _, ok := MaskHolderAtom(plan.Keep["1.5"]); !ok {
		t.Errorf("1.5 (slot 1) kept by %q, want the mask line; Keep = %v", plan.Keep["1.5"], plan.Keep)
	}
	if !slices.Equal(plan.Remove, []string{"2.0"}) {
		t.Errorf("Remove = %v, want [2.0]", plan.Remove)
	}
}

// profiles/package.mask may be a directory of files, read the way Portage
// reads one.
func TestReadOverlayMasks_Directory(t *testing.T) {
	overlay := t.TempDir()
	dir := filepath.Join(overlay, "profiles", "package.mask")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"10-libreoffice": ">=dev-util/mdds-4\n",
		".hidden":        "=dev-util/mdds-3.2.1\n",
		"old~":           "=dev-util/mdds-3.1.0\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	masks, err := readOverlayMasks(overlay, "dev-util/mdds")
	if err != nil {
		t.Fatalf("readOverlayMasks: %v", err)
	}
	if len(masks) != 1 || masks[0].text != ">=dev-util/mdds-4" {
		t.Errorf("masks = %+v, want only >=dev-util/mdds-4", masks)
	}
}

// A package.mask that cannot be read cannot say what is masked, so the
// directory is not planned at all rather than planned without it.
func TestPlanOverlaySweep_UnreadableMaskPlansNothing(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a mode-000 file")
	}
	overlay := sweepOverlay(t, mddsTree, mddsHandMask)
	maskPath := filepath.Join(overlay, "profiles", "package.mask")
	if err := os.Chmod(maskPath, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(maskPath, 0o644) })

	batch, err := PlanOverlaySweep(nil, overlay, mddsCfgs, "")
	if err != nil {
		if !strings.Contains(err.Error(), "package.mask") {
			t.Errorf("the refusal does not name profiles/package.mask: %v", err)
		}
		return
	}
	if batch.TotalRemove != 0 {
		t.Errorf("TotalRemove = %d with an unreadable package.mask, want 0", batch.TotalRemove)
	}
}

// The apply-time sweep (--apply --clean) plans through the same rules: the
// bump to a version masked by hand keeps the previous one.
func TestApplyClean_KeepsThePredecessorOfAHandMaskedBump(t *testing.T) {
	const pkg = "dev-util/mdds"
	f := newCooldownFixture(t, []cooldownBump{{pkg, "3.2.1", "4.0.0"}},
		map[string][]string{pkg: {"3.1.0"}},
		map[string]registry.PackageConfig{pkg: {Version: "3.2.1"}},
		">=dev-util/mdds-4\n", WithApplierClean(true))
	r := applyOne(t, f, pkg)
	if !r.Success {
		t.Fatalf("the apply failed: %v", r.Error)
	}
	if !f.ebuildExists(pkg, "3.2.1") {
		t.Error("--clean deleted 3.2.1, the only unmasked version")
	}
	if !f.ebuildExists(pkg, "4.0.0") {
		t.Error("--clean deleted the new 4.0.0")
	}
	if f.ebuildExists(pkg, "3.1.0") {
		t.Error("--clean kept 3.1.0, below the unmasked predecessor")
	}
	if atom, ok := MaskHolderAtom(r.CleanKept["3.2.1"]); !ok || atom != ">=dev-util/mdds-4" {
		t.Errorf("CleanKept[3.2.1] = %q, want the package.mask line", r.CleanKept["3.2.1"])
	}
}
