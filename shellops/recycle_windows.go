//go:build windows

package shellops

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf16"
	"unsafe"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	// RecycleEmptyConfirmToken is the exact non-bypassable confirmation token
	// required by EmptyRecycleBin when DryRun is false.
	RecycleEmptyConfirmToken = "EMPTY"

	sherbNoConfirmation uint32 = 0x00000001
	sherbNoProgressUI   uint32 = 0x00000002
	sherbNoSound        uint32 = 0x00000004
	sherbDefaultFlags   uint32 = sherbNoConfirmation | sherbNoProgressUI | sherbNoSound

	shcneUpdateDir uint32 = 0x00001000
	shcnfIDList    uint32 = 0x0000
	shcnfPathW     uint32 = 0x0005

	// E_UNEXPECTED is returned by SHEmptyRecycleBinW on some Windows versions
	// when the target Recycle Bin is already empty.
	hresultEmptyUnexpected uint32 = 0x8000FFFF

	recycleInfoV1HeaderBytes = 24
	recycleInfoV2HeaderBytes = 28
	recycleInfoMaxFileBytes  = 128 * 1024
)

var (
	procSHEmptyRecycleBinW = shell32DLL.NewProc("SHEmptyRecycleBinW")
	procSHChangeNotify     = shell32DLL.NewProc("SHChangeNotify")
	procILCreateFromPathW  = shell32DLL.NewProc("ILCreateFromPathW")
	procILFree             = shell32DLL.NewProc("ILFree")

	errRecycleBinAlreadyEmpty = errors.New("shellops: recycle bin is already empty")

	recycleSIDMu     sync.Mutex
	cachedRecycleSID string
)

// RecycleBinRoot identifies one volume root and its per-user $Recycle.Bin\<SID> folder.
type RecycleBinRoot struct {
	VolumeRoot string
	BinDir     string
}

// RecycleBackend is the injectable seam over Windows Recycle Bin discovery,
// SHEmptyRecycleBinW, and SHChangeNotify so unit tests never touch host bins.
type RecycleBackend interface {
	BinRoots(driveFilter string) ([]RecycleBinRoot, error)
	Empty(rootPath string, flags uint32) error
	NotifyChange(path string)
}

var recycleBackendMu sync.RWMutex
var recycleBackend RecycleBackend = windowsRecycleBackend{}

// SetRecycleBackend replaces the package-level Recycle Bin backend (nil resets
// to the default Windows backend) and returns a restore function.
func SetRecycleBackend(b RecycleBackend) func() {
	recycleBackendMu.Lock()
	prev := recycleBackend
	if b == nil {
		recycleBackend = windowsRecycleBackend{}
	} else {
		recycleBackend = b
	}
	recycleBackendMu.Unlock()
	return func() {
		recycleBackendMu.Lock()
		recycleBackend = prev
		recycleBackendMu.Unlock()
	}
}

type windowsRecycleBackend struct{}

// RecycleItem describes one entry parsed from a Windows Vista+ $I metadata file.
type RecycleItem struct {
	ID            string    `json:"id"`
	OriginalPath  string    `json:"originalPath"`
	SizeBytes     int64     `json:"sizeBytes"`
	DeletedAt     time.Time `json:"deletedAt"`
	VolumeRoot    string    `json:"volumeRoot"`
	PayloadExists bool      `json:"payloadExists"`
	IsDir         bool      `json:"isDir"`
	InfoVersion   int       `json:"infoVersion"`
	InfoPath      string    `json:"-"`
	DataPath      string    `json:"-"`
}

