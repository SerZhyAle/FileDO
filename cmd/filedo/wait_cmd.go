//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"filedo/netdiag"
	"golang.org/x/sys/windows"
)

// Read-only wait-until-ready command (FILEDO-0301):
//
//	filedo wait [<path>] (--exists | --absent | --stable [<dur>] | --unlocked |
//	                      --contains <text>... [--from-start] | --pid <N>)
//	            --timeout <dur> [--poll <dur>] [--json] [nohist]
//	filedo wait --device <text> [--exists | --absent] --timeout <dur> [--poll <dur>]
//	filedo wait --name <exe> [--exists | --absent] --timeout <dur> [--poll <dur>]
//	filedo wait --port <host:port|port> [--closed | --absent] [--probe-timeout <dur>] [--while-pid <N>] --timeout <dur> [--poll <dur>]
//	filedo wait --listen-pid <N> --timeout <dur> [--poll <dur>]
//	filedo wait --url <http(s)://..> [--status <codes>] [--method <HEAD|GET>] [--no-follow] [--request-timeout <dur>] --timeout <dur> [--poll <dur>]
//	filedo wait --message [--kind <stop|pause|attention|info>..] [--agent-id <id>] [--project <key>] [--ticket <id>] --timeout <dur> [--poll <dur>]
//	filedo wait --for <dur> [--json] [nohist]
//
// Conditions:
//   - --exists:   file or folder exists
//   - --absent:   file or folder no longer exists
//   - --stable:   file exists and size/modtime stay unchanged for <dur> (default 2s)
//   - --unlocked: file exists and can be opened exclusively (nobody holds it);
//                 while held, Windows Restart Manager names the holding program(s)
//   - --contains: text appeared in the file (default: only bytes added after wait began;
//                 --from-start scans from byte 0). Repeat --contains to OR multiple lines.
//   - --pid:      process <N> has ended; answer includes its exit code.
//                 May be combined with a file condition (OR: whichever happens first).
//   - --for:      no condition, a plain delay of <dur> that exits 0; it takes no
//                 path, no other condition, no --timeout and no --poll (FILEDO-1117).
//   - --device:   a device whose name or identifier holds <text> is present, or with
//                 --absent none is (FILEDO-0959, query_devices_windows.go).
//   - --name:     a program of that name (* and ? allowed) runs, or with --absent
//                 none does (FILEDO-1163, wait_name_windows.go).
//
// Noticing (owner decision 2026-12-13):
//   - Local drives: Windows FindFirstChangeNotificationW + WaitForMultipleObjects.
//   - Network folders (UNC / DRIVE_REMOTE): poll every 1 second.

const (
	defaultWaitStableFor    = 2 * time.Second
	defaultWaitLocalPoll    = 200 * time.Millisecond
	defaultWaitNetworkPoll  = 1 * time.Second
	maxWaitPendingLineBytes = 64 * 1024
	maxWaitMatchedLineChars = 512
)

// Test seams for deterministic unit tests.
var (
	waitNowFn             = time.Now
	waitIsNetworkPathFn   = waitIsNetworkPath
	waitProbeUnlockedFn   = waitProbeUnlocked
	waitFindHoldersFn     = waitFindFileHolders
	waitOpenSharedReadFn  = waitOpenSharedRead
	waitOpenProcessFn     = waitOpenProcess
	waitProcessExitCodeFn = waitProcessExitCode
	waitCloseHandleFn     = windows.CloseHandle
	waitSleepOrSignalFn   = waitSleepOrSignal
)

type waitFileCond string

const (
	waitCondNone     waitFileCond = ""
	waitCondExists   waitFileCond = "exists"
	waitCondAbsent   waitFileCond = "absent"
	waitCondStable   waitFileCond = "stable"
	waitCondUnlocked waitFileCond = "unlocked"
	waitCondContains waitFileCond = "contains"
)

type waitOpts struct {
	path           string
	fileCond       waitFileCond
	stableFor      time.Duration
	contains       []string
	fromStart      bool
	hasPID         bool
	pid            uint32
	pids           []uint32
	pidAny         bool
	pidAll         bool
	device         string
	name           string
	portRaw        string
	portTarget     netdiag.Target
	portClosed     bool
	probeTimeout   time.Duration
	hasProbeTO     bool
	hasWhilePID    bool
	whilePID       uint32
	hasListenPID   bool
	listenPID      uint32
	url            string
	statuses       []int
	hasStatuses    bool
	method         string
	noFollow       bool
	requestTimeout time.Duration
	hasRequestTO   bool
	waitMessage    bool
	msgKinds       []string
	agentID        string
	agentProject   string
	agentTicket    string
	allowMissing   bool
	hasDelay       bool
	delay          time.Duration
	timeout        time.Duration
	hasTimeout     bool
	poll           time.Duration
	hasPoll        bool
}

type waitLastState struct {
	Exists         bool         `json:"exists"`
	IsDir          bool         `json:"isDir,omitempty"`
	Size           *int64       `json:"size,omitempty"`
	ModTime        string       `json:"modTime,omitempty"`
	StableForMs    *int64       `json:"stableForMs,omitempty"`
	Locked         *bool        `json:"locked,omitempty"`
	Holders        []waitHolder `json:"holders,omitempty"`
	BytesScanned   *int64       `json:"bytesScanned,omitempty"`
	ProcessRunning *bool        `json:"processRunning,omitempty"`
	Summary        string       `json:"summary"`
}

type waitProcessEntry struct {
	PID      uint32 `json:"pid"`
	Status   string `json:"status"`
	ExitCode *int   `json:"exitCode,omitempty"`
	Error    string `json:"error,omitempty"`
	handle   windows.Handle
}

