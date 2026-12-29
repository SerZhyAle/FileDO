//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"golang.org/x/sys/windows"
)

// Android adb runner seam, discovery, device resolution, POSIX quoting, and
// Android path parser (FILEDO-1804).
//
// Shared adb server safety:
//   - FileDO never downloads adb.
//   - FileDO never invokes kill-server, start-server, reconnect, root, unroot,
//     usb, or tcpip.
//   - On Windows, adb.exe is never assigned to a KILL_ON_JOB_CLOSE job object;
//     context cancellation kills only the direct client child process so the
//     shared adb fork-server daemon stays alive for other sessions.

type adbErrorKind string

const (
	adbErrNotFound        adbErrorKind = "adb_not_found"
	adbErrNoDevice        adbErrorKind = "no_device"
	adbErrUnauthorized    adbErrorKind = "unauthorized"
	adbErrOffline         adbErrorKind = "offline"
	adbErrMultipleDevices adbErrorKind = "multiple_devices"
	adbErrDeviceNotFound  adbErrorKind = "device_not_found"
	adbErrTransportDrop   adbErrorKind = "transport_drop"
	adbErrCommandFailed   adbErrorKind = "command_failed"
)

type adbError struct {
	Kind    adbErrorKind
	Serial  string
	Detail  string
	Message string
	Err     error
}

func (e *adbError) Error() string { return e.Message }
func (e *adbError) Unwrap() error { return e.Err }

func isADBErrorKind(err error, kind adbErrorKind) bool {
	var ae *adbError
	return errors.As(err, &ae) && ae.Kind == kind
}

type adbExecResult struct {
	Stdout   []byte
	Stderr   []byte
	ExitCode int
}

type adbDevice struct {
	Serial string
	State  string
	Extra  string
}

type androidPath struct {
	Raw   string
	RunAs string
	Path  string
	IsApp bool
}

// adbRunner encapsulates external adb calls behind swappable test seams.
type adbRunner struct {
	Config     remoteHostsConfig
	Exec       func(ctx context.Context, binary string, args []string) (adbExecResult, error)
	ExecStream func(ctx context.Context, binary string, args []string, onLine func(line string) (stop bool)) (stderr []byte, exitCode int, err error)
	LookPath   func(file string) (string, error)
	Stat       func(path string) (os.FileInfo, error)
	Sentinel   func() string
}

var androidPackageNameRE = newLazyRegexp(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)

func adbBinaryPath(cfg remoteHostsConfig) (string, error) {
	return (&adbRunner{Config: cfg}).binaryPath(cfg)
}

func (r *adbRunner) binaryPath(cfg remoteHostsConfig) (string, error) {
	statFn := os.Stat
	if r != nil && r.Stat != nil {
		statFn = r.Stat
	}
	lookPathFn := exec.LookPath
	if r != nil && r.LookPath != nil {
		lookPathFn = r.LookPath
	}

	if cfg.ADBPath != "" {
		info, err := statFn(cfg.ADBPath)
		if err != nil {
			return "", &adbError{
				Kind:    adbErrNotFound,
				Detail:  cfg.ADBPath,
				Message: fmt.Sprintf("configured adbPath %q in %s is missing or inaccessible (%v); FileDO never falls back or downloads adb", cfg.ADBPath, cliSettingsFileName, err),
				Err:     err,
			}
		}
		if info.IsDir() || !info.Mode().IsRegular() {
			return "", &adbError{
				Kind:    adbErrNotFound,
				Detail:  cfg.ADBPath,
				Message: fmt.Sprintf("configured adbPath %q in %s is not a regular file; FileDO never falls back or downloads adb", cfg.ADBPath, cliSettingsFileName),
			}
		}
		return cfg.ADBPath, nil
	}

	found, err := lookPathFn("adb")
	if err != nil {
		return "", &adbError{
			Kind:    adbErrNotFound,
			Message: fmt.Sprintf("adb was not found on PATH; install Android Platform-Tools or set \"adbPath\" in %s (FileDO never downloads adb)", cliSettingsFileName),
			Err:     err,
		}
	}
	return found, nil
}

