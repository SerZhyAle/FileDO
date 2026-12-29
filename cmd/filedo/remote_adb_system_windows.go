//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Android system read-only operations over adbRunner (FILEDO-1813):
//
//   - processes:   `query processes --host <android>` / MCP `processes`
//   - deviceInfo:  pathless `info --host <android>` / MCP `file_info`
//
// All answers are standard FileDO machineAnswer envelopes carrying top-level
// "host": "<host.Name>". Nothing ever falls back locally, and the shared adb
// server is never restarted, killed, or reconfigured.

const (
	adbPSFormatMarkerPrefix = "__FD_PS_FMT__:"
	adbThreadFormatPrefix   = "__FD_TH_FMT__:"
	adbDeviceSecPrefix      = "__FD_SEC__:"
	adbSharedPathPrefix     = "__FD_SHARED_PATH__:"
	adbThreadPIDBatchSize   = 200
)

const adbProcessesScript = `
if ps -A -o PID,PPID,UID,USER,RSS,VSZ,S,NAME,ARGS 2>/dev/null; then
  printf '\n__FD_PS_FMT__:toybox_o\n'
else
  ps 2>/dev/null || ps -A 2>/dev/null
  printf '\n__FD_PS_FMT__:legacy\n'
fi
`

const adbThreadsScript = `
if ps -A -T -o PID,TID,S,CMD 2>/dev/null || ps -A -T -o PID,TID,S,NAME 2>/dev/null; then
  printf '\n__FD_TH_FMT__:ps_t\n'
else
  printf '__FD_TH_FMT__:proc_task\n'
  for __pid in "$@"; do
    if [ -d "/proc/$__pid/task" ]; then
      for __tdir in "/proc/$__pid/task"/*; do
        [ -d "$__tdir" ] || continue
        __tid=${__tdir##*/}
        __tname=''
        if [ -r "$__tdir/comm" ]; then
          IFS= read -r __tname < "$__tdir/comm" 2>/dev/null || __tname=''
        fi
        __tstate=''
        if [ -r "$__tdir/stat" ]; then
          IFS= read -r __tstat < "$__tdir/stat" 2>/dev/null || __tstat=''
          __after=${__tstat##*) }
          case "$__after" in
            ?*) __tstate=${__after%% *} ;;
          esac
        fi
        printf '%s\t%s\t%s\t%s\n' "$__pid" "$__tid" "$__tstate" "$__tname"
      done
    fi
  done
fi
`

const adbDeviceFactsScript = `
printf '__FD_SEC__:props\n'
printf 'model=%s\n' "$(getprop ro.product.model 2>/dev/null)"
printf 'manufacturer=%s\n' "$(getprop ro.product.manufacturer 2>/dev/null)"
printf 'device=%s\n' "$(getprop ro.product.device 2>/dev/null)"
printf 'serial=%s\n' "$(getprop ro.serialno 2>/dev/null)"
printf 'androidVersion=%s\n' "$(getprop ro.build.version.release 2>/dev/null)"
printf 'sdkInt=%s\n' "$(getprop ro.build.version.sdk 2>/dev/null)"
printf 'abi=%s\n' "$(getprop ro.product.cpu.abi 2>/dev/null)"
printf '__FD_SEC__:df_data\n'
df -k /data 2>/dev/null || true
printf '__FD_SEC__:df_shared\n'
if [ -d /storage/emulated/0 ]; then
  printf '__FD_SHARED_PATH__:/storage/emulated/0\n'
  df -k /storage/emulated/0 2>/dev/null || true
else
  printf '__FD_SHARED_PATH__:/sdcard\n'
  df -k /sdcard 2>/dev/null || true
fi
printf '__FD_SEC__:battery\n'
dumpsys battery 2>/dev/null || true
printf '__FD_SEC__:wm_size\n'
wm size 2>/dev/null || true
printf '__FD_SEC__:wm_density\n'
wm density 2>/dev/null || true
`

