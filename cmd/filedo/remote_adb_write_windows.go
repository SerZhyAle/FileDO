//go:build windows

package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"filedo/fsx"
)

// Android mutating file operations, shared-storage boundary enforcement, and
// Android read-only folder guard over child 1's adbRunner (FILEDO-1806):
//
//   - copy:       PC->Android (staged adb push), Android->PC (staged adb pull
//                 or binary-clean exec-out run-as <pkg> cat), Android->Android
//                 (on-device cp -p / cp -r inside shared storage)
//   - copy_batch: validated multi-pair copy matching data.files mapFromResult
//   - move:       on-device move inside shared storage only
//   - move_batch: validated multi-pair move inside shared storage only
//   - delete:     on-device delete inside shared storage only (Go-side glob)
//
// Safety invariants:
//   - Mutations are allowed ONLY strictly inside shared storage (/sdcard/...,
//     /storage/self/primary/..., /storage/emulated/<digits>/..., or external
//     /storage/<vol-id>/... where <vol-id> is not emulated or self).
//   - Storage roots, system/private paths, run-as:<pkg>/..., and canonical
//     symlink escapes are refused unconditionally.
//   - guardAndroidReadOnly merges host.ReadOnly with cli-settings.json entries
//     matching the resolved serial, normalizes aliases, resolves on-device
//     symlinks (fail-closed on probe failure), compares case-insensitively on
//     shared storage, enforces at-or-under, parent-contains, and wildcard
//     checks, and refuses unconditionally with exit 10 and reason "read-only"
//     regardless of any caller flag.
//   - Mid-change adb transport drops return status "unknown", exitCode 15,
//     reason "connection-lost", data.retried false, and never auto-retry.
//   - Zero startup cost (no package-level regexp.MustCompile or crc32.MakeTable)
//     and never kills/restarts the shared adb server.

const (
	adbMoveExistsExitCode = 17
	adbEndpointPrefixLen  = len("local:")
	adbRunAsPrefixLen     = len("run-as:")
)

// adbWriteOptions carries optional caller context (for CLI --host / MCP host).
type adbWriteOptions struct {
	NoHistory   bool
	Origin      string
	FullCommand string
	Command     string
}

type adbEndpointKind uint8

const (
	adbEndpointInvalid adbEndpointKind = iota
	adbEndpointAndroid
	adbEndpointLocal
)

type adbEndpoint struct {
	Kind      adbEndpointKind
	Raw       string
	LocalPath string      // cleaned absolute local Windows path when Kind == adbEndpointLocal
	Android   androidPath // parsed Android path when Kind == adbEndpointAndroid
}

type androidReadOnlyTarget struct {
	Path     string
	Mode     remoteReadOnlyCheckMode
	Wildcard bool
}

type androidCanonicalEntry struct {
	Query    string
	Resolved string
	Exists   bool
	Kind     string // "file", "dir", "other", "none"
	IsLink   bool
}

type androidParsedWildcard struct {
	Raw            string
	PrefixClean    string
	PrefixNorm     string
	PrefixSegs     []string
	WildSegs       []string
	HasWild        bool
	UnsafeWildTail bool
}

// dispatchADBWriteTool runs one of the 5 Android mutating tools when toolName
// matches. handled is false for any other tool name.
func dispatchADBWriteTool(ctx context.Context, r *adbRunner, host remoteHost, toolName string, args map[string]json.RawMessage, opts ...adbWriteOptions) (machineAnswer, bool) {
	if r == nil {
		r = &adbRunner{}
	}
	var opt adbWriteOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	switch toolName {
	case "copy":
		return r.adbCopy(ctx, host, args, opt), true
	case "copy_batch":
		return r.adbCopyBatch(ctx, host, args, opt), true
	case "move":
		return r.adbMove(ctx, host, args, opt), true
	case "move_batch":
		return r.adbMoveBatch(ctx, host, args, opt), true
	case "delete":
		return r.adbDelete(ctx, host, args, opt), true
	case "android_packages":
		if opt.Command == "android.packages" {
			opt.Command = adbPackagesCommandName
		}
		return r.packages(ctx, host, args, opt), true
	default:
		return machineAnswer{}, false
	}
}

// --- Options, history, and unknown-drop envelopes ---

func (r *adbRunner) ensureWriteHost(ctx context.Context, host remoteHost) (remoteHost, error) {
	resolved, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return host, err
	}
	if r != nil {
		resolved.ReadOnly = r.Config.mergeAndroidReadOnly(resolved.Serial, resolved.ReadOnly)
	}
	return resolved, nil
}

func adbWriteHistory(opt adbWriteOptions, hostName, command, op, target string, params, results map[string]interface{}, summary string, exitCode int, verdict, reason, errMsg string, elapsedMs int64) {
	_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Host:        hostName,
		Command:     command,
		Target:      target,
		Operation:   op,
		FullCommand: opt.FullCommand,
		Parameters:  params,
		Results:     results,
		Summary:     summary,
		ExitCode:    exitCode,
		Verdict:     verdict,
		Reason:      reason,
		ErrorMsg:    errMsg,
		ElapsedMs:   elapsedMs,
		Origin:      opt.Origin,
		NoHistory:   opt.NoHistory,
	})
}

func adbWriteCommandName(opt adbWriteOptions, fallback string) string {
	if strings.TrimSpace(opt.Command) != "" {
		return strings.TrimSpace(opt.Command)
	}
	return fallback
}

func isADBMutatingTransportDrop(err error) bool {
	if err == nil {
		return false
	}
	if isADBErrorKind(err, adbErrTransportDrop) || isADBErrorKind(err, adbErrOffline) {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

func adbUnknownDropMachineAnswer(command, hostName, detail string, elapsedMs int64) machineAnswer {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		cmd = "unknown"
	}
	host := strings.TrimSpace(hostName)
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	now := time.Now()
	cleanDetail := strings.TrimSpace(redactCredentialText(detail))
	msg := fmt.Sprintf("Android device %q: connection lost during %q. Remote state is unknown; FileDO did not retry automatically.", host, cmd)
	if cleanDetail != "" {
		msg = fmt.Sprintf("Android device %q: connection lost during %q (%s). Remote state is unknown; FileDO did not retry automatically.", host, cmd, cleanDetail)
	}
	return machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       cmd,
		Host:          host,
		Status:        remoteUnknownDropStatus,
		Verdict:       string(VerdictNotProven),
		ExitCode:      remoteUnknownDropExitCode,
		Reason:        reasonRemoteConnectionLost,
		Message:       msg,
		ElapsedMs:     elapsedMs,
		StartedAt:     now.Add(-time.Duration(elapsedMs) * time.Millisecond).UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Next: &outcomeNext{
			Retryable: false,
			Hint:      fmt.Sprintf("Inspect state on Android device %q before repeating %q; FileDO never auto-retries a mutating call after a transport drop.", host, cmd),
		},
		Data: map[string]interface{}{
			"host":        host,
			"remoteState": remoteStateUnknown,
			"retried":     false,
		},
	}
}

func adbWriteErrorAnswer(opt adbWriteOptions, command, op, hostName, target string, params map[string]interface{}, startedAt time.Time, err error, extraData map[string]interface{}, recordHist bool) machineAnswer {
	elapsedMs := time.Since(startedAt).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		ans := newADBMachineAnswer(command, hostName, startedAt, VerdictStopped, 16, "", err.Error(), "", nil, extraData, nil, 0)
		if recordHist {
			adbWriteHistory(opt, hostName, command, op, target, params, nil, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
		}
		return ans
	}
	ans := adbErrorAnswer(command, hostName, startedAt, err, extraData)
	if allow := jsonRefusalAllowOption(err); allow != "" {
		ans.Next = &outcomeNext{AllowOption: allow, Hint: ans.Message}
	}
	if recordHist {
		adbWriteHistory(opt, hostName, command, op, target, params, nil, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
	}
	return ans
}

func adbWriteUnknownDropAnswer(opt adbWriteOptions, command, op, hostName, target string, params map[string]interface{}, startedAt time.Time, err error, extraData map[string]interface{}) machineAnswer {
	elapsedMs := time.Since(startedAt).Milliseconds()
	ans := adbUnknownDropMachineAnswer(command, hostName, err.Error(), elapsedMs)
	for k, v := range extraData {
		ans.Data[k] = v
	}
	results := map[string]interface{}{
		"remoteState": remoteStateUnknown,
		"retried":     false,
	}
	adbWriteHistory(opt, hostName, command, op, target, params, results, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
	return ans
}

func adbNeedsConfirmationAnswer(command, hostName string, startedAt time.Time, allowOption, msg string, data map[string]interface{}) machineAnswer {
	if data == nil {
		data = map[string]interface{}{}
	}
	data["requiresConfirmation"] = true
	ans := newADBMachineAnswer(command, hostName, startedAt, VerdictNotProven, 10, reasonNeedsConfirmation, msg, "", nil, data, nil, 0)
	ans.Next = &outcomeNext{
		AllowOption: allowOption,
		Hint:        msg,
	}
	return ans
}

// --- Endpoint classification ---

func classifyADBEndpoint(hostName, raw string) (adbEndpoint, error) {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return adbEndpoint{}, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("host %q: path must not be empty", hostName),
		}
	}
	if hasControlChar(raw) {
		return adbEndpoint{}, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("host %q: path %q must not contain control characters", hostName, raw),
		}
	}

	// Explicit local: prefix wins for local Windows paths (including relative ones).
	if len(raw) >= adbEndpointPrefixLen && strings.EqualFold(raw[:adbEndpointPrefixLen], "local:") {
		rest := raw[adbEndpointPrefixLen:]
		if strings.TrimSpace(rest) == "" {
			return adbEndpoint{}, &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("host %q: local path after \"local:\" must not be empty", hostName),
			}
		}
		if err := mcpCheckRemotePath(rest, false); err != nil {
			return adbEndpoint{}, &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("host %q: invalid local path %q: %v", hostName, raw, err),
			}
		}
		abs := rest
		if !filepath.IsAbs(rest) {
			resolved, err := fsx.Abs(rest)
			if err != nil {
				return adbEndpoint{}, &jsonRefusalError{
					code:   10,
					reason: reasonBadArgument,
					err:    fmt.Errorf("host %q: cannot resolve local path %q: %v", hostName, raw, err),
				}
			}
			abs = resolved
		} else {
			abs = filepath.Clean(rest)
		}
		return adbEndpoint{
			Kind:      adbEndpointLocal,
			Raw:       raw,
			LocalPath: abs,
		}, nil
	}

	// Android paths: leading "/" or case-insensitive "run-as:".
	if strings.HasPrefix(raw, "/") || (len(raw) >= adbRunAsPrefixLen && strings.EqualFold(raw[:adbRunAsPrefixLen], "run-as:")) {
		ap, err := parseAndroidPathForHost(hostName, raw)
		if err != nil {
			return adbEndpoint{}, err
		}
		return adbEndpoint{
			Kind:    adbEndpointAndroid,
			Raw:     raw,
			Android: ap,
		}, nil
	}

	// Windows drive-letter absolute path ("X:\..." or "X:/...") or UNC ("\\...").
	isDriveAbs := len(raw) >= 3 && isASCIIAlpha(raw[0]) && raw[1] == ':' && (raw[2] == '\\' || raw[2] == '/')
	isUNC := strings.HasPrefix(raw, `\\`)
	if isDriveAbs || isUNC {
		if err := mcpCheckRemotePath(raw, false); err != nil {
			return adbEndpoint{}, &jsonRefusalError{
				code:   10,
				reason: reasonBadArgument,
				err:    fmt.Errorf("host %q: invalid local path %q: %v", hostName, raw, err),
			}
		}
		norm := filepath.Clean(strings.ReplaceAll(raw, "/", `\`))
		return adbEndpoint{
			Kind:      adbEndpointLocal,
			Raw:       raw,
			LocalPath: norm,
		}, nil
	}

	// Ambiguous bare relative path (or drive-relative X:foo): refuse loudly.
	return adbEndpoint{}, &jsonRefusalError{
		code:   10,
		reason: reasonBadArgument,
		err: fmt.Errorf(
			"host %q: ambiguous path %q; spell Android paths starting with \"/\" or \"run-as:<package>[/<relpath>]\", and local Windows paths with a drive letter (\"X:\\...\"), UNC (\"\\\\server\\share\\...\"), or \"local:<path>\"",
			hostName, raw,
		),
	}
}

func adbEndpointBase(ep adbEndpoint) string {
	if ep.Kind == adbEndpointAndroid {
		if ep.Android.IsApp && ep.Android.Path == "" {
			return ep.Android.RunAs
		}
		b := ep.Android.baseName()
		if b == "/" || b == "." || b == "" {
			return ""
		}
		return b
	}
	trimmed := strings.TrimRight(ep.LocalPath, `\/`)
	if trimmed == "" {
		return ""
	}
	b := filepath.Base(trimmed)
	if b == "." || b == `\` || b == "/" || (len(b) == 2 && b[1] == ':' && isASCIIAlpha(b[0])) {
		return ""
	}
	return b
}

func joinAndroidPOSIXPath(dir, name string) string {
	if dir == "" || dir == "/" {
		return "/" + name
	}
	return path.Clean(strings.TrimRight(dir, "/") + "/" + name)
}

func hasTrailingSlash(p string) bool {
	return strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`)
}

// --- Shared-storage normalization and boundary checks ---

// normalizeAndroidSharedPath collapses "//", resolves "." and "..", and maps
// /sdcard and /storage/self/primary aliases to /storage/emulated/0.
func normalizeAndroidSharedPath(raw string) (string, error) {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return "", errors.New("Android path must not be empty")
	}
	if hasControlChar(raw) {
		return "", errors.New("Android path must not contain control characters")
	}
	if !strings.HasPrefix(raw, "/") {
		return "", fmt.Errorf("Android path %q must start with \"/\"", raw)
	}
	cleaned := path.Clean(raw)
	if !strings.HasPrefix(cleaned, "/") {
		cleaned = "/" + cleaned
	}
	low := strings.ToLower(cleaned)
	switch {
	case low == "/sdcard":
		return "/storage/emulated/0", nil
	case strings.HasPrefix(low, "/sdcard/"):
		return "/storage/emulated/0" + cleaned[len("/sdcard"):], nil
	case low == "/storage/self/primary":
		return "/storage/emulated/0", nil
	case strings.HasPrefix(low, "/storage/self/primary/"):
		return "/storage/emulated/0" + cleaned[len("/storage/self/primary"):], nil
	default:
		return cleaned, nil
	}
}

