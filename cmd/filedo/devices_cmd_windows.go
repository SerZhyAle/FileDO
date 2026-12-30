//go:build windows

package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"
	"unicode/utf8"
)

// Device discovery, live connectivity, and durable lease CLI:
//
//	filedo devices [list] [--fresh] [--kind <windows|android>] [--name <name-or-serial>] [--timeout <dur>] [--json] [nohist]
//	filedo devices claim <target...> [--any] [--reason <text>] [--holder <label>] [--session <id>] [--project <name>] [--owner-pid <pid>] [--transcript <path>] [--json] [nohist]
//	filedo devices release [<target...>] [--all] [--holder <label>] [--session <id>] [--owner-session <id>] [--json] [nohist]
//	filedo devices renew [<target...>] [--all] [--holder <label>] [--session <id>] [--json] [nohist]
//	filedo devices sweep [--json] [nohist]
//
// Exit codes:
//   - 0: snapshot collected or lease operation answered (busy claim is a normal exit-0 answer)
//   - 10: usage error, invalid settings, not-configured lease store, or ownership refusal (conflict)
//   - 15: I/O or system failure reading settings or lease store (unreadable/timeout)
//   - 16: stopped by the caller

const (
	devicesUsage        = "filedo devices [list] [--fresh] [--kind <windows|android>] [--name <name-or-serial>] [--timeout <dur>] [--json] [nohist]"
	devicesClaimUsage   = "filedo devices claim <target...> [--any] [--reason <text>] [--holder <label>] [--session <id>] [--project <name>] [--owner-pid <pid>] [--transcript <path>] [--json] [nohist]"
	devicesReleaseUsage = "filedo devices release [<target...>] [--all] [--holder <label>] [--session <id>] [--owner-session <id>] [--json] [nohist]"
	devicesRenewUsage   = "filedo devices renew [<target...>] [--all] [--holder <label>] [--session <id>] [--json] [nohist]"
	devicesSweepUsage   = "filedo devices sweep [--json] [nohist]"

	minDevicesCLITimeout = time.Millisecond
	maxDevicesCLITimeout = 60 * time.Second

	devicesTableReasonMaxRunes = 48
)

var devicesLoadAgentsConfigFn = loadAgentsConfig

type devicesClaimCLIOptions struct {
	Targets    []string
	Any        bool
	Reason     string
	Holder     string
	Session    string
	Project    string
	OwnerPID   int
	Transcript string
}

type devicesReleaseCLIOptions struct {
	Targets      []string
	All          bool
	Holder       string
	Session      string
	OwnerSession string
}

type devicesRenewCLIOptions struct {
	Targets []string
	All     bool
	Holder  string
	Session string
}

func detectDevicesSubcommand(args []string) (string, []string) {
	for i, tok := range args {
		if tok == "--" {
			return "", args
		}
		if isNoHistToken(tok) {
			continue
		}
		if strings.HasPrefix(tok, "-") {
			return "", args
		}
		switch strings.ToLower(tok) {
		case "list", "claim", "release", "renew", "sweep":
			rest := make([]string, 0, len(args)-1)
			rest = append(rest, args[:i]...)
			rest = append(rest, args[i+1:]...)
			return strings.ToLower(tok), rest
		default:
			return "", args
		}
	}
	return "", args
}

func parseDevicesBoolValue(flagName, raw string) (bool, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes":
		return true, nil
	case "false", "0", "no":
		return false, nil
	default:
		return false, exitClassf(10, "%s takes true or false, got %q", flagName, raw)
	}
}

func parseDevicesNonEmptyFlag(args []string, i *int, key, inlineVal string, hasEq bool) (string, error) {
	v, err := consumeFlagValue(args, i, key, inlineVal, hasEq)
	if err != nil {
		return "", err
	}
	v = strings.TrimSpace(v)
	if v == "" || hasControlChar(v) {
		return "", exitClassf(10, "%s must be a non-empty value without control characters", key)
	}
	return v, nil
}