// androidProcess is one parsed row from Android ps output.
type androidProcess struct {
	PID         int                    `json:"pid"`
	Name        string                 `json:"name"`
	PPID        *int                   `json:"ppid,omitempty"`
	UID         *int                   `json:"uid,omitempty"`
	User        string                 `json:"user,omitempty"`
	State       string                 `json:"state,omitempty"`
	RSSBytes    *int64                 `json:"rssBytes,omitempty"`
	VSZBytes    *int64                 `json:"vszBytes,omitempty"`
	CmdLine     string                 `json:"cmdline,omitempty"`
	ThreadCount *int                   `json:"threadCount,omitempty"`
	Threads     []androidProcessThread `json:"threads,omitempty"`
}

type androidProcessThread struct {
	ID    int    `json:"id"`
	State string `json:"state,omitempty"`
	Name  string `json:"name,omitempty"`
}

type parsedAndroidProcess struct {
	pid      int
	ppid     int
	hasPPID  bool
	uid      int
	hasUID   bool
	user     string
	state    string
	rssBytes int64
	hasRSS   bool
	vszBytes int64
	hasVSZ   bool
	name     string
	cmdline  string
}

// adbArgIntSlice parses a JSON positive integer, string integer, or array thereof.
func adbArgIntSlice(args map[string]json.RawMessage, key string) ([]int, bool, error) {
	raw, ok := args[key]
	if !ok {
		return nil, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	parseOne := func(b []byte) (int, error) {
		b = bytes.TrimSpace(b)
		var n int
		if err := json.Unmarshal(b, &n); err != nil {
			var s string
			if serr := json.Unmarshal(b, &s); serr != nil {
				return 0, exitClassf(10, "argument %q must contain positive integer values", key)
			}
			pn, perr := strconv.Atoi(strings.TrimSpace(s))
			if perr != nil {
				return 0, exitClassf(10, "argument %q must contain positive integer values, not %q", key, s)
			}
			n = pn
		}
		if n <= 0 {
			return 0, exitClassf(10, "argument %q values must be positive integers, not %d", key, n)
		}
		return n, nil
	}
	if trimmed[0] == '[' {
		var raws []json.RawMessage
		if err := json.Unmarshal(trimmed, &raws); err != nil {
			return nil, true, exitClassf(10, "argument %q must be a positive integer or array of positive integers", key)
		}
		out := make([]int, 0, len(raws))
		for _, item := range raws {
			n, err := parseOne(item)
			if err != nil {
				return nil, true, err
			}
			out = append(out, n)
		}
		return out, true, nil
	}
	n, err := parseOne(trimmed)
	if err != nil {
		return nil, true, err
	}
	return []int{n}, true, nil
}

// --- 1. processes ---

func (r *adbRunner) processes(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return adbErrorAnswer("query processes", host.Name, startedAt,
			exitClassf(10, "host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid), nil)
	}

	names, _, err := adbArgStringSlice(args, "name")
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
	}
	pids, _, err := adbArgIntSlice(args, "pid")
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
	}
	details, _, err := adbArgBool(args, "details")
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
	}
	threads, _, err := adbArgBool(args, "threads")
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
	}
	modules, _, err := adbArgBool(args, "modules")
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
	}
	if modules {
		return adbErrorAnswer("query processes", host.Name, startedAt,
			exitClassf(10, "host %q: --modules is not supported on Android devices (Windows-only loaded module inspection)", host.Name), nil)
	}

	host, err = adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
	}

	res, err := r.runShell(ctx, host.Serial, adbProcessesScript)
	if err != nil {
		return adbErrorAnswer("query processes", host.Name, startedAt, adbAnnotateHostError(host.Name, err), nil)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		return adbErrorAnswer("query processes", host.Name, startedAt,
			adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail)), nil)
	}

	all := parseAndroidProcesses(string(res.Stdout))
	pidSet := make(map[int]bool, len(pids))
	for _, p := range pids {
		pidSet[p] = true
	}
	lowNames := make([]string, len(names))
	for i, n := range names {
		lowNames[i] = strings.ToLower(n)
	}

	matched := make([]parsedAndroidProcess, 0, len(all))
	matchedPIDs := make([]int, 0, len(all))
	for _, p := range all {
		if len(pidSet) > 0 && !pidSet[p.pid] {
			continue
		}
		if len(lowNames) > 0 {
			lowName := strings.ToLower(p.name)
			lowCmd := strings.ToLower(p.cmdline)
			hit := false
			for _, q := range lowNames {
				if strings.Contains(lowName, q) || strings.Contains(lowCmd, q) {
					hit = true
					break
				}
			}
			if !hit {
				continue
			}
		}
		matched = append(matched, p)
		matchedPIDs = append(matchedPIDs, p.pid)
	}

	var threadsByPID map[int][]androidProcessThread
	if threads && len(matchedPIDs) > 0 {
		threadsByPID, err = r.fetchAndroidThreads(ctx, host, matchedPIDs)
		if err != nil {
			return adbErrorAnswer("query processes", host.Name, startedAt, err, nil)
		}
	}

	items := make([]androidProcess, 0, len(matched))
	for _, p := range matched {
		row := androidProcess{
			PID:  p.pid,
			Name: p.name,
		}
		if details {
			if p.hasPPID {
				v := p.ppid
				row.PPID = &v
			}
			if p.hasUID {
				v := p.uid
				row.UID = &v
			}
			row.User = p.user
			row.State = p.state
			if p.hasRSS {
				v := p.rssBytes
				row.RSSBytes = &v
			}
			if p.hasVSZ {
				v := p.vszBytes
				row.VSZBytes = &v
			}
			row.CmdLine = p.cmdline
		}
		if threads {
			tList := threadsByPID[p.pid]
			if tList == nil {
				tList = []androidProcessThread{}
			}
			cnt := len(tList)
			row.ThreadCount = &cnt
			row.Threads = tList
		}
		items = append(items, row)
	}

	nums := map[string]interface{}{
		"total":   len(all),
		"matched": len(items),
	}
	data := map[string]interface{}{
		"processes": items,
	}
	return newADBMachineAnswer("query processes", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
}