func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func splitPOSIXSegs(absClean string) []string {
	trimmed := strings.Trim(absClean, "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

// androidSharedStorageRootAndRel returns the canonical shared-storage root and
// relative segments below it. ok is false when absRaw is not at or under an
// allowed shared-storage root. rel is empty when absRaw IS the storage root.
func androidSharedStorageRootAndRel(absRaw string) (root string, rel []string, ok bool) {
	norm, err := normalizeAndroidSharedPath(absRaw)
	if err != nil {
		return "", nil, false
	}
	segs := splitPOSIXSegs(norm)
	if len(segs) < 2 || !strings.EqualFold(segs[0], "storage") {
		return "", nil, false
	}
	vol := strings.ToLower(segs[1])
	if vol == "" || vol == "." || vol == ".." || hasRemoteWildcard(vol) {
		return "", nil, false
	}
	if vol == "self" {
		return "", nil, false
	}
	if vol == "emulated" {
		if len(segs) < 3 || !isASCIIDigits(segs[2]) {
			return "", nil, false
		}
		return "/storage/emulated/" + segs[2], segs[3:], true
	}
	// External volume: /storage/<vol-id>[/...]
	return "/storage/" + segs[1], segs[2:], true
}

func checkAndroidSharedStorageBoundary(host remoteHost, op, rawTarget, resolvedPath string, allowRootForWildcard bool) error {
	if len(rawTarget) >= adbRunAsPrefixLen && strings.EqualFold(rawTarget[:adbRunAsPrefixLen], "run-as:") {
		return &jsonRefusalError{
			code:   10,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refused %s on Android device %q: path %q is inside app-private run-as storage; mutations are allowed only inside shared storage", op, host.Name, rawTarget),
		}
	}
	checkPath := rawTarget
	isResolved := false
	if resolvedPath != "" {
		checkPath = resolvedPath
		isResolved = true
	}
	root, rel, ok := androidSharedStorageRootAndRel(checkPath)
	if !ok {
		if isResolved {
			return &jsonRefusalError{
				code:   10,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refused %s on Android device %q: target %q resolves to %q, which is outside shared storage", op, host.Name, rawTarget, resolvedPath),
			}
		}
		return &jsonRefusalError{
			code:   10,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refused %s on Android device %q: target %q is outside shared storage (allowed: /sdcard/..., /storage/self/primary/..., /storage/emulated/<id>/..., /storage/<vol-id>/...)", op, host.Name, rawTarget),
		}
	}
	if len(rel) == 0 && !allowRootForWildcard {
		if isResolved {
			return &jsonRefusalError{
				code:   10,
				reason: reasonProtectedTarget,
				err:    fmt.Errorf("refused %s on Android device %q: target %q resolves to shared-storage root %q, which cannot be modified or deleted", op, host.Name, rawTarget, root),
			}
		}
		return &jsonRefusalError{
			code:   10,
			reason: reasonProtectedTarget,
			err:    fmt.Errorf("refused %s on Android device %q: %q is a shared-storage root (%s) and cannot be modified or deleted", op, host.Name, rawTarget, root),
		}
	}
	return nil
}

func parseAndroidWildcardPath(raw string) (androidParsedWildcard, error) {
	out := androidParsedWildcard{Raw: raw}
	if raw == "" || strings.TrimSpace(raw) == "" {
		return out, errors.New("path is empty")
	}
	if hasControlChar(raw) {
		return out, errors.New("path contains control characters")
	}
	if !strings.HasPrefix(raw, "/") {
		return out, fmt.Errorf("Android path %q must start with \"/\"", raw)
	}
	rawSegs := strings.Split(raw, "/")
	prefix := make([]string, 0, len(rawSegs))
	inWild := false
	for _, seg := range rawSegs {
		if seg == "" {
			continue
		}
		if !inWild {
			if seg == "." {
				continue
			}
			if seg == ".." {
				if len(prefix) > 0 {
					prefix = prefix[:len(prefix)-1]
				}
				continue
			}
			if hasRemoteWildcard(seg) {
				inWild = true
				out.HasWild = true
				out.WildSegs = append(out.WildSegs, seg)
				continue
			}
			prefix = append(prefix, seg)
			continue
		}
		if seg == "." {
			continue
		}
		if seg == ".." {
			out.UnsafeWildTail = true
			out.WildSegs = append(out.WildSegs, seg)
			continue
		}
		out.WildSegs = append(out.WildSegs, seg)
	}
	prefixClean := "/"
	if len(prefix) > 0 {
		prefixClean = "/" + strings.Join(prefix, "/")
	}
	prefixNorm, err := normalizeAndroidSharedPath(prefixClean)
	if err != nil {
		return out, err
	}
	out.PrefixClean = prefixClean
	out.PrefixNorm = prefixNorm
	out.PrefixSegs = splitPOSIXSegs(prefixNorm)
	return out, nil
}

// --- On-device canonical path probe (readlink -f / realpath / cd -P fallback) ---

// adbCanonicalizeProbeScript resolves each argument to its canonical POSIX path
// on Android, falling back through readlink -f, realpath, and cd -P on the
// nearest existing ancestor. Dangling symlinks and unresolvable paths report
// ERR so callers fail closed.
const adbCanonicalizeProbeScript = `
__resolve_existing() {
  __t=$1
  __out=''
  if command -v readlink >/dev/null 2>&1; then
    __out=$(readlink -f -- "$__t" 2>/dev/null) || __out=''
  fi
  if [ -z "$__out" ] && command -v realpath >/dev/null 2>&1; then
    __out=$(realpath -- "$__t" 2>/dev/null) || __out=''
  fi
  if [ -z "$__out" ]; then
    if [ -d "$__t" ]; then
      __out=$(cd -P -- "$__t" 2>/dev/null && pwd -P) || __out=''
    else
      __d=$(dirname -- "$__t" 2>/dev/null) || __d=''
      __b=$(basename -- "$__t" 2>/dev/null) || __b=''
      if [ -n "$__d" ] && [ -n "$__b" ]; then
        __rd=$(cd -P -- "$__d" 2>/dev/null && pwd -P) || __rd=''
        if [ -n "$__rd" ]; then
          if [ "$__rd" = "/" ]; then
            __out="/$__b"
          else
            __out="$__rd/$__b"
          fi
        fi
      fi
    fi
  fi
  case "$__out" in
    /*) printf '%s' "$__out"; return 0 ;;
    *) return 1 ;;
  esac
}

for __p in "$@"; do
  __exists='0'
  __kind='none'
  __islink='0'
  if [ -L "$__p" ]; then
    __islink='1'
    if [ ! -e "$__p" ]; then
      printf 'ERR\0dangling symlink: %s\0' "$__p"
      continue
    fi
    __exists='1'
    if [ -d "$__p" ]; then
      __kind='dir'
    elif [ -f "$__p" ]; then
      __kind='file'
    else
      __kind='other'
    fi
  elif [ -e "$__p" ]; then
    __exists='1'
    if [ -d "$__p" ]; then
      __kind='dir'
    elif [ -f "$__p" ]; then
      __kind='file'
    else
      __kind='other'
    fi
  fi

  __res=''
  if [ "$__exists" = "1" ]; then
    __res=$(__resolve_existing "$__p") || __res=''
  fi
  if [ -z "$__res" ]; then
    __cur=$__p
    __tail=''
    __bad=''
    while [ -n "$__cur" ]; do
      if [ -L "$__cur" ] && [ ! -e "$__cur" ]; then
        __bad="dangling symlink ancestor: $__cur"
        break
      fi
      if [ -e "$__cur" ]; then
        __anc=$(__resolve_existing "$__cur") || __anc=''
        if [ -z "$__anc" ]; then
          __bad="cannot canonicalize ancestor: $__cur"
          break
        fi
        if [ -z "$__tail" ]; then
          __res=$__anc
        elif [ "$__anc" = "/" ]; then
          __res="/$__tail"
        else
          __res="$__anc/$__tail"
        fi
        break
      fi
      if [ "$__cur" = "/" ]; then
        __bad="root path unavailable"
        break
      fi
      __base=${__cur##*/}
      __parent=${__cur%/*}
      if [ -z "$__parent" ]; then
        __parent='/'
      fi
      if [ -n "$__base" ] && [ "$__base" != "." ]; then
        if [ -z "$__tail" ]; then
          __tail=$__base
        else
          __tail="$__base/$__tail"
        fi
      fi
      __cur=$__parent
    done
    if [ -n "$__bad" ]; then
      printf 'ERR\0%s\0' "$__bad"
      continue
    fi
  fi
  case "$__res" in
    /*) printf 'OK\0%s\0%s\0%s\0%s\0' "$__res" "$__exists" "$__kind" "$__islink" ;;
    *) printf 'ERR\0cannot resolve canonical path for %s\0' "$__p" ;;
  esac
done
`

func androidGuardFailClosed(host remoteHost, op, detail string, cause error) error {
	opName := strings.TrimSpace(op)
	if opName == "" {
		opName = "Android operation"
	}
	msg := fmt.Sprintf("refused %s on Android device %q: could not verify path safety (%s); failing closed", opName, host.Name, detail)
	if cause != nil {
		if isADBErrorKind(cause, adbErrTransportDrop) || isADBErrorKind(cause, adbErrOffline) {
			return exitClassf(15, "%s", msg)
		}
		if isADBErrorKind(cause, adbErrUnauthorized) {
			return exitClassf(12, "%s", msg)
		}
		if isADBErrorKind(cause, adbErrDeviceNotFound) || isADBErrorKind(cause, adbErrNoDevice) {
			return exitClassf(11, "%s", msg)
		}
		if isADBErrorKind(cause, adbErrNotFound) {
			return exitClassf(11, "%s", msg)
		}
	}
	return exitClassf(2, "%s", msg)
}

func (r *adbRunner) canonicalizeAndroidPaths(ctx context.Context, host remoteHost, op string, paths []string) (map[string]androidCanonicalEntry, error) {
	out := make(map[string]androidCanonicalEntry, len(paths))
	if len(paths) == 0 {
		return out, nil
	}
	unique := make([]string, 0, len(paths))
	seen := make(map[string]struct{}, len(paths))
	for _, p := range paths {
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		unique = append(unique, p)
	}
	res, err := r.runShell(ctx, host.Serial, adbCanonicalizeProbeScript, unique...)
	if err != nil {
		return nil, androidGuardFailClosed(host, op, err.Error(), err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = fmt.Sprintf("canonical probe exited with code %d", res.ExitCode)
		}
		return nil, androidGuardFailClosed(host, op, detail, nil)
	}
	fields := splitNULFields(res.Stdout)
	pos := 0
	for _, q := range unique {
		if pos >= len(fields) {
			return nil, androidGuardFailClosed(host, op, fmt.Sprintf("canonical probe omitted result for %q", q), nil)
		}
		switch fields[pos] {
		case "OK":
			if pos+5 > len(fields) {
				return nil, androidGuardFailClosed(host, op, fmt.Sprintf("canonical probe truncated result for %q", q), nil)
			}
			resolved := fields[pos+1]
			existsStr := fields[pos+2]
			kind := fields[pos+3]
			isLinkStr := fields[pos+4]
			pos += 5
			if !strings.HasPrefix(resolved, "/") || hasControlChar(resolved) {
				return nil, androidGuardFailClosed(host, op, fmt.Sprintf("canonical probe returned non-absolute path %q for %q", resolved, q), nil)
			}
			norm, nerr := normalizeAndroidSharedPath(resolved)
			if nerr != nil {
				return nil, androidGuardFailClosed(host, op, nerr.Error(), nerr)
			}
			out[q] = androidCanonicalEntry{
				Query:    q,
				Resolved: norm,
				Exists:   existsStr == "1",
				Kind:     kind,
				IsLink:   isLinkStr == "1",
			}
		case "ERR":
			if pos+2 > len(fields) {
				return nil, androidGuardFailClosed(host, op, fmt.Sprintf("canonical probe truncated error for %q", q), nil)
			}
			detail := strings.TrimSpace(fields[pos+1])
			if detail == "" {
				detail = "canonical path resolution failed"
			}
			return nil, androidGuardFailClosed(host, op, fmt.Sprintf("%s (%q)", detail, q), nil)
		default:
			return nil, androidGuardFailClosed(host, op, fmt.Sprintf("canonical probe returned unexpected tag %q for %q", fields[pos], q), nil)
		}
	}
	if pos != len(fields) {
		return nil, androidGuardFailClosed(host, op, "canonical probe returned unexpected extra records", nil)
	}
	return out, nil
}

// --- Android read-only folder guard ---

type androidROComparable struct {
	configured string
	norm       string
	segs       []string
}

func newAndroidReadOnlyRefusal(host remoteHost, op, readOnlyFolder, target, resolvedTarget string, parentContains, wildcard bool) error {
	opName := strings.TrimSpace(op)
	if opName == "" {
		opName = "Android operation"
	}
	kindWord := "target"
	if wildcard {
		kindWord = "pattern"
	}
	relation := "hits read-only folder"
	if parentContains {
		relation = "contains read-only folder"
	} else if wildcard {
		relation = "can affect read-only folder"
	}
	resolvedNote := ""
	if resolvedTarget != "" && !strings.EqualFold(resolvedTarget, target) {
		resolvedNote = fmt.Sprintf(` (resolved to "%s")`, resolvedTarget)
	}
	msg := fmt.Sprintf(
		`refused %s on Android device "%s": %s "%s"%s %s "%s" (configured in cli-settings.json; no flag lifts this refusal)`,
		opName, host.Name, kindWord, target, resolvedNote, relation, readOnlyFolder,
	)
	return &jsonRefusalError{
		code:   10,
		reason: reasonRemoteReadOnly,
		err: &remoteReadOnlyRefusalError{
			Host:           host.Name,
			ReadOnlyFolder: readOnlyFolder,
			Target:         target,
			ResolvedTarget: resolvedTarget,
			Operation:      opName,
			ParentContains: parentContains,
			Wildcard:       wildcard,
			Message:        msg,
		},
	}
}

// guardAndroidReadOnly enforces host.ReadOnly (merged with cli-settings.json
// entries matching host.Serial) unconditionally on Android POSIX targets.
// Caller flags never lift a refusal. When probeMap is nil and canonical
// resolution is required, guardAndroidReadOnly runs the batched probe itself
// and fails closed on any error.
func (r *adbRunner) guardAndroidReadOnly(ctx context.Context, host remoteHost, op string, targets []androidReadOnlyTarget, probeMap map[string]androidCanonicalEntry) (map[string]androidCanonicalEntry, error) {
	if len(targets) == 0 {
		return probeMap, nil
	}
	var mergedRO []string
	if r != nil {
		mergedRO = r.Config.mergeAndroidReadOnly(host.Serial, host.ReadOnly)
	} else {
		mergedRO = host.ReadOnly
	}
	if len(mergedRO) == 0 {
		return probeMap, nil
	}

	opName := strings.TrimSpace(op)
	if opName == "" {
		opName = "Android operation"
	}

	type roParsed struct {
		configured string
		norm       string
		segs       []string
	}
	roList := make([]roParsed, 0, len(mergedRO))
	roComp := make([]androidROComparable, 0, len(mergedRO))
	for i, rawRO := range mergedRO {
		if strings.TrimSpace(rawRO) == "" || hasControlChar(rawRO) {
			return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("readOnly[%d] entry in %s is empty or invalid", i, cliSettingsFileName), nil)
		}
		norm, err := normalizeAndroidSharedPath(rawRO)
		if err != nil {
			return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("readOnly[%d] %q cannot be parsed: %v", i, rawRO, err), err)
		}
		segs := splitPOSIXSegs(norm)
		roList = append(roList, roParsed{configured: rawRO, norm: norm, segs: segs})
		roComp = append(roComp, androidROComparable{configured: rawRO, norm: norm, segs: segs})
	}

	type parsedTarget struct {
		target androidReadOnlyTarget
		wild   androidParsedWildcard
	}
	parsedTargets := make([]parsedTarget, 0, len(targets))
	needProbe := make([]string, 0, len(roList)+len(targets))
	for _, ro := range roList {
		if probeMap == nil {
			needProbe = append(needProbe, ro.norm)
		} else if _, ok := probeMap[ro.norm]; !ok {
			needProbe = append(needProbe, ro.norm)
		}
	}
	for _, tgt := range targets {
		if len(tgt.Path) >= adbRunAsPrefixLen && strings.EqualFold(tgt.Path[:adbRunAsPrefixLen], "run-as:") {
			return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("target %q uses run-as app-private storage", tgt.Path), nil)
		}
		var pw androidParsedWildcard
		var err error
		if tgt.Wildcard {
			pw, err = parseAndroidWildcardPath(tgt.Path)
			if err != nil {
				return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("target %q cannot be parsed: %v", tgt.Path, err), err)
			}
			if pw.UnsafeWildTail {
				return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("wildcard pattern %q contains '..' after a wildcard", tgt.Path), nil)
			}
		} else {
			norm, nerr := normalizeAndroidSharedPath(tgt.Path)
			if nerr != nil {
				return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("target %q cannot be parsed: %v", tgt.Path, nerr), nerr)
			}
			pw = androidParsedWildcard{
				Raw:         tgt.Path,
				PrefixClean: norm,
				PrefixNorm:  norm,
				PrefixSegs:  splitPOSIXSegs(norm),
			}
		}
		// Immediate lexical refusal before touching device.
		if err := checkAndroidTargetAgainstReadOnly(host, opName, tgt, pw.PrefixSegs, pw.WildSegs, "", roComp); err != nil {
			return probeMap, err
		}
		parsedTargets = append(parsedTargets, parsedTarget{target: tgt, wild: pw})
		if probeMap == nil {
			needProbe = append(needProbe, pw.PrefixNorm)
		} else if _, ok := probeMap[pw.PrefixNorm]; !ok {
			needProbe = append(needProbe, pw.PrefixNorm)
		}
	}

	if len(needProbe) > 0 {
		fetched, err := r.canonicalizeAndroidPaths(ctx, host, opName, needProbe)
		if err != nil {
			return probeMap, err
		}
		if probeMap == nil {
			probeMap = fetched
		} else {
			for k, v := range fetched {
				probeMap[k] = v
			}
		}
	}

	// Add canonicalized forms of configured readOnly folders.
	seenRO := make(map[string]struct{}, len(roComp)*2)
	for _, rc := range roComp {
		seenRO[strings.ToLower(rc.configured+"\x00"+rc.norm)] = struct{}{}
	}
	for _, ro := range roList {
		ce, ok := probeMap[ro.norm]
		if !ok {
			return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("canonical probe omitted readOnly folder %q", ro.configured), nil)
		}
		k := strings.ToLower(ro.configured + "\x00" + ce.Resolved)
		if _, dup := seenRO[k]; !dup {
			seenRO[k] = struct{}{}
			roComp = append(roComp, androidROComparable{
				configured: ro.configured,
				norm:       ce.Resolved,
				segs:       splitPOSIXSegs(ce.Resolved),
			})
		}
	}

	// Check every canonicalized target against all lexical + canonical readOnly entries.
	for _, pt := range parsedTargets {
		ce, ok := probeMap[pt.wild.PrefixNorm]
		if !ok {
			return probeMap, androidGuardFailClosed(host, opName, fmt.Sprintf("canonical probe omitted target %q", pt.target.Path), nil)
		}
		resolvedDisplay := ce.Resolved
		if len(pt.wild.WildSegs) > 0 {
			resolvedDisplay = joinAndroidPOSIXPath(ce.Resolved, strings.Join(pt.wild.WildSegs, "/"))
		}
		if err := checkAndroidTargetAgainstReadOnly(host, opName, pt.target, splitPOSIXSegs(ce.Resolved), pt.wild.WildSegs, resolvedDisplay, roComp); err != nil {
			return probeMap, err
		}
	}
	return probeMap, nil
}

