//go:build windows

package shellops

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	"filedo/cmdmask"
	"filedo/fsx"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"
)

const (
	// Window style names accepted by CreateShortcut and UpdateShortcut.
	WindowStyleNormal    = "normal"
	WindowStyleMinimized = "minimized"
	WindowStyleMaximized = "maximized"
	WindowStyleHidden    = "hidden"

	// Win32 SW_* constants stored in SHELL_LINK_HEADER.ShowCommand.
	ShowCmdHidden    int32 = 0
	ShowCmdNormal    int32 = 1
	ShowCmdMaximized int32 = 3
	ShowCmdMinimized int32 = 7

	shortcutBufLen       = 4096
	slgpRawPath          = 0x0004
	stgmRead             = 0x00000000
	comSFalse            = uint32(0x00000001)
	lnkHeaderSize        = 0x0000004C
	lnkShowCommandOffset = 60
)

var (
	clsidShellLink = &ole.GUID{
		Data1: 0x00021401,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIShellLinkW = &ole.GUID{
		Data1: 0x000214F9,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	iidIPersistFile = &ole.GUID{
		Data1: 0x0000010B,
		Data4: [8]byte{0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46},
	}
	lnkHeaderCLSIDBytes = [16]byte{
		0x01, 0x14, 0x02, 0x00, 0x00, 0x00, 0x00, 0x00,
		0xC0, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x46,
	}
)

// ShortcutInfo describes the fields read from or written to a Windows .lnk file.
type ShortcutInfo struct {
	Path        string `json:"path"`
	TargetPath  string `json:"targetPath"`
	Arguments   string `json:"arguments,omitempty"`
	WorkingDir  string `json:"workingDir,omitempty"`
	Description string `json:"description,omitempty"`
	IconPath    string `json:"iconPath,omitempty"`
	IconIndex   int32  `json:"iconIndex"`
	WindowStyle string `json:"windowStyle"`
	ShowCmd     int32  `json:"showCmd"`
	Summary     string `json:"summary"`
}

// CreateShortcutRequest configures creating (or explicitly overwriting) a .lnk shortcut.
type CreateShortcutRequest struct {
	Path        string `json:"path"`
	TargetPath  string `json:"targetPath"`
	Arguments   string `json:"arguments,omitempty"`
	WorkingDir  string `json:"workingDir,omitempty"`
	Description string `json:"description,omitempty"`
	IconPath    string `json:"iconPath,omitempty"`
	IconIndex   int32  `json:"iconIndex,omitempty"`
	WindowStyle string `json:"windowStyle,omitempty"`
	Overwrite   bool   `json:"overwrite,omitempty"`
	DryRun      bool   `json:"dryRun,omitempty"`
}

// UpdateShortcutRequest configures partially updating an existing .lnk shortcut.
// Only non-nil pointer fields are modified.
type UpdateShortcutRequest struct {
	Path        string  `json:"path"`
	TargetPath  *string `json:"targetPath,omitempty"`
	Arguments   *string `json:"arguments,omitempty"`
	WorkingDir  *string `json:"workingDir,omitempty"`
	Description *string `json:"description,omitempty"`
	IconPath    *string `json:"iconPath,omitempty"`
	IconIndex   *int32  `json:"iconIndex,omitempty"`
	WindowStyle *string `json:"windowStyle,omitempty"`
	DryRun      bool    `json:"dryRun,omitempty"`
}

// ShortcutResult reports the outcome or dry-run preview of a create/update call.
type ShortcutResult struct {
	ShortcutInfo
	DryRun        bool     `json:"dryRun"`
	Written       bool     `json:"written"`
	Overwrote     bool     `json:"overwrote,omitempty"`
	ChangedFields []string `json:"changedFields,omitempty"`
}

type iShellLinkWVtbl struct {
	ole.IUnknownVtbl
	GetPath             uintptr
	GetIDList           uintptr
	SetIDList           uintptr
	GetDescription      uintptr
	SetDescription      uintptr
	GetWorkingDirectory uintptr
	SetWorkingDirectory uintptr
	GetArguments        uintptr
	SetArguments        uintptr
	GetHotkey           uintptr
	SetHotkey           uintptr
	GetShowCmd          uintptr
	SetShowCmd          uintptr
	GetIconLocation     uintptr
	SetIconLocation     uintptr
	SetRelativePath     uintptr
	Resolve             uintptr
	SetPath             uintptr
}

type iShellLinkW struct {
	ole.IUnknown
}

func (v *iShellLinkW) vtable() *iShellLinkWVtbl {
	return (*iShellLinkWVtbl)(unsafe.Pointer(v.RawVTable))
}

type iPersistFileVtbl struct {
	ole.IUnknownVtbl
	GetClassID    uintptr
	IsDirty       uintptr
	Load          uintptr
	Save          uintptr
	SaveCompleted uintptr
	GetCurFile    uintptr
}

type iPersistFile struct {
	ole.IUnknown
}

func (v *iPersistFile) vtable() *iPersistFileVtbl {
	return (*iPersistFileVtbl)(unsafe.Pointer(v.RawVTable))
}

// ReadShortcut reads a Windows .lnk file via COM IShellLinkW and IPersistFile.
func ReadShortcut(path string) (ShortcutInfo, error) {
	absPath, err := validateShortcutPath(path)
	if err != nil {
		return ShortcutInfo{}, err
	}
	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ShortcutInfo{}, fmt.Errorf("%w: %q", ErrNotFound, absPath)
		}
		return ShortcutInfo{}, fmt.Errorf("%w: cannot inspect %q: %v", ErrInvalidTarget, absPath, err)
	}
	if info.IsDir() {
		return ShortcutInfo{}, fmt.Errorf("%w: %q is a directory", ErrInvalidTarget, absPath)
	}
	sc, err := readShortcutCOM(absPath)
	if err != nil {
		return ShortcutInfo{}, err
	}
	sc.Summary = formatShortcutSummary("read", sc, false)
	return sc, nil
}

