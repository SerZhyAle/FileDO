//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"filedo/inspectrule"
)

// Android read-only file operations over child 1's adbRunner (FILEDO-1805):
//
//   - exists:    batched NUL-delimited shell probe per scope (device / run-as pkg)
//   - file_info: facts for path or paths[], optional hash/text/only/allow-missing
//   - list:      binary-clean NUL-delimited walk + Go-side filter/sort/limit/hash/fp1
//   - sizes:     folder tree size summary matching local sizes JSON structure
//   - read_text: stat-first guard + raw exec-out cat -- (or run-as pkg cat --)
//   - checksum:  on-device toybox <algo>sum with transparent Go streaming fallback
//
// All answers are standard FileDO machineAnswer envelopes carrying top-level
// "host": "<host.Name>". Nothing ever falls back locally, and the shared adb
// server is never restarted, killed, or reconfigured.

const (
	adbChecksumBatchSize = 50
	adbChecksumArgBudget = 24 * 1024
)

// dispatchADBReadTool runs one of the Android read-only tools when toolName
// matches. handled is false for any other tool name.
func dispatchADBReadTool(ctx context.Context, r *adbRunner, host remoteHost, toolName string, args map[string]json.RawMessage) (machineAnswer, bool) {
	if r == nil {
		r = &adbRunner{}
	}
	switch toolName {
	case "exists":
		return r.exists(ctx, host, args), true
	case "file_info":
		return r.fileInfo(ctx, host, args), true
	case "list":
		return r.list(ctx, host, args), true
	case "sizes":
		return r.sizes(ctx, host, args), true
	case "read_text":
		return r.readText(ctx, host, args), true
	case "checksum":
		return r.checksum(ctx, host, args), true
	case "processes":
		return r.processes(ctx, host, args), true
	case "wait":
		return r.wait(ctx, host, args), true
	case "android_log":
		return r.logcat(ctx, host, args), true
	default:
		return machineAnswer{}, false
	}
}

// --- Envelope helpers ---

func newADBMachineAnswer(command, hostName string, startedAt time.Time, v Verdict, exitCode int, failureReason, failureMessage, defectReason string, numbers map[string]interface{}, data map[string]interface{}, items []outcomeItem, more int) machineAnswer {
	now := time.Now()
	elapsedMs := now.Sub(startedAt).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	status, reason := machineStatusAndReason(v, exitCode, defectReason, failureReason, len(items) > 0 || more > 0)
	msg := strings.TrimSpace(redactCredentialText(failureMessage))
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       command,
		Host:          hostName,
		Status:        status,
		Verdict:       string(v),
		ExitCode:      exitCode,
		Reason:        reason,
		Message:       msg,
		ElapsedMs:     elapsedMs,
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Numbers:       numbers,
		Next:          deriveDefaultNext(v, exitCode, reason, msg, nil),
		Items:         items,
		MoreItems:     more,
		Data:          data,
	}
}

func adbErrorAnswer(command, hostName string, startedAt time.Time, err error, data map[string]interface{}) machineAnswer {
	if err == nil {
		return newADBMachineAnswer(command, hostName, startedAt, VerdictDone, 0, "", "", "", nil, data, nil, 0)
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return newADBMachineAnswer(command, hostName, startedAt, VerdictStopped, 16, "", err.Error(), "", nil, data, nil, 0)
	}
	code := adbErrorExitCode(err)
	reason := jsonRefusalReason(err)
	if reason == "" {
		if details := failureDetails(err); details != nil {
			if r, ok := details["reason"].(string); ok {
				reason = r
			}
		}
	}
	v := VerdictNotProven
	defectReason := ""
	if errors.Is(err, errDefect) {
		v = VerdictFailed
		code = 1
		if reason != "" {
			defectReason = reason
		}
	}
	return newADBMachineAnswer(command, hostName, startedAt, v, code, reason, err.Error(), defectReason, nil, data, nil, 0)
}

func adbErrorExitCode(err error) int {
	var ae *adbError
	if errors.As(err, &ae) {
		switch ae.Kind {
		case adbErrNotFound:
			return 11
		case adbErrNoDevice, adbErrDeviceNotFound:
			return 11
		case adbErrUnauthorized:
			return 12
		case adbErrOffline, adbErrTransportDrop:
			return 15
		case adbErrMultipleDevices:
			return 10
		}
	}
	return failureExitCode(err)
}

func adbEnsureHost(ctx context.Context, r *adbRunner, host remoteHost) (remoteHost, error) {
	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return remoteHost{}, exitClassf(10, "host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid)
	}
	host.Kind = remoteHostKindAndroid
	if host.Serial != "" {
		if err := validateADBSerial(host.Serial); err != nil {
			return remoteHost{}, exitClassf(10, "invalid Android serial for host %q: %v", host.Name, err)
		}
		return host, nil
	}
	resolved, err := r.resolveDevice(ctx, host)
	if err != nil {
		return remoteHost{}, adbAnnotateHostError(host.Name, err)
	}
	if resolved.Name == "" {
		resolved.Name = host.Name
	}
	return resolved, nil
}

func adbAnnotateHostError(hostName string, err error) error {
	if err == nil || hostName == "" {
		return err
	}
	if strings.Contains(strings.ToLower(err.Error()), strings.ToLower(hostName)) {
		return err
	}
	var ae *adbError
	if errors.As(err, &ae) {
		cp := *ae
		cp.Message = fmt.Sprintf("host %q: %s", hostName, ae.Message)
		return &cp
	}
	return fmt.Errorf("host %q: %w", hostName, err)
}

// --- Path and scope helpers ---

func (ap androidPath) shellTarget() string {
	if ap.IsApp {
		if ap.Path == "" {
			return "."
		}
		return ap.Path
	}
	return ap.Path
}

func (ap androidPath) displayPath() string {
	if ap.IsApp {
		if ap.Path == "" {
			return "run-as:" + ap.RunAs
		}
		return "run-as:" + ap.RunAs + "/" + ap.Path
	}
	return ap.Path
}

func (ap androidPath) joinDisplay(rel string) string {
	if rel == "" {
		return ap.displayPath()
	}
	if ap.IsApp {
		if ap.Path == "" {
			return "run-as:" + ap.RunAs + "/" + rel
		}
		return "run-as:" + ap.RunAs + "/" + ap.Path + "/" + rel
	}
	if ap.Path == "/" {
		return "/" + rel
	}
	return ap.Path + "/" + rel
}

func (ap androidPath) joinChild(rel string) androidPath {
	out := ap
	if rel == "" {
		return out
	}
	if ap.IsApp {
		if ap.Path == "" {
			out.Path = rel
		} else {
			out.Path = path.Clean(ap.Path + "/" + rel)
		}
		out.Raw = out.displayPath()
		return out
	}
	out.Path = path.Clean(ap.Path + "/" + rel)
	out.Raw = out.Path
	return out
}

func (ap androidPath) baseName() string {
	if ap.IsApp {
		if ap.Path == "" {
			return ap.RunAs
		}
		return path.Base(ap.Path)
	}
	return path.Base(ap.Path)
}

func parseAndroidPathForHost(hostName, raw string) (androidPath, error) {
	ap, err := parseAndroidPath(raw)
	if err != nil {
		return androidPath{}, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("host %q: %w", hostName, err),
		}
	}
	return ap, nil
}

// --- Shell and exec-out helpers (with run-as support) ---

func (r *adbRunner) runShellInScope(ctx context.Context, host remoteHost, runAs, script string, args ...string) (adbExecResult, error) {
	if runAs == "" {
		res, err := r.runShell(ctx, host.Serial, script, args...)
		if err != nil {
			return res, adbAnnotateHostError(host.Name, err)
		}
		return res, nil
	}
	if err := validateADBSerial(host.Serial); err != nil {
		return adbExecResult{}, exitClassf(10, "host %q: invalid Android serial %q: %v", host.Name, host.Serial, err)
	}
	if !androidPackageNameRE.MatchString(runAs) {
		return adbExecResult{}, exitClassf(10, "host %q: invalid Android package name %q", host.Name, runAs)
	}

	sentinel := r.sentinel()
	wrapped := fmt.Sprintf("(%s)\n__fd_rc=$?\nprintf '%%s:%%d' %s \"$__fd_rc\"", script, posixShellQuote(sentinel))

	parts := make([]string, 0, 6+len(args))
	parts = append(parts, "run-as", runAs, "sh", "-c", posixShellQuote(wrapped), "_")
	for _, a := range args {
		parts = append(parts, posixShellQuote(a))
	}
	cmdArgs := []string{"-s", host.Serial, "exec-out", strings.Join(parts, " ")}

	res, err := r.exec(ctx, cmdArgs)
	if err != nil {
		return res, adbAnnotateHostError(host.Name, err)
	}

	clean, exitCode, ok := parseADBShellSentinel(res.Stdout, sentinel)
	if ok {
		res.Stdout = clean
		res.ExitCode = exitCode
		return res, nil
	}

	detail := strings.TrimSpace(string(res.Stderr))
	if detail == "" {
		detail = strings.TrimSpace(string(res.Stdout))
	}
	if rerr := classifyADBRunAsError(host.Name, host.Serial, runAs, detail, res.ExitCode); rerr != nil {
		return res, rerr
	}
	if res.ExitCode != 0 || detail != "" {
		classified := classifyADBStderrError(host.Serial, res.ExitCode, detail)
		if classified.Kind == adbErrCommandFailed && res.ExitCode == 0 {
			classified.Kind = adbErrTransportDrop
			classified.Message = fmt.Sprintf("host %q: run-as %q shell ended without exit sentinel (%s)", host.Name, runAs, detail)
		} else {
			classified.Message = fmt.Sprintf("host %q: %s", host.Name, classified.Message)
		}
		return res, classified
	}
	return res, &adbError{
		Kind:    adbErrTransportDrop,
		Serial:  host.Serial,
		Message: fmt.Sprintf("host %q: run-as %q shell ended without exit sentinel", host.Name, runAs),
	}
}

func classifyADBRunAsError(hostName, serial, pkg, detail string, exitCode int) error {
	low := strings.ToLower(detail)
	switch {
	case strings.Contains(low, "is unknown") || strings.Contains(low, "unknown package"):
		return &jsonRefusalError{
			code:   11,
			reason: "target-missing",
			err:    fmt.Errorf("Android app package %q is not installed (unknown package) on host %q (%s): %s", pkg, hostName, serial, detail),
		}
	case strings.Contains(low, "not debuggable"):
		return &jsonRefusalError{
			code:   12,
			reason: "permission",
			err:    fmt.Errorf("Android app package %q is not debuggable on host %q (%s); run-as can read only debuggable builds (%s)", pkg, hostName, serial, detail),
		}
	case strings.Contains(low, "permission denied") ||
		strings.Contains(low, "operation not permitted") ||
		strings.Contains(low, "cannot setegid") ||
		strings.Contains(low, "cannot seteuid") ||
		strings.Contains(low, "not owned by"):
		return &jsonRefusalError{
			code:   12,
			reason: "permission",
			err:    fmt.Errorf("permission denied running run-as for Android app package %q on host %q (%s): %s", pkg, hostName, serial, detail),
		}
	case strings.Contains(low, "run-as:"):
		return exitClassf(12, "run-as failed for Android app package %q on host %q (%s, exit %d): %s", pkg, hostName, serial, exitCode, detail)
	}
	return nil
}

func classifyADBPathReason(hostName, pkg, target, detail string) error {
	low := strings.ToLower(detail)
	if pkg != "" {
		if rerr := classifyADBRunAsError(hostName, "", pkg, detail, 1); rerr != nil {
			return rerr
		}
	}
	switch {
	case strings.Contains(low, "no such file") || strings.Contains(low, "not found"):
		return exitClassf(11, "%q does not exist on host %q", target, hostName)
	case strings.Contains(low, "permission denied") || strings.Contains(low, "operation not permitted"):
		return exitClassf(12, "permission denied accessing %q on host %q: %s", target, hostName, detail)
	default:
		if detail == "" {
			detail = "unreadable"
		}
		return exitClassf(14, "cannot access %q on host %q: %s", target, hostName, detail)
	}
}

func isADBNotExistError(err error) bool {
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	return failureExitCode(err) == 11 && jsonRefusalReason(err) != "network"
}

// execOutCat streams exact raw bytes of ap via binary-clean `adb -s <serial> exec-out cat -- <quoted>`
// (or `exec-out run-as <pkg> cat -- <quoted>`).
func (r *adbRunner) execOutCat(ctx context.Context, host remoteHost, ap androidPath, expectedSize int64) ([]byte, error) {
	if err := validateADBSerial(host.Serial); err != nil {
		return nil, exitClassf(10, "host %q: invalid Android serial %q: %v", host.Name, host.Serial, err)
	}
	var cmdArgs []string
	if ap.IsApp {
		cmdArgs = []string{"-s", host.Serial, "exec-out", "run-as " + ap.RunAs + " cat -- " + posixShellQuote(ap.shellTarget())}
	} else {
		cmdArgs = []string{"-s", host.Serial, "exec-out", "cat -- " + posixShellQuote(ap.shellTarget())}
	}
	res, err := r.exec(ctx, cmdArgs)
	if err != nil {
		return nil, adbAnnotateHostError(host.Name, err)
	}
	stderr := strings.TrimSpace(string(res.Stderr))
	if res.ExitCode != 0 {
		detail := stderr
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		if ap.IsApp {
			if rerr := classifyADBRunAsError(host.Name, host.Serial, ap.RunAs, detail, res.ExitCode); rerr != nil {
				return nil, rerr
			}
		}
		return nil, classifyADBPathReason(host.Name, ap.RunAs, ap.displayPath(), detail)
	}
	if ap.IsApp && (expectedSize < 0 || int64(len(res.Stdout)) != expectedSize) && bytes.HasPrefix(res.Stdout, []byte("run-as: ")) {
		if rerr := classifyADBRunAsError(host.Name, host.Serial, ap.RunAs, strings.TrimSpace(string(res.Stdout)), res.ExitCode); rerr != nil {
			return nil, rerr
		}
	}
	if stderr != "" && expectedSize >= 0 && int64(len(res.Stdout)) != expectedSize {
		if ap.IsApp {
			if rerr := classifyADBRunAsError(host.Name, host.Serial, ap.RunAs, stderr, res.ExitCode); rerr != nil {
				return nil, rerr
			}
		}
		return nil, classifyADBPathReason(host.Name, ap.RunAs, ap.displayPath(), stderr)
	}
	return res.Stdout, nil
}

// --- Shell scripts (NUL-delimited, immune to spaces/quotes/metacharacters/UTF-8) ---