func checkAndroidTargetAgainstReadOnly(host remoteHost, op string, tgt androidReadOnlyTarget, prefixSegs, wildSegs []string, resolvedDisplay string, roList []androidROComparable) error {
	checkParent := tgt.Mode == remoteCheckAtOrUnderAndParent
	for _, ro := range roList {
		if len(wildSegs) > 0 {
			if hit, parentHit := androidWildcardHitsReadOnly(prefixSegs, wildSegs, ro.segs, checkParent); hit {
				return newAndroidReadOnlyRefusal(host, op, ro.configured, tgt.Path, resolvedDisplay, parentHit, true)
			}
			continue
		}
		if androidSegsEqualOrUnder(prefixSegs, ro.segs) {
			return newAndroidReadOnlyRefusal(host, op, ro.configured, tgt.Path, resolvedDisplay, false, false)
		}
		if checkParent && androidSegsStrictAncestor(prefixSegs, ro.segs) {
			return newAndroidReadOnlyRefusal(host, op, ro.configured, tgt.Path, resolvedDisplay, true, false)
		}
	}
	return nil
}

func androidSegEqual(a, b string) bool {
	return strings.EqualFold(a, b)
}

func androidSegsEqualOrUnder(target, ro []string) bool {
	if len(target) < len(ro) {
		return false
	}
	for i := range ro {
		if !androidSegEqual(target[i], ro[i]) {
			return false
		}
	}
	return true
}

func androidSegsStrictAncestor(target, ro []string) bool {
	if len(target) >= len(ro) {
		return false
	}
	for i := range target {
		if !androidSegEqual(target[i], ro[i]) {
			return false
		}
	}
	return true
}

func androidWildcardHitsReadOnly(prefixSegs, wildSegs, roSegs []string, checkParent bool) (hit bool, parentHit bool) {
	if androidSegsEqualOrUnder(prefixSegs, roSegs) {
		return true, false
	}
	if !androidSegsStrictAncestor(prefixSegs, roSegs) {
		return false, false
	}
	patLen := len(prefixSegs) + len(wildSegs)
	limit := min(patLen, len(roSegs))
	for i := len(prefixSegs); i < limit; i++ {
		if !globMatchRunes([]rune(strings.ToLower(wildSegs[i-len(prefixSegs)])), []rune(strings.ToLower(roSegs[i]))) {
			return false, false
		}
	}
	if patLen < len(roSegs) {
		if checkParent {
			return true, true
		}
		return false, false
	}
	return true, false
}

// guardAndroidMutatingTargets enforces shared-storage boundary (lexical +
// canonical on-device resolution) AND guardAndroidReadOnly in one batched
// probe, returning canonicalized entries keyed by normalized path.
func (r *adbRunner) guardAndroidMutatingTargets(ctx context.Context, host remoteHost, op string, targets []androidReadOnlyTarget) (map[string]androidCanonicalEntry, error) {
	if len(targets) == 0 {
		return map[string]androidCanonicalEntry{}, nil
	}
	probePaths := make([]string, 0, len(targets)+len(host.ReadOnly))
	type checked struct {
		tgt  androidReadOnlyTarget
		wild androidParsedWildcard
	}
	list := make([]checked, 0, len(targets))
	for _, tgt := range targets {
		if len(tgt.Path) >= adbRunAsPrefixLen && strings.EqualFold(tgt.Path[:adbRunAsPrefixLen], "run-as:") {
			return nil, checkAndroidSharedStorageBoundary(host, op, tgt.Path, "", false)
		}
		var pw androidParsedWildcard
		var err error
		if tgt.Wildcard {
			pw, err = parseAndroidWildcardPath(tgt.Path)
			if err != nil {
				return nil, &jsonRefusalError{
					code:   10,
					reason: reasonBadArgument,
					err:    fmt.Errorf("host %q: %v", host.Name, err),
				}
			}
			if pw.UnsafeWildTail {
				return nil, &jsonRefusalError{
					code:   10,
					reason: reasonProtectedTarget,
					err:    fmt.Errorf("refused %s on Android device %q: wildcard pattern %q contains '..' after a wildcard", op, host.Name, tgt.Path),
				}
			}
			if berr := checkAndroidSharedStorageBoundary(host, op, tgt.Path, pw.PrefixNorm, true); berr != nil {
				return nil, berr
			}
		} else {
			norm, nerr := normalizeAndroidSharedPath(tgt.Path)
			if nerr != nil {
				return nil, &jsonRefusalError{
					code:   10,
					reason: reasonBadArgument,
					err:    fmt.Errorf("host %q: %v", host.Name, nerr),
				}
			}
			if berr := checkAndroidSharedStorageBoundary(host, op, tgt.Path, norm, false); berr != nil {
				return nil, berr
			}
			pw = androidParsedWildcard{
				Raw:         tgt.Path,
				PrefixClean: norm,
				PrefixNorm:  norm,
				PrefixSegs:  splitPOSIXSegs(norm),
			}
		}
		list = append(list, checked{tgt: tgt, wild: pw})
		probePaths = append(probePaths, pw.PrefixNorm)
	}

	var mergedRO []string
	if r != nil {
		mergedRO = r.Config.mergeAndroidReadOnly(host.Serial, host.ReadOnly)
	} else {
		mergedRO = host.ReadOnly
	}
	for _, rawRO := range mergedRO {
		if norm, err := normalizeAndroidSharedPath(rawRO); err == nil {
			probePaths = append(probePaths, norm)
		}
	}

	probeMap, err := r.canonicalizeAndroidPaths(ctx, host, op, probePaths)
	if err != nil {
		return nil, err
	}
	// Verify every canonicalized target remains strictly inside shared storage
	// (prevents symlink escape from /sdcard/link -> /data or /sdcard).
	for _, item := range list {
		ce, ok := probeMap[item.wild.PrefixNorm]
		if !ok {
			return nil, androidGuardFailClosed(host, op, fmt.Sprintf("canonical probe omitted %q", item.tgt.Path), nil)
		}
		if berr := checkAndroidSharedStorageBoundary(host, op, item.tgt.Path, ce.Resolved, item.tgt.Wildcard); berr != nil {
			return nil, berr
		}
	}
	// Check read-only rules unconditionally against both lexical and canonical paths.
	hostWithRO := host
	hostWithRO.ReadOnly = mergedRO
	if len(mergedRO) > 0 {
		probeMap, err = r.guardAndroidReadOnly(ctx, hostWithRO, op, targets, probeMap)
		if err != nil {
			return nil, err
		}
	}
	return probeMap, nil
}