func parseDevicesHolderFlag(args []string, i *int, key, inlineVal string, hasEq bool) (string, error) {
	v, err := consumeFlagValue(args, i, key, inlineVal, hasEq)
	if err != nil {
		return "", err
	}
	v = strings.TrimSpace(v)
	if hasControlChar(v) || !isValidDeviceLeaseHolder(v) {
		return "", exitClassf(10, "%s must be empty or match ^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$", key)
	}
	return v, nil
}

func parseDevicesArgs(args []string) (DevicesSnapshotOptions, bool, error) {
	var opts DevicesSnapshotOptions
	var sawNoHist bool
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				sawNoHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--fresh", "-fresh":
				if !hasEq {
					opts.Fresh = true
					continue
				}
				switch strings.ToLower(strings.TrimSpace(inlineVal)) {
				case "true", "1", "yes":
					opts.Fresh = true
				case "false", "0", "no":
					opts.Fresh = false
				default:
					return opts, sawNoHist, exitClassf(10, "%s takes true or false, got %q", key, inlineVal)
				}
				continue
			case "--kind", "-kind":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				v = strings.TrimSpace(v)
				if v == "" {
					return opts, sawNoHist, exitClassf(10, "%s requires %q or %q", key, remoteHostKindWindows, remoteHostKindAndroid)
				}
				kind, kerr := normalizeDevicesKindFilter(v)
				if kerr != nil {
					return opts, sawNoHist, exitClassf(10, "%s: %v", key, kerr)
				}
				opts.Kind = kind
				continue
			case "--name", "-name":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				v = strings.TrimSpace(v)
				if v == "" || hasControlChar(v) {
					return opts, sawNoHist, exitClassf(10, "%s must be a non-empty device name or serial without control characters", key)
				}
				opts.Name = v
				continue
			case "--timeout", "-timeout":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				d, derr := parseWaitDuration(v)
				if derr != nil {
					return opts, sawNoHist, exitClassf(10, "%s: %v", key, derr)
				}
				if d < minDevicesCLITimeout || d > maxDevicesCLITimeout {
					return opts, sawNoHist, exitClassf(10, "%s must be between %s and %s, got %s", key, minDevicesCLITimeout, maxDevicesCLITimeout, d)
				}
				opts.Timeout = d
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return opts, sawNoHist, exitClassf(10, "unknown option %q for devices", tok)
			}
		}
		return opts, sawNoHist, exitClassf(10, "devices takes no positional arguments (got %q); use --name or --kind: %s", tok, devicesUsage)
	}
	return opts, sawNoHist, nil
}

func parseDevicesClaimArgs(args []string) (devicesClaimCLIOptions, bool, error) {
	var opts devicesClaimCLIOptions
	var sawNoHist bool
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				sawNoHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--any", "-any":
				if !hasEq {
					opts.Any = true
					continue
				}
				b, err := parseDevicesBoolValue(key, inlineVal)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Any = b
				continue
			case "--reason", "-reason":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				if hasControlChar(v) {
					return opts, sawNoHist, exitClassf(10, "%s must not contain control characters", key)
				}
				opts.Reason = v
				continue
			case "--holder", "-holder":
				v, err := parseDevicesHolderFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Holder = v
				continue
			case "--session", "-session":
				v, err := parseDevicesNonEmptyFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Session = v
				continue
			case "--project", "-project":
				v, err := parseDevicesNonEmptyFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Project = v
				continue
			case "--owner-pid", "-owner-pid":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				pid, perr := strconv.Atoi(strings.TrimSpace(v))
				if perr != nil || pid < -1 {
					return opts, sawNoHist, exitClassf(10, "%s must be an integer >= -1, got %q", key, v)
				}
				opts.OwnerPID = pid
				continue
			case "--transcript", "-transcript":
				v, err := parseDevicesNonEmptyFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Transcript = v
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return opts, sawNoHist, exitClassf(10, "unknown option %q for devices claim", tok)
			}
		}
		target := strings.TrimSpace(tok)
		if target == "" || hasControlChar(target) {
			return opts, sawNoHist, exitClassf(10, "devices claim target must be non-empty without control characters")
		}
		opts.Targets = append(opts.Targets, target)
	}
	if len(opts.Targets) == 0 {
		return opts, sawNoHist, exitClassf(10, "devices claim requires at least one target: %s", devicesClaimUsage)
	}
	return opts, sawNoHist, nil
}

