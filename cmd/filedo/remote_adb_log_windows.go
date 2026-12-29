//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
)

// Android logcat and wait operations over adbRunner (FILEDO-1814):
//
//   - logcat: read logcat with timeout, app/tag/level filters, bounded line cap,
//             optional contains wait, and explicit-only clear (`clear: true`).
//   - wait:   device online/absent polling, logcat contains wait (never clears),
//             device path exists/absent polling, and device PID exit polling.
//
// All answers are standard FileDO machineAnswer envelopes carrying top-level
// "host": "<host.Name>". Timeouts return exit code 2 (VerdictNotProven,
// reason "timeout", satisfied: false), matching FileDO's existing wait
// implementations. The shared adb server is never killed or restarted, and
// `logcat -c` is never invoked unless `clear: true` is explicitly passed to
// logcat.

const (
	defaultADBLogcatTimeout   = 5 * time.Second
	defaultADBLogcatLimit     = 200
	maxADBLogcatLimit         = 5000
	maxADBLogcatLineChars     = 4096
	defaultADBLogcatWaitPoll  = 250 * time.Millisecond
	adbPIDFormatMarkerPrefix  = "__FD_PID_FMT__:"
	adbPIDFormatPSMarker      = "__FD_PID_FMT__:ps"
	adbPIDFormatPIDOFMarker   = "__FD_PID_FMT__:pidof"
	adbWaitPIDStateZombie     = "zombie"
	adbWaitPIDStateRunning    = "running"
	adbWaitPIDStateGone       = "gone"
	adbWaitPIDStatusRunning   = "running"
	adbWaitPIDStatusExited    = "exited"
	adbWaitPIDStatusGoneEarly = "already-gone"
)

var adbResolveAppPIDsScript = "if command -v pidof >/dev/null 2>&1; then\n" +
	"  printf '__FD_PID_FMT__:pidof\\n'\n" +
	"  pidof \"$1\" 2>/dev/null || true\n" +
	"fi\n" +
	"printf '\\n__FD_PID_FMT__:ps\\n'\n" +
	adbProcessesScript

const adbWaitPIDsScript = `
for __pid in "$@"; do
  if [ -d "/proc/$__pid" ]; then
    __st=''
    if [ -r "/proc/$__pid/stat" ]; then
      IFS= read -r __stat < "/proc/$__pid/stat" 2>/dev/null || __stat=''
      __after=${__stat##*) }
      case "$__after" in
        ?*) __st=${__after%% *} ;;
      esac
    fi
    if [ "$__st" = "Z" ]; then
      printf '%s\tzombie\n' "$__pid"
    else
      printf '%s\trunning\n' "$__pid"
    fi
  else
    printf '%s\tgone\n' "$__pid"
  fi
done
`

type adbLogcatLine struct {
	timestamp string
	pid       int
	hasPID    bool
	level     string
	levelRank int
	tag       string
	message   string
	raw       string
	parsed    bool
	isDivider bool
}

type adbLogcatFilter struct {
	app       string
	tags      []string
	tagSet    map[string]bool
	level     string
	levelRank int
	pids      []int
	pidSet    map[int]bool
}

type adbWaitProcessRow struct {
	PID    int    `json:"pid"`
	Status string `json:"status"`
}

func adbLogcatLevelRank(level string) (norm string, rank int, err error) {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "V", "VERBOSE":
		return "V", 1, nil
	case "D", "DEBUG":
		return "D", 2, nil
	case "I", "INFO":
		return "I", 3, nil
	case "W", "WARN", "WARNING":
		return "W", 4, nil
	case "E", "ERROR":
		return "E", 5, nil
	case "F", "FATAL", "A", "ASSERT":
		return "F", 6, nil
	default:
		return "", 0, exitClassf(10, "invalid logcat level %q; expected V, D, I, W, E, or F (or verbose, debug, info, warn, error, fatal)", level)
	}
}

func adbParseLogcatTags(args map[string]json.RawMessage) ([]string, map[string]bool, error) {
	raw, _, err := adbArgStringSlice(args, "tag")
	if err != nil {
		return nil, nil, err
	}
	if len(raw) == 0 {
		return nil, nil, nil
	}
	tags := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, item := range raw {
		t := strings.TrimSpace(item)
		if t == "" {
			return nil, nil, exitClassf(10, "logcat tag filter cannot be empty")
		}
		if strings.ContainsRune(t, ':') {
			return nil, nil, exitClassf(10, "invalid logcat tag %q: must not contain ':'", t)
		}
		for _, r := range t {
			if unicode.IsControl(r) || unicode.IsSpace(r) {
				return nil, nil, exitClassf(10, "invalid logcat tag %q: must not contain whitespace or control characters", t)
			}
		}
		if !seen[t] {
			seen[t] = true
			tags = append(tags, t)
		}
	}
	return tags, seen, nil
}

