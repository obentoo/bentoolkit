package buildenv

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// containerMemory is the size syntax Podman and Docker both accept for
// --memory: a whole number with an optional b, k, m or g unit. Anything else
// is refused here, by name, instead of failing later as an opaque `run` error.
var containerMemory = regexp.MustCompile(`^[0-9]+[bkmgBKMG]?$`)

// WithLimits caps every container this transport starts: cpus becomes
// --cpus and memory --memory on `run`. Empty leaves that resource uncapped,
// which is what the runtime does by default.
//
// The cap is a runtime one because the build does not honour the host's own
// limits: the container gets none of this host's environment (MAKEOPTS,
// GOMAXPROCS), and a build image's make.conf is sized for the machine the
// image was made on. Measured 2026-12-04: localhost/bentoo-build:2026.11.12
// carries MAKEOPTS="-j32 -l32" and sees all 32 threads of a host whose
// builds are meant to use 8.
func (c *Container) WithLimits(cpus, memory string) error {
	cpus, memory = strings.TrimSpace(cpus), strings.TrimSpace(memory)
	if cpus != "" {
		n, err := strconv.ParseFloat(cpus, 64)
		if err != nil || n <= 0 {
			return fmt.Errorf("autoupdate.build.container.cpus %q: expected a positive number of CPUs, such as 8 or 2.5", cpus)
		}
	}
	if memory != "" && !containerMemory.MatchString(memory) {
		return fmt.Errorf("autoupdate.build.container.memory %q: expected a size such as 16g or 8192m", memory)
	}
	c.cpus, c.memory = cpus, memory
	return nil
}

// limitArgs is the part of `run` that carries the caps WithLimits set.
func (c *Container) limitArgs() []string {
	var args []string
	if c.cpus != "" {
		args = append(args, "--cpus", c.cpus)
	}
	if c.memory != "" {
		args = append(args, "--memory", c.memory)
	}
	return args
}