const adbExistsProbeScript = `
__resolve=$1
shift
for __p in "$@"; do
  __final=''
  if [ -L "$__p" ]; then
    if [ "$__resolve" = "1" ]; then
      __final=$(readlink -f -- "$__p" 2>/dev/null) || __final=''
    fi
    if [ -e "$__p" ]; then
      __st=$(stat -L -c '%s %Y %a' -- "$__p" 2>/dev/null) || __st='0 0 0'
    else
      __st=$(stat -c '%s %Y %a' -- "$__p" 2>/dev/null) || __st='0 0 0'
    fi
    printf 'R\0ok\0symlink\0%s\0%s\0\0' "$__st" "$__final"
  elif [ -e "$__p" ]; then
    if [ "$__resolve" = "1" ]; then
      __final=$(readlink -f -- "$__p" 2>/dev/null) || __final=''
    fi
    __st=$(stat -c '%s %Y %a' -- "$__p" 2>/dev/null) || __st='0 0 0'
    if [ -d "$__p" ]; then
      __kind='dir'
    elif [ -f "$__p" ]; then
      __kind='file'
    else
      __kind='other'
    fi
    printf 'R\0ok\0%s\0%s\0%s\0\0' "$__kind" "$__st" "$__final"
  else
    __err=$(stat -c '%s' -- "$__p" 2>&1)
    case "$__err" in
      *"Permission denied"*|*"permission denied"*|*"Operation not permitted"*)
        printf 'R\0err\0unknown\0%s\0\0%s\0' '0 0 0' "$__err"
        ;;
      *)
        printf 'R\0missing\0none\0%s\0\0\0' '0 0 0'
        ;;
    esac
  fi
done
`

const adbWalkProbeScript = `
__root=$1
__maxd=$2
if [ -L "$__root" ] && [ ! -e "$__root" ]; then
  __st=$(stat -c '%s %Y %a' -- "$__root" 2>/dev/null) || __st='0 0 0'
  __tgt=$(readlink -- "$__root" 2>/dev/null) || __tgt=''
  printf 'H\0symlink\0%s\0%s\0' "$__st" "$__tgt"
  exit 0
fi
if [ ! -e "$__root" ]; then
  __err=$(stat -c '%s' -- "$__root" 2>&1)
  case "$__err" in
    *"Permission denied"*|*"permission denied"*|*"Operation not permitted"*)
      printf 'H\0err\0%s\0%s\0' '0 0 0' "$__err"
      ;;
    *)
      printf 'H\0missing\0%s\0not found\0' '0 0 0'
      ;;
  esac
  exit 0
fi
if [ -d "$__root" ]; then
  __st=$(stat -c '%s %Y %a' -- "$__root" 2>/dev/null) || __st='0 0 0'
  __tgt=''
  if [ -L "$__root" ]; then
    __tgt=$(readlink -- "$__root" 2>/dev/null) || __tgt=''
  fi
  printf 'H\0dir\0%s\0%s\0' "$__st" "$__tgt"
  if [ ! -r "$__root" ] || [ ! -x "$__root" ]; then
    printf 'U\0\0Permission denied\0'
    exit 0
  fi
  __walk() {
    local __d="$1"
    local __rel="$2"
    local __dep="$3"
    local __pfx="$__d"
    if [ "$__d" = "/" ]; then __pfx=''; fi
    if [ ! -r "$__d" ] || [ ! -x "$__d" ]; then
      printf 'U\0%s\0Permission denied\0' "$__rel"
      return 0
    fi
    local __e __name __crel __st __tgt
    for __e in "$__pfx"/* "$__pfx"/.[!.]* "$__pfx"/..?*; do
      [ -e "$__e" ] || [ -L "$__e" ] || continue
      __name=${__e##*/}
      if [ -z "$__rel" ]; then __crel=$__name; else __crel=$__rel/$__name; fi
      if [ -L "$__e" ]; then
        __st=$(stat -c '%s %Y %a' -- "$__e" 2>/dev/null) || __st='0 0 0'
        __tgt=$(readlink -- "$__e" 2>/dev/null) || __tgt=''
        printf 'L\0%s\0%s\0%s\0' "$__crel" "$__st" "$__tgt"
      elif [ -d "$__e" ]; then
        __st=$(stat -c '%s %Y %a' -- "$__e" 2>/dev/null) || __st='0 0 0'
        printf 'D\0%s\0%s\0\0' "$__crel" "$__st"
        if [ "$__maxd" -eq 0 ] || [ "$__dep" -lt "$__maxd" ]; then
          __walk "$__e" "$__crel" $((__dep + 1))
        fi
      elif [ -f "$__e" ]; then
        __st=$(stat -c '%s %Y %a' -- "$__e" 2>/dev/null) || __st='0 0 0'
        printf 'F\0%s\0%s\0\0' "$__crel" "$__st"
      else
        __st=$(stat -c '%s %Y %a' -- "$__e" 2>/dev/null) || __st='0 0 0'
        printf 'O\0%s\0%s\0\0' "$__crel" "$__st"
      fi
    done
  }
  __walk "$__root" '' 1
elif [ -f "$__root" ]; then
  __st=$(stat -c '%s %Y %a' -- "$__root" 2>/dev/null) || __st='0 0 0'
  __tgt=''
  if [ -L "$__root" ]; then
    __tgt=$(readlink -- "$__root" 2>/dev/null) || __tgt=''
  fi
  printf 'H\0file\0%s\0%s\0' "$__st" "$__tgt"
else
  __st=$(stat -c '%s %Y %a' -- "$__root" 2>/dev/null) || __st='0 0 0'
  printf 'H\0other\0%s\0\0' "$__st"
fi
`

const adbStatOneScript = `
__p=$1
if [ -L "$__p" ]; then
  __tgt=$(readlink -- "$__p" 2>/dev/null) || __tgt=''
  if [ -e "$__p" ]; then
    __st=$(stat -L -c '%s %Y %a' -- "$__p" 2>/dev/null) || __st='0 0 0'
    if [ -d "$__p" ]; then __k='dir'; elif [ -f "$__p" ]; then __k='file'; else __k='other'; fi
    printf 'S\0ok\0%s\0%s\0%s\0%s\0' "$__k" "$__st" "$__tgt" '1'
  else
    __st=$(stat -c '%s %Y %a' -- "$__p" 2>/dev/null) || __st='0 0 0'
    printf 'S\0ok\0symlink\0%s\0%s\0%s\0' "$__st" "$__tgt" '1'
  fi
elif [ -e "$__p" ]; then
  __st=$(stat -c '%s %Y %a' -- "$__p" 2>/dev/null) || __st='0 0 0'
  if [ -d "$__p" ]; then __k='dir'; elif [ -f "$__p" ]; then __k='file'; else __k='other'; fi
  printf 'S\0ok\0%s\0%s\0\0%s\0' "$__k" "$__st" '0'
else
  __err=$(stat -c '%s' -- "$__p" 2>&1)
  case "$__err" in
    *"Permission denied"*|*"permission denied"*|*"Operation not permitted"*)
      printf 'S\0err\0unknown\0%s\0%s\0%s\0' '0 0 0' "$__err" '0'
      ;;
    *)
      printf 'S\0missing\0none\0%s\0\0%s\0' '0 0 0' '0'
      ;;
  esac
fi
`

func adbChecksumBatchScript(applet string) string {
	return fmt.Sprintf(`
if ! command -v %s >/dev/null 2>&1; then
  printf 'NOAPPLET\0'
  exit 0
fi
for __f in "$@"; do
  __out=$(%s -- "$__f" 2>&1)
  __rc=$?
  if [ "$__rc" -eq 0 ]; then
    __sz=$(stat -c '%%s' -- "$__f" 2>/dev/null) || __sz='-1'
    printf 'OK\0%%s\0%%s\0' "$__sz" "$__out"
  else
    printf 'ERR\0%%s\0' "$__out"
  fi
done
`, applet, applet)
}

func adbStatTripleParse(raw string) (size int64, modAt time.Time, mode uint32) {
	fields := strings.Fields(raw)
	if len(fields) >= 1 {
		if n, err := strconv.ParseInt(fields[0], 10, 64); err == nil && n >= 0 {
			size = n
		}
	}
	if len(fields) >= 2 {
		if sec, err := strconv.ParseInt(fields[1], 10, 64); err == nil && sec > 0 {
			modAt = time.Unix(sec, 0).UTC()
		}
	}
	if len(fields) >= 3 {
		if m, err := strconv.ParseUint(fields[2], 8, 32); err == nil {
			mode = uint32(m)
		}
	}
	return size, modAt, mode
}

func splitNULFields(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	parts := bytes.Split(raw, []byte{0})
	if len(parts) > 0 && len(parts[len(parts)-1]) == 0 {
		parts = parts[:len(parts)-1]
	}
	out := make([]string, len(parts))
	for i, p := range parts {
		out[i] = string(p)
	}
	return out
}

// --- JSON argument parsing helpers ---

func adbArgString(args map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := args[key]
	if !ok {
		return "", false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", true, exitClassf(10, "argument %q must be a string", key)
	}
	return s, true, nil
}

func adbArgStringSlice(args map[string]json.RawMessage, key string) ([]string, bool, error) {
	raw, ok := args[key]
	if !ok {
		return nil, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, false, nil
	}
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, true, exitClassf(10, "argument %q must be a string or array of strings", key)
		}
		return []string{s}, true, nil
	}
	var list []string
	if err := json.Unmarshal(trimmed, &list); err != nil {
		return nil, true, exitClassf(10, "argument %q must be a string or array of strings", key)
	}
	return list, true, nil
}

func adbArgBool(args map[string]json.RawMessage, key string) (bool, bool, error) {
	raw, ok := args[key]
	if !ok {
		return false, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return false, false, nil
	}
	var b bool
	if err := json.Unmarshal(trimmed, &b); err != nil {
		return false, true, exitClassf(10, "argument %q must be a boolean", key)
	}
	return b, true, nil
}

func adbArgInt(args map[string]json.RawMessage, key string) (int, bool, error) {
	raw, ok := args[key]
	if !ok {
		return 0, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false, nil
	}
	var n int
	if err := json.Unmarshal(trimmed, &n); err != nil {
		var s string
		if serr := json.Unmarshal(trimmed, &s); serr != nil {
			return 0, true, exitClassf(10, "argument %q must be an integer", key)
		}
		pn, perr := strconv.Atoi(strings.TrimSpace(s))
		if perr != nil {
			return 0, true, exitClassf(10, "argument %q must be an integer, not %q", key, s)
		}
		n = pn
	}
	return n, true, nil
}

func adbArgSize(args map[string]json.RawMessage, key string) (int64, bool, error) {
	raw, ok := args[key]
	if !ok {
		return 0, false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return 0, false, nil
	}
	var n int64
	if err := json.Unmarshal(trimmed, &n); err == nil {
		return n, true, nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return 0, true, exitClassf(10, "argument %q must be a byte size string or integer", key)
	}
	parsed, err := parseByteSize(s)
	if err != nil {
		return 0, true, err
	}
	return parsed, true, nil
}

func adbArgHashAlgo(args map[string]json.RawMessage, key string) (string, bool, error) {
	raw, ok := args[key]
	if !ok {
		return "", false, nil
	}
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", false, nil
	}
	if bytes.Equal(trimmed, []byte("true")) {
		return "sha256", true, nil
	}
	if bytes.Equal(trimmed, []byte("false")) {
		return "", false, nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err != nil {
		return "", true, exitClassf(10, "argument %q must be a boolean or hash algorithm name", key)
	}
	if strings.TrimSpace(s) == "" {
		return "", false, nil
	}
	algo, err := normalizeHashAlgo(s)
	if err != nil {
		return "", true, err
	}
	return algo, true, nil
}

func adbArgKeyFallback(args map[string]json.RawMessage, primary string, aliases ...string) (json.RawMessage, bool) {
	if v, ok := args[primary]; ok {
		return v, true
	}
	for _, k := range aliases {
		if v, ok := args[k]; ok {
			return v, true
		}
	}
	return nil, false
}

// --- 1. exists ---

type adbExistsItem struct {
	index int
	ap    androidPath
}

func (r *adbRunner) exists(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	host, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("exists", host.Name, startedAt, err, nil)
	}

	rawPaths, hasPaths, err := adbArgStringSlice(args, "paths")
	if err != nil {
		return adbErrorAnswer("exists", host.Name, startedAt, err, nil)
	}
	if !hasPaths || len(rawPaths) == 0 {
		if p, ok, perr := adbArgString(args, "path"); perr != nil {
			return adbErrorAnswer("exists", host.Name, startedAt, perr, nil)
		} else if ok && p != "" {
			rawPaths = []string{p}
		}
	}
	if len(rawPaths) == 0 {
		return adbErrorAnswer("exists", host.Name, startedAt, exitClassf(10, "host %q: exists requires at least one path", host.Name), nil)
	}
	resolve, _, err := adbArgBool(args, "resolve")
	if err != nil {
		return adbErrorAnswer("exists", host.Name, startedAt, err, nil)
	}

	answers := make([]existsAnswer, len(rawPaths))
	groups := map[string][]adbExistsItem{}
	var scopeOrder []string

	for i, raw := range rawPaths {
		ap, perr := parseAndroidPathForHost(host.Name, raw)
		if perr != nil {
			answers[i] = existsAnswer{Path: raw, Kind: "unknown", Reason: perr.Error(), err: perr}
			continue
		}
		answers[i] = existsAnswer{Path: ap.displayPath()}
		scope := ""
		if ap.IsApp {
			scope = ap.RunAs
		}
		if _, exists := groups[scope]; !exists {
			scopeOrder = append(scopeOrder, scope)
		}
		groups[scope] = append(groups[scope], adbExistsItem{index: i, ap: ap})
	}

	resolveArg := "0"
	if resolve {
		resolveArg = "1"
	}

	for _, scope := range scopeOrder {
		items := groups[scope]
		sargs := make([]string, 0, 1+len(items))
		sargs = append(sargs, resolveArg)
		for _, it := range items {
			sargs = append(sargs, it.ap.shellTarget())
		}
		res, serr := r.runShellInScope(ctx, host, scope, adbExistsProbeScript, sargs...)
		if serr != nil {
			for _, it := range items {
				answers[it.index].Kind = "unknown"
				answers[it.index].Reason = serr.Error()
				answers[it.index].err = serr
			}
			continue
		}
		fields := splitNULFields(res.Stdout)
		pos := 0
		for _, it := range items {
			ans := &answers[it.index]
			if pos+6 > len(fields) || fields[pos] != "R" {
				perr := exitClassf(14, "host %q: malformed exists probe response for %q", host.Name, ans.Path)
				ans.Kind, ans.Reason, ans.err = "unknown", perr.Error(), perr
				pos = len(fields)
				continue
			}
			status := fields[pos+1]
			kind := fields[pos+2]
			sz, modAt, _ := adbStatTripleParse(fields[pos+3])
			finalPath := fields[pos+4]
			reason := fields[pos+5]
			pos += 6

			switch status {
			case "ok":
				yes := true
				ans.Exists = &yes
				ans.Kind = kind
				if !modAt.IsZero() {
					ans.ModTime = modAt.Format(time.RFC3339Nano)
				}
				if kind == "file" {
					szCopy := sz
					ans.Size = &szCopy
				}
				if resolve && finalPath != "" {
					ans.Final = finalPath
				}
			case "missing":
				no := false
				ans.Exists = &no
				ans.Kind = "none"
			default:
				perr := classifyADBPathReason(host.Name, scope, ans.Path, reason)
				ans.Kind = "unknown"
				ans.Reason = perr.Error()
				ans.err = perr
			}
		}
	}

	var there, missing, unknown int
	var outItems []outcomeItem
	var more int
	var causes causeKeeper
	var firstReason string
	for i := range answers {
		a := &answers[i]
		switch {
		case a.err != nil:
			unknown++
			if firstReason == "" {
				firstReason = a.Reason
			}
			mergeLockedOutcomeItem(&outItems, &more, outcomeItem{
				Kind:   "unreadable",
				Path:   redactCredentialText(a.Path),
				Reason: redactCredentialText(a.Reason),
			})
			causes.keep(a.err)
		case a.Exists != nil && *a.Exists:
			there++
		default:
			missing++
		}
	}

	v := VerdictDone
	exitCode := 0
	var failureReason, failureMessage string
	if unknown > 0 {
		v = VerdictNotProven
		msg := fmt.Sprintf("exists incomplete on host %q: %d path(s) could not be checked", host.Name, unknown)
		if firstReason != "" {
			msg += ": " + firstReason
		}
		err := causes.classify(errors.New(msg))
		exitCode = adbErrorExitCode(err)
		failureReason = jsonRefusalReason(err)
		failureMessage = err.Error()
	}
	return newADBMachineAnswer("exists", host.Name, startedAt, v, exitCode, failureReason, failureMessage, "",
		map[string]interface{}{
			"existingPaths": there,
			"missingPaths":  missing,
			"unknownPaths":  unknown,
		},
		map[string]interface{}{
			"paths":    answers,
			"allExist": there == len(rawPaths),
		},
		outItems, more)
}

