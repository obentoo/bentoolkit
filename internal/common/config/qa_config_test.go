package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeQAConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// autoupdate.qa.concurrency: unset keeps the caller's default (0 here), a
// value of at least 1 is read as is.
func TestQAConcurrencyLoads(t *testing.T) {
	cases := []struct {
		name, body string
		want       int
	}{
		{"unset", "overlay:\n  path: /tmp/o\n", 0},
		{"block without the key", "autoupdate:\n  qa: {}\n", 0},
		{"one", "autoupdate:\n  qa:\n    concurrency: 1\n", 1},
		{"four", "autoupdate:\n  qa:\n    concurrency: 4\n", 4},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadFrom(writeQAConfig(t, tc.body))
			if err != nil {
				t.Fatalf("LoadFrom: %v", err)
			}
			if got := cfg.Autoupdate.QA.GetConcurrency(); got != tc.want {
				t.Errorf("GetConcurrency() = %d, want %d", got, tc.want)
			}
		})
	}
}

// A value below 1 would leave every QA gate waiting for a slot that never
// frees, so the load stops and names the key, the path and the value.
func TestQAConcurrencyBelowOneIsRefusedAtLoad(t *testing.T) {
	for _, n := range []string{"0", "-1"} {
		t.Run(n, func(t *testing.T) {
			path := writeQAConfig(t, "autoupdate:\n  qa:\n    concurrency: "+n+"\n")
			cfg, err := LoadFrom(path)
			if err == nil {
				t.Fatalf("LoadFrom accepted autoupdate.qa.concurrency: %s; got %+v", n, cfg.Autoupdate.QA)
			}
			if !errors.Is(err, errBadQAConcurrency) {
				t.Errorf("error %v does not wrap errBadQAConcurrency", err)
			}
			for _, want := range []string{path, "autoupdate.qa.concurrency", "at least 1", "got " + n, "default of 2"} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("error %q does not say %q", err, want)
				}
			}
		})
	}
}

// A value that is not an integer is refused too: the YAML decoder alone would
// read 1.5 as 1.
func TestQAConcurrencyNotAnIntegerIsRefusedAtLoad(t *testing.T) {
	for _, v := range []string{"two", "1.5", `"3"`, "[2]"} {
		_, err := LoadFrom(writeQAConfig(t, "autoupdate:\n  qa:\n    concurrency: "+v+"\n"))
		if err == nil {
			t.Errorf("LoadFrom accepted autoupdate.qa.concurrency: %s", v)
			continue
		}
		if !errors.Is(err, errBadQAConcurrency) || !strings.Contains(err.Error(), "line 3") {
			t.Errorf("autoupdate.qa.concurrency: %s: error %q does not name the key and the line", v, err)
		}
	}
}

// A config that sets the key keeps it through a save, and an unset key is not
// written.
func TestQAConcurrencyRoundTrips(t *testing.T) {
	n := strictInt(3)
	cfg := &Config{Autoupdate: AutoupdateConfig{QA: QAConfig{Concurrency: &n}}}
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := cfg.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	back, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := back.Autoupdate.QA.GetConcurrency(); got != 3 {
		t.Errorf("after a save, GetConcurrency() = %d, want 3", got)
	}

	if err := (&Config{}).SaveTo(path); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "qa:") {
		t.Errorf("a config without the key was saved with a qa block:\n%s", data)
	}
}