func parseDevicesReleaseArgs(args []string) (devicesReleaseCLIOptions, bool, error) {
	var opts devicesReleaseCLIOptions
	var sawNoHist bool
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				sawNoHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--all", "-all":
				if !hasEq {
					opts.All = true
					continue
				}
				b, err := parseDevicesBoolValue(key, inlineVal)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.All = b
				continue
			case "--holder", "-holder":
				v, err := parseDevicesHolderFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Holder = v
				continue
			case "--session", "-session":
				v, err := parseDevicesNonEmptyFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Session = v
				continue
			case "--owner-session", "-owner-session":
				v, err := parseDevicesNonEmptyFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.OwnerSession = v
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return opts, sawNoHist, exitClassf(10, "unknown option %q for devices release", tok)
			}
		}
		target := strings.TrimSpace(tok)
		if target == "" || hasControlChar(target) {
			return opts, sawNoHist, exitClassf(10, "devices release target must be non-empty without control characters")
		}
		opts.Targets = append(opts.Targets, target)
	}
	if len(opts.Targets) == 0 && !opts.All && opts.OwnerSession == "" {
		return opts, sawNoHist, exitClassf(10, "devices release requires target(s), --all, or --owner-session: %s", devicesReleaseUsage)
	}
	if len(opts.Targets) > 0 && opts.All {
		return opts, sawNoHist, exitClassf(10, "devices release cannot combine target arguments with --all: %s", devicesReleaseUsage)
	}
	if len(opts.Targets) > 0 && opts.OwnerSession != "" {
		return opts, sawNoHist, exitClassf(10, "devices release cannot combine target arguments with --owner-session: %s", devicesReleaseUsage)
	}
	return opts, sawNoHist, nil
}

func parseDevicesRenewArgs(args []string) (devicesRenewCLIOptions, bool, error) {
	var opts devicesRenewCLIOptions
	var sawNoHist bool
	endOpts := false

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				sawNoHist = true
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--all", "-all":
				if !hasEq {
					opts.All = true
					continue
				}
				b, err := parseDevicesBoolValue(key, inlineVal)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.All = b
				continue
			case "--holder", "-holder":
				v, err := parseDevicesHolderFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Holder = v
				continue
			case "--session", "-session":
				v, err := parseDevicesNonEmptyFlag(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return opts, sawNoHist, err
				}
				opts.Session = v
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return opts, sawNoHist, exitClassf(10, "unknown option %q for devices renew", tok)
			}
		}
		target := strings.TrimSpace(tok)
		if target == "" || hasControlChar(target) {
			return opts, sawNoHist, exitClassf(10, "devices renew target must be non-empty without control characters")
		}
		opts.Targets = append(opts.Targets, target)
	}
	if len(opts.Targets) == 0 && !opts.All {
		return opts, sawNoHist, exitClassf(10, "devices renew requires target(s) or --all: %s", devicesRenewUsage)
	}
	if len(opts.Targets) > 0 && opts.All {
		return opts, sawNoHist, exitClassf(10, "devices renew cannot combine target arguments with --all: %s", devicesRenewUsage)
	}
	return opts, sawNoHist, nil
}

func parseDevicesSweepArgs(args []string) (bool, error) {
	var sawNoHist bool
	endOpts := false

	for _, tok := range args {
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts && isNoHistToken(tok) {
			sawNoHist = true
			continue
		}
		if !endOpts && strings.HasPrefix(tok, "-") {
			return sawNoHist, exitClassf(10, "unknown option %q for devices sweep", tok)
		}
		return sawNoHist, exitClassf(10, "devices sweep takes no positional arguments (got %q): %s", tok, devicesSweepUsage)
	}
	return sawNoHist, nil
}