func adbParseLogcatContains(args map[string]json.RawMessage) ([]string, bool, error) {
	raw, ok, err := adbArgStringSlice(args, "contains")
	if err != nil {
		return nil, ok, err
	}
	if !ok {
		return nil, false, nil
	}
	if len(raw) == 0 {
		return nil, true, exitClassf(10, "contains must not be empty")
	}
	out := make([]string, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	for _, s := range raw {
		if s == "" {
			return nil, true, exitClassf(10, "contains text cannot be empty")
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out, true, nil
}

func adbArgDuration(args map[string]json.RawMessage, key string) (time.Duration, bool, error) {
	raw, ok, err := adbArgString(args, key)
	if err != nil {
		return 0, ok, err
	}
	if !ok {
		return 0, false, nil
	}
	d, derr := parseWaitDuration(raw)
	if derr != nil {
		return 0, true, exitClassf(10, "%s: %v", key, derr)
	}
	return d, true, nil
}

func adbLogcatLineMatches(line adbLogcatLine, f adbLogcatFilter) bool {
	if line.isDivider {
		return false
	}
	if !f.hasAny() {
		return true
	}
	if !line.parsed {
		return false
	}
	if len(f.pidSet) > 0 && (!line.hasPID || !f.pidSet[line.pid]) {
		return false
	}
	if f.levelRank > 0 && line.levelRank < f.levelRank {
		return false
	}
	if len(f.tagSet) > 0 && !f.tagSet[line.tag] {
		return false
	}
	return true
}

func (f adbLogcatFilter) hasAny() bool {
	return len(f.pidSet) > 0 || f.levelRank > 0 || len(f.tagSet) > 0
}

func (f adbLogcatFilter) toDataMap() map[string]interface{} {
	if f.app == "" && len(f.tags) == 0 && f.level == "" {
		return nil
	}
	m := make(map[string]interface{})
	if f.app != "" {
		m["app"] = f.app
	}
	if len(f.tags) > 0 {
		m["tag"] = f.tags
	}
	if f.level != "" {
		m["level"] = f.level
	}
	return m
}

func parseAndroidLogcatLine(raw string) adbLogcatLine {
	trimmed := strings.TrimRight(raw, "\r\n")
	if strings.TrimSpace(trimmed) == "" {
		return adbLogcatLine{raw: trimmed, isDivider: true}
	}
	if strings.HasPrefix(strings.TrimSpace(trimmed), "--------- beginning of ") {
		return adbLogcatLine{raw: trimmed, isDivider: true}
	}

	// Standard threadtime format: MM-DD HH:MM:SS.mmm  PID  TID L TAG: message
	cols, rest := splitLeadingFields(trimmed, 5)
	if len(cols) == 5 && strings.Contains(cols[0], "-") && strings.Contains(cols[1], ":") && len(cols[4]) == 1 {
		pid, pidErr := strconv.Atoi(cols[2])
		_, tidErr := strconv.Atoi(cols[3])
		if pidErr == nil && tidErr == nil {
			if norm, rank, lerr := adbLogcatLevelRank(cols[4]); lerr == nil {
				tag, msg := splitLogcatTagMessage(rest)
				return adbLogcatLine{
					timestamp: cols[0] + " " + cols[1],
					pid:       pid,
					hasPID:    true,
					level:     norm,
					levelRank: rank,
					tag:       tag,
					message:   msg,
					raw:       trimmed,
					parsed:    true,
				}
			}
		}
	}

	// Brief format fallback: L/TAG( PID): message
	if len(trimmed) >= 5 && trimmed[1] == '/' {
		if norm, rank, lerr := adbLogcatLevelRank(trimmed[:1]); lerr == nil {
			if open := strings.IndexByte(trimmed[2:], '('); open >= 0 {
				openIdx := 2 + open
				if closeRel := strings.Index(trimmed[openIdx+1:], "):"); closeRel >= 0 {
					closeIdx := openIdx + 1 + closeRel
					pidStr := strings.TrimSpace(trimmed[openIdx+1 : closeIdx])
					if pid, perr := strconv.Atoi(pidStr); perr == nil {
						tag := strings.TrimSpace(trimmed[2:openIdx])
						msg := strings.TrimPrefix(trimmed[closeIdx+2:], " ")
						return adbLogcatLine{
							pid:       pid,
							hasPID:    true,
							level:     norm,
							levelRank: rank,
							tag:       tag,
							message:   msg,
							raw:       trimmed,
							parsed:    true,
						}
					}
				}
			}
		}
	}

	return adbLogcatLine{raw: trimmed}
}

func splitLogcatTagMessage(rest string) (tag, msg string) {
	if idx := strings.Index(rest, ": "); idx >= 0 {
		return strings.TrimSpace(rest[:idx]), rest[idx+2:]
	}
	if idx := strings.IndexByte(rest, ':'); idx >= 0 {
		return strings.TrimSpace(rest[:idx]), strings.TrimPrefix(rest[idx+1:], " ")
	}
	return strings.TrimSpace(rest), ""
}

func buildADBLogcatArgs(serial string, readDump, fromStart bool, f adbLogcatFilter) []string {
	args := []string{"-s", serial, "logcat"}
	if readDump {
		args = append(args, "-d")
	} else if !fromStart {
		args = append(args, "-T", "1")
	}
	args = append(args, "-v", "threadtime")
	if len(f.tags) > 0 {
		minSpec := "V"
		if f.level != "" {
			minSpec = f.level
		}
		for _, tag := range f.tags {
			args = append(args, tag+":"+minSpec)
		}
		args = append(args, "*:S")
	} else if f.level != "" {
		args = append(args, "*:"+f.level)
	}
	return args
}

func parseAndroidAppPIDsOutput(output, pkg string) []int {
	norm := strings.ReplaceAll(output, "\r\n", "\n")
	var pidofPart, psPart string
	if idx := strings.Index(norm, adbPIDFormatPSMarker); idx >= 0 {
		pidofPart = norm[:idx]
		psPart = norm[idx+len(adbPIDFormatPSMarker):]
		psPart = strings.TrimLeft(psPart, "\r\n")
	} else {
		pidofPart = norm
	}

	seen := make(map[int]bool)
	for _, line := range strings.Split(pidofPart, "\n") {
		trim := strings.TrimSpace(line)
		if trim == "" || strings.HasPrefix(trim, adbPIDFormatMarkerPrefix) {
			continue
		}
		for _, tok := range strings.Fields(trim) {
			if pid, err := strconv.Atoi(tok); err == nil && pid > 0 {
				seen[pid] = true
			}
		}
	}

	if psPart != "" {
		procs := parseAndroidProcesses(psPart)
		prefix := pkg + ":"
		for _, p := range procs {
			if p.pid <= 0 {
				continue
			}
			if p.name == pkg || strings.HasPrefix(p.name, prefix) {
				seen[p.pid] = true
			}
		}
	}

	if len(seen) == 0 {
		return nil
	}
	pids := make([]int, 0, len(seen))
	for pid := range seen {
		pids = append(pids, pid)
	}
	sort.Ints(pids)
	return pids
}

func (r *adbRunner) resolveAndroidAppPIDs(ctx context.Context, host remoteHost, pkg string) ([]int, map[int]bool, error) {
	if !androidPackageNameRE.MatchString(pkg) {
		return nil, nil, exitClassf(10, "host %q: invalid Android package name %q", host.Name, pkg)
	}
	res, err := r.runShell(ctx, host.Serial, adbResolveAppPIDsScript, pkg)
	if err != nil {
		return nil, nil, adbAnnotateHostError(host.Name, err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		return nil, nil, adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail))
	}
	pids := parseAndroidAppPIDsOutput(string(res.Stdout), pkg)
	if len(pids) == 0 {
		return nil, nil, exitClassf(11, "host %q: Android package %q is not running (no matching PID found)", host.Name, pkg)
	}
	set := make(map[int]bool, len(pids))
	for _, pid := range pids {
		set[pid] = true
	}
	return pids, set, nil
}

// --- 1. Logcat backend (callable by Child 4's android log / android_log) ---

func (r *adbRunner) logcat(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := waitNowFn()
	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return adbErrorAnswer("android log", host.Name, startedAt,
			exitClassf(10, "host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid), nil)
	}

	clearBuf, _, err := adbArgBool(args, "clear")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	app, hasApp, err := adbArgString(args, "app")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	app = strings.TrimSpace(app)
	if hasApp && app != "" && !androidPackageNameRE.MatchString(app) {
		return adbErrorAnswer("android log", host.Name, startedAt,
			exitClassf(10, "host %q: invalid Android package name %q", host.Name, app), nil)
	}
	tags, tagSet, err := adbParseLogcatTags(args)
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	levelRaw, hasLevel, err := adbArgString(args, "level")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	var level string
	var levelRank int
	if hasLevel && strings.TrimSpace(levelRaw) != "" {
		level, levelRank, err = adbLogcatLevelRank(levelRaw)
		if err != nil {
			return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
		}
	} else {
		hasLevel = false
	}
	limit, hasLimit, err := adbArgInt(args, "limit")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	if !hasLimit {
		limit = defaultADBLogcatLimit
	} else if limit < 1 {
		return adbErrorAnswer("android log", host.Name, startedAt,
			exitClassf(10, "limit must be a positive integer, not %d", limit), nil)
	}
	limitCapped := false
	if limit > maxADBLogcatLimit {
		limit = maxADBLogcatLimit
		limitCapped = true
	}
	timeout, hasTimeout, err := adbArgDuration(args, "timeout")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	if !hasTimeout {
		timeout = defaultADBLogcatTimeout
	}
	poll, hasPoll, err := adbArgDuration(args, "poll")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	if !hasPoll {
		poll = defaultADBLogcatWaitPoll
	}
	contains, hasContains, err := adbParseLogcatContains(args)
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	fromStart, hasFromStart, err := adbArgBool(args, "from-start")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	matchAll, hasAll, err := adbArgBool(args, "all")
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}
	if fromStart && !hasContains {
		return adbErrorAnswer("android log", host.Name, startedAt,
			exitClassf(10, "--from-start applies only with --contains"), nil)
	}
	if matchAll && !hasContains {
		return adbErrorAnswer("android log", host.Name, startedAt,
			exitClassf(10, "--all applies only with --contains"), nil)
	}

	host, err = adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("android log", host.Name, startedAt, err, nil)
	}

	if clearBuf {
		clearCtx, cancel := context.WithTimeout(ctx, timeout)
		res, cerr := r.exec(clearCtx, []string{"-s", host.Serial, "logcat", "-c"})
		cancel()
		if cerr != nil {
			return adbErrorAnswer("android log", host.Name, startedAt, adbAnnotateHostError(host.Name, cerr), nil)
		}
		if res.ExitCode != 0 {
			detail := strings.TrimSpace(string(res.Stderr))
			if detail == "" {
				detail = strings.TrimSpace(string(res.Stdout))
			}
			return adbErrorAnswer("android log", host.Name, startedAt,
				adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail)), nil)
		}
		hasReadWork := (hasApp && app != "") || len(tags) > 0 || hasLevel || hasLimit || hasContains || hasFromStart || hasAll
		if !hasReadWork {
			elapsed := waitNowFn().Sub(startedAt)
			if elapsed < 0 {
				elapsed = 0
			}
			return newADBMachineAnswer("android log", host.Name, startedAt, VerdictDone, 0, "", "", "",
				map[string]interface{}{"lines": 0, "cleared": 1, "elapsedMs": elapsed.Milliseconds()},
				map[string]interface{}{
					"cleared":   true,
					"lines":     []string{},
					"count":     0,
					"elapsedMs": elapsed.Milliseconds(),
				}, nil, 0)
		}
	}

	filter := adbLogcatFilter{
		app:       app,
		tags:      tags,
		tagSet:    tagSet,
		level:     level,
		levelRank: levelRank,
	}
	if app != "" {
		resCtx, cancel := context.WithTimeout(ctx, timeout)
		pids, pidSet, perr := r.resolveAndroidAppPIDs(resCtx, host, app)
		cancel()
		if perr != nil {
			return adbErrorAnswer("android log", host.Name, startedAt, perr, nil)
		}
		filter.pids = pids
		filter.pidSet = pidSet
	}

	if hasContains {
		return r.waitLogcat(ctx, "android log", host, startedAt, contains, fromStart, matchAll, timeout, poll, filter, clearBuf)
	}

	// Bounded dump read keeping the latest `limit` matching lines in chronological order.
	logCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmdArgs := buildADBLogcatArgs(host.Serial, true, false, filter)
	ring := make([]string, limit)
	ringStart := 0
	ringCount := 0
	totalMatched := 0
	scanned := 0

	stderr, exitCode, serr := r.execStream(logCtx, cmdArgs, func(raw string) bool {
		line := parseAndroidLogcatLine(raw)
		if line.isDivider {
			return false
		}
		scanned++
		if !adbLogcatLineMatches(line, filter) {
			return false
		}
		totalMatched++
		text := truncateWaitLine(line.raw, maxADBLogcatLineChars)
		if ringCount < limit {
			ring[(ringStart+ringCount)%limit] = text
			ringCount++
		} else {
			ring[ringStart] = text
			ringStart = (ringStart + 1) % limit
		}
		return false
	})

	timedOut := false
	if serr != nil {
		if ctx.Err() != nil {
			return adbErrorAnswer("android log", host.Name, startedAt, ctx.Err(), nil)
		}
		if errors.Is(logCtx.Err(), context.DeadlineExceeded) || errors.Is(serr, context.DeadlineExceeded) {
			timedOut = true
		} else {
			return adbErrorAnswer("android log", host.Name, startedAt, adbAnnotateHostError(host.Name, serr), nil)
		}
	} else if exitCode != 0 {
		detail := strings.TrimSpace(string(stderr))
		return adbErrorAnswer("android log", host.Name, startedAt,
			adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, exitCode, detail)), nil)
	}

	lines := make([]string, ringCount)
	for i := 0; i < ringCount; i++ {
		lines[i] = ring[(ringStart+i)%limit]
	}
	truncated := totalMatched > ringCount || timedOut || limitCapped
	elapsed := waitNowFn().Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}

	nums := map[string]interface{}{
		"lines":        len(lines),
		"totalMatched": totalMatched,
		"scanned":      scanned,
		"elapsedMs":    elapsed.Milliseconds(),
	}
	data := map[string]interface{}{
		"lines":        lines,
		"count":        len(lines),
		"totalMatched": totalMatched,
		"scanned":      scanned,
		"limit":        limit,
		"truncated":    truncated,
		"timedOut":     timedOut,
		"timeoutMs":    timeout.Milliseconds(),
		"elapsedMs":    elapsed.Milliseconds(),
	}
	if totalMatched > ringCount {
		data["dropped"] = totalMatched - ringCount
	}
	if limitCapped {
		data["effectiveLimit"] = limit
		data["limitCapped"] = true
	}
	if clearBuf {
		data["cleared"] = true
		nums["cleared"] = 1
	}
	if fm := filter.toDataMap(); fm != nil {
		data["filters"] = fm
	}
	if len(filter.pids) > 0 {
		data["pids"] = filter.pids
	}
	msg := ""
	if timedOut {
		msg = fmt.Sprintf("logcat read hit timeout after %s; returned %d matching line(s)", formatWaitDuration(elapsed), len(lines))
	}
	return newADBMachineAnswer("android log", host.Name, startedAt, VerdictDone, 0, "", msg, "", nums, data, nil, 0)
}