func adbCheckAllowedArgs(args []string) error {
	for i := 0; i < len(args); i++ {
		tok := args[i]
		if tok == "--" {
			if i+1 < len(args) {
				return checkADBSubcommand(args[i+1])
			}
			return nil
		}
		if strings.HasPrefix(tok, "-") {
			// Skip global options that take a separate value token.
			switch tok {
			case "-s", "-t", "-H", "-P", "-L", "--one-device":
				i++
			}
			continue
		}
		return checkADBSubcommand(tok)
	}
	return nil
}

func checkADBSubcommand(sub string) error {
	switch strings.ToLower(strings.TrimSpace(sub)) {
	case "kill-server", "start-server", "reconnect", "root", "unroot", "usb", "tcpip":
		return &adbError{
			Kind:    adbErrCommandFailed,
			Detail:  sub,
			Message: fmt.Sprintf("refused adb subcommand %q: FileDO never restarts, reconfigures, or elevates the shared adb server", sub),
		}
	case "uninstall":
		return &adbError{
			Kind:    adbErrCommandFailed,
			Detail:  sub,
			Message: fmt.Sprintf("refused adb subcommand %q: FileDO never uninstalls Android packages or clears app data", sub),
		}
	}
	return nil
}

func (r *adbRunner) exec(ctx context.Context, args []string) (adbExecResult, error) {
	if err := adbCheckAllowedArgs(args); err != nil {
		return adbExecResult{}, err
	}
	binary, err := r.binaryPath(r.Config)
	if err != nil {
		return adbExecResult{}, err
	}
	execFn := defaultADBExec
	if r != nil && r.Exec != nil {
		execFn = r.Exec
	}
	return execFn(ctx, binary, args)
}

func defaultADBExec(ctx context.Context, binary string, args []string) (adbExecResult, error) {
	if err := adbCheckAllowedArgs(args); err != nil {
		return adbExecResult{}, err
	}
	cmd := exec.CommandContext(ctx, binary, args...)
	// Hide console flash without assigning any KILL_ON_JOB_CLOSE job object so
	// terminating a client never kills a shared adb.exe fork-server daemon.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	res := adbExecResult{
		Stdout: stdout.Bytes(),
		Stderr: stderr.Bytes(),
	}
	if err == nil {
		return res, nil
	}
	if errors.Is(err, os.ErrNotExist) {
		return res, &adbError{
			Kind:    adbErrNotFound,
			Detail:  binary,
			Message: fmt.Sprintf("adb binary %q could not be executed (%v); check \"adbPath\" in %s", binary, err, cliSettingsFileName),
			Err:     err,
		}
	}
	if ctx.Err() != nil {
		return res, &adbError{
			Kind:    adbErrTransportDrop,
			Detail:  strings.TrimSpace(stderr.String()),
			Message: fmt.Sprintf("adb command canceled: %v", ctx.Err()),
			Err:     ctx.Err(),
		}
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		res.ExitCode = exitErr.ExitCode()
		return res, nil
	}
	return res, &adbError{
		Kind:    adbErrCommandFailed,
		Detail:  strings.TrimSpace(stderr.String()),
		Message: fmt.Sprintf("adb command failed to run: %v", err),
		Err:     err,
	}
}

const (
	adbMaxStreamLineBytes   = 64 * 1024
	adbMaxStreamStderrBytes = 64 * 1024
)

type adbLimitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (w *adbLimitedBuffer) Write(p []byte) (int, error) {
	if w.max <= 0 || w.buf.Len() >= w.max {
		return len(p), nil
	}
	remain := w.max - w.buf.Len()
	if len(p) > remain {
		_, _ = w.buf.Write(p[:remain])
		return len(p), nil
	}
	_, _ = w.buf.Write(p)
	return len(p), nil
}

func (w *adbLimitedBuffer) Bytes() []byte  { return w.buf.Bytes() }
func (w *adbLimitedBuffer) String() string { return w.buf.String() }