func (r *adbRunner) fetchAndroidThreads(ctx context.Context, host remoteHost, pids []int) (map[int][]androidProcessThread, error) {
	out := make(map[int][]androidProcessThread, len(pids))
	for start := 0; start < len(pids); start += adbThreadPIDBatchSize {
		end := start + adbThreadPIDBatchSize
		if end > len(pids) {
			end = len(pids)
		}
		batch := make([]string, end-start)
		for i, pid := range pids[start:end] {
			batch[i] = strconv.Itoa(pid)
		}
		res, err := r.runShell(ctx, host.Serial, adbThreadsScript, batch...)
		if err != nil {
			return nil, adbAnnotateHostError(host.Name, err)
		}
		if res.ExitCode != 0 {
			detail := strings.TrimSpace(string(res.Stderr))
			if detail == "" {
				detail = strings.TrimSpace(string(res.Stdout))
			}
			return nil, adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail))
		}
		mode, parsed := parseAndroidThreads(string(res.Stdout))
		for pid, rows := range parsed {
			out[pid] = append(out[pid], rows...)
		}
		// ps -T returns all device threads in a single call, so no further batches are needed.
		if mode == "ps_t" {
			break
		}
	}
	return out, nil
}

func splitLeadingFields(line string, maxCols int) (cols []string, rest string) {
	i := 0
	n := len(line)
	for len(cols) < maxCols {
		for i < n && (line[i] == ' ' || line[i] == '\t') {
			i++
		}
		if i >= n {
			break
		}
		start := i
		for i < n && line[i] != ' ' && line[i] != '\t' {
			i++
		}
		cols = append(cols, line[start:i])
	}
	for i < n && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i < n {
		rest = line[i:]
	}
	return cols, rest
}

