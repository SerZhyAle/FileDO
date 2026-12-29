//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Android installed packages listing and update-only APK install over
// adbRunner (FILEDO-1815):
//
//   - List installed packages with versionName, versionCode, and system flag
//     (where known) via one batched `adb -s <serial> exec-out` call running
//     `pm list packages` (with -3 / -s) and `dumpsys package packages`.
//   - Install a local `.apk` strictly as a data-preserving in-place update
//     via `adb -s <serial> install -r <local-apk>`.
//
// Safety invariants:
//   - Never passes `-d` (downgrade).
//   - Never invokes `adb uninstall`, `pm uninstall`, or `pm clear`.
//   - Refuses `uninstall`, `clear-data`, `clearData`, `clear`, and `downgrade`
//     options unconditionally with exit 10.
//   - Reports signature mismatch (`reason: "signature-mismatch"`, exit 1) and
//     version downgrade (`reason: "version-downgrade"`, exit 1) without ever
//     uninstalling or clearing app data.
//   - Mid-install transport drops return status "unknown", exitCode 15,
//     reason "connection-lost", data.retried false, and never auto-retry.
//   - Records local history with `host` on install outcomes, respecting
//     `adbWriteOptions.NoHistory` and global `noHistoryFlag`.
//   - Zero startup cost (lazy regex initialization via newLazyRegexp).

const (
	adbPackagesCommandName    = "android packages"
	adbPkgSectionPrefix       = "__FD_PKG_SEC__:"
	adbPkgSectionScope        = "__FD_PKG_SEC__:scope"
	adbPkgSectionSystem       = "__FD_PKG_SEC__:system"
	adbPkgSectionVersions     = "__FD_PKG_SEC__:versions"
	adbPkgRCPrefix            = "__FD_PKG_RC__:"
	adbMaxInstallRawOutputLen = 4096

	reasonADBSignatureMismatch = "signature-mismatch"
	reasonADBVersionDowngrade  = "version-downgrade"
	reasonADBInstallFailed     = "install-failed"
	reasonADBInstallUnconfirm  = "install-unconfirmed"
)

var (
	adbInstallFailureRE = newLazyRegexp(`Failure\s*\[([^\]]+)\]`)
	adbInstallCodeRE    = newLazyRegexp(`\b(INSTALL_(?:FAILED|PARSE_FAILED)_[A-Z0-9_]+)\b`)
)

// androidPackageInfo describes one installed Android package row.
type androidPackageInfo struct {
	Package     string `json:"package"`
	VersionName string `json:"versionName,omitempty"`
	VersionCode *int64 `json:"versionCode,omitempty"`
	System      *bool  `json:"system,omitempty"`
}

type dumpsysPackageMeta struct {
	versionName    string
	hasVersionName bool
	versionCode    int64
	hasVersionCode bool
	isSystem       bool
	hasSystem      bool
}

func hasNonNullADBArg(args map[string]json.RawMessage, key string) bool {
	raw, ok := args[key]
	if !ok {
		return false
	}
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null"))
}

func adbRefuseForbiddenPackageArgs(hostName string, args map[string]json.RawMessage) error {
	for _, key := range []string{"uninstall", "clear-data", "clearData", "clear"} {
		if hasNonNullADBArg(args, key) {
			return exitClassf(10, "host %q: option %q is not supported; FileDO never uninstalls Android packages or clears app data", hostName, key)
		}
	}
	if hasNonNullADBArg(args, "downgrade") {
		return exitClassf(10, "host %q: option \"downgrade\" is not supported; FileDO only performs update-only APK installs (install -r without -d) and never downgrades, uninstalls, or clears app data", hostName)
	}
	return nil
}