func (r *adbRunner) waitLogcat(
	ctx context.Context,
	command string,
	host remoteHost,
	startedAt time.Time,
	contains []string,
	fromStart, matchAll bool,
	timeout, poll time.Duration,
	filter adbLogcatFilter,
	cleared bool,
) machineAnswer {
	deadline := startedAt.Add(timeout)
	cmdArgs := buildADBLogcatArgs(host.Serial, false, fromStart, filter)

	matched := make([]bool, len(contains))
	matchedCount := 0
	var matchedPatterns []string
	var matchedLines []string
	var lastMatchedPat string
	var lastMatchedLine string
	scanned := 0
	attempts := 0
	var lastErr string

	for {
		if ctx.Err() != nil {
			return adbErrorAnswer(command, host.Name, startedAt, ctx.Err(), nil)
		}
		now := waitNowFn()
		remaining := deadline.Sub(now)
		if attempts > 0 && remaining <= 0 {
			break
		}
		if remaining <= 0 {
			remaining = time.Millisecond
		}
		attemptCtx, cancel := context.WithTimeout(ctx, remaining)
		attempts++
		done := false

		stderr, exitCode, serr := r.execStream(attemptCtx, cmdArgs, func(raw string) bool {
			line := parseAndroidLogcatLine(raw)
			if line.isDivider {
				return false
			}
			scanned++
			if !adbLogcatLineMatches(line, filter) {
				return false
			}
			lineMatched := false
			for i, pat := range contains {
				if matched[i] {
					continue
				}
				if strings.Contains(line.raw, pat) {
					matched[i] = true
					matchedCount++
					matchedPatterns = append(matchedPatterns, pat)
					lastMatchedPat = pat
					lastMatchedLine = truncateWaitLine(line.raw, maxWaitMatchedLineChars)
					lineMatched = true
					if !matchAll {
						matchedLines = append(matchedLines, lastMatchedLine)
						done = true
						return true
					}
				}
			}
			if lineMatched {
				matchedLines = append(matchedLines, lastMatchedLine)
				if matchedCount == len(contains) {
					done = true
					return true
				}
			}
			return false
		})
		attemptDeadline := errors.Is(attemptCtx.Err(), context.DeadlineExceeded)
		cancel()

		if done {
			elapsed := waitNowFn().Sub(startedAt)
			if elapsed < 0 {
				elapsed = 0
			}
			nums := map[string]interface{}{
				"attempts":     attempts,
				"linesScanned": scanned,
				"elapsedMs":    elapsed.Milliseconds(),
			}
			data := map[string]interface{}{
				"condition":       "logcat-contains",
				"satisfied":       true,
				"matched":         lastMatchedPat,
				"matchedLine":     lastMatchedLine,
				"matchedPatterns": matchedPatterns,
				"matchedLines":    matchedLines,
				"fromStart":       fromStart,
				"all":             matchAll,
				"attempts":        attempts,
				"linesScanned":    scanned,
				"elapsedMs":       elapsed.Milliseconds(),
				"timeoutMs":       timeout.Milliseconds(),
			}
			if cleared {
				data["cleared"] = true
				nums["cleared"] = 1
			}
			if fm := filter.toDataMap(); fm != nil {
				data["filters"] = fm
			}
			if len(filter.pids) > 0 {
				data["pids"] = filter.pids
			}
			return newADBMachineAnswer(command, host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
		}

		if ctx.Err() != nil {
			return adbErrorAnswer(command, host.Name, startedAt, ctx.Err(), nil)
		}
		if serr != nil {
			if attemptDeadline {
				break
			}
			if isADBErrorKind(serr, adbErrNotFound) ||
				isADBErrorKind(serr, adbErrNoDevice) ||
				isADBErrorKind(serr, adbErrDeviceNotFound) ||
				isADBErrorKind(serr, adbErrUnauthorized) ||
				isADBErrorKind(serr, adbErrOffline) {
				return adbErrorAnswer(command, host.Name, startedAt, adbAnnotateHostError(host.Name, serr), nil)
			}
			lastErr = serr.Error()
		} else if exitCode != 0 {
			detail := strings.TrimSpace(string(stderr))
			classified := classifyADBStderrError(host.Serial, exitCode, detail)
			if classified.Kind == adbErrUnauthorized ||
				classified.Kind == adbErrDeviceNotFound ||
				classified.Kind == adbErrOffline {
				return adbErrorAnswer(command, host.Name, startedAt, adbAnnotateHostError(host.Name, classified), nil)
			}
			lastErr = classified.Error()
		}

		remaining = deadline.Sub(waitNowFn())
		if remaining <= 0 {
			break
		}
		sleepFor := poll
		if sleepFor > remaining {
			sleepFor = remaining
		}
		if !remoteWaitSleep(ctx, sleepFor) {
			return adbErrorAnswer(command, host.Name, startedAt, ctx.Err(), nil)
		}
	}

	missing := make([]string, 0, len(contains)-matchedCount)
	for i, pat := range contains {
		if !matched[i] {
			missing = append(missing, pat)
		}
	}
	elapsed := waitNowFn().Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	nums := map[string]interface{}{
		"attempts":     attempts,
		"linesScanned": scanned,
		"elapsedMs":    elapsed.Milliseconds(),
	}
	data := map[string]interface{}{
		"condition":       "logcat-contains",
		"satisfied":       false,
		"fromStart":       fromStart,
		"all":             matchAll,
		"attempts":        attempts,
		"linesScanned":    scanned,
		"elapsedMs":       elapsed.Milliseconds(),
		"timeoutMs":       timeout.Milliseconds(),
		"missingPatterns": missing,
	}
	if len(matchedPatterns) > 0 {
		data["matchedPatterns"] = matchedPatterns
		data["matchedLines"] = matchedLines
	}
	if lastErr != "" {
		data["lastError"] = lastErr
	}
	if cleared {
		data["cleared"] = true
		nums["cleared"] = 1
	}
	if fm := filter.toDataMap(); fm != nil {
		data["filters"] = fm
	}
	if len(filter.pids) > 0 {
		data["pids"] = filter.pids
	}
	msg := fmt.Sprintf("host %q: timed out after %s waiting for logcat text (%d line(s) scanned, missing: %s)",
		host.Name, formatWaitDuration(elapsed), scanned, strings.Join(missing, ", "))
	if lastErr != "" {
		msg += ": " + lastErr
	}
	ans := newADBMachineAnswer(command, host.Name, startedAt, VerdictNotProven, 2, reasonTimeout, msg, "", nums, data, nil, 0)
	ans.Next = &outcomeNext{
		Retryable:   true,
		AllowOption: "--timeout",
		Hint:        "Increase timeout, pass from-start to search existing buffered lines, or verify the device is emitting the expected logcat output.",
	}
	return ans
}

// --- 2. Android wait (`wait --host <android>` / MCP `wait` with `host`) ---

func adbRefuseUnsupportedWaitArgs(hostName string, args map[string]json.RawMessage) error {
	boolRefusals := []struct {
		key  string
		desc string
	}{
		{"unlocked", "Windows-only exclusive lock detection"},
		{"clear", "wait never runs logcat -c"},
	}
	for _, item := range boolRefusals {
		on, _, err := adbArgBool(args, item.key)
		if err != nil {
			return err
		}
		if on {
			return exitClassf(10, "host %q: --%s is not supported on Android wait (%s)", hostName, item.key, item.desc)
		}
	}
	if raw, ok := args["port"]; ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte(`""`)) {
			return exitClassf(10, "host %q: --port is not supported on Android wait (Windows-only TCP probe)", hostName)
		}
	}
	for _, item := range []struct {
		key  string
		desc string
	}{
		{"while-pid", "Windows-only port owner check"},
		{"listen-pid", "Windows-only listening socket check"},
	} {
		if raw, ok := args[item.key]; ok {
			trimmed := bytes.TrimSpace(raw)
			if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
				return exitClassf(10, "host %q: --%s is not supported on Android wait (%s)", hostName, item.key, item.desc)
			}
		}
	}
	if raw, ok := args["stable"]; ok {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("false")) && !bytes.Equal(trimmed, []byte(`""`)) {
			return exitClassf(10, "host %q: --stable is not supported on Android wait (use --exists or --absent)", hostName)
		}
	}
	return nil
}