// CreateShortcut validates and atomically creates a Windows .lnk file via COM
// IShellLinkW + IPersistFile. Existing files are refused unless Overwrite is true.
func CreateShortcut(req CreateShortcutRequest) (ShortcutResult, error) {
	absPath, err := validateShortcutPath(req.Path)
	if err != nil {
		return ShortcutResult{}, err
	}
	target, err := validateShortcutFieldPath("targetPath", req.TargetPath, true)
	if err != nil {
		return ShortcutResult{}, err
	}
	workDir, err := validateShortcutFieldPath("workingDir", req.WorkingDir, false)
	if err != nil {
		return ShortcutResult{}, err
	}
	iconPath, err := validateShortcutFieldPath("iconPath", req.IconPath, false)
	if err != nil {
		return ShortcutResult{}, err
	}
	if hasControlOrNul(req.Arguments) {
		return ShortcutResult{}, fmt.Errorf("%w: arguments contain NUL byte", ErrInvalidTarget)
	}
	if hasControlOrNul(req.Description) {
		return ShortcutResult{}, fmt.Errorf("%w: description contains NUL byte", ErrInvalidTarget)
	}
	styleName, showCmd, err := parseWindowStyle(req.WindowStyle, true)
	if err != nil {
		return ShortcutResult{}, err
	}

	parent := filepath.Dir(absPath)
	parentInfo, err := os.Stat(parent)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ShortcutResult{}, fmt.Errorf("%w: parent directory %q", ErrNotFound, parent)
		}
		return ShortcutResult{}, fmt.Errorf("%w: cannot inspect parent directory %q: %v", ErrInvalidTarget, parent, err)
	}
	if !parentInfo.IsDir() {
		return ShortcutResult{}, fmt.Errorf("%w: parent path %q is not a directory", ErrInvalidTarget, parent)
	}

	overwrote := false
	existingInfo, statErr := os.Stat(absPath)
	if statErr == nil {
		if existingInfo.IsDir() {
			return ShortcutResult{}, fmt.Errorf("%w: %q is a directory", ErrRefused, absPath)
		}
		if !req.Overwrite {
			return ShortcutResult{}, fmt.Errorf("%w: shortcut %q already exists (set overwrite to replace)", ErrRefused, absPath)
		}
		overwrote = true
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return ShortcutResult{}, fmt.Errorf("%w: cannot inspect %q: %v", ErrInvalidTarget, absPath, statErr)
	}

	sc := ShortcutInfo{
		Path:        absPath,
		TargetPath:  target,
		Arguments:   req.Arguments,
		WorkingDir:  workDir,
		Description: req.Description,
		IconPath:    iconPath,
		IconIndex:   req.IconIndex,
		WindowStyle: styleName,
		ShowCmd:     showCmd,
	}
	res := ShortcutResult{
		ShortcutInfo: sc,
		DryRun:       req.DryRun,
		Written:      false,
		Overwrote:    overwrote,
	}
	if req.DryRun {
		res.Summary = formatShortcutSummary("create", res.ShortcutInfo, true)
		return res, nil
	}

	err = writeShortcutAtomic(absPath, req.Overwrite, showCmd, func(sl *iShellLinkW, pf *iPersistFile, tmpPath string) error {
		if err := sl.setPath(target); err != nil {
			return fmt.Errorf("shellops: set shortcut target: %w", err)
		}
		if err := sl.setArguments(req.Arguments); err != nil {
			return fmt.Errorf("shellops: set shortcut arguments: %w", err)
		}
		if err := sl.setWorkingDirectory(workDir); err != nil {
			return fmt.Errorf("shellops: set shortcut workingDir: %w", err)
		}
		if err := sl.setDescription(req.Description); err != nil {
			return fmt.Errorf("shellops: set shortcut description: %w", err)
		}
		if iconPath != "" || req.IconIndex != 0 {
			if err := sl.setIconLocation(iconPath, req.IconIndex); err != nil {
				return fmt.Errorf("shellops: set shortcut icon: %w", err)
			}
		}
		if err := sl.setShowCmd(showCmd); err != nil {
			return fmt.Errorf("shellops: set shortcut windowStyle: %w", err)
		}
		if err := pf.save(tmpPath, false); err != nil {
			return fmt.Errorf("shellops: save shortcut temp file: %w", err)
		}
		return nil
	})
	if err != nil {
		return ShortcutResult{}, err
	}
	res.Written = true
	res.Summary = formatShortcutSummary("create", res.ShortcutInfo, false)
	return res, nil
}