// packages implements the Android packages list and update-only APK install
// backend over adbRunner (callable by Child 4's `android packages` /
// `android_packages`).
func (r *adbRunner) packages(ctx context.Context, host remoteHost, args map[string]json.RawMessage, opts ...adbWriteOptions) machineAnswer {
	startedAt := time.Now()
	var opt adbWriteOptions
	if len(opts) > 0 {
		opt = opts[0]
	}
	cmd := adbWriteCommandName(opt, adbPackagesCommandName)

	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return adbErrorAnswer(cmd, host.Name, startedAt,
			exitClassf(10, "host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid), nil)
	}
	if err := adbRefuseForbiddenPackageArgs(host.Name, args); err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}

	installRaw, hasInstall, err := adbArgString(args, "install")
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}
	nameRaw, hasName, err := adbArgString(args, "name")
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}
	thirdParty, hasThirdParty, err := adbArgBool(args, "third-party")
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}
	systemOnly, hasSystemOnly, err := adbArgBool(args, "system")
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}
	limit, hasLimit, err := adbArgInt(args, "limit")
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}

	if hasInstall {
		if hasName || hasThirdParty || hasSystemOnly || hasLimit {
			return adbErrorAnswer(cmd, host.Name, startedAt,
				exitClassf(10, "host %q: \"install\" cannot be combined with package list filters (name, third-party, system, limit)", host.Name), nil)
		}
		return r.installAndroidAPK(ctx, host, installRaw, opt, cmd, startedAt)
	}

	if thirdParty && systemOnly {
		return adbErrorAnswer(cmd, host.Name, startedAt,
			exitClassf(10, "host %q: \"third-party\" and \"system\" cannot both be true; omit both to list all installed packages", host.Name), nil)
	}
	if hasLimit && limit < 1 {
		return adbErrorAnswer(cmd, host.Name, startedAt,
			exitClassf(10, "limit must be a positive integer, not %d", limit), nil)
	}

	scope := "all"
	if thirdParty {
		scope = "third-party"
	} else if systemOnly {
		scope = "system"
	}
	filterName := strings.TrimSpace(nameRaw)
	if !hasLimit {
		limit = 0
	}
	return r.listAndroidPackages(ctx, host, scope, filterName, limit, cmd, startedAt)
}

func buildADBListPackagesScript(scope string) string {
	pmFlag := ""
	switch scope {
	case "third-party":
		pmFlag = " -3"
	case "system":
		pmFlag = " -s"
	}
	var b strings.Builder
	b.WriteString("printf '__FD_PKG_SEC__:scope\\n'\n")
	b.WriteString("pm list packages")
	b.WriteString(pmFlag)
	b.WriteString("\n__pm_rc=$?\n")
	b.WriteString("printf '\\n__FD_PKG_RC__:%d\\n' \"$__pm_rc\"\n")
	b.WriteString("if [ \"$__pm_rc\" -ne 0 ]; then exit \"$__pm_rc\"; fi\n")
	if scope == "all" {
		b.WriteString("printf '__FD_PKG_SEC__:system\\n'\n")
		b.WriteString("pm list packages -s 2>/dev/null || true\n")
	}
	b.WriteString("printf '\\n__FD_PKG_SEC__:versions\\n'\n")
	b.WriteString("dumpsys package packages 2>/dev/null || true\n")
	return b.String()
}

func (r *adbRunner) listAndroidPackages(ctx context.Context, host remoteHost, scope, filterName string, limit int, cmd string, startedAt time.Time) machineAnswer {
	host, err := adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}

	script := buildADBListPackagesScript(scope)
	res, err := r.runShell(ctx, host.Serial, script)
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, adbAnnotateHostError(host.Name, err), nil)
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		return adbErrorAnswer(cmd, host.Name, startedAt,
			adbAnnotateHostError(host.Name, classifyADBStderrError(host.Serial, res.ExitCode, detail)), nil)
	}

	allRows := parseAndroidPackagesOutput(string(res.Stdout), scope)
	lowName := strings.ToLower(filterName)
	matched := make([]androidPackageInfo, 0, len(allRows))
	for _, row := range allRows {
		if lowName != "" && !strings.Contains(strings.ToLower(row.Package), lowName) {
			continue
		}
		matched = append(matched, row)
	}
	sort.Slice(matched, func(i, j int) bool {
		return matched[i].Package < matched[j].Package
	})

	totalMatched := len(matched)
	truncated := false
	dropped := 0
	if limit > 0 && len(matched) > limit {
		dropped = len(matched) - limit
		matched = matched[:limit]
		truncated = true
	}

	numbers := map[string]interface{}{
		"count":        len(matched),
		"totalMatched": totalMatched,
	}
	data := map[string]interface{}{
		"host":         host.Name,
		"scope":        scope,
		"packages":     matched,
		"count":        len(matched),
		"totalMatched": totalMatched,
	}
	if filterName != "" {
		data["name"] = filterName
	}
	if limit > 0 {
		data["limit"] = limit
	}
	if truncated {
		numbers["dropped"] = dropped
		data["truncated"] = true
		data["dropped"] = dropped
	}
	return newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", numbers, data, nil, 0)
}