// --- Temp suffix, local SHA-256, and shell script helpers ---

func adbTempToken() string {
	var b [6]byte
	if _, err := rand.Read(b[:]); err == nil {
		return hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("%d", time.Now().UnixNano())
}

func localFileSHA256(filePath string) (string, int64, error) {
	f, err := os.Open(filePath)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func parseADBExpectSha256(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(strings.ToLower(s), "sha256:") {
		s = strings.TrimSpace(s[len("sha256:"):])
	}
	if !isHexString(s) || len(s) != hashHexLen("sha256") {
		return "", exitClassf(10, "invalid expectSha256 %q: expected 64 hexadecimal characters", raw)
	}
	return formatHashHex("sha256", s), nil
}

func isAndroidSameOrDescendant(srcNorm, dstNorm string) bool {
	srcSegs := splitPOSIXSegs(srcNorm)
	dstSegs := splitPOSIXSegs(dstNorm)
	return androidSegsEqualOrUnder(dstSegs, srcSegs)
}

func isLocalSameOrDescendant(srcAbs, dstAbs string) bool {
	s := strings.ToLower(strings.TrimRight(filepath.Clean(srcAbs), `\/`))
	d := strings.ToLower(strings.TrimRight(filepath.Clean(dstAbs), `\/`))
	if s == d {
		return true
	}
	return strings.HasPrefix(d, s+string(filepath.Separator))
}

func (r *adbRunner) adbMkdirP(ctx context.Context, host remoteHost, dir string) error {
	res, err := r.runShell(ctx, host.Serial, `mkdir -p -- "$1"`, dir)
	if err != nil {
		return adbAnnotateHostError(host.Name, err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		return classifyADBPathReason(host.Name, "", dir, detail)
	}
	return nil
}

func (r *adbRunner) adbRmQuiet(ctx context.Context, host remoteHost, target string) {
	_, _ = r.runShell(ctx, host.Serial, `rm -f -- "$1"`, target)
}

func (r *adbRunner) adbCommitStagedFile(ctx context.Context, host remoteHost, tmpPath, dstPath string, replace bool) error {
	script := `if [ -e "$2" ] || [ -L "$2" ]; then rm -f -- "$1"; exit 17; fi; mv -- "$1" "$2"`
	if replace {
		script = `mv -f -- "$1" "$2"`
	}
	res, err := r.runShell(ctx, host.Serial, script, tmpPath, dstPath)
	if err != nil {
		return adbAnnotateHostError(host.Name, err)
	}
	if res.ExitCode == adbMoveExistsExitCode {
		return &jsonRefusalError{
			code:        10,
			reason:      reasonNeedsConfirmation,
			allowOption: "replace",
			err:         fmt.Errorf("target %q already exists on Android device %q; pass replace to overwrite", dstPath, host.Name),
		}
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		r.adbRmQuiet(ctx, host, tmpPath)
		return classifyADBPathReason(host.Name, "", dstPath, detail)
	}
	return nil
}

func (r *adbRunner) adbExecTransfer(ctx context.Context, host remoteHost, subcmd, srcArg, dstArg string) error {
	if err := validateADBSerial(host.Serial); err != nil {
		return exitClassf(10, "host %q: invalid Android serial %q: %v", host.Name, host.Serial, err)
	}
	args := []string{"-s", host.Serial, subcmd, srcArg, dstArg}
	res, err := r.exec(ctx, args)
	if err != nil {
		return adbAnnotateHostError(host.Name, err)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		classified := classifyADBStderrError(host.Serial, res.ExitCode, detail)
		classified.Message = fmt.Sprintf("host %q: adb %s failed: %s", host.Name, subcmd, classified.Message)
		return classified
	}
	return nil
}

// --- Core single-pair transfer engines ---

type adbTransferResult struct {
	Src       string
	Dst       string
	SizeBytes int64
	Sha256    string
	Status    string // copied, moved, planned, missing, refused, failed, not-run
}

func (r *adbRunner) executeADBCopyPair(
	ctx context.Context,
	host remoteHost,
	srcEP, dstEP adbEndpoint,
	replace, dryRun, createParents, verifySHA bool,
	expectSHA string,
	probeMap map[string]androidCanonicalEntry,
) (res adbTransferResult, mutatingDrop bool, err error) {
	res = adbTransferResult{Src: srcEP.Raw, Dst: dstEP.Raw}
	switch {
	case srcEP.Kind == adbEndpointLocal && dstEP.Kind == adbEndpointAndroid:
		return r.copyLocalToAndroid(ctx, host, srcEP.LocalPath, dstEP.Android.Path, replace, dryRun, createParents, verifySHA, expectSHA, probeMap, res)
	case srcEP.Kind == adbEndpointAndroid && dstEP.Kind == adbEndpointLocal:
		return r.copyAndroidToLocal(ctx, host, srcEP.Android, dstEP.LocalPath, replace, dryRun, createParents, verifySHA, expectSHA, res)
	case srcEP.Kind == adbEndpointAndroid && dstEP.Kind == adbEndpointAndroid:
		return r.copyAndroidToAndroid(ctx, host, srcEP.Android, dstEP.Android.Path, replace, dryRun, createParents, verifySHA, expectSHA, probeMap, res)
	default:
		return res, false, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("host %q: local-to-local copy is not handled through an Android host; omit host for local copy", host.Name),
		}
	}
}

func (r *adbRunner) copyLocalToAndroid(
	ctx context.Context,
	host remoteHost,
	localSrc, remoteDst string,
	replace, dryRun, createParents, verifySHA bool,
	expectSHA string,
	probeMap map[string]androidCanonicalEntry,
	res adbTransferResult,
) (adbTransferResult, bool, error) {
	info, err := os.Stat(localSrc)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			res.Status = "missing"
			return res, false, exitClassf(11, "local source %q does not exist", localSrc)
		}
		res.Status = "failed"
		return res, false, exitClassf(14, "cannot access local source %q: %v", localSrc, err)
	}

	normDst, err := normalizeAndroidSharedPath(remoteDst)
	if err != nil {
		res.Status = "refused"
		return res, false, exitClassf(10, "host %q: %v", host.Name, err)
	}
	res.Dst = normDst
	dstEntry, haveEntry := probeMap[normDst]
	if !haveEntry {
		res.Status = "failed"
		return res, false, androidGuardFailClosed(host, "copy", fmt.Sprintf("canonical probe omitted %q", normDst), nil)
	}
	dstCanonical := dstEntry.Resolved
	res.Dst = dstCanonical

	var localSHA string
	if !info.IsDir() {
		res.SizeBytes = info.Size()
		if expectSHA != "" || verifySHA {
			sha, sz, serr := localFileSHA256(localSrc)
			if serr != nil {
				res.Status = "failed"
				return res, false, exitClassf(14, "cannot read local source %q: %v", localSrc, serr)
			}
			localSHA = sha
			res.SizeBytes = sz
			if expectSHA != "" && !strings.EqualFold(localSHA, expectSHA) {
				res.Status = "refused"
				return res, false, &jsonRefusalError{
					code:   10,
					reason: reasonVerifyMismatch,
					err:    fmt.Errorf("local source %q SHA-256 %s does not match expectSha256 %s", localSrc, localSHA, expectSHA),
				}
			}
		}
	} else if expectSHA != "" {
		res.Status = "refused"
		return res, false, exitClassf(10, "expectSha256 applies to files only; %q is a folder", localSrc)
	}

	if dstEntry.Exists {
		if !info.IsDir() && dstEntry.Kind == "dir" {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot overwrite folder %q with file %q on Android device %q", dstCanonical, localSrc, host.Name)
		}
		if info.IsDir() && dstEntry.Kind != "dir" {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot overwrite non-folder %q with folder %q on Android device %q", dstCanonical, localSrc, host.Name)
		}
		if !replace {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "replace",
				err:         fmt.Errorf("target %q already exists on Android device %q; pass replace to overwrite", dstCanonical, host.Name),
			}
		}
	}

	if dryRun {
		res.Status = "planned"
		if localSHA != "" {
			res.Sha256 = localSHA
		}
		return res, false, nil
	}

	parentDir := path.Dir(dstCanonical)
	if createParents {
		if err := r.adbMkdirP(ctx, host, parentDir); err != nil {
			res.Status = "failed"
			return res, isADBMutatingTransportDrop(err), err
		}
	}

	if info.IsDir() {
		pushSrc := localSrc
		pushDst := dstCanonical
		if dstEntry.Exists {
			// Avoid nesting localSrc/<name> inside an already-existing target folder.
			pushSrc = filepath.Join(localSrc, ".")
		}
		if err := r.adbExecTransfer(ctx, host, "push", pushSrc, pushDst); err != nil {
			res.Status = "failed"
			return res, isADBMutatingTransportDrop(err), err
		}
		res.Status = "copied"
		return res, false, nil
	}

	tmpRemote := joinAndroidPOSIXPath(parentDir, "."+path.Base(dstCanonical)+".filedo-partial-"+adbTempToken())
	if err := r.adbExecTransfer(ctx, host, "push", localSrc, tmpRemote); err != nil {
		if isADBMutatingTransportDrop(err) {
			res.Status = "failed"
			return res, true, err
		}
		r.adbRmQuiet(ctx, host, tmpRemote)
		res.Status = "failed"
		return res, false, err
	}
	if verifySHA {
		remoteSHA, _, herr := r.hashSingleFile(ctx, host, androidPath{Raw: tmpRemote, Path: tmpRemote}, "sha256", res.SizeBytes)
		if herr != nil {
			if isADBMutatingTransportDrop(herr) {
				res.Status = "failed"
				return res, true, herr
			}
			r.adbRmQuiet(ctx, host, tmpRemote)
			res.Status = "failed"
			return res, false, herr
		}
		if !strings.EqualFold(remoteSHA, localSHA) {
			r.adbRmQuiet(ctx, host, tmpRemote)
			res.Status = "failed"
			return res, false, &jsonRefusalError{
				code:   14,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("SHA-256 mismatch after push to %q on Android device %q: expected %s, got %s", dstCanonical, host.Name, localSHA, remoteSHA),
			}
		}
		res.Sha256 = remoteSHA
	} else if localSHA != "" {
		res.Sha256 = localSHA
	}
	if err := r.adbCommitStagedFile(ctx, host, tmpRemote, dstCanonical, replace); err != nil {
		res.Status = "failed"
		return res, isADBMutatingTransportDrop(err), err
	}
	res.Status = "copied"
	return res, false, nil
}

