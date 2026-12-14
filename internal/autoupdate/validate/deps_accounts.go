package validate

import "strings"

// OnlyAccountsMissing reports whether every unsatisfied entry is a plain
// acct-group/ or acct-user/ package to install, and there is at least one.
//
// Such a package creates a system user or group, which only src_install and
// pkg_*inst read (fowners, keepdir ownership); no phase up to src_compile
// does. Requiring it installed kept net-vpn/obscura WAIT on every run of
// 2026-12-11 to 2026-12-14 for want of acct-group/obscura-0, while its
// configure phase never looks the group up. Entries carrying a note (a
// blocker, a sibling candidate, a cooldown hold) are another situation and
// answer false.
func OnlyAccountsMissing(missing []string) bool {
	if len(missing) == 0 {
		return false
	}
	for _, entry := range missing {
		if strings.ContainsRune(entry, ' ') {
			return false
		}
		if !strings.HasPrefix(entry, "acct-group/") && !strings.HasPrefix(entry, "acct-user/") {
			return false
		}
	}
	return true
}