func parseAndroidPackagesOutput(output, scope string) []androidPackageInfo {
	normalized := strings.ReplaceAll(strings.ReplaceAll(output, "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")

	var scopeLines, systemLines, versionLines []string
	section := "scope"
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch trimmed {
		case adbPkgSectionScope:
			section = "scope"
			continue
		case adbPkgSectionSystem:
			section = "system"
			continue
		case adbPkgSectionVersions:
			section = "versions"
			continue
		}
		if strings.HasPrefix(trimmed, adbPkgRCPrefix) {
			continue
		}
		switch section {
		case "scope":
			scopeLines = append(scopeLines, line)
		case "system":
			systemLines = append(systemLines, line)
		case "versions":
			versionLines = append(versionLines, line)
		}
	}

	pkgNames := parsePMPackageListLines(scopeLines)
	systemSet := make(map[string]bool)
	for _, name := range parsePMPackageListLines(systemLines) {
		systemSet[name] = true
	}
	metaMap := parseDumpsysPackages(versionLines)

	rows := make([]androidPackageInfo, 0, len(pkgNames))
	for _, pkg := range pkgNames {
		row := androidPackageInfo{Package: pkg}
		meta, hasMeta := metaMap[pkg]
		if hasMeta {
			if meta.hasVersionName {
				row.VersionName = meta.versionName
			}
			if meta.hasVersionCode {
				vc := meta.versionCode
				row.VersionCode = &vc
			}
		}
		switch scope {
		case "third-party":
			f := false
			row.System = &f
		case "system":
			tr := true
			row.System = &tr
		default:
			if len(systemSet) > 0 {
				isSys := systemSet[pkg]
				row.System = &isSys
			} else if hasMeta && meta.hasSystem {
				isSys := meta.isSystem
				row.System = &isSys
			}
		}
		rows = append(rows, row)
	}
	return rows
}

func parsePMPackageListLines(lines []string) []string {
	seen := make(map[string]bool, len(lines))
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "package:") {
			continue
		}
		pkg := strings.TrimSpace(strings.TrimPrefix(trimmed, "package:"))
		if pkg == "" || seen[pkg] {
			continue
		}
		seen[pkg] = true
		out = append(out, pkg)
	}
	return out
}

func parseDumpsysPackages(lines []string) map[string]dumpsysPackageMeta {
	out := make(map[string]dumpsysPackageMeta)
	currentPkg := ""
	stopParsing := false
	inPackagesSection := false

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}

		// Stop before "Hidden system packages:" or any other top-level section
		// after Packages: so stale factory versions never overwrite live entries.
		isIndented := len(raw) > 0 && (raw[0] == ' ' || raw[0] == '\t')
		if !isIndented && strings.HasSuffix(trimmed, ":") && !strings.HasPrefix(trimmed, "Package [") {
			if trimmed == "Packages:" {
				inPackagesSection = true
				stopParsing = false
				currentPkg = ""
				continue
			}
			if inPackagesSection || len(out) > 0 || currentPkg != "" || strings.EqualFold(trimmed, "Hidden system packages:") {
				stopParsing = true
				currentPkg = ""
				continue
			}
			continue
		}
		if stopParsing {
			continue
		}

		if strings.HasPrefix(trimmed, "Package [") {
			rest := strings.TrimPrefix(trimmed, "Package [")
			if closeIdx := strings.IndexByte(rest, ']'); closeIdx > 0 {
				name := strings.TrimSpace(rest[:closeIdx])
				if name != "" {
					currentPkg = name
					if _, exists := out[name]; !exists {
						out[name] = dumpsysPackageMeta{}
					}
					continue
				}
			}
		}
		if currentPkg == "" {
			continue
		}

		meta := out[currentPkg]
		if !meta.hasVersionCode && strings.HasPrefix(trimmed, "versionCode=") {
			val := strings.TrimPrefix(trimmed, "versionCode=")
			if fields := strings.Fields(val); len(fields) > 0 {
				tok := strings.TrimRight(fields[0], ",;")
				if vc, err := strconv.ParseInt(tok, 10, 64); err == nil {
					meta.versionCode = vc
					meta.hasVersionCode = true
				}
			}
		} else if !meta.hasVersionName && strings.HasPrefix(trimmed, "versionName=") {
			val := strings.TrimSpace(strings.TrimPrefix(trimmed, "versionName="))
			if val != "" && !strings.EqualFold(val, "null") {
				meta.versionName = val
				meta.hasVersionName = true
			}
		} else if !meta.hasSystem && strings.HasPrefix(trimmed, "pkgFlags=[") {
			val := strings.TrimPrefix(trimmed, "pkgFlags=[")
			if end := strings.IndexByte(val, ']'); end >= 0 {
				val = val[:end]
			}
			isSys := false
			for _, flag := range strings.Fields(val) {
				if flag == "SYSTEM" || flag == "UPDATED_SYSTEM_APP" {
					isSys = true
					break
				}
			}
			meta.isSystem = isSys
			meta.hasSystem = true
		}
		out[currentPkg] = meta
	}
	return out
}

