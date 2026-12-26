//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"filedo/coordlock"
	"filedo/fsx"

	"golang.org/x/sys/windows"
)

// The coordination lock of scripts (FILEDO-1249) over coordlock/:
//
//	filedo lock acquire <file> [--reason <text>] [--wait <dur>] [--owner-pid <N>] [--json] [nohist]
//	filedo lock status  <file> [--json] [nohist]
//	filedo lock release <file> [--token <t>] [--json] [nohist]

const lockUsage = "filedo lock acquire|status|release <file> [--reason <text>] [--wait <dur>] [--owner-pid <N>] [--token <t>] [--json]"

type lockOptions struct {
	op       string
	path     string
	reason   string
	token    string
	wait     time.Duration
	ownerPID int
}

func parseLockArgs(args []string) (lockOptions, error) {
	var o lockOptions
	var pos []string
	endOpts := false
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts {
			if tok == "--" {
				endOpts = true
				continue
			}
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			if strings.HasPrefix(tok, "-") {
				name, value, inline := strings.Cut(tok, "=")
				name = strings.ToLower(name)
				switch name {
				case "--reason", "--wait", "--owner-pid", "--token":
				default:
					return o, exitClassf(10, "unknown option %q for lock", tok)
				}
				if !inline {
					if i+1 >= len(args) {
						return o, exitClassf(10, "lock: %s needs a value", name)
					}
					i++
					value = args[i]
				}
				switch name {
				case "--reason":
					o.reason = value
				case "--token":
					o.token = value
				case "--wait":
					d, err := parseGuardDuration(value)
					if err != nil {
						return o, exitClassf(10, "lock: --wait: %v", err)
					}
					o.wait = d
				case "--owner-pid":
					n, err := strconv.Atoi(value)
					if err != nil || n <= 0 {
						return o, exitClassf(10, "lock: --owner-pid takes a process number, not %q", value)
					}
					o.ownerPID = n
				}
				continue
			}
		}
		pos = append(pos, tok)
	}
	if len(pos) > 0 {
		o.op = strings.ToLower(pos[0])
	}
	switch o.op {
	case "acquire", "status", "release":
	default:
		return o, exitClassf(10, "lock takes acquire, status or release: %s", lockUsage)
	}
	if len(pos) != 2 || strings.TrimSpace(pos[1]) == "" {
		return o, exitClassf(10, "lock %s takes one lock file: %s", o.op, lockUsage)
	}
	o.path = pos[1]
	if o.op != "acquire" && (o.reason != "" || o.wait != 0 || o.ownerPID != 0) {
		return o, exitClassf(10, "lock %s: --reason, --wait and --owner-pid belong to lock acquire", o.op)
	}
	if o.op != "release" && o.token != "" {
		return o, exitClassf(10, "lock %s: --token belongs to lock release", o.op)
	}
	return o, nil
}

func handleLockCommand(args []string, hl *HistoryLogger) error {
	o, err := parseLockArgs(args)
	command := "lock"
	if o.op == "acquire" || o.op == "status" || o.op == "release" {
		command += " " + o.op
	}
	hl.SetCommand("lock", o.path, command)
	beginRun(runActs, command, o.path, append([]string{"lock"}, args...))
	if isDryRun() && !activeDryRun().InheritedFromBatch {
		return refuseDryRunOnReadOnly("lock", "a lock has nothing to preview")
	}
	if perr := refusePlanOutUnsupported("lock"); perr != nil {
		return perr
	}
	if err != nil {
		return err
	}
	if rerr := refuseRawDeviceOrAbs(o.path); rerr != nil {
		return rerr
	}
	path, err := filepath.Abs(fsx.Typed(o.path))
	if err != nil {
		return preRunError(fmt.Errorf("lock: %q is not a path: %w", o.path, err))
	}
	if isDryRun() && o.op != "status" {
		summary := fmt.Sprintf("Dry run: lock %s left %s as it is", o.op, path)
		runSummary(summary)
		fmt.Println(summary)
		return nil
	}
	switch o.op {
	case "acquire":
		return runLockAcquire(path, o)
	case "status":
		return runLockStatus(path)
	}
	return runLockRelease(path, o.token)
}

// lockHolderData is a record as the answer shows it; the token is not part of it.
func lockHolderData(rec *coordlock.Record) map[string]interface{} {
	created := windows.Filetime{LowDateTime: uint32(rec.Created), HighDateTime: uint32(rec.Created >> 32)}
	data := map[string]interface{}{
		"pid":        rec.PID,
		"startedAt":  time.Unix(0, created.Nanoseconds()).UTC().Format(time.RFC3339),
		"computer":   rec.Computer,
		"program":    rec.Program,
		"acquiredAt": rec.AcquiredAt.UTC().Format(time.RFC3339),
		"ageSeconds": max(0, int64(time.Since(rec.AcquiredAt)/time.Second)),
		"reason":     rec.Reason,
	}
	return data
}