// parseWaitDelay parses a non-negative delay for --for (0, 0s, 0ms, 500ms, 2m, 1d).
// Other duration options keep parseWaitDuration so they stay strictly positive.
func parseWaitDelay(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if strings.HasPrefix(s, "-") {
		return 0, fmt.Errorf("duration must not be negative, got %q", raw)
	}
	if strings.HasSuffix(s, "d") && len(s) > 1 {
		numStr := strings.TrimSuffix(s, "d")
		if v, err := strconv.ParseFloat(numStr, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
			if v < 0 {
				return 0, fmt.Errorf("duration must not be negative, got %q", raw)
			}
			return time.Duration(v * float64(24*time.Hour)), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d < 0 {
			return 0, fmt.Errorf("duration must not be negative, got %q", raw)
		}
		return d, nil
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil && !math.IsNaN(v) && !math.IsInf(v, 0) {
		if v < 0 {
			return 0, fmt.Errorf("duration must not be negative, got %q", raw)
		}
		return time.Duration(v * float64(time.Second)), nil
	}
	return 0, fmt.Errorf("invalid duration %q (use e.g. 0s, 500ms, 10s, 2m)", raw)
}

// parseWaitDuration parses a positive duration. Accepts standard Go durations
// (500ms, 5s, 1m30s, 2h), day suffix (1d), or a bare positive number of seconds
// (30, 1.5).
func parseWaitDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if strings.HasSuffix(s, "d") && len(s) > 1 {
		numStr := strings.TrimSuffix(s, "d")
		if v, err := strconv.ParseFloat(numStr, 64); err == nil && v > 0 {
			return time.Duration(v * float64(24*time.Hour)), nil
		}
	}
	if d, err := time.ParseDuration(s); err == nil {
		if d <= 0 {
			return 0, fmt.Errorf("duration must be positive, got %q", raw)
		}
		return d, nil
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil {
		if v <= 0 {
			return 0, fmt.Errorf("duration must be positive, got %q", raw)
		}
		return time.Duration(v * float64(time.Second)), nil
	}
	return 0, fmt.Errorf("invalid duration %q (use e.g. 500ms, 10s, 2m)", raw)
}

func parseWaitArgs(args []string) (*waitOpts, error) {
	o := &waitOpts{
		stableFor: defaultWaitStableFor,
	}
	endOpts := false
	setFileCond := func(cond waitFileCond) error {
		if o.fileCond != waitCondNone && o.fileCond != cond {
			return exitClassf(10, "wait accepts one file condition per run (got --%s and --%s); repeat --contains for OR lines or combine with --pid", o.fileCond, cond)
		}
		o.fileCond = cond
		return nil
	}
	var positionals []string

	for i := 0; i < len(args); i++ {
		tok := args[i]
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if !endOpts {
			low := strings.ToLower(tok)
			if low == "nohist" || low == "no_history" {
				continue
			}
			key, inlineVal, hasEq := splitFlagToken(tok)
			switch key {
			case "--timeout", "-timeout", "-t", "--max-wait", "-max-wait":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, err := parseWaitDuration(v)
				if err != nil {
					return nil, exitClassf(10, "%s: %v", key, err)
				}
				o.timeout = d
				o.hasTimeout = true
				continue

			case "--for", "-for":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, err := parseWaitDelay(v)
				if err != nil {
					return nil, exitClassf(10, "%s: %v", key, err)
				}
				o.delay = d
				o.hasDelay = true
				continue

			case "--poll", "-poll", "--interval", "-interval":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, err := parseWaitDuration(v)
				if err != nil {
					return nil, exitClassf(10, "%s: %v", key, err)
				}
				o.poll = d
				o.hasPoll = true
				continue

			case "--exists", "-exists":
				if err := setFileCond(waitCondExists); err != nil {
					return nil, err
				}
				if hasEq {
					if strings.TrimSpace(inlineVal) == "" {
						return nil, exitClassf(10, "%s path cannot be empty", key)
					}
					positionals = append(positionals, inlineVal)
				}
				continue

			case "--absent", "-absent", "--gone", "-gone", "--missing", "-missing", "--not-exists", "-not-exists":
				if err := setFileCond(waitCondAbsent); err != nil {
					return nil, err
				}
				if hasEq {
					if strings.TrimSpace(inlineVal) == "" {
						return nil, exitClassf(10, "%s path cannot be empty", key)
					}
					positionals = append(positionals, inlineVal)
				}
				continue

			case "--stable", "-stable":
				if err := setFileCond(waitCondStable); err != nil {
					return nil, err
				}
				if hasEq {
					d, err := parseWaitDuration(inlineVal)
					if err != nil {
						return nil, exitClassf(10, "%s: %v", key, err)
					}
					o.stableFor = d
				} else if i+1 < len(args) && !strings.HasPrefix(args[i+1], "-") {
					// Optional settle duration after --stable: only consume if it parses as a
					// duration and does not look like a path.
					next := args[i+1]
					if !strings.ContainsAny(next, `\/:`) {
						if d, err := parseWaitDuration(next); err == nil {
							o.stableFor = d
							i++
						}
					}
				}
				continue

			case "--stable-for", "-stable-for":
				if err := setFileCond(waitCondStable); err != nil {
					return nil, err
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, err := parseWaitDuration(v)
				if err != nil {
					return nil, exitClassf(10, "%s: %v", key, err)
				}
				o.stableFor = d
				continue

			case "--unlocked", "-unlocked", "--readable", "-readable", "--free", "-free":
				if err := setFileCond(waitCondUnlocked); err != nil {
					return nil, err
				}
				if hasEq {
					if strings.TrimSpace(inlineVal) == "" {
						return nil, exitClassf(10, "%s path cannot be empty", key)
					}
					positionals = append(positionals, inlineVal)
				}
				continue

			case "--contains", "-contains", "--line", "-line", "--text", "-text", "--match", "-match", "--or", "-or":
				if err := setFileCond(waitCondContains); err != nil {
					return nil, err
				}
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if v == "" {
					return nil, exitClassf(10, "%s text cannot be empty", key)
				}
				o.contains = append(o.contains, v)
				continue

			case "--from-start", "-from-start":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.fromStart = true
				continue

			case "--all", "-all":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.pidAll = true
				continue

			case "--any", "-any":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.pidAny = true
				continue

			case "--allow-missing", "-allow-missing":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.allowMissing = true
				continue

			case "--pid", "-pid", "--process", "-process", "--proc", "-proc":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 32)
				if err != nil || n == 0 {
					return nil, exitClassf(10, "%s expects a positive process id, not %q", key, v)
				}
				pid := uint32(n)
				if !slices.Contains(o.pids, pid) {
					o.pids = append(o.pids, pid)
				}
				o.hasPID = true
				o.pid = o.pids[0]
				continue

			case "--while-pid", "-while-pid", "--listen-pid", "-listen-pid":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				n, err := strconv.ParseUint(strings.TrimSpace(v), 10, 32)
				if err != nil || n == 0 {
					return nil, exitClassf(10, "%s expects a positive process id, not %q", key, v)
				}
				if strings.HasSuffix(key, "-while-pid") {
					o.whilePID, o.hasWhilePID = uint32(n), true
				} else {
					o.listenPID, o.hasListenPID = uint32(n), true
				}
				continue

			case "--name", "-name":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.name = strings.TrimSpace(v); o.name == "" || strings.ContainsAny(o.name, `\/`) {
					return nil, exitClassf(10, "%s needs a program name such as notepad.exe, not %q", key, v)
				}
				continue

			case "--device", "-device":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if o.device = strings.TrimSpace(v); o.device == "" {
					return nil, exitClassf(10, "%s needs a part of the device's name or identifier", key)
				}
				continue

			case "--port", "-port":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				t, perr := netdiag.ParseHostPort(v)
				if perr != nil {
					return nil, exitClassf(10, "%s: %v", key, perr)
				}
				o.portRaw = strings.TrimSpace(v)
				o.portTarget = t
				continue

			case "--closed", "-closed":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.portClosed = true
				continue

			case "--probe-timeout", "-probe-timeout":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, derr := parseWaitDuration(v)
				if derr != nil {
					return nil, exitClassf(10, "%s: %v", key, derr)
				}
				o.probeTimeout = d
				o.hasProbeTO = true
				continue

			case "--url", "-url":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				u, uerr := validateWaitHTTPURL(v)
				if uerr != nil {
					return nil, exitClassf(10, "%s: %v", key, uerr)
				}
				o.url = u
				continue

			case "--status", "-status":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				codes, serr := parseWaitHTTPStatuses(v)
				if serr != nil {
					return nil, exitClassf(10, "%s: %v", key, serr)
				}
				o.statuses = append(o.statuses, codes...)
				o.hasStatuses = true
				continue

			case "--method", "-method":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				m := strings.ToUpper(strings.TrimSpace(v))
				if m != "HEAD" && m != "GET" {
					return nil, exitClassf(10, "%s must be HEAD or GET, got %q", key, v)
				}
				o.method = m
				continue

			case "--no-follow", "-no-follow":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.noFollow = true
				continue

			case "--request-timeout", "-request-timeout":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				d, derr := parseWaitDuration(v)
				if derr != nil {
					return nil, exitClassf(10, "%s: %v", key, derr)
				}
				o.requestTimeout = d
				o.hasRequestTO = true
				continue

			case "--message", "-message":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.waitMessage = true
				continue

			case "--kind", "-kind":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s cannot be empty; expected stop, pause, attention, or info", key)
				}
				for _, part := range strings.Split(v, ",") {
					lk := strings.ToLower(strings.TrimSpace(part))
					if lk == "" || !isValidAgentMessageKind(lk) {
						return nil, exitClassf(10, "%s invalid message kind %q; expected stop, pause, attention, or info", key, part)
					}
					if !slices.Contains(o.msgKinds, lk) {
						o.msgKinds = append(o.msgKinds, lk)
					}
				}
				continue

			case "--agent-id", "-agent-id":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if hasControlChar(v) || strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s requires a non-empty agent id without control characters", key)
				}
				o.agentID = strings.TrimSpace(v)
				continue

			case "--project", "-project":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if hasControlChar(v) || strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s requires a non-empty project key without control characters", key)
				}
				o.agentProject = strings.TrimSpace(v)
				continue

			case "--ticket", "-ticket":
				v, err := consumeFlagValue(args, &i, key, inlineVal, hasEq)
				if err != nil {
					return nil, err
				}
				if hasControlChar(v) || strings.TrimSpace(v) == "" {
					return nil, exitClassf(10, "%s requires a non-empty ticket id without control characters", key)
				}
				o.agentTicket = strings.TrimSpace(v)
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "unknown option %q for wait", tok)
			}
		}
		positionals = append(positionals, tok)
	}

	if o.hasDelay {
		if o.fileCond != waitCondNone || o.hasPID || o.pidAny || o.pidAll || o.device != "" || o.name != "" ||
			o.portRaw != "" || o.url != "" || o.portClosed || o.hasProbeTO ||
			o.hasStatuses || o.method != "" || o.noFollow || o.hasRequestTO || o.hasWhilePID || o.hasListenPID ||
			o.waitMessage || len(o.msgKinds) > 0 || o.agentID != "" || o.agentProject != "" || o.agentTicket != "" ||
			len(positionals) > 0 || o.fromStart || o.allowMissing || o.hasTimeout || o.hasPoll {
			return nil, exitClassf(10, "wait --for is a plain delay; it takes no path, condition, --timeout or --poll")
		}
		return o, nil
	}
	if !o.hasTimeout {
		return nil, exitClassf(10, "wait requires --timeout <duration> (for example --timeout 30s); endless waiting is not allowed")
	}
	if (len(o.msgKinds) > 0 || o.agentID != "" || o.agentProject != "" || o.agentTicket != "") && !o.waitMessage {
		return nil, exitClassf(10, "--kind, --agent-id, --project and --ticket apply only with --message")
	}
	if o.waitMessage {
		if o.fileCond != waitCondNone || o.hasPID || o.pidAny || o.pidAll || o.device != "" || o.name != "" ||
			o.portRaw != "" || o.url != "" || o.portClosed || o.hasProbeTO ||
			o.hasStatuses || o.method != "" || o.noFollow || o.hasRequestTO || o.hasWhilePID || o.hasListenPID ||
			len(positionals) > 0 || o.fromStart || o.allowMissing {
			return nil, exitClassf(10, "wait --message goes only with --kind, --agent-id, --project, --ticket, --timeout and --poll")
		}
		return o, nil
	}
	if o.hasWhilePID && (o.portRaw == "" || o.url != "" || o.hasListenPID) {
		return nil, exitClassf(10, "--while-pid applies only with --port")
	}
	if o.hasListenPID {
		if o.portRaw != "" || o.url != "" || o.portClosed || o.hasProbeTO || o.hasStatuses || o.method != "" || o.noFollow || o.hasRequestTO ||
			o.device != "" || o.name != "" || o.hasPID || o.pidAny || o.pidAll || len(positionals) > 0 || o.fromStart || o.allowMissing ||
			o.fileCond != waitCondNone {
			return nil, exitClassf(10, "wait --listen-pid goes only with --timeout and --poll")
		}
		return o, nil
	}
	if o.portRaw != "" && o.url != "" {
		return nil, exitClassf(10, "wait --port and wait --url cannot be combined")
	}
	if (o.portClosed || o.hasProbeTO) && o.portRaw == "" {
		return nil, exitClassf(10, "--closed and --probe-timeout apply only with --port")
	}
	if (o.hasStatuses || o.method != "" || o.noFollow || o.hasRequestTO) && o.url == "" {
		return nil, exitClassf(10, "--status, --method, --no-follow and --request-timeout apply only with --url")
	}
	if o.portRaw != "" {
		if o.device != "" || o.name != "" || o.hasPID || o.pidAny || o.pidAll || len(positionals) > 0 || o.fromStart || o.allowMissing ||
			o.fileCond != waitCondNone && o.fileCond != waitCondAbsent {
			return nil, exitClassf(10, "wait --port goes only with --closed, --absent, --probe-timeout, --while-pid, --timeout and --poll")
		}
		return o, nil
	}
	if o.url != "" {
		if o.device != "" || o.name != "" || o.hasPID || o.pidAny || o.pidAll || len(positionals) > 0 || o.fromStart || o.allowMissing ||
			o.fileCond != waitCondNone {
			return nil, exitClassf(10, "wait --url goes only with --status, --method, --no-follow, --request-timeout, --timeout and --poll")
		}
		return o, nil
	}
	if o.device != "" || o.name != "" {
		if o.device != "" && o.name != "" || o.hasPID || o.pidAny || o.pidAll || len(positionals) > 0 || o.fromStart || o.allowMissing ||
			o.fileCond != waitCondNone && o.fileCond != waitCondExists && o.fileCond != waitCondAbsent {
			return nil, exitClassf(10, "wait --device and wait --name go only with --exists, --absent, --timeout and --poll")
		}
		return o, nil
	}
	if o.pidAny && o.pidAll {
		return nil, exitClassf(10, "--any and --all cannot be combined")
	}
	if o.pidAny && !o.hasPID {
		return nil, exitClassf(10, "--any applies only with --pid")
	}
	if o.pidAll {
		if o.fileCond == waitCondContains && len(o.pids) <= 1 {
			o.fromStart = true
		} else if !o.hasPID {
			return nil, exitClassf(10, "--all applies only with --pid or --contains")
		}
	}
	if o.fileCond == waitCondNone && !o.hasPID {
		return nil, exitClassf(10, "wait requires a condition (--exists, --absent, --stable, --unlocked, --contains <text>, --pid <N>, --name <program>, --device <text>, --port <host:port|port>, --url <http(s)://..>, --listen-pid <N>, --message, or --for <duration>)")
	}
	if o.fromStart && o.fileCond != waitCondContains {
		return nil, exitClassf(10, "--from-start applies only with --contains")
	}
	if o.fileCond != waitCondNone {
		if len(positionals) == 0 {
			return nil, exitClassf(10, "wait --%s requires a file or folder path", o.fileCond)
		}
		if len(positionals) > 1 {
			return nil, exitClassf(10, "wait accepts one target path, got %d (%q)", len(positionals), positionals[1])
		}
		norm, err := normalizeInspectTarget(positionals[0])
		if err != nil {
			return nil, err
		}
		o.path = norm
	} else if len(positionals) > 0 {
		return nil, exitClassf(10, "wait --pid does not take a file path without a file condition (unexpected %q)", positionals[0])
	}

	return o, nil
}