func isDevicesConfigError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid") ||
		strings.Contains(msg, "must") ||
		strings.Contains(msg, "expected") ||
		strings.Contains(msg, "duplicate") ||
		strings.Contains(msg, "unsupported")
}

func isDevicesLeaseUsageError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "invalid device lease") ||
		strings.Contains(msg, "must not") ||
		strings.Contains(msg, "at least one") ||
		strings.Contains(msg, "may not claim") ||
		strings.Contains(msg, "specify target") ||
		strings.Contains(msg, "resolved device lease") ||
		strings.Contains(msg, "invalid android serial")
}

func mapDevicesLeaseError(command string, ctx context.Context, err error) error {
	if inspectStopped() || (ctx != nil && ctx.Err() != nil) || errors.Is(err, context.Canceled) {
		return context.Canceled
	}
	if errors.Is(err, ErrDeviceLeasesNotConfigured) {
		return &jsonRefusalError{
			code:   10,
			reason: reasonNotConfigured,
			err:    fmt.Errorf("%s: %v", command, err),
		}
	}
	if errors.Is(err, ErrDeviceLeasesUnreadable) {
		return &jsonRefusalError{
			code:   15,
			reason: reasonUnreadable,
			err:    fmt.Errorf("%s: %v", command, err),
		}
	}
	if errors.Is(err, ErrDeviceLeaseLockTimeout) {
		return &jsonRefusalError{
			code:   15,
			reason: reasonTimeout,
			err:    fmt.Errorf("%s: %v", command, err),
		}
	}
	if isDevicesLeaseUsageError(err) {
		return exitClassf(10, "%s: %v", command, err)
	}
	return &jsonRefusalError{
		code:   15,
		reason: reasonUnreadable,
		err:    fmt.Errorf("%s: %v", command, err),
	}
}

func loadDevicesLeaseConfigs(command string) (remoteHostsConfig, agentsConfig, error) {
	hostsCfg, cerr := devicesLoadConfigFn()
	if cerr != nil {
		if isDevicesConfigError(cerr) {
			return remoteHostsConfig{}, agentsConfig{}, exitClassf(10, "%s: %v", command, cerr)
		}
		return remoteHostsConfig{}, agentsConfig{}, &jsonRefusalError{
			code:   15,
			reason: reasonUnreadable,
			err:    fmt.Errorf("%s: %v", command, cerr),
		}
	}
	agentsCfg, aerr := devicesLoadAgentsConfigFn()
	if aerr != nil {
		agentsCfg = defaultAgentsConfig("")
	}
	return hostsCfg, agentsCfg, nil
}

func prepareDevicesMutationGuards(command string) (func(), error) {
	if aErr := refuseAtomicOnReadOnly(command, "device lease operations are not an atomic file transaction"); aErr != nil {
		return nil, aErr
	}
	if isDryRun() {
		return nil, refuseDryRunOnReadOnly(command, "device lease operations do not support --dry-run")
	}
	if perr := refusePlanOutUnsupported(command); perr != nil {
		return nil, perr
	}
	return applyPendingRunModes(command)
}

func formatDevicesRefusedMessage(refused []DeviceLeaseHolderSummary) string {
	if len(refused) == 0 {
		return "lease operation refused"
	}
	parts := make([]string, 0, len(refused))
	for _, r := range refused {
		if r.Message != "" {
			parts = append(parts, r.Message)
		} else if r.Key != "" {
			parts = append(parts, fmt.Sprintf("refused for %s", r.Key))
		} else {
			parts = append(parts, "refused")
		}
	}
	return strings.Join(parts, "; ")
}

func handleDevicesCommand(args []string, hl *HistoryLogger) error {
	sub, subArgs := detectDevicesSubcommand(args)
	switch sub {
	case "", "list":
		return handleDevicesListCommand(subArgs, args, hl)
	case "claim":
		return handleDevicesClaimCommand(subArgs, args, hl)
	case "release":
		return handleDevicesReleaseCommand(subArgs, args, hl)
	case "renew":
		return handleDevicesRenewCommand(subArgs, args, hl)
	case "sweep":
		return handleDevicesSweepCommand(subArgs, args, hl)
	default:
		return handleDevicesListCommand(args, args, hl)
	}
}