func (r *adbRunner) wait(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := waitNowFn()
	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid), nil)
	}
	if err := adbRefuseUnsupportedWaitArgs(host.Name, args); err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}

	timeout, hasTimeout, err := adbArgDuration(args, "timeout")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	if !hasTimeout {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: wait requires timeout (for example \"30s\")", host.Name), nil)
	}
	poll, hasPoll, err := adbArgDuration(args, "poll")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}

	rawPath, hasPath, err := adbArgString(args, "path")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	if hasPath && strings.TrimSpace(rawPath) == "" {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: path cannot be empty", host.Name), nil)
	}
	existsFlag, _, err := adbArgBool(args, "exists")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	absentFlag, _, err := adbArgBool(args, "absent")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	contains, hasContains, err := adbParseLogcatContains(args)
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	fromStart, _, err := adbArgBool(args, "from-start")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	pids, hasPID, err := adbArgIntSlice(args, "pid")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	if hasPID && len(pids) == 0 {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: pid list cannot be empty", host.Name), nil)
	}
	pidAny, _, err := adbArgBool(args, "any")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	allFlag, _, err := adbArgBool(args, "all")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}
	allowMissing, _, err := adbArgBool(args, "allow-missing")
	if err != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, err, nil)
	}

	if pidAny && allFlag {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --any and --all cannot be combined", host.Name), nil)
	}
	if existsFlag && absentFlag {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --exists and --absent cannot be combined", host.Name), nil)
	}
	if fromStart && !hasContains {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --from-start applies only with --contains", host.Name), nil)
	}
	if pidAny && !hasPID {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --any applies only with --pid", host.Name), nil)
	}
	if allowMissing && !hasPID {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --allow-missing applies only with --pid", host.Name), nil)
	}
	if allFlag && !hasPID && !hasContains {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --all applies only with --pid or --contains", host.Name), nil)
	}
	if hasContains {
		if hasPath {
			return adbErrorAnswer("wait", host.Name, startedAt,
				exitClassf(10, "host %q: --contains with a path is not supported on Android wait (omit path to wait on logcat, or use --exists/--absent for a device path)", host.Name), nil)
		}
		if hasPID {
			return adbErrorAnswer("wait", host.Name, startedAt,
				exitClassf(10, "host %q: --contains cannot be combined with --pid on Android wait", host.Name), nil)
		}
		if existsFlag || absentFlag {
			return adbErrorAnswer("wait", host.Name, startedAt,
				exitClassf(10, "host %q: --contains cannot be combined with --exists or --absent on Android wait", host.Name), nil)
		}
		resolved, rerr := adbEnsureHost(ctx, r, host)
		if rerr != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, rerr, nil)
		}
		if !hasPoll {
			poll = defaultADBLogcatWaitPoll
		}
		return r.waitLogcat(ctx, "wait", resolved, startedAt, contains, fromStart, allFlag, timeout, poll, adbLogcatFilter{}, false)
	}

	if hasPath {
		if !existsFlag && !absentFlag {
			return adbErrorAnswer("wait", host.Name, startedAt,
				exitClassf(10, "host %q: Android path wait requires --exists or --absent", host.Name), nil)
		}
	} else if existsFlag {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --exists requires a device path", host.Name), nil)
	} else if hasPID && absentFlag {
		return adbErrorAnswer("wait", host.Name, startedAt,
			exitClassf(10, "host %q: --absent applies to a device path or device offline wait, not --pid", host.Name), nil)
	}

	if !hasPoll {
		poll = defaultRemoteWaitPoll
	}

	// Mode A: device online / absent wait when no path, pid, or contains is given.
	if !hasPath && !hasPID {
		return r.waitADBDeviceState(ctx, host, startedAt, absentFlag, timeout, poll)
	}

	var ap androidPath
	if hasPath {
		var perr error
		ap, perr = parseAndroidPathForHost(host.Name, rawPath)
		if perr != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, perr, nil)
		}
	}
	resolved, rerr := adbEnsureHost(ctx, r, host)
	if rerr != nil {
		return adbErrorAnswer("wait", host.Name, startedAt, rerr, nil)
	}
	return r.waitADBPathAndPID(ctx, resolved, startedAt, hasPath, ap, absentFlag, hasPID, pids, pidAny, allowMissing, timeout, poll)
}