// RecycleListRequest configures Recycle Bin enumeration and filtering.
type RecycleListRequest struct {
	Drive string `json:"drive,omitempty"`
	Match string `json:"match,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

// RecycleListResult reports matching Recycle Bin items and aggregate totals.
type RecycleListResult struct {
	Items      []RecycleItem `json:"items"`
	TotalCount int           `json:"totalCount"`
	TotalBytes int64         `json:"totalBytes"`
	Truncated  bool          `json:"truncated"`
	Drive      string        `json:"drive,omitempty"`
}

// RecycleRestoreRequest configures selective restore by ID or original path.
type RecycleRestoreRequest struct {
	ID           string `json:"id,omitempty"`
	OriginalPath string `json:"originalPath,omitempty"`
	TargetDir    string `json:"targetDir,omitempty"`
	Drive        string `json:"drive,omitempty"`
	DryRun       bool   `json:"dryRun,omitempty"`
}

// RecycleRestoreResult reports the validated or executed selective restore.
type RecycleRestoreResult struct {
	Item            RecycleItem `json:"item"`
	DestinationPath string      `json:"destinationPath"`
	DryRun          bool        `json:"dryRun"`
	Restored        bool        `json:"restored"`
	CreatedParents  bool        `json:"createdParents"`
	InfoRemoved     bool        `json:"infoRemoved"`
}

// RecycleEmptyRequest configures emptying the Recycle Bin.
// Force and Yes are present to model CLI flags explicitly and NEVER bypass
// the Confirm == RecycleEmptyConfirmToken safety gate.
type RecycleEmptyRequest struct {
	Drive   string `json:"drive,omitempty"`
	Confirm string `json:"confirm,omitempty"`
	Force   bool   `json:"force,omitempty"`
	Yes     bool   `json:"yes,omitempty"`
	DryRun  bool   `json:"dryRun,omitempty"`
}

// RecycleEmptyResult reports the dry-run preview or executed empty outcome.
type RecycleEmptyResult struct {
	Drive      string `json:"drive,omitempty"`
	ItemCount  int    `json:"itemCount"`
	TotalBytes int64  `json:"totalBytes"`
	DryRun     bool   `json:"dryRun"`
	Emptied    bool   `json:"emptied"`
}

func currentRecycleUserSID() (string, error) {
	recycleSIDMu.Lock()
	defer recycleSIDMu.Unlock()
	if cachedRecycleSID != "" {
		return cachedRecycleSID, nil
	}
	var tok windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY, &tok); err != nil {
		return "", fmt.Errorf("shellops: open process token: %w", err)
	}
	defer tok.Close()
	tu, err := tok.GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("shellops: get token user: %w", err)
	}
	sid := tu.User.Sid.String()
	if sid == "" {
		return "", errors.New("shellops: current user SID is empty")
	}
	cachedRecycleSID = sid
	return sid, nil
}

func (windowsRecycleBackend) BinRoots(driveFilter string) ([]RecycleBinRoot, error) {
	sid, err := currentRecycleUserSID()
	if err != nil {
		return nil, err
	}
	if driveFilter != "" {
		root, normErr := normalizeRecycleDrive(driveFilter)
		if normErr != nil {
			return nil, normErr
		}
		ptr, ptrErr := windows.UTF16PtrFromString(root)
		if ptrErr != nil {
			return nil, fmt.Errorf("%w: invalid drive root %q: %v", ErrInvalidTarget, root, ptrErr)
		}
		if windows.GetDriveType(ptr) != windows.DRIVE_FIXED {
			return []RecycleBinRoot{}, nil
		}
		return []RecycleBinRoot{{
			VolumeRoot: root,
			BinDir:     filepath.Join(root, "$Recycle.Bin", sid),
		}}, nil
	}

	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil, fmt.Errorf("shellops: get logical drives: %w", err)
	}
	var roots []RecycleBinRoot
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		root := string([]byte{'A' + byte(i), ':', '\\'})
		ptr, ptrErr := windows.UTF16PtrFromString(root)
		if ptrErr != nil {
			continue
		}
		if windows.GetDriveType(ptr) != windows.DRIVE_FIXED {
			continue
		}
		roots = append(roots, RecycleBinRoot{
			VolumeRoot: root,
			BinDir:     filepath.Join(root, "$Recycle.Bin", sid),
		})
	}
	return roots, nil
}

func (windowsRecycleBackend) Empty(rootPath string, flags uint32) error {
	var rootPtr *uint16
	if rootPath != "" {
		var err error
		rootPtr, err = windows.UTF16PtrFromString(rootPath)
		if err != nil {
			return fmt.Errorf("%w: invalid drive root %q: %v", ErrInvalidTarget, rootPath, err)
		}
	}
	hr, _, _ := procSHEmptyRecycleBinW.Call(0, uintptr(unsafe.Pointer(rootPtr)), uintptr(flags))
	code := uint32(hr)
	if code == 0 || code == 1 {
		return nil
	}
	if code == hresultEmptyUnexpected {
		return errRecycleBinAlreadyEmpty
	}
	if int32(code) < 0 {
		return fmt.Errorf("shellops: SHEmptyRecycleBinW failed (0x%08x)", code)
	}
	return nil
}

func (windowsRecycleBackend) NotifyChange(path string) {
	if strings.TrimSpace(path) == "" {
		return
	}
	if procSHChangeNotify.Find() != nil {
		return
	}
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return
	}
	if procILCreateFromPathW.Find() == nil && procILFree.Find() == nil {
		if pidl, _, _ := procILCreateFromPathW.Call(uintptr(unsafe.Pointer(ptr))); pidl != 0 {
			_, _, _ = procSHChangeNotify.Call(uintptr(shcneUpdateDir), uintptr(shcnfIDList), pidl, 0)
			_, _, _ = procILFree.Call(pidl)
			return
		}
	}
	_, _, _ = procSHChangeNotify.Call(uintptr(shcneUpdateDir), uintptr(shcnfPathW), uintptr(unsafe.Pointer(ptr)), 0)
}

// normalizeRecycleDrive accepts C, C:, C:\, or C:/ and returns C:\.
func normalizeRecycleDrive(raw string) (string, error) {
	if hasAnyControlChar(raw) {
		return "", fmt.Errorf("%w: drive contains control character", ErrInvalidTarget)
	}
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if IsRawDevicePath(s) {
		return "", fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, raw)
	}
	s = strings.TrimRight(s, `\/`)
	if len(s) == 1 && isASCIILetter(s[0]) {
		return strings.ToUpper(s) + `:\`, nil
	}
	if len(s) == 2 && isASCIILetter(s[0]) && s[1] == ':' {
		return strings.ToUpper(s) + `\`, nil
	}
	return "", fmt.Errorf("%w: drive must be a drive letter such as C:", ErrInvalidTarget)
}

func volumeTag(volumeRoot string) string {
	s := strings.TrimSpace(volumeRoot)
	if len(s) >= 2 && isASCIILetter(s[0]) && s[1] == ':' {
		return strings.ToUpper(s[:1])
	}
	return strings.ToUpper(strings.TrimRight(s, `\/:`))
}

func isRecycleInfoFileName(name string) bool {
	return len(name) >= 3 && name[0] == '$' && (name[1] == 'I' || name[1] == 'i')
}

// parseRecycleInfoFile reads and parses a Vista+ $I metadata file (v1 or v2).
func parseRecycleInfoFile(path string) (origPath string, sizeBytes int64, deletedAt time.Time, version int, err error) {
	info, err := os.Lstat(path)
	if err != nil {
		return "", 0, time.Time{}, 0, err
	}
	if !info.Mode().IsRegular() {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle metadata entry is not a regular file", ErrInvalidTarget)
	}
	if info.Size() > recycleInfoMaxFileBytes {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle metadata file exceeds %d bytes", ErrInvalidTarget, recycleInfoMaxFileBytes)
	}
	f, err := os.Open(path)
	if err != nil {
		return "", 0, time.Time{}, 0, err
	}
	defer f.Close()

	raw, err := io.ReadAll(io.LimitReader(f, recycleInfoMaxFileBytes+1))
	if err != nil {
		return "", 0, time.Time{}, 0, err
	}
	if len(raw) > recycleInfoMaxFileBytes {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle metadata file exceeds %d bytes", ErrInvalidTarget, recycleInfoMaxFileBytes)
	}
	return parseRecycleInfoBytes(raw)
}

// parseRecycleInfoBytes decodes Vista/7/8 ($I v1) and Windows 10/11 ($I v2) headers.
func parseRecycleInfoBytes(raw []byte) (origPath string, sizeBytes int64, deletedAt time.Time, version int, err error) {
	if len(raw) < recycleInfoV1HeaderBytes+2 {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: truncated recycle metadata header (%d bytes)", ErrInvalidTarget, len(raw))
	}
	ver := binary.LittleEndian.Uint64(raw[0:8])
	sizeRaw := binary.LittleEndian.Uint64(raw[8:16])
	if sizeRaw > math.MaxInt64 {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle item size overflows int64", ErrInvalidTarget)
	}
	ftRaw := binary.LittleEndian.Uint64(raw[16:24])
	if ftRaw > 0 {
		ft := windows.Filetime{
			LowDateTime:  uint32(ftRaw),
			HighDateTime: uint32(ftRaw >> 32),
		}
		deletedAt = time.Unix(0, ft.Nanoseconds()).UTC()
	}

	var pathBytes []byte
	switch ver {
	case 1:
		pathBytes = raw[recycleInfoV1HeaderBytes:]
	case 2:
		if len(raw) < recycleInfoV2HeaderBytes+2 {
			return "", 0, time.Time{}, 0, fmt.Errorf("%w: truncated recycle v2 metadata header (%d bytes)", ErrInvalidTarget, len(raw))
		}
		charLen := binary.LittleEndian.Uint32(raw[24:28])
		if charLen == 0 {
			return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle v2 metadata reports zero path length", ErrInvalidTarget)
		}
		avail := uint64(len(raw) - recycleInfoV2HeaderBytes)
		want := uint64(charLen) * 2
		if want > avail {
			want = avail
		}
		if want < 2 {
			return "", 0, time.Time{}, 0, fmt.Errorf("%w: truncated recycle v2 path payload", ErrInvalidTarget)
		}
		pathBytes = raw[recycleInfoV2HeaderBytes : recycleInfoV2HeaderBytes+int(want)]
	default:
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: unsupported recycle metadata version %d", ErrInvalidTarget, ver)
	}

	n := len(pathBytes) / 2
	if n == 0 {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle metadata contains no path units", ErrInvalidTarget)
	}
	u16 := make([]uint16, 0, n)
	for i := 0; i < n; i++ {
		unit := binary.LittleEndian.Uint16(pathBytes[i*2 : i*2+2])
		if unit == 0 {
			break
		}
		u16 = append(u16, unit)
	}
	origPath = string(utf16.Decode(u16))
	if strings.TrimSpace(origPath) == "" {
		return "", 0, time.Time{}, 0, fmt.Errorf("%w: recycle metadata path is empty", ErrInvalidTarget)
	}
	return origPath, int64(sizeRaw), deletedAt, int(ver), nil
}

func validateRecycleMatch(raw string) (pattern string, isGlob bool, err error) {
	if hasAnyControlChar(raw) {
		return "", false, fmt.Errorf("%w: match filter contains control character", ErrInvalidTarget)
	}
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", false, nil
	}
	lower := strings.ToLower(p)
	if strings.ContainsAny(lower, "*?[]") {
		if _, matchErr := filepath.Match(lower, ""); matchErr != nil {
			return "", false, fmt.Errorf("%w: invalid match glob %q: %v", ErrInvalidTarget, p, matchErr)
		}
		return lower, true, nil
	}
	return lower, false, nil
}

func matchesRecycleFilter(origPath, pattern string, isGlob bool) bool {
	if pattern == "" {
		return true
	}
	lowerFull := strings.ToLower(origPath)
	if !isGlob {
		return strings.Contains(lowerFull, pattern)
	}
	if ok, _ := filepath.Match(pattern, lowerFull); ok {
		return true
	}
	base := strings.ToLower(filepath.Base(origPath))
	ok, _ := filepath.Match(pattern, base)
	return ok
}

// ListRecycleBin enumerates $Recycle.Bin\<SID>\ across fixed local drives (or
// the injected RecycleBackend roots), parses v1/v2 $I headers, applies optional
// drive, match, and limit filters, and returns items sorted newest-first.
func ListRecycleBin(req RecycleListRequest) (RecycleListResult, error) {
	driveFilter, err := normalizeRecycleDrive(req.Drive)
	if err != nil {
		return RecycleListResult{}, err
	}
	if req.Limit < 0 {
		return RecycleListResult{}, fmt.Errorf("%w: limit must be non-negative", ErrInvalidTarget)
	}
	pattern, isGlob, err := validateRecycleMatch(req.Match)
	if err != nil {
		return RecycleListResult{}, err
	}

	roots, err := recycleBackend.BinRoots(driveFilter)
	if err != nil {
		return RecycleListResult{}, err
	}

	items := make([]RecycleItem, 0)
	var totalBytes int64
	for _, root := range roots {
		volRoot := strings.TrimSpace(root.VolumeRoot)
		if driveFilter != "" && !strings.EqualFold(normalizeVolumePrefix(volRoot), normalizeVolumePrefix(driveFilter)) {
			continue
		}
		entries, readErr := os.ReadDir(root.BinDir)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) || errors.Is(readErr, os.ErrPermission) {
				continue
			}
			return RecycleListResult{}, fmt.Errorf("shellops: read recycle bin %q: %w", root.BinDir, readErr)
		}
		tag := volumeTag(volRoot)
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			if !isRecycleInfoFileName(name) {
				continue
			}
			infoPath := filepath.Join(root.BinDir, name)
			origPath, sizeBytes, deletedAt, infoVer, parseErr := parseRecycleInfoFile(infoPath)
			if parseErr != nil {
				continue
			}
			if !matchesRecycleFilter(origPath, pattern, isGlob) {
				continue
			}
			suffix := name[2:]
			dataPath := filepath.Join(root.BinDir, "$R"+suffix)
			payloadExists := false
			isDir := false
			if fi, lerr := os.Lstat(dataPath); lerr == nil {
				payloadExists = true
				isDir = fi.IsDir()
			}
			totalBytes += sizeBytes
			items = append(items, RecycleItem{
				ID:            tag + ":" + suffix,
				OriginalPath:  origPath,
				SizeBytes:     sizeBytes,
				DeletedAt:     deletedAt,
				VolumeRoot:    volRoot,
				PayloadExists: payloadExists,
				IsDir:         isDir,
				InfoVersion:   infoVer,
				InfoPath:      infoPath,
				DataPath:      dataPath,
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if !items[i].DeletedAt.Equal(items[j].DeletedAt) {
			return items[i].DeletedAt.After(items[j].DeletedAt)
		}
		li := strings.ToLower(items[i].OriginalPath)
		lj := strings.ToLower(items[j].OriginalPath)
		if li != lj {
			return li < lj
		}
		return items[i].ID < items[j].ID
	})

	totalCount := len(items)
	truncated := false
	if req.Limit > 0 && len(items) > req.Limit {
		items = items[:req.Limit]
		truncated = true
	}
	return RecycleListResult{
		Items:      items,
		TotalCount: totalCount,
		TotalBytes: totalBytes,
		Truncated:  truncated,
		Drive:      driveFilter,
	}, nil
}

func normalizeVolumePrefix(p string) string {
	return strings.ToUpper(strings.TrimRight(strings.TrimSpace(p), `\/`))
}

func sameCleanRecyclePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(strings.TrimSpace(a)), filepath.Clean(strings.TrimSpace(b)))
}

func stripInfoPrefix(id string) string {
	if len(id) >= 3 && id[0] == '$' && (id[1] == 'I' || id[1] == 'i') {
		return id[2:]
	}
	return id
}

func selectRecycleItem(items []RecycleItem, id, origPath string) (RecycleItem, error) {
	if id != "" {
		var exact []RecycleItem
		for _, it := range items {
			if strings.EqualFold(it.ID, id) {
				exact = append(exact, it)
			}
		}
		var matches []RecycleItem
		if len(exact) > 0 {
			matches = exact
		} else if !strings.Contains(id, ":") {
			wantSuffix := stripInfoPrefix(id)
			for _, it := range items {
				parts := strings.SplitN(it.ID, ":", 2)
				if len(parts) == 2 && strings.EqualFold(parts[1], wantSuffix) {
					matches = append(matches, it)
				}
			}
		}
		if len(matches) == 0 {
			return RecycleItem{}, fmt.Errorf("%w: recycle item %q not found", ErrNotFound, id)
		}
		if len(matches) > 1 {
			return RecycleItem{}, fmt.Errorf("%w: recycle item ID %q is ambiguous across multiple volumes; specify <Drive>:<suffix>", ErrRefused, id)
		}
		chosen := matches[0]
		if origPath != "" && !sameCleanRecyclePath(chosen.OriginalPath, origPath) {
			return RecycleItem{}, fmt.Errorf("%w: recycle item %q does not match original path %q", ErrNotFound, id, origPath)
		}
		return chosen, nil
	}

	for _, it := range items {
		if sameCleanRecyclePath(it.OriginalPath, origPath) {
			return it, nil
		}
	}
	return RecycleItem{}, fmt.Errorf("%w: no recycle item found for original path %q", ErrNotFound, origPath)
}

// RestoreRecycleItem selectively restores one item by ID or original path back
// to its original location (or optional TargetDir), strictly refusing to
// silently overwrite any existing file or directory.
func RestoreRecycleItem(req RecycleRestoreRequest) (RecycleRestoreResult, error) {
	driveFilter, err := normalizeRecycleDrive(req.Drive)
	if err != nil {
		return RecycleRestoreResult{}, err
	}
	if hasAnyControlChar(req.ID) || hasControlOrNul(req.ID) {
		return RecycleRestoreResult{}, fmt.Errorf("%w: item ID contains control character", ErrInvalidTarget)
	}
	if hasAnyControlChar(req.OriginalPath) || hasControlOrNul(req.OriginalPath) {
		return RecycleRestoreResult{}, fmt.Errorf("%w: originalPath contains control character", ErrInvalidTarget)
	}
	if hasAnyControlChar(req.TargetDir) || hasControlOrNul(req.TargetDir) {
		return RecycleRestoreResult{}, fmt.Errorf("%w: targetDir contains control character", ErrInvalidTarget)
	}

	id := strings.TrimSpace(req.ID)
	origPath := strings.TrimSpace(req.OriginalPath)
	targetDir := strings.TrimSpace(req.TargetDir)
	if id == "" && origPath == "" {
		return RecycleRestoreResult{}, fmt.Errorf("%w: either id or originalPath is required", ErrInvalidTarget)
	}
	if origPath != "" && IsRawDevicePath(origPath) {
		return RecycleRestoreResult{}, fmt.Errorf("%w: raw device path %q is blocked", ErrRefused, origPath)
	}
	if targetDir != "" && IsRawDevicePath(targetDir) {
		return RecycleRestoreResult{}, fmt.Errorf("%w: raw device targetDir %q is blocked", ErrRefused, targetDir)
	}

	listed, err := ListRecycleBin(RecycleListRequest{Drive: driveFilter})
	if err != nil {
		return RecycleRestoreResult{}, err
	}
	item, err := selectRecycleItem(listed.Items, id, origPath)
	if err != nil {
		return RecycleRestoreResult{}, err
	}

	if _, lerr := os.Lstat(item.DataPath); lerr != nil {
		if errors.Is(lerr, os.ErrNotExist) {
			return RecycleRestoreResult{}, fmt.Errorf("%w: recycle payload %q is missing", ErrNotFound, item.DataPath)
		}
		return RecycleRestoreResult{}, fmt.Errorf("shellops: inspect recycle payload %q: %w", item.DataPath, lerr)
	}

	var destPath string
	if targetDir != "" {
		absTarget, absErr := filepath.Abs(targetDir)
		if absErr != nil {
			return RecycleRestoreResult{}, fmt.Errorf("%w: targetDir: %v", ErrInvalidTarget, absErr)
		}
		if IsRawDevicePath(absTarget) {
			return RecycleRestoreResult{}, fmt.Errorf("%w: raw device targetDir %q is blocked", ErrRefused, absTarget)
		}
		if ti, tErr := os.Stat(absTarget); tErr == nil && !ti.IsDir() {
			return RecycleRestoreResult{}, fmt.Errorf("%w: targetDir %q exists and is not a directory", ErrRefused, absTarget)
		}
		destPath = filepath.Join(absTarget, filepath.Base(item.OriginalPath))
	} else {
		destPath = filepath.Clean(item.OriginalPath)
	}

	if IsRawDevicePath(destPath) || fsx.DriveRoot(destPath) {
		return RecycleRestoreResult{}, fmt.Errorf("%w: destination %q is protected", ErrRefused, destPath)
	}

	parentDir := filepath.Dir(destPath)
	if pi, pErr := os.Stat(parentDir); pErr == nil && !pi.IsDir() {
		return RecycleRestoreResult{}, fmt.Errorf("%w: destination parent %q exists and is not a directory", ErrRefused, parentDir)
	} else if pErr != nil && !errors.Is(pErr, os.ErrNotExist) {
		return RecycleRestoreResult{}, fmt.Errorf("shellops: inspect destination parent %q: %w", parentDir, pErr)
	}

	if _, dErr := os.Lstat(destPath); dErr == nil {
		return RecycleRestoreResult{}, fmt.Errorf("%w: destination %q already exists; silent overwrite is refused", ErrRefused, destPath)
	} else if !errors.Is(dErr, os.ErrNotExist) {
		return RecycleRestoreResult{}, fmt.Errorf("shellops: inspect destination %q: %w", destPath, dErr)
	}

	_, parentErr := os.Stat(parentDir)
	createdParents := errors.Is(parentErr, os.ErrNotExist)

	res := RecycleRestoreResult{
		Item:            item,
		DestinationPath: destPath,
		DryRun:          req.DryRun,
		CreatedParents:  createdParents,
	}
	if req.DryRun {
		return res, nil
	}

	if createdParents {
		if mkErr := os.MkdirAll(parentDir, 0o755); mkErr != nil {
			return res, fmt.Errorf("shellops: create parent directory %q: %w", parentDir, mkErr)
		}
	}

	if moveErr := moveRecyclePayloadNoReplace(item.DataPath, destPath); moveErr != nil {
		return res, moveErr
	}
	res.Restored = true

	if remErr := os.Remove(item.InfoPath); remErr != nil && !errors.Is(remErr, os.ErrNotExist) {
		return res, fmt.Errorf("shellops: restored %q but failed to remove metadata %q: %w", destPath, item.InfoPath, remErr)
	}
	res.InfoRemoved = true

	recycleBackend.NotifyChange(parentDir)
	recycleBackend.NotifyChange(filepath.Dir(item.InfoPath))
	return res, nil
}

func moveRecyclePayloadNoReplace(src, dst string) error {
	err := fsx.RenameNoReplace(src, dst)
	if err == nil {
		return nil
	}
	if errors.Is(err, fsx.ErrDestinationExists) {
		return fmt.Errorf("%w: destination %q already exists; silent overwrite is refused", ErrRefused, dst)
	}
	if !errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) {
		return fmt.Errorf("shellops: restore payload to %q: %w", dst, err)
	}
	return copyCrossVolumeNoReplace(src, dst)
}

func copyCrossVolumeNoReplace(src, dst string) error {
	info, err := os.Lstat(src)
	if err != nil {
		return fmt.Errorf("shellops: inspect recycle payload %q: %w", src, err)
	}
	parentDir := filepath.Dir(dst)
	var staging string
	if info.IsDir() {
		staging, err = os.MkdirTemp(parentDir, ".filedo-restore-*")
		if err != nil {
			return fmt.Errorf("shellops: create staging dir in %q: %w", parentDir, err)
		}
		if copyErr := copyDirTree(src, staging); copyErr != nil {
			_ = os.RemoveAll(staging)
			return copyErr
		}
	} else {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: cross-volume restore only supports regular files and directories", ErrRefused)
		}
		staging, err = copyRegularFileToTemp(src, parentDir, info)
		if err != nil {
			return err
		}
	}
	if renErr := fsx.RenameNoReplace(staging, dst); renErr != nil {
		_ = os.RemoveAll(staging)
		if errors.Is(renErr, fsx.ErrDestinationExists) {
			return fmt.Errorf("%w: destination %q already exists; silent overwrite is refused", ErrRefused, dst)
		}
		return fmt.Errorf("shellops: commit restored payload to %q: %w", dst, renErr)
	}
	if remErr := os.RemoveAll(src); remErr != nil {
		return fmt.Errorf("shellops: restored %q but failed to remove source payload %q: %w", dst, src, remErr)
	}
	return nil
}

func copyRegularFileToTemp(src, parentDir string, info os.FileInfo) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()

	tmp, err := os.CreateTemp(parentDir, ".filedo-restore-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpPath)
	}
	if _, err := io.Copy(tmp, in); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Sync(); err != nil {
		cleanup()
		return "", err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	_ = os.Chmod(tmpPath, info.Mode().Perm())
	_ = os.Chtimes(tmpPath, info.ModTime(), info.ModTime())
	return tmpPath, nil
}

func copyDirTree(srcDir, dstDir string) error {
	entries, err := os.ReadDir(srcDir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		srcPath := filepath.Join(srcDir, entry.Name())
		dstPath := filepath.Join(dstDir, entry.Name())
		info, lerr := os.Lstat(srcPath)
		if lerr != nil {
			return lerr
		}
		if info.IsDir() {
			if err := os.Mkdir(dstPath, info.Mode().Perm()); err != nil {
				return err
			}
			if err := copyDirTree(srcPath, dstPath); err != nil {
				return err
			}
			continue
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%w: cross-volume restore encountered unsupported entry %q", ErrRefused, srcPath)
		}
		in, err := os.Open(srcPath)
		if err != nil {
			return err
		}
		out, err := os.OpenFile(dstPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm())
		if err != nil {
			_ = in.Close()
			return err
		}
		_, copyErr := io.Copy(out, in)
		syncErr := out.Sync()
		closeOutErr := out.Close()
		_ = in.Close()
		if copyErr != nil {
			return copyErr
		}
		if syncErr != nil {
			return syncErr
		}
		if closeOutErr != nil {
			return closeOutErr
		}
		_ = os.Chtimes(dstPath, info.ModTime(), info.ModTime())
	}
	return nil
}

// EmptyRecycleBin empties the Windows Recycle Bin (all fixed drives or one
// scoped drive). When DryRun is false, Confirm must equal RecycleEmptyConfirmToken
// ("EMPTY"); Force and Yes NEVER bypass this confirmation requirement.
func EmptyRecycleBin(req RecycleEmptyRequest) (RecycleEmptyResult, error) {
	driveFilter, err := normalizeRecycleDrive(req.Drive)
	if err != nil {
		return RecycleEmptyResult{}, err
	}
	listed, err := ListRecycleBin(RecycleListRequest{Drive: driveFilter})
	if err != nil {
		return RecycleEmptyResult{}, err
	}

	res := RecycleEmptyResult{
		Drive:      driveFilter,
		ItemCount:  listed.TotalCount,
		TotalBytes: listed.TotalBytes,
		DryRun:     req.DryRun,
	}
	if req.DryRun {
		return res, nil
	}
	// Non-bypassable safety gate: Force/Yes never skip explicit EMPTY confirmation.
	if req.Confirm != RecycleEmptyConfirmToken {
		return res, fmt.Errorf("%w: emptying the Recycle Bin requires explicit confirm=%q (force/yes cannot bypass this safety check)", ErrConfirmationRequired, RecycleEmptyConfirmToken)
	}

	if emptyErr := recycleBackend.Empty(driveFilter, sherbDefaultFlags); emptyErr != nil {
		if !(errors.Is(emptyErr, errRecycleBinAlreadyEmpty) && listed.TotalCount == 0) {
			return res, emptyErr
		}
	}
	res.Emptied = true
	return res, nil
}