func (o *waitOpts) conditionLabel() string {
	switch {
	case o.hasDelay:
		return "delay"
	case o.waitMessage:
		return "agent-message"
	case o.hasListenPID:
		return "listen-pid"
	case o.portRaw != "" && (o.portClosed || o.fileCond == waitCondAbsent):
		return "port-closed"
	case o.portRaw != "":
		return "port-open"
	case o.url != "":
		return "url-ready"
	case o.name != "" && o.fileCond == waitCondAbsent:
		return "process-absent"
	case o.name != "":
		return "process-present"
	case o.device != "" && o.fileCond == waitCondAbsent:
		return "device-absent"
	case o.device != "":
		return "device-present"
	case o.fileCond != waitCondNone && o.hasPID:
		return string(o.fileCond) + "|pid-exit"
	case o.fileCond != waitCondNone:
		return string(o.fileCond)
	default:
		return "pid-exit"
	}
}

func formatWaitPIDList(pids []uint32) string {
	parts := make([]string, len(pids))
	for i, p := range pids {
		parts[i] = strconv.FormatUint(uint64(p), 10)
	}
	return strings.Join(parts, ", ")
}

func (o *waitOpts) targetLabel() string {
	if o.hasDelay {
		return "for:" + o.delay.String()
	}
	if o.waitMessage {
		return "agent-message"
	}
	if o.path != "" {
		return o.path
	}
	if o.hasListenPID {
		return fmt.Sprintf("listen-pid:%d", o.listenPID)
	}
	if o.portRaw != "" {
		return "port:" + o.portRaw
	}
	if o.url != "" {
		return "url:" + o.url
	}
	if o.name != "" {
		return "name:" + o.name
	}
	if o.device != "" {
		return "device:" + o.device
	}
	if len(o.pids) > 1 {
		parts := make([]string, len(o.pids))
		for i, p := range o.pids {
			parts[i] = strconv.FormatUint(uint64(p), 10)
		}
		return "pids:" + strings.Join(parts, ",")
	}
	return fmt.Sprintf("pid:%d", o.pid)
}

