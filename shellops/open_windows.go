//go:build windows

package shellops

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

const (
	seeMaskFlagNoUI = 0x00000400
	swShowNormal    = 1

	commanderExeName = "filedo_commander.exe"
)

var (
	shell32DLL          = windows.NewLazySystemDLL("shell32.dll")
	procShellExecuteExW = shell32DLL.NewProc("ShellExecuteExW")
)

// shellExecuteInfoW matches the Win64 SHELLEXECUTEINFOW struct (112 bytes on amd64).
type shellExecuteInfoW struct {
	cbSize         uint32
	fMask          uint32
	hwnd           uintptr
	lpVerb         *uint16
	lpFile         *uint16
	lpParameters   *uint16
	lpDirectory    *uint16
	nShow          int32
	hInstApp       uintptr
	lpIDList       uintptr
	lpClass        *uint16
	hkeyClass      uintptr
	dwHotKey       uint32
	hIconOrMonitor uintptr
	hProcess       uintptr
}

// Injectable seams for Open and Reveal unit tests.
var (
	openStatFn         = os.Stat
	openAbsFn          = filepath.Abs
	openShellExecuteFn = defaultShellExecuteEx
	openSessionInfoFn  = SessionInfo

	revealStatFn                 = os.Stat
	revealAbsFn                  = filepath.Abs
	revealExecutablePathFn       = os.Executable
	revealEvalSymlinksFn         = filepath.EvalSymlinks
	revealRegistryCommanderDirFn = readCommanderPathFromRegistry
	revealFindCommanderFn        = defaultFindCommander
	revealExplorerPathFn         = defaultExplorerPath
	revealLaunchFn               = defaultRevealLaunch
	revealSessionInfoFn          = SessionInfo
)

// Open launches a file, folder, or URI via Windows ShellExecuteExW without
// blocking. Raw device paths and dangerous URI schemes are refused.
func Open(req OpenRequest) (OpenResult, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		return OpenResult{}, fmt.Errorf("%w: target is empty", ErrInvalidTarget)
	}
	if hasControlOrNul(target) {
		return OpenResult{}, fmt.Errorf("%w: target contains NUL byte", ErrInvalidTarget)
	}
	if IsRawDevicePath(target) {
		return OpenResult{}, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, target)
	}

	verb, err := ValidateVerb(req.Verb)
	if err != nil {
		return OpenResult{}, err
	}

	if hasControlOrNul(req.Parameters) {
		return OpenResult{}, fmt.Errorf("%w: parameters contain NUL byte", ErrInvalidTarget)
	}

	workDir := strings.TrimSpace(req.WorkingDir)
	if workDir != "" {
		if hasControlOrNul(workDir) {
			return OpenResult{}, fmt.Errorf("%w: workingDir contains NUL byte", ErrInvalidTarget)
		}
		if IsRawDevicePath(workDir) {
			return OpenResult{}, fmt.Errorf("%w: raw device workingDir %q is blocked", ErrRefused, workDir)
		}
		wdAbs, absErr := openAbsFn(workDir)
		if absErr != nil {
			return OpenResult{}, fmt.Errorf("%w: workingDir: %v", ErrInvalidTarget, absErr)
		}
		if IsRawDevicePath(wdAbs) {
			return OpenResult{}, fmt.Errorf("%w: raw device workingDir %q is blocked", ErrRefused, wdAbs)
		}
		wdInfo, statErr := openStatFn(wdAbs)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return OpenResult{}, fmt.Errorf("%w: workingDir %q", ErrNotFound, wdAbs)
			}
			return OpenResult{}, fmt.Errorf("%w: workingDir %q: %v", ErrInvalidTarget, wdAbs, statErr)
		}
		if !wdInfo.IsDir() {
			return OpenResult{}, fmt.Errorf("%w: workingDir %q is not a directory", ErrInvalidTarget, wdAbs)
		}
		workDir = wdAbs
	}

	_, isURI, uriErr := ValidateURI(target)
	if uriErr != nil {
		return OpenResult{}, uriErr
	}

	var resolved string
	var kind string
	if isURI {
		resolved = target
		kind = TargetKindURL
	} else {
		abs, absErr := openAbsFn(target)
		if absErr != nil {
			return OpenResult{}, fmt.Errorf("%w: path: %v", ErrInvalidTarget, absErr)
		}
		if IsRawDevicePath(abs) {
			return OpenResult{}, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, abs)
		}
		info, statErr := openStatFn(abs)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return OpenResult{}, fmt.Errorf("%w: %q", ErrNotFound, abs)
			}
			return OpenResult{}, fmt.Errorf("%w: cannot inspect %q: %v", ErrInvalidTarget, abs, statErr)
		}
		resolved = abs
		if info.IsDir() {
			kind = TargetKindDir
		} else {
			kind = TargetKindFile
		}
	}

	showCmd := req.ShowCmd
	if showCmd == 0 {
		showCmd = swShowNormal
	}

	session := openSessionInfoFn()
	res := OpenResult{
		Target:      target,
		Resolved:    resolved,
		TargetKind:  kind,
		Verb:        verb,
		Parameters:  req.Parameters,
		WorkingDir:  workDir,
		DryRun:      req.DryRun,
		Launched:    false,
		Session:     session,
		CommandLine: formatOpenPreview(verb, resolved, req.Parameters),
	}
	if req.DryRun {
		return res, nil
	}
	if execErr := openShellExecuteFn(resolved, verb, req.Parameters, workDir, showCmd); execErr != nil {
		return res, execErr
	}
	res.Launched = true
	return res, nil
}

