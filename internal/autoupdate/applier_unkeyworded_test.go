package autoupdate

import (
	"os"
	"strings"
	"testing"

	"github.com/obentoo/bentoolkit/internal/autoupdate/registry"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// ::gentoo ships a version it holds back with its KEYWORDS commented out
// (sys-apps/coreutils 9.13 on 2026-12-26). The bump waits with that reason, and
// nothing is staged or built.
func TestUnkeywordedInGentoo_TheBumpWaits(t *testing.T) {
	const from, to = "1.28.9", "1.28.10"
	held := strings.Replace(gstEbuild("~amd64", "0.4.41"), "KEYWORDS=", "#KEYWORDS=", 1)
	for name, tc := range map[string]struct {
		ours, theirs string
		waits        bool
	}{
		"held back by ::gentoo":           {gstEbuild("~amd64", "0.4.33"), held, true},
		"keyworded by ::gentoo":           {gstEbuild("~amd64", "0.4.33"), gstEbuild("~amd64", "0.4.41"), false},
		"our copy is unkeyworded as well": {gstEbuild("", "0.4.33"), held, false},
	} {
		t.Run(name, func(t *testing.T) {
			w := newRemirrorWorld(t, to)
			w.write(t, w.overlay, gstPkg, from, tc.ours)
			w.write(t, w.gentoo, gstPkg, from, tc.ours)
			w.write(t, w.gentoo, gstPkg, to, tc.theirs)
			pending, err := NewPendingList(w.config)
			if err != nil {
				t.Fatal(err)
			}
			update := PendingUpdate{Package: gstPkg, CurrentVersion: from, NewVersion: to, Status: StatusPending}
			if err := pending.Add(update); err != nil {
				t.Fatal(err)
			}
			a := w.applier(t, pending, gstPkg, registry.PackageConfig{})
			if got := a.unkeywordedInGentoo(gstPkg, from, to, &update) != ""; got != tc.waits {
				t.Fatalf("waits = %v, want %v", got, tc.waits)
			}
			if !tc.waits {
				return
			}

			checked := a.Validate(t.Context(), gstPkg, validate.DepthCompile)
			if len(checked.Gates) != 1 || checked.Gates[0].Declined != validate.DeclineHost || !strings.Contains(checked.Gates[0].Reason, "without KEYWORDS") {
				t.Errorf("the check answered %+v, want one gate waiting on ::gentoo's KEYWORDS", checked.Gates)
			}
			applied, err := a.Apply(t.Context(), gstPkg)
			if err != nil || len(applied.Waiting) != 1 || !strings.Contains(applied.Waiting[0], "without KEYWORDS") {
				t.Errorf("the apply answered %+v, %v, want it waiting on ::gentoo's KEYWORDS", applied, err)
			}
			if entries, _ := os.ReadDir(w.staging); len(entries) != 0 {
				t.Errorf("something was staged: %v", entries)
			}
		})
	}
}
