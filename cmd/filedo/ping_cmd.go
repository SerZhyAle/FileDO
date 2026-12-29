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

// Read-only ICMP echo reachability check (FILEDO-1790):
//
//	filedo ping <host> [--count <N>] [--timeout <dur>] [--json] [nohist]
//
// Exit codes:
//   - 0: host answered at least one ICMP echo reply (reachable)
//   - 1: host did not answer (timeout, unreachable, ttl-expired, dns-error, or ICMP error)
//   - 10: usage error, invalid host, or out-of-range --count / --timeout
//   - 15: OS ICMP subsystem failure
//   - 16: stopped by the caller

type pingOpts struct {
	host    string
	count   int
	timeout time.Duration
}

func parsePingArgs(args []string) (*pingOpts, error) {
	o := &pingOpts{
		count:   netdiag.DefaultPingCount,
		timeout: netdiag.DefaultPingTimeout,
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
			case "--count", "-count", "-c":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.Atoi(strings.TrimSpace(v))
				if err != nil || n < 1 || n > netdiag.MaxPingCount {
					return nil, exitClassf(10, "%s must be an integer between 1 and %d, got %q", key, netdiag.MaxPingCount, v)
				}
				o.count = n
				continue
			case "--timeout", "-timeout", "-t":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, err := parseWaitDuration(v)
				if err != nil {
					return nil, exitClassf(10, "%s: %v", key, err)
				}
				if d < netdiag.MinPingTimeout || d > netdiag.MaxPingTimeout {
					return nil, exitClassf(10, "%s must be between %s and %s, got %s", key, netdiag.MinPingTimeout, netdiag.MaxPingTimeout, d)
				}
				o.timeout = d
				continue
			}
			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for ping", tok)
			}
		}
		positionals = append(positionals, tok)
	}
	if len(positionals) == 0 {
		return nil, exitClassf(10, "ping requires a host: filedo ping <host> [--count <N>] [--timeout <dur>] [--json] [nohist]")
	}
	if len(positionals) > 1 {
		return nil, exitClassf(10, "ping accepts exactly one host per call (got %d)", len(positionals))
	}
	host, err := netdiag.ValidatePingHost(positionals[0])
	if err != nil {
		return nil, exitClassf(10, "%v", err)
	}
	o.host = host
	return o, nil
}

func handlePingCommand(args []string, hl *HistoryLogger) error {
	opts, err := parsePingArgs(args)
	if err != nil {
		usageFailure("ping", append([]string{"ping"}, args...), "%v", err)
		return err
	}
	hl.SetCommand("ping", opts.host, "ping")
	beginRun(runJudges, "ping", opts.host, append([]string{"ping"}, args...))
	if aErr := refuseAtomicOnReadOnly("ping", "pinging a host is read-only"); aErr != nil {
		return aErr
	}
	if isDryRun() {
		return refuseDryRunOnReadOnly("ping", "pinging a host is read-only")
	}
	if perr := refusePlanOutUnsupported("ping"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("ping")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()

	ctx := inspectContext()
	runStep("ping", fmt.Sprintf("Pinging %s (count %d, timeout %s)", opts.host, opts.count, opts.timeout))
	res, perr := netdiag.PingHost(ctx, opts.host, netdiag.PingOptions{
		Count:   opts.count,
		Timeout: opts.timeout,
	})
	if perr != nil {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		return exitClassf(15, "ping: %v", perr)
	}

	runNumber("sent", res.Sent)
	runNumber("received", res.Received)
	runNumber("lost", res.Lost)
	runNumber("elapsedMs", res.ElapsedMs)
	if res.AvgRttMs != nil {
		runNumber("rttMs", *res.AvgRttMs)
	}

	data := map[string]any{
		"host":      res.Host,
		"reachable": res.Reachable,
		"verdict":   res.Verdict,
		"sent":      res.Sent,
		"received":  res.Received,
		"lost":      res.Lost,
		"count":     opts.count,
		"timeoutMs": opts.timeout.Milliseconds(),
		"elapsedMs": res.ElapsedMs,
		"replies":   res.Replies,
	}
	if res.Address != "" {
		data["address"] = res.Address
	}
	if res.Family != "" {
		data["family"] = res.Family
	}
	if res.MinRttMs != nil {
		data["minRttMs"] = *res.MinRttMs
		data["avgRttMs"] = *res.AvgRttMs
		data["maxRttMs"] = *res.MaxRttMs
	}
	if res.Error != "" {
		data["error"] = res.Error
	}
	runSetData(data)

	if !jsonOutputMode {
		for _, r := range res.Replies {
			switch {
			case r.Verdict == "reply" && r.TTL > 0:
				fmt.Printf("Reply %d from %s: time=%d ms ttl=%d\n", r.Sequence, r.Address, r.RttMs, r.TTL)
			case r.Verdict == "reply":
				fmt.Printf("Reply %d from %s: time=%d ms\n", r.Sequence, r.Address, r.RttMs)
			case r.Error != "":
				fmt.Printf("Reply %d: %s (%d ms) %s\n", r.Sequence, r.Verdict, r.RttMs, r.Error)
			default:
				fmt.Printf("Reply %d: %s (%d ms)\n", r.Sequence, r.Verdict, r.RttMs)
			}
		}
		if res.Reachable && res.AvgRttMs != nil {
			fmt.Printf("Ping %s (%s): reachable (%d/%d received, avg %d ms, %d ms total)\n",
				res.Host, res.Address, res.Received, res.Sent, *res.AvgRttMs, res.ElapsedMs)
		} else if res.Error != "" {
			fmt.Printf("Ping %s: not reachable (%d/%d received, %s: %s)\n",
				res.Host, res.Received, res.Sent, res.Verdict, res.Error)
		} else {
			fmt.Printf("Ping %s: not reachable (%d/%d received, %s)\n",
				res.Host, res.Received, res.Sent, res.Verdict)
		}
	}

	if !res.Reachable {
		if res.Error != "" {
			return defectf("%s is not reachable (%s: %s)", res.Host, res.Verdict, res.Error)
		}
		return defectf("%s is not reachable (%s)", res.Host, res.Verdict)
	}
	return nil
}
