package fileduplicates

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"filedo/fsx"
	"filedo/sysfolders"

	"golang.org/x/sys/windows"
)

// fileBasicInfo is FILE_BASIC_INFO (winbase.h). x/sys/windows names the class
// but not the struct. The explicit tail keeps the size at 40 bytes on 386 too.
type fileBasicInfo struct {
	CreationTime   int64
	LastAccessTime int64
	LastWriteTime  int64
	ChangeTime     int64
	FileAttributes uint32
	_              uint32
}

// filetimeToTime converts a FILETIME count (100 ns since 1601) to time.Time.
func filetimeToTime(ft int64) time.Time {
	f := windows.Filetime{LowDateTime: uint32(ft), HighDateTime: uint32(uint64(ft) >> 32)}
	return time.Unix(0, f.Nanoseconds())
}

// statTimes reads the creation and last access time the directory listing
// already carries (Win32FileAttributeData), so the walk costs no extra call.
func statTimes(info fs.FileInfo) (created, accessed time.Time) {
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && d != nil {
		return time.Unix(0, d.CreationTime.Nanoseconds()), time.Unix(0, d.LastAccessTime.Nanoseconds())
	}
	return info.ModTime(), info.ModTime()
}

// identify fills in the object identity of file: volume serial and file index
// (one file under two names shares them) and the change time, which a write
// moves even when it restores the size and the modification time.
func identify(file *DuplicateFileInfo) error {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(file.Path))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name,
		windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: file.Path, Err: err}
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &os.PathError{Op: "GetFileInformationByHandle", Path: file.Path, Err: err}
	}
	var basic fileBasicInfo
	if err := windows.GetFileInformationByHandleEx(h, windows.FileBasicInfo,
		(*byte)(unsafe.Pointer(&basic)), uint32(unsafe.Sizeof(basic))); err != nil {
		return &os.PathError{Op: "GetFileInformationByHandleEx", Path: file.Path, Err: err}
	}

	file.VolSerial = info.VolumeSerialNumber
	file.FileIndex = uint64(info.FileIndexHigh)<<32 | uint64(info.FileIndexLow)
	file.ChangeTime = filetimeToTime(basic.ChangeTime)
	file.CreatedTime = filetimeToTime(basic.CreationTime)
	file.HardLinks = info.NumberOfLinks
	file.identified = true
	return nil
}

// sameObject reports whether two existing paths name one file (B1 identity:
// volume serial + file ID, so a case variant, a second spelling and a hard
// link all count). A path that cannot be resolved is never the same.
func sameObject(a, b string) bool {
	same, err := fsx.SameFile(a, b)
	return err == nil && same
}

// forceCopyMove makes every move take the cross-volume path (copy, verify,
// delete). It exists for the tests, which have one volume.
var forceCopyMove = false

// isDestinationExists reports a no-replace move that found its name taken.
func isDestinationExists(err error) bool { return errors.Is(err, fsx.ErrDestinationExists) }

// moveNoReplace moves src to dst and never replaces an existing dst. On the
// same volume it is a rename without MOVEFILE_REPLACE_EXISTING; across volumes
// it is a copy through a partial file, a byte comparison of the copy against
// the source, and only then the removal of the source (DUP-04, SP-0027 B2).
// A destination that already exists yields fsx.ErrDestinationExists.
func moveNoReplace(ctx context.Context, src, dst string, stop func() bool) error {
	if !forceCopyMove {
		err := fsx.RenameNoReplace(src, dst)
		if err == nil || !errors.Is(err, windows.ERROR_NOT_SAME_DEVICE) {
			return err
		}
	}

	if ctx == nil {
		ctx = context.Background()
	}
	if err := fsx.CopyFile(ctx, src, dst, fsx.CopyOptions{}); err != nil {
		return err
	}
	same, err := sameContent(src, dst, stop)
	if err != nil || !same {
		os.Remove(dst)
		if err == nil {
			err = errors.New("the copy does not match the original")
		}
		return fmt.Errorf("copy of %s to %s did not verify: %w", src, dst, err)
	}
	if err := os.Remove(src); err != nil {
		// Leave things as they were: the original stays, the copy goes.
		os.Remove(dst)
		return fmt.Errorf("copied %s but could not remove it: %w", src, err)
	}
	return nil
}

// protectedPlace is a folder where deleting or moving duplicates needs an
// interactive confirmation, and which a scan skips unless it starts inside it.
type protectedPlace struct {
	path     string
	reason   string
	excluded bool // skipped by a scan that does not start inside it
}