func handleDevicesListCommand(args, origArgs []string, hl *HistoryLogger) error {
	opts, sawNoHist, err := parseDevicesArgs(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		usageFailure("devices", append([]string{"devices"}, origArgs...), "%v", err)
		return err
	}

	hl.SetCommand("devices", opts.Name, "devices")
	beginRun(runActs, "devices", opts.Name, append([]string{"devices"}, origArgs...))
	if aErr := refuseAtomicOnReadOnly("devices", "listing device status is read-only"); aErr != nil {
		return aErr
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("devices", "listing device status is read-only")
	}
	if perr := refusePlanOutUnsupported("devices"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("devices")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	if ctx.Err() != nil {
		return nil
	}

	snap, cerr := CollectDevicesSnapshot(ctx, opts)
	if cerr != nil {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		if isDevicesConfigError(cerr) {
			return exitClassf(10, "devices: %v", cerr)
		}
		return exitClassf(15, "devices: %v", cerr)
	}
	if ctx.Err() != nil {
		return nil
	}

	connectedCount := 0
	inUseCount := 0
	for _, d := range snap.Devices {
		if d.Connected {
			connectedCount++
		}
		if d.Use == devicesUseInUse {
			inUseCount++
		}
	}

	runNumber("devices", len(snap.Devices))
	runNumber("connected", connectedCount)
	runNumber("inUse", inUseCount)
	runNumber("probeAgeMs", snap.ProbeAgeMs)

	data := map[string]any{
		"devices":      snap.Devices,
		"leasesStatus": snap.LeasesStatus,
		"adbStatus":    snap.ADBStatus,
		"probeCached":  snap.ProbeCached,
		"probeAgeMs":   snap.ProbeAgeMs,
	}
	if snap.CheckedAt != "" {
		data["checkedAt"] = snap.CheckedAt
	}
	runSetData(data)

	if !jsonOutputMode {
		fmt.Print(formatDevicesTable(snap))
	}
	return nil
}

func handleDevicesClaimCommand(args, origArgs []string, hl *HistoryLogger) error {
	opts, sawNoHist, err := parseDevicesClaimArgs(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		usageFailure("devices claim", append([]string{"devices"}, origArgs...), "%v", err)
		return err
	}

	targetLabel := strings.Join(opts.Targets, ",")
	hl.SetCommand("devices", targetLabel, "devices claim")
	beginRun(runActs, "devices claim", targetLabel, append([]string{"devices"}, origArgs...))
	restoreModes, rmErr := prepareDevicesMutationGuards("devices claim")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	if ctx.Err() != nil {
		return context.Canceled
	}

	hostsCfg, agentsCfg, cfgErr := loadDevicesLeaseConfigs("devices claim")
	if cfgErr != nil {
		return cfgErr
	}

	res, cerr := ClaimDeviceLeases(ctx, DeviceLeaseClaimOptions{
		Devices:     hostsCfg.Devices,
		HostsConfig: hostsCfg,
		Agents:      agentsCfg,
		Caller: DeviceLeaseCallerOptions{
			SessionID:      opts.Session,
			Holder:         opts.Holder,
			Project:        opts.Project,
			Reason:         opts.Reason,
			TranscriptPath: opts.Transcript,
			OwnerPID:       opts.OwnerPID,
		},
		Targets: opts.Targets,
		Any:     opts.Any,
	})
	if cerr != nil {
		return mapDevicesLeaseError("devices claim", ctx, cerr)
	}

	claimedBool := res.Outcome == deviceLeaseOutcomeClaimed || res.Outcome == deviceLeaseOutcomeAlreadyMine
	runNumber("claimed", len(res.Claimed))
	runNumber("created", len(res.Created))
	runNumber("alreadyMine", len(res.AlreadyMine))
	runNumber("busy", len(res.Busy))
	runNumber("swept", len(res.Swept))

	data := map[string]any{
		"outcome":  res.Outcome,
		"claimed":  claimedBool,
		"identity": res.Identity,
	}
	if len(res.Claimed) > 0 {
		data["keys"] = res.Claimed
	}
	if len(res.Created) > 0 {
		data["created"] = res.Created
	}
	if len(res.AlreadyMine) > 0 {
		data["alreadyMine"] = res.AlreadyMine
	}
	if len(res.Busy) > 0 {
		data["busy"] = res.Busy
	}
	if len(res.Swept) > 0 {
		data["swept"] = res.Swept
	}
	runSetData(data)

	if !jsonOutputMode {
		switch res.Outcome {
		case deviceLeaseOutcomeClaimed, deviceLeaseOutcomeAlreadyMine:
			fmt.Printf("%s: %s\n", res.Outcome, strings.Join(res.Claimed, ", "))
		case deviceLeaseOutcomeBusy:
			fmt.Printf("busy: %s\n", formatDevicesRefusedMessage(res.Busy))
		default:
			fmt.Printf("%s\n", res.Outcome)
		}
	}
	return nil
}

func handleDevicesReleaseCommand(args, origArgs []string, hl *HistoryLogger) error {
	opts, sawNoHist, err := parseDevicesReleaseArgs(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		usageFailure("devices release", append([]string{"devices"}, origArgs...), "%v", err)
		return err
	}

	targetLabel := strings.Join(opts.Targets, ",")
	if targetLabel == "" && opts.OwnerSession != "" {
		targetLabel = opts.OwnerSession
	} else if targetLabel == "" && opts.All {
		targetLabel = "all"
	}
	hl.SetCommand("devices", targetLabel, "devices release")
	beginRun(runActs, "devices release", targetLabel, append([]string{"devices"}, origArgs...))
	restoreModes, rmErr := prepareDevicesMutationGuards("devices release")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	if ctx.Err() != nil {
		return context.Canceled
	}

	hostsCfg, agentsCfg, cfgErr := loadDevicesLeaseConfigs("devices release")
	if cfgErr != nil {
		return cfgErr
	}

	res, rerr := ReleaseDeviceLeases(ctx, DeviceLeaseReleaseOptions{
		Devices:     hostsCfg.Devices,
		HostsConfig: hostsCfg,
		Agents:      agentsCfg,
		Caller: DeviceLeaseCallerOptions{
			SessionID: opts.Session,
			Holder:    opts.Holder,
		},
		Targets:             opts.Targets,
		All:                 opts.All,
		ForceOwnerSessionID: opts.OwnerSession,
	})
	if rerr != nil {
		return mapDevicesLeaseError("devices release", ctx, rerr)
	}

	runNumber("released", len(res.Released))
	runNumber("absent", len(res.Absent))
	runNumber("refused", len(res.Refused))

	data := map[string]any{
		"outcome": res.Outcome,
	}
	if len(res.Released) > 0 {
		data["released"] = res.Released
	}
	if len(res.Absent) > 0 {
		data["absent"] = res.Absent
	}
	if len(res.Refused) > 0 {
		data["refused"] = res.Refused
	}
	runSetData(data)

	if res.Outcome == deviceLeaseOutcomeRefused {
		return &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("devices release: %s", formatDevicesRefusedMessage(res.Refused)),
		}
	}
	if !jsonOutputMode {
		switch res.Outcome {
		case deviceLeaseOutcomeReleased:
			fmt.Printf("released: %s\n", strings.Join(res.Released, ", "))
		case deviceLeaseOutcomeAbsent:
			if len(res.Absent) > 0 {
				fmt.Printf("absent: %s\n", strings.Join(res.Absent, ", "))
			} else {
				fmt.Println("absent")
			}
		default:
			fmt.Printf("%s\n", res.Outcome)
		}
	}
	return nil
}