func formatOpenPreview(verb, target, params string) string {
	v := verb
	if v == "" {
		v = DefaultVerb
	}
	line := fmt.Sprintf("shell:%s %q", v, target)
	if params != "" {
		line += " " + params
	}
	return line
}

func defaultShellExecuteEx(target, verb, params, workDir string, showCmd int32) error {
	filePtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return fmt.Errorf("%w: target: %v", ErrInvalidTarget, err)
	}
	var verbPtr *uint16
	if verb != "" {
		verbPtr, err = windows.UTF16PtrFromString(verb)
		if err != nil {
			return fmt.Errorf("%w: verb: %v", ErrInvalidTarget, err)
		}
	}
	var paramsPtr *uint16
	if params != "" {
		paramsPtr, err = windows.UTF16PtrFromString(params)
		if err != nil {
			return fmt.Errorf("%w: parameters: %v", ErrInvalidTarget, err)
		}
	}
	var dirPtr *uint16
	if workDir != "" {
		dirPtr, err = windows.UTF16PtrFromString(workDir)
		if err != nil {
			return fmt.Errorf("%w: workingDir: %v", ErrInvalidTarget, err)
		}
	}

	sei := shellExecuteInfoW{
		fMask:        seeMaskFlagNoUI,
		lpVerb:       verbPtr,
		lpFile:       filePtr,
		lpParameters: paramsPtr,
		lpDirectory:  dirPtr,
		nShow:        showCmd,
	}
	sei.cbSize = uint32(unsafe.Sizeof(sei))

	r1, _, callErr := procShellExecuteExW.Call(uintptr(unsafe.Pointer(&sei)))
	if r1 == 0 {
		if errors.Is(callErr, windows.ERROR_FILE_NOT_FOUND) ||
			errors.Is(callErr, windows.ERROR_PATH_NOT_FOUND) ||
			errors.Is(callErr, windows.ERROR_NO_ASSOCIATION) {
			return fmt.Errorf("%w: ShellExecuteExW failed: %v", ErrNotFound, callErr)
		}
		if errors.Is(callErr, windows.ERROR_ACCESS_DENIED) {
			return fmt.Errorf("%w: ShellExecuteExW access denied: %v", ErrRefused, callErr)
		}
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return fmt.Errorf("shellops: ShellExecuteExW failed: %w", callErr)
		}
		return errors.New("shellops: ShellExecuteExW failed")
	}
	if sei.hProcess != 0 {
		_ = windows.CloseHandle(windows.Handle(sei.hProcess))
	}
	return nil
}

