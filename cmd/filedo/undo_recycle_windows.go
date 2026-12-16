//go:build windows

package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unsafe"

	"filedo/fsx"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Windows Recycle Bin integration for undoable delete, move and replace (FILEDO-0299).

var (
	undoShell32            = windows.NewLazySystemDLL("shell32.dll")
	procSHFileOperationW   = undoShell32.NewProc("SHFileOperationW")
	procSHQueryRecycleBinW = undoShell32.NewProc("SHQueryRecycleBinW")
	procSHChangeNotify     = undoShell32.NewProc("SHChangeNotify")
)

const (
	foDelete          uint32 = 0x0003
	fofSilent         uint16 = 0x0004
	fofNoConfirmation uint16 = 0x0010
	fofAllowUndo      uint16 = 0x0040
	fofNoErrorUI      uint16 = 0x0400

	shcneUpdateDir uint32 = 0x00001000
	shcnfPathW     uint32 = 0x0005
)

type shQueryRBInfo struct {
	cbSize      uint32
	_pad        uint32
	i64Size     int64
	i64NumItems int64
}

type shFileOpStructW struct {
	hwnd                  uintptr
	wFunc                 uint32
	pFrom                 *uint16
	pTo                   *uint16
	fFlags                uint16
	fAnyOperationsAborted int32
	hNameMappings         uintptr
	lpszProgressTitle     *uint16
}

// recycleVolumeInfo describes Recycle Bin support and limits for one volume.
type recycleVolumeInfo struct {
	Supported        bool
	Reason           string
	VolumeRoot       string
	MaxCapacityBytes int64
	RecycleBinDir    string
}

// recycleRecord identifies one displaced object inside the Windows Recycle Bin.
type recycleRecord struct {
	InfoPath   string
	DataPath   string
	OrigPath   string
	VolumeRoot string
	DeletedAt  time.Time
}

type recycleBackend interface {
	CheckVolume(volRoot string) (recycleVolumeInfo, error)
	Recycle(absPath string) (recycleRecord, error)
	FindRecycled(absPath string, since time.Time) (recycleRecord, bool)
	Exists(rec recycleRecord) bool
	RestoreFile(rec recycleRecord, origPath string) error
	RemoveMetadata(rec recycleRecord) error
	NotifyChange(path string)
}

// recycleBatchWaveSize caps one batched Recycle Bin move / undo journal wave
// so 1000+ file deletes run in a handful of SHFileOperationW + bin-scan calls
// while keeping stop-file checks and crash-recovery windows responsive.
const recycleBatchWaveSize = 256

// batchRecycleBackend is an optional batch optimization implemented by the Windows Recycle Bin backend.
type batchRecycleBackend interface {
	RecycleBatch(absPaths []string) ([]recycleRecord, []error)
}

var undoRecycle recycleBackend = windowsRecycleBackend{}

type windowsRecycleBackend struct{}

var (
	cachedUserSIDMu sync.Mutex
	cachedUserSID   string
)

func currentUserSIDString() (string, error) {
	cachedUserSIDMu.Lock()
	defer cachedUserSIDMu.Unlock()
	if cachedUserSID != "" {
		return cachedUserSID, nil
	}
	var tok windows.Token
	err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok)
	if err != nil {
		return "", err
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", err
	}
	sid := tu.User.Sid.String()
	cachedUserSID = sid
	return sid, nil
}