func handleDevicesRenewCommand(args, origArgs []string, hl *HistoryLogger) error {
	opts, sawNoHist, err := parseDevicesRenewArgs(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		usageFailure("devices renew", append([]string{"devices"}, origArgs...), "%v", err)
		return err
	}

	targetLabel := strings.Join(opts.Targets, ",")
	if targetLabel == "" && opts.All {
		targetLabel = "all"
	}
	hl.SetCommand("devices", targetLabel, "devices renew")
	beginRun(runActs, "devices renew", targetLabel, append([]string{"devices"}, origArgs...))
	restoreModes, rmErr := prepareDevicesMutationGuards("devices renew")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	if ctx.Err() != nil {
		return context.Canceled
	}

	hostsCfg, agentsCfg, cfgErr := loadDevicesLeaseConfigs("devices renew")
	if cfgErr != nil {
		return cfgErr
	}

	res, rerr := RenewDeviceLeases(ctx, DeviceLeaseRenewOptions{
		Devices:     hostsCfg.Devices,
		HostsConfig: hostsCfg,
		Agents:      agentsCfg,
		Caller: DeviceLeaseCallerOptions{
			SessionID: opts.Session,
			Holder:    opts.Holder,
		},
		Targets: opts.Targets,
		All:     opts.All,
	})
	if rerr != nil {
		return mapDevicesLeaseError("devices renew", ctx, rerr)
	}

	runNumber("renewed", len(res.Renewed))
	runNumber("absent", len(res.Absent))
	runNumber("refused", len(res.Refused))

	data := map[string]any{
		"outcome": res.Outcome,
	}
	if len(res.Renewed) > 0 {
		data["renewed"] = res.Renewed
	}
	if len(res.Absent) > 0 {
		data["absent"] = res.Absent
	}
	if len(res.Refused) > 0 {
		data["refused"] = res.Refused
	}
	runSetData(data)

	if res.Outcome == deviceLeaseOutcomeRefused {
		return &jsonRefusalError{
			code:   10,
			reason: reasonConflict,
			err:    fmt.Errorf("devices renew: %s", formatDevicesRefusedMessage(res.Refused)),
		}
	}
	if !jsonOutputMode {
		switch res.Outcome {
		case deviceLeaseOutcomeRenewed:
			fmt.Printf("renewed: %s\n", strings.Join(res.Renewed, ", "))
		case deviceLeaseOutcomeAbsent:
			if len(res.Absent) > 0 {
				fmt.Printf("absent: %s\n", strings.Join(res.Absent, ", "))
			} else {
				fmt.Println("absent")
			}
		default:
			fmt.Printf("%s\n", res.Outcome)
		}
	}
	return nil
}