// --- Shared walk parser ---

type adbWalkHeader struct {
	Kind   string // "dir", "file", "symlink", "other", "missing", "err"
	Size   int64
	ModAt  time.Time
	Mode   uint32
	Detail string // symlink target or error message
}

type adbWalkEntry struct {
	Kind   string // "file", "dir", "symlink", "other"
	Rel    string
	Size   int64
	ModAt  time.Time
	Mode   uint32
	Target string
}

type adbWalkUnreadable struct {
	Rel    string
	Reason string
}

type adbWalkResult struct {
	Header     adbWalkHeader
	Entries    []adbWalkEntry
	Unreadable []adbWalkUnreadable
}

func (r *adbRunner) walkScope(ctx context.Context, host remoteHost, ap androidPath, maxDepth int) (adbWalkResult, error) {
	res, err := r.runShellInScope(ctx, host, ap.RunAs, adbWalkProbeScript, ap.shellTarget(), strconv.Itoa(maxDepth))
	if err != nil {
		return adbWalkResult{}, err
	}
	fields := splitNULFields(res.Stdout)
	if len(fields) < 4 || fields[0] != "H" {
		return adbWalkResult{}, exitClassf(14, "host %q: malformed walk response for %q", host.Name, ap.displayPath())
	}
	sz, modAt, mode := adbStatTripleParse(fields[2])
	out := adbWalkResult{
		Header: adbWalkHeader{
			Kind:   fields[1],
			Size:   sz,
			ModAt:  modAt,
			Mode:   mode,
			Detail: fields[3],
		},
	}
	for pos := 4; pos < len(fields); {
		tag := fields[pos]
		switch tag {
		case "U":
			if pos+3 > len(fields) {
				return adbWalkResult{}, exitClassf(14, "host %q: truncated unreadable entry in walk of %q", host.Name, ap.displayPath())
			}
			out.Unreadable = append(out.Unreadable, adbWalkUnreadable{Rel: fields[pos+1], Reason: fields[pos+2]})
			pos += 3
		case "F", "D", "L", "O":
			if pos+4 > len(fields) {
				return adbWalkResult{}, exitClassf(14, "host %q: truncated entry in walk of %q", host.Name, ap.displayPath())
			}
			esz, emod, emode := adbStatTripleParse(fields[pos+2])
			kind := "other"
			switch tag {
			case "F":
				kind = "file"
			case "D":
				kind = "dir"
			case "L":
				kind = "symlink"
			}
			out.Entries = append(out.Entries, adbWalkEntry{
				Kind:   kind,
				Rel:    fields[pos+1],
				Size:   esz,
				ModAt:  emod,
				Mode:   emode,
				Target: fields[pos+3],
			})
			pos += 4
		default:
			return adbWalkResult{}, exitClassf(14, "host %q: unexpected walk record tag %q for %q", host.Name, tag, ap.displayPath())
		}
	}
	return out, nil
}

type adbStatResult struct {
	Status string // "ok", "missing", "err"
	Kind   string // "file", "dir", "symlink", "other", "none", "unknown"
	Size   int64
	ModAt  time.Time
	Mode   uint32
	Target string
	IsLink bool
	Reason string
}

func (r *adbRunner) statOne(ctx context.Context, host remoteHost, ap androidPath) (adbStatResult, error) {
	res, err := r.runShellInScope(ctx, host, ap.RunAs, adbStatOneScript, ap.shellTarget())
	if err != nil {
		return adbStatResult{}, err
	}
	fields := splitNULFields(res.Stdout)
	if len(fields) < 6 || fields[0] != "S" {
		return adbStatResult{}, exitClassf(14, "host %q: malformed stat response for %q", host.Name, ap.displayPath())
	}
	sz, modAt, mode := adbStatTripleParse(fields[3])
	sr := adbStatResult{
		Status: fields[1],
		Kind:   fields[2],
		Size:   sz,
		ModAt:  modAt,
		Mode:   mode,
		IsLink: fields[5] == "1",
	}
	if sr.Status == "err" {
		sr.Reason = fields[4]
	} else {
		sr.Target = fields[4]
	}
	return sr, nil
}

func adbEntryDepth(rel string) int {
	if rel == "" {
		return 0
	}
	return strings.Count(rel, "/") + 1
}

// --- 2. file_info ---

func (r *adbRunner) fileInfo(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	singlePath, hasPath, err := adbArgString(args, "path")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	manyPaths, hasPaths, err := adbArgStringSlice(args, "paths")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	if hasPath && hasPaths {
		return adbErrorAnswer("info", host.Name, startedAt, exitClassf(10, "host %q: file_info takes path or paths, not both", host.Name), nil)
	}
	if !hasPath && !hasPaths {
		return r.deviceInfo(ctx, host, args)
	}

	host, err = adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	var rawPaths []string
	if hasPaths {
		rawPaths = manyPaths
	} else if hasPath && singlePath != "" {
		rawPaths = []string{singlePath}
	}
	if len(rawPaths) == 0 {
		return adbErrorAnswer("info", host.Name, startedAt, exitClassf(10, "host %q: file_info requires path or paths", host.Name), nil)
	}

	hashAlgo, _, err := adbArgHashAlgo(args, "hash")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	includeText, _, err := adbArgBool(args, "text")
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	allowMissing, _, err := adbArgBool(args, "allow-missing")
	if err != nil {
		if rawAM, ok := args["allow_missing"]; ok {
			allowMissing, _, err = adbArgBool(map[string]json.RawMessage{"allow_missing": rawAM}, "allow_missing")
		}
		if err != nil {
			return adbErrorAnswer("info", host.Name, startedAt, err, nil)
		}
	} else if !allowMissing {
		if rawAM, ok := args["allow_missing"]; ok {
			allowMissing, _, err = adbArgBool(map[string]json.RawMessage{"allow_missing": rawAM}, "allow_missing")
			if err != nil {
				return adbErrorAnswer("info", host.Name, startedAt, err, nil)
			}
		}
	}

	onlySet, err := parseADBInfoOnly(args["only"])
	if err != nil {
		return adbErrorAnswer("info", host.Name, startedAt, err, nil)
	}
	if onlySet != nil {
		if onlySet["checksum"] && hashAlgo == "" {
			return adbErrorAnswer("info", host.Name, startedAt, exitClassf(10, "host %q: --only checksum needs hash", host.Name), nil)
		}
		if onlySet["text"] && !includeText {
			return adbErrorAnswer("info", host.Name, startedAt, exitClassf(10, "host %q: --only text needs text", host.Name), nil)
		}
		if hashAlgo != "" {
			onlySet["checksum"] = true
		}
		if includeText {
			onlySet["text"] = true
		}
	}

	wants := func(k string) bool { return onlySet == nil || onlySet[k] }
	batchMode := hasPaths || len(rawPaths) > 1 || onlySet != nil || allowMissing

	rows := make([]map[string]interface{}, 0, len(rawPaths))
	var readCount, missingCount, failedCount int
	var firstErr error
	for _, raw := range rawPaths {
		row, rerr := r.fileInfoOne(ctx, host, raw, hashAlgo, includeText, wants)
		switch {
		case isADBNotExistError(rerr):
			missingCount++
			row = map[string]interface{}{"path": raw, "exists": false, "status": "missing"}
			if ap, perr := parseAndroidPath(raw); perr == nil {
				row["path"] = ap.displayPath()
			}
			if !allowMissing && firstErr == nil {
				firstErr = rerr
			}
		case rerr != nil:
			failedCount++
			row = map[string]interface{}{
				"path":     raw,
				"status":   "failed",
				"error":    redactCredentialText(rerr.Error()),
				"exitCode": adbErrorExitCode(rerr),
			}
			if firstErr == nil {
				firstErr = rerr
			}
		default:
			readCount++
		}
		rows = append(rows, row)
	}

	if !batchMode {
		row := rows[0]
		if firstErr != nil {
			return adbErrorAnswer("info", host.Name, startedAt, firstErr, nil)
		}
		nums := map[string]interface{}{}
		if sz, ok := row["sizeBytes"].(int64); ok {
			nums["sizeBytes"] = sz
		}
		return newADBMachineAnswer("info", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, row, nil, 0)
	}

	nums := map[string]interface{}{
		"items":        len(rawPaths),
		"itemsRead":    readCount,
		"itemsMissing": missingCount,
		"itemsFailed":  failedCount,
	}
	data := map[string]interface{}{"items": rows}
	if firstErr == nil {
		return newADBMachineAnswer("info", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
	}
	notRead := failedCount
	if !allowMissing {
		notRead += missingCount
	}
	aggErr := &jsonRefusalError{
		code:   adbErrorExitCode(firstErr),
		reason: jsonRefusalReason(firstErr),
		err:    fmt.Errorf("info on host %q: %d of %d items were not read; first: %w", host.Name, notRead, len(rawPaths), firstErr),
	}
	return adbErrorAnswer("info", host.Name, startedAt, aggErr, data)
}

func parseADBInfoOnly(raw json.RawMessage) (map[string]bool, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var parts []string
	if trimmed[0] == '"' {
		var s string
		if err := json.Unmarshal(trimmed, &s); err != nil {
			return nil, exitClassf(10, "only must be a comma-separated string or array of field names")
		}
		parts = strings.Split(s, ",")
	} else {
		var list []string
		if err := json.Unmarshal(trimmed, &list); err != nil {
			return nil, exitClassf(10, "only must be a comma-separated string or array of field names")
		}
		for _, item := range list {
			parts = append(parts, strings.Split(item, ",")...)
		}
	}
	allowed := append(slices.Clone(infoFields), "kind", "exists")
	var out map[string]bool
	for _, name := range parts {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		switch strings.ToLower(name) {
		case "size":
			name = "sizeBytes"
		case "hash":
			name = "checksum"
		}
		at := slices.IndexFunc(allowed, func(f string) bool { return strings.EqualFold(f, name) })
		if at < 0 {
			return nil, exitClassf(10, "--only does not know the field %q; fields: size, %s", name, strings.Join(allowed, ", "))
		}
		if out == nil {
			out = map[string]bool{}
		}
		out[allowed[at]] = true
	}
	if len(out) == 0 {
		return nil, exitClassf(10, "--only needs a list of fields, such as size,modTime")
	}
	return out, nil
}

func (r *adbRunner) fileInfoOne(ctx context.Context, host remoteHost, raw, hashAlgo string, includeText bool, wants func(string) bool) (map[string]interface{}, error) {
	ap, err := parseAndroidPathForHost(host.Name, raw)
	if err != nil {
		return nil, err
	}
	sr, err := r.statOne(ctx, host, ap)
	if err != nil {
		return nil, err
	}
	disp := ap.displayPath()
	switch sr.Status {
	case "missing":
		return nil, exitClassf(11, "%q does not exist on host %q", disp, host.Name)
	case "err":
		return nil, classifyADBPathReason(host.Name, ap.RunAs, disp, sr.Reason)
	}

	isRegular := sr.Kind == "file"
	if !isRegular && (hashAlgo != "" || includeText) {
		return nil, exitClassf(10, "host %q: --hash and --text are only supported for file info (%q is %s)", host.Name, disp, sr.Kind)
	}

	data := map[string]interface{}{
		"path":   disp,
		"exists": true,
	}
	if !sr.ModAt.IsZero() {
		data["modTime"] = sr.ModAt.Format(time.RFC3339Nano)
	}
	if sr.IsLink {
		data["isLink"] = true
		data["linkKind"] = "symlink"
		if sr.Target != "" {
			data["linkTarget"] = sr.Target
		}
	}

	switch sr.Kind {
	case "dir":
		data["type"] = "folder"
		data["kind"] = "dir"
		if wants("sizeBytes") || wants("fileCount") || wants("folderCount") || wants("fullScan") || wants("accessErrors") || wants("canRead") {
			wres, werr := r.walkScope(ctx, host, ap, 0)
			if werr != nil {
				return nil, werr
			}
			var totalBytes, fileCount, folderCount int64
			for _, e := range wres.Entries {
				switch e.Kind {
				case "file":
					totalBytes += e.Size
					fileCount++
				case "dir":
					folderCount++
				}
			}
			data["sizeBytes"] = totalBytes
			data["fileCount"] = fileCount
			data["folderCount"] = folderCount
			data["fullScan"] = len(wres.Unreadable) == 0
			data["accessErrors"] = len(wres.Unreadable)
			data["canRead"] = wres.Header.Kind == "dir" && len(wres.Unreadable) == 0
		}
	case "symlink":
		data["type"] = "symlink"
		data["kind"] = "symlink"
	case "file":
		base := ap.baseName()
		ext := strings.ToLower(path.Ext(base))
		data["type"] = "file"
		if sr.IsLink {
			data["kind"] = "symlink"
		} else {
			data["kind"] = "file"
		}
		data["sizeBytes"] = sr.Size
		data["extension"] = ext
		data["isExecutable"] = (sr.Mode&0o111) != 0 || isExecutableFile(ext)
		data["isHidden"] = strings.HasPrefix(base, ".")
		data["isReadOnly"] = (sr.Mode & 0o222) == 0
		if mime := windowsBuiltinMimeTypes[ext]; mime != "" {
			data["mimeType"] = mime
		}
		if hashAlgo != "" {
			digest, nbytes, herr := r.hashSingleFile(ctx, host, ap, hashAlgo, sr.Size)
			if herr != nil {
				return nil, herr
			}
			data["checksum"] = &FileChecksumInfo{
				Algorithm: hashAlgo,
				Value:     digest,
				SizeBytes: nbytes,
			}
		}
		if includeText {
			if sr.Size > hardReadTextMaxBytes {
				return nil, &jsonRefusalError{
					code:   10,
					reason: reasonFileTooLarge,
					err:    fmt.Errorf("host %q: file %q size %s exceeds text probe limit %s", host.Name, disp, formatBytesInt64(sr.Size), formatBytesInt64(hardReadTextMaxBytes)),
				}
			}
			rawBytes, cerr := r.execOutCat(ctx, host, ap, sr.Size)
			if cerr != nil {
				return nil, cerr
			}
			analysis, _, aerr := analyzeTextBytes(disp, rawBytes, "")
			if aerr != nil {
				return nil, aerr
			}
			data["text"] = &analysis
		}
	default:
		data["type"] = "other"
		data["kind"] = "other"
		data["sizeBytes"] = sr.Size
	}

	row := map[string]interface{}{"path": disp, "exists": true, "status": "ok"}
	for key, val := range data {
		if key != "path" && wants(key) {
			row[key] = val
		}
	}
	return row, nil
}

// --- 3. list ---

func (r *adbRunner) list(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	host, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("list", host.Name, startedAt, err, nil)
	}

	o, isMany, err := parseADBListArgs(args, time.Now())
	if err != nil {
		return adbErrorAnswer("list", host.Name, startedAt, adbAnnotateHostError(host.Name, err), nil)
	}

	if !isMany {
		ap, perr := parseAndroidPathForHost(host.Name, o.target)
		if perr != nil {
			return adbErrorAnswer("list", host.Name, startedAt, perr, nil)
		}
		res, werr := r.gatherADBListOne(ctx, host, o, ap)
		if werr != nil {
			return adbErrorAnswer("list", host.Name, startedAt, werr, nil)
		}
		return r.finalizeADBList(ctx, host, o, ap.displayPath(), []string{ap.displayPath()}, nil, res, startedAt)
	}

	all := &listResult{skippedLinks: new(int64)}
	rootData := make([]map[string]interface{}, 0, len(o.targets))
	rootPaths := make([]string, 0, len(o.targets))
	for _, rawRoot := range o.targets {
		ap, perr := parseAndroidPathForHost(host.Name, rawRoot)
		if perr != nil {
			rootData = append(rootData, map[string]interface{}{
				"path":       rawRoot,
				"status":     "unreadable",
				"reason":     perr.Error(),
				"reasonCode": errorReasonToken(perr),
			})
			all.unreadable = append(all.unreadable, rawUnreadable{path: rawRoot, err: perr})
			all.rootUnreadable = true
			rootPaths = append(rootPaths, rawRoot)
			continue
		}
		disp := ap.displayPath()
		rootPaths = append(rootPaths, disp)
		oneRes, oneErr := r.gatherADBListOne(ctx, host, o, ap)
		if oneErr != nil {
			status := "unreadable"
			if isADBNotExistError(oneErr) {
				status = "missing"
			} else if failureExitCode(oneErr) == 10 {
				status = "not-a-folder"
			}
			rootData = append(rootData, map[string]interface{}{
				"path":       disp,
				"status":     status,
				"reason":     oneErr.Error(),
				"reasonCode": errorReasonToken(oneErr),
			})
			all.unreadable = append(all.unreadable, rawUnreadable{path: disp, err: oneErr})
			all.rootUnreadable = true
			continue
		}
		rootData = append(rootData, map[string]interface{}{
			"path":         disp,
			"status":       "listed",
			"matchedFiles": oneRes.matchedCount,
			"matchedBytes": oneRes.matchedBytes,
		})
		all.matchedCount += oneRes.matchedCount
		all.matchedBytes += oneRes.matchedBytes
		all.scannedFiles += oneRes.scannedFiles
		all.scannedFolders += oneRes.scannedFolders
		if oneRes.rootUnreadable {
			all.rootUnreadable = true
		}
		if oneRes.skippedLinks != nil && all.skippedLinks != nil {
			*all.skippedLinks += *oneRes.skippedLinks
		}
		for _, u := range oneRes.unreadable {
			up := u.path
			if up != disp {
				up = ap.joinDisplay(up)
			}
			all.unreadable = append(all.unreadable, rawUnreadable{path: up, err: u.err})
		}
		sort.Slice(oneRes.shown, func(i, j int) bool {
			return inspectrule.Less(oneRes.shown[i], oneRes.shown[j], o.sortBy, o.desc)
		})
		for _, e := range oneRes.shown {
			e.Root = disp
			all.shown = append(all.shown, e)
		}
	}
	if o.sortBy != "name" {
		sort.SliceStable(all.shown, func(i, j int) bool {
			return inspectrule.Less(all.shown[i], all.shown[j], o.sortBy, o.desc)
		})
	}
	if !o.fingerprint && o.limit > 0 && len(all.shown) > o.limit {
		all.shown = all.shown[:o.limit]
	}
	return r.finalizeADBList(ctx, host, o, "", rootPaths, rootData, all, startedAt)
}