func (r *adbRunner) validateLocalAPKPath(hostName, rawPath string) (string, error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" {
		return "", exitClassf(10, "host %q: local APK path must not be empty", hostName)
	}
	statFn := os.Stat
	if r != nil && r.Stat != nil {
		statFn = r.Stat
	}
	info, err := statFn(trimmed)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", exitClassf(11, "host %q: local APK file %q does not exist", hostName, trimmed)
		}
		if errors.Is(err, os.ErrPermission) {
			return "", exitClassf(12, "host %q: local APK file %q cannot be accessed: %v", hostName, trimmed, err)
		}
		return "", exitClassf(11, "host %q: local APK file %q cannot be accessed: %v", hostName, trimmed, err)
	}
	if info.IsDir() {
		return "", exitClassf(10, "host %q: local APK path %q is a directory; expected a regular .apk file", hostName, trimmed)
	}
	if !info.Mode().IsRegular() {
		return "", exitClassf(10, "host %q: local APK path %q is not a regular file; expected a regular .apk file", hostName, trimmed)
	}
	if !strings.EqualFold(filepath.Ext(trimmed), ".apk") {
		return "", exitClassf(10, "host %q: local APK path %q must have a .apk extension", hostName, trimmed)
	}
	abs, aerr := filepath.Abs(trimmed)
	if aerr != nil {
		return filepath.Clean(trimmed), nil
	}
	return abs, nil
}

func (r *adbRunner) installAndroidAPK(ctx context.Context, host remoteHost, rawAPK string, opt adbWriteOptions, cmd string, startedAt time.Time) machineAnswer {
	apkPath, err := r.validateLocalAPKPath(host.Name, rawAPK)
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}

	host, err = adbEnsureHost(ctx, r, host)
	if err != nil {
		return adbErrorAnswer(cmd, host.Name, startedAt, err, nil)
	}

	params := map[string]interface{}{
		"install": apkPath,
		"mode":    "update",
	}

	// Strictly update-only in-place install preserving app data: never pass -d,
	// never invoke adb uninstall, and never run pm clear.
	res, err := r.exec(ctx, []string{"-s", host.Serial, "install", "-r", apkPath})
	if err != nil {
		if isADBMutatingTransportDrop(err) {
			return adbWriteUnknownDropAnswer(opt, cmd, "install", host.Name, apkPath, params, startedAt, err, map[string]interface{}{
				"apk":  apkPath,
				"mode": "update",
			})
		}
		annotated := adbAnnotateHostError(host.Name, err)
		ans := adbErrorAnswer(cmd, host.Name, startedAt, annotated, map[string]interface{}{
			"host":        host.Name,
			"apk":         apkPath,
			"mode":        "update",
			"installed":   false,
			"uninstalled": false,
			"clearedData": false,
		})
		elapsedMs := time.Since(startedAt).Milliseconds()
		adbWriteHistory(opt, host.Name, cmd, "install", apkPath, params, map[string]interface{}{
			"installed": false,
			"mode":      "update",
		}, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
		return ans
	}

	return finalizeADBInstallResult(opt, cmd, host, apkPath, params, startedAt, res)
}