// UpdateShortcut reads an existing Windows .lnk file, applies only non-nil
// field overrides, and atomically replaces the file.
func UpdateShortcut(req UpdateShortcutRequest) (ShortcutResult, error) {
	absPath, err := validateShortcutPath(req.Path)
	if err != nil {
		return ShortcutResult{}, err
	}
	if req.TargetPath == nil && req.Arguments == nil && req.WorkingDir == nil &&
		req.Description == nil && req.IconPath == nil && req.IconIndex == nil &&
		req.WindowStyle == nil {
		return ShortcutResult{}, fmt.Errorf("%w: update request specifies no fields to change", ErrInvalidTarget)
	}

	var targetVal, workDirVal, iconPathVal, styleName string
	var showCmd int32
	if req.TargetPath != nil {
		targetVal, err = validateShortcutFieldPath("targetPath", *req.TargetPath, true)
		if err != nil {
			return ShortcutResult{}, err
		}
	}
	if req.WorkingDir != nil {
		workDirVal, err = validateShortcutFieldPath("workingDir", *req.WorkingDir, false)
		if err != nil {
			return ShortcutResult{}, err
		}
	}
	if req.IconPath != nil {
		iconPathVal, err = validateShortcutFieldPath("iconPath", *req.IconPath, false)
		if err != nil {
			return ShortcutResult{}, err
		}
	}
	if req.Arguments != nil && hasControlOrNul(*req.Arguments) {
		return ShortcutResult{}, fmt.Errorf("%w: arguments contain NUL byte", ErrInvalidTarget)
	}
	if req.Description != nil && hasControlOrNul(*req.Description) {
		return ShortcutResult{}, fmt.Errorf("%w: description contains NUL byte", ErrInvalidTarget)
	}
	if req.WindowStyle != nil {
		styleName, showCmd, err = parseWindowStyle(*req.WindowStyle, false)
		if err != nil {
			return ShortcutResult{}, err
		}
	}

	info, err := os.Stat(absPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ShortcutResult{}, fmt.Errorf("%w: %q", ErrNotFound, absPath)
		}
		return ShortcutResult{}, fmt.Errorf("%w: cannot inspect %q: %v", ErrInvalidTarget, absPath, err)
	}
	if info.IsDir() {
		return ShortcutResult{}, fmt.Errorf("%w: %q is a directory", ErrInvalidTarget, absPath)
	}

	current, err := readShortcutCOM(absPath)
	if err != nil {
		return ShortcutResult{}, err
	}

	merged := current
	var changed []string
	if req.TargetPath != nil && targetVal != current.TargetPath {
		merged.TargetPath = targetVal
		changed = append(changed, "targetPath")
	}
	if req.Arguments != nil && *req.Arguments != current.Arguments {
		merged.Arguments = *req.Arguments
		changed = append(changed, "arguments")
	}
	if req.WorkingDir != nil && workDirVal != current.WorkingDir {
		merged.WorkingDir = workDirVal
		changed = append(changed, "workingDir")
	}
	if req.Description != nil && *req.Description != current.Description {
		merged.Description = *req.Description
		changed = append(changed, "description")
	}
	if req.IconPath != nil && iconPathVal != current.IconPath {
		merged.IconPath = iconPathVal
		changed = append(changed, "iconPath")
	}
	if req.IconIndex != nil && *req.IconIndex != current.IconIndex {
		merged.IconIndex = *req.IconIndex
		changed = append(changed, "iconIndex")
	}
	if req.WindowStyle != nil && (showCmd != current.ShowCmd || styleName != current.WindowStyle) {
		merged.WindowStyle = styleName
		merged.ShowCmd = showCmd
		changed = append(changed, "windowStyle")
	}

	res := ShortcutResult{
		ShortcutInfo:  merged,
		DryRun:        req.DryRun,
		Written:       false,
		Overwrote:     true,
		ChangedFields: changed,
	}
	if req.DryRun {
		res.Summary = formatShortcutSummary("update", res.ShortcutInfo, true)
		return res, nil
	}

	targetShowCmd := merged.ShowCmd
	err = writeShortcutAtomic(absPath, true, targetShowCmd, func(sl *iShellLinkW, pf *iPersistFile, tmpPath string) error {
		if err := pf.load(absPath, stgmRead); err != nil {
			return fmt.Errorf("shellops: load shortcut %q: %w", absPath, err)
		}
		if req.TargetPath != nil {
			if err := sl.setPath(targetVal); err != nil {
				return fmt.Errorf("shellops: set shortcut target: %w", err)
			}
		}
		if req.Arguments != nil {
			if err := sl.setArguments(*req.Arguments); err != nil {
				return fmt.Errorf("shellops: set shortcut arguments: %w", err)
			}
		}
		if req.WorkingDir != nil {
			if err := sl.setWorkingDirectory(workDirVal); err != nil {
				return fmt.Errorf("shellops: set shortcut workingDir: %w", err)
			}
		}
		if req.Description != nil {
			if err := sl.setDescription(*req.Description); err != nil {
				return fmt.Errorf("shellops: set shortcut description: %w", err)
			}
		}
		if req.IconPath != nil || req.IconIndex != nil {
			if err := sl.setIconLocation(merged.IconPath, merged.IconIndex); err != nil {
				return fmt.Errorf("shellops: set shortcut icon: %w", err)
			}
		}
		if req.WindowStyle != nil {
			if err := sl.setShowCmd(showCmd); err != nil {
				return fmt.Errorf("shellops: set shortcut windowStyle: %w", err)
			}
		}
		if err := pf.save(tmpPath, false); err != nil {
			return fmt.Errorf("shellops: save shortcut temp file: %w", err)
		}
		return nil
	})
	if err != nil {
		return ShortcutResult{}, err
	}
	res.Written = true
	res.Summary = formatShortcutSummary("update", res.ShortcutInfo, false)
	return res, nil
}