func parseADBListArgs(args map[string]json.RawMessage, now time.Time) (*listOpts, bool, error) {
	o := &listOpts{sortBy: "name", kind: "file"}
	singlePath, hasPath, err := adbArgString(args, "path")
	if err != nil {
		return nil, false, err
	}
	manyPaths, hasPaths, err := adbArgStringSlice(args, "paths")
	if err != nil {
		return nil, false, err
	}
	if hasPath && hasPaths {
		return nil, false, exitClassf(10, "list takes path or paths, not both")
	}
	if hasPaths {
		if len(manyPaths) == 0 {
			return nil, false, exitClassf(10, "list requires at least one path")
		}
		o.target = manyPaths[0]
		o.targets = manyPaths
	} else if hasPath && singlePath != "" {
		o.target = singlePath
	} else {
		return nil, false, exitClassf(10, "list requires path or paths")
	}

	if names, ok, nerr := adbArgStringSlice(args, "name"); nerr != nil {
		return nil, false, nerr
	} else if ok {
		for _, v := range names {
			if strings.TrimSpace(v) == "" {
				return nil, false, exitClassf(10, "name pattern cannot be empty")
			}
			patterns, perr := parseNameGlob("name", v)
			if perr != nil {
				return nil, false, perr
			}
			o.names = append(o.names, patterns...)
		}
	}
	if newer, ok, nerr := adbArgString(args, "newer"); nerr != nil {
		return nil, false, nerr
	} else if ok && strings.TrimSpace(newer) != "" {
		t, terr := parseAgeOrTime(newer, now)
		if terr != nil {
			return nil, false, terr
		}
		o.hasNewer, o.newerCut = true, t
	}
	if older, ok, nerr := adbArgString(args, "older"); nerr != nil {
		return nil, false, nerr
	} else if ok && strings.TrimSpace(older) != "" {
		t, terr := parseAgeOrTime(older, now)
		if terr != nil {
			return nil, false, terr
		}
		o.hasOlder, o.olderCut = true, t
	}
	if minSz, ok, serr := adbArgSize(args, "min-size"); serr != nil {
		return nil, false, serr
	} else if ok {
		o.hasMinSize, o.minSize = true, minSz
	}
	if maxSz, ok, serr := adbArgSize(args, "max-size"); serr != nil {
		return nil, false, serr
	} else if ok {
		o.hasMaxSize, o.maxSize = true, maxSz
	}
	if o.hasMinSize && o.hasMaxSize && o.minSize > o.maxSize {
		return nil, false, exitClassf(10, "--min-size (%d B) cannot be larger than --max-size (%d B)", o.minSize, o.maxSize)
	}
	if kind, ok, kerr := adbArgString(args, "type"); kerr != nil {
		return nil, false, kerr
	} else if ok && strings.TrimSpace(kind) != "" {
		switch strings.ToLower(strings.TrimSpace(kind)) {
		case "file", "files", "f":
			o.kind = "file"
		case "dir", "dirs", "folder", "folders", "d":
			o.kind = "dir"
		case "all", "any":
			o.kind = "all"
		default:
			return nil, false, exitClassf(10, "unknown type value %q (use file, dir, or all)", kind)
		}
	}
	if depth, ok, derr := adbArgInt(args, "depth"); derr != nil {
		return nil, false, derr
	} else if ok {
		if depth < 0 {
			return nil, false, exitClassf(10, "depth expects a non-negative integer, not %d", depth)
		}
		o.maxDepth = depth
	}
	sortSet := false
	if sortBy, ok, serr := adbArgString(args, "sort"); serr != nil {
		return nil, false, serr
	} else if ok && strings.TrimSpace(sortBy) != "" {
		switch strings.ToLower(strings.TrimSpace(sortBy)) {
		case "name", "path":
			o.sortBy = "name"
		case "size", "bytes":
			o.sortBy = "size"
		case "mtime", "time", "date", "age", "modified":
			o.sortBy = "mtime"
		default:
			return nil, false, exitClassf(10, "unknown sort value %q (use name, size, or mtime)", sortBy)
		}
		sortSet = true
	}
	asc, hasAsc, err := adbArgBool(args, "asc")
	if err != nil {
		return nil, false, err
	}
	desc, hasDesc, err := adbArgBool(args, "desc")
	if err != nil {
		return nil, false, err
	}
	if hasAsc && asc && hasDesc && desc {
		return nil, false, exitClassf(10, "cannot combine asc and desc")
	}
	if hasDesc && desc {
		o.desc = true
	} else if hasAsc && asc {
		o.desc = false
	} else if sortSet {
		o.desc = (o.sortBy == "size" || o.sortBy == "mtime")
	}
	if limit, ok, lerr := adbArgInt(args, "limit"); lerr != nil {
		return nil, false, lerr
	} else if ok {
		if limit < 0 {
			return nil, false, exitClassf(10, "limit expects a non-negative integer, not %d", limit)
		}
		o.limit = limit
	}
	if links, _, lerr := adbArgBool(args, "links"); lerr != nil {
		return nil, false, lerr
	} else {
		o.links = links
	}
	if nh, _, herr := adbArgBool(args, "exclude-hidden"); herr != nil {
		return nil, false, herr
	} else {
		o.noHidden = nh
	}
	if so, _, serr := adbArgBool(args, "summary-only"); serr != nil {
		return nil, false, serr
	} else if so {
		o.summaryOnly = true
	} else if rawSO, ok := args["summary_only"]; ok {
		if so2, _, serr2 := adbArgBool(map[string]json.RawMessage{"summary_only": rawSO}, "summary_only"); serr2 != nil {
			return nil, false, serr2
		} else {
			o.summaryOnly = so2
		}
	}
	if hashAlgo, _, herr := adbArgHashAlgo(args, "hash"); herr != nil {
		return nil, false, herr
	} else {
		o.hashAlgo = hashAlgo
	}
	if fp, _, ferr := adbArgBool(args, "fingerprint"); ferr != nil {
		return nil, false, ferr
	} else {
		o.fingerprint = fp
	}
	if o.hashAlgo != "" && o.summaryOnly && !o.fingerprint {
		return nil, false, exitClassf(10, "--hash puts a checksum on each file row; it cannot be combined with --summary-only")
	}
	for _, spec := range []struct {
		key string
		add func(f *copyExcludeFilter, flag, raw string) error
	}{
		{"exclude-dir", func(f *copyExcludeFilter, flag, raw string) error { return f.addDir(flag, raw) }},
		{"exclude-file", func(f *copyExcludeFilter, flag, raw string) error { return f.addFile(flag, raw) }},
		{"keep-dir", func(f *copyExcludeFilter, flag, raw string) error { return f.addKeepDir(flag, raw) }},
		{"exclude-path", func(f *copyExcludeFilter, flag, raw string) error { return f.addPath(flag, raw) }},
	} {
		vals, ok, verr := adbArgStringSlice(args, spec.key)
		if verr != nil {
			return nil, false, verr
		}
		if ok && len(vals) > 0 {
			if o.excludes == nil {
				o.excludes = newCopyExcludeFilter()
			}
			for _, v := range vals {
				if aerr := spec.add(o.excludes, "--"+spec.key, v); aerr != nil {
					return nil, false, aerr
				}
			}
		}
	}
	return o, hasPaths, nil
}