// protectedPlaces unions authoritative Windows discovery with environment
// variables so a missing or false environment never drops protection while
// tests pointing variables at scratch folders keep working.
func protectedPlaces() []protectedPlace {
	var places []protectedPlace
	indexByKey := map[string]int{}
	add := func(p, reason string, excluded bool) {
		p = strings.TrimSpace(p)
		if p == "" {
			return
		}
		clean := filepath.Clean(p)
		key := strings.ToLower(clean)
		if idx, exists := indexByKey[key]; exists {
			if excluded && !places[idx].excluded {
				places[idx].excluded = true
				places[idx].reason = reason
			}
			return
		}
		indexByKey[key] = len(places)
		places = append(places, protectedPlace{path: clean, reason: reason, excluded: excluded})
	}
	for _, windir := range sysfolders.WindowsDirs() {
		add(windir, "the Windows folder", true)
	}
	for _, pf := range sysfolders.ProgramFilesDirs() {
		add(pf, "a Program Files folder", true)
	}
	add(os.TempDir(), "the system TEMP folder", false)
	return places
}

// relToVolume is id's final path below its volume root, with a leading
// separator: `\Windows\System32` for both `C:\Windows\System32` and
// `\\localhost\C$\Windows\System32`.
func relToVolume(id fsx.Identity) string { return id.RelToVolume() }

// identityWithin reports whether child is parent itself or lies below it, on
// the same volume, however either was spelled. The rule is fsx's, shared with
// the copy, compare and wipe guards (AUD-06-F1).
func identityWithin(child, parent fsx.Identity) bool { return child.LiesWithin(parent) }

// resolvedPlace is a protected place with its identity looked up.
type resolvedPlace struct {
	protectedPlace
	id fsx.Identity
}

// resolvePlaces looks every protected place up once; a place that does not
// exist on this machine is simply not there to protect.
func resolvePlaces() []resolvedPlace {
	var out []resolvedPlace
	for _, place := range protectedPlaces() {
		id, err := fsx.IdentityOf(place.path)
		if err != nil {
			continue
		}
		out = append(out, resolvedPlace{protectedPlace: place, id: id})
	}
	return out
}