func (r *adbRunner) waitADBDeviceState(ctx context.Context, host remoteHost, startedAt time.Time, absent bool, timeout, poll time.Duration) machineAnswer {
	cond := "host-online"
	if absent {
		cond = "host-absent"
	}
	deadline := startedAt.Add(timeout)
	attempts := 0
	var lastState string
	var lastSerial string
	var lastErr string

	for {
		if ctx.Err() != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, ctx.Err(), nil)
		}
		now := waitNowFn()
		remaining := deadline.Sub(now)
		if attempts > 0 && remaining <= 0 {
			break
		}
		if remaining <= 0 {
			remaining = time.Millisecond
		}
		attemptCtx, cancel := context.WithTimeout(ctx, remaining)
		attempts++
		res, err := r.exec(attemptCtx, []string{"devices"})
		attemptDeadline := errors.Is(attemptCtx.Err(), context.DeadlineExceeded)
		cancel()

		if ctx.Err() != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, ctx.Err(), nil)
		}
		if err != nil {
			if attemptDeadline {
				lastErr = err.Error()
				break
			}
			if isADBErrorKind(err, adbErrNotFound) {
				return adbErrorAnswer("wait", host.Name, startedAt, adbAnnotateHostError(host.Name, err), nil)
			}
			lastErr = err.Error()
		} else if res.ExitCode != 0 {
			detail := strings.TrimSpace(string(res.Stderr))
			if detail == "" {
				detail = strings.TrimSpace(string(res.Stdout))
			}
			lastErr = classifyADBStderrError(host.Serial, res.ExitCode, detail).Error()
		} else {
			devices, _ := parseADBDevices(res.Stdout)
			satisfied, serial, state, statusMsg := evalADBDeviceWait(host.Serial, devices, absent)
			if statusMsg != "" && strings.Contains(statusMsg, "multiple Android devices") {
				return adbErrorAnswer("wait", host.Name, startedAt,
					exitClassf(10, "host %q: %s", host.Name, statusMsg), nil)
			}
			lastSerial = serial
			lastState = state
			if satisfied {
				elapsed := waitNowFn().Sub(startedAt)
				if elapsed < 0 {
					elapsed = 0
				}
				data := map[string]interface{}{
					"condition": cond,
					"satisfied": true,
					"attempts":  attempts,
					"elapsedMs": elapsed.Milliseconds(),
					"timeoutMs": timeout.Milliseconds(),
				}
				if serial != "" {
					data["serial"] = serial
				}
				if state != "" {
					data["state"] = state
				}
				return newADBMachineAnswer("wait", host.Name, startedAt, VerdictDone, 0, "", "", "",
					map[string]interface{}{"attempts": attempts, "elapsedMs": elapsed.Milliseconds()},
					data, nil, 0)
			}
			lastErr = statusMsg
		}

		remaining = deadline.Sub(waitNowFn())
		if remaining <= 0 {
			break
		}
		sleepFor := poll
		if sleepFor > remaining {
			sleepFor = remaining
		}
		if !remoteWaitSleep(ctx, sleepFor) {
			return adbErrorAnswer("wait", host.Name, startedAt, ctx.Err(), nil)
		}
	}

	elapsed := waitNowFn().Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	data := map[string]interface{}{
		"condition": cond,
		"satisfied": false,
		"attempts":  attempts,
		"elapsedMs": elapsed.Milliseconds(),
		"timeoutMs": timeout.Milliseconds(),
	}
	if lastSerial != "" {
		data["serial"] = lastSerial
	}
	if lastState != "" {
		data["state"] = lastState
	}
	if lastErr != "" {
		data["lastError"] = lastErr
	}
	msg := fmt.Sprintf("host %q: timed out after %s waiting for Android device (%s) after %d attempt(s)",
		host.Name, formatWaitDuration(elapsed), cond, attempts)
	if lastErr != "" {
		msg += ": " + lastErr
	}
	ans := newADBMachineAnswer("wait", host.Name, startedAt, VerdictNotProven, 2, reasonTimeout, msg, "",
		map[string]interface{}{"attempts": attempts, "elapsedMs": elapsed.Milliseconds()}, data, nil, 0)
	ans.Next = &outcomeNext{
		Retryable:   true,
		AllowOption: "--timeout",
		Hint:        "Increase timeout or verify USB/Wi-Fi adb connection and authorization with \"adb devices\".",
	}
	return ans
}