func (r *adbRunner) gatherADBListOne(ctx context.Context, host remoteHost, o *listOpts, ap androidPath) (*listResult, error) {
	wres, err := r.walkScope(ctx, host, ap, o.maxDepth)
	if err != nil {
		return nil, err
	}
	disp := ap.displayPath()
	switch wres.Header.Kind {
	case "missing":
		return nil, exitClassf(11, "%q does not exist on host %q", disp, host.Name)
	case "err":
		return nil, classifyADBPathReason(host.Name, ap.RunAs, disp, wres.Header.Detail)
	case "file":
		if o.kind == "dir" {
			return nil, exitClassf(10, "host %q: list --type dir expects a folder; %q is a file", host.Name, disp)
		}
		if o.maxDepth > 0 {
			return nil, exitClassf(10, "host %q: list --depth expects a folder; %q is a file", host.Name, disp)
		}
		base := ap.baseName()
		res := &listResult{scannedFiles: 1, skippedLinks: new(int64)}
		bounds := o.bounds()
		if (!o.noHidden || !strings.HasPrefix(base, ".")) &&
			inspectrule.WantsFiles(o.kind) &&
			inspectrule.MatchName(o.names, base, base) &&
			bounds.SizeFits(wres.Header.Size) &&
			bounds.TimeFits(wres.Header.ModAt) {
			res.matchedCount = 1
			res.matchedBytes = wres.Header.Size
			res.shown = []listFileEntry{{
				Path:      base,
				Name:      base,
				SizeBytes: wres.Header.Size,
				ModTime:   formatADBModTime(wres.Header.ModAt),
				ModAt:     wres.Header.ModAt,
				LowerPath: strings.ToLower(base),
			}}
		}
		return res, nil
	case "symlink", "other":
		return nil, exitClassf(10, "host %q: list expects a folder or regular file; %q is %s", host.Name, disp, wres.Header.Kind)
	}

	bounds := o.bounds()
	matcher := inspectrule.NewMatcher(o.names)
	res := &listResult{skippedLinks: new(int64)}
	var skippedDirPrefix string

	for _, u := range wres.Unreadable {
		up := u.Rel
		if up == "" {
			up = disp
			res.rootUnreadable = true
		}
		res.unreadable = append(res.unreadable, rawUnreadable{
			path: up,
			err:  classifyADBPathReason(host.Name, ap.RunAs, ap.joinDisplay(u.Rel), u.Reason),
		})
	}

	for _, e := range wres.Entries {
		if skippedDirPrefix != "" && strings.HasPrefix(e.Rel, skippedDirPrefix) {
			continue
		}
		skippedDirPrefix = ""

		base := path.Base(e.Rel)
		dirRel := ""
		if idx := strings.LastIndexByte(e.Rel, '/'); idx >= 0 {
			dirRel = e.Rel[:idx]
		}
		isHidden := strings.HasPrefix(base, ".")
		if e.Kind == "dir" {
			if (o.noHidden && isHidden) || o.excludes.matchesDir(base, e.Rel) {
				skippedDirPrefix = e.Rel + "/"
				continue
			}
			res.scannedFolders++
			if !inspectrule.WantsFolders(o.kind) {
				continue
			}
			if !matcher.Name(base) && !(matcher.WantsPath() && matcher.Path(dirRel, base)) {
				continue
			}
			if !bounds.TimeFits(e.ModAt) {
				continue
			}
			res.matchedCount++
			res.shown = append(res.shown, listFileEntry{
				Path:      e.Rel,
				Name:      base,
				IsDir:     true,
				ModTime:   formatADBModTime(e.ModAt),
				ModAt:     e.ModAt,
				LowerPath: strings.ToLower(e.Rel),
			})
			continue
		}
		if e.Kind == "symlink" {
			if o.noHidden && isHidden {
				continue
			}
			if !o.links {
				*res.skippedLinks++
				continue
			}
			if !matcher.Name(base) && !(matcher.WantsPath() && matcher.Path(dirRel, base)) {
				continue
			}
			if !bounds.TimeFits(e.ModAt) {
				continue
			}
			res.matchedCount++
			res.shown = append(res.shown, listFileEntry{
				Path:      e.Rel,
				Name:      base,
				SizeBytes: e.Size,
				ModTime:   formatADBModTime(e.ModAt),
				Link:      "symlink",
				Target:    e.Target,
				ModAt:     e.ModAt,
				LowerPath: strings.ToLower(e.Rel),
			})
			continue
		}
		if e.Kind != "file" {
			continue
		}
		if (o.noHidden && isHidden) || o.excludes.matchesFile(base, e.Rel) {
			continue
		}
		res.scannedFiles++
		if !inspectrule.WantsFiles(o.kind) {
			continue
		}
		if !matcher.Name(base) && !(matcher.WantsPath() && matcher.Path(dirRel, base)) {
			continue
		}
		if !bounds.SizeFits(e.Size) || !bounds.TimeFits(e.ModAt) {
			continue
		}
		res.matchedCount++
		res.matchedBytes += e.Size
		res.shown = append(res.shown, listFileEntry{
			Path:      e.Rel,
			Name:      base,
			SizeBytes: e.Size,
			ModTime:   formatADBModTime(e.ModAt),
			ModAt:     e.ModAt,
			LowerPath: strings.ToLower(e.Rel),
		})
	}

	sort.Slice(res.shown, func(i, j int) bool {
		return inspectrule.Less(res.shown[i], res.shown[j], o.sortBy, o.desc)
	})
	if !o.fingerprint && o.limit > 0 && len(res.shown) > o.limit {
		res.shown = res.shown[:o.limit]
	}
	return res, nil
}

func (r *adbRunner) finalizeADBList(ctx context.Context, host remoteHost, o *listOpts, baseDisplay string, rootPaths []string, rootData []map[string]interface{}, res *listResult, startedAt time.Time) machineAnswer {
	if o.hashAlgo != "" {
		// Group file rows by their parsed root so both single and multi-root
		// listings (including run-as roots) batch cleanly.
		type rowRef struct {
			idx int
			ap  androidPath
		}
		var refs []rowRef
		for i := range res.shown {
			e := &res.shown[i]
			if e.IsDir || e.Link != "" {
				continue
			}
			rootStr := e.Root
			if rootStr == "" {
				rootStr = baseDisplay
			}
			rootAP, perr := parseAndroidPath(rootStr)
			if perr != nil {
				res.unhashRowCountInc(e.Path, perr)
				continue
			}
			fileAP := rootAP
			if e.Root != "" || e.Path != rootAP.baseName() {
				fileAP = rootAP.joinChild(e.Path)
			} else if sr, serr := r.statOne(ctx, host, rootAP); serr == nil && sr.Kind == "dir" {
				fileAP = rootAP.joinChild(e.Path)
			}
			refs = append(refs, rowRef{idx: i, ap: fileAP})
		}
		if len(refs) > 0 {
			targets := make([]androidPath, len(refs))
			for i, ref := range refs {
				targets[i] = ref.ap
			}
			digests, sizes, errs := r.hashManyFiles(ctx, host, targets, o.hashAlgo)
			kept := make([]listFileEntry, 0, len(res.shown))
			refPos := 0
			for i := range res.shown {
				e := res.shown[i]
				if e.IsDir || e.Link != "" {
					kept = append(kept, e)
					continue
				}
				if refPos < len(refs) && refs[refPos].idx == i {
					if errs[refPos] != nil {
						res.unhashed++
						res.unreadable = append(res.unreadable, rawUnreadable{path: e.Path, err: errs[refPos]})
						refPos++
						continue
					}
					e.Hash = digests[refPos]
					res.hashedFiles++
					if sizes[refPos] >= 0 {
						res.hashedBytes += sizes[refPos]
					} else {
						res.hashedBytes += e.SizeBytes
					}
					refPos++
				}
				kept = append(kept, e)
			}
			res.shown = kept
		}
	}

	var causes causeKeeper
	unreadable := reportUnreadableSilent(res.unreadable, &causes)
	if o.fingerprint && len(unreadable) == 0 {
		res.fingerprint = computeListFingerprint(o, baseDisplay, res.shown)
		res.fingerprintWeak = false
		res.fingerprintWeakReasons = nil
	}
	if o.fingerprint && o.limit > 0 && len(res.shown) > o.limit {
		res.shown = res.shown[:o.limit]
	}

	listData := map[string]interface{}{}
	if rootData != nil {
		listData["roots"] = rootData
	} else {
		listData["root"] = baseDisplay
	}
	numbers, _ := listAnswer(o, res, unreadable, listData)

	var outItems []outcomeItem
	var more int
	for _, u := range unreadable {
		mergeLockedOutcomeItem(&outItems, &more, outcomeItem{
			Kind:       "unreadable",
			Path:       redactCredentialText(u.Path),
			Reason:     redactCredentialText(u.Reason),
			ReasonCode: u.ReasonCode,
		})
	}
	v := VerdictDone
	exitCode := 0
	var failureReason, failureMessage string
	if len(unreadable) > 0 {
		v = VerdictNotProven
		err := causes.classify(fmt.Errorf("list incomplete on host %q: %d folder(s) or entry(ies) could not be opened", host.Name, len(unreadable)))
		exitCode = adbErrorExitCode(err)
		failureReason = jsonRefusalReason(err)
		failureMessage = err.Error()
	}
	_ = rootPaths
	return newADBMachineAnswer("list", host.Name, startedAt, v, exitCode, failureReason, failureMessage, "", numbers, listData, outItems, more)
}

func (r *listResult) unhashRowCountInc(rel string, err error) {
	r.unhashed++
	r.unreadable = append(r.unreadable, rawUnreadable{path: rel, err: err})
}

func reportUnreadableSilent(raw []rawUnreadable, causes *causeKeeper) []unreadableEntry {
	sort.Slice(raw, func(i, j int) bool {
		li, lj := strings.ToLower(raw[i].path), strings.ToLower(raw[j].path)
		if li != lj {
			return li < lj
		}
		return raw[i].path < raw[j].path
	})
	unreadable := make([]unreadableEntry, 0, len(raw))
	for _, u := range raw {
		reason := u.err.Error()
		reasonCode := errorReasonToken(u.err)
		unreadable = append(unreadable, unreadableEntry{Path: u.path, Reason: reason, ReasonCode: reasonCode})
		causes.keep(u.err)
	}
	return unreadable
}

func formatADBModTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

// --- 4. sizes ---

func (r *adbRunner) sizes(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	host, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("sizes", host.Name, startedAt, err, nil)
	}

	rawPath, ok, err := adbArgString(args, "path")
	if err != nil {
		return adbErrorAnswer("sizes", host.Name, startedAt, err, nil)
	}
	if !ok || strings.TrimSpace(rawPath) == "" {
		return adbErrorAnswer("sizes", host.Name, startedAt, exitClassf(10, "host %q: sizes requires a folder path", host.Name), nil)
	}
	maxDepth := 1
	if d, hasD, derr := adbArgInt(args, "depth"); derr != nil {
		return adbErrorAnswer("sizes", host.Name, startedAt, derr, nil)
	} else if hasD {
		if d < 1 {
			return adbErrorAnswer("sizes", host.Name, startedAt, exitClassf(10, "host %q: depth expects a positive integer (>= 1), not %d", host.Name, d), nil)
		}
		maxDepth = d
	}
	limit := 0
	if l, hasL, lerr := adbArgInt(args, "limit"); lerr != nil {
		return adbErrorAnswer("sizes", host.Name, startedAt, lerr, nil)
	} else if hasL {
		if l < 0 {
			return adbErrorAnswer("sizes", host.Name, startedAt, exitClassf(10, "host %q: limit expects a non-negative integer, not %d", host.Name, l), nil)
		}
		limit = l
	}

	ap, err := parseAndroidPathForHost(host.Name, rawPath)
	if err != nil {
		return adbErrorAnswer("sizes", host.Name, startedAt, err, nil)
	}
	disp := ap.displayPath()

	wres, err := r.walkScope(ctx, host, ap, 0)
	if err != nil {
		return adbErrorAnswer("sizes", host.Name, startedAt, err, nil)
	}
	switch wres.Header.Kind {
	case "missing":
		return adbErrorAnswer("sizes", host.Name, startedAt, exitClassf(11, "%q does not exist on host %q", disp, host.Name), nil)
	case "err":
		return adbErrorAnswer("sizes", host.Name, startedAt, classifyADBPathReason(host.Name, ap.RunAs, disp, wres.Header.Detail), nil)
	case "file", "symlink", "other":
		return adbErrorAnswer("sizes", host.Name, startedAt, exitClassf(10, "host %q: sizes expects a folder; %q is %s", host.Name, disp, wres.Header.Kind), nil)
	}

	type agg struct {
		depth      int
		bytes      int64
		files      int64
		folders    int64
		incomplete bool
	}
	dirMap := map[string]*agg{"": {depth: 0}}
	ensureDir := func(rel string) *agg {
		if a, exists := dirMap[rel]; exists {
			return a
		}
		a := &agg{depth: adbEntryDepth(rel)}
		dirMap[rel] = a
		return a
	}
	var rootFiles, rootBytes, skippedLinks int64
	var rawUnr []rawUnreadable
	for _, u := range wres.Unreadable {
		up := u.Rel
		if up == "" {
			up = disp
		}
		rawUnr = append(rawUnr, rawUnreadable{
			path: up,
			err:  classifyADBPathReason(host.Name, ap.RunAs, ap.joinDisplay(u.Rel), u.Reason),
		})
		cur := u.Rel
		for {
			ensureDir(cur).incomplete = true
			if cur == "" {
				break
			}
			if idx := strings.LastIndexByte(cur, '/'); idx >= 0 {
				cur = cur[:idx]
			} else {
				cur = ""
			}
		}
	}
	for _, e := range wres.Entries {
		switch e.Kind {
		case "symlink":
			skippedLinks++
		case "dir":
			cur := e.Rel
			for {
				ensureDir(cur)
				if cur == "" {
					break
				}
				if idx := strings.LastIndexByte(cur, '/'); idx >= 0 {
					cur = cur[:idx]
				} else {
					cur = ""
				}
			}
		case "file":
			parent := ""
			if idx := strings.LastIndexByte(e.Rel, '/'); idx >= 0 {
				parent = e.Rel[:idx]
			}
			if parent == "" {
				rootFiles++
				rootBytes += e.Size
			}
			cur := parent
			for {
				a := ensureDir(cur)
				a.bytes += e.Size
				a.files++
				if cur == "" {
					break
				}
				if idx := strings.LastIndexByte(cur, '/'); idx >= 0 {
					cur = cur[:idx]
				} else {
					cur = ""
				}
			}
		}
	}
	// Count descendant folders for every ancestor.
	dirKeys := make([]string, 0, len(dirMap))
	for rel := range dirMap {
		if rel != "" {
			dirKeys = append(dirKeys, rel)
		}
	}
	for _, rel := range dirKeys {
		cur := rel
		for {
			if idx := strings.LastIndexByte(cur, '/'); idx >= 0 {
				cur = cur[:idx]
			} else {
				cur = ""
			}
			ensureDir(cur).folders++
			if cur == "" {
				break
			}
		}
	}

	var folders []sizeFolderEntry
	for rel, a := range dirMap {
		if rel == "" || !inspectrule.SizesShows(a.depth, maxDepth) {
			continue
		}
		folders = append(folders, sizeFolderEntry{
			Path:        rel,
			Depth:       a.depth,
			SizeBytes:   a.bytes,
			FileCount:   a.files,
			FolderCount: a.folders,
			Incomplete:  a.incomplete,
			LowerPath:   strings.ToLower(rel),
		})
	}
	sort.Slice(folders, func(i, j int) bool {
		return inspectrule.FolderLess(folders[i], folders[j])
	})
	shown := folders
	truncated := false
	if limit > 0 && len(shown) > limit {
		shown = folders[:limit]
		truncated = true
	}
	if shown == nil {
		shown = []sizeFolderEntry{}
	}

	var causes causeKeeper
	unreadable := reportUnreadableSilent(rawUnr, &causes)
	incomplete := len(unreadable) > 0
	total := dirMap[""]
	nums := map[string]interface{}{
		"totalBytes":        total.bytes,
		"totalFiles":        total.files,
		"totalFolders":      total.folders,
		"subfolderCount":    len(folders),
		"shownFolders":      len(shown),
		"rootFilesCount":    rootFiles,
		"rootFilesBytes":    rootBytes,
		"unreadableEntries": len(unreadable),
		"skippedLinks":      skippedLinks,
	}
	data := map[string]interface{}{
		"root":       disp,
		"depth":      maxDepth,
		"limit":      limit,
		"truncated":  truncated,
		"incomplete": incomplete,
		"folders":    shown,
		"rootFiles": map[string]interface{}{
			"fileCount": rootFiles,
			"sizeBytes": rootBytes,
		},
		"unreadable": unreadable,
	}
	var outItems []outcomeItem
	var more int
	for _, u := range unreadable {
		mergeLockedOutcomeItem(&outItems, &more, outcomeItem{
			Kind:       "unreadable",
			Path:       redactCredentialText(u.Path),
			Reason:     redactCredentialText(u.Reason),
			ReasonCode: u.ReasonCode,
		})
	}
	v := VerdictDone
	exitCode := 0
	var failureReason, failureMessage string
	if incomplete {
		v = VerdictNotProven
		cerr := causes.classify(fmt.Errorf("sizes incomplete on host %q: %d folder(s) or entry(ies) could not be opened", host.Name, len(unreadable)))
		exitCode = adbErrorExitCode(cerr)
		failureReason = jsonRefusalReason(cerr)
		failureMessage = cerr.Error()
	}
	return newADBMachineAnswer("sizes", host.Name, startedAt, v, exitCode, failureReason, failureMessage, "", nums, data, outItems, more)
}