func handleDevicesSweepCommand(args, origArgs []string, hl *HistoryLogger) error {
	sawNoHist, err := parseDevicesSweepArgs(args)
	if sawNoHist && hl != nil {
		hl.enabled = false
	}
	if err != nil {
		usageFailure("devices sweep", append([]string{"devices"}, origArgs...), "%v", err)
		return err
	}

	hl.SetCommand("devices", "", "devices sweep")
	beginRun(runActs, "devices sweep", "", append([]string{"devices"}, origArgs...))
	restoreModes, rmErr := prepareDevicesMutationGuards("devices sweep")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	if ctx.Err() != nil {
		return context.Canceled
	}

	hostsCfg, _, cfgErr := loadDevicesLeaseConfigs("devices sweep")
	if cfgErr != nil {
		return cfgErr
	}

	res, serr := SweepDeviceLeases(ctx, DeviceLeaseSweepOptions{
		Devices: hostsCfg.Devices,
	})
	if serr != nil {
		return mapDevicesLeaseError("devices sweep", ctx, serr)
	}

	removed := res.Removed
	if removed == nil {
		removed = []DeviceLeaseSweepEntry{}
	}
	runNumber("removed", len(removed))
	runNumber("kept", res.Kept)
	runNumber("skippedUnknown", res.SkippedUnknown)

	data := map[string]any{
		"outcome":        "swept",
		"removed":        removed,
		"kept":           res.Kept,
		"skippedUnknown": res.SkippedUnknown,
	}
	runSetData(data)

	if !jsonOutputMode {
		fmt.Printf("swept: removed=%d kept=%d skippedUnknown=%d\n", len(removed), res.Kept, res.SkippedUnknown)
	}
	return nil
}

