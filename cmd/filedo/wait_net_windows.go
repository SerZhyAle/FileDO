//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"filedo/netdiag"
)

// Network readiness waiting (FILEDO-1242):
//
//	filedo wait --port <host:port|port> [--closed|--absent] [--probe-timeout <dur>] --timeout <dur> [--poll <dur>] [--json] [nohist]
//	filedo wait --url <http(s)://..> [--status <codes>] [--method <HEAD|GET>] [--no-follow] [--request-timeout <dur>] --timeout <dur> [--poll <dur>] [--json] [nohist]

const (
	defaultWaitNetPoll            = 100 * time.Millisecond
	defaultWaitPortProbeTimeout   = 1 * time.Second
	defaultWaitHTTPRequestTimeout = 5 * time.Second
)

var (
	waitProbePortsFn = netdiag.ProbePorts
	waitProbeHTTPFn  = netdiag.ProbeHTTP
)

func validateWaitHTTPURL(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("URL must not be empty")
	}
	u, err := url.Parse(s)
	if err != nil {
		return "", fmt.Errorf("invalid URL: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("unsupported URL scheme %q (http or https only)", u.Scheme)
	}
	if u.Host == "" {
		return "", fmt.Errorf("URL has no host")
	}
	if u.User != nil {
		return "", fmt.Errorf("URL must not carry a user name or password")
	}
	return s, nil
}

func parseWaitHTTPStatuses(raw string) ([]int, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("status code list must not be empty")
	}
	var out []int
	for _, part := range strings.Split(s, ",") {
		p := strings.TrimSpace(part)
		if p == "" {
			return nil, fmt.Errorf("empty entry in status list %q", raw)
		}
		if loStr, hiStr, isRange := strings.Cut(p, "-"); isRange {
			lo, err := parseHTTPStatusCode(loStr)
			if err != nil {
				return nil, fmt.Errorf("invalid status range %q: %w", p, err)
			}
			hi, err := parseHTTPStatusCode(hiStr)
			if err != nil {
				return nil, fmt.Errorf("invalid status range %q: %w", p, err)
			}
			if lo > hi {
				return nil, fmt.Errorf("invalid status range %q: start > end", p)
			}
			for c := lo; c <= hi; c++ {
				out = append(out, c)
			}
			continue
		}
		code, err := parseHTTPStatusCode(p)
		if err != nil {
			return nil, err
		}
		out = append(out, code)
	}
	return out, nil
}

func parseHTTPStatusCode(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 100 || n > 599 {
		return 0, fmt.Errorf("invalid HTTP status code %q (expected 100..599)", raw)
	}
	return n, nil
}

func waitForPort(ctx context.Context, opts *waitOpts) error {
	poll := defaultWaitNetPoll
	if opts.hasPoll {
		poll = opts.poll
	}
	baseProbeTimeout := defaultWaitPortProbeTimeout
	if opts.hasProbeTO {
		baseProbeTimeout = opts.probeTimeout
	}
	wantClosed := opts.portClosed || opts.fileCond == waitCondAbsent

	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}

	// A probe that the end of the wait cuts short and that heard nothing says
	// nothing either: an open port would count as closed. The answer before it stands.
	var last netdiag.ProbeResult
	start := waitNowFn()
	for checks := 1; ; checks++ {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		elapsed := waitNowFn().Sub(start)
		remaining := opts.timeout - elapsed
		probeTimeout := baseProbeTimeout
		if remaining > 0 && probeTimeout > remaining {
			probeTimeout = remaining
		}
		results, err := waitProbePortsFn(ctx, []netdiag.Target{opts.portTarget}, netdiag.ProbeOptions{
			Timeout:     probeTimeout,
			Concurrency: 1,
		})
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		if err != nil {
			return preRunError(err)
		}
		res := results[0]
		if checks > 1 && probeTimeout < baseProbeTimeout && res.Verdict == "timeout" {
			res = last
		}
		last = res
		isOpen := res.Verdict == "open"
		satisfied := isOpen != wantClosed
		elapsed = waitNowFn().Sub(start)

		summary := ""
		if isOpen {
			summary = fmt.Sprintf("%s is open (%d ms)", opts.portRaw, res.ElapsedMs)
		} else if res.Error != "" {
			summary = fmt.Sprintf("%s is %s: %s", opts.portRaw, res.Verdict, res.Error)
		} else {
			summary = fmt.Sprintf("%s is %s", opts.portRaw, res.Verdict)
		}

		if satisfied || elapsed >= opts.timeout {
			runNumber("elapsedMs", elapsed.Milliseconds())
			runNumber("timeoutMs", opts.timeout.Milliseconds())
			runNumber("checks", checks)
			runSetData(map[string]any{
				"condition": opts.conditionLabel(),
				"port":      opts.portRaw,
				"host":      opts.portTarget.Host,
				"portNum":   opts.portTarget.Port,
				"probe":     res,
				"elapsedMs": elapsed.Milliseconds(),
				"timeoutMs": opts.timeout.Milliseconds(),
				"satisfied": satisfied,
				"watchMode": "poll",
				"lastState": waitLastState{Exists: isOpen, Summary: summary},
			})
		}
		if satisfied {
			if !jsonOutputMode {
				fmt.Printf("Ready: %s (elapsed %s)\n", summary, formatWaitDuration(elapsed))
			}
			return nil
		}
		if elapsed >= opts.timeout {
			runNext(outcomeNext{Retryable: true, AllowOption: "--timeout", Hint: "Increase --timeout or retry once the port opens or closes."})
			msg := fmt.Sprintf("timed out after %s waiting for %s: %s", formatWaitDuration(elapsed), opts.conditionLabel(), summary)
			if !jsonOutputMode {
				fmt.Fprintln(os.Stderr, strings.ToUpper(msg[:1])+msg[1:])
			}
			return &jsonRefusalError{code: 2, reason: reasonTimeout, err: errors.New(msg)}
		}
		if _, canceled := waitSleepOrSignal(ctx, ce, nil, min(poll, opts.timeout-elapsed)); canceled || inspectStopped() {
			return context.Canceled
		}
	}
}