// --- 5. read_text ---

func (r *adbRunner) readText(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	host, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("read-text", host.Name, startedAt, err, nil)
	}

	o, err := parseADBReadTextArgs(args)
	if err != nil {
		return adbErrorAnswer("read-text", host.Name, startedAt, adbAnnotateHostError(host.Name, err), nil)
	}

	if len(o.dirs.roots) > 0 {
		targets, cut, derr := r.expandADBReadTextDirs(ctx, host, o)
		if derr != nil {
			return adbErrorAnswer("read-text", host.Name, startedAt, derr, nil)
		}
		o.targets, o.dirsCut = targets, cut
		return r.runADBReadTextParts(ctx, host, o, startedAt)
	}
	if o.partCount() > 1 {
		return r.runADBReadTextParts(ctx, host, o, startedAt)
	}

	one := o.parts(o.targets[0])[0]
	ap, err := parseAndroidPathForHost(host.Name, one.target)
	if err != nil {
		return adbErrorAnswer("read-text", host.Name, startedAt, err, nil)
	}
	disp := ap.displayPath()
	f, err := r.loadADBReadTextFile(ctx, host, one, ap, !one.sliced())
	if err != nil {
		if one.ifExists && isADBNotExistError(err) {
			return newADBMachineAnswer("read-text", host.Name, startedAt, VerdictDone, 0, "", "", "",
				map[string]interface{}{"partsMissing": 1},
				adbReadTextMissingData(one, disp), nil, 0)
		}
		return adbErrorAnswer("read-text", host.Name, startedAt, err, nil)
	}
	p, err := selectReadTextPart(f, one, readTextMaxBytes(one))
	if err != nil {
		return adbErrorAnswer("read-text", host.Name, startedAt, err, nil)
	}
	nums := map[string]interface{}{
		"sizeBytes":     f.size,
		"totalLines":    f.lineCount,
		"selectedLines": p.selected,
		"startLine":     p.startLine,
		"endLine":       p.endLine,
		"outputBytes":   p.size,
		"crlfCount":     f.crlf,
		"lfCount":       f.lf,
		"crCount":       f.cr,
	}
	if p.filtering {
		nums["filteredLines"] = p.filtered
	}
	if p.cut > 0 {
		nums["linesTruncated"] = p.cut
	}
	return newADBMachineAnswer("read-text", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, readTextPartData(f, p), nil, 0)
}

func parseADBReadTextArgs(args map[string]json.RawMessage) (*readTextOpts, error) {
	o := &readTextOpts{}
	var sharedRanges []readTextRange
	if rawLines, ok := args["lines"]; ok {
		s, _, err := adbArgString(map[string]json.RawMessage{"lines": rawLines}, "lines")
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(s) != "" {
			sharedRanges, err = parseReadTextRanges(s)
			if err != nil {
				return nil, err
			}
			o.hasLines = true
		}
	}

	rawFiles, hasFiles := adbArgKeyFallback(args, "files", "file", "path", "paths")
	rawFromDir, hasFromDir := adbArgKeyFallback(args, "from-dir", "from_dir", "from-dirs", "from_dirs")
	if hasFiles && hasFromDir {
		return nil, exitClassf(10, "read-text: files and from-dir cannot be combined")
	}

	if hasFromDir {
		roots, ok, err := adbArgStringSlice(map[string]json.RawMessage{"from-dir": rawFromDir}, "from-dir")
		if err != nil {
			return nil, err
		}
		if !ok || len(roots) == 0 {
			return nil, exitClassf(10, "read-text: from-dir requires at least one folder path")
		}
		o.dirs.roots = roots
	} else if hasFiles {
		targets, err := parseADBReadTextTargets(rawFiles, sharedRanges)
		if err != nil {
			return nil, err
		}
		if len(targets) == 0 {
			return nil, exitClassf(10, "read-text requires at least one file path")
		}
		for _, t := range targets {
			if len(t.ranges) > 0 {
				o.hasLines = true
			}
		}
		o.targets = targets
		o.target = targets[0].path
	} else {
		return nil, exitClassf(10, "read-text requires files or from-dir")
	}

	if head, ok, err := adbArgInt(args, "head"); err != nil {
		return nil, err
	} else if ok {
		if head < 1 {
			return nil, exitClassf(10, "head expects a positive integer >= 1, not %d", head)
		}
		o.head = head
	}
	if tail, ok, err := adbArgInt(args, "tail"); err != nil {
		return nil, err
	} else if ok {
		if tail < 1 {
			return nil, exitClassf(10, "tail expects a positive integer >= 1, not %d", tail)
		}
		o.tail = tail
	}
	if rawOff, ok := args["offset"]; ok {
		trimmed := bytes.TrimSpace(rawOff)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			var n int64
			if err := json.Unmarshal(trimmed, &n); err == nil {
				o.offset, o.window = n, true
			} else {
				var s string
				if err := json.Unmarshal(trimmed, &s); err != nil {
					return nil, exitClassf(10, "offset must be an integer or byte size string")
				}
				parsed, perr := parseByteOffset("offset", s)
				if perr != nil {
					return nil, perr
				}
				o.offset, o.window = parsed, true
			}
		}
	}
	if rawLen, ok := args["length"]; ok {
		trimmed := bytes.TrimSpace(rawLen)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			var n int64
			if err := json.Unmarshal(trimmed, &n); err == nil {
				if n < 1 {
					return nil, exitClassf(10, "length must be positive, not %d", n)
				}
				o.length, o.window = n, true
			} else {
				var s string
				if err := json.Unmarshal(trimmed, &s); err != nil {
					return nil, exitClassf(10, "length must be an integer or byte size string")
				}
				parsed, perr := parseByteOffset("length", s)
				if perr != nil || parsed < 1 {
					return nil, exitClassf(10, "length expects a positive byte count or size such as 64KB, not %q", s)
				}
				o.length, o.window = parsed, true
			}
		}
	}
	if rawMB, ok := adbArgKeyFallback(args, "max-bytes", "max_bytes", "max_file_bytes"); ok {
		trimmed := bytes.TrimSpace(rawMB)
		if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			var n int64
			if err := json.Unmarshal(trimmed, &n); err == nil {
				if n < 1 {
					return nil, exitClassf(10, "max-bytes must be positive, not %d", n)
				}
				o.maxBytes = n
			} else {
				var s string
				if err := json.Unmarshal(trimmed, &s); err != nil {
					return nil, exitClassf(10, "max-bytes must be an integer or byte size string")
				}
				parsed, perr := parseGuardBytes(s)
				if perr != nil {
					return nil, exitClassf(10, "invalid max-bytes value: %v", perr)
				}
				o.maxBytes = parsed
			}
		}
	}
	if enc, ok, err := adbArgString(args, "encoding"); err != nil {
		return nil, err
	} else if ok && strings.TrimSpace(enc) != "" {
		canon, _, rerr := resolveExplicitEncoding(enc)
		if rerr != nil {
			return nil, rerr
		}
		if canon == "" {
			return nil, exitClassf(10, "encoding value cannot be empty")
		}
		o.encoding = canon
	}
	if only, ok, err := adbArgString(args, "only"); err != nil {
		return nil, err
	} else if ok && strings.TrimSpace(only) != "" {
		only = strings.ToLower(strings.TrimSpace(only))
		if only != "text" && only != "lines" {
			return nil, exitClassf(10, "only takes text or lines, not %q", only)
		}
		o.only = only
	}
	if rawKE, ok := adbArgKeyFallback(args, "keep-eol", "keep_eol"); ok {
		if b, _, err := adbArgBool(map[string]json.RawMessage{"k": rawKE}, "k"); err != nil {
			return nil, err
		} else {
			o.keepEOL = b
		}
	}
	if b64, _, err := adbArgBool(args, "base64"); err != nil {
		return nil, err
	} else if b64 {
		o.base64, o.window = true, true
	}
	compact, _, err := adbArgBool(args, "compact")
	if err != nil {
		return nil, err
	}
	o.compact = compact
	if rawIE, ok := adbArgKeyFallback(args, "if-exists", "if_exists", "allow-missing", "allow_missing"); ok {
		if b, _, err := adbArgBool(map[string]json.RawMessage{"k": rawIE}, "k"); err != nil {
			return nil, err
		} else {
			o.ifExists = b
		}
	}
	if rawIS, ok := adbArgKeyFallback(args, "include-stat", "include_stat"); ok {
		if b, _, err := adbArgBool(map[string]json.RawMessage{"k": rawIS}, "k"); err != nil {
			return nil, err
		} else {
			o.includeStat = b
		}
	}

	if len(o.dirs.roots) > 0 {
		o.targets = []readTextTarget{{ranges: sharedRanges}}
		o.target = o.dirs.roots[0]
		if names, ok, err := adbArgStringSlice(args, "name"); err != nil {
			return nil, err
		} else if ok {
			for _, v := range names {
				patterns, perr := parseNameGlob("name", v)
				if perr != nil {
					return nil, perr
				}
				o.dirs.names = append(o.dirs.names, patterns...)
			}
		}
		if rawED, ok := adbArgKeyFallback(args, "exclude-dir", "exclude_dir"); ok {
			dirs, _, err := adbArgStringSlice(map[string]json.RawMessage{"d": rawED}, "d")
			if err != nil {
				return nil, err
			}
			if len(dirs) > 0 {
				if o.dirs.excludes == nil {
					o.dirs.excludes = newCopyExcludeFilter()
				}
				for _, v := range dirs {
					if aerr := o.dirs.excludes.addDir("--exclude-dir", v); aerr != nil {
						return nil, aerr
					}
				}
			}
		}
		if rawEF, ok := adbArgKeyFallback(args, "exclude-file", "exclude_file"); ok {
			files, _, err := adbArgStringSlice(map[string]json.RawMessage{"f": rawEF}, "f")
			if err != nil {
				return nil, err
			}
			if len(files) > 0 {
				if o.dirs.excludes == nil {
					o.dirs.excludes = newCopyExcludeFilter()
				}
				for _, v := range files {
					if aerr := o.dirs.excludes.addFile("--exclude-file", v); aerr != nil {
						return nil, aerr
					}
				}
			}
		}
		if rawEH, ok := adbArgKeyFallback(args, "exclude-hidden", "exclude_hidden"); ok {
			if b, _, err := adbArgBool(map[string]json.RawMessage{"k": rawEH}, "k"); err != nil {
				return nil, err
			} else {
				o.dirs.excludeHidden = b
			}
		}
		if d, ok, err := adbArgInt(args, "depth"); err != nil {
			return nil, err
		} else if ok {
			if d < 0 {
				return nil, exitClassf(10, "depth expects a non-negative integer, not %d", d)
			}
			o.dirs.depth = d
		}
		if rawMF, ok := adbArgKeyFallback(args, "max-files", "max_files"); ok {
			if n, _, err := adbArgInt(map[string]json.RawMessage{"k": rawMF}, "k"); err != nil {
				return nil, err
			} else {
				if n < 1 {
					return nil, exitClassf(10, "max-files expects a positive integer >= 1, not %d", n)
				}
				o.dirs.maxFiles = int64(n)
			}
		}
		if rawMFB, ok := adbArgKeyFallback(args, "max-file-bytes", "max_file_bytes"); ok {
			sz, _, err := adbArgSize(map[string]json.RawMessage{"k": rawMFB}, "k")
			if err != nil {
				return nil, err
			}
			o.dirs.maxFileBytes = sz
		}
	}

	rangeFlags := 0
	if o.hasLines {
		rangeFlags++
	}
	if o.head > 0 {
		rangeFlags++
	}
	if o.tail > 0 {
		rangeFlags++
	}
	if rangeFlags > 1 {
		return nil, exitClassf(10, "read-text: lines, head and tail cannot be combined")
	}
	if o.window && o.hasLines {
		return nil, exitClassf(10, "read-text: lines cannot be combined with offset, length or base64")
	}
	if o.base64 && (rangeFlags > 0 || o.keepEOL || o.only != "" || o.encoding != "") {
		return nil, exitClassf(10, "read-text: base64 goes only with offset, length and max-bytes")
	}
	if o.keepEOL && o.only == "lines" {
		return nil, exitClassf(10, "read-text: keep-eol cannot be combined with only=lines")
	}
	if err := parseADBReadTextFilter(args, &o.filter); err != nil {
		return nil, err
	}
	if err := o.filter.prepare(o.base64, o.keepEOL); err != nil {
		return nil, err
	}
	return o, nil
}

// parseADBReadTextFilter reads the line filters and the width cut.
func parseADBReadTextFilter(args map[string]json.RawMessage, f *readTextFilter) error {
	if raw, ok := adbArgKeyFallback(args, "max-line-chars", "max_line_chars"); ok {
		n, set, err := adbArgInt(map[string]json.RawMessage{"max-line-chars": raw}, "max-line-chars")
		if err != nil {
			return err
		}
		if set {
			if n < 1 {
				return exitClassf(10, "max-line-chars expects a positive integer >= 1, not %d", n)
			}
			f.maxLineChars = n
		}
	}
	for _, one := range []struct {
		name, alias string
		into        *[]string
	}{{"include-line", "include_line", &f.include}, {"exclude-line", "exclude_line", &f.exclude}} {
		raw, ok := adbArgKeyFallback(args, one.name, one.alias)
		if !ok {
			continue
		}
		list, _, err := adbArgStringSlice(map[string]json.RawMessage{one.name: raw}, one.name)
		if err != nil {
			return err
		}
		*one.into = list
	}
	regex, _, err := adbArgBool(args, "regex")
	if err != nil {
		return err
	}
	f.regex = regex
	if raw, ok := adbArgKeyFallback(args, "ignore-case", "ignore_case"); ok {
		if f.ignoreCase, _, err = adbArgBool(map[string]json.RawMessage{"ignore-case": raw}, "ignore-case"); err != nil {
			return err
		}
	}
	return nil
}

