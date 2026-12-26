//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"filedo/procinfo"
)

// Waiting for a program by its name (FILEDO-1163):
//
//	filedo wait --name <exe> [--exists | --absent] --timeout <dur> [--poll <dur>]
//
// Windows tells nobody about a new process without administrator rights, so
// the process list is read again and again; one reading takes a few ms.

const defaultWaitNamePoll = 100 * time.Millisecond

type waitNamedProcess struct {
	PID       uint32 `json:"pid"`
	Name      string `json:"name"`
	Path      string `json:"path,omitempty"`
	StartedAt string `json:"startedAt,omitempty"`
}

func waitForProcessName(ctx context.Context, opts *waitOpts) error {
	poll := defaultWaitNamePoll
	if opts.hasPoll {
		poll = opts.poll
	}
	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}
	start := waitNowFn()
	for checks := 1; ; checks++ {
		running, _, err := procinfo.Snapshot(ctx, procinfo.SnapshotOptions{NameFilter: opts.name})
		if inspectStopped() || ctx.Err() != nil {
			return context.Canceled
		}
		if err != nil {
			return preRunError(err)
		}
		found := make([]waitNamedProcess, 0, len(running))
		for _, p := range running {
			found = append(found, waitNamedProcess{PID: p.PID, Name: p.Name, Path: p.Path, StartedAt: p.StartedAt})
		}
		satisfied := (len(found) > 0) == (opts.fileCond != waitCondAbsent)
		elapsed := waitNowFn().Sub(start)
		summary := opts.name + " does not run"
		if len(found) > 0 {
			summary = fmt.Sprintf("%d running: %s, process %d", len(found), found[0].Name, found[0].PID)
		}
		if satisfied || elapsed >= opts.timeout {
			present := len(found) > 0
			runNumber("elapsedMs", elapsed.Milliseconds())
			runNumber("timeoutMs", opts.timeout.Milliseconds())
			runNumber("checks", checks)
			runSetData(map[string]any{
				"condition": opts.conditionLabel(), "name": opts.name, "processes": found,
				"elapsedMs": elapsed.Milliseconds(), "timeoutMs": opts.timeout.Milliseconds(),
				"satisfied": satisfied, "watchMode": "poll",
				"lastState": waitLastState{Exists: present, ProcessRunning: &present, Summary: summary},
			})
		}
		if satisfied {
			if !jsonOutputMode {
				fmt.Printf("Ready: %s (elapsed %s)\n", summary, formatWaitDuration(elapsed))
			}
			return nil
		}
		if elapsed >= opts.timeout {
			runNext(outcomeNext{Retryable: true, AllowOption: "--timeout", Hint: "Increase --timeout or retry once the program has started or ended."})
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