// waitTextScanner incrementally reads bytes appended to a text file and checks lines
// against one or more substring patterns.
type waitTextScanner struct {
	offset       int64
	bytesScanned int64
	utf16LE      bool
	bomChecked   bool
	pending      string
	maxPatLen    int

	seen     []byte // the last bytes before offset, as they were read
	head     []byte // the first bytes of a file longer than that
	lastSize int64
	lastMod  time.Time
	lastRead time.Time // when the file was last opened
}

// waitReopenAfter is how long a file that looks unchanged is left closed. While
// it is open, a program that puts another file in its place is refused.
const waitReopenAfter = 2 * time.Second

// waitSeenBytes is how much of the text already read is kept to notice that a
// file was written anew: its size alone can stay the same or look like growth.
const (
	waitSeenBytes = 64 << 10
	waitHeadBytes = 256
)

func newWaitTextScanner(path string, fromStart bool, patterns []string) *waitTextScanner {
	s := &waitTextScanner{}
	for _, p := range patterns {
		if len(p) > s.maxPatLen {
			s.maxPatLen = len(p)
		}
	}
	if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
		if fi.Size() >= 2 {
			s.detectBOM(path)
		}
		if !fromStart {
			s.offset = fi.Size()
			s.lastSize, s.lastMod = fi.Size(), fi.ModTime()
			if f, err := waitOpenSharedReadFn(path); err == nil {
				s.keepSeen(f)
				f.Close()
			}
		}
	}
	return s
}

// keepSeen reads the window before offset.
func (s *waitTextScanner) keepSeen(f io.ReaderAt) {
	s.seen = make([]byte, min(s.offset, waitSeenBytes))
	if n, _ := f.ReadAt(s.seen, s.offset-int64(len(s.seen))); n < len(s.seen) {
		s.seen = nil
	}
	s.head = nil
	if s.offset > waitSeenBytes {
		s.head = make([]byte, waitHeadBytes)
		if n, _ := f.ReadAt(s.head, 0); n < len(s.head) {
			s.head = nil
		}
	}
}

// rewind goes back to the first line that is not as it was read, when the file
// was written anew or its end written over. What stands before it is not new.
func (s *waitTextScanner) rewind(f io.ReaderAt) {
	if head := make([]byte, len(s.head)); len(head) > 0 {
		if n, _ := f.ReadAt(head, 0); n == len(head) && !bytes.Equal(head, s.head) {
			s.offset, s.pending, s.seen, s.bomChecked, s.utf16LE = 0, "", nil, false, false
			return
		}
	}
	now := make([]byte, len(s.seen))
	from := s.offset - int64(len(now))
	if n, _ := f.ReadAt(now, from); n < len(now) || bytes.Equal(now, s.seen) {
		return
	}
	i := 0
	for now[i] == s.seen[i] {
		i++
	}
	unit := 1
	if s.utf16LE {
		unit = 2
	}
	at := from + int64(i)
	at -= at % int64(unit)
	for ; at > from; at -= int64(unit) {
		if end := at - from; end >= int64(unit) && now[end-int64(unit)] == '\n' && (unit == 1 || now[end-1] == 0) {
			break
		}
	}
	if at <= from {
		at = 0 // nothing of the window is left, or its first line changed
	}
	s.offset, s.pending, s.seen = at, "", nil
	if at == 0 {
		s.bomChecked, s.utf16LE = false, false
	}
}

func (s *waitTextScanner) detectBOM(path string) {
	f, err := waitOpenSharedReadFn(path)
	if err != nil {
		return
	}
	defer f.Close()
	var head [3]byte
	n, _ := io.ReadFull(f, head[:])
	if n >= 2 && head[0] == 0xFF && head[1] == 0xFE {
		s.utf16LE = true
		s.bomChecked = true
		if s.offset == 0 {
			s.offset = 2
		}
		return
	}
	if n >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
		s.bomChecked = true
		if s.offset == 0 {
			s.offset = 3
		}
		return
	}
	if n >= 2 {
		s.bomChecked = true
	}
}

func decodeUTF16LEChunk(b []byte) string {
	n := len(b) / 2
	if n == 0 {
		return ""
	}
	u16 := make([]uint16, n)
	for i := 0; i < n; i++ {
		u16[i] = binary.LittleEndian.Uint16(b[i*2:])
	}
	return string(utf16.Decode(u16))
}

func matchAnyPattern(line string, patterns []string) (string, bool) {
	clean := strings.TrimRight(line, "\r")
	for _, p := range patterns {
		if strings.Contains(clean, p) {
			return p, true
		}
	}
	return "", false
}