func validateShortcutPath(raw string) (string, error) {
	if hasAnyControlChar(raw) {
		return "", fmt.Errorf("%w: shortcut path contains control character", ErrInvalidTarget)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", fmt.Errorf("%w: shortcut path is empty", ErrInvalidTarget)
	}
	if IsRawDevicePath(s) {
		return "", fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, s)
	}
	abs, err := filepath.Abs(s)
	if err != nil {
		return "", fmt.Errorf("%w: shortcut path: %v", ErrInvalidTarget, err)
	}
	if IsRawDevicePath(abs) {
		return "", fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, abs)
	}
	base := filepath.Base(abs)
	if !strings.EqualFold(filepath.Ext(base), ".lnk") || len(base) <= len(".lnk") {
		return "", fmt.Errorf("%w: shortcut path %q must have a non-empty name ending with .lnk", ErrInvalidTarget, abs)
	}
	return abs, nil
}

func validateShortcutFieldPath(field, raw string, required bool) (string, error) {
	if hasAnyControlChar(raw) {
		return "", fmt.Errorf("%w: %s contains control character", ErrInvalidTarget, field)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		if required {
			return "", fmt.Errorf("%w: %s is empty", ErrInvalidTarget, field)
		}
		return "", nil
	}
	if IsRawDevicePath(s) {
		return "", fmt.Errorf("%w: raw device path in %s is blocked", ErrRefused, field)
	}
	return s, nil
}