func formatDevicesTable(snap DevicesSnapshot) string {
	var buf bytes.Buffer
	connectedCount := 0
	inUseCount := 0
	for _, d := range snap.Devices {
		if d.Connected {
			connectedCount++
		}
		if d.Use == devicesUseInUse {
			inUseCount++
		}
	}

	if len(snap.Devices) == 0 {
		buf.WriteString("No devices found.\n")
	} else {
		tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tKIND\tCONFIG\tCONN\tUSE\tHOLDER\tREASON\tACTIVITY")
		for _, d := range snap.Devices {
			cfgLabel := "no"
			if d.Configured {
				cfgLabel = "yes"
			}
			connLabel := d.ConnectionState
			if connLabel == "" {
				connLabel = devicesConnUnknown
			}
			useLabel := d.Use
			if useLabel == "" {
				useLabel = devicesUseUnknown
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				sanitizeDevicesTableCell(d.Name, 0),
				d.Kind,
				cfgLabel,
				connLabel,
				useLabel,
				formatDeviceHolderCell(d.Lease),
				formatDeviceReasonCell(d.Lease),
				formatDeviceActivityCell(d.Lease),
			)
		}
		_ = tw.Flush()
	}

	probeLabel := "fresh"
	if snap.ProbeCached {
		probeLabel = fmt.Sprintf("cached (%dms)", snap.ProbeAgeMs)
	}
	fmt.Fprintf(&buf, "Total: %d device(s) (%d connected, %d in-use) | leases: %s | adb: %s | probe: %s\n",
		len(snap.Devices), connectedCount, inUseCount, snap.LeasesStatus, snap.ADBStatus, probeLabel)
	return buf.String()
}

func sanitizeDevicesTableCell(raw string, maxRunes int) string {
	cleaned := strings.ReplaceAll(raw, "\r", " ")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	cleaned = strings.ReplaceAll(cleaned, "\t", " ")
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "-"
	}
	if maxRunes > 2 && utf8.RuneCountInString(cleaned) > maxRunes {
		runes := []rune(cleaned)
		return strings.TrimSpace(string(runes[:maxRunes-2])) + ".."
	}
	return cleaned
}

func formatDeviceHolderCell(lease *deviceLease) string {
	if lease == nil {
		return "-"
	}
	holder := sanitizeDevicesTableCell(lease.Holder, 0)
	session := sanitizeDevicesTableCell(lease.SessionID, 0)
	var base string
	switch {
	case holder != "-" && session != "-" && !strings.EqualFold(holder, session):
		base = holder + "/" + session
	case holder != "-":
		base = holder
	case session != "-":
		base = session
	default:
		base = "-"
	}
	if project := sanitizeDevicesTableCell(lease.Project, 0); project != "-" {
		if base == "-" {
			base = "(" + project + ")"
		} else {
			base += " (" + project + ")"
		}
	}
	return base
}

func formatDeviceReasonCell(lease *deviceLease) string {
	if lease == nil {
		return "-"
	}
	return sanitizeDevicesTableCell(lease.Reason, devicesTableReasonMaxRunes)
}

func formatDeviceActivityCell(lease *deviceLease) string {
	if lease == nil {
		return "-"
	}
	var base string
	if lease.LastActivityAgeSeconds != nil {
		base = formatDevicesConciseAge(*lease.LastActivityAgeSeconds)
	} else if lease.LastActivityAt != "" {
		base = lease.LastActivityAt
	} else {
		base = "-"
	}
	switch lease.OwnerProcessAlive {
	case devicesOwnerAliveNo:
		return base + " (dead)"
	case devicesOwnerAliveUnknown:
		return base + " (alive?)"
	default:
		return base
	}
}

func formatDevicesConciseAge(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	switch {
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm", seconds/60)
	case seconds < 86400:
		return fmt.Sprintf("%dh", seconds/3600)
	default:
		return fmt.Sprintf("%dd", seconds/86400)
	}
}
