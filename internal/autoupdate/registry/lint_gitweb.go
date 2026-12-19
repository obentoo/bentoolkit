package registry

import (
	"net/url"
	"strings"
)

// gitwebHost is Gentoo's cgit front end. It answered 502 on 2026-12-13 and
// 2026-12-14, and every record probing it with nothing else to ask turned
// into a check ERROR (catalyst, then java-config), so a probe of it needs a
// fallback_url: the gentoo/<repo> GitHub mirror carries the same tags.
const gitwebHost = "gitweb.gentoo.org"

// lintGitwebWithoutFallback reports every enabled record whose url probes
// gitwebHost and declares no fallback_url. A disabled record is skipped: the
// regular check never probes it. No repair is offered: the mirror's tag names
// differ per repository, so the fallback pattern has to be measured.
func lintGitwebWithoutFallback(pkgs map[string]PackageConfig) []LintIssue {
	var issues []LintIssue
	for _, pkg := range sortedKeys(pkgs) {
		cfg := pkgs[pkg]
		if !cfg.IsEnabled() || cfg.FallbackURL != "" {
			continue
		}
		u, err := url.Parse(cfg.URL)
		if err != nil || !strings.EqualFold(u.Hostname(), gitwebHost) {
			continue
		}
		issues = append(issues, LintIssue{
			Package: pkg,
			Rule:    LintGitwebFallback,
			Message: "url probes " + gitwebHost + " with no fallback_url, so a gitweb outage turns the check into an error; " +
				"add the gentoo/<repo> GitHub mirror's matching-refs as fallback_url (see dev-util/catalyst)",
		})
	}
	return issues
}
