//go:build windows

package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// Read-only wait-until-ready command (FILEDO-0301):
//
//	filedo wait [<path>] (--exists | --absent | --stable [<dur>] | --unlocked |
//	                      --contains <text>... [--from-start] | --pid <N>)
//	            --timeout <dur> [--poll <dur>] [--json] [nohist]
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
	waitNowFn            = time.Now
	waitIsNetworkPathFn  = waitIsNetworkPath
	waitProbeUnlockedFn  = waitProbeUnlocked
	waitFindHoldersFn    = waitFindFileHolders
	waitOpenSharedReadFn = waitOpenSharedRead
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
	path         string
	fileCond     waitFileCond
	stableFor    time.Duration
	contains     []string
	fromStart    bool
	hasPID       bool
	pid          uint32
	allowMissing bool
	timeout      time.Duration
	hasTimeout   bool
	poll         time.Duration
	hasPoll      bool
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

			case "--from-start", "-from-start", "--all", "-all":
				if hasEq {
					return nil, exitClassf(10, "%s does not take a value", key)
				}
				o.fromStart = true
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
				o.hasPID = true
				o.pid = uint32(n)
				continue
			}

			if strings.HasPrefix(tok, "-") {
				return nil, exitClassf(10, "wait: unknown option %q", tok)
			}
		}
		positionals = append(positionals, tok)
	}

	if !o.hasTimeout {
		return nil, exitClassf(10, "wait requires --timeout <duration> (for example --timeout 30s); endless waiting is not allowed")
	}
	if o.fileCond == waitCondNone && !o.hasPID {
		return nil, exitClassf(10, "wait requires a condition (--exists, --absent, --stable, --unlocked, --contains <text>, or --pid <N>)")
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
	case o.fileCond != waitCondNone && o.hasPID:
		return string(o.fileCond) + "|pid-exit"
	case o.fileCond != waitCondNone:
		return string(o.fileCond)
	default:
		return "pid-exit"
	}
}

func (o *waitOpts) targetLabel() string {
	if o.path != "" {
		return o.path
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
}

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
		}
	}
	return s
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
	runStep("wait", fmt.Sprintf("Waiting for %s (timeout %s)", opts.conditionLabel(), opts.timeout))

	ctx := inspectContext()
	start := waitNowFn()
	deadline := start.Add(opts.timeout)

	// Open process handle up front when --pid is requested.
	var procHandle windows.Handle
	procMissing := false
	if opts.hasPID {
		h, perr := waitOpenProcess(opts.pid)
		if perr != nil {
			if errors.Is(perr, os.ErrNotExist) && opts.allowMissing {
				procMissing = true
			} else if errors.Is(perr, os.ErrNotExist) {
				err := exitClassf(11, "process %d is not running (already exited or does not exist)", opts.pid)
				if !jsonOutputMode {
					fmt.Fprintf(os.Stderr, "Error: %v\n", err)
				}
				return err
			} else {
				return perr
			}
		}
		if !procMissing {
			procHandle = h
			defer windows.CloseHandle(procHandle)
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

	recordOutcome := func(satisfied bool, matchedCond, matchedPat, matchedLine string, procExit *int, elapsed time.Duration) {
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
			runData("pid", opts.pid)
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
		if opts.hasPID && procMissing {
			running := false
			lastState.ProcessRunning = &running
			elapsed := waitNowFn().Sub(start)
			lastState.Summary = fmt.Sprintf("process %d was not running (--allow-missing)", opts.pid)
			recordOutcome(true, "pid-missing", "", "", nil, elapsed)
			if !jsonOutputMode {
				fmt.Printf("Ready: process %d is not running (elapsed %s)\n", opts.pid, formatWaitDuration(elapsed))
			}
			return nil
		}
		if opts.hasPID {
			exited, code, perr := waitProcessExitCode(procHandle)
			if perr != nil {
				return perr
			}
			running := !exited
			lastState.ProcessRunning = &running
			if exited {
				elapsed := waitNowFn().Sub(start)
				lastState.Summary = fmt.Sprintf("process %d exited with code %d", opts.pid, code)
				recordOutcome(true, "pid-exit", "", "", &code, elapsed)
				if !jsonOutputMode {
					fmt.Printf("Ready: process %d exited with code %d (elapsed %s)\n", opts.pid, code, formatWaitDuration(elapsed))
				}
				return nil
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
				recordOutcome(true, "exists", "", "", nil, elapsed)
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
				recordOutcome(true, "absent", "", "", nil, elapsed)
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
					recordOutcome(true, "stable", "", "", nil, elapsed)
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
					recordOutcome(true, "unlocked", "", "", nil, elapsed)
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
					recordOutcome(true, "contains", pat, line, nil, elapsed)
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

		if opts.hasPID && opts.fileCond == waitCondNone {
			lastState.Summary = fmt.Sprintf("process %d still running", opts.pid)
		} else if opts.hasPID && lastState.Summary != "" {
			lastState.Summary = fmt.Sprintf("%s; process %d still running", lastState.Summary, opts.pid)
		}

		// 3. Check timeout.
		now = waitNowFn()
		remaining := deadline.Sub(now)
		if remaining <= 0 {
			elapsed := now.Sub(start)
			if lastState.Summary == "" {
				lastState.Summary = "condition not met"
			}
			recordOutcome(false, "", "", "", nil, elapsed)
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

		var handles []windows.Handle
		dirIdx := -1
		if watcher != nil && watcher.Handle() != 0 {
			dirIdx = len(handles)
			handles = append(handles, watcher.Handle())
		}
		if procHandle != 0 {
			handles = append(handles, procHandle)
		}

		sigIdx, canceled := waitSleepOrSignal(ctx, ce, handles, sleepFor)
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