func readADBBoundedLine(br *bufio.Reader, maxBytes int) (line string, eof bool, err error) {
	var buf []byte
	for {
		frag, rerr := br.ReadSlice('\n')
		if len(buf) < maxBytes {
			keep := maxBytes - len(buf)
			if keep > len(frag) {
				keep = len(frag)
			}
			buf = append(buf, frag[:keep]...)
		}
		if rerr == nil {
			break
		}
		if errors.Is(rerr, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(rerr, io.EOF) {
			eof = true
			break
		}
		return "", false, rerr
	}
	return strings.TrimRight(string(buf), "\r\n"), eof, nil
}

// execStream runs an adb client command and delivers stdout line-by-line until
// EOF, cancellation, or onLine returning true. Calling stop cancels only the
// direct client process and never touches the shared adb fork-server daemon.
func (r *adbRunner) execStream(ctx context.Context, args []string, onLine func(line string) (stop bool)) ([]byte, int, error) {
	if err := adbCheckAllowedArgs(args); err != nil {
		return nil, 0, err
	}
	binary, err := r.binaryPath(r.Config)
	if err != nil {
		return nil, 0, err
	}
	if r != nil && r.ExecStream != nil {
		return r.ExecStream(ctx, binary, args, onLine)
	}
	if r != nil && r.Exec != nil {
		res, err := r.Exec(ctx, binary, args)
		if err != nil || res.ExitCode != 0 {
			return res.Stderr, res.ExitCode, err
		}
		br := bufio.NewReader(bytes.NewReader(res.Stdout))
		for {
			line, eof, rerr := readADBBoundedLine(br, adbMaxStreamLineBytes)
			if rerr != nil {
				return res.Stderr, 0, rerr
			}
			if eof && line == "" {
				break
			}
			if onLine != nil && onLine(line) {
				return res.Stderr, 0, nil
			}
			if eof {
				break
			}
		}
		return res.Stderr, 0, nil
	}
	return defaultADBExecStream(ctx, binary, args, onLine)
}

func defaultADBExecStream(ctx context.Context, binary string, args []string, onLine func(line string) (stop bool)) ([]byte, int, error) {
	if err := adbCheckAllowedArgs(args); err != nil {
		return nil, 0, err
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	cmd := exec.CommandContext(runCtx, binary, args...)
	// Hide console flash without assigning any KILL_ON_JOB_CLOSE job object so
	// stopping a streaming client never kills the shared adb fork-server daemon.
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	cmd.Cancel = func() error {
		if cmd.Process != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, 0, &adbError{
			Kind:    adbErrCommandFailed,
			Message: fmt.Sprintf("adb stdout pipe failed: %v", err),
			Err:     err,
		}
	}
	stderrBuf := &adbLimitedBuffer{max: adbMaxStreamStderrBytes}
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return stderrBuf.Bytes(), 0, &adbError{
				Kind:    adbErrNotFound,
				Detail:  binary,
				Message: fmt.Sprintf("adb binary %q could not be executed (%v); check \"adbPath\" in %s", binary, err, cliSettingsFileName),
				Err:     err,
			}
		}
		return stderrBuf.Bytes(), 0, &adbError{
			Kind:    adbErrCommandFailed,
			Message: fmt.Sprintf("adb command failed to start: %v", err),
			Err:     err,
		}
	}

	stoppedEarly := false
	var readErr error
	br := bufio.NewReaderSize(stdout, 32*1024)
	for {
		line, eof, rerr := readADBBoundedLine(br, adbMaxStreamLineBytes)
		if rerr != nil {
			readErr = rerr
			break
		}
		if eof && line == "" {
			break
		}
		if onLine != nil && onLine(line) {
			stoppedEarly = true
			cancel()
			break
		}
		if eof {
			break
		}
	}

	waitErr := cmd.Wait()
	if stoppedEarly {
		return stderrBuf.Bytes(), 0, nil
	}
	if ctx.Err() != nil {
		return stderrBuf.Bytes(), 0, &adbError{
			Kind:    adbErrTransportDrop,
			Detail:  strings.TrimSpace(stderrBuf.String()),
			Message: fmt.Sprintf("adb command canceled: %v", ctx.Err()),
			Err:     ctx.Err(),
		}
	}
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return stderrBuf.Bytes(), exitErr.ExitCode(), nil
		}
		return stderrBuf.Bytes(), 0, &adbError{
			Kind:    adbErrCommandFailed,
			Detail:  strings.TrimSpace(stderrBuf.String()),
			Message: fmt.Sprintf("adb command failed to run: %v", waitErr),
			Err:     waitErr,
		}
	}
	if readErr != nil {
		return stderrBuf.Bytes(), 0, &adbError{
			Kind:    adbErrCommandFailed,
			Detail:  strings.TrimSpace(stderrBuf.String()),
			Message: fmt.Sprintf("adb stream read failed: %v", readErr),
			Err:     readErr,
		}
	}
	return stderrBuf.Bytes(), 0, nil
}