func (r *adbRunner) copyAndroidToLocal(
	ctx context.Context,
	host remoteHost,
	srcAP androidPath,
	localDst string,
	replace, dryRun, createParents, verifySHA bool,
	expectSHA string,
	res adbTransferResult,
) (adbTransferResult, bool, error) {
	sr, err := r.statOne(ctx, host, srcAP)
	if err != nil {
		res.Status = "failed"
		return res, false, err
	}
	switch sr.Status {
	case "missing":
		res.Status = "missing"
		return res, false, exitClassf(11, "%q does not exist on Android device %q", srcAP.displayPath(), host.Name)
	case "err":
		res.Status = "failed"
		return res, false, classifyADBPathReason(host.Name, srcAP.RunAs, srcAP.displayPath(), sr.Reason)
	}

	isDir := sr.Kind == "dir"
	if isDir && expectSHA != "" {
		res.Status = "refused"
		return res, false, exitClassf(10, "expectSha256 applies to files only; %q is a folder", srcAP.displayPath())
	}
	if !isDir {
		res.SizeBytes = sr.Size
	}

	if dstInfo, lerr := os.Lstat(localDst); lerr == nil {
		if !isDir && dstInfo.IsDir() {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot overwrite local folder %q with file %q", localDst, srcAP.displayPath())
		}
		if isDir && !dstInfo.IsDir() {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot overwrite local file %q with folder %q", localDst, srcAP.displayPath())
		}
		if !replace {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "replace",
				err:         fmt.Errorf("local target %q already exists; pass replace to overwrite", localDst),
			}
		}
	} else if !errors.Is(lerr, os.ErrNotExist) {
		res.Status = "failed"
		return res, false, exitClassf(14, "cannot inspect local target %q: %v", localDst, lerr)
	}

	if dryRun {
		res.Status = "planned"
		return res, false, nil
	}

	localParent := filepath.Dir(localDst)
	if createParents {
		if err := os.MkdirAll(localParent, 0o755); err != nil {
			res.Status = "failed"
			return res, false, exitClassf(14, "cannot create local folder %q: %v", localParent, err)
		}
	} else if _, err := os.Stat(localParent); err != nil {
		res.Status = "failed"
		return res, false, exitClassf(11, "local target folder %q does not exist", localParent)
	}

	if srcAP.IsApp {
		return r.pullRunAsToLocal(ctx, host, srcAP, sr, localDst, replace, verifySHA, expectSHA, res)
	}

	if isDir {
		if err := r.adbExecTransfer(ctx, host, "pull", srcAP.shellTarget(), localDst); err != nil {
			res.Status = "failed"
			return res, false, err
		}
		res.Status = "copied"
		return res, false, nil
	}

	tmpLocal := filepath.Join(localParent, "."+filepath.Base(localDst)+".filedo-partial-"+adbTempToken())
	defer func() { _ = os.Remove(tmpLocal) }()

	if err := r.adbExecTransfer(ctx, host, "pull", srcAP.shellTarget(), tmpLocal); err != nil {
		res.Status = "failed"
		return res, false, err
	}
	if expectSHA != "" || verifySHA {
		localSHA, sz, serr := localFileSHA256(tmpLocal)
		if serr != nil {
			res.Status = "failed"
			return res, false, exitClassf(14, "cannot verify pulled file %q: %v", localDst, serr)
		}
		res.SizeBytes = sz
		if expectSHA != "" && !strings.EqualFold(localSHA, expectSHA) {
			res.Status = "failed"
			return res, false, &jsonRefusalError{
				code:   14,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("pulled file %q SHA-256 %s does not match expectSha256 %s", srcAP.displayPath(), localSHA, expectSHA),
			}
		}
		if verifySHA {
			remoteSHA, _, herr := r.hashSingleFile(ctx, host, srcAP, "sha256", sz)
			if herr != nil {
				res.Status = "failed"
				return res, false, herr
			}
			if !strings.EqualFold(remoteSHA, localSHA) {
				res.Status = "failed"
				return res, false, &jsonRefusalError{
					code:   14,
					reason: reasonVerifyMismatch,
					err:    fmt.Errorf("SHA-256 mismatch after pull of %q from Android device %q: remote %s, local %s", srcAP.displayPath(), host.Name, remoteSHA, localSHA),
				}
			}
		}
		res.Sha256 = localSHA
	} else if st, serr := os.Stat(tmpLocal); serr == nil {
		res.SizeBytes = st.Size()
	}

	var rerr error
	if replace {
		rerr = fsx.RenameReplace(tmpLocal, localDst)
	} else {
		rerr = fsx.RenameNoReplace(tmpLocal, localDst)
	}
	if rerr != nil {
		if !replace && errors.Is(rerr, errDestinationExists) {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "replace",
				err:         fmt.Errorf("local target %q already exists; pass replace to overwrite", localDst),
			}
		}
		res.Status = "failed"
		return res, false, exitClassf(14, "cannot finalize local file %q: %v", localDst, rerr)
	}
	res.Status = "copied"
	return res, false, nil
}

func (r *adbRunner) pullRunAsToLocal(
	ctx context.Context,
	host remoteHost,
	srcAP androidPath,
	sr adbStatResult,
	localDst string,
	replace, verifySHA bool,
	expectSHA string,
	res adbTransferResult,
) (adbTransferResult, bool, error) {
	if sr.Kind == "dir" {
		wres, err := r.walkScope(ctx, host, srcAP, 0)
		if err != nil {
			res.Status = "failed"
			return res, false, err
		}
		if err := os.MkdirAll(localDst, 0o755); err != nil {
			res.Status = "failed"
			return res, false, exitClassf(14, "cannot create local folder %q: %v", localDst, err)
		}
		for _, e := range wres.Entries {
			dstPath := filepath.Join(localDst, filepath.FromSlash(e.Rel))
			switch e.Kind {
			case "dir":
				if err := os.MkdirAll(dstPath, 0o755); err != nil {
					res.Status = "failed"
					return res, false, exitClassf(14, "cannot create local folder %q: %v", dstPath, err)
				}
			case "file":
				if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
					res.Status = "failed"
					return res, false, exitClassf(14, "cannot create local folder %q: %v", filepath.Dir(dstPath), err)
				}
				childAP := srcAP.joinChild(e.Rel)
				if _, _, cerr := r.pullRunAsSingleFile(ctx, host, childAP, e.Size, e.ModAt, dstPath, replace, verifySHA, ""); cerr != nil {
					res.Status = "failed"
					return res, false, cerr
				}
			}
		}
		res.Status = "copied"
		return res, false, nil
	}
	return r.pullRunAsSingleFile(ctx, host, srcAP, sr.Size, sr.ModAt, localDst, replace, verifySHA, expectSHA)
}

func (r *adbRunner) pullRunAsSingleFile(
	ctx context.Context,
	host remoteHost,
	srcAP androidPath,
	expectedSize int64,
	modAt time.Time,
	localDst string,
	replace, verifySHA bool,
	expectSHA string,
) (adbTransferResult, bool, error) {
	res := adbTransferResult{Src: srcAP.displayPath(), Dst: localDst, SizeBytes: expectedSize}
	data, err := r.execOutCat(ctx, host, srcAP, expectedSize)
	if err != nil {
		res.Status = "failed"
		return res, false, err
	}
	res.SizeBytes = int64(len(data))
	if expectSHA != "" || verifySHA {
		sum := sha256.Sum256(data)
		localSHA := hex.EncodeToString(sum[:])
		if expectSHA != "" && !strings.EqualFold(localSHA, expectSHA) {
			res.Status = "failed"
			return res, false, &jsonRefusalError{
				code:   14,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("pulled run-as file %q SHA-256 %s does not match expectSha256 %s", srcAP.displayPath(), localSHA, expectSHA),
			}
		}
		if verifySHA {
			remoteSHA, _, herr := r.hashSingleFile(ctx, host, srcAP, "sha256", res.SizeBytes)
			if herr != nil {
				res.Status = "failed"
				return res, false, herr
			}
			if !strings.EqualFold(remoteSHA, localSHA) {
				res.Status = "failed"
				return res, false, &jsonRefusalError{
					code:   14,
					reason: reasonVerifyMismatch,
					err:    fmt.Errorf("SHA-256 mismatch after run-as pull of %q from Android device %q: remote %s, local %s", srcAP.displayPath(), host.Name, remoteSHA, localSHA),
				}
			}
		}
		res.Sha256 = localSHA
	}

	pf, err := fsx.CreatePartialUnique(localDst)
	if err != nil {
		res.Status = "failed"
		return res, false, exitClassf(14, "cannot create staging file for %q: %v", localDst, err)
	}
	defer pf.Abort()
	if _, err := pf.Write(data); err != nil {
		res.Status = "failed"
		return res, false, exitClassf(14, "cannot write staging file for %q: %v", localDst, err)
	}
	if err := pf.Commit(modAt, replace); err != nil {
		if !replace && errors.Is(err, errDestinationExists) {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "replace",
				err:         fmt.Errorf("local target %q already exists; pass replace to overwrite", localDst),
			}
		}
		res.Status = "failed"
		return res, false, exitClassf(14, "cannot finalize local file %q: %v", localDst, err)
	}
	res.Status = "copied"
	return res, false, nil
}

func (r *adbRunner) copyAndroidToAndroid(
	ctx context.Context,
	host remoteHost,
	srcAP androidPath,
	dstRaw string,
	replace, dryRun, createParents, verifySHA bool,
	expectSHA string,
	probeMap map[string]androidCanonicalEntry,
	res adbTransferResult,
) (adbTransferResult, bool, error) {
	if srcAP.IsApp {
		res.Status = "refused"
		return res, false, &jsonRefusalError{
			code:   10,
			reason: reasonBadArgument,
			err:    fmt.Errorf("host %q: on-device copy from run-as path %q is not supported; pull it to a local Windows path instead", host.Name, srcAP.displayPath()),
		}
	}
	normDst, err := normalizeAndroidSharedPath(dstRaw)
	if err != nil {
		res.Status = "refused"
		return res, false, exitClassf(10, "host %q: %v", host.Name, err)
	}
	dstEntry, haveEntry := probeMap[normDst]
	if !haveEntry {
		res.Status = "failed"
		return res, false, androidGuardFailClosed(host, "copy", fmt.Sprintf("canonical probe omitted %q", normDst), nil)
	}
	dstCanonical := dstEntry.Resolved
	res.Dst = dstCanonical

	sr, err := r.statOne(ctx, host, srcAP)
	if err != nil {
		res.Status = "failed"
		return res, false, err
	}
	switch sr.Status {
	case "missing":
		res.Status = "missing"
		return res, false, exitClassf(11, "%q does not exist on Android device %q", srcAP.displayPath(), host.Name)
	case "err":
		res.Status = "failed"
		return res, false, classifyADBPathReason(host.Name, "", srcAP.displayPath(), sr.Reason)
	}

	normSrc, err := normalizeAndroidSharedPath(srcAP.Path)
	if err != nil {
		res.Status = "refused"
		return res, false, exitClassf(10, "host %q: %v", host.Name, err)
	}
	if sr.Kind == "dir" && isAndroidSameOrDescendant(normSrc, dstCanonical) {
		res.Status = "refused"
		return res, false, exitClassf(10, "cannot copy folder %q into itself or its subfolder %q on Android device %q", srcAP.displayPath(), dstCanonical, host.Name)
	}
	if sr.Kind == "dir" && expectSHA != "" {
		res.Status = "refused"
		return res, false, exitClassf(10, "expectSha256 applies to files only; %q is a folder", srcAP.displayPath())
	}
	if sr.Kind != "dir" {
		res.SizeBytes = sr.Size
	}

	var srcSHA string
	if sr.Kind != "dir" && (expectSHA != "" || verifySHA) {
		sha, sz, herr := r.hashSingleFile(ctx, host, srcAP, "sha256", sr.Size)
		if herr != nil {
			res.Status = "failed"
			return res, false, herr
		}
		srcSHA = sha
		res.SizeBytes = sz
		if expectSHA != "" && !strings.EqualFold(srcSHA, expectSHA) {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:   10,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("source %q SHA-256 %s does not match expectSha256 %s", srcAP.displayPath(), srcSHA, expectSHA),
			}
		}
	}

	if dstEntry.Exists {
		if sr.Kind != "dir" && dstEntry.Kind == "dir" {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot overwrite folder %q with file %q on Android device %q", dstCanonical, srcAP.displayPath(), host.Name)
		}
		if sr.Kind == "dir" && dstEntry.Kind != "dir" {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot overwrite non-folder %q with folder %q on Android device %q", dstCanonical, srcAP.displayPath(), host.Name)
		}
		if !replace {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "replace",
				err:         fmt.Errorf("target %q already exists on Android device %q; pass replace to overwrite", dstCanonical, host.Name),
			}
		}
	}

	if dryRun {
		res.Status = "planned"
		if srcSHA != "" {
			res.Sha256 = srcSHA
		}
		return res, false, nil
	}

	parentDir := path.Dir(dstCanonical)
	if createParents {
		if err := r.adbMkdirP(ctx, host, parentDir); err != nil {
			res.Status = "failed"
			return res, isADBMutatingTransportDrop(err), err
		}
	}

	if sr.Kind == "dir" {
		script := `cp -r -- "$1" "$2"`
		if dstEntry.Exists {
			script = `cp -r -- "$1"/. "$2"`
		}
		shellRes, serr := r.runShell(ctx, host.Serial, script, srcAP.shellTarget(), dstCanonical)
		if serr != nil {
			res.Status = "failed"
			return res, isADBMutatingTransportDrop(serr), adbAnnotateHostError(host.Name, serr)
		}
		if shellRes.ExitCode != 0 {
			detail := strings.TrimSpace(string(shellRes.Stderr))
			if detail == "" {
				detail = strings.TrimSpace(string(shellRes.Stdout))
			}
			res.Status = "failed"
			return res, false, classifyADBPathReason(host.Name, "", dstCanonical, detail)
		}
		res.Status = "copied"
		return res, false, nil
	}

	tmpRemote := joinAndroidPOSIXPath(parentDir, "."+path.Base(dstCanonical)+".filedo-partial-"+adbTempToken())
	cpRes, cerr := r.runShell(ctx, host.Serial, `cp -p -- "$1" "$2"`, srcAP.shellTarget(), tmpRemote)
	if cerr != nil {
		res.Status = "failed"
		return res, isADBMutatingTransportDrop(cerr), adbAnnotateHostError(host.Name, cerr)
	}
	if cpRes.ExitCode != 0 {
		detail := strings.TrimSpace(string(cpRes.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(cpRes.Stdout))
		}
		r.adbRmQuiet(ctx, host, tmpRemote)
		res.Status = "failed"
		return res, false, classifyADBPathReason(host.Name, "", dstCanonical, detail)
	}
	if verifySHA {
		dstSHA, _, herr := r.hashSingleFile(ctx, host, androidPath{Raw: tmpRemote, Path: tmpRemote}, "sha256", res.SizeBytes)
		if herr != nil {
			if isADBMutatingTransportDrop(herr) {
				res.Status = "failed"
				return res, true, herr
			}
			r.adbRmQuiet(ctx, host, tmpRemote)
			res.Status = "failed"
			return res, false, herr
		}
		if !strings.EqualFold(dstSHA, srcSHA) {
			r.adbRmQuiet(ctx, host, tmpRemote)
			res.Status = "failed"
			return res, false, &jsonRefusalError{
				code:   14,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("SHA-256 mismatch after on-device copy to %q on Android device %q: expected %s, got %s", dstCanonical, host.Name, srcSHA, dstSHA),
			}
		}
		res.Sha256 = dstSHA
	} else if srcSHA != "" {
		res.Sha256 = srcSHA
	}
	if err := r.adbCommitStagedFile(ctx, host, tmpRemote, dstCanonical, replace); err != nil {
		res.Status = "failed"
		return res, isADBMutatingTransportDrop(err), err
	}
	res.Status = "copied"
	return res, false, nil
}