func parseWindowStyle(raw string, allowEmpty bool) (string, int32, error) {
	if hasAnyControlChar(raw) {
		return "", 0, fmt.Errorf("%w: windowStyle contains control character", ErrInvalidTarget)
	}
	s := strings.ToLower(strings.TrimSpace(raw))
	if s == "" {
		if allowEmpty {
			return WindowStyleNormal, ShowCmdNormal, nil
		}
		return "", 0, fmt.Errorf("%w: windowStyle is empty (expected normal, minimized, maximized, or hidden)", ErrInvalidTarget)
	}
	switch s {
	case WindowStyleNormal:
		return WindowStyleNormal, ShowCmdNormal, nil
	case WindowStyleMinimized:
		return WindowStyleMinimized, ShowCmdMinimized, nil
	case WindowStyleMaximized:
		return WindowStyleMaximized, ShowCmdMaximized, nil
	case WindowStyleHidden:
		return WindowStyleHidden, ShowCmdHidden, nil
	default:
		return "", 0, fmt.Errorf("%w: unknown windowStyle %q (expected normal, minimized, maximized, or hidden)", ErrInvalidTarget, s)
	}
}

func formatWindowStyle(showCmd int32) string {
	switch showCmd {
	case ShowCmdNormal:
		return WindowStyleNormal
	case ShowCmdMinimized:
		return WindowStyleMinimized
	case ShowCmdMaximized:
		return WindowStyleMaximized
	case ShowCmdHidden:
		return WindowStyleHidden
	default:
		return fmt.Sprintf("unknown(%d)", showCmd)
	}
}