func parseADBDevices(output []byte) ([]adbDevice, error) {
	lines := strings.Split(strings.ReplaceAll(string(output), "\r\n", "\n"), "\n")
	var devices []adbDevice
	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.EqualFold(line, "List of devices attached") {
			continue
		}
		if strings.HasPrefix(line, "* daemon ") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		dev := adbDevice{
			Serial: fields[0],
			State:  strings.ToLower(fields[1]),
		}
		if len(fields) > 2 {
			dev.Extra = strings.Join(fields[2:], " ")
		}
		devices = append(devices, dev)
	}
	return devices, nil
}

func formatADBDeviceList(devices []adbDevice) string {
	parts := make([]string, len(devices))
	for i, d := range devices {
		parts[i] = fmt.Sprintf("%s (%s)", d.Serial, d.State)
	}
	return strings.Join(parts, ", ")
}

func (r *adbRunner) resolveDevice(ctx context.Context, host remoteHost) (remoteHost, error) {
	if host.Kind != "" && host.Kind != remoteHostKindAndroid {
		return remoteHost{}, &adbError{
			Kind:    adbErrCommandFailed,
			Message: fmt.Sprintf("host %q has kind %q, expected %q", host.Name, host.Kind, remoteHostKindAndroid),
		}
	}

	res, err := r.exec(ctx, []string{"devices"})
	if err != nil {
		return remoteHost{}, err
	}
	if res.ExitCode != 0 {
		detail := strings.TrimSpace(string(res.Stderr))
		if detail == "" {
			detail = strings.TrimSpace(string(res.Stdout))
		}
		return remoteHost{}, classifyADBStderrError("", res.ExitCode, detail)
	}

	devices, err := parseADBDevices(res.Stdout)
	if err != nil {
		return remoteHost{}, err
	}

	if host.Serial != "" {
		for _, d := range devices {
			if d.Serial != host.Serial {
				continue
			}
			return r.finalizeResolvedDevice(host, d)
		}
		if len(devices) == 0 {
			return remoteHost{}, &adbError{
				Kind:    adbErrDeviceNotFound,
				Serial:  host.Serial,
				Message: fmt.Sprintf("Android device %q is not connected (no Android devices are attached); connect it and verify with \"adb devices\"", host.Serial),
			}
		}
		return remoteHost{}, &adbError{
			Kind:    adbErrDeviceNotFound,
			Serial:  host.Serial,
			Message: fmt.Sprintf("Android device %q is not connected; connected devices: %s", host.Serial, formatADBDeviceList(devices)),
		}
	}

	if len(devices) == 0 {
		return remoteHost{}, &adbError{
			Kind:    adbErrNoDevice,
			Message: "no Android device is connected; connect a device with USB debugging enabled and verify with \"adb devices\"",
		}
	}
	if len(devices) >= 2 {
		return remoteHost{}, &adbError{
			Kind:    adbErrMultipleDevices,
			Message: fmt.Sprintf("multiple Android devices are connected (%s); specify \"adb:<serial>\" or configure a named Android host in %s", formatADBDeviceList(devices), cliSettingsFileName),
		}
	}
	return r.finalizeResolvedDevice(host, devices[0])
}