func evalADBDeviceWait(targetSerial string, devices []adbDevice, absent bool) (satisfied bool, serial, state, msg string) {
	if targetSerial != "" {
		for _, d := range devices {
			if d.Serial != targetSerial {
				continue
			}
			if !absent {
				if d.State == "device" {
					return true, d.Serial, d.State, ""
				}
				return false, d.Serial, d.State, fmt.Sprintf("Android device %q is in state %q", d.Serial, d.State)
			}
			if d.State == "offline" {
				return true, d.Serial, d.State, ""
			}
			return false, d.Serial, d.State, fmt.Sprintf("Android device %q is still connected (%s)", d.Serial, d.State)
		}
		if absent {
			return true, targetSerial, "absent", ""
		}
		return false, targetSerial, "absent", fmt.Sprintf("Android device %q is not connected", targetSerial)
	}

	if !absent {
		if len(devices) == 0 {
			return false, "", "absent", "no Android device is connected"
		}
		if len(devices) >= 2 {
			return false, "", "", fmt.Sprintf("multiple Android devices are connected (%s); specify \"adb:<serial>\"", formatADBDeviceList(devices))
		}
		if devices[0].State == "device" {
			return true, devices[0].Serial, devices[0].State, ""
		}
		return false, devices[0].Serial, devices[0].State, fmt.Sprintf("Android device %q is in state %q", devices[0].Serial, devices[0].State)
	}
	if len(devices) == 0 {
		return true, "", "absent", ""
	}
	if len(devices) == 1 && devices[0].State == "offline" {
		return true, devices[0].Serial, devices[0].State, ""
	}
	return false, devices[0].Serial, devices[0].State, fmt.Sprintf("Android device(s) still connected: %s", formatADBDeviceList(devices))
}