func formatShortcutSummary(action string, info ShortcutInfo, dryRun bool) string {
	prefix := action
	if dryRun {
		prefix = "dry run: " + action
	}
	cmd := info.TargetPath
	if info.TargetPath != "" && strings.ContainsAny(info.TargetPath, " \t") {
		cmd = `"` + info.TargetPath + `"`
	}
	if info.Arguments != "" {
		if cmd != "" {
			cmd += " " + info.Arguments
		} else {
			cmd = info.Arguments
		}
	}
	maskedCmd := cmdmask.Mask(cmd)
	var b strings.Builder
	b.WriteString(prefix)
	b.WriteByte(' ')
	b.WriteString(info.Path)
	b.WriteString(" -> ")
	b.WriteString(maskedCmd)
	if info.WorkingDir != "" {
		b.WriteString(" [dir=")
		b.WriteString(info.WorkingDir)
		b.WriteByte(']')
	}
	if info.WindowStyle != "" {
		b.WriteString(" [style=")
		b.WriteString(info.WindowStyle)
		b.WriteByte(']')
	}
	return cmdmask.Mask(b.String())
}

func runOnCOMSTA(fn func() error) error {
	ch := make(chan error, 1)
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		uninit := false
		if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err == nil {
			uninit = true
		} else if oleErr, ok := err.(*ole.OleError); ok && uint32(oleErr.Code()) == comSFalse {
			uninit = true
		} else {
			ch <- fmt.Errorf("shellops: COM STA initialization failed: %w", err)
			return
		}
		if uninit {
			defer ole.CoUninitialize()
		}
		ch <- fn()
	}()
	return <-ch
}

func createShellLinkCOM() (*iShellLinkW, *iPersistFile, error) {
	unk, err := ole.CreateInstance(clsidShellLink, iidIShellLinkW)
	if err != nil {
		return nil, nil, fmt.Errorf("shellops: create CLSID_ShellLink failed: %w", err)
	}
	var pfUnk *ole.IUnknown
	hr, _, _ := syscall.SyscallN(
		unk.VTable().QueryInterface,
		uintptr(unsafe.Pointer(unk)),
		uintptr(unsafe.Pointer(iidIPersistFile)),
		uintptr(unsafe.Pointer(&pfUnk)),
	)
	if int32(hr) < 0 {
		unk.Release()
		return nil, nil, fmt.Errorf("shellops: query IPersistFile failed: %w", ole.NewError(hr))
	}
	return (*iShellLinkW)(unsafe.Pointer(unk)), (*iPersistFile)(unsafe.Pointer(pfUnk)), nil
}

func readShortcutCOM(absPath string) (ShortcutInfo, error) {
	var out ShortcutInfo
	err := runOnCOMSTA(func() error {
		sl, pf, err := createShellLinkCOM()
		if err != nil {
			return err
		}
		defer sl.Release()
		defer pf.Release()

		if err := pf.load(absPath, stgmRead); err != nil {
			return fmt.Errorf("shellops: load shortcut %q: %w", absPath, err)
		}
		target, err := sl.getPath()
		if err != nil {
			return fmt.Errorf("shellops: read shortcut target: %w", err)
		}
		args, err := sl.getArguments()
		if err != nil {
			return fmt.Errorf("shellops: read shortcut arguments: %w", err)
		}
		workDir, err := sl.getWorkingDirectory()
		if err != nil {
			return fmt.Errorf("shellops: read shortcut workingDir: %w", err)
		}
		desc, err := sl.getDescription()
		if err != nil {
			return fmt.Errorf("shellops: read shortcut description: %w", err)
		}
		iconPath, iconIndex, err := sl.getIconLocation()
		if err != nil {
			return fmt.Errorf("shellops: read shortcut icon: %w", err)
		}
		showCmd, err := sl.getShowCmd()
		if err != nil {
			return fmt.Errorf("shellops: read shortcut windowStyle: %w", err)
		}
		out = ShortcutInfo{
			Path:        absPath,
			TargetPath:  target,
			Arguments:   args,
			WorkingDir:  workDir,
			Description: desc,
			IconPath:    iconPath,
			IconIndex:   iconIndex,
			ShowCmd:     showCmd,
		}
		return nil
	})
	if err != nil {
		return ShortcutInfo{}, err
	}
	if out.ShowCmd == ShowCmdNormal {
		if headerShow, ok := readHeaderShowCommand(absPath); ok && headerShow == uint32(ShowCmdHidden) {
			out.ShowCmd = ShowCmdHidden
		}
	}
	out.WindowStyle = formatWindowStyle(out.ShowCmd)
	return out, nil
}