func parseAndroidProcesses(raw string) []parsedAndroidProcess {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	fmtHint := ""
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, adbPSFormatMarkerPrefix) {
			fmtHint = strings.TrimSpace(strings.TrimPrefix(trimmed, adbPSFormatMarkerPrefix))
			continue
		}
		if trimmed == "" {
			continue
		}
		cleaned = append(cleaned, trimmed)
	}
	if len(cleaned) == 0 {
		return nil
	}

	if fmtHint == "toybox_o" {
		if rows := parseAndroidPSToyboxO(cleaned); len(rows) > 0 {
			return rows
		}
	}
	if headerFields := strings.Fields(strings.ToUpper(cleaned[0])); isToyboxOHeader(headerFields) {
		return parseAndroidPSToyboxO(cleaned)
	}
	return parseAndroidPSLegacy(cleaned)
}

func isToyboxOHeader(fields []string) bool {
	return len(fields) >= 8 &&
		fields[0] == "PID" &&
		fields[1] == "PPID" &&
		fields[2] == "UID" &&
		fields[3] == "USER" &&
		fields[4] == "RSS" &&
		fields[5] == "VSZ" &&
		(fields[6] == "S" || fields[6] == "STAT" || fields[6] == "STATE") &&
		(fields[7] == "NAME" || fields[7] == "COMM" || fields[7] == "COMMAND")
}

func parseAndroidPSToyboxO(lines []string) []parsedAndroidProcess {
	var out []parsedAndroidProcess
	for _, line := range lines {
		cols, rest := splitLeadingFields(line, 8)
		if len(cols) < 8 {
			continue
		}
		if strings.EqualFold(cols[0], "PID") {
			continue
		}
		pid, err := strconv.Atoi(cols[0])
		if err != nil || pid <= 0 {
			continue
		}
		p := parsedAndroidProcess{
			pid:   pid,
			user:  cols[3],
			state: cols[6],
			name:  cols[7],
		}
		if ppid, err := strconv.Atoi(cols[1]); err == nil && ppid >= 0 {
			p.ppid = ppid
			p.hasPPID = true
		}
		if uid, err := strconv.Atoi(cols[2]); err == nil && uid >= 0 {
			p.uid = uid
			p.hasUID = true
		}
		if rss, ok := parseAndroidPSMemBytes(cols[4]); ok {
			p.rssBytes = rss
			p.hasRSS = true
		}
		if vsz, ok := parseAndroidPSMemBytes(cols[5]); ok {
			p.vszBytes = vsz
			p.hasVSZ = true
		}
		if rest != "" {
			p.cmdline = rest
		} else {
			p.cmdline = p.name
		}
		out = append(out, p)
	}
	return out
}

