package autoupdate

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// s090RouteURL is req's URL with the cacheBypassURI parameter removed, so a
// fake keyed on the bare vendor URI answers the probes that carry one.
func s090RouteURL(u *url.URL) string {
	if !strings.Contains(u.RawQuery, "bentoo-verify=") {
		return u.String()
	}
	c := *u
	q := c.Query()
	q.Del("bentoo-verify")
	c.RawQuery = q.Encode()
	return c.String()
}

func TestCacheBypassURIAddsAFreshQuery(t *testing.T) {
	const bare = "https://distfiles.obentoo.org/x-1-vendor.tar.xz"
	got := cacheBypassURI(bare)
	if !strings.HasPrefix(got, bare+"?bentoo-verify=") {
		t.Fatalf("cacheBypassURI(%q) = %q, want the bare URI plus ?bentoo-verify=", bare, got)
	}
	if got := cacheBypassURI(bare + "?a=1"); !strings.HasPrefix(got, bare+"?a=1&bentoo-verify=") {
		t.Fatalf("an existing query must be kept and extended with &, got %q", got)
	}
}

// The 2026-12-21 proton-mail-bridge run: the check's HEAD on the bare vendor
// URL made the CDN cache a 404 for a year before the upload. No request a run
// makes before the tarball exists may name the bare URL.
func TestVendorProbeNeverRequestsTheBareURL(t *testing.T) {
	tr := &s090Transport{}
	const uri = "https://distfiles.obentoo.org/govulncheck-1.9.0-vendor.tar.xz"
	a := &Applier{httpClient: s090Client(tr)}
	out := VendorOutcome{Generated: true, URI: uri, SHA512: "00"}
	if a.vendorServed(t.Context(), out) {
		t.Fatal("vendorServed = true for a URI that answers 404")
	}
	for _, r := range tr.rawRequests() {
		if r.url == uri {
			t.Fatalf("%s %s was requested bare before the upload; every pre-upload request needs a cache-bypass query", r.method, r.url)
		}
		if r.method != http.MethodGet || !strings.Contains(r.url, "bentoo-verify=") {
			t.Fatalf("unexpected request %s %s", r.method, r.url)
		}
	}
}

// rawRequests are the requests as sent, query strings included.
func (tr *s090Transport) rawRequests() []s090RawRequest {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]s090RawRequest(nil), tr.raw...)
}

// s090RawRequest is one request exactly as it reached the fake.
type s090RawRequest struct{ method, url string }

// The check-time HEAD that decides "generate" must carry the bypass query too.
func TestPrepareVendorProbeBypassesTheCDNCache(t *testing.T) {
	t.Setenv("GOFLAGS", "-mod=mod")
	f := s090Fixture(t, "1.9.0", "go-module", s090VendorOK)
	f.tr.set(http.MethodHead, s090VendorOK, s090Resp{status: 404})

	if _, err := f.prepare(t); err != nil {
		t.Fatalf("prepareVendorDistfile: %v", err)
	}
	probed := false
	for _, r := range f.tr.rawRequests() {
		if r.url == s090VendorOK {
			t.Fatalf("%s %s: the vendor URL was requested bare before any upload", r.method, r.url)
		}
		if r.method == http.MethodHead && strings.HasPrefix(r.url, s090VendorOK+"?bentoo-verify=") {
			probed = true
		}
	}
	if !probed {
		t.Fatalf("no HEAD probe with a cache-bypass query; requests: %v", f.tr.rawRequests())
	}
}