func waitForURL(ctx context.Context, opts *waitOpts) error {
	poll := defaultWaitNetPoll
	if opts.hasPoll {
		poll = opts.poll
	}
	baseReqTimeout := defaultWaitHTTPRequestTimeout
	if opts.hasRequestTO {
		baseReqTimeout = opts.requestTimeout
	}

	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}

	// As in waitForPort: a request cut short by the end of the wait does not
	// replace what the server answered before it.
	var last netdiag.HTTPProbeResult
	var lastErr error
	start := waitNowFn()
	for checks := 1; ; checks++ {
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		elapsed := waitNowFn().Sub(start)
		remaining := opts.timeout - elapsed
		reqTimeout := baseReqTimeout
		if remaining > 0 && reqTimeout > remaining {
			reqTimeout = remaining
		}
		res, err := waitProbeHTTPFn(ctx, opts.url, netdiag.HTTPWaitProbeOptions{
			Method:         opts.method,
			ExpectedStatus: opts.statuses,
			Timeout:        reqTimeout,
			NoFollow:       opts.noFollow,
		})
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		if checks > 1 && reqTimeout < baseReqTimeout && errors.Is(err, context.DeadlineExceeded) {
			res, err = last, lastErr
		}
		last, lastErr = res, err
		satisfied := err == nil && res.Matched
		elapsed = waitNowFn().Sub(start)

		summary := ""
		if err != nil {
			summary = fmt.Sprintf("%s failed: %v", opts.url, err)
		} else if res.Matched {
			summary = fmt.Sprintf("%s returned HTTP %d (%d ms)", res.FinalURL, res.StatusCode, res.ElapsedMs)
		} else {
			summary = fmt.Sprintf("%s returned HTTP %d (not ready)", res.FinalURL, res.StatusCode)
		}
		reachable := err == nil && res.StatusCode > 0

		if satisfied || elapsed >= opts.timeout {
			runNumber("elapsedMs", elapsed.Milliseconds())
			runNumber("timeoutMs", opts.timeout.Milliseconds())
			runNumber("checks", checks)
			runSetData(map[string]any{
				"condition": opts.conditionLabel(),
				"url":       opts.url,
				"probe":     res,
				"elapsedMs": elapsed.Milliseconds(),
				"timeoutMs": opts.timeout.Milliseconds(),
				"satisfied": satisfied,
				"watchMode": "poll",
				"lastState": waitLastState{Exists: reachable, Summary: summary},
			})
		}
		if satisfied {
			if !jsonOutputMode {
				fmt.Printf("Ready: %s (elapsed %s)\n", summary, formatWaitDuration(elapsed))
			}
			return nil
		}
		if elapsed >= opts.timeout {
			runNext(outcomeNext{Retryable: true, AllowOption: "--timeout", Hint: "Increase --timeout or retry once the URL returns a matching status."})
			msg := fmt.Sprintf("timed out after %s waiting for %s: %s", formatWaitDuration(elapsed), opts.conditionLabel(), summary)
			if !jsonOutputMode {
				fmt.Fprintln(os.Stderr, strings.ToUpper(msg[:1])+msg[1:])
			}
			return &jsonRefusalError{code: 2, reason: reasonTimeout, err: errors.New(msg)}
		}
		if _, canceled := waitSleepOrSignal(ctx, ce, nil, min(poll, opts.timeout-elapsed)); canceled || inspectStopped() {
			return context.Canceled
		}
	}
}