func parseAndroidPSLegacy(lines []string) []parsedAndroidProcess {
	headerIdx := -1
	colMap := map[string]int{}
	headerLen := 0
	for i, line := range lines {
		fields := strings.Fields(strings.ToUpper(line))
		if len(fields) < 3 {
			continue
		}
		m := map[string]int{}
		for j, f := range fields {
			m[f] = j
		}
		_, hasPID := m["PID"]
		_, hasName := m["NAME"]
		_, hasCmd := m["COMMAND"]
		_, hasCmdShort := m["CMD"]
		_, hasArgs := m["ARGS"]
		if hasPID && (hasName || hasCmd || hasCmdShort || hasArgs) {
			headerIdx = i
			colMap = m
			headerLen = len(fields)
			break
		}
	}
	if headerIdx < 0 {
		return nil
	}

	idxOf := func(names ...string) int {
		for _, n := range names {
			if idx, ok := colMap[n]; ok {
				return idx
			}
		}
		return -1
	}

	pidIdx := idxOf("PID")
	ppidIdx := idxOf("PPID")
	uidIdx := idxOf("UID")
	userIdx := idxOf("USER")
	rssIdx := idxOf("RSS")
	vszIdx := idxOf("VSZ", "VSIZE")
	stateIdx := idxOf("S", "STAT", "STATE")
	nameIdx := idxOf("NAME", "COMMAND", "CMD")
	argsIdx := idxOf("ARGS", "CMDLINE")
	if nameIdx < 0 {
		nameIdx = argsIdx
	}

	var out []parsedAndroidProcess
	for _, line := range lines[headerIdx+1:] {
		fields := strings.Fields(line)
		if len(fields) <= pidIdx || len(fields) <= nameIdx {
			continue
		}
		pid, err := strconv.Atoi(fields[pidIdx])
		if err != nil || pid <= 0 {
			continue
		}
		p := parsedAndroidProcess{pid: pid}
		if ppidIdx >= 0 && ppidIdx < len(fields) {
			if ppid, err := strconv.Atoi(fields[ppidIdx]); err == nil && ppid >= 0 {
				p.ppid = ppid
				p.hasPPID = true
			}
		}
		if uidIdx >= 0 && uidIdx < len(fields) {
			if uid, err := strconv.Atoi(fields[uidIdx]); err == nil && uid >= 0 {
				p.uid = uid
				p.hasUID = true
			}
		}
		if userIdx >= 0 && userIdx < len(fields) {
			p.user = fields[userIdx]
		}
		if rssIdx >= 0 && rssIdx < len(fields) {
			if rss, ok := parseAndroidPSMemBytes(fields[rssIdx]); ok {
				p.rssBytes = rss
				p.hasRSS = true
			}
		}
		if vszIdx >= 0 && vszIdx < len(fields) {
			if vsz, ok := parseAndroidPSMemBytes(fields[vszIdx]); ok {
				p.vszBytes = vsz
				p.hasVSZ = true
			}
		}

		// Classic Android toolbox prints an unlabeled state column right before NAME.
		effNameIdx := nameIdx
		if stateIdx >= 0 && stateIdx < len(fields) {
			p.state = fields[stateIdx]
		} else if nameIdx == headerLen-1 && len(fields) > headerLen && isAndroidPSStateToken(fields[nameIdx]) {
			p.state = fields[nameIdx]
			effNameIdx = nameIdx + 1
		}
		if effNameIdx >= len(fields) {
			continue
		}
		p.name = fields[effNameIdx]
		if argsIdx >= 0 && argsIdx < len(fields) && argsIdx != nameIdx {
			p.cmdline = strings.Join(fields[argsIdx:], " ")
		} else if len(fields) > effNameIdx+1 {
			p.cmdline = strings.Join(fields[effNameIdx:], " ")
		} else {
			p.cmdline = p.name
		}
		out = append(out, p)
	}
	return out
}

func isAndroidPSStateToken(tok string) bool {
	if len(tok) != 1 {
		return false
	}
	return strings.ContainsRune("RSDZTWXI", rune(tok[0]))
}

func parseAndroidPSMemBytes(tok string) (int64, bool) {
	tok = strings.TrimSpace(tok)
	if tok == "" || tok == "-" {
		return 0, false
	}
	if v, err := strconv.ParseInt(tok, 10, 64); err == nil && v >= 0 {
		return v * 1024, true
	}
	return parseAndroidSizeTokenBytes(tok)
}