func truncateWaitLine(s string, maxChars int) string {
	s = strings.TrimSpace(strings.TrimRight(s, "\r\n"))
	if len(s) <= maxChars {
		return s
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	return string(runes[:maxChars]) + ".."
}

// scan reads newly available bytes from path and returns (matched, pattern, line, size, modTime, exists, err).
func (s *waitTextScanner) scan(path string, patterns []string) (matched bool, pattern, matchedLine string, size int64, modTime time.Time, exists bool, err error) {
	if time.Since(s.lastRead) < waitReopenAfter {
		if fi, serr := os.Stat(path); serr == nil && !fi.IsDir() && fi.Size() == s.lastSize && fi.ModTime().Equal(s.lastMod) {
			return false, "", "", s.lastSize, s.lastMod, true, nil
		}
	}
	f, oerr := waitOpenSharedReadFn(path)
	if oerr != nil {
		if errors.Is(oerr, os.ErrNotExist) {
			return false, "", "", 0, time.Time{}, false, nil
		}
		return false, "", "", 0, time.Time{}, false, oerr
	}
	defer f.Close()

	fi, serr := f.Stat()
	if serr != nil {
		return false, "", "", 0, time.Time{}, false, serr
	}
	if fi.IsDir() {
		return false, "", "", 0, time.Time{}, true, exitClassf(10, "wait --contains requires a file, not a folder: %s", path)
	}
	size = fi.Size()
	modTime = fi.ModTime()

	if len(s.seen) > 0 && size >= s.offset && (size != s.lastSize || !modTime.Equal(s.lastMod)) {
		s.rewind(f)
	}
	s.lastSize, s.lastMod, s.lastRead = size, modTime, time.Now()
	if from := s.offset; size >= from {
		defer func() {
			if s.offset != from || s.seen == nil {
				s.keepSeen(f)
			}
		}()
	}

	if size < s.offset {
		// File was truncated or replaced; start over from byte 0.
		s.offset = 0
		s.pending = ""
		s.bomChecked = false
		s.utf16LE = false
	}
	if !s.bomChecked && size >= 2 {
		var head [3]byte
		n, _ := io.ReadFull(f, head[:])
		if n >= 2 && head[0] == 0xFF && head[1] == 0xFE {
			s.utf16LE = true
			s.bomChecked = true
			if s.offset < 2 {
				s.offset = 2
			}
		} else if n >= 3 && head[0] == 0xEF && head[1] == 0xBB && head[2] == 0xBF {
			s.bomChecked = true
			if s.offset < 3 {
				s.offset = 3
			}
		} else if n >= 2 {
			s.bomChecked = true
		}
	}

	if size == s.offset {
		return false, "", "", size, modTime, true, nil
	}
	if _, err := f.Seek(s.offset, io.SeekStart); err != nil {
		return false, "", "", size, modTime, true, err
	}

	buf := make([]byte, 32*1024)
	for {
		n, rerr := f.Read(buf)
		if n > 0 {
			chunk := buf[:n]
			if s.utf16LE && len(chunk)%2 == 1 {
				// Leave the trailing odd byte for the next read when the writer finishes the UTF-16 code unit.
				chunk = chunk[:len(chunk)-1]
				if len(chunk) == 0 {
					break
				}
			}
			s.offset += int64(len(chunk))
			s.bytesScanned += int64(len(chunk))

			var text string
			if s.utf16LE {
				text = decodeUTF16LEChunk(chunk)
			} else {
				text = string(chunk)
			}
			s.pending += text

			for {
				idx := strings.IndexByte(s.pending, '\n')
				if idx < 0 {
					break
				}
				line := s.pending[:idx]
				s.pending = s.pending[idx+1:]
				if pat, ok := matchAnyPattern(line, patterns); ok {
					return true, pat, truncateWaitLine(line, maxWaitMatchedLineChars), size, modTime, true, nil
				}
			}
			// Check the incomplete trailing line too so text without a trailing newline still matches.
			if s.pending != "" {
				if pat, ok := matchAnyPattern(s.pending, patterns); ok {
					return true, pat, truncateWaitLine(s.pending, maxWaitMatchedLineChars), size, modTime, true, nil
				}
				if len(s.pending) > maxWaitPendingLineBytes {
					keep := s.maxPatLen + 1024
					if keep > maxWaitPendingLineBytes {
						keep = maxWaitPendingLineBytes
					}
					s.pending = s.pending[len(s.pending)-keep:]
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return false, "", "", size, modTime, true, rerr
		}
	}
	return false, "", "", size, modTime, true, nil
}

func formatWaitHolders(holders []waitHolder) string {
	if len(holders) == 0 {
		return ""
	}
	parts := make([]string, 0, len(holders))
	for _, h := range holders {
		if h.Service != "" {
			parts = append(parts, fmt.Sprintf("%s [%s] (PID %d)", h.Name, h.Service, h.PID))
		} else {
			parts = append(parts, fmt.Sprintf("%s (PID %d)", h.Name, h.PID))
		}
	}
	return strings.Join(parts, ", ")
}

func formatWaitDuration(d time.Duration) string {
	if d < time.Second {
		return fmt.Sprintf("%d ms", d.Milliseconds())
	}
	return fmt.Sprintf("%.2fs", d.Seconds())
}

// waitDelay sleeps for --for; a zero delay returns immediately as a no-op, and
// a stop request ends any delay like any other wait.
func waitDelay(ctx context.Context, opts *waitOpts) error {
	if opts.delay == 0 {
		if inspectStopped() {
			return context.Canceled
		}
		runNumber("elapsedMs", int64(0))
		runData("condition", opts.conditionLabel())
		runData("elapsedMs", int64(0))
		runData("delayMs", int64(0))
		runData("satisfied", true)
		if !jsonOutputMode {
			fmt.Println("Ready: waited 0 ms")
		}
		return nil
	}
	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}
	start := waitNowFn()
	deadline := start.Add(opts.delay)
	for {
		if inspectStopped() {
			return context.Canceled
		}
		remaining := deadline.Sub(waitNowFn())
		if remaining <= 0 {
			break
		}
		if _, canceled := waitSleepOrSignal(ctx, ce, nil, remaining); canceled {
			return context.Canceled
		}
	}
	elapsed := waitNowFn().Sub(start)
	runNumber("elapsedMs", elapsed.Milliseconds())
	runData("condition", opts.conditionLabel())
	runData("elapsedMs", elapsed.Milliseconds())
	runData("delayMs", opts.delay.Milliseconds())
	runData("satisfied", true)
	if !jsonOutputMode {
		fmt.Printf("Ready: waited %s\n", formatWaitDuration(elapsed))
	}
	return nil
}

func handleWaitCommand(args []string, hl *HistoryLogger) error {
	opts, err := parseWaitArgs(args)
	if err != nil {
		usageFailure("wait", append([]string{"wait"}, args...), "%v", err)
		return err
	}

	hl.SetCommand("wait", opts.targetLabel(), opts.conditionLabel())
	beginRun(runActs, "wait", opts.targetLabel(), append([]string{"wait"}, args...))
	if isDryRun() {
		return refuseDryRunOnReadOnly("wait", "waiting on a path or process condition is read-only")
	}
	if perr := refusePlanOutUnsupported("wait"); perr != nil {
		return perr
	}
	restoreModes, rmErr := applyPendingRunModes("wait")
	if rmErr != nil {
		return rmErr
	}
	defer restoreModes()
	ctx := inspectContext()
	if opts.hasDelay {
		runStep("wait", fmt.Sprintf("Waiting %s", opts.delay))
		return waitDelay(ctx, opts)
	}
	runStep("wait", fmt.Sprintf("Waiting for %s (timeout %s)", opts.conditionLabel(), opts.timeout))

	if opts.portRaw != "" {
		return waitForPort(ctx, opts)
	}
	if opts.hasListenPID {
		return waitForListenPID(ctx, opts)
	}
	if opts.url != "" {
		return waitForURL(ctx, opts)
	}
	if opts.device != "" {
		return waitForDevice(ctx, opts)
	}
	if opts.name != "" {
		return waitForProcessName(ctx, opts)
	}
	if opts.waitMessage {
		return waitForAgentMessage(ctx, opts)
	}
	start := waitNowFn()
	deadline := start.Add(opts.timeout)

	// Open process handles up front when --pid is requested.
	var (
		procEntries     []waitProcessEntry
		missingPIDs     []uint32
		firstProcErr    error
		procBatchCursor int
	)
	defer func() {
		for i := range procEntries {
			if procEntries[i].handle != 0 {
				_ = waitCloseHandleFn(procEntries[i].handle)
				procEntries[i].handle = 0
			}
		}
	}()
	if opts.hasPID {
		procEntries = make([]waitProcessEntry, 0, len(opts.pids))
		for _, pid := range opts.pids {
			h, perr := waitOpenProcessFn(pid)
			if perr != nil {
				if errors.Is(perr, os.ErrNotExist) {
					procEntries = append(procEntries, waitProcessEntry{PID: pid, Status: "already-gone"})
					missingPIDs = append(missingPIDs, pid)
					continue
				}
				if len(opts.pids) == 1 {
					return perr
				}
				procEntries = append(procEntries, waitProcessEntry{PID: pid, Status: "error", Error: perr.Error()})
				if firstProcErr == nil {
					firstProcErr = perr
				}
				continue
			}
			procEntries = append(procEntries, waitProcessEntry{PID: pid, Status: "running", handle: h})
		}
		if len(missingPIDs) > 0 && !opts.allowMissing {
			if len(opts.pids) > 1 {
				runData("processes", procEntries)
			}
			runNext(outcomeNext{Hint: queryMissingHints["process stop"]})
			var err error
			if len(missingPIDs) == 1 {
				err = exitClassf(11, "process %d is not running (already exited or does not exist)", missingPIDs[0])
			} else {
				err = exitClassf(11, "processes %s are not running (already exited or do not exist)", formatWaitPIDList(missingPIDs))
			}
			if !jsonOutputMode {
				fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			}
			return err
		}
	}

	// Determine watch mode (owner choice 1: poll every 1s on network folders, native OS notice on local drives).
	isNetwork := opts.path != "" && waitIsNetworkPathFn(opts.path)
	watchMode := "process"
	var watcher *waitDirWatcher
	if opts.path != "" {
		if isNetwork {
			watchMode = "poll"
		} else {
			watcher = newWaitDirWatcher(opts.path)
			if watcher != nil {
				defer watcher.Close()
				if opts.hasPID {
					watchMode = "hybrid"
				} else {
					watchMode = "native"
				}
			} else {
				watchMode = "poll"
			}
		}
	}

	pollInterval := defaultWaitLocalPoll
	if isNetwork {
		pollInterval = defaultWaitNetworkPoll
	}
	if opts.hasPoll {
		pollInterval = opts.poll
	}

	ce := newWaitCancelEvent(ctx)
	if ce != nil {
		defer ce.Close()
	}

	var scanner *waitTextScanner
	if opts.fileCond == waitCondContains {
		scanner = newWaitTextScanner(opts.path, opts.fromStart, opts.contains)
	}

	// State for --stable and --unlocked tracking.
	var (
		stableSeen    bool
		stableSize    int64
		stableModTime time.Time
		stableSince   time.Time

		lastHolderKey string
		everHolders   []waitHolder
		lastState     waitLastState
		checks        int
	)

	recordOutcome := func(satisfied bool, matchedCond, matchedPat, matchedLine string, repPID uint32, procExit *int, elapsed time.Duration) {
		runNumber("elapsedMs", elapsed.Milliseconds())
		runNumber("timeoutMs", opts.timeout.Milliseconds())
		runNumber("checks", checks)
		if lastState.Size != nil {
			runNumber("size", *lastState.Size)
		}
		if procExit != nil {
			runNumber("processExitCode", *procExit)
		}
		runData("condition", opts.conditionLabel())
		if opts.path != "" {
			runData("path", opts.path)
		}
		if opts.hasPID {
			runData("pid", repPID)
			runData("processes", procEntries)
		}
		runData("watchMode", watchMode)
		runData("elapsedMs", elapsed.Milliseconds())
		runData("timeoutMs", opts.timeout.Milliseconds())
		runData("satisfied", satisfied)
		if matchedCond != "" {
			runData("matchedCondition", matchedCond)
		}
		if matchedPat != "" {
			runData("matched", matchedPat)
		}
		if matchedLine != "" {
			runData("matchedLine", matchedLine)
		}
		if procExit != nil {
			runData("processExitCode", *procExit)
		}
		if len(lastState.Holders) > 0 {
			runData("holders", lastState.Holders)
		} else if len(everHolders) > 0 {
			runData("holders", everHolders)
		}
		runData("lastState", lastState)
	}

	for {
		if inspectStopped() {
			return context.Canceled
		}
		now := waitNowFn()
		checks++

		// 1. Evaluate PID condition first (if present).
		var (
			exitedCount  int
			goneCount    int
			runningCount int
			errorCount   int
			firstExited  *waitProcessEntry
			firstGone    *waitProcessEntry
			runningPIDs  []uint32
		)
		if opts.hasPID {
			for i := range procEntries {
				e := &procEntries[i]
				if e.Status == "running" {
					exited, code, perr := waitProcessExitCodeFn(e.handle)
					if perr != nil {
						_ = waitCloseHandleFn(e.handle)
						e.handle = 0
						if len(procEntries) == 1 {
							return perr
						}
						e.Status = "error"
						e.Error = perr.Error()
						if firstProcErr == nil {
							firstProcErr = perr
						}
					} else if exited {
						_ = waitCloseHandleFn(e.handle)
						e.handle = 0
						c := code
						e.Status = "exited"
						e.ExitCode = &c
					}
				}
				switch e.Status {
				case "exited":
					exitedCount++
					if firstExited == nil {
						firstExited = e
					}
				case "already-gone":
					goneCount++
					if firstGone == nil {
						firstGone = e
					}
				case "running":
					runningCount++
					runningPIDs = append(runningPIDs, e.PID)
				case "error":
					errorCount++
				}
			}
			anyRunning := runningCount > 0
			lastState.ProcessRunning = &anyRunning
			doneCount := exitedCount + goneCount

			if len(procEntries) == 1 {
				e := &procEntries[0]
				if e.Status == "already-gone" {
					elapsed := waitNowFn().Sub(start)
					lastState.Summary = fmt.Sprintf("process %d was not running (--allow-missing)", e.PID)
					recordOutcome(true, "pid-missing", "", "", e.PID, nil, elapsed)
					if !jsonOutputMode {
						fmt.Printf("Ready: process %d is not running (elapsed %s)\n", e.PID, formatWaitDuration(elapsed))
					}
					return nil
				}
				if e.Status == "exited" {
					elapsed := waitNowFn().Sub(start)
					lastState.Summary = fmt.Sprintf("process %d exited with code %d", e.PID, *e.ExitCode)
					recordOutcome(true, "pid-exit", "", "", e.PID, e.ExitCode, elapsed)
					if !jsonOutputMode {
						fmt.Printf("Ready: process %d exited with code %d (elapsed %s)\n", e.PID, *e.ExitCode, formatWaitDuration(elapsed))
					}
					return nil
				}
			} else {
				anySatisfied := opts.pidAny && doneCount > 0
				allDone := !opts.pidAny && runningCount == 0
				noWaitable := runningCount == 0 && doneCount == 0 && errorCount > 0
				if anySatisfied || (allDone && errorCount == 0) {
					elapsed := waitNowFn().Sub(start)
					rep := firstExited
					matchedCond := "pid-exit"
					if rep == nil {
						rep = firstGone
						matchedCond = "pid-missing"
					}
					var repExit *int
					repPID := opts.pid
					if rep != nil {
						repPID = rep.PID
						repExit = rep.ExitCode
					}
					if opts.pidAny {
						if repExit != nil {
							lastState.Summary = fmt.Sprintf("process %d exited with code %d (%d/%d done)", repPID, *repExit, doneCount, len(procEntries))
						} else {
							lastState.Summary = fmt.Sprintf("process %d was not running (%d/%d done)", repPID, doneCount, len(procEntries))
						}
					} else {
						lastState.Summary = fmt.Sprintf("all %d processes finished (%d exited, %d already gone)", len(procEntries), exitedCount, goneCount)
					}
					recordOutcome(true, matchedCond, "", "", repPID, repExit, elapsed)
					if !jsonOutputMode {
						fmt.Printf("Ready: %s (elapsed %s)\n", lastState.Summary, formatWaitDuration(elapsed))
					}
					return nil
				}
				if (allDone && errorCount > 0) || noWaitable {
					elapsed := waitNowFn().Sub(start)
					lastState.Summary = fmt.Sprintf("%d of %d processes failed to inspect (%d exited, %d already gone)", errorCount, len(procEntries), exitedCount, goneCount)
					recordOutcome(false, "", "", "", opts.pid, nil, elapsed)
					if !jsonOutputMode {
						fmt.Fprintf(os.Stderr, "Error: %s: %v\n", lastState.Summary, firstProcErr)
					}
					return firstProcErr
				}
			}
		}

		// 2. Evaluate file/folder condition (if present).
		switch opts.fileCond {
		case waitCondExists:
			fi, serr := os.Stat(opts.path)
			if serr == nil {
				lastState.Exists = true
				lastState.IsDir = fi.IsDir()
				lastState.ModTime = fi.ModTime().UTC().Format(time.RFC3339)
				if !fi.IsDir() {
					sz := fi.Size()
					lastState.Size = &sz
				}
				elapsed := waitNowFn().Sub(start)
				lastState.Summary = "target exists"
				recordOutcome(true, "exists", "", "", opts.pid, nil, elapsed)
				if !jsonOutputMode {
					fmt.Printf("Ready: %s exists (elapsed %s)\n", opts.path, formatWaitDuration(elapsed))
				}
				return nil
			}
			if errors.Is(serr, os.ErrNotExist) {
				lastState.Exists = false
				lastState.Size = nil
				lastState.Summary = "path does not exist"
			} else {
				lastState.Exists = false
				lastState.Summary = serr.Error()
			}

		case waitCondAbsent:
			fi, serr := os.Stat(opts.path)
			if errors.Is(serr, os.ErrNotExist) {
				elapsed := waitNowFn().Sub(start)
				lastState.Exists = false
				lastState.Size = nil
				lastState.Summary = "target no longer exists"
				recordOutcome(true, "absent", "", "", opts.pid, nil, elapsed)
				if !jsonOutputMode {
					fmt.Printf("Ready: %s no longer exists (elapsed %s)\n", opts.path, formatWaitDuration(elapsed))
				}
				return nil
			}
			if serr == nil {
				lastState.Exists = true
				lastState.IsDir = fi.IsDir()
				lastState.ModTime = fi.ModTime().UTC().Format(time.RFC3339)
				if !fi.IsDir() {
					sz := fi.Size()
					lastState.Size = &sz
					lastState.Summary = fmt.Sprintf("file still exists (%d bytes)", sz)
				} else {
					lastState.Summary = "folder still exists"
				}
			} else {
				lastState.Summary = serr.Error()
			}

		case waitCondStable:
			fi, serr := os.Stat(opts.path)
			if serr != nil {
				stableSeen = false
				lastState.Exists = false
				lastState.Size = nil
				lastState.StableForMs = nil
				if errors.Is(serr, os.ErrNotExist) {
					lastState.Summary = "file does not exist"
				} else {
					lastState.Summary = serr.Error()
				}
			} else {
				if fi.IsDir() {
					return exitClassf(10, "wait --stable requires a file, not a folder: %s", opts.path)
				}
				sz := fi.Size()
				mt := fi.ModTime()
				lastState.Exists = true
				lastState.IsDir = false
				lastState.Size = &sz
				lastState.ModTime = mt.UTC().Format(time.RFC3339)
				if !stableSeen || sz != stableSize || !mt.Equal(stableModTime) {
					stableSeen = true
					stableSize = sz
					stableModTime = mt
					stableSince = now
				}
				unchanged := now.Sub(stableSince)
				ms := unchanged.Milliseconds()
				lastState.StableForMs = &ms
				if unchanged >= opts.stableFor {
					elapsed := waitNowFn().Sub(start)
					lastState.Summary = fmt.Sprintf("file stable at %d bytes for %s", sz, formatWaitDuration(unchanged))
					recordOutcome(true, "stable", "", "", opts.pid, nil, elapsed)
					if !jsonOutputMode {
						fmt.Printf("Ready: %s is stable (%d bytes, unchanged for %s; elapsed %s)\n", opts.path, sz, formatWaitDuration(unchanged), formatWaitDuration(elapsed))
					}
					return nil
				}
				lastState.Summary = fmt.Sprintf("file still changing (size %d bytes, unchanged for %s of %s)", sz, formatWaitDuration(unchanged), formatWaitDuration(opts.stableFor))
			}

		case waitCondUnlocked:
			fi, serr := os.Stat(opts.path)
			if serr != nil {
				lastState.Exists = false
				lastState.Size = nil
				lastState.Locked = nil
				lastState.Holders = nil
				if errors.Is(serr, os.ErrNotExist) {
					lastState.Summary = "file does not exist"
				} else {
					lastState.Summary = serr.Error()
				}
			} else {
				if fi.IsDir() {
					return exitClassf(10, "wait --unlocked requires a file, not a folder: %s", opts.path)
				}
				sz := fi.Size()
				lastState.Exists = true
				lastState.IsDir = false
				lastState.Size = &sz
				lastState.ModTime = fi.ModTime().UTC().Format(time.RFC3339)

				unlocked, locked, perr := waitProbeUnlockedFn(opts.path)
				if perr != nil && !errors.Is(perr, os.ErrNotExist) {
					lastState.Summary = perr.Error()
				} else if unlocked {
					isLocked := false
					lastState.Locked = &isLocked
					lastState.Holders = nil
					elapsed := waitNowFn().Sub(start)
					lastState.Summary = "file unlocked"
					recordOutcome(true, "unlocked", "", "", opts.pid, nil, elapsed)
					if !jsonOutputMode {
						if len(everHolders) > 0 {
							fmt.Printf("Ready: %s is unlocked (was held by %s; elapsed %s)\n", opts.path, formatWaitHolders(everHolders), formatWaitDuration(elapsed))
						} else {
							fmt.Printf("Ready: %s is unlocked (elapsed %s)\n", opts.path, formatWaitDuration(elapsed))
						}
					}
					return nil
				} else if locked {
					isLocked := true
					lastState.Locked = &isLocked
					holders := waitFindHoldersFn(opts.path)
					lastState.Holders = holders
					if len(holders) > 0 {
						everHolders = holders
						hText := formatWaitHolders(holders)
						lastState.Summary = fmt.Sprintf("file held by %s (size %d bytes)", hText, sz)
						if !jsonOutputMode && hText != lastHolderKey {
							fmt.Printf("Waiting: %s is held by %s\n", opts.path, hText)
							lastHolderKey = hText
						}
					} else {
						lastState.Summary = fmt.Sprintf("file held by another program (size %d bytes)", sz)
					}
				}
			}

		case waitCondContains:
			matched, pat, line, sz, mt, exists, serr := scanner.scan(opts.path, opts.contains)
			if serr != nil {
				var marked *exitClassError
				if errors.As(serr, &marked) {
					return serr
				}
				lastState.Summary = serr.Error()
			} else {
				lastState.Exists = exists
				scanned := scanner.bytesScanned
				lastState.BytesScanned = &scanned
				if exists {
					sCopy := sz
					lastState.Size = &sCopy
					lastState.ModTime = mt.UTC().Format(time.RFC3339)
				} else {
					lastState.Size = nil
				}
				if matched {
					elapsed := waitNowFn().Sub(start)
					lastState.Summary = fmt.Sprintf("matched %q", pat)
					recordOutcome(true, "contains", pat, line, opts.pid, nil, elapsed)
					if !jsonOutputMode {
						fmt.Printf("Ready: matched %q in %s (elapsed %s)\n", pat, opts.path, formatWaitDuration(elapsed))
						if line != "" {
							fmt.Printf("Line: %s\n", line)
						}
					}
					return nil
				}
				if !exists {
					lastState.Summary = "file does not exist"
				} else {
					lastState.Summary = fmt.Sprintf("text not found yet (size %d bytes, scanned %d bytes)", sz, scanned)
				}
			}
		}

		if opts.hasPID {
			pidMsg := fmt.Sprintf("process %d still running", opts.pid)
			if len(procEntries) > 1 {
				if errorCount > 0 {
					pidMsg = fmt.Sprintf("%d of %d processes still running (%s; %d error)", runningCount, len(procEntries), formatWaitPIDList(runningPIDs), errorCount)
				} else {
					pidMsg = fmt.Sprintf("%d of %d processes still running (%s)", runningCount, len(procEntries), formatWaitPIDList(runningPIDs))
				}
			}
			if opts.fileCond == waitCondNone {
				lastState.Summary = pidMsg
			} else if lastState.Summary != "" {
				lastState.Summary = fmt.Sprintf("%s; %s", lastState.Summary, pidMsg)
			}
		}

		// 3. Check timeout.
		now = waitNowFn()
		remaining := deadline.Sub(now)
		if remaining <= 0 {
			elapsed := now.Sub(start)
			if lastState.Summary == "" {
				lastState.Summary = "condition not met"
			}
			recordOutcome(false, "", "", "", opts.pid, nil, elapsed)
			waitHint := "Increase --timeout or retry once the condition is ready."
			if len(lastState.Holders) > 0 || len(everHolders) > 0 {
				waitHint = "Close the locking process(es) listed in data.holders or increase --timeout and retry."
			}
			runNext(outcomeNext{Retryable: true, AllowOption: "--timeout", Hint: waitHint})
			timeoutErr := &jsonRefusalError{
				code:   2,
				reason: reasonTimeout,
				err:    fmt.Errorf("timed out after %s waiting for %s: %s", formatWaitDuration(elapsed), opts.conditionLabel(), lastState.Summary),
			}
			if !jsonOutputMode {
				fmt.Fprintf(os.Stderr, "Timed out after %s waiting for %s: %s\n", formatWaitDuration(elapsed), opts.conditionLabel(), lastState.Summary)
			}
			return timeoutErr
		}

		// 4. Compute wait slice and sleep / wait on OS handles.
		sleepFor := remaining
		if opts.fileCond == waitCondStable && stableSeen {
			need := opts.stableFor - now.Sub(stableSince)
			if need > 0 && need < sleepFor {
				sleepFor = need
			}
		}
		if opts.path != "" {
			// On network folders: poll every 1s. On local drives with native watcher:
			// --unlocked and --stable still need bounded wakeups because handle close
			// and non-growth do not fire directory notifications.
			if isNetwork || watcher == nil || opts.fileCond == waitCondUnlocked || opts.fileCond == waitCondStable {
				if pollInterval < sleepFor {
					sleepFor = pollInterval
				}
			} else if sleepFor > time.Second {
				// Periodic safety wakeup even with native watcher (e.g. if a directory
				// was renamed or a file's write didn't flush metadata yet).
				sleepFor = time.Second
			}
		}

		var prefixHandles []windows.Handle
		dirIdx := -1
		if watcher != nil && watcher.Handle() != 0 {
			dirIdx = len(prefixHandles)
			prefixHandles = append(prefixHandles, watcher.Handle())
		}
		var procHandles []windows.Handle
		for i := range procEntries {
			if procEntries[i].handle != 0 {
				procHandles = append(procHandles, procEntries[i].handle)
			}
		}
		cancelSlot := 0
		if ce != nil && ce.handle != 0 {
			cancelSlot = 1
		}
		maxProcHandles := waitMaximumObjects - cancelSlot - len(prefixHandles)
		if maxProcHandles < 0 {
			maxProcHandles = 0
		}
		if len(procHandles) > maxProcHandles && pollInterval < sleepFor {
			sleepFor = pollInterval
		}
		batchProc, _, nextCursor := waitHandleBatch(procHandles, procBatchCursor, maxProcHandles)
		procBatchCursor = nextCursor
		handles := make([]windows.Handle, 0, len(prefixHandles)+len(batchProc))
		handles = append(handles, prefixHandles...)
		handles = append(handles, batchProc...)

		sigIdx, canceled := waitSleepOrSignalFn(ctx, ce, handles, sleepFor)
		if canceled || inspectStopped() {
			return context.Canceled
		}
		if dirIdx >= 0 && sigIdx == dirIdx {
			if !watcher.Reset() {
				watcher.Close()
				watcher = newWaitDirWatcher(opts.path)
			}
		}
	}
}