func parseADBReadTextTargets(raw json.RawMessage, shared []readTextRange) ([]readTextTarget, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var items []json.RawMessage
	if trimmed[0] == '[' {
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return nil, exitClassf(10, "read-text: files must be an array of paths or {path, lines} objects")
		}
	} else {
		items = []json.RawMessage{trimmed}
	}
	targets := make([]readTextTarget, 0, len(items))
	for i, it := range items {
		t := bytes.TrimSpace(it)
		if len(t) == 0 {
			continue
		}
		if t[0] == '"' {
			var p string
			if err := json.Unmarshal(t, &p); err != nil {
				return nil, exitClassf(10, "read-text: invalid files[%d]: %v", i, err)
			}
			targets = append(targets, readTextTarget{path: p, ranges: shared})
			continue
		}
		if t[0] == '{' {
			var obj struct {
				Path  string `json:"path"`
				Lines string `json:"lines"`
			}
			if err := json.Unmarshal(t, &obj); err != nil {
				return nil, exitClassf(10, "read-text: invalid files[%d] object: %v", i, err)
			}
			if strings.TrimSpace(obj.Path) == "" {
				return nil, exitClassf(10, "read-text: files[%d].path must not be empty", i)
			}
			ranges := shared
			if strings.TrimSpace(obj.Lines) != "" {
				parsed, rerr := parseReadTextRanges(obj.Lines)
				if rerr != nil {
					return nil, rerr
				}
				ranges = parsed
			}
			targets = append(targets, readTextTarget{path: obj.Path, ranges: ranges})
			continue
		}
		return nil, exitClassf(10, "read-text: files[%d] must be a path string or {path, lines} object", i)
	}
	return targets, nil
}

func adbReadTextMissingData(o *readTextOpts, displayPath string) map[string]interface{} {
	d := map[string]interface{}{"path": displayPath, "exists": false, "status": "missing"}
	if o.hasLines {
		d["requestedFrom"], d["requestedTo"] = o.lineFrom, o.lineTo
	}
	return d
}

func (r *adbRunner) expandADBReadTextDirs(ctx context.Context, host remoteHost, o *readTextOpts) ([]readTextTarget, int, error) {
	d := &o.dirs
	var shared []readTextRange
	if len(o.targets) > 0 {
		shared = o.targets[0].ranges
	}
	var targets []readTextTarget
	for _, rawRoot := range d.roots {
		ap, err := parseAndroidPathForHost(host.Name, rawRoot)
		if err != nil {
			targets = append(targets, readTextTarget{path: rawRoot, ranges: shared, err: err})
			continue
		}
		disp := ap.displayPath()
		wres, werr := r.walkScope(ctx, host, ap, d.depth)
		if werr != nil {
			targets = append(targets, readTextTarget{path: disp, ranges: shared, err: werr})
			continue
		}
		switch wres.Header.Kind {
		case "missing":
			targets = append(targets, readTextTarget{path: disp, ranges: shared, err: exitClassf(11, "%q does not exist on host %q", disp, host.Name)})
			continue
		case "err":
			targets = append(targets, readTextTarget{path: disp, ranges: shared, err: classifyADBPathReason(host.Name, ap.RunAs, disp, wres.Header.Detail)})
			continue
		case "file", "symlink", "other":
			targets = append(targets, readTextTarget{path: disp, ranges: shared, err: exitClassf(10, "host %q: %q is not a folder; from-dir takes folders", host.Name, disp)})
			continue
		}
		type dirItem struct {
			rel    string
			target readTextTarget
		}
		var found []dirItem
		for _, u := range wres.Unreadable {
			uDisp := ap.joinDisplay(u.Rel)
			found = append(found, dirItem{
				rel:    u.Rel,
				target: readTextTarget{path: uDisp, ranges: shared, err: classifyADBPathReason(host.Name, ap.RunAs, uDisp, u.Reason)},
			})
		}
		var skippedDirPrefix string
		for _, e := range wres.Entries {
			if skippedDirPrefix != "" && strings.HasPrefix(e.Rel, skippedDirPrefix) {
				continue
			}
			skippedDirPrefix = ""
			base := path.Base(e.Rel)
			if e.Kind == "dir" {
				if (d.excludeHidden && strings.HasPrefix(base, ".")) || d.excludes.matchesDir(base, e.Rel) {
					skippedDirPrefix = e.Rel + "/"
				}
				continue
			}
			if e.Kind != "file" {
				continue
			}
			if (d.excludeHidden && strings.HasPrefix(base, ".")) || d.excludes.matchesFile(base, e.Rel) || !inspectrule.MatchName(d.names, base, e.Rel) {
				continue
			}
			fileDisp := ap.joinDisplay(e.Rel)
			t := readTextTarget{path: fileDisp, ranges: shared}
			if d.maxFileBytes > 0 && e.Size > d.maxFileBytes {
				t.err = &jsonRefusalError{
					code:        10,
					reason:      reasonFileTooLarge,
					allowOption: "--max-file-bytes <size>",
					err: fmt.Errorf("read-text refused %q on host %q: file size %s exceeds --max-file-bytes %s",
						fileDisp, host.Name, formatBytesInt64(e.Size), formatBytesInt64(d.maxFileBytes)),
				}
			}
			found = append(found, dirItem{rel: e.Rel, target: t})
		}
		sort.Slice(found, func(i, j int) bool {
			a, b := strings.ToLower(found[i].rel), strings.ToLower(found[j].rel)
			if a != b {
				return a < b
			}
			return found[i].rel < found[j].rel
		})
		for _, item := range found {
			targets = append(targets, item.target)
		}
		if len(targets) > readTextFromDirMaxFiles {
			return nil, 0, exitClassf(10, "host %q: read-text from-dir matches more than %d files; narrow it with name, depth or exclude-dir", host.Name, readTextFromDirMaxFiles)
		}
	}
	cut := 0
	if d.maxFiles > 0 && int64(len(targets)) > d.maxFiles {
		cut = len(targets) - int(d.maxFiles)
		targets = targets[:d.maxFiles]
	}
	return targets, cut, nil
}

func (r *adbRunner) loadADBReadTextFile(ctx context.Context, host remoteHost, o *readTextOpts, ap androidPath, wholeFile bool) (*readTextFile, error) {
	disp := ap.displayPath()
	sr, err := r.statOne(ctx, host, ap)
	if err != nil {
		return nil, err
	}
	switch sr.Status {
	case "missing":
		return nil, exitClassf(11, "%q does not exist on host %q", disp, host.Name)
	case "err":
		return nil, classifyADBPathReason(host.Name, ap.RunAs, disp, sr.Reason)
	}
	if sr.Kind == "dir" {
		return nil, exitClassf(10, "host %q: read-text: %q is a folder; pass a single text file path", host.Name, disp)
	}
	if sr.Kind != "file" {
		return nil, exitClassf(10, "host %q: read-text: %q is %s; pass a regular file path", host.Name, disp, sr.Kind)
	}

	maxBytes := readTextMaxBytes(o)
	if sr.Size > hardReadTextMaxBytes {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonFileTooLarge,
			err: fmt.Errorf("read-text refused %q on host %q: file size %s exceeds maximum readable limit %s",
				disp, host.Name, formatBytesInt64(sr.Size), formatBytesInt64(hardReadTextMaxBytes)),
		}
	}
	if !o.window && wholeFile && !o.filter.shaped() && sr.Size > maxBytes {
		return nil, &jsonRefusalError{
			code:        10,
			reason:      reasonFileTooLarge,
			allowOption: "--max-bytes <size>",
			err: fmt.Errorf("read-text refused %q on host %q: file size %s exceeds limit %s (pass --max-bytes <size> or narrow with --lines/--head/--tail)",
				disp, host.Name, formatBytesInt64(sr.Size), formatBytesInt64(maxBytes)),
		}
	}

	from := int64(0)
	want := sr.Size
	if o.window {
		from = o.offset
		if from < 0 {
			from = max(0, sr.Size+from)
		}
		from = min(from, sr.Size)
		want = sr.Size - from
		if o.length > 0 {
			want = min(want, o.length)
		}
		if want > maxBytes {
			return nil, &jsonRefusalError{
				code:        10,
				reason:      reasonFileTooLarge,
				allowOption: "--max-bytes <size>",
				err: fmt.Errorf("read-text refused %q on host %q: %s from byte %d exceed limit %s (pass --max-bytes <size> or --length <size>)",
					disp, host.Name, formatBytesInt64(want), from, formatBytesInt64(maxBytes)),
			}
		}
	}

	raw, err := r.execOutCat(ctx, host, ap, sr.Size)
	if err != nil {
		return nil, err
	}

	if o.window {
		actualSize := int64(len(raw))
		if o.offset < 0 {
			from = max(0, actualSize+o.offset)
		}
		from = min(from, actualSize)
		end := actualSize
		if o.length > 0 {
			end = min(actualSize, from+o.length)
		}
		slice := raw[from:end]
		f := &readTextFile{
			path:    disp,
			size:    actualSize,
			modTime: sr.ModAt,
			window:  &readTextWindow{Offset: from, Next: end},
		}
		if o.base64 {
			f.window.isBase64 = true
			f.window.Base64 = base64.StdEncoding.EncodeToString(slice)
			return f, nil
		}
		if o.encoding == "" || o.encoding == "utf-8" {
			skip := 0
			for from > 0 && skip < len(slice) && skip < utf8.UTFMax-1 && !utf8.RuneStart(slice[skip]) {
				skip++
			}
			cut := cutAtWholeRune(slice)
			if end == actualSize || cut < skip {
				cut = len(slice)
			}
			slice = slice[skip:cut]
			f.window.Offset += int64(skip)
			f.window.Next = f.window.Offset + int64(len(slice))
		}
		if bin, reason := detectReadTextBinary(disp, nil, slice, o.encoding); bin {
			return nil, &jsonRefusalError{
				code:        10,
				reason:      reasonBinaryFile,
				allowOption: "--base64",
				err:         fmt.Errorf("read-text refused %q on host %q: binary file (%s)", disp, host.Name, reason),
			}
		}
		return f, f.decode(slice, o.encoding)
	}

	head := raw
	if len(head) > binaryHeadProbeBytes {
		head = head[:binaryHeadProbeBytes]
	}
	if bin, reason := detectReadTextBinary(disp, head, raw, o.encoding); bin {
		return nil, &jsonRefusalError{
			code:   10,
			reason: reasonBinaryFile,
			err:    fmt.Errorf("read-text refused %q on host %q: binary file (%s)", disp, host.Name, reason),
		}
	}
	f := &readTextFile{path: disp, size: int64(len(raw)), modTime: sr.ModAt}
	if err := f.decode(raw, o.encoding); err != nil {
		return nil, err
	}
	return f, nil
}