func parseAndroidSizeTokenBytes(tok string) (int64, bool) {
	s := strings.ToUpper(strings.TrimSpace(tok))
	if s == "" {
		return 0, false
	}
	mult := int64(1024)
	switch {
	case strings.HasSuffix(s, "K"):
		mult = 1024
		s = s[:len(s)-1]
	case strings.HasSuffix(s, "M"):
		mult = 1024 * 1024
		s = s[:len(s)-1]
	case strings.HasSuffix(s, "G"):
		mult = 1024 * 1024 * 1024
		s = s[:len(s)-1]
	case strings.HasSuffix(s, "T"):
		mult = 1024 * 1024 * 1024 * 1024
		s = s[:len(s)-1]
	case strings.HasSuffix(s, "B"):
		mult = 1
		s = s[:len(s)-1]
	default:
		return 0, false
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 {
		return int64(f * float64(mult)), true
	}
	return 0, false
}

func parseAndroidThreads(raw string) (string, map[int][]androidProcessThread) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	mode := ""
	cleaned := make([]string, 0, len(lines))
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, adbThreadFormatPrefix) {
			mode = strings.TrimSpace(strings.TrimPrefix(trimmed, adbThreadFormatPrefix))
			continue
		}
		if trimmed == "" {
			continue
		}
		cleaned = append(cleaned, line)
	}

	out := map[int][]androidProcessThread{}
	if mode == "proc_task" {
		for _, line := range cleaned {
			parts := strings.SplitN(line, "\t", 4)
			if len(parts) < 2 {
				continue
			}
			pid, err1 := strconv.Atoi(strings.TrimSpace(parts[0]))
			tid, err2 := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err1 != nil || err2 != nil || pid <= 0 || tid <= 0 {
				continue
			}
			row := androidProcessThread{ID: tid}
			if len(parts) >= 3 {
				row.State = strings.TrimSpace(parts[2])
			}
			if len(parts) >= 4 {
				row.Name = strings.TrimSpace(parts[3])
			}
			out[pid] = append(out[pid], row)
		}
		return mode, out
	}

	// ps -A -T -o PID,TID,S,CMD (or NAME)
	for _, line := range cleaned {
		cols, rest := splitLeadingFields(strings.TrimSpace(line), 3)
		if len(cols) < 2 {
			continue
		}
		if strings.EqualFold(cols[0], "PID") {
			continue
		}
		pid, err1 := strconv.Atoi(cols[0])
		tid, err2 := strconv.Atoi(cols[1])
		if err1 != nil || err2 != nil || pid <= 0 || tid <= 0 {
			continue
		}
		row := androidProcessThread{ID: tid}
		if len(cols) >= 3 {
			row.State = cols[2]
		}
		row.Name = strings.TrimSpace(rest)
		out[pid] = append(out[pid], row)
	}
	if mode == "" {
		mode = "ps_t"
	}
	return mode, out
}

// --- 2. file_info device facts (pathless) ---

func (r *adbRunner) deviceInfo(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return adbErrorAnswer("info", host.Name, startedAt,
			exitClassf(10, "host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid), nil)
	}

	hashAlgo, _, err := adbArgHashAlgo(args, "hash")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	if hashAlgo != "" {
		return adbErrorAnswer("info", host.Name, startedAt,
			exitClassf(10, "host %q: hash is not supported for Android device facts; provide path or paths", host.Name), nil)
	}
	includeText, _, err := adbArgBool(args, "text")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	if includeText {
		return adbErrorAnswer("info", host.Name, startedAt,
			exitClassf(10, "host %q: text is not supported for Android device facts; provide path or paths", host.Name), nil)
	}
	allowMissing, _, err := adbArgBool(args, "allow-missing")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	if !allowMissing {
		if rawAM, ok := args["allow_missing"]; ok {
			allowMissing, _, err = adbArgBool(map[string]json.RawMessage{"allow_missing": rawAM}, "allow_missing")
			if err != nil {
				return adbErrorAnswer("info", host.Name, startedAt, err, nil)
			}
		}
	}
	if allowMissing {
		return adbErrorAnswer("info", host.Name, startedAt,
			exitClassf(10, "host %q: allow-missing is not supported for Android device facts; provide path or paths", host.Name), nil)
	}
	if rawOnly, ok := args["only"]; ok {
		trimmed := bytes.TrimSpace(rawOnly)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			return adbErrorAnswer("info", host.Name, startedAt,
				exitClassf(10, "host %q: --only is not supported for Android device facts; omit --only or provide path or paths", host.Name), nil)
		}
	}

	host, err = adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}

	res, err := r.runShell(ctx, host.Serial, adbDeviceFactsScript)
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, adbAnnotateHostError(host.Name, err), nil)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		return adbErrorAnswer("info", host.Name, startedAt,
			adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail)), nil)
	}

	data := parseAndroidDeviceFacts(string(res.Stdout), host.Serial)
	return newADBMachineAnswer("info", host.Name, startedAt, VerdictDone, 0, "", "", "", nil, data, nil, 0)
}