func writeShortcutAtomic(absPath string, overwrite bool, showCmd int32, build func(sl *iShellLinkW, pf *iPersistFile, tmpPath string) error) error {
	var randBytes [6]byte
	if _, err := rand.Read(randBytes[:]); err != nil {
		return fmt.Errorf("shellops: generate temp suffix: %w", err)
	}
	tmpPath := fsx.SideName(absPath, ".filedo-tmp-"+hex.EncodeToString(randBytes[:])+".lnk")
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(tmpPath)
		}
	}()

	err := runOnCOMSTA(func() error {
		sl, pf, err := createShellLinkCOM()
		if err != nil {
			return err
		}
		defer sl.Release()
		defer pf.Release()
		return build(sl, pf, tmpPath)
	})
	if err != nil {
		return err
	}

	if showCmd == ShowCmdHidden {
		if err := patchHeaderShowCommandHidden(tmpPath); err != nil {
			return err
		}
	}

	if overwrite {
		err = fsx.RenameReplace(tmpPath, absPath)
	} else {
		err = fsx.RenameNoReplace(tmpPath, absPath)
		if errors.Is(err, fsx.ErrDestinationExists) {
			return fmt.Errorf("%w: shortcut %q already exists (set overwrite to replace)", ErrRefused, absPath)
		}
	}
	if err != nil {
		return fmt.Errorf("shellops: commit shortcut %q: %w", absPath, err)
	}
	keep = true
	return nil
}

func isValidLnkHeader(hdr []byte) bool {
	if len(hdr) < lnkHeaderSize {
		return false
	}
	if binary.LittleEndian.Uint32(hdr[0:4]) != lnkHeaderSize {
		return false
	}
	return bytes.Equal(hdr[4:20], lnkHeaderCLSIDBytes[:])
}

func readHeaderShowCommand(path string) (uint32, bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	var hdr [lnkHeaderSize]byte
	n, err := f.Read(hdr[:])
	if err != nil || n < lnkHeaderSize || !isValidLnkHeader(hdr[:]) {
		return 0, false
	}
	return binary.LittleEndian.Uint32(hdr[lnkShowCommandOffset : lnkShowCommandOffset+4]), true
}

func patchHeaderShowCommandHidden(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("shellops: open shortcut temp file for showCmd patch: %w", err)
	}
	defer f.Close()
	var hdr [lnkHeaderSize]byte
	n, err := f.Read(hdr[:])
	if err != nil || n < lnkHeaderSize || !isValidLnkHeader(hdr[:]) {
		return nil
	}
	if binary.LittleEndian.Uint32(hdr[lnkShowCommandOffset:lnkShowCommandOffset+4]) == uint32(ShowCmdHidden) {
		return nil
	}
	var zero [4]byte
	if _, err := f.WriteAt(zero[:], lnkShowCommandOffset); err != nil {
		return fmt.Errorf("shellops: patch shortcut hidden windowStyle: %w", err)
	}
	return f.Sync()
}

func comHRError(hr uintptr) error {
	if int32(hr) < 0 {
		return ole.NewError(hr)
	}
	return nil
}

func (sl *iShellLinkW) getPath() (string, error) {
	buf := make([]uint16, shortcutBufLen)
	hr, _, _ := syscall.SyscallN(
		sl.vtable().GetPath,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		0,
		uintptr(slgpRawPath),
	)
	if err := comHRError(hr); err != nil {
		return "", err
	}
	val := windows.UTF16ToString(buf)
	if val != "" && uint32(hr) != comSFalse {
		return val, nil
	}
	clear(buf)
	hr, _, _ = syscall.SyscallN(
		sl.vtable().GetPath,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		0,
		0,
	)
	if err := comHRError(hr); err != nil {
		return "", err
	}
	if fallback := windows.UTF16ToString(buf); fallback != "" {
		return fallback, nil
	}
	return val, nil
}