func (r *adbRunner) finalizeResolvedDevice(host remoteHost, dev adbDevice) (remoteHost, error) {
	switch dev.State {
	case "device":
		resolved := host
		resolved.Kind = remoteHostKindAndroid
		resolved.Serial = dev.Serial
		var cfg remoteHostsConfig
		if r != nil {
			cfg = r.Config
		}
		resolved.ReadOnly = cfg.mergeAndroidReadOnly(dev.Serial, host.ReadOnly)
		return resolved, nil
	case "unauthorized":
		return remoteHost{}, &adbError{
			Kind:    adbErrUnauthorized,
			Serial:  dev.Serial,
			Message: fmt.Sprintf("Android device %q is unauthorized; unlock the device and accept the USB debugging prompt, then retry", dev.Serial),
		}
	case "offline":
		return remoteHost{}, &adbError{
			Kind:    adbErrOffline,
			Serial:  dev.Serial,
			Message: fmt.Sprintf("Android device %q is offline; reconnect the USB cable or re-enable debugging, then verify with \"adb devices\"", dev.Serial),
		}
	default:
		return remoteHost{}, &adbError{
			Kind:    adbErrCommandFailed,
			Serial:  dev.Serial,
			Detail:  dev.State,
			Message: fmt.Sprintf("Android device %q is in state %q, expected \"device\"", dev.Serial, dev.State),
		}
	}
}

func classifyADBStderrError(serial string, exitCode int, detail string) *adbError {
	low := strings.ToLower(detail)
	label := "adb command"
	if serial != "" {
		label = fmt.Sprintf("adb command on %q", serial)
	}
	switch {
	case strings.Contains(low, "unauthorized"):
		return &adbError{
			Kind:    adbErrUnauthorized,
			Serial:  serial,
			Detail:  detail,
			Message: fmt.Sprintf("Android device %q is unauthorized; unlock the device and accept the USB debugging prompt (%s)", serial, detail),
		}
	case strings.Contains(low, "offline"):
		return &adbError{
			Kind:    adbErrOffline,
			Serial:  serial,
			Detail:  detail,
			Message: fmt.Sprintf("Android device %q is offline (%s)", serial, detail),
		}
	case (strings.Contains(low, "device") && strings.Contains(low, "not found")) ||
		strings.Contains(low, "no devices/emulators found") ||
		strings.Contains(low, "no devices found"):
		return &adbError{
			Kind:    adbErrDeviceNotFound,
			Serial:  serial,
			Detail:  detail,
			Message: fmt.Sprintf("Android device %q was not found (%s)", serial, detail),
		}
	case strings.Contains(low, "closed"), strings.Contains(low, "protocol fault"), strings.Contains(low, "connection reset"), strings.Contains(low, "broken pipe"):
		return &adbError{
			Kind:    adbErrTransportDrop,
			Serial:  serial,
			Detail:  detail,
			Message: fmt.Sprintf("%s lost connection (%s)", label, detail),
		}
	default:
		if detail == "" {
			return &adbError{
				Kind:    adbErrCommandFailed,
				Serial:  serial,
				Message: fmt.Sprintf("%s failed with exit code %d", label, exitCode),
			}
		}
		return &adbError{
			Kind:    adbErrCommandFailed,
			Serial:  serial,
			Detail:  detail,
			Message: fmt.Sprintf("%s failed (exit %d): %s", label, exitCode, detail),
		}
	}
}

// posixShellQuote wraps s in POSIX single quotes, escaping embedded single quotes.
func posixShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

func defaultADBShellSentinel() string {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err == nil {
		return "__FILEDO_ADB_RC_" + hex.EncodeToString(buf[:]) + "__"
	}
	return fmt.Sprintf("__FILEDO_ADB_RC_%d__", time.Now().UnixNano())
}

func (r *adbRunner) sentinel() string {
	if r != nil && r.Sentinel != nil {
		return r.Sentinel()
	}
	return defaultADBShellSentinel()
}