func parseAndroidDeviceFacts(raw, fallbackSerial string) map[string]interface{} {
	sections := map[string][]string{}
	current := ""
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, adbDeviceSecPrefix) {
			current = strings.TrimSpace(strings.TrimPrefix(trimmed, adbDeviceSecPrefix))
			continue
		}
		if current != "" {
			sections[current] = append(sections[current], line)
		}
	}

	data := map[string]interface{}{
		"kind": "device",
	}
	unverified := map[string]string{}

	props := map[string]string{}
	for _, line := range sections["props"] {
		if k, v, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			props[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	for _, k := range []string{"model", "manufacturer", "device", "androidVersion", "abi"} {
		if v := props[k]; v != "" {
			data[k] = v
		}
	}
	serial := fallbackSerial
	if serial == "" {
		serial = props["serial"]
	}
	if serial != "" {
		data["serial"] = serial
	}
	if sdkStr := props["sdkInt"]; sdkStr != "" {
		if sdk, err := strconv.Atoi(sdkStr); err == nil {
			data["sdkInt"] = sdk
		} else {
			unverified["sdkInt"] = fmt.Sprintf("unparseable sdk value %q", sdkStr)
		}
	}

	storage := map[string]interface{}{}
	if entry, ok := parseAndroidDFEntry(sections["df_data"], "/data"); ok {
		storage["data"] = entry
	} else {
		unverified["storage.data"] = "df -k /data returned no parseable entry"
	}
	sharedPath := "/storage/emulated/0"
	sharedLines := make([]string, 0, len(sections["df_shared"]))
	for _, line := range sections["df_shared"] {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, adbSharedPathPrefix) {
			if p := strings.TrimSpace(strings.TrimPrefix(trimmed, adbSharedPathPrefix)); p != "" {
				sharedPath = p
			}
			continue
		}
		sharedLines = append(sharedLines, line)
	}
	if entry, ok := parseAndroidDFEntry(sharedLines, sharedPath); ok {
		storage["shared"] = entry
	} else {
		unverified["storage.shared"] = fmt.Sprintf("df -k %s returned no parseable entry", sharedPath)
	}
	if len(storage) > 0 {
		data["storage"] = storage
	}

	if battery, ok := parseAndroidBattery(sections["battery"]); ok {
		data["battery"] = battery
	} else {
		unverified["battery"] = "dumpsys battery returned no parseable output"
	}

	screen := parseAndroidScreen(sections["wm_size"], sections["wm_density"])
	if len(screen) > 0 {
		data["screen"] = screen
	} else {
		unverified["screen"] = "wm size/density returned no parseable output"
	}

	if len(unverified) > 0 {
		data["couldNotVerify"] = unverified
	}
	return data
}

func parseAndroidDFEntry(lines []string, targetPath string) (map[string]interface{}, bool) {
	var body [][]string
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if strings.EqualFold(fields[0], "Filesystem") {
			continue
		}
		body = append(body, fields)
	}
	if len(body) == 0 {
		return nil, false
	}
	// Handle wrapped long filesystem lines: line 0 has only the device name, line 1 has numbers.
	var cols []string
	if len(body[0]) == 1 && len(body) >= 2 && len(body[1]) >= 4 {
		cols = append(append([]string{}, body[0]...), body[1]...)
	} else {
		cols = body[0]
	}
	if len(cols) < 4 {
		return nil, false
	}
	parseDFBytes := func(tok string) (int64, bool) {
		if v, err := strconv.ParseInt(tok, 10, 64); err == nil && v >= 0 {
			return v * 1024, true
		}
		return parseAndroidSizeTokenBytes(tok)
	}
	totalBytes, ok1 := parseDFBytes(cols[1])
	usedBytes, ok2 := parseDFBytes(cols[2])
	freeBytes, ok3 := parseDFBytes(cols[3])
	if !ok1 || !ok3 {
		return nil, false
	}
	entry := map[string]interface{}{
		"path":       targetPath,
		"totalBytes": totalBytes,
		"freeBytes":  freeBytes,
	}
	if ok2 {
		entry["usedBytes"] = usedBytes
	}
	if last := cols[len(cols)-1]; strings.HasPrefix(last, "/") {
		entry["mountPoint"] = last
	}
	return entry, true
}

