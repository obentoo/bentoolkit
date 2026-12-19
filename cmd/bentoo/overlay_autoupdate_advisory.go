package main

import (
	"os"

	"github.com/obentoo/bentoolkit/internal/autoupdate"
	"github.com/obentoo/bentoolkit/internal/autoupdate/advisory"
	"github.com/obentoo/bentoolkit/internal/autoupdate/fetch"
	"github.com/obentoo/bentoolkit/internal/common/github"
)

// advisoryLookupEnv set to "off" disables the lookup: an offline run (a lab
// worker with no route out) would otherwise spend a timeout per masked bump
// before masking it anyway, and the command tests must not reach the network.
const advisoryLookupEnv = "BENTOO_ADVISORY_LOOKUP"

// applierAdvisoryOption turns on the cooldown's security-advisory lookup for
// an Applier: a version that fixes a published CVE/GHSA is promoted unmasked,
// the overlay's policy that a security fix must not wait. The client is built
// like the vendor step's (retrying, the run's logger and timeout) and carries
// the GitHub token when one resolves, since the advisories and releases
// endpoints share the 60 req/h anonymous cap with the check.
//
// A token that cannot be resolved is logged at DEBUG only: --check already
// warns about it, and an unauthenticated lookup that hits the cap fails, which
// leaves the version masked — the safe outcome.
func (ar *autoupdateRun) applierAdvisoryOption() autoupdate.ApplierOption {
	if os.Getenv(advisoryLookupEnv) == "off" {
		return autoupdate.WithApplierAdvisories(nil)
	}
	client := fetch.NewRetryableHTTPClient()
	client.SetLogger(ar.log())
	client.SetRequestTimeout(ar.vendor.HTTPTimeout)
	token, err := github.ResolveToken()
	if err != nil {
		ar.log().Debug("advisory lookup: GitHub token not resolved; GitHub requests go unauthenticated", "err", err)
	}
	if token != "" {
		client.SetGitHubToken(token)
	}
	return autoupdate.WithApplierAdvisories(advisory.New(client))
}