func parseADBWaitPIDStates(output string) map[int]string {
	out := make(map[int]string)
	for _, raw := range strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		pid, err := strconv.Atoi(fields[0])
		if err != nil || pid <= 0 {
			continue
		}
		out[pid] = strings.ToLower(fields[1])
	}
	return out
}

func (r *adbRunner) waitADBPathAndPID(
	ctx context.Context,
	host remoteHost,
	startedAt time.Time,
	hasPath bool, ap androidPath, pathAbsent bool,
	hasPID bool, pids []int, pidAny, allowMissing bool,
	timeout, poll time.Duration,
) machineAnswer {
	condParts := make([]string, 0, 2)
	if hasPath {
		if pathAbsent {
			condParts = append(condParts, "absent")
		} else {
			condParts = append(condParts, "exists")
		}
	}
	if hasPID {
		if pidAny {
			condParts = append(condParts, "pid-any")
		} else {
			condParts = append(condParts, "pid-exit")
		}
	}
	cond := strings.Join(condParts, "|")

	procRows := make([]adbWaitProcessRow, len(pids))
	for i, pid := range pids {
		procRows[i] = adbWaitProcessRow{PID: pid, Status: adbWaitPIDStatusRunning}
	}

	deadline := startedAt.Add(timeout)
	attempts := 0
	lastSummary := ""

	buildData := func(satisfied bool, matchedCond string, repPID int, elapsed time.Duration) map[string]interface{} {
		data := map[string]interface{}{
			"condition": cond,
			"watchMode": "poll",
			"satisfied": satisfied,
			"attempts":  attempts,
			"elapsedMs": elapsed.Milliseconds(),
			"timeoutMs": timeout.Milliseconds(),
		}
		if hasPath {
			data["path"] = ap.displayPath()
		}
		if hasPID {
			if repPID > 0 {
				data["pid"] = repPID
			} else if len(pids) > 0 {
				data["pid"] = pids[0]
			}
			data["processes"] = procRows
		}
		if matchedCond != "" {
			data["matchedCondition"] = matchedCond
		}
		if lastSummary != "" {
			data["lastState"] = map[string]interface{}{"summary": lastSummary}
		}
		return data
	}

	for {
		if ctx.Err() != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, ctx.Err(), nil)
		}
		now := waitNowFn()
		remaining := deadline.Sub(now)
		if attempts > 0 && remaining <= 0 {
			break
		}
		if remaining <= 0 {
			remaining = time.Millisecond
		}
		attemptCtx, cancel := context.WithTimeout(ctx, remaining)
		attempts++
		var summaries []string
		matchedCond := ""
		repPID := 0
		var fatalErr error
		hitDeadline := false

		if hasPath {
			sr, err := r.statOne(attemptCtx, host, ap)
			if err != nil {
				if errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
					hitDeadline = true
				} else {
					fatalErr = err
				}
			} else if sr.Status == "err" {
				fatalErr = exitClassf(12, "host %q: cannot stat %q: %s", host.Name, ap.displayPath(), sr.Reason)
			} else if pathAbsent {
				if sr.Status == "missing" {
					matchedCond = "absent"
				} else {
					summaries = append(summaries, fmt.Sprintf("%s still exists (%s)", ap.displayPath(), sr.Kind))
				}
			} else {
				if sr.Status == "ok" {
					matchedCond = "exists"
				} else {
					summaries = append(summaries, fmt.Sprintf("%s does not exist", ap.displayPath()))
				}
			}
		}

		if fatalErr == nil && !hitDeadline && matchedCond == "" && hasPID {
			// Poll only PIDs still marked running after the initial check.
			queryPIDs := make([]string, 0, len(procRows))
			for _, row := range procRows {
				if row.Status == adbWaitPIDStatusRunning {
					queryPIDs = append(queryPIDs, strconv.Itoa(row.PID))
				}
			}
			if len(queryPIDs) > 0 {
				res, err := r.runShell(attemptCtx, host.Serial, adbWaitPIDsScript, queryPIDs...)
				if err != nil {
					if errors.Is(attemptCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
						hitDeadline = true
					} else {
						fatalErr = adbAnnotateHostError(host.Name, err)
					}
				} else if res.ExitCode != 0 {
					detail := strings.TrimSpace(string(res.Stderr))
					if detail == "" {
						detail = strings.TrimSpace(string(res.Stdout))
					}
					fatalErr = adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail))
				} else {
					states := parseADBWaitPIDStates(string(res.Stdout))
					var missingInitial []string
					for i := range procRows {
						if procRows[i].Status != adbWaitPIDStatusRunning {
							continue
						}
						st := states[procRows[i].PID]
						if st == adbWaitPIDStateGone || st == adbWaitPIDStateZombie {
							if attempts == 1 {
								procRows[i].Status = adbWaitPIDStatusGoneEarly
								missingInitial = append(missingInitial, strconv.Itoa(procRows[i].PID))
							} else {
								procRows[i].Status = adbWaitPIDStatusExited
							}
						}
					}
					if attempts == 1 && len(missingInitial) > 0 && !allowMissing {
						cancel()
						msg := fmt.Sprintf("host %q: process %s is not running (already exited or does not exist)", host.Name, strings.Join(missingInitial, ", "))
						return adbErrorAnswer("wait", host.Name, startedAt, exitClassf(11, "%s", msg), map[string]interface{}{"processes": procRows})
					}
				}
			}
			if fatalErr == nil && !hitDeadline {
				runningCount := 0
				exitedCount := 0
				for _, row := range procRows {
					if row.Status == adbWaitPIDStatusRunning {
						runningCount++
					} else {
						exitedCount++
						if repPID == 0 {
							repPID = row.PID
						}
					}
				}
				if (pidAny && exitedCount > 0) || (!pidAny && runningCount == 0) {
					matchedCond = "pid-exit"
				} else {
					summaries = append(summaries, fmt.Sprintf("%d process(es) still running", runningCount))
				}
			}
		}
		cancel()

		if len(summaries) > 0 {
			lastSummary = strings.Join(summaries, "; ")
		}
		if ctx.Err() != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, ctx.Err(), nil)
		}
		if fatalErr != nil {
			return adbErrorAnswer("wait", host.Name, startedAt, fatalErr, nil)
		}
		if matchedCond != "" {
			elapsed := waitNowFn().Sub(startedAt)
			if elapsed < 0 {
				elapsed = 0
			}
			data := buildData(true, matchedCond, repPID, elapsed)
			nums := map[string]interface{}{"attempts": attempts, "elapsedMs": elapsed.Milliseconds()}
			return newADBMachineAnswer("wait", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
		}
		if hitDeadline {
			break
		}

		remaining = deadline.Sub(waitNowFn())
		if remaining <= 0 {
			break
		}
		sleepFor := poll
		if sleepFor > remaining {
			sleepFor = remaining
		}
		if !remoteWaitSleep(ctx, sleepFor) {
			return adbErrorAnswer("wait", host.Name, startedAt, ctx.Err(), nil)
		}
	}

	elapsed := waitNowFn().Sub(startedAt)
	if elapsed < 0 {
		elapsed = 0
	}
	if lastSummary == "" {
		lastSummary = "condition not met"
	}
	msg := fmt.Sprintf("host %q: timed out after %s waiting for %s: %s", host.Name, formatWaitDuration(elapsed), cond, lastSummary)
	ans := newADBMachineAnswer("wait", host.Name, startedAt, VerdictNotProven, 2, reasonTimeout, msg, "",
		map[string]interface{}{"attempts": attempts, "elapsedMs": elapsed.Milliseconds()},
		buildData(false, "", 0, elapsed), nil, 0)
	ans.Next = &outcomeNext{
		Retryable:   true,
		AllowOption: "--timeout",
		Hint:        "Increase timeout or retry once the Android device condition is ready.",
	}
	return ans
}