// Reveal opens a folder or selects a file in FileDO Commander (default when
// installed) or Windows File Explorer.
func Reveal(req RevealRequest) (RevealResult, error) {
	rawPath := strings.TrimSpace(req.Path)
	if rawPath == "" {
		return RevealResult{}, fmt.Errorf("%w: path is empty", ErrInvalidTarget)
	}
	if hasControlOrNul(rawPath) {
		return RevealResult{}, fmt.Errorf("%w: path contains NUL byte", ErrInvalidTarget)
	}
	if strings.ContainsRune(rawPath, '"') {
		return RevealResult{}, fmt.Errorf("%w: path must not contain quotes", ErrInvalidTarget)
	}
	if IsRawDevicePath(rawPath) {
		return RevealResult{}, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, rawPath)
	}

	requested := strings.ToLower(strings.TrimSpace(req.App))
	if requested == "" {
		requested = RevealAppAuto
	}
	switch requested {
	case RevealAppAuto, RevealAppCommander, RevealAppExplorer:
	default:
		return RevealResult{}, fmt.Errorf("%w: unknown reveal app %q (expected auto, commander, or explorer)", ErrInvalidTarget, requested)
	}

	abs, absErr := revealAbsFn(rawPath)
	if absErr != nil {
		return RevealResult{}, fmt.Errorf("%w: path: %v", ErrInvalidTarget, absErr)
	}
	if IsRawDevicePath(abs) {
		return RevealResult{}, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, abs)
	}
	info, statErr := revealStatFn(abs)
	if statErr != nil {
		if errors.Is(statErr, os.ErrNotExist) {
			return RevealResult{}, fmt.Errorf("%w: %q", ErrNotFound, abs)
		}
		return RevealResult{}, fmt.Errorf("%w: cannot inspect %q: %v", ErrInvalidTarget, abs, statErr)
	}
	isDir := info.IsDir()

	var usedApp string
	var exe string
	switch requested {
	case RevealAppAuto:
		if cmdExe := revealFindCommanderFn(); cmdExe != "" {
			usedApp = RevealAppCommander
			exe = cmdExe
		} else {
			usedApp = RevealAppExplorer
			exe = revealExplorerPathFn()
		}
	case RevealAppCommander:
		cmdExe := revealFindCommanderFn()
		if cmdExe == "" {
			return RevealResult{}, fmt.Errorf("%w: FileDO Commander (%s) is not installed", ErrNotFound, commanderExeName)
		}
		usedApp = RevealAppCommander
		exe = cmdExe
	case RevealAppExplorer:
		usedApp = RevealAppExplorer
		exe = revealExplorerPathFn()
	}

	var args []string
	var rawCmdLine string
	if usedApp == RevealAppCommander {
		targetDir := abs
		if !isDir {
			targetDir = filepath.Dir(abs)
		}
		args = []string{targetDir}
	} else {
		if isDir {
			args = []string{abs}
			rawCmdLine = fmt.Sprintf(`"%s" "%s"`, exe, abs)
		} else {
			args = []string{fmt.Sprintf(`/select,"%s"`, abs)}
			rawCmdLine = fmt.Sprintf(`"%s" /select,"%s"`, exe, abs)
		}
	}

	session := revealSessionInfoFn()
	res := RevealResult{
		Path:         rawPath,
		Resolved:     abs,
		IsDir:        isDir,
		RequestedApp: requested,
		UsedApp:      usedApp,
		Executable:   exe,
		Args:         args,
		DryRun:       req.DryRun,
		Launched:     false,
		Session:      session,
	}
	if req.DryRun {
		return res, nil
	}
	if err := revealLaunchFn(exe, args, rawCmdLine); err != nil {
		return res, err
	}
	res.Launched = true
	return res, nil
}

func readCommanderPathFromRegistry() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `Software\FileDO`, registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		k, err = registry.OpenKey(registry.LOCAL_MACHINE, `Software\FileDO`, registry.QUERY_VALUE)
		if err != nil {
			return ""
		}
	}
	defer k.Close()
	val, _, err := k.GetStringValue("CommanderPath")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(val)
}

func defaultFindCommander() string {
	if exePath, err := revealExecutablePathFn(); err == nil && exePath != "" {
		dirs := []string{filepath.Dir(exePath)}
		if real, rerr := revealEvalSymlinksFn(exePath); rerr == nil && real != "" {
			realDir := filepath.Dir(real)
			if !strings.EqualFold(realDir, dirs[0]) {
				dirs = append(dirs, realDir)
			}
		}
		for _, dir := range dirs {
			candidate := filepath.Join(dir, commanderExeName)
			if info, statErr := revealStatFn(candidate); statErr == nil && !info.IsDir() {
				return candidate
			}
		}
	}
	if regVal := strings.TrimSpace(revealRegistryCommanderDirFn()); regVal != "" {
		candidate := regVal
		if !strings.EqualFold(filepath.Ext(regVal), ".exe") {
			candidate = filepath.Join(regVal, commanderExeName)
		}
		if info, statErr := revealStatFn(candidate); statErr == nil && !info.IsDir() {
			return candidate
		}
	}
	return ""
}

func defaultExplorerPath() string {
	if winDir, err := windows.GetSystemWindowsDirectory(); err == nil && winDir != "" {
		return filepath.Join(winDir, "explorer.exe")
	}
	return "explorer.exe"
}

func defaultRevealLaunch(exe string, args []string, rawCmdLine string) error {
	var cmd *exec.Cmd
	if rawCmdLine != "" {
		// Pass raw Windows command line so explorer.exe /select,"<path with spaces>"
		// is preserved verbatim without Go's default argument escaping.
		cmd = exec.Command(exe)
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: rawCmdLine}
	} else {
		cmd = exec.Command(exe, args...)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("shellops: failed to launch %q: %w", exe, err)
	}
	_ = cmd.Process.Release()
	return nil
}