// --- 1. copy ---

func (r *adbRunner) adbCopy(ctx context.Context, host remoteHost, args map[string]json.RawMessage, opt adbWriteOptions) machineAnswer {
	startedAt := time.Now()
	cmd := adbWriteCommandName(opt, "copy")
	host, err := r.ensureWriteHost(ctx, host)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, err, nil, false)
	}

	rawSources, hasSrc, err := adbArgStringSlice(args, "sources")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, err, nil, false)
	}
	if !hasSrc || len(rawSources) == 0 {
		if single, ok, serr := adbArgString(args, "source"); serr == nil && ok && single != "" {
			rawSources = []string{single}
		} else {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, exitClassf(10, "host %q: copy requires sources", host.Name), nil, false)
		}
	}
	rawDest, hasDest, err := adbArgString(args, "destination")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, err, nil, false)
	}
	rawTo, hasTo, err := adbArgString(args, "to")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, err, nil, false)
	}
	if hasDest && hasTo {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, exitClassf(10, "host %q: give destination or to, not both", host.Name), nil, false)
	}
	if !hasDest && !hasTo {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, exitClassf(10, "host %q: give destination or to", host.Name), nil, false)
	}
	replace, _, err := adbArgBool(args, "replace")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, err, nil, false)
	}
	dryRun, _, err := adbArgBool(args, "dry-run")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, "", nil, startedAt, err, nil, false)
	}

	targetSummary := fmt.Sprintf("%s -> %s", summarizeTargetList(rawSources), firstNonEmpty(rawDest, rawTo))
	params := map[string]interface{}{}
	if hasDest {
		params["destination"] = rawDest
	} else {
		params["to"] = rawTo
	}
	if replace {
		params["replace"] = true
	}
	if dryRun {
		params["dryRun"] = true
	}

	srcEPs := make([]adbEndpoint, 0, len(rawSources))
	for _, s := range rawSources {
		ep, eerr := classifyADBEndpoint(host.Name, s)
		if eerr != nil {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, eerr, nil, true)
		}
		if len(srcEPs) > 0 && ep.Kind != srcEPs[0].Kind {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: cannot mix local and Android sources in one copy call", host.Name), nil, true)
		}
		srcEPs = append(srcEPs, ep)
	}
	dstRaw := rawDest
	if hasTo {
		dstRaw = rawTo
		if len(srcEPs) != 1 {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: to takes one source; use destination for multiple sources", host.Name), nil, true)
		}
		if hasTrailingSlash(rawTo) {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: to is an exact path, not a folder; use destination for a folder", host.Name), nil, true)
		}
	}
	dstEP, err := classifyADBEndpoint(host.Name, dstRaw)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, err, nil, true)
	}
	if srcEPs[0].Kind == adbEndpointLocal && dstEP.Kind == adbEndpointLocal {
		return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: local-to-local copy is not handled through an Android host; omit host for local copy", host.Name), nil, true)
	}

	// Build destination guard list and final destination mapping.
	var probeMap map[string]androidCanonicalEntry
	dstPerSrc := make([]adbEndpoint, len(srcEPs))
	if dstEP.Kind == adbEndpointAndroid {
		if dstEP.Android.IsApp {
			gerr := checkAndroidSharedStorageBoundary(host, "copy", dstEP.Raw, "", false)
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, gerr, nil, true)
		}
		guardTargets := []androidReadOnlyTarget{{
			Path: dstEP.Android.Path,
			Mode: remoteCheckAtOrUnder,
		}}
		if hasTo {
			guardTargets[0].Mode = remoteCheckAtOrUnderAndParent
		}
		for _, sep := range srcEPs {
			if base := adbEndpointBase(sep); base != "" {
				joined := joinAndroidPOSIXPath(dstEP.Android.Path, base)
				guardTargets = append(guardTargets, androidReadOnlyTarget{
					Path: joined,
					Mode: remoteCheckAtOrUnderAndParent,
				})
			}
		}
		probeMap, err = r.guardAndroidMutatingTargets(ctx, host, "copy", guardTargets)
		if err != nil {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, err, nil, true)
		}
		normBase, _ := normalizeAndroidSharedPath(dstEP.Android.Path)
		baseEntry := probeMap[normBase]
		for i, sep := range srcEPs {
			useFolder := hasDest || (hasTo && baseEntry.Exists && baseEntry.Kind == "dir")
			if useFolder {
				base := adbEndpointBase(sep)
				if base == "" {
					return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: cannot derive destination file name from %q", host.Name, sep.Raw), nil, true)
				}
				joined := joinAndroidPOSIXPath(dstEP.Android.Path, base)
				dstPerSrc[i] = adbEndpoint{
					Kind:    adbEndpointAndroid,
					Raw:     joined,
					Android: androidPath{Raw: joined, Path: joined},
				}
			} else {
				dstPerSrc[i] = dstEP
			}
		}
	} else {
		baseInfo, berr := os.Stat(dstEP.LocalPath)
		toIsDir := hasTo && berr == nil && baseInfo.IsDir()
		for i, sep := range srcEPs {
			if hasDest || toIsDir {
				base := adbEndpointBase(sep)
				if base == "" {
					return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: cannot derive destination file name from %q", host.Name, sep.Raw), nil, true)
				}
				joined := filepath.Join(dstEP.LocalPath, base)
				dstPerSrc[i] = adbEndpoint{Kind: adbEndpointLocal, Raw: joined, LocalPath: joined}
			} else {
				dstPerSrc[i] = dstEP
			}
		}
	}

	// Ensure Android target folder exists for folder destinations (unless dry-run).
	if !dryRun && dstEP.Kind == adbEndpointAndroid && hasDest {
		normBase, _ := normalizeAndroidSharedPath(dstEP.Android.Path)
		baseEntry := probeMap[normBase]
		if !baseEntry.Exists {
			if err := r.adbMkdirP(ctx, host, baseEntry.Resolved); err != nil {
				if isADBMutatingTransportDrop(err) {
					return adbWriteUnknownDropAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, err, nil)
				}
				return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, err, nil, true)
			}
		}
	}
	if !dryRun && dstEP.Kind == adbEndpointLocal && hasDest {
		if err := os.MkdirAll(dstEP.LocalPath, 0o755); err != nil {
			return adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, exitClassf(14, "cannot create local folder %q: %v", dstEP.LocalPath, err), nil, true)
		}
	}

	files := make([]mapFromResult, 0, len(srcEPs))
	var copiedBytes int64
	copiedCount := 0
	var firstErr error
	for i, sep := range srcEPs {
		tr, mutDrop, terr := r.executeADBCopyPair(ctx, host, sep, dstPerSrc[i], replace, dryRun, false, false, "", probeMap)
		row := mapFromResult{
			Src:       tr.Src,
			Dst:       tr.Dst,
			SizeBytes: tr.SizeBytes,
			Sha256:    tr.Sha256,
			Status:    tr.Status,
		}
		if terr != nil {
			row.Error = terr.Error()
			files = append(files, row)
			if mutDrop {
				return adbWriteUnknownDropAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, terr, map[string]interface{}{"files": files})
			}
			if firstErr == nil {
				firstErr = terr
			}
			continue
		}
		copiedCount++
		copiedBytes += tr.SizeBytes
		files = append(files, row)
	}

	elapsedMs := time.Since(startedAt).Milliseconds()
	nums := map[string]interface{}{
		"items":       len(srcEPs),
		"itemsCopied": copiedCount,
		"itemsFailed": len(srcEPs) - copiedCount,
		"copiedBytes": copiedBytes,
	}
	data := map[string]interface{}{
		"dryRun": dryRun,
		"files":  files,
	}
	if firstErr != nil {
		ans := adbWriteErrorAnswer(opt, cmd, "copy", host.Name, targetSummary, params, startedAt, firstErr, data, true)
		ans.Numbers = nums
		return ans
	}
	adbWriteHistory(opt, host.Name, cmd, "copy", targetSummary, params, nums, fmt.Sprintf("copied %d item(s)", copiedCount), 0, string(VerdictDone), "", "", elapsedMs)
	return newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
}

// --- 2. copy_batch ---

func (r *adbRunner) adbCopyBatch(ctx context.Context, host remoteHost, args map[string]json.RawMessage, opt adbWriteOptions) machineAnswer {
	return r.adbBatchTransfer(ctx, host, false, args, opt)
}

// --- 3. move ---

