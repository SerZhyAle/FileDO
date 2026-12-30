//go:build windows

package main

import (
	"errors"
	"fmt"
	"math"
	"path/filepath"
	"slices"
	"strings"

	"golang.org/x/sys/windows/registry"

	"filedo/fsx"
	"filedo/sandbox"
)

// The sandbox of an approved script (FILEDO-1975): optional values of its entry, written by the owner only. A caller
// has no argument for it. A value that is there and cannot be read or used refuses the call - it is never ignored, so
// a run is never less protected than the owner wrote.

const mcpScriptSandboxPrefix = "Sandbox"

// mcpScriptSandboxValues are the value names taken; any other name with the prefix is a mistake that refuses.
var mcpScriptSandboxValues = []string{"SandboxTier", "SandboxReadOnly", "SandboxReadWrite", "SandboxNet",
	"SandboxMaxMemoryMB", "SandboxMaxProcesses", "SandboxCPUPercent"}

// mcpScriptSandbox reads the sandbox of an entry. A zero config and no error: the entry asks for none.
func mcpScriptSandbox(k registry.Key) (sandbox.Config, error) {
	var none, c sandbox.Config
	names, err := k.ReadValueNames(-1)
	if err != nil {
		return none, fmt.Errorf("the values cannot be listed: %w", err)
	}
	for _, name := range names {
		if len(name) >= len(mcpScriptSandboxPrefix) && strings.EqualFold(name[:len(mcpScriptSandboxPrefix)], mcpScriptSandboxPrefix) &&
			!slices.ContainsFunc(mcpScriptSandboxValues, func(known string) bool { return strings.EqualFold(known, name) }) {
			return none, fmt.Errorf("%s is not a sandbox value; the values are %s", name, strings.Join(mcpScriptSandboxValues, ", "))
		}
	}

	tier, _, err := k.GetStringValue("SandboxTier")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return none, fmt.Errorf("SandboxTier: %w", err)
	}
	c.Tier = sandbox.Tier(strings.ToLower(strings.TrimSpace(tier)))

	for _, list := range []struct {
		name string
		into *[]string
	}{{"SandboxReadOnly", &c.ReadOnlyPaths}, {"SandboxReadWrite", &c.ReadWritePaths}} {
		paths, _, err := k.GetStringsValue(list.name)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return none, fmt.Errorf("%s: %w", list.name, err)
		}
		for _, p := range paths {
			if !filepath.IsAbs(p) {
				return none, fmt.Errorf("%s: %q is not a full path", list.name, p)
			}
		}
		*list.into = paths
	}

	var netOn, memoryMB, processes, cpu uint64
	for _, number := range []struct {
		name string
		max  uint64
		into *uint64
	}{
		{"SandboxNet", 1, &netOn},
		{"SandboxMaxMemoryMB", math.MaxInt64 >> 20, &memoryMB},
		{"SandboxMaxProcesses", math.MaxUint32, &processes},
		{"SandboxCPUPercent", 100, &cpu},
	} {
		v, _, err := k.GetIntegerValue(number.name)
		if errors.Is(err, registry.ErrNotExist) {
			continue
		}
		if err != nil {
			return none, fmt.Errorf("%s: %w", number.name, err)
		}
		if v > number.max {
			return none, fmt.Errorf("%s: %d is over %d", number.name, v, number.max)
		}
		*number.into = v
	}
	c.AllowNetwork = netOn == 1
	c.MaxMemoryBytes = int64(memoryMB) << 20
	c.MaxProcesses = int(processes)
	c.CPURatePercent = int(cpu)

	// Normalize validates light, strict, and vm tiers fail-closed and refuses unknown words or settings without an active tier.
	norm, err := c.Normalize()
	if err != nil {
		return none, err
	}
	if !norm.Tier.Active() {
		return none, nil
	}
	return norm, nil
}

// mcpScriptSandboxFor is the sandbox of one start. The strict tier reads nothing by itself, so the approved script
// gets a read grant of its own when the owner's folders do not cover it; every other folder is the owner's grant.
func mcpScriptSandboxFor(c sandbox.Config, script string) sandbox.Config {
	if c.Tier != sandbox.TierStrict {
		return c
	}
	for _, dir := range slices.Concat(c.ReadOnlyPaths, c.ReadWritePaths) {
		if inside, err := fsx.Within(script, dir); err == nil && inside {
			return c
		}
	}
	c.ReadOnlyPaths = append(slices.Clone(c.ReadOnlyPaths), script)
	return c
}