func parseAndroidBattery(lines []string) (map[string]interface{}, bool) {
	out := map[string]interface{}{}
	var plugged []string
	sawPowered := false
	for _, line := range lines {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		val := strings.TrimSpace(v)
		switch key {
		case "level":
			if n, err := strconv.Atoi(val); err == nil {
				out["level"] = n
			}
		case "scale":
			if n, err := strconv.Atoi(val); err == nil && n > 0 {
				out["scale"] = n
			}
		case "status":
			if n, err := strconv.Atoi(val); err == nil {
				out["statusCode"] = n
				out["status"] = androidBatteryStatusName(n)
			} else if val != "" {
				out["status"] = strings.ToLower(val)
			}
		case "health":
			if n, err := strconv.Atoi(val); err == nil {
				out["healthCode"] = n
				out["health"] = androidBatteryHealthName(n)
			} else if val != "" {
				out["health"] = strings.ToLower(val)
			}
		case "temperature":
			if n, err := strconv.Atoi(val); err == nil {
				out["temperatureC"] = float64(n) / 10.0
			}
		case "ac powered":
			sawPowered = true
			if strings.EqualFold(val, "true") {
				plugged = append(plugged, "ac")
			}
		case "usb powered":
			sawPowered = true
			if strings.EqualFold(val, "true") {
				plugged = append(plugged, "usb")
			}
		case "wireless powered":
			sawPowered = true
			if strings.EqualFold(val, "true") {
				plugged = append(plugged, "wireless")
			}
		case "dock powered":
			sawPowered = true
			if strings.EqualFold(val, "true") {
				plugged = append(plugged, "dock")
			}
		}
	}
	if len(out) == 0 && !sawPowered {
		return nil, false
	}
	if sawPowered {
		if len(plugged) == 0 {
			out["plugged"] = "none"
		} else {
			out["plugged"] = strings.Join(plugged, ",")
		}
	}
	return out, true
}

func androidBatteryStatusName(code int) string {
	switch code {
	case 2:
		return "charging"
	case 3:
		return "discharging"
	case 4:
		return "not_charging"
	case 5:
		return "full"
	default:
		return "unknown"
	}
}

func androidBatteryHealthName(code int) string {
	switch code {
	case 2:
		return "good"
	case 3:
		return "overheat"
	case 4:
		return "dead"
	case 5:
		return "over_voltage"
	case 6:
		return "unspecified_failure"
	case 7:
		return "cold"
	default:
		return "unknown"
	}
}

func parseAndroidScreen(sizeLines, densityLines []string) map[string]interface{} {
	out := map[string]interface{}{}
	parseDims := func(raw string) (map[string]int, bool) {
		wStr, hStr, ok := strings.Cut(strings.ToLower(strings.TrimSpace(raw)), "x")
		if !ok {
			return nil, false
		}
		w, err1 := strconv.Atoi(strings.TrimSpace(wStr))
		h, err2 := strconv.Atoi(strings.TrimSpace(hStr))
		if err1 != nil || err2 != nil || w <= 0 || h <= 0 {
			return nil, false
		}
		return map[string]int{"width": w, "height": h}, true
	}
	for _, line := range sizeLines {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "physical size":
			if d, ok := parseDims(v); ok {
				out["physical"] = d
			}
		case "override size":
			if d, ok := parseDims(v); ok {
				out["override"] = d
			}
		}
	}
	for _, line := range densityLines {
		k, v, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		dpi, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil || dpi <= 0 {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(k)) {
		case "physical density":
			out["physicalDensityDpi"] = dpi
		case "override density":
			out["overrideDensityDpi"] = dpi
		}
	}
	return out
}