func (r *adbRunner) runADBReadTextParts(ctx context.Context, host remoteHost, o *readTextOpts, startedAt time.Time) machineAnswer {
	total := o.partCount()
	parts := make([]map[string]interface{}, 0, total)
	left := readTextMaxBytes(o)
	var outputBytes, readCount, failedCount, missingCount int
	skipped := o.dirsCut
	var firstErr error

	addFail := func(part *readTextOpts, disp string, err error) {
		failedCount++
		if firstErr == nil {
			firstErr = err
		}
		entry := map[string]interface{}{
			"path":     disp,
			"error":    redactCredentialText(err.Error()),
			"exitCode": adbErrorExitCode(err),
		}
		if reason := jsonRefusalReason(err); reason != "" {
			entry["reason"] = reason
		}
		if part.hasLines {
			entry["requestedFrom"], entry["requestedTo"] = part.lineFrom, part.lineTo
		}
		parts = append(parts, entry)
	}

	for _, target := range o.targets {
		wanted := o.parts(target)
		var (
			f       *readTextFile
			loadErr error
			disp    = target.path
		)
		if target.err != nil {
			loadErr = target.err
		} else if ap, perr := parseAndroidPathForHost(host.Name, target.path); perr != nil {
			loadErr = perr
		} else {
			disp = ap.displayPath()
			f, loadErr = r.loadADBReadTextFile(ctx, host, wanted[0], ap, !wanted[0].sliced())
		}
		overCap := false
		for _, part := range wanted {
			if loadErr != nil && o.ifExists && isADBNotExistError(loadErr) {
				missingCount++
				parts = append(parts, adbReadTextMissingData(part, disp))
				continue
			}
			if loadErr != nil {
				overCap = overCap || jsonRefusalReason(loadErr) == reasonFileTooLarge
				addFail(part, disp, loadErr)
				continue
			}
			p, serr := selectReadTextPart(f, part, left)
			if serr != nil {
				overCap = overCap || jsonRefusalReason(serr) == reasonFileTooLarge
				addFail(part, disp, serr)
				continue
			}
			left -= int64(p.size)
			outputBytes += p.size
			readCount++
			parts = append(parts, readTextPartData(f, p))
		}
		if overCap {
			skipped++
		}
	}

	nums := map[string]interface{}{
		"parts":       total,
		"partsRead":   readCount,
		"partsFailed": failedCount,
		"outputBytes": outputBytes,
	}
	if o.ifExists {
		nums["partsMissing"] = missingCount
	}
	data := map[string]interface{}{"parts": parts}
	if len(o.dirs.roots) > 0 {
		data["truncated"] = skipped > 0
		data["skipped"] = skipped
	}
	if firstErr == nil {
		return newADBMachineAnswer("read-text", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
	}
	aggErr := &jsonRefusalError{
		code:        adbErrorExitCode(firstErr),
		reason:      jsonRefusalReason(firstErr),
		allowOption: jsonRefusalAllowOption(firstErr),
		err:         fmt.Errorf("read-text on host %q: %d of %d parts were not read; first: %w", host.Name, failedCount, total, firstErr),
	}
	return newADBMachineAnswer("read-text", host.Name, startedAt, VerdictNotProven, aggErr.code, aggErr.reason, aggErr.Error(), "", nums, data, nil, 0)
}

// --- 6. checksum ---

func (r *adbRunner) checksum(ctx context.Context, host remoteHost, args map[string]json.RawMessage) machineAnswer {
	startedAt := time.Now()
	host, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer("hash", host.Name, startedAt, err, nil)
	}

	singlePath, hasPath, err := adbArgString(args, "path")
	if err != nil {
		return adbErrorAnswer("hash", host.Name, startedAt, err, nil)
	}
	manyPaths, hasPaths, err := adbArgStringSlice(args, "paths")
	if err != nil {
		return adbErrorAnswer("hash", host.Name, startedAt, err, nil)
	}
	if hasPath && hasPaths {
		return adbErrorAnswer("hash", host.Name, startedAt, exitClassf(10, "host %q: checksum takes path or paths, not both", host.Name), nil)
	}
	var rawPaths []string
	if hasPaths {
		rawPaths = manyPaths
	} else if hasPath && singlePath != "" {
		rawPaths = []string{singlePath}
	}
	if len(rawPaths) == 0 {
		return adbErrorAnswer("hash", host.Name, startedAt, exitClassf(10, "host %q: checksum requires path or paths", host.Name), nil)
	}

	algo := "sha256"
	algoSet := false
	if a, ok, aerr := adbArgString(args, "algo"); aerr != nil {
		return adbErrorAnswer("hash", host.Name, startedAt, aerr, nil)
	} else if ok && strings.TrimSpace(a) != "" {
		norm, nerr := normalizeHashAlgo(a)
		if nerr != nil {
			return adbErrorAnswer("hash", host.Name, startedAt, nerr, nil)
		}
		algo, algoSet = norm, true
	}

	expect := ""
	if rawExp, ok, eerr := adbArgString(args, "expect"); eerr != nil {
		return adbErrorAnswer("hash", host.Name, startedAt, eerr, nil)
	} else if ok && strings.TrimSpace(rawExp) != "" {
		exp := strings.TrimSpace(rawExp)
		if idx := strings.IndexByte(exp, ':'); idx > 0 {
			prefix := exp[:idx]
			pa, perr := normalizeHashAlgo(prefix)
			if perr != nil {
				return adbErrorAnswer("hash", host.Name, startedAt, perr, nil)
			}
			if algoSet && algo != pa {
				return adbErrorAnswer("hash", host.Name, startedAt, exitClassf(10, "host %q: algo %s conflicts with prefix %q in expect", host.Name, algo, prefix), nil)
			}
			algo, algoSet = pa, true
			exp = strings.TrimSpace(exp[idx+1:])
		}
		if !isHexString(exp) {
			return adbErrorAnswer("hash", host.Name, startedAt, exitClassf(10, "host %q: invalid expected checksum %q: must be hexadecimal", host.Name, rawExp), nil)
		}
		wantLen := hashHexLen(algo)
		if len(exp) != wantLen {
			hint := ""
			if detected := algoFromHexLen(len(exp)); detected != "" && !algoSet {
				hint = fmt.Sprintf("; pass algo %s for %s checksums", detected, strings.ToUpper(detected))
			}
			return adbErrorAnswer("hash", host.Name, startedAt, exitClassf(10, "host %q: expected %s checksum must be %d hex characters, got %d%s", host.Name, strings.ToUpper(algo), wantLen, len(exp), hint), nil)
		}
		expect = formatHashHex(algo, exp)
	}

	var entries []hashFileEntry
	var rawUnr []rawUnreadable
	var hashedBytes int64
	isSingleFile := false
	isSingleDir := false
	targetLabel := rawPaths[0]

	type pendingHash struct {
		rel      string
		fullDisp string
		ap       androidPath
		size     int64
	}
	var pending []pendingHash

	for _, raw := range rawPaths {
		ap, perr := parseAndroidPathForHost(host.Name, raw)
		if perr != nil {
			if len(rawPaths) == 1 {
				return adbErrorAnswer("hash", host.Name, startedAt, perr, nil)
			}
			rawUnr = append(rawUnr, rawUnreadable{path: raw, err: perr})
			continue
		}
		disp := ap.displayPath()
		if len(rawPaths) == 1 {
			targetLabel = disp
		}
		wres, werr := r.walkScope(ctx, host, ap, 0)
		if werr != nil {
			if len(rawPaths) == 1 {
				return adbErrorAnswer("hash", host.Name, startedAt, werr, nil)
			}
			rawUnr = append(rawUnr, rawUnreadable{path: disp, err: werr})
			continue
		}
		switch wres.Header.Kind {
		case "missing":
			merr := exitClassf(11, "%q does not exist on host %q", disp, host.Name)
			if len(rawPaths) == 1 {
				return adbErrorAnswer("hash", host.Name, startedAt, merr, nil)
			}
			rawUnr = append(rawUnr, rawUnreadable{path: disp, err: merr})
		case "err":
			cerr := classifyADBPathReason(host.Name, ap.RunAs, disp, wres.Header.Detail)
			if len(rawPaths) == 1 {
				return adbErrorAnswer("hash", host.Name, startedAt, cerr, nil)
			}
			rawUnr = append(rawUnr, rawUnreadable{path: disp, err: cerr})
		case "dir":
			if len(rawPaths) == 1 && expect != "" {
				return adbErrorAnswer("hash", host.Name, startedAt, exitClassf(10, "host %q: expect compares one file against a checksum value; %q is a folder", host.Name, disp), nil)
			}
			if len(rawPaths) == 1 {
				isSingleDir = true
			}
			for _, u := range wres.Unreadable {
				up := u.Rel
				if up == "" {
					up = disp
				}
				rawUnr = append(rawUnr, rawUnreadable{
					path: up,
					err:  classifyADBPathReason(host.Name, ap.RunAs, ap.joinDisplay(u.Rel), u.Reason),
				})
			}
			var dirFiles []adbWalkEntry
			for _, e := range wres.Entries {
				if e.Kind == "file" {
					dirFiles = append(dirFiles, e)
				}
			}
			sort.Slice(dirFiles, func(i, j int) bool {
				li, lj := strings.ToLower(dirFiles[i].Rel), strings.ToLower(dirFiles[j].Rel)
				if li != lj {
					return li < lj
				}
				return dirFiles[i].Rel < dirFiles[j].Rel
			})
			for _, e := range dirFiles {
				fileAP := ap.joinChild(e.Rel)
				fullDisp := ""
				if hasPaths {
					fullDisp = fileAP.displayPath()
				}
				pending = append(pending, pendingHash{rel: e.Rel, fullDisp: fullDisp, ap: fileAP, size: e.Size})
			}
		case "file":
			if len(rawPaths) == 1 {
				isSingleFile = true
			}
			fullDisp := ""
			if hasPaths {
				fullDisp = disp
			}
			pending = append(pending, pendingHash{rel: ap.baseName(), fullDisp: fullDisp, ap: ap, size: wres.Header.Size})
		default:
			oerr := exitClassf(10, "host %q: checksum expects a file or folder; %q is %s", host.Name, disp, wres.Header.Kind)
			if len(rawPaths) == 1 {
				return adbErrorAnswer("hash", host.Name, startedAt, oerr, nil)
			}
			rawUnr = append(rawUnr, rawUnreadable{path: disp, err: oerr})
		}
	}

	if len(pending) > 0 {
		targets := make([]androidPath, len(pending))
		for i, p := range pending {
			targets[i] = p.ap
		}
		digests, sizes, errs := r.hashManyFiles(ctx, host, targets, algo)
		for i, p := range pending {
			if errs[i] != nil {
				rawUnr = append(rawUnr, rawUnreadable{path: p.rel, err: errs[i]})
				continue
			}
			sz := sizes[i]
			if sz < 0 {
				sz = p.size
			}
			hashedBytes += sz
			entries = append(entries, hashFileEntry{
				Path:      p.rel,
				Hash:      digests[i],
				SizeBytes: sz,
				FullPath:  p.fullDisp,
			})
		}
	}
	if entries == nil {
		entries = []hashFileEntry{}
	}
	var causes causeKeeper
	unreadable := reportUnreadableSilent(rawUnr, &causes)
	incomplete := len(unreadable) > 0

	nums := map[string]interface{}{
		"hashedFiles":       len(entries),
		"hashedBytes":       hashedBytes,
		"unreadableEntries": len(unreadable),
	}
	data := map[string]interface{}{
		"target":     targetLabel,
		"algorithm":  algo,
		"incomplete": incomplete,
		"files":      entries,
		"unreadable": unreadable,
	}
	var outItems []outcomeItem
	var more int
	for _, u := range unreadable {
		mergeLockedOutcomeItem(&outItems, &more, outcomeItem{
			Kind:       "unreadable",
			Path:       redactCredentialText(u.Path),
			Reason:     redactCredentialText(u.Reason),
			ReasonCode: u.ReasonCode,
		})
	}

	if isSingleFile && len(entries) == 1 && !isSingleDir {
		data["hash"] = entries[0].Hash
		data["sizeBytes"] = entries[0].SizeBytes
	}

	if expect != "" {
		var differed int64
		for _, e := range entries {
			if !strings.EqualFold(e.Hash, expect) {
				differed++
				mergeLockedOutcomeItem(&outItems, &more, outcomeItem{
					Kind:   "differed",
					Path:   redactCredentialText(e.Path),
					Reason: fmt.Sprintf("expected %s, got %s", expect, e.Hash),
				})
			}
		}
		matched := int64(len(entries)) - differed
		nums["matchedFiles"] = matched
		nums["differedFiles"] = differed
		data["expected"] = expect
		if isSingleFile && len(entries) == 1 {
			data["actual"] = entries[0].Hash
			data["match"] = differed == 0
		}
		if incomplete && len(entries) == 0 {
			err := causes.classify(fmt.Errorf("checksum incomplete on host %q: %d item(s) could not be read", host.Name, len(unreadable)))
			return newADBMachineAnswer("hash", host.Name, startedAt, VerdictNotProven, adbErrorExitCode(err), jsonRefusalReason(err), err.Error(), "", nums, data, outItems, more)
		}
		if differed > 0 {
			msg := fmt.Sprintf("checksum differs on host %q (%s): %d of %d file(s) did not match expected %s", host.Name, algo, differed, len(entries), expect)
			return newADBMachineAnswer("hash", host.Name, startedAt, VerdictFailed, 1, "", msg, "checksum-mismatch", nums, data, outItems, more)
		}
		if incomplete {
			err := causes.classify(fmt.Errorf("checksum incomplete on host %q: %d item(s) could not be read", host.Name, len(unreadable)))
			return newADBMachineAnswer("hash", host.Name, startedAt, VerdictNotProven, adbErrorExitCode(err), jsonRefusalReason(err), err.Error(), "", nums, data, outItems, more)
		}
		return newADBMachineAnswer("hash", host.Name, startedAt, VerdictPassed, 0, "", "", "", nums, data, outItems, more)
	}

	if incomplete {
		err := causes.classify(fmt.Errorf("checksum incomplete on host %q: %d item(s) could not be read", host.Name, len(unreadable)))
		return newADBMachineAnswer("hash", host.Name, startedAt, VerdictNotProven, adbErrorExitCode(err), jsonRefusalReason(err), err.Error(), "", nums, data, outItems, more)
	}
	return newADBMachineAnswer("hash", host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, outItems, more)
}

func toyboxHashApplet(algo string) string {
	switch algo {
	case "sha256":
		return "sha256sum"
	case "sha384":
		return "sha384sum"
	case "sha512":
		return "sha512sum"
	case "sha1":
		return "sha1sum"
	case "md5":
		return "md5sum"
	default:
		return ""
	}
}

func parseToyboxHashOutput(algo, raw string) (string, bool) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return "", false
	}
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", false
	}
	token := strings.TrimPrefix(fields[0], `\`)
	if !isHexString(token) || len(token) != hashHexLen(algo) {
		return "", false
	}
	return formatHashHex(algo, token), true
}

func (r *adbRunner) hashSingleFile(ctx context.Context, host remoteHost, ap androidPath, algo string, expectedSize int64) (string, int64, error) {
	digests, sizes, errs := r.hashManyFiles(ctx, host, []androidPath{ap}, algo)
	if errs[0] != nil {
		return "", 0, errs[0]
	}
	sz := sizes[0]
	if sz < 0 {
		sz = expectedSize
	}
	return digests[0], sz, nil
}

// hashManyFiles computes algo digests for targets, grouping by scope (device vs
// run-as package). It uses on-device toybox <algo>sum when available and falls
// back transparently to Go streaming over exec-out cat -- for crc32 or missing
// device applets.
func (r *adbRunner) hashManyFiles(ctx context.Context, host remoteHost, targets []androidPath, algo string) (digests []string, sizes []int64, errs []error) {
	n := len(targets)
	digests = make([]string, n)
	sizes = make([]int64, n)
	errs = make([]error, n)
	for i := range sizes {
		sizes[i] = -1
	}
	if n == 0 {
		return digests, sizes, errs
	}

	streamFallback := func(idx int, ap androidPath) {
		raw, err := r.execOutCat(ctx, host, ap, -1)
		if err != nil {
			errs[idx] = err
			return
		}
		h, err := newHasher(algo)
		if err != nil {
			errs[idx] = err
			return
		}
		_, _ = h.Write(raw)
		digests[idx] = formatHashHex(algo, hex.EncodeToString(h.Sum(nil)))
		sizes[idx] = int64(len(raw))
	}

	applet := toyboxHashApplet(algo)
	if applet == "" {
		for i, ap := range targets {
			streamFallback(i, ap)
		}
		return digests, sizes, errs
	}

	groups := map[string][]int{}
	var scopeOrder []string
	for i, ap := range targets {
		scope := ""
		if ap.IsApp {
			scope = ap.RunAs
		}
		if _, ok := groups[scope]; !ok {
			scopeOrder = append(scopeOrder, scope)
		}
		groups[scope] = append(groups[scope], i)
	}

	script := adbChecksumBatchScript(applet)
	for _, scope := range scopeOrder {
		idxs := groups[scope]
		noApplet := false
		for start := 0; start < len(idxs); {
			if noApplet {
				streamFallback(idxs[start], targets[idxs[start]])
				start++
				continue
			}
			var batch []int
			var sargs []string
			argBytes := 0
			for start < len(idxs) && len(batch) < adbChecksumBatchSize {
				idx := idxs[start]
				t := targets[idx].shellTarget()
				if len(batch) > 0 && argBytes+len(t)+4 > adbChecksumArgBudget {
					break
				}
				batch = append(batch, idx)
				sargs = append(sargs, t)
				argBytes += len(t) + 4
				start++
			}
			res, err := r.runShellInScope(ctx, host, scope, script, sargs...)
			if err != nil {
				for _, idx := range batch {
					errs[idx] = err
				}
				continue
			}
			fields := splitNULFields(res.Stdout)
			if len(fields) == 1 && fields[0] == "NOAPPLET" {
				noApplet = true
				for _, idx := range batch {
					streamFallback(idx, targets[idx])
				}
				continue
			}
			pos := 0
			for _, idx := range batch {
				if pos >= len(fields) {
					streamFallback(idx, targets[idx])
					continue
				}
				switch fields[pos] {
				case "OK":
					if pos+3 > len(fields) {
						streamFallback(idx, targets[idx])
						pos = len(fields)
						continue
					}
					szStr, out := fields[pos+1], fields[pos+2]
					pos += 3
					sum, ok := parseToyboxHashOutput(algo, out)
					if !ok {
						streamFallback(idx, targets[idx])
						continue
					}
					digests[idx] = sum
					if sz, perr := strconv.ParseInt(strings.TrimSpace(szStr), 10, 64); perr == nil && sz >= 0 {
						sizes[idx] = sz
					}
				case "ERR":
					if pos+2 > len(fields) {
						streamFallback(idx, targets[idx])
						pos = len(fields)
						continue
					}
					detail := fields[pos+1]
					pos += 2
					low := strings.ToLower(detail)
					if strings.Contains(low, "not found") || strings.Contains(low, "unknown applet") || strings.Contains(low, "no such applet") {
						streamFallback(idx, targets[idx])
						continue
					}
					errs[idx] = classifyADBPathReason(host.Name, targets[idx].RunAs, targets[idx].displayPath(), detail)
				default:
					streamFallback(idx, targets[idx])
					pos = len(fields)
				}
			}
		}
	}
	return digests, sizes, errs
}