// runShell executes script on the Android device via `adb -s <serial> exec-out`
// with POSIX single-quoted arguments and an explicit exit-code sentinel so
// stdout stays binary-clean with no PTY CRLF conversion.
func (r *adbRunner) runShell(ctx context.Context, serial, script string, args ...string) (adbExecResult, error) {
	if err := validateADBSerial(serial); err != nil {
		return adbExecResult{}, &adbError{
			Kind:    adbErrCommandFailed,
			Serial:  serial,
			Message: fmt.Sprintf("invalid Android serial %q: %v", serial, err),
			Err:     err,
		}
	}

	sentinel := r.sentinel()
	wrapped := fmt.Sprintf("(%s)\n__fd_rc=$?\nprintf '%%s:%%d' %s \"$__fd_rc\"", script, posixShellQuote(sentinel))

	// Pass one single POSIX-quoted shell command string to `adb exec-out`:
	// modern adb escapes every argument individually when given multiple args,
	// which would double-quote our already-quoted script and arguments, whereas
	// a single exec-out argument is sent verbatim to adbd's `/system/bin/sh -c`
	// across all adb versions.
	parts := make([]string, 0, 4+len(args))
	parts = append(parts, "sh", "-c", posixShellQuote(wrapped), "_")
	for _, a := range args {
		parts = append(parts, posixShellQuote(a))
	}
	cmdArgs := []string{"-s", serial, "exec-out", strings.Join(parts, " ")}

	res, err := r.exec(ctx, cmdArgs)
	if err != nil {
		return res, err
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
	if res.ExitCode != 0 || detail != "" {
		classified := classifyADBStderrError(serial, res.ExitCode, detail)
		if classified.Kind == adbErrCommandFailed && res.ExitCode == 0 {
			classified.Kind = adbErrTransportDrop
			classified.Message = fmt.Sprintf("adb shell on %q ended without exit sentinel (%s)", serial, detail)
		}
		return res, classified
	}
	return res, &adbError{
		Kind:    adbErrTransportDrop,
		Serial:  serial,
		Message: fmt.Sprintf("adb shell on %q ended without exit sentinel", serial),
	}
}

func parseADBShellSentinel(stdout []byte, sentinel string) (clean []byte, exitCode int, ok bool) {
	marker := []byte(sentinel + ":")
	idx := bytes.LastIndex(stdout, marker)
	if idx < 0 {
		return nil, 0, false
	}
	tail := stdout[idx+len(marker):]
	// Tolerate no trailing newline or a single trailing LF/CRLF.
	tailStr := strings.TrimRight(string(tail), "\r\n")
	if tailStr == "" {
		return nil, 0, false
	}
	for _, r := range tailStr {
		if r < '0' || r > '9' {
			return nil, 0, false
		}
	}
	code, err := strconv.Atoi(tailStr)
	if err != nil {
		return nil, 0, false
	}
	return stdout[:idx], code, true
}

// parseAndroidPath parses either an absolute Android POSIX device path ("/...")
// or a debuggable app path ("run-as:<package>" or "run-as:<package>/<relpath>").
func parseAndroidPath(raw string) (androidPath, error) {
	if raw == "" || strings.TrimSpace(raw) == "" {
		return androidPath{}, errors.New("Android path must not be empty")
	}
	for _, r := range raw {
		if unicode.IsControl(r) {
			return androidPath{}, errors.New("Android path must not contain NUL or control characters")
		}
	}

	if len(raw) >= len("run-as:") && strings.EqualFold(raw[:len("run-as:")], "run-as:") {
		rest := raw[len("run-as:"):]
		pkg := rest
		rel := ""
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			pkg = rest[:slash]
			rel = rest[slash+1:]
		}
		if !androidPackageNameRE.MatchString(pkg) {
			return androidPath{}, fmt.Errorf("invalid Android package name %q in %q", pkg, raw)
		}
		cleanRel, err := cleanAndroidAppRelPath(rel, pkg, raw)
		if err != nil {
			return androidPath{}, err
		}
		return androidPath{
			Raw:   raw,
			RunAs: pkg,
			Path:  cleanRel,
			IsApp: true,
		}, nil
	}

	if strings.HasPrefix(raw, "/") {
		return androidPath{
			Raw:  raw,
			Path: path.Clean(raw),
		}, nil
	}

	return androidPath{}, fmt.Errorf("invalid Android path %q: must start with \"/\" or \"run-as:<package>\"", raw)
}

func cleanAndroidAppRelPath(rel, pkg, raw string) (string, error) {
	if rel == "" {
		return "", nil
	}
	parts := strings.Split(rel, "/")
	stack := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			if len(stack) == 0 {
				return "", fmt.Errorf("Android path %q escapes app data root for package %q", raw, pkg)
			}
			stack = stack[:len(stack)-1]
			continue
		}
		stack = append(stack, seg)
	}
	return strings.Join(stack, "/"), nil
}