func (sl *iShellLinkW) setPath(path string) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(
		sl.vtable().SetPath,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(p)),
	)
	return comHRError(hr)
}

func (sl *iShellLinkW) getArguments() (string, error) {
	buf := make([]uint16, shortcutBufLen)
	hr, _, _ := syscall.SyscallN(
		sl.vtable().GetArguments,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if err := comHRError(hr); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func (sl *iShellLinkW) setArguments(args string) error {
	p, err := windows.UTF16PtrFromString(args)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(
		sl.vtable().SetArguments,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(p)),
	)
	return comHRError(hr)
}

func (sl *iShellLinkW) getWorkingDirectory() (string, error) {
	buf := make([]uint16, shortcutBufLen)
	hr, _, _ := syscall.SyscallN(
		sl.vtable().GetWorkingDirectory,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if err := comHRError(hr); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func (sl *iShellLinkW) setWorkingDirectory(dir string) error {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(
		sl.vtable().SetWorkingDirectory,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(p)),
	)
	return comHRError(hr)
}

func (sl *iShellLinkW) getDescription() (string, error) {
	buf := make([]uint16, shortcutBufLen)
	hr, _, _ := syscall.SyscallN(
		sl.vtable().GetDescription,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
	)
	if err := comHRError(hr); err != nil {
		return "", err
	}
	return windows.UTF16ToString(buf), nil
}

func (sl *iShellLinkW) setDescription(desc string) error {
	p, err := windows.UTF16PtrFromString(desc)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(
		sl.vtable().SetDescription,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(p)),
	)
	return comHRError(hr)
}

func (sl *iShellLinkW) getIconLocation() (string, int32, error) {
	buf := make([]uint16, shortcutBufLen)
	var iconIndex int32
	hr, _, _ := syscall.SyscallN(
		sl.vtable().GetIconLocation,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(len(buf)),
		uintptr(unsafe.Pointer(&iconIndex)),
	)
	if err := comHRError(hr); err != nil {
		return "", 0, err
	}
	return windows.UTF16ToString(buf), iconIndex, nil
}

func (sl *iShellLinkW) setIconLocation(path string, index int32) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(
		sl.vtable().SetIconLocation,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(p)),
		uintptr(index),
	)
	return comHRError(hr)
}

func (sl *iShellLinkW) getShowCmd() (int32, error) {
	var showCmd int32
	hr, _, _ := syscall.SyscallN(
		sl.vtable().GetShowCmd,
		uintptr(unsafe.Pointer(sl)),
		uintptr(unsafe.Pointer(&showCmd)),
	)
	if err := comHRError(hr); err != nil {
		return 0, err
	}
	return showCmd, nil
}

func (sl *iShellLinkW) setShowCmd(showCmd int32) error {
	hr, _, _ := syscall.SyscallN(
		sl.vtable().SetShowCmd,
		uintptr(unsafe.Pointer(sl)),
		uintptr(showCmd),
	)
	return comHRError(hr)
}

func (pf *iPersistFile) load(path string, mode uint32) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	hr, _, _ := syscall.SyscallN(
		pf.vtable().Load,
		uintptr(unsafe.Pointer(pf)),
		uintptr(unsafe.Pointer(p)),
		uintptr(mode),
	)
	return comHRError(hr)
}

func (pf *iPersistFile) save(path string, remember bool) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var fRemember uintptr
	if remember {
		fRemember = 1
	}
	hr, _, _ := syscall.SyscallN(
		pf.vtable().Save,
		uintptr(unsafe.Pointer(pf)),
		uintptr(unsafe.Pointer(p)),
		fRemember,
	)
	return comHRError(hr)
}
