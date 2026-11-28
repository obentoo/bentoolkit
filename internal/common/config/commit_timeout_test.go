package config

import (
	"testing"
	"time"
)

// overlay.commit_timeout is read in seconds; unset, zero and negative all
// mean "the git runner's default", which GetCommitTimeout reports as zero.
func TestGetCommitTimeout(t *testing.T) {
	cases := []struct {
		name, body string
		want       time.Duration
	}{
		{"unset", minimalValidateConfigYAML, 0},
		{"seconds", minimalValidateConfigYAML + "  commit_timeout: 300\n", 5 * time.Minute},
		{"zero", minimalValidateConfigYAML + "  commit_timeout: 0\n", 0},
		{"negative", minimalValidateConfigYAML + "  commit_timeout: -5\n", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, _ := writeValidateConfig(t, tc.body)
			if got := cfg.GetCommitTimeout(); got != tc.want {
				t.Errorf("GetCommitTimeout() = %v, want %v", got, tc.want)
			}
		})
	}
}
