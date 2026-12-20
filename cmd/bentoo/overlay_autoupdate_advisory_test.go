package main

import (
	"testing"
)

// The option is always returned, on and off: both an offline run and the
// default build an Applier without error.
func TestApplierAdvisoryOptionBuildsInBothModes(t *testing.T) {
	ar := &autoupdateRun{deps: defaultDeps()}
	for _, mode := range []string{"off", ""} {
		t.Setenv(advisoryLookupEnv, mode)
		t.Setenv("GITHUB_TOKEN", "")
		t.Setenv("GH_TOKEN", "")
		if opt := ar.applierAdvisoryOption(); opt == nil {
			t.Errorf("%s=%q: no option returned", advisoryLookupEnv, mode)
		}
	}
}