func stripWin32PrefixForShell(p string) string {
	clean := filepath.Clean(p)
	if hasPrefixFold(clean, `\\?\UNC\`) {
		return `\\` + clean[len(`\\?\UNC\`):]
	}
	if strings.HasPrefix(clean, `\\?\`) && len(clean) >= 6 && clean[5] == ':' {
		return clean[4:]
	}
	return clean
}

func volumeRootForUndoPath(p string) (string, error) {
	winPath := stripWin32PrefixForShell(p)
	if strings.HasPrefix(winPath, `\\`) || strings.HasPrefix(winPath, "//") {
		return "", nil
	}
	vol, err := fsx.VolumePathName(winPath)
	if err != nil {
		return "", err
	}
	return vol, nil
}

func defaultRecycleMaxBytes(volRoot string) int64 {
	ptr, err := windows.UTF16PtrFromString(volRoot)
	if err != nil {
		return 0
	}
	var freeAvail, totalBytes, totalFree uint64
	if err := windows.GetDiskFreeSpaceEx(ptr, &freeAvail, &totalBytes, &totalFree); err != nil || totalBytes == 0 {
		return 0
	}
	const fortyGiB = uint64(40) * 1024 * 1024 * 1024
	if totalBytes <= fortyGiB {
		return int64(totalBytes / 10)
	}
	return int64(fortyGiB/10 + (totalBytes-fortyGiB)/20)
}

// recycleShellMu serialises the shell calls of this file. The verbs recycle from
// several workers at once, and concurrent SHFileOperationW calls crash the
// process with an access violation inside the shell.
var recycleShellMu sync.Mutex

func shellFileOperation(op *shFileOpStructW) (uintptr, error) {
	recycleShellMu.Lock()
	defer recycleShellMu.Unlock()
	ret, _, callErr := procSHFileOperationW.Call(uintptr(unsafe.Pointer(op)))
	return ret, callErr
}

// recycleBinSeen holds the volume roots whose Recycle Bin has answered in this
// process. SHQueryRecycleBinW sizes the whole bin on every call (hundreds of
// milliseconds with a few thousand items in it), and Recycle runs CheckVolume
// once per file, so only the first file of a volume asks. A failure is not
// kept, and the settings that can change mid-run are still read every time.
var recycleBinSeen sync.Map

func recycleBinAnswers(root string, rootPtr *uint16) bool {
	recycleShellMu.Lock()
	defer recycleShellMu.Unlock()
	if _, ok := recycleBinSeen.Load(root); ok {
		return true
	}
	var rb shQueryRBInfo
	rb.cbSize = uint32(unsafe.Sizeof(rb))
	if hr, _, _ := procSHQueryRecycleBinW.Call(uintptr(unsafe.Pointer(rootPtr)), uintptr(unsafe.Pointer(&rb))); hr != 0 {
		return false
	}
	recycleBinSeen.Store(root, struct{}{})
	return true
}

func (windowsRecycleBackend) CheckVolume(volRoot string) (recycleVolumeInfo, error) {
	info := recycleVolumeInfo{VolumeRoot: volRoot}
	if strings.TrimSpace(volRoot) == "" || strings.HasPrefix(volRoot, `\\`) || strings.HasPrefix(volRoot, "//") {
		info.Reason = "network folders have no Windows Recycle Bin"
		return info, nil
	}
	root := ensureTrailingSepLocal(stripWin32PrefixForShell(volRoot))
	if resolved, err := fsx.VolumePathName(root); err == nil && resolved != "" {
		root = resolved
	}
	info.VolumeRoot = root

	rootPtr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return info, err
	}
	if dt := windows.GetDriveType(rootPtr); dt != windows.DRIVE_FIXED {
		info.Reason = "this drive has no Windows Recycle Bin (only fixed local drives keep deleted items in the Recycle Bin)"
		return info, nil
	}

	if !recycleBinAnswers(root, rootPtr) {
		info.Reason = fmt.Sprintf("Windows Recycle Bin is unavailable on %s", root)
		return info, nil
	}

	sid, err := currentUserSIDString()
	if err != nil {
		return info, fmt.Errorf("cannot determine current Windows user SID: %w", err)
	}
	info.RecycleBinDir = filepath.Join(root, "$Recycle.Bin", sid)

	volGUIDBuf := make([]uint16, 128)
	if err := windows.GetVolumeNameForVolumeMountPoint(rootPtr, &volGUIDBuf[0], uint32(len(volGUIDBuf))); err == nil {
		volName := windows.UTF16ToString(volGUIDBuf)
		if start := strings.IndexByte(volName, '{'); start >= 0 {
			if end := strings.IndexByte(volName[start:], '}'); end > 0 {
				guid := volName[start : start+end+1]
				regPath := `Software\Microsoft\Windows\CurrentVersion\Explorer\BitBucket\Volume\` + guid
				k, rerr := registry.OpenKey(registry.CURRENT_USER, regPath, registry.QUERY_VALUE)
				if rerr == nil {
					defer k.Close()
					if nuke, _, nerr := k.GetIntegerValue("NukeOnDelete"); nerr == nil && nuke != 0 {
						info.Reason = fmt.Sprintf("Recycle Bin is disabled on %s (files are set to bypass the Recycle Bin)", root)
						return info, nil
					}
					if maxMB, _, merr := k.GetIntegerValue("MaxCapacity"); merr == nil {
						if maxMB == 0 {
							info.Reason = fmt.Sprintf("Recycle Bin size limit is 0 on %s", root)
							return info, nil
						}
						info.MaxCapacityBytes = int64(maxMB) * 1024 * 1024
					}
				}
			}
		}
	}
	if info.MaxCapacityBytes <= 0 {
		info.MaxCapacityBytes = defaultRecycleMaxBytes(root)
	}
	if info.MaxCapacityBytes <= 0 {
		info.Reason = fmt.Sprintf("cannot determine Recycle Bin size limit on %s", root)
		return info, nil
	}
	info.Supported = true
	return info, nil
}

func wrapShellOpError(action string, ret uintptr, aborted int32, callErr error) error {
	if ret == uintptr(errSharingViolation) || ret == uintptr(errLockViolation) || ret == uintptr(errUserMappedFileSection) {
		return fmt.Errorf("%s (shell code %d): %w", action, ret, syscall.Errno(ret))
	}
	if callErr != nil && callErr != windows.ERROR_SUCCESS {
		return fmt.Errorf("%s (shell code %d): %w", action, ret, callErr)
	}
	return fmt.Errorf("%s (shell code %d, aborted=%d)", action, ret, aborted)
}

func (b windowsRecycleBackend) Recycle(absPath string) (recycleRecord, error) {
	winPath := stripWin32PrefixForShell(absPath)
	volRoot, err := volumeRootForUndoPath(winPath)
	if err != nil || volRoot == "" {
		return recycleRecord{}, fmt.Errorf("cannot move %q to the Recycle Bin: no local volume Recycle Bin", absPath)
	}
	volInfo, err := b.CheckVolume(volRoot)
	if err != nil {
		return recycleRecord{}, err
	}
	if !volInfo.Supported {
		return recycleRecord{}, fmt.Errorf("cannot move %q to the Recycle Bin: %s", absPath, volInfo.Reason)
	}

	beforeSet := snapshotRecycleInfoNames(volInfo.RecycleBinDir)
	beforeTime := time.Now()

	u16, err := windows.UTF16FromString(winPath)
	if err != nil {
		return recycleRecord{}, err
	}
	// SHFileOperationW requires a double-NUL terminated buffer.
	u16 = append(u16, 0)

	op := shFileOpStructW{
		wFunc:  foDelete,
		pFrom:  &u16[0],
		fFlags: fofAllowUndo | fofNoConfirmation | fofNoErrorUI | fofSilent,
	}
	ret, callErr := shellFileOperation(&op)
	if ret != 0 || op.fAnyOperationsAborted != 0 {
		return recycleRecord{}, wrapShellOpError(fmt.Sprintf("cannot move %q to the Recycle Bin", winPath), ret, op.fAnyOperationsAborted, callErr)
	}
	if _, serr := os.Lstat(winPath); serr == nil || !errors.Is(serr, os.ErrNotExist) {
		return recycleRecord{}, fmt.Errorf("path %q still exists after Recycle Bin move", winPath)
	}

	rec, ok := findRecycleMatch(volInfo.RecycleBinDir, volInfo.VolumeRoot, winPath, beforeSet, beforeTime.Add(-5*time.Second))
	if !ok {
		return recycleRecord{}, fmt.Errorf("moved %q to the Recycle Bin, but could not verify its Recycle Bin entry in %s", winPath, volInfo.RecycleBinDir)
	}
	return rec, nil
}

type recycleBatchItem struct {
	idx     int
	winPath string
	key     string
}

func (b windowsRecycleBackend) RecycleBatch(absPaths []string) ([]recycleRecord, []error) {
	recs := make([]recycleRecord, len(absPaths))
	errs := make([]error, len(absPaths))
	if len(absPaths) == 0 {
		return recs, errs
	}
	if len(absPaths) == 1 {
		rec, err := b.Recycle(absPaths[0])
		recs[0] = rec
		errs[0] = err
		return recs, errs
	}

	byVol := make(map[string][]recycleBatchItem)
	var volOrder []string
	for i, absPath := range absPaths {
		winPath := stripWin32PrefixForShell(absPath)
		volRoot, err := volumeRootForUndoPath(winPath)
		if err != nil || volRoot == "" {
			errs[i] = fmt.Errorf("cannot move %q to the Recycle Bin: no local volume Recycle Bin", absPath)
			continue
		}
		vkey := strings.ToUpper(volRoot)
		if _, ok := byVol[vkey]; !ok {
			volOrder = append(volOrder, vkey)
		}
		byVol[vkey] = append(byVol[vkey], recycleBatchItem{
			idx:     i,
			winPath: winPath,
			key:     strings.ToLower(filepath.Clean(winPath)),
		})
	}

	for _, vkey := range volOrder {
		group := byVol[vkey]
		volRoot := ensureTrailingSepLocal(vkey)
		volInfo, err := b.CheckVolume(volRoot)
		if err != nil {
			for _, it := range group {
				errs[it.idx] = err
			}
			continue
		}
		if !volInfo.Supported {
			for _, it := range group {
				errs[it.idx] = fmt.Errorf("cannot move %q to the Recycle Bin: %s", absPaths[it.idx], volInfo.Reason)
			}
			continue
		}

		for start := 0; start < len(group); start += recycleBatchWaveSize {
			end := start + recycleBatchWaveSize
			if end > len(group) {
				end = len(group)
			}
			b.recycleVolumeChunk(volInfo, group[start:end], absPaths, recs, errs)
		}
	}
	return recs, errs
}

func (b windowsRecycleBackend) recycleVolumeChunk(volInfo recycleVolumeInfo, chunk []recycleBatchItem, absPaths []string, recs []recycleRecord, errs []error) {
	beforeSet := snapshotRecycleInfoNames(volInfo.RecycleBinDir)
	beforeTime := time.Now()

	pending := chunk
	allRemoved := make([]recycleBatchItem, 0, len(chunk))
	wants := make(map[string]struct{}, len(chunk))
	zeroProgressFails := 0

	for len(pending) > 0 {
		var pFrom []uint16
		encodable := make([]recycleBatchItem, 0, len(pending))
		for _, it := range pending {
			u16, uerr := windows.UTF16FromString(it.winPath)
			if uerr != nil {
				errs[it.idx] = uerr
				continue
			}
			pFrom = append(pFrom, u16...)
			encodable = append(encodable, it)
		}
		if len(encodable) == 0 {
			break
		}
		// SHFileOperationW requires a double-NUL terminated buffer across the whole list.
		pFrom = append(pFrom, 0)

		op := shFileOpStructW{
			wFunc:  foDelete,
			pFrom:  &pFrom[0],
			fFlags: fofAllowUndo | fofNoConfirmation | fofNoErrorUI | fofSilent,
		}
		ret, callErr := shellFileOperation(&op)
		var batchErr error
		if ret != 0 || op.fAnyOperationsAborted != 0 {
			batchErr = wrapShellOpError("cannot move items to the Recycle Bin", ret, op.fAnyOperationsAborted, callErr)
		}

		var still []recycleBatchItem
		removedThisIter := 0
		for _, it := range encodable {
			if _, serr := os.Lstat(it.winPath); errors.Is(serr, os.ErrNotExist) {
				allRemoved = append(allRemoved, it)
				wants[it.key] = struct{}{}
				removedThisIter++
			} else {
				still = append(still, it)
			}
		}
		if len(still) == 0 {
			break
		}
		if batchErr == nil {
			for _, it := range still {
				errs[it.idx] = fmt.Errorf("path %q still exists after Recycle Bin move", it.winPath)
			}
			break
		}
		if len(still) == 1 {
			errs[still[0].idx] = batchErr
			break
		}

		// SHFileOperationW processes pFrom in order and stops on the failing item;
		// isolate still[0] individually and continue with the remaining suffix.
		rec, rerr := b.Recycle(absPaths[still[0].idx])
		if rerr != nil {
			errs[still[0].idx] = rerr
		} else {
			recs[still[0].idx] = rec
		}
		if removedThisIter == 0 && rerr != nil {
			zeroProgressFails++
			if zeroProgressFails >= 8 {
				for _, it := range still[1:] {
					errs[it.idx] = batchErr
				}
				break
			}
		} else {
			zeroProgressFails = 0
		}
		pending = still[1:]
	}

	if len(wants) > 0 {
		matched := findRecycleMatchesBatch(volInfo.RecycleBinDir, volInfo.VolumeRoot, wants, beforeSet, beforeTime.Add(-5*time.Second))
		for _, it := range allRemoved {
			if rec, ok := matched[it.key]; ok {
				recs[it.idx] = rec
			} else {
				errs[it.idx] = fmt.Errorf("moved %q to the Recycle Bin, but could not verify its Recycle Bin entry in %s", it.winPath, volInfo.RecycleBinDir)
			}
		}
	}
}

func (b windowsRecycleBackend) FindRecycled(absPath string, since time.Time) (recycleRecord, bool) {
	winPath := stripWin32PrefixForShell(absPath)
	volRoot, err := volumeRootForUndoPath(winPath)
	if err != nil || volRoot == "" {
		return recycleRecord{}, false
	}
	sid, err := currentUserSIDString()
	if err != nil {
		return recycleRecord{}, false
	}
	rbDir := filepath.Join(volRoot, "$Recycle.Bin", sid)
	return findRecycleMatch(rbDir, volRoot, winPath, nil, since.Add(-5*time.Second))
}

func (windowsRecycleBackend) Exists(rec recycleRecord) bool {
	if strings.TrimSpace(rec.DataPath) == "" {
		return false
	}
	_, err := os.Lstat(rec.DataPath)
	return err == nil
}

func (b windowsRecycleBackend) RestoreFile(rec recycleRecord, origPath string) error {
	if _, err := os.Lstat(rec.DataPath); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(origPath), 0o755); err != nil {
		return err
	}
	if err := renameNoReplaceWithLockRetry(nil, rec.DataPath, origPath); err != nil {
		return err
	}
	if rec.InfoPath != "" {
		_ = os.Remove(rec.InfoPath)
	}
	b.NotifyChange(origPath)
	if rec.InfoPath != "" {
		b.NotifyChange(rec.InfoPath)
	}
	return nil
}

func (b windowsRecycleBackend) RemoveMetadata(rec recycleRecord) error {
	if rec.InfoPath == "" {
		return nil
	}
	err := os.Remove(rec.InfoPath)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	b.NotifyChange(rec.InfoPath)
	return err
}

func (windowsRecycleBackend) NotifyChange(path string) {
	dir := filepath.Dir(stripWin32PrefixForShell(path))
	ptr, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return
	}
	if procSHChangeNotify.Find() != nil {
		return
	}
	_, _, _ = procSHChangeNotify.Call(uintptr(shcneUpdateDir), uintptr(shcnfPathW), uintptr(unsafe.Pointer(ptr)), 0)
}

func isRecycleInfoName(name string) bool {
	return len(name) >= 3 && name[0] == '$' && (name[1] == 'I' || name[1] == 'i')
}

func readDirNames(dir string) ([]string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return f.Readdirnames(-1)
}

func snapshotRecycleInfoNames(rbDir string) map[string]struct{} {
	names, err := readDirNames(rbDir)
	if err != nil {
		return nil
	}
	seen := make(map[string]struct{}, len(names))
	for _, name := range names {
		if isRecycleInfoName(name) {
			seen[strings.ToLower(name)] = struct{}{}
		}
	}
	return seen
}

func findRecycleMatch(rbDir, volRoot, winPath string, beforeSet map[string]struct{}, since time.Time) (recycleRecord, bool) {
	want := filepath.Clean(stripWin32PrefixForShell(winPath))
	key := strings.ToLower(want)
	matched := findRecycleMatchesBatch(rbDir, volRoot, map[string]struct{}{key: {}}, beforeSet, since)
	rec, ok := matched[key]
	return rec, ok
}

func findRecycleMatchesBatch(rbDir, volRoot string, wants map[string]struct{}, beforeSet map[string]struct{}, since time.Time) map[string]recycleRecord {
	out := make(map[string]recycleRecord, len(wants))
	if len(wants) == 0 {
		return out
	}
	names, err := readDirNames(rbDir)
	if err != nil {
		return out
	}

	scan := func(onlyNew bool) {
		for _, name := range names {
			if !isRecycleInfoName(name) {
				continue
			}
			if onlyNew && beforeSet != nil {
				if _, existed := beforeSet[strings.ToLower(name)]; existed {
					continue
				}
			}
			infoPath := filepath.Join(rbDir, name)
			orig, _, deletedAt, ok := parseRecycleInfoFile(infoPath)
			if !ok {
				continue
			}
			if !since.IsZero() && deletedAt.Before(since) {
				continue
			}
			origClean := filepath.Clean(stripWin32PrefixForShell(orig))
			key := strings.ToLower(origClean)
			if _, wanted := wants[key]; !wanted {
				continue
			}
			dataName := "$R" + name[2:]
			dataPath := filepath.Join(rbDir, dataName)
			if _, derr := os.Lstat(dataPath); derr != nil {
				continue
			}
			best, exists := out[key]
			if !exists || deletedAt.After(best.DeletedAt) {
				out[key] = recycleRecord{
					InfoPath:   infoPath,
					DataPath:   dataPath,
					OrigPath:   origClean,
					VolumeRoot: volRoot,
					DeletedAt:  deletedAt,
				}
			}
		}
	}

	if beforeSet != nil {
		scan(true)
	}
	if len(out) < len(wants) {
		scan(false)
	}
	return out
}

// parseRecycleInfoFile parses a Windows $I metadata file (version 1 on Vista/7/8
// and version 2 on Windows 10/11).
func parseRecycleInfoFile(path string) (origPath string, size int64, deletedAt time.Time, ok bool) {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < 28 {
		return "", 0, time.Time{}, false
	}
	version := binary.LittleEndian.Uint64(raw[0:8])
	size = int64(binary.LittleEndian.Uint64(raw[8:16]))
	ftRaw := int64(binary.LittleEndian.Uint64(raw[16:24]))
	if ftRaw > 0 {
		ft := windows.Filetime{
			LowDateTime:  uint32(uint64(ftRaw)),
			HighDateTime: uint32(uint64(ftRaw) >> 32),
		}
		deletedAt = time.Unix(0, ft.Nanoseconds())
	}

	var u16 []uint16
	switch version {
	case 2:
		if len(raw) < 28 {
			return "", 0, time.Time{}, false
		}
		charLen := binary.LittleEndian.Uint32(raw[24:28])
		byteLen := int(charLen) * 2
		if charLen == 0 || 28+byteLen > len(raw) {
			byteLen = len(raw) - 28
		}
		if byteLen < 2 {
			return "", 0, time.Time{}, false
		}
		n := byteLen / 2
		u16 = make([]uint16, n)
		for i := 0; i < n; i++ {
			u16[i] = binary.LittleEndian.Uint16(raw[28+i*2 : 30+i*2])
		}
	case 1:
		data := raw[24:]
		if len(data) < 2 {
			return "", 0, time.Time{}, false
		}
		n := len(data) / 2
		u16 = make([]uint16, n)
		for i := 0; i < n; i++ {
			u16[i] = binary.LittleEndian.Uint16(data[i*2 : i*2+2])
		}
	default:
		return "", 0, time.Time{}, false
	}

	origPath = windows.UTF16ToString(u16)
	if strings.TrimSpace(origPath) == "" {
		return "", 0, time.Time{}, false
	}
	// Ensure utf16 package is linked for tests/helpers if needed; UTF16ToString trims at first NUL.
	_ = utf16.Decode
	return origPath, size, deletedAt, true
}

func ensureTrailingSepLocal(p string) string {
	if strings.HasSuffix(p, `\`) {
		return p
	}
	return p + `\`
}

func isWindowsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	const stillActive = 259
	return code == stillActive
}
