package buildenv

import (
	"slices"
	"strings"
	"testing"
)

func TestContainer_LimitsReachTheRunCommand(t *testing.T) {
	rec := &recordedCommands{}
	c, err := NewContainer(t.Context(), "podman", "bentoo/stage3:latest", rec.seams([]string{"podman"}, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.WithLimits(" 8 ", "16g"); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	run := rec.argv[len(rec.argv)-1]
	joined := strings.Join(run, " ")
	for _, want := range []string{"--cpus 8", "--memory 16g"} {
		if !strings.Contains(joined, want) {
			t.Errorf("run %q lacks %q", joined, want)
		}
	}
	// The caps are options of `run`, so they must come before the image: after
	// it they would be the command's arguments, and the container uncapped.
	if slices.Index(run, "--cpus") > slices.Index(run, "bentoo/stage3:latest") {
		t.Errorf("run %q puts --cpus after the image", joined)
	}
}

func TestContainer_NoLimitsLeavesRunUncapped(t *testing.T) {
	rec := &recordedCommands{}
	c, err := NewContainer(t.Context(), "podman", "img", rec.seams([]string{"podman"}, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.WithLimits("", ""); err != nil {
		t.Fatal(err)
	}
	if err := c.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	run := rec.argv[len(rec.argv)-1]
	if slices.Contains(run, "--cpus") || slices.Contains(run, "--memory") {
		t.Errorf("run %v is capped with no limits set", run)
	}
}

func TestContainer_InvalidLimitsAreRefusedByName(t *testing.T) {
	tests := []struct {
		name, cpus, memory, wantKey string
	}{
		{"zero cpus", "0", "", "container.cpus"},
		{"negative cpus", "-2", "", "container.cpus"},
		{"word cpus", "all", "", "container.cpus"},
		{"memory without number", "", "g", "container.memory"},
		{"memory with an option smuggled in", "", "16g --privileged", "container.memory"},
		{"memory with a foreign unit", "", "16GiB", "container.memory"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Container{}
			err := c.WithLimits(tt.cpus, tt.memory)
			if err == nil || !strings.Contains(err.Error(), tt.wantKey) {
				t.Fatalf("WithLimits(%q, %q) = %v, want an error naming %s", tt.cpus, tt.memory, err, tt.wantKey)
			}
			if c.cpus != "" || c.memory != "" {
				t.Errorf("a refused limit was kept: cpus=%q memory=%q", c.cpus, c.memory)
			}
		})
	}
}

func TestContainer_FractionalCPUsAreAccepted(t *testing.T) {
	c := &Container{}
	if err := c.WithLimits("2.5", "8192m"); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.limitArgs(), " "); got != "--cpus 2.5 --memory 8192m" {
		t.Errorf("limitArgs = %q", got)
	}
}
