//go:build windows

package main

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"filedo/netdiag"
)

// Read-only parallel TCP reachability probe (FILEDO-1242):
//
//	filedo probe <host:port>.. [--timeout <dur>] [--concurrency <N>] [--json] [nohist]
//
// Exit codes:
//   - 0: all targets open
//   - 1: one or more targets refused, timed out, or failed DNS/connect (defect)
//   - 10: usage error, invalid target, or more than netdiag.MaxTargets (64) targets
//   - 16: stopped by the caller

type probeOpts struct {
	targets     []netdiag.Target
	timeout     time.Duration
	concurrency int
}

func parseProbeArgs(args []string) (*probeOpts, error) {
	o := &probeOpts{
		timeout:     netdiag.DefaultProbeTimeout,
		concurrency: netdiag.DefaultProbeConcurrency,
	}
	var positionals []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			if isNoHistToken(tok) {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--timeout", "-timeout", "-t":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, err := parseWaitDuration(v)
				if err != nil {
					return nil, exitClassf(10, "%s: %v", key, err)
				}
				o.timeout = d
				continue
			case "--concurrency", "-concurrency", "-c":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 || n > netdiag.MaxProbeConcurrency {
					return nil, exitClassf(10, "%s must be an integer between 1 and %d, got %q", key, netdiag.MaxProbeConcurrency, v)
				}
				o.concurrency = n
				continue
			case "--port", "-port":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				v = strings.TrimSpace(v)
				if !isAllASCIIDigits(v) {
					return nil, exitClassf(10, "%s must be a port number in 1..65535, got %q", key, v)
				}
				positionals = append(positionals, v)
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for probe", tok)
			}
		}
		positionals = append(positionals, tok)
	}
	if len(positionals) == 0 {
		return nil, exitClassf(10, "probe requires at least one target: filedo probe <host:port>.. [--timeout <dur>] [--concurrency <N>] [--json] [nohist]")
	}
	if len(positionals) > netdiag.MaxTargets {
		return nil, exitClassf(10, "probe accepts at most %d targets per call (got %d)", netdiag.MaxTargets, len(positionals))
	}
	o.targets = make([]netdiag.Target, 0, len(positionals))
	for _, raw := range positionals {
		t, err := netdiag.ParseHostPort(raw)
		if err != nil {
			return nil, exitClassf(10, "%v", err)
		}
		o.targets = append(o.targets, t)
	}
	return o, nil
}

func probeTargetLabel(targets []netdiag.Target) string {
	if len(targets) == 0 {
		return ""
	}
	if len(targets) == 1 {
		return targets[0].Raw
	}
	return fmt.Sprintf("%s (+%d)", targets[0].Raw, len(targets)-1)
}

func handleProbeCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseProbeArgs(args)
	if err != nil {
		usageFailure("probe", append([]string{"probe"}, args...), "%v", err)
		return err
	}
	target := probeTargetLabel(opts.targets)
	hl.SetCommand("probe", target, "probe")
	beginRun(runJudges, "probe", target, append([]string{"probe"}, args...))
	if aErr := refuseAtomicOnReadOnly("probe", "probing TCP ports is read-only"); aErr != nil {
		return aErr
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("probe", "probing TCP ports is read-only")
	}
	if perr := refusePlanOutUnsupported("probe"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("probe")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	runStep("probe", fmt.Sprintf("Probing %d target(s) (timeout %s, concurrency %d)", len(opts.targets), opts.timeout, opts.concurrency))
	start := time.Now()
	results, perr := netdiag.ProbePorts(ctx, opts.targets, netdiag.ProbeOptions{
		Timeout:     opts.timeout,
		Concurrency: opts.concurrency,
	})
	elapsed := time.Since(start)
	if perr != nil {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		return exitClassf(10, "probe: %v", perr)
	}

	openCount := 0
	var bad []string
	for _, r := range results {
		if r.Verdict == "open" {
			openCount++
		} else {
			bad = append(bad, fmt.Sprintf("%s (%s)", r.Target, r.Verdict))
		}
	}
	closedCount := len(results) - openCount
	concurrency := opts.concurrency
	if concurrency > len(results) {
		concurrency = len(results)
	}

	runNumber("targets", len(results))
	runNumber("open", openCount)
	runNumber("failed", closedCount)
	runNumber("elapsedMs", elapsed.Milliseconds())
	runSetData(map[string]any{
		"targets":     results,
		"targetCount": len(results),
		"openCount":   openCount,
		"failedCount": closedCount,
		"timeoutMs":   opts.timeout.Milliseconds(),
		"concurrency": concurrency,
		"elapsedMs":   elapsed.Milliseconds(),
		"allOpen":     closedCount == 0,
	})

	if !jsonOutputMode {
		for _, r := range results {
			if r.Error != "" && r.Verdict != "open" {
				fmt.Printf("%-24s  %-9s  %d ms  %s\n", r.Target, r.Verdict, r.ElapsedMs, r.Error)
			} else {
				fmt.Printf("%-24s  %-9s  %d ms\n", r.Target, r.Verdict, r.ElapsedMs)
			}
		}
		fmt.Printf("Probed %d target(s): %d open, %d not open (%d ms)\n", len(results), openCount, closedCount, elapsed.Milliseconds())
	}

	if closedCount > 0 {
		return defectf("%d of %d target(s) not open: %s", closedCount, len(results), strings.Join(bad, ", "))
	}
	return nil
}
