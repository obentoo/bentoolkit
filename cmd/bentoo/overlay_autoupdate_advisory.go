package main

import (
	"log/slog"
	"os"
	"time"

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
// the overlay's policy that a security fix must not wait.
func (ar *autoupdateRun) applierAdvisoryOption() autoupdate.ApplierOption {
	return autoupdate.WithApplierAdvisories(ar.advisoryFinder())
}

// advisoryFinder is the run's advisory lookup, or nil when it is turned off.
func (ar *autoupdateRun) advisoryFinder() autoupdate.AdvisoryFinder {
	if os.Getenv(advisoryLookupEnv) == "off" {
		return nil
	}
	return ar.deps.newAdvisoryFinder(ar.log(), ar.vendor.HTTPTimeout)
}

// newAdvisoryFinder builds the production lookup. The client is built like the
// vendor step's (retrying, the run's logger and timeout) and carries the GitHub
// token when one resolves, since the advisories and releases endpoints share
// the 60 req/h anonymous cap with the check.
//
// A token that cannot be resolved is logged at DEBUG only: --check already
// warns about it, and an unauthenticated lookup that hits the cap fails, which
// leaves the version masked — the safe outcome.
func newAdvisoryFinder(log *slog.Logger, timeout time.Duration) autoupdate.AdvisoryFinder {
	client := fetch.NewRetryableHTTPClient()
	client.SetLogger(log)
	client.SetRequestTimeout(timeout)
	token, err := github.ResolveToken()
	if err != nil {
		log.Debug("advisory lookup: GitHub token not resolved; GitHub requests go unauthenticated", "err", err)
	}
	if token != "" {
		client.SetGitHubToken(token)
	}
	return advisory.New(client)
}