func (r *adbRunner) adbMove(ctx context.Context, host remoteHost, args map[string]json.RawMessage, opt adbWriteOptions) machineAnswer {
	startedAt := time.Now()
	cmd := adbWriteCommandName(opt, "move")
	host, err := r.ensureWriteHost(ctx, host)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}

	rawSources, hasSrc, err := adbArgStringSlice(args, "sources")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}
	if !hasSrc || len(rawSources) == 0 {
		if single, ok, serr := adbArgString(args, "source"); serr == nil && ok && single != "" {
			rawSources = []string{single}
		} else {
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, exitClassf(10, "host %q: move requires sources", host.Name), nil, false)
		}
	}
	rawDest, hasDest, err := adbArgString(args, "destination")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}
	rawTo, hasTo, err := adbArgString(args, "to")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}
	if hasDest && hasTo {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, exitClassf(10, "host %q: give destination or to, not both", host.Name), nil, false)
	}
	if !hasDest && !hasTo {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, exitClassf(10, "host %q: give destination or to", host.Name), nil, false)
	}
	replace, _, err := adbArgBool(args, "replace")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}
	yes, _, err := adbArgBool(args, "yes")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}
	dryRun, _, err := adbArgBool(args, "dry-run")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, "", nil, startedAt, err, nil, false)
	}

	targetSummary := fmt.Sprintf("%s -> %s", summarizeTargetList(rawSources), firstNonEmpty(rawDest, rawTo))
	params := map[string]interface{}{}
	if hasDest {
		params["destination"] = rawDest
	} else {
		params["to"] = rawTo
	}
	if replace {
		params["replace"] = true
	}
	if yes {
		params["yes"] = true
	}
	if dryRun {
		params["dryRun"] = true
	}

	srcEPs := make([]adbEndpoint, 0, len(rawSources))
	for _, s := range rawSources {
		ep, eerr := classifyADBEndpoint(host.Name, s)
		if eerr != nil {
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, eerr, nil, true)
		}
		if ep.Kind != adbEndpointAndroid {
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: Android move supports shared-storage paths only; use copy then delete for cross-device moves (%q)", host.Name, s), nil, true)
		}
		srcEPs = append(srcEPs, ep)
	}
	dstRaw := rawDest
	if hasTo {
		dstRaw = rawTo
		if len(srcEPs) != 1 {
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: to takes one source; use destination for multiple sources", host.Name), nil, true)
		}
		if hasTrailingSlash(rawTo) {
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: to is an exact path, not a folder; use destination for a folder", host.Name), nil, true)
		}
	}
	dstEP, err := classifyADBEndpoint(host.Name, dstRaw)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, err, nil, true)
	}
	if dstEP.Kind != adbEndpointAndroid {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: Android move supports shared-storage paths only; use copy then delete for cross-device moves (%q)", host.Name, dstRaw), nil, true)
	}

	// Unconditional shared-storage + read-only guard on ALL sources (with
	// parent-contains) and destinations BEFORE confirmation or dry-run.
	guardTargets := make([]androidReadOnlyTarget, 0, len(srcEPs)*2+2)
	for _, sep := range srcEPs {
		if sep.Android.IsApp {
			gerr := checkAndroidSharedStorageBoundary(host, "move", sep.Raw, "", false)
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, gerr, nil, true)
		}
		guardTargets = append(guardTargets, androidReadOnlyTarget{
			Path:     sep.Android.Path,
			Mode:     remoteCheckAtOrUnderAndParent,
			Wildcard: hasRemoteWildcard(sep.Android.Path),
		})
	}
	if dstEP.Android.IsApp {
		gerr := checkAndroidSharedStorageBoundary(host, "move", dstEP.Raw, "", false)
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, gerr, nil, true)
	}
	dstMode := remoteCheckAtOrUnder
	if hasTo {
		dstMode = remoteCheckAtOrUnderAndParent
	}
	guardTargets = append(guardTargets, androidReadOnlyTarget{
		Path: dstEP.Android.Path,
		Mode: dstMode,
	})
	for _, sep := range srcEPs {
		if hasRemoteWildcard(sep.Android.Path) {
			continue
		}
		if base := adbEndpointBase(sep); base != "" {
			guardTargets = append(guardTargets, androidReadOnlyTarget{
				Path: joinAndroidPOSIXPath(dstEP.Android.Path, base),
				Mode: remoteCheckAtOrUnderAndParent,
			})
		}
	}

	probeMap, err := r.guardAndroidMutatingTargets(ctx, host, "move", guardTargets)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, err, nil, true)
	}

	// Confirmation gate runs strictly AFTER safety guards.
	if !yes && !dryRun {
		msg := fmt.Sprintf("moving on Android device %q does not use the Recycle Bin; pass yes to proceed without a prompt", host.Name)
		ans := adbNeedsConfirmationAnswer(cmd, host.Name, startedAt, "yes", msg, map[string]interface{}{
			"sources":     rawSources,
			"destination": firstNonEmpty(rawDest, rawTo),
		})
		adbWriteHistory(opt, host.Name, cmd, "move", targetSummary, params, nil, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, time.Since(startedAt).Milliseconds())
		return ans
	}

	// Expand wildcard sources safely in Go via walkScope + globMatchRunes.
	type movePair struct {
		srcRaw  string
		srcNorm string
		dstRaw  string
	}
	var pairs []movePair
	normBase, _ := normalizeAndroidSharedPath(dstEP.Android.Path)
	baseEntry := probeMap[normBase]
	for _, sep := range srcEPs {
		if hasRemoteWildcard(sep.Android.Path) {
			if !hasDest {
				return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: wildcard source %q requires destination folder", host.Name, sep.Raw), nil, true)
			}
			matched, merr := r.expandAndroidWildcard(ctx, host, "move", sep.Android.Path, probeMap)
			if merr != nil {
				return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, merr, nil, true)
			}
			if len(matched) == 0 {
				return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(11, "no items matched %q on Android device %q", sep.Raw, host.Name), nil, true)
			}
			// Guard expanded literal paths + their destinations before mutating.
			expGuard := make([]androidReadOnlyTarget, 0, len(matched)*2)
			for _, m := range matched {
				expGuard = append(expGuard,
					androidReadOnlyTarget{Path: m, Mode: remoteCheckAtOrUnderAndParent},
					androidReadOnlyTarget{Path: joinAndroidPOSIXPath(dstEP.Android.Path, path.Base(m)), Mode: remoteCheckAtOrUnderAndParent},
				)
			}
			expProbe, gerr := r.guardAndroidMutatingTargets(ctx, host, "move", expGuard)
			if gerr != nil {
				return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, gerr, nil, true)
			}
			for k, v := range expProbe {
				probeMap[k] = v
			}
			for _, m := range matched {
				pairs = append(pairs, movePair{
					srcRaw:  m,
					srcNorm: m,
					dstRaw:  joinAndroidPOSIXPath(dstEP.Android.Path, path.Base(m)),
				})
			}
			continue
		}
		normSrc, _ := normalizeAndroidSharedPath(sep.Android.Path)
		useFolder := hasDest || (hasTo && baseEntry.Exists && baseEntry.Kind == "dir")
		dstPath := dstEP.Android.Path
		if useFolder {
			base := adbEndpointBase(sep)
			if base == "" {
				return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: cannot derive destination name from %q", host.Name, sep.Raw), nil, true)
			}
			dstPath = joinAndroidPOSIXPath(dstEP.Android.Path, base)
		}
		pairs = append(pairs, movePair{srcRaw: sep.Raw, srcNorm: normSrc, dstRaw: dstPath})
	}

	if !dryRun && hasDest && !baseEntry.Exists {
		if err := r.adbMkdirP(ctx, host, baseEntry.Resolved); err != nil {
			if isADBMutatingTransportDrop(err) {
				return adbWriteUnknownDropAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, err, nil)
			}
			return adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, err, nil, true)
		}
	}

	files := make([]mapFromResult, 0, len(pairs))
	movedCount := 0
	var firstErr error
	for _, p := range pairs {
		tr, mutDrop, terr := r.executeAndroidMovePair(ctx, host, p.srcNorm, p.dstRaw, replace, dryRun, false, false, "", probeMap)
		row := mapFromResult{
			Src:       tr.Src,
			Dst:       tr.Dst,
			SizeBytes: tr.SizeBytes,
			Sha256:    tr.Sha256,
			Status:    tr.Status,
		}
		if terr != nil {
			row.Error = terr.Error()
			files = append(files, row)
			if mutDrop {
				return adbWriteUnknownDropAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, terr, map[string]interface{}{"files": files})
			}
			if firstErr == nil {
				firstErr = terr
			}
			continue
		}
		movedCount++
		files = append(files, row)
	}

	elapsedMs := time.Since(startedAt).Milliseconds()
	nums := map[string]interface{}{
		"items":       len(pairs),
		"itemsMoved":  movedCount,
		"itemsFailed": len(pairs) - movedCount,
	}
	data := map[string]interface{}{
		"dryRun": dryRun,
		"files":  files,
	}
	if firstErr != nil {
		ans := adbWriteErrorAnswer(opt, cmd, "move", host.Name, targetSummary, params, startedAt, firstErr, data, true)
		ans.Numbers = nums
		return ans
	}
	adbWriteHistory(opt, host.Name, cmd, "move", targetSummary, params, nums, fmt.Sprintf("moved %d item(s)", movedCount), 0, string(VerdictDone), "", "", elapsedMs)
	return newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
}

func (r *adbRunner) executeAndroidMovePair(
	ctx context.Context,
	host remoteHost,
	srcNorm, dstRaw string,
	replace, dryRun, createParents, verifySHA bool,
	expectSHA string,
	probeMap map[string]androidCanonicalEntry,
) (adbTransferResult, bool, error) {
	res := adbTransferResult{Src: srcNorm, Dst: dstRaw}
	dstNorm, err := normalizeAndroidSharedPath(dstRaw)
	if err != nil {
		res.Status = "refused"
		return res, false, exitClassf(10, "host %q: %v", host.Name, err)
	}
	srcEntry, okSrc := probeMap[srcNorm]
	dstEntry, okDst := probeMap[dstNorm]
	if !okSrc || !okDst {
		res.Status = "failed"
		return res, false, androidGuardFailClosed(host, "move", fmt.Sprintf("canonical probe omitted %q or %q", srcNorm, dstNorm), nil)
	}
	srcCanonical := srcEntry.Resolved
	dstCanonical := dstEntry.Resolved
	res.Src = srcCanonical
	res.Dst = dstCanonical

	if !srcEntry.Exists {
		res.Status = "missing"
		return res, false, exitClassf(11, "%q does not exist on Android device %q", srcCanonical, host.Name)
	}
	if srcEntry.Kind == "dir" && isAndroidSameOrDescendant(srcCanonical, dstCanonical) {
		res.Status = "refused"
		return res, false, exitClassf(10, "cannot move folder %q into itself or its subfolder %q on Android device %q", srcCanonical, dstCanonical, host.Name)
	}
	if srcEntry.Kind == "dir" && expectSHA != "" {
		res.Status = "refused"
		return res, false, exitClassf(10, "expectSha256 applies to files only; %q is a folder", srcCanonical)
	}

	var srcSHA string
	if srcEntry.Kind != "dir" && (expectSHA != "" || verifySHA) {
		sha, sz, herr := r.hashSingleFile(ctx, host, androidPath{Raw: srcCanonical, Path: srcCanonical}, "sha256", -1)
		if herr != nil {
			res.Status = "failed"
			return res, false, herr
		}
		srcSHA = sha
		res.SizeBytes = sz
		if expectSHA != "" && !strings.EqualFold(srcSHA, expectSHA) {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:   10,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("source %q SHA-256 %s does not match expectSha256 %s", srcCanonical, srcSHA, expectSHA),
			}
		}
	}

	if dstEntry.Exists && !strings.EqualFold(srcCanonical, dstCanonical) {
		if srcEntry.Kind != "dir" && dstEntry.Kind == "dir" {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot replace folder %q with file %q on Android device %q", dstCanonical, srcCanonical, host.Name)
		}
		if srcEntry.Kind == "dir" && dstEntry.Kind != "dir" {
			res.Status = "refused"
			return res, false, exitClassf(10, "cannot replace non-folder %q with folder %q on Android device %q", dstCanonical, srcCanonical, host.Name)
		}
		if !replace {
			res.Status = "refused"
			return res, false, &jsonRefusalError{
				code:        10,
				reason:      reasonNeedsConfirmation,
				allowOption: "replace",
				err:         fmt.Errorf("target %q already exists on Android device %q; pass replace to overwrite", dstCanonical, host.Name),
			}
		}
	}

	if dryRun {
		res.Status = "planned"
		if srcSHA != "" {
			res.Sha256 = srcSHA
		}
		return res, false, nil
	}

	if createParents {
		if err := r.adbMkdirP(ctx, host, path.Dir(dstCanonical)); err != nil {
			res.Status = "failed"
			return res, isADBMutatingTransportDrop(err), err
		}
	}

	if dstEntry.Exists && strings.EqualFold(srcCanonical, dstCanonical) {
		res.Status = "moved"
		if srcSHA != "" {
			res.Sha256 = srcSHA
		}
		return res, false, nil
	}
	script := `if [ -e "$2" ] || [ -L "$2" ]; then exit 17; fi; mv -- "$1" "$2"`
	if replace {
		script = `mv -f -- "$1" "$2"`
	}
	mvRes, merr := r.runShell(ctx, host.Serial, script, srcCanonical, dstCanonical)
	if merr != nil {
		res.Status = "failed"
		return res, isADBMutatingTransportDrop(merr), adbAnnotateHostError(host.Name, merr)
	}
	if mvRes.ExitCode == adbMoveExistsExitCode {
		res.Status = "refused"
		return res, false, &jsonRefusalError{
			code:        10,
			reason:      reasonNeedsConfirmation,
			allowOption: "replace",
			err:         fmt.Errorf("target %q already exists on Android device %q; pass replace to overwrite", dstCanonical, host.Name),
		}
	}
	if mvRes.ExitCode != 0 {
		detail := strings.TrimSpace(string(mvRes.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(mvRes.Stdout))
		}
		res.Status = "failed"
		return res, false, classifyADBPathReason(host.Name, "", dstCanonical, detail)
	}
	if verifySHA && srcEntry.Kind != "dir" {
		dstSHA, sz, herr := r.hashSingleFile(ctx, host, androidPath{Raw: dstCanonical, Path: dstCanonical}, "sha256", res.SizeBytes)
		if herr != nil {
			res.Status = "failed"
			return res, isADBMutatingTransportDrop(herr), herr
		}
		res.SizeBytes = sz
		if !strings.EqualFold(dstSHA, srcSHA) {
			res.Status = "failed"
			return res, false, &jsonRefusalError{
				code:   14,
				reason: reasonVerifyMismatch,
				err:    fmt.Errorf("SHA-256 mismatch after move to %q on Android device %q: expected %s, got %s", dstCanonical, host.Name, srcSHA, dstSHA),
			}
		}
		res.Sha256 = dstSHA
	} else if srcSHA != "" {
		res.Sha256 = srcSHA
	}
	res.Status = "moved"
	return res, false, nil
}

// --- 4. move_batch ---

func (r *adbRunner) adbMoveBatch(ctx context.Context, host remoteHost, args map[string]json.RawMessage, opt adbWriteOptions) machineAnswer {
	return r.adbBatchTransfer(ctx, host, true, args, opt)
}

