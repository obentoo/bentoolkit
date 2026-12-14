package registry

import "testing"

func TestLintGitwebWithoutFallback(t *testing.T) {
	off := false
	gitweb := "https://gitweb.gentoo.org/proj/java-config.git/refs/tags"
	pkgs := map[string]PackageConfig{
		"dev-java/java-config":     {URL: gitweb},
		"dev-util/catalyst":        {URL: gitweb, FallbackURL: "https://api.github.com/repos/gentoo/catalyst/git/matching-refs/tags/"},
		"sys-process/iotop":        {URL: gitweb, Enabled: &off},
		"app-misc/elsewhere":       {URL: "https://github.com/x/y/releases"},
		"app-misc/unparsable-host": {URL: "://bad"},
	}
	issues := lintGitwebWithoutFallback(pkgs)
	if len(issues) != 1 || issues[0].Package != "dev-java/java-config" || issues[0].Rule != LintGitwebFallback {
		t.Fatalf("issues = %+v, want java-config alone", issues)
	}
	if issues[0].Fix != FixNone {
		t.Errorf("Fix = %q: a fallback pattern must be measured, never written by --fix", issues[0].Fix)
	}
}
