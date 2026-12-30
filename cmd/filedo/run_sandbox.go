//go:build windows

package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"filedo/sandbox"
	"filedo/supervise"
)

// The sandbox options of `filedo run` (FILEDO-1975). The isolation itself is the sandbox package and the engine of
// supervise; this file is the words, the refusals and the answer. A tier that cannot be used is refused (exit 12)
// before anything exists, and no path leads to an unprotected run.

const reasonSandboxUnavailable = "sandbox-unavailable"

// runSandboxDetailFlags are the options that only say something about an active tier.
var runSandboxDetailFlags = []string{"--sandbox-ro", "--sandbox-rw", "--sandbox-net", "--sandbox-max-memory",
	"--sandbox-max-processes", "--sandbox-cpu"}

// setRunSandboxFlag takes one valued sandbox option. The word of --sandbox is kept as given and judged later, so an
// unknown one is refused as a sandbox that cannot be used and not as a mistyped option.
func setRunSandboxFlag(c *sandbox.Config, key, val string) error {
	switch key {
	case "--sandbox":
		c.Tier = sandbox.Tier(strings.ToLower(strings.TrimSpace(val)))
	case "--sandbox-ro":
		c.ReadOnlyPaths = append(c.ReadOnlyPaths, val)
	case "--sandbox-rw":
		c.ReadWritePaths = append(c.ReadWritePaths, val)
	case "--sandbox-max-memory":
		n, err := parseGuardBytes(val)
		if err != nil {
			return exitClassf(10, "invalid %s value: %v", key, err)
		}
		c.MaxMemoryBytes = n
	case "--sandbox-max-processes", "--sandbox-cpu":
		n, err := strconv.Atoi(val)
		if err != nil || n <= 0 || (key == "--sandbox-cpu" && n > 100) {
			if key == "--sandbox-cpu" {
				return exitClassf(10, "%s expects a whole number from 1 to 100, not %q", key, val)
			}
			return exitClassf(10, "%s expects a positive whole number, not %q", key, val)
		}
		if key == "--sandbox-cpu" {
			c.CPURatePercent = n
		} else {
			c.MaxProcesses = n
		}
	}
	return nil
}

// checkRunSandbox applies the rules between the options of a start and leaves the normalized settings in o. An
// unknown tier passes here: runSandboxRefusal answers it with its own exit class.
func checkRunSandbox(o *runVerbOptions, given map[string]bool) error {
	tier, err := sandbox.ParseTier(string(o.cfg.Sandbox.Tier))
	if err != nil {
		return nil
	}
	if !tier.Active() {
		for _, flag := range runSandboxDetailFlags {
			if given[flag] {
				return exitClassf(10, "%s goes with --sandbox light, strict or vm", flag)
			}
		}
		o.cfg.Sandbox = sandbox.Config{} // no sandbox is the run of before, to the last field
		return nil
	}
	if o.cfg.KeepDescendants {
		return exitClassf(10, "--keep-descendants does not go with --sandbox %s: the sandbox ends everything it started", tier)
	}
	if o.cfg.Sandbox.AllowNetwork && tier != sandbox.TierStrict && tier != sandbox.TierVM {
		return exitClassf(10, "--sandbox-net goes with --sandbox strict or vm: the light tier does not restrict the network")
	}
	if tier == sandbox.TierVM {
		if given["--sandbox-max-processes"] {
			return exitClassf(10, "--sandbox-max-processes is not supported with --sandbox vm")
		}
		if given["--sandbox-cpu"] {
			return exitClassf(10, "--sandbox-cpu is not supported with --sandbox vm")
		}
	}
	norm, err := o.cfg.Sandbox.Normalize()
	if err != nil {
		return exitClassf(10, "%v", err)
	}
	o.cfg.Sandbox = norm
	o.cfg.SandboxHint = supervise.SandboxHintCLI
	return nil
}

func sandboxUnavailableError(err error) error {
	return &jsonRefusalError{code: 12, reason: reasonSandboxUnavailable,
		err: fmt.Errorf("could not run in this sandbox: %w", err)}
}

func recordSandboxRefusal(tier sandbox.Tier, err error) error {
	refusal := sandboxUnavailableError(err)
	runSetData(runResultData(supervise.Result{Status: supervise.StatusDidNotStart, ExitCode: -1, Tail: []string{},
		Errors: []supervise.ErrorLine{}, SandboxTier: string(tier), SandboxDenied: true, SandboxNote: refusal.Error()}))
	return refusal
}

// runSandboxRefusal refuses a tier that cannot be used, before a lock, a log or a run record exists.
func runSandboxRefusal(c sandbox.Config) error {
	if c.Tier == "" {
		return nil
	}
	tier, err := sandbox.ParseTier(string(c.Tier))
	switch {
	case err != nil:
		err = fmt.Errorf("unknown sandbox tier %q; the tiers are none, light, strict and vm", c.Tier)
	case tier == sandbox.TierVM:
		err = sandbox.CheckVMAvailable()
	}
	if err == nil {
		return nil
	}
	return recordSandboxRefusal(c.Tier, err)
}

// sandboxTierUnavailable reports a launch that was refused because this computer cannot make the tier. A detached
// run keeps only the text of the error, so the text counts too.
func sandboxTierUnavailable(status supervise.Status, err error) bool {
	return status == supervise.StatusDidNotStart && err != nil &&
		(errors.Is(err, sandbox.ErrTierUnavailable) || strings.Contains(err.Error(), sandbox.ErrTierUnavailable.Error()))
}

// addSandboxData puts the sandbox fields of a result into an answer; a run without a sandbox gets none.
func addSandboxData(data map[string]interface{}, res supervise.Result) {
	if res.SandboxTier == "" && !res.SandboxDenied {
		return
	}
	data["sandboxTier"] = res.SandboxTier
	data["sandboxDenied"] = res.SandboxDenied
	if res.SandboxNote != "" {
		data["sandboxNote"] = res.SandboxNote
	}
}
