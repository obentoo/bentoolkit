package autoupdate

import (
	"strings"
	"testing"
	"time"

	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/obentoo/bentoolkit/internal/autoupdate/validate"
)

// A decline on an unreadable private key never tells the operator to open the
// key to the portage group: that would widen a Secure Boot or module signing
// key for a proof that does not even need it.
func TestPreconditionDeclineNeverSuggestsWideningAKey(t *testing.T) {
	env := preconditionGateFixture(t)
	if err := env.cache.SetPrecondition(env.pkg, env.key); err != nil {
		t.Fatalf("SetPrecondition: %v", err)
	}

	gates, err := env.applier.runBuildGates(t.Context(), env.cand, env.pkg, "1.29.2", validate.DepthDecision{Depth: validate.DepthConfigure}, &ApplyResult{})
	if err != nil {
		t.Fatalf("runBuildGates: %v", err)
	}
	if len(gates) == 0 {
		t.Fatal("no gate was reported at configure depth")
	}
	for _, g := range gates {
		if !strings.Contains(g.Reason, env.key) {
			t.Fatalf("gate %s did not decline on the recorded key: %q", g.Gate, g.Reason)
		}
		lower := strings.ToLower(g.Reason)
		for _, banned := range []string{"make it readable", "portage group", "chmod", "chown"} {
			if strings.Contains(lower, banned) {
				t.Errorf("gate %s advises widening a private key (%q): %q", g.Gate, banned, g.Reason)
			}
		}
		if !strings.Contains(g.Reason, "lab VM") || !strings.Contains(g.Reason, "keep its permissions") {
			t.Errorf("gate %s gives no safe way forward: %q", g.Gate, g.Reason)
		}
	}
}

// Advice for a path that is not key material is unchanged.
func TestPreconditionDeclineReasonForAPlainFile(t *testing.T) {
	got := preconditionDeclineReason("/usr/share/foo/data.bin", "cat/pkg", "1.0")
	if !strings.Contains(got, "make it readable by the portage group") {
		t.Errorf("a plain file lost its advice: %q", got)
	}
	for _, path := range []string{
		"/var/lib/sbctl/keys/db/db.key", "/etc/kernel/keys/module-signing.key",
		"/etc/portage/secureboot.pem", "/root/private/thing",
	} {
		if !looksLikePrivateKey(path) {
			t.Errorf("%s is not read as key material", path)
		}
	}
}

// A record written before gates stopped signing (no signing_disabled field)
// named a key only a signing build reads. It must not keep the gate declining:
// the record is dropped and the gate builds, even though the key is still
// unreadable by the build user.
func TestARecordFromASigningGateNoLongerDeclines(t *testing.T) {
	env := preconditionGateFixture(t)
	env.cache.Preconditions = map[string]fetch.PreconditionRecord{
		env.pkg: {Path: env.key, RecordedAt: time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)},
	}
	if err := env.cache.Save(); err != nil {
		t.Fatalf("writing the old-format record: %v", err)
	}

	gates, err := env.applier.runBuildGates(t.Context(), env.cand, env.pkg, "1.29.2", validate.DepthDecision{Depth: validate.DepthConfigure}, &ApplyResult{})
	if err != nil {
		t.Fatalf("runBuildGates: %v", err)
	}
	for _, g := range gates {
		if strings.Contains(g.Reason, "declines rather than buy the same failure again") {
			t.Errorf("gate %s still declined on a record a signing gate wrote: %q", g.Gate, g.Reason)
		}
	}
	if rec, ok := env.reopen(t).Precondition(env.pkg); ok {
		t.Errorf("the old record survived: %+v", rec)
	}
}

// A record written now carries the marker, so a real precondition still
// declines (TestRecordedPreconditionDeclinesTheGate) instead of being dropped.
func TestANewRecordIsMarkedAsFromAnUnsigningGate(t *testing.T) {
	env := preconditionGateFixture(t)
	if err := env.cache.SetPrecondition(env.pkg, env.key); err != nil {
		t.Fatalf("SetPrecondition: %v", err)
	}
	rec, ok := env.reopen(t).Precondition(env.pkg)
	if !ok || !rec.SigningDisabled {
		t.Errorf("a fresh record does not say it was observed with signing disabled: %+v", rec)
	}
}
