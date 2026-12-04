package config

import (
	"testing"
	"time"
)

// overlay.fetch_ttl is read in seconds; unset means DefaultFetchTTL, while
// zero and negative mean "always fetch", which GetFetchTTL reports as zero.
func TestGetFetchTTL(t *testing.T) {
	cases := []struct {
		name, body string
		want       time.Duration
	}{
		{"unset", minimalValidateConfigYAML, 10 * time.Minute},
		{"seconds", minimalValidateConfigYAML + "  fetch_ttl: 90\n", 90 * time.Second},
		{"zero disables", minimalValidateConfigYAML + "  fetch_ttl: 0\n", 0},
		{"negative disables", minimalValidateConfigYAML + "  fetch_ttl: -5\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := writeValidateConfig(t, tc.body)
			if got := cfg.GetFetchTTL(); got != tc.want {
				t.Errorf("GetFetchTTL() = %v, want %v", got, tc.want)
			}
		})
	}
	var nilCfg *Config
	if got := nilCfg.GetFetchTTL(); got != DefaultFetchTTL*time.Second {
		t.Errorf("nil config: GetFetchTTL() = %v, want the default", got)
	}
}