func finalizeADBInstallResult(opt adbWriteOptions, cmd string, host remoteHost, apkPath string, params map[string]interface{}, startedAt time.Time, res adbExecResult) machineAnswer {
	elapsedMs := time.Since(startedAt).Milliseconds()
	if elapsedMs < 0 {
		elapsedMs = 0
	}

	combined := combineADBOutput(res.Stdout, res.Stderr)
	boundedOut := boundADBInstallOutput(combined)

	// Inspect explicit Failure [...] / INSTALL_* codes BEFORE trusting exit code 0,
	// because older adb builds exit 0 while printing Failure [INSTALL_FAILED_...].
	if code, detail := extractADBInstallFailure(combined); code != "" || detail != "" {
		return adbInstallFailureAnswer(opt, cmd, host.Name, apkPath, params, startedAt, elapsedMs, code, detail, boundedOut)
	}

	if res.ExitCode != 0 {
		classified := classifyADBStderrError(host.Serial, res.ExitCode, combined)
		if classified.Kind == adbErrTransportDrop || classified.Kind == adbErrOffline {
			return adbWriteUnknownDropAnswer(opt, cmd, "install", host.Name, apkPath, params, startedAt, classified, map[string]interface{}{
				"apk":  apkPath,
				"mode": "update",
			})
		}
		if classified.Kind == adbErrUnauthorized || classified.Kind == adbErrDeviceNotFound {
			annotated := adbAnnotateHostError(host.Name, classified)
			ans := adbErrorAnswer(cmd, host.Name, startedAt, annotated, map[string]interface{}{
				"host":        host.Name,
				"apk":         apkPath,
				"mode":        "update",
				"installed":   false,
				"uninstalled": false,
				"clearedData": false,
			})
			adbWriteHistory(opt, host.Name, cmd, "install", apkPath, params, map[string]interface{}{
				"installed": false,
				"mode":      "update",
			}, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
			return ans
		}
		detail := strings.TrimSpace(combined)
		if detail == "" {
			detail = fmt.Sprintf("adb install -r exited with code %d", res.ExitCode)
		}
		return adbInstallFailureAnswer(opt, cmd, host.Name, apkPath, params, startedAt, elapsedMs, "", detail, boundedOut)
	}

	if adbInstallOutputHasSuccess(string(res.Stdout)) {
		data := map[string]interface{}{
			"host":          host.Name,
			"apk":           apkPath,
			"mode":          "update",
			"installed":     true,
			"dataPreserved": true,
		}
		if boundedOut != "" {
			data["rawOutput"] = boundedOut
		}
		ans := newADBMachineAnswer(cmd, host.Name, startedAt, VerdictDone, 0, "", "", "", map[string]interface{}{
			"installed": 1,
		}, data, nil, 0)
		summary := fmt.Sprintf("updated APK %s", filepath.Base(apkPath))
		adbWriteHistory(opt, host.Name, cmd, "install", apkPath, params, map[string]interface{}{
			"installed":     true,
			"mode":          "update",
			"dataPreserved": true,
		}, summary, 0, string(VerdictDone), "", "", elapsedMs)
		return ans
	}

	// Exit 0 without an explicit Success line: check for dropped transport
	// text first; otherwise report unconfirmed instead of claiming success.
	if combined != "" {
		classified := classifyADBStderrError(host.Serial, res.ExitCode, combined)
		if classified.Kind == adbErrTransportDrop || classified.Kind == adbErrOffline {
			return adbWriteUnknownDropAnswer(opt, cmd, "install", host.Name, apkPath, params, startedAt, classified, map[string]interface{}{
				"apk":  apkPath,
				"mode": "update",
			})
		}
	}

	msg := fmt.Sprintf("host %q: adb install -r %q exited 0 without reporting Success; FileDO did not uninstall, clear app data, or retry automatically", host.Name, apkPath)
	data := map[string]interface{}{
		"host":        host.Name,
		"apk":         apkPath,
		"mode":        "update",
		"installed":   false,
		"retried":     false,
		"uninstalled": false,
		"clearedData": false,
	}
	if boundedOut != "" {
		data["rawOutput"] = boundedOut
	}
	ans := newADBMachineAnswer(cmd, host.Name, startedAt, VerdictNotProven, 2, reasonADBInstallUnconfirm, msg, "", nil, data, nil, 0)
	ans.Next = &outcomeNext{
		Retryable: false,
		Hint:      fmt.Sprintf("Inspect installed packages on %q before retrying APK update.", host.Name),
	}
	adbWriteHistory(opt, host.Name, cmd, "install", apkPath, params, map[string]interface{}{
		"installed": false,
		"mode":      "update",
		"retried":   false,
	}, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
	return ans
}

func adbInstallFailureAnswer(opt adbWriteOptions, cmd, hostName, apkPath string, params map[string]interface{}, startedAt time.Time, elapsedMs int64, code, detail, boundedOut string) machineAnswer {
	upperCode := strings.ToUpper(strings.TrimSpace(code))
	upperDetail := strings.ToUpper(detail)
	label := strings.TrimSpace(detail)
	if label == "" {
		label = code
	}

	verdict := VerdictFailed
	exitCode := 1
	failureReason := ""
	defectReason := reasonADBInstallFailed
	var msg string

	switch {
	case isADBSignatureMismatchCode(upperCode) || isADBSignatureMismatchCode(upperDetail):
		defectReason = reasonADBSignatureMismatch
		msg = fmt.Sprintf("host %q: APK update refused due to signature mismatch (%s) for %q. FileDO never uninstalls or clears app data to resolve a signature mismatch.", hostName, label, apkPath)
	case upperCode == "INSTALL_FAILED_VERSION_DOWNGRADE" || strings.Contains(upperDetail, "INSTALL_FAILED_VERSION_DOWNGRADE"):
		defectReason = reasonADBVersionDowngrade
		msg = fmt.Sprintf("host %q: APK update refused due to version downgrade (%s) for %q. FileDO never uninstalls or clears app data to resolve a version downgrade.", hostName, label, apkPath)
	case upperCode == "INSTALL_FAILED_INSUFFICIENT_STORAGE" || strings.Contains(upperDetail, "INSTALL_FAILED_INSUFFICIENT_STORAGE"):
		verdict = VerdictNotProven
		exitCode = 13
		failureReason = "no-space"
		defectReason = ""
		msg = fmt.Sprintf("host %q: APK update failed due to insufficient storage (%s) for %q. FileDO never uninstalls or clears app data.", hostName, label, apkPath)
	default:
		msg = fmt.Sprintf("host %q: APK update failed (%s) for %q. FileDO never uninstalls or clears app data to resolve install failures.", hostName, label, apkPath)
	}

	data := map[string]interface{}{
		"host":        hostName,
		"apk":         apkPath,
		"mode":        "update",
		"installed":   false,
		"uninstalled": false,
		"clearedData": false,
	}
	if code != "" {
		data["errorCode"] = code
	}
	if boundedOut != "" {
		data["rawOutput"] = boundedOut
	}
	ans := newADBMachineAnswer(cmd, hostName, startedAt, verdict, exitCode, failureReason, msg, defectReason, nil, data, nil, 0)
	results := map[string]interface{}{
		"installed":   false,
		"mode":        "update",
		"uninstalled": false,
		"clearedData": false,
	}
	if code != "" {
		results["errorCode"] = code
	}
	adbWriteHistory(opt, hostName, cmd, "install", apkPath, params, results, ans.Message, ans.ExitCode, ans.Verdict, ans.Reason, ans.Message, elapsedMs)
	return ans
}

func isADBSignatureMismatchCode(text string) bool {
	return strings.Contains(text, "INSTALL_FAILED_UPDATE_INCOMPATIBLE") ||
		strings.Contains(text, "INSTALL_FAILED_SHARED_USER_INCOMPATIBLE") ||
		strings.Contains(text, "INSTALL_PARSE_FAILED_INCONSISTENT_CERTIFICATES")
}

func extractADBInstallFailure(output string) (code, detail string) {
	if m := adbInstallFailureRE.FindStringSubmatch(output); len(m) >= 2 {
		detail = strings.TrimSpace(m[1])
		if cm := adbInstallCodeRE.FindStringSubmatch(detail); len(cm) >= 2 {
			code = cm[1]
		}
		return code, detail
	}
	if cm := adbInstallCodeRE.FindStringSubmatch(output); len(cm) >= 2 {
		code = cm[1]
		return code, code
	}
	return "", ""
}

func adbInstallOutputHasSuccess(stdout string) bool {
	normalized := strings.ReplaceAll(strings.ReplaceAll(stdout, "\r\n", "\n"), "\r", "\n")
	for _, line := range strings.Split(normalized, "\n") {
		if strings.EqualFold(strings.TrimSpace(line), "Success") {
			return true
		}
	}
	return false
}

func combineADBOutput(stdout, stderr []byte) string {
	out := strings.TrimSpace(string(stdout))
	errStr := strings.TrimSpace(string(stderr))
	switch {
	case out == "":
		return errStr
	case errStr == "":
		return out
	default:
		return out + "\n" + errStr
	}
}

func boundADBInstallOutput(s string) string {
	clean := strings.TrimSpace(redactCredentialText(s))
	if len(clean) <= adbMaxInstallRawOutputLen {
		return clean
	}
	return clean[:adbMaxInstallRawOutputLen] + "..."
}