func lockHolderLine(rec *coordlock.Record, state coordlock.OwnerState) string {
	d := lockHolderData(rec)
	line := fmt.Sprintf("process %d", rec.PID)
	if rec.Program != "" {
		line += " (" + rec.Program + ")"
	}
	line += fmt.Sprintf(", started %s, on %s, taken %s ago", d["startedAt"], rec.Computer,
		time.Duration(d["ageSeconds"].(int64))*time.Second)
	if rec.Reason != "" {
		line += ", reason: " + rec.Reason
	}
	if state != "" {
		line += ", owner " + string(state)
	}
	return line
}

// lockError gives a failure of coordlock its exit class, and names the holder.
func lockError(path string, err error) error {
	var held *coordlock.HeldError
	switch {
	case errors.As(err, &held):
		data := map[string]interface{}{"path": path, "state": string(coordlock.StateHeld), "ownerState": string(held.Owner)}
		who := "an owner that cannot be read now"
		if held.Holder != nil {
			data["holder"] = lockHolderData(held.Holder)
			who = lockHolderLine(held.Holder, held.Owner)
		}
		runSetData(data)
		if errors.Is(err, coordlock.ErrRefused) {
			return &exitClassError{code: 2, err: fmt.Errorf("lock: release of %s refused, give its --token; held by %s", path, who)}
		}
		return &jsonRefusalError{code: 2, reason: reasonTimeout, err: fmt.Errorf("lock: %s is held by %s", path, who)}
	case errors.Is(err, coordlock.ErrOwnerNotAlive):
		return &exitClassError{code: 10, err: fmt.Errorf("lock: %w", err)}
	}
	return fmt.Errorf("lock: %w", err)
}

func runLockAcquire(path string, o lockOptions) error {
	owner := o.ownerPID
	if owner == 0 {
		// This process ends at once, so the caller owns the lock.
		owner = os.Getppid()
	}
	rec, err := coordlock.Acquire(inspectContext(), path, coordlock.Options{OwnerPID: owner, Reason: o.reason, Wait: o.wait})
	if rec != nil && runStopRequested() {
		// A stopped run leaves nothing behind.
		if _, rerr := coordlock.Release(path, coordlock.Proof{Token: rec.Token}); rerr != nil {
			return fmt.Errorf("lock: stopped, but the lock just taken at %s was not removed: %w", path, rerr)
		}
		err = context.Canceled
	}
	if errors.Is(err, context.Canceled) {
		runSummary("Stopped before the lock was taken")
		fmt.Println("Stopped before the lock was taken.")
		return nil
	}
	if err != nil {
		return lockError(path, err)
	}

	data := map[string]interface{}{"path": path, "state": string(coordlock.StateHeld), "token": rec.Token, "holder": lockHolderData(rec)}
	summary := fmt.Sprintf("Lock taken: %s for process %d", path, rec.PID)
	if from := rec.RecoveredFrom; from != nil {
		data["recoveredFrom"] = lockHolderData(from)
		summary += fmt.Sprintf(", recovered from the ended process %d", from.PID)
		fmt.Println("Recovered a lock of an ended process: " + lockHolderLine(from, coordlock.OwnerGone))
	}
	runSetData(data)
	runSummary(summary)
	fmt.Println(summary)
	fmt.Println("Token: " + rec.Token)
	return nil
}

func runLockStatus(path string) error {
	info, err := coordlock.Status(path)
	if err != nil {
		return lockError(path, err)
	}
	data := map[string]interface{}{"path": path, "state": string(info.State)}
	var summary string
	switch {
	case info.State == coordlock.StateFree:
		summary = "Free: " + path
	case info.State == coordlock.StateNotLock:
		summary = "Not a lock file: " + path
	case info.Record == nil:
		data["ownerState"] = string(info.Owner)
		summary = "Held: " + path + " - the file is in use and cannot be read now"
	default:
		data["ownerState"] = string(info.Owner)
		data["holder"] = lockHolderData(info.Record)
		summary = "Held: " + path + " by " + lockHolderLine(info.Record, info.Owner)
	}
	runSetData(data)
	runSummary(summary)
	fmt.Println(summary)
	return nil
}

func runLockRelease(path, token string) error {
	rec, err := coordlock.Release(path, coordlock.Proof{Token: token, OwnerPID: os.Getppid()})
	if err != nil {
		return lockError(path, err)
	}
	summary := "Lock released: " + path
	runSetData(map[string]interface{}{"path": path, "state": string(coordlock.StateFree), "released": lockHolderData(rec)})
	runSummary(summary)
	fmt.Println(summary)
	return nil
}
