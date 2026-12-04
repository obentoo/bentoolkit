package validate

import (
	"context"
	"strings"
	"testing"
)

// mesaClcHeldCPV is the 2026-12-04 case: media-libs/mesa needs a mesa_clc
// snapshot the cooldown still holds back from users.
const mesaClcHeldCPV = "dev-util/mesa_clc-27.0.0_pre20261204"

// TestDependenciesSatisfiedIn_ACooldownHeldDependencyTheHostResolvesIsAPlainInstall
// is the mesa case of 2026-12-04: the host links cooldown.unmask, so the
// resolve succeeds and lists the held version as merely not installed. The
// cooldown is not what stands in the way here, and `cooldown confirm` would
// release the version to every user just to validate on one host.
func TestDependenciesSatisfiedIn_ACooldownHeldDependencyTheHostResolvesIsAPlainInstall(t *testing.T) {
	hermeticRepos(t)
	out := "[ebuild  N    ] " + mesaClcHeldCPV + "::bentoo\n" +
		"[ebuild  N    ] dev-libs/plain-1.0\n" +
		"[ebuild  N    ] media-libs/mesa-27.0.0_pre20261204\n"

	ok, missing, err := DependenciesSatisfiedIn(context.Background(), t.TempDir(), "media-libs/mesa", "27.0.0_pre20261204",
		ResolveScope{CooldownHeld: map[string]bool{mesaClcHeldCPV: true}}, fixedEmerge(&depsSeam{}, out, "0"))
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v, want a determined unsatisfied answer", ok, err)
	}
	if len(missing) != 2 || missing[0] != mesaClcHeldCPV+cooldownUnmaskedNote {
		t.Fatalf("missing = %v, want %s marked as unmasked on this host", missing, mesaClcHeldCPV)
	}
	action := DependencyAction(missing)
	if !strings.Contains(action, "install "+mesaClcHeldCPV) || !strings.HasPrefix(action, "install dev-libs/plain-1.0") {
		t.Errorf("DependencyAction = %q, want a plain install of both", action)
	}
	for _, banned := range []string{"cooldown confirm", "still masks"} {
		if strings.Contains(action, banned) {
			t.Errorf("DependencyAction = %q, names %q for a version this host does not mask", action, banned)
		}
	}
}

// emergeMaskedByCooldown is a resolve refused on a host that does NOT unmask
// cooldown.unmask.
const emergeMaskedByCooldown = "\n!!! All ebuilds that could satisfy \"~" + vulkanLibCPV + "\" have been masked.\n" +
	"!!! One of the following masked packages is required to complete your request:\n" +
	"- " + vulkanLibCPV + "::bentoo (masked by: package.mask)\n" +
	"/var/db/repos/bentoo/profiles/package.mask:\n" +
	"# cooldown since=2026-11-23T20:22:27Z origin=autoupdate line=dev-util/vulkan-utility-libraries\n"

// TestDependenciesSatisfiedIn_AResolveRefusedOnlyByTheCooldownIsAnAnswer: the
// mask is ours and temporary, so the host's answer is "it lacks this version",
// named as held — not an undetermined failure that names nothing.
func TestDependenciesSatisfiedIn_AResolveRefusedOnlyByTheCooldownIsAnAnswer(t *testing.T) {
	hermeticRepos(t)
	held := ResolveScope{CooldownHeld: map[string]bool{vulkanLibCPV: true}}

	ok, missing, err := DependenciesSatisfiedIn(context.Background(), t.TempDir(), "media-libs/vulkan-layers", "1.4.369_p20261126",
		held, fixedEmerge(&depsSeam{}, emergeMaskedByCooldown, "1"))
	if err != nil {
		t.Fatalf("a cooldown-masked resolve was reported as undetermined: %v", err)
	}
	if ok || len(missing) != 1 || missing[0] != vulkanLibCPV+cooldownNote {
		t.Fatalf("missing = %v, want only %s marked as held", missing, vulkanLibCPV)
	}

	// A mask that is not the cooldown's stays undetermined.
	_, _, err = DependenciesSatisfiedIn(context.Background(), t.TempDir(), "media-libs/vulkan-layers", "1.4.369_p20261126",
		ResolveScope{CooldownHeld: map[string]bool{"dev-util/other-1": true}}, fixedEmerge(&depsSeam{}, emergeMaskedByCooldown, "1"))
	if err == nil {
		t.Error("a resolve refused by a mask the cooldown does not hold was read as an answer")
	}
}

// TestDependencyAction_CooldownWording pins what each cooldown case tells the
// operator. `cooldown confirm` is never the remedy: it releases the version to
// every user, which is not the operator's to decide for a local validation.
func TestDependencyAction_CooldownWording(t *testing.T) {
	cases := []struct {
		name     string
		missing  []string
		want     []string
		mustNot  []string
		wantHead string
	}{
		{
			name:     "masked on this host names the unmask link and the lab VM",
			missing:  []string{vulkanLibCPV + cooldownNote},
			wantHead: "install " + vulkanLibCPV,
			want:     []string{"cooldown masks on this host", ".autoupdate/cooldown.unmask", "docs/autoupdate.md", "lab VM"},
			mustNot:  []string{"cooldown confirm"},
		},
		{
			name:     "unmasked on this host is a plain install noting the users' cooldown",
			missing:  []string{mesaClcHeldCPV + cooldownUnmaskedNote},
			wantHead: "install " + mesaClcHeldCPV,
			want:     []string{"still under the cooldown for users"},
			mustNot:  []string{"cooldown confirm", "lab VM", "cooldown.unmask"},
		},
		{
			name:     "plain entries come first and keep their own wording",
			missing:  []string{"dev-libs/plain-1.0", vulkanLibCPV + cooldownNote},
			wantHead: "install dev-libs/plain-1.0 and install " + vulkanLibCPV,
			mustNot:  []string{"cooldown confirm"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			action := DependencyAction(tc.missing)
			if !strings.HasPrefix(action, tc.wantHead) {
				t.Errorf("DependencyAction = %q, want it to start with %q", action, tc.wantHead)
			}
			for _, w := range tc.want {
				if !strings.Contains(action, w) {
					t.Errorf("DependencyAction = %q, missing %q", action, w)
				}
			}
			for _, b := range tc.mustNot {
				if strings.Contains(action, b) {
					t.Errorf("DependencyAction = %q, must not contain %q", action, b)
				}
			}
		})
	}
}