func (r *adbRunner) adbBatchTransfer(ctx context.Context, host remoteHost, isMove bool, args map[string]json.RawMessage, opt adbWriteOptions) machineAnswer {
	startedAt := time.Now()
	op := "copy"
	if isMove {
		op = "move"
	}
	cmd := adbWriteCommandName(opt, op)
	host, err := r.ensureWriteHost(ctx, host)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, err, nil, false)
	}

	rawItems, ok := args["items"]
	if !ok {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, exitClassf(10, "host %q: %s_batch requires items", host.Name, op), nil, false)
	}
	var rows []mapFromRow
	if err := json.Unmarshal(rawItems, &rows); err != nil || len(rows) == 0 {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, exitClassf(10, "host %q: items must be a non-empty list of {src, dst, expectSha256}", host.Name), nil, false)
	}

	createParents, _, err := adbArgBool(args, "create-parents")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, err, nil, false)
	}
	replace, _, err := adbArgBool(args, "replace")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, err, nil, false)
	}
	verifySHA, _, err := adbArgBool(args, "verify-sha256")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, err, nil, false)
	}
	dryRun, _, err := adbArgBool(args, "dry-run")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, err, nil, false)
	}
	yes := false
	if isMove {
		yes, _, err = adbArgBool(args, "yes")
		if err != nil {
			return adbWriteErrorAnswer(opt, cmd, op, host.Name, "", nil, startedAt, err, nil, false)
		}
	}

	summary := fmt.Sprintf("%s -> %s", rows[0].Src, rows[0].Dst)
	if len(rows) > 1 {
		summary = fmt.Sprintf("%s (+%d more)", summary, len(rows)-1)
	}
	params := map[string]interface{}{"pairCount": len(rows)}
	if createParents {
		params["createParents"] = true
	}
	if replace {
		params["replace"] = true
	}
	if verifySHA {
		params["verifySha256"] = true
	}
	if dryRun {
		params["dryRun"] = true
	}
	if isMove && yes {
		params["yes"] = true
	}

	type validatedPair struct {
		src       adbEndpoint
		dst       adbEndpoint
		expectSHA string
	}
	validated := make([]validatedPair, 0, len(rows))
	var guardTargets []androidReadOnlyTarget

	// Validate ALL pairs before the first write or confirmation prompt.
	for i, row := range rows {
		sep, serr := classifyADBEndpoint(host.Name, row.Src)
		if serr != nil {
			return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, serr, nil, true)
		}
		dep, derr := classifyADBEndpoint(host.Name, row.Dst)
		if derr != nil {
			return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, derr, nil, true)
		}
		if hasTrailingSlash(row.Dst) {
			return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, exitClassf(10, "host %q: items[%d].dst %q must be an exact target path", host.Name, i, row.Dst), nil, true)
		}
		expectSHA, herr := parseADBExpectSha256(row.ExpectSha256)
		if herr != nil {
			return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, herr, nil, true)
		}
		if isMove {
			if sep.Kind != adbEndpointAndroid || dep.Kind != adbEndpointAndroid {
				return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, exitClassf(10, "host %q: move_batch pair %d supports Android shared-storage paths only", host.Name, i), nil, true)
			}
			if sep.Android.IsApp {
				return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, checkAndroidSharedStorageBoundary(host, op, sep.Raw, "", false), nil, true)
			}
			if dep.Android.IsApp {
				return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, checkAndroidSharedStorageBoundary(host, op, dep.Raw, "", false), nil, true)
			}
			guardTargets = append(guardTargets,
				androidReadOnlyTarget{Path: sep.Android.Path, Mode: remoteCheckAtOrUnderAndParent},
				androidReadOnlyTarget{Path: dep.Android.Path, Mode: remoteCheckAtOrUnderAndParent},
			)
		} else {
			if sep.Kind == adbEndpointLocal && dep.Kind == adbEndpointLocal {
				return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, exitClassf(10, "host %q: items[%d] is local-to-local; omit host for local copy", host.Name, i), nil, true)
			}
			if dep.Kind == adbEndpointAndroid {
				if dep.Android.IsApp {
					return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, checkAndroidSharedStorageBoundary(host, op, dep.Raw, "", false), nil, true)
				}
				guardTargets = append(guardTargets, androidReadOnlyTarget{Path: dep.Android.Path, Mode: remoteCheckAtOrUnderAndParent})
			}
		}
		validated = append(validated, validatedPair{src: sep, dst: dep, expectSHA: expectSHA})
	}

	var probeMap map[string]androidCanonicalEntry
	if len(guardTargets) > 0 {
		probeMap, err = r.guardAndroidMutatingTargets(ctx, host, op, guardTargets)
		if err != nil {
			return adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, err, nil, true)
		}
	}

	if isMove && !yes && !dryRun {
		msg := fmt.Sprintf("moving on Android device %q does not use the Recycle Bin; pass yes to proceed without a prompt", host.Name)
		ans := adbNeedsConfirmationAnswer(cmd, host.Name, startedAt, "yes", msg, map[string]interface{}{"pairCount": len(rows)})
		adbWriteHistory(opt, host.Name, cmd, op, summary, params, nil, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, time.Since(startedAt).Milliseconds())
		return ans
	}

	files := make([]mapFromResult, 0, len(validated))
	doneCount := 0
	var totalBytes int64
	var firstErr error
	for i, vp := range validated {
		var (
			tr      adbTransferResult
			mutDrop bool
			terr    error
		)
		if isMove {
			normSrc, _ := normalizeAndroidSharedPath(vp.src.Android.Path)
			tr, mutDrop, terr = r.executeAndroidMovePair(ctx, host, normSrc, vp.dst.Android.Path, replace, dryRun, createParents, verifySHA, vp.expectSHA, probeMap)
		} else {
			tr, mutDrop, terr = r.executeADBCopyPair(ctx, host, vp.src, vp.dst, replace, dryRun, createParents, verifySHA, vp.expectSHA, probeMap)
		}
		row := mapFromResult{
			Src:       tr.Src,
			Dst:       tr.Dst,
			SizeBytes: tr.SizeBytes,
			Sha256:    tr.Sha256,
			Status:    tr.Status,
		}
		if terr != nil {
			row.Error = terr.Error()
			files = append(files, row)
			if mutDrop {
				for j := i + 1; j < len(validated); j++ {
					files = append(files, mapFromResult{
						Src:    validated[j].src.Raw,
						Dst:    validated[j].dst.Raw,
						Status: "not-run",
					})
				}
				return adbWriteUnknownDropAnswer(opt, cmd, op, host.Name, summary, params, startedAt, terr, map[string]interface{}{"files": files})
			}
			if firstErr == nil {
				firstErr = terr
			}
			continue
		}
		doneCount++
		totalBytes += tr.SizeBytes
		files = append(files, row)
	}

	elapsedMs := time.Since(startedAt).Milliseconds()
	countKey := "itemsCopied"
	verbWord := "copied"
	if isMove {
		countKey = "itemsMoved"
		verbWord = "moved"
	}
	nums := map[string]interface{}{
		"items":       len(validated),
		countKey:      doneCount,
		"itemsFailed": len(validated) - doneCount,
		"totalBytes":  totalBytes,
	}
	data := map[string]interface{}{
		"dryRun": dryRun,
		"files":  files,
	}
	if firstErr != nil {
		ans := adbWriteErrorAnswer(opt, cmd, op, host.Name, summary, params, startedAt, firstErr, data, true)
		ans.Numbers = nums
		return ans
	}
	adbWriteHistory(opt, host.Name, cmd, op, summary, params, nums, fmt.Sprintf("%s %d pair(s)", verbWord, doneCount), 0, string(VerdictDone), "", "", elapsedMs)
	return newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
}

// --- 5. delete ---

func (r *adbRunner) expandAndroidWildcard(ctx context.Context, host remoteHost, op, pattern string, probeMap map[string]androidCanonicalEntry) ([]string, error) {
	pw, err := parseAndroidWildcardPath(pattern)
	if err != nil {
		return nil, exitClassf(10, "host %q: %v", host.Name, err)
	}
	parent := pw.PrefixNorm
	if ce, ok := probeMap[pw.PrefixNorm]; ok && ce.Resolved != "" {
		parent = ce.Resolved
	}
	depth := len(pw.WildSegs)
	wres, err := r.walkScope(ctx, host, androidPath{Raw: parent, Path: parent}, depth)
	if err != nil {
		return nil, err
	}
	if wres.Header.Kind == "missing" {
		return nil, nil
	}
	if wres.Header.Kind == "err" {
		return nil, classifyADBPathReason(host.Name, "", parent, wres.Header.Detail)
	}
	if wres.Header.Kind != "dir" {
		return nil, nil
	}
	var matched []string
	for _, e := range wres.Entries {
		relSegs := splitPOSIXSegs(e.Rel)
		if len(relSegs) != len(pw.WildSegs) {
			continue
		}
		ok := true
		for i := range pw.WildSegs {
			if !globMatchRunes([]rune(strings.ToLower(pw.WildSegs[i])), []rune(strings.ToLower(relSegs[i]))) {
				ok = false
				break
			}
		}
		if ok {
			matched = append(matched, joinAndroidPOSIXPath(parent, e.Rel))
		}
	}
	sort.Strings(matched)
	return matched, nil
}

func (r *adbRunner) adbDelete(ctx context.Context, host remoteHost, args map[string]json.RawMessage, opt adbWriteOptions) machineAnswer {
	startedAt := time.Now()
	cmd := adbWriteCommandName(opt, "delete")
	host, err := r.ensureWriteHost(ctx, host)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, err, nil, false)
	}

	rawVal, hasPaths := adbArgKeyFallback(args, "paths", "path")
	if !hasPaths {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, exitClassf(10, "host %q: delete requires paths", host.Name), nil, false)
	}
	tmpArgs := map[string]json.RawMessage{"paths": rawVal}
	rawPaths, ok, err := adbArgStringSlice(tmpArgs, "paths")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, err, nil, false)
	}
	if !ok || len(rawPaths) == 0 {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, exitClassf(10, "host %q: delete requires at least one path", host.Name), nil, false)
	}

	yes, _, err := adbArgBool(args, "yes")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, err, nil, false)
	}
	dryRun, _, err := adbArgBool(args, "dry-run")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, err, nil, false)
	}
	allowMissing, _, err := adbArgBool(args, "allow-missing")
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, "", nil, startedAt, err, nil, false)
	}

	targetSummary := summarizeTargetList(rawPaths)
	params := map[string]interface{}{}
	if yes {
		params["yes"] = true
	}
	if dryRun {
		params["dryRun"] = true
	}
	if allowMissing {
		params["allowMissing"] = true
	}

	// Unconditional shared-storage + read-only guard FIRST (before yes,
	// dry-run, and allow-missing).
	guardTargets := make([]androidReadOnlyTarget, 0, len(rawPaths))
	for _, p := range rawPaths {
		if strings.TrimSpace(p) == "" || hasControlChar(p) {
			return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, exitClassf(10, "host %q: delete path must not be empty or contain control characters", host.Name), nil, true)
		}
		guardTargets = append(guardTargets, androidReadOnlyTarget{
			Path:     p,
			Mode:     remoteCheckAtOrUnderAndParent,
			Wildcard: hasRemoteWildcard(p),
		})
	}
	probeMap, err := r.guardAndroidMutatingTargets(ctx, host, "delete", guardTargets)
	if err != nil {
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, err, nil, true)
	}

	// Confirmation gate runs strictly AFTER safety guards.
	if !yes && !dryRun {
		msg := fmt.Sprintf("deleting on Android device %q is permanent (no Recycle Bin); pass yes to proceed without a prompt", host.Name)
		ans := adbNeedsConfirmationAnswer(cmd, host.Name, startedAt, "yes", msg, map[string]interface{}{"paths": rawPaths})
		adbWriteHistory(opt, host.Name, cmd, "delete", targetSummary, params, nil, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, time.Since(startedAt).Milliseconds())
		return ans
	}

	// Expand literals and wildcards; enforce allow-missing semantics.
	var toDelete []string
	missingCount := 0
	var missingPaths []string
	seen := make(map[string]struct{}, len(rawPaths))
	addUnique := func(p string) {
		k := strings.ToLower(p)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		toDelete = append(toDelete, p)
	}

	for _, p := range rawPaths {
		if hasRemoteWildcard(p) {
			matched, merr := r.expandAndroidWildcard(ctx, host, "delete", p, probeMap)
			if merr != nil {
				return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, merr, nil, true)
			}
			if len(matched) == 0 {
				missingCount++
				missingPaths = append(missingPaths, p)
				continue
			}
			// Re-guard every expanded literal path against boundary + read-only.
			expTargets := make([]androidReadOnlyTarget, 0, len(matched))
			for _, m := range matched {
				expTargets = append(expTargets, androidReadOnlyTarget{
					Path: m,
					Mode: remoteCheckAtOrUnderAndParent,
				})
			}
			if _, gerr := r.guardAndroidMutatingTargets(ctx, host, "delete", expTargets); gerr != nil {
				return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, gerr, nil, true)
			}
			for _, m := range matched {
				addUnique(m)
			}
			continue
		}
		norm, _ := normalizeAndroidSharedPath(p)
		ce, ok := probeMap[norm]
		if !ok {
			return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, androidGuardFailClosed(host, "delete", fmt.Sprintf("canonical probe omitted %q", norm), nil), nil, true)
		}
		if !ce.Exists {
			missingCount++
			missingPaths = append(missingPaths, ce.Resolved)
			continue
		}
		addUnique(ce.Resolved)
	}

	if missingCount > 0 && !allowMissing {
		err := exitClassf(11, "%d target(s) do not exist on Android device %q: %s", missingCount, host.Name, strings.Join(missingPaths, ", "))
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, err, map[string]interface{}{"missing": missingPaths}, true)
	}

	if toDelete == nil {
		toDelete = []string{}
	}
	if missingPaths == nil {
		missingPaths = []string{}
	}
	nums := map[string]interface{}{
		"items":        len(rawPaths),
		"itemsDeleted": len(toDelete),
		"itemsMissing": missingCount,
	}
	data := map[string]interface{}{
		"dryRun":  dryRun,
		"deleted": toDelete,
		"missing": missingPaths,
	}
	if dryRun || len(toDelete) == 0 {
		elapsedMs := time.Since(startedAt).Milliseconds()
		summary := fmt.Sprintf("planned delete of %d item(s)", len(toDelete))
		if !dryRun {
			summary = "nothing to delete (missing targets skipped)"
		}
		adbWriteHistory(opt, host.Name, cmd, "delete", targetSummary, params, nums, summary, 0, string(VerdictDone), "", "", elapsedMs)
		return newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
	}

	res, err := r.runShell(ctx, host.Serial, `rm -rf -- "$@"`, toDelete...)
	if err != nil {
		if isADBMutatingTransportDrop(err) {
			return adbWriteUnknownDropAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, err, data)
		}
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, adbAnnotateHostError(host.Name, err), data, true)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		rerr := classifyADBPathReason(host.Name, "", summarizeTargetList(toDelete), detail)
		return adbWriteErrorAnswer(opt, cmd, "delete", host.Name, targetSummary, params, startedAt, rerr, data, true)
	}

	elapsedMs := time.Since(startedAt).Milliseconds()
	adbWriteHistory(opt, host.Name, cmd, "delete", targetSummary, params, nums, fmt.Sprintf("deleted %d item(s)", len(toDelete)), 0, string(VerdictDone), "", "", elapsedMs)
	return newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", nums, data, nil, 0)
}