// classifyProtected reports whether deleting or moving duplicates found at p
// needs an interactive confirmation, and why: the root of a drive or share,
// the Windows folder or anything in it, a Program Files folder or anything in
// it, or the system TEMP folder itself (DUP-06, the SP-0027 root classifier).
func classifyProtected(p string) (bool, string) {
	id, err := fsx.IdentityOf(p)
	if err != nil {
		return false, ""
	}
	if id.IsVolumeRoot() {
		if strings.HasPrefix(id.Volume, `\\`) && !strings.HasPrefix(id.Volume, `\\?\`) {
			return true, "the root of a network share"
		}
		return true, "the root of a drive"
	}
	for _, place := range resolvePlaces() {
		if place.excluded {
			if identityWithin(id, place.id) {
				return true, place.reason
			}
		} else if id.SameObject(place.id) {
			return true, place.reason
		}
	}
	return false, ""
}

// systemFolderClassifier returns a test for "is this file inside the Windows
// folder or a Program Files folder", with the places resolved once for all
// the files of a list.
func systemFolderClassifier() func(p string) (bool, string) {
	places := resolvePlaces()
	return func(p string) (bool, string) {
		id, err := fsx.IdentityOf(p)
		if err != nil {
			return false, ""
		}
		for _, place := range places {
			if place.excluded && identityWithin(id, place.id) {
				return true, place.reason
			}
		}
		return false, ""
	}
}

// scanExclusions names, in the spelling the walk of root produces, the
// protected folders a scan skips: the Windows folder and Program Files, when
// they lie below root. A scan that starts inside one of them is the user's
// explicit choice and skips nothing.
func scanExclusions(root string) []string {
	rootID, err := fsx.IdentityOf(root)
	if err != nil {
		return nil
	}
	rootRel := strings.TrimRight(relToVolume(rootID), `\`)
	var out []string
	for _, place := range resolvePlaces() {
		if !place.excluded || !identityWithin(place.id, rootID) || identityWithin(rootID, place.id) {
			continue
		}
		tail := relToVolume(place.id)[len(rootRel):]
		out = append(out, filepath.Join(root, tail))
	}
	return out
}

type preferDirTier struct {
	abs   string
	id    fsx.Identity
	hasID bool
}

// preferDirMatcher ranks file paths against ordered --prefer-dir folders using
// filesystem identity (fsx.IdentityOf) so subst drives, junctions, case
// differences, and alternate spellings resolve consistently.
type preferDirMatcher struct {
	tiers    []preferDirTier
	dirCache map[string]int
}

func pathWithinClean(childPath, parentDir string) bool {
	c := filepath.Clean(childPath)
	p := filepath.Clean(parentDir)
	if abs, err := fsx.Abs(c); err == nil {
		c = abs
	}
	if abs, err := fsx.Abs(p); err == nil {
		p = abs
	}
	lc, lp := strings.ToLower(c), strings.ToLower(p)
	if lc == lp {
		return true
	}
	if !strings.HasSuffix(lp, string(filepath.Separator)) {
		lp += string(filepath.Separator)
	}
	return strings.HasPrefix(lc, lp)
}

func newPreferDirMatcher(dirs []string) *preferDirMatcher {
	if len(dirs) == 0 {
		return nil
	}
	m := &preferDirMatcher{
		tiers:    make([]preferDirTier, 0, len(dirs)),
		dirCache: make(map[string]int),
	}
	for _, raw := range dirs {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs := filepath.Clean(trimmed)
		if a, err := fsx.Abs(abs); err == nil {
			abs = a
		}
		t := preferDirTier{abs: abs}
		if id, err := fsx.IdentityOf(abs); err == nil {
			t.id = id
			t.hasID = true
		}
		m.tiers = append(m.tiers, t)
	}
	if len(m.tiers) == 0 {
		return nil
	}
	return m
}

func (m *preferDirMatcher) tierOf(filePath string) int {
	if m == nil || len(m.tiers) == 0 {
		return 0
	}
	dir := filepath.Dir(filepath.Clean(filePath))
	key := strings.ToLower(dir)
	if tier, ok := m.dirCache[key]; ok {
		return tier
	}
	dirID, dirErr := fsx.IdentityOf(dir)
	best := len(m.tiers)
	for i, t := range m.tiers {
		if dirErr == nil && t.hasID {
			if identityWithin(dirID, t.id) {
				best = i
				break
			}
			continue
		}
		if pathWithinClean(filePath, t.abs) {
			best = i
			break
		}
	}
	m.dirCache[key] = best
	return best
}

// collapseScanRoots removes duplicate roots and roots that lie inside another
// scan root so multi-root scans never walk the same tree twice.
func collapseScanRoots(roots []string) []string {
	type resolvedRoot struct {
		abs   string
		id    fsx.Identity
		hasID bool
	}
	list := make([]resolvedRoot, 0, len(roots))
	for _, r := range roots {
		rr := resolvedRoot{abs: r}
		if id, err := fsx.IdentityOf(r); err == nil {
			rr.id = id
			rr.hasID = true
		}
		list = append(list, rr)
	}
	var out []string
	for i, cur := range list {
		covered := false
		for j, other := range list {
			if i == j {
				continue
			}
			if cur.hasID && other.hasID {
				if cur.id.SameObject(other.id) {
					if j < i {
						covered = true
						break
					}
					continue
				}
				if identityWithin(cur.id, other.id) {
					covered = true
					break
				}
			} else {
				if strings.EqualFold(cur.abs, other.abs) {
					if j < i {
						covered = true
						break
					}
					continue
				}
				if pathWithinClean(cur.abs, other.abs) {
					covered = true
					break
				}
			}
		}
		if !covered {
			out = append(out, cur.abs)
		}
	}
	return out
}

func sameDirPath(a, b string) bool {
	if same, err := fsx.SameFile(a, b); err == nil {
		return same
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if aa, err := fsx.Abs(ca); err == nil {
		ca = aa
	}
	if ab, err := fsx.Abs(cb); err == nil {
		cb = ab
	}
	return strings.EqualFold(ca, cb)
}

func isDirWithinAny(dir string, roots []string) bool {
	dirID, dirErr := fsx.IdentityOf(dir)
	for _, r := range roots {
		if dirErr == nil {
			if rID, rErr := fsx.IdentityOf(r); rErr == nil {
				if identityWithin(dirID, rID) {
					return true
				}
				continue
			}
		}
		if pathWithinClean(dir, r) {
			return true
		}
	}
	return false
}

func isVolumeRootDir(dir string) bool {
	if id, err := fsx.IdentityOf(dir); err == nil {
		return id.IsVolumeRoot()
	}
	clean := filepath.Clean(dir)
	return filepath.Dir(clean) == clean
}

func isReparseDir(path string, info fs.FileInfo) bool {
	if info == nil {
		return false
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return true
	}
	if d, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && d != nil {
		return d.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
	}
	return false
}
