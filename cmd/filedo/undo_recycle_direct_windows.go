//go:build windows

package main

import (
	"context"
	"crypto/rand"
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

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"filedo/fsx"
)

// One plain file goes to the Recycle Bin here without the shell (FILEDO-1144).
// SHFileOperationW starts a large part of the shell for every process that calls
// it: 57-120 ms for a file of three bytes, once 313 ms. What it does for such a
// file is small and is what RestoreFile already undoes by hand: an information
// record $I<id> is written into the user's bin folder on the same volume, and
// the file is renamed to $R<id> beside it.
//
// This path only takes the case it can prove ordinary. It declines everything
// else, and every error, and the caller goes on with the shell, which then
// decides and words the refusal exactly as before. Declining changes nothing on
// disk.

const (
	// The shell removes the oldest items when the bin outgrows its limit, and
	// this path does not. Larger files stay with the shell, where its fixed cost
	// matters least and the limit matters most.
	recycleDirectMaxBytes = 16 << 20

	recycleDirectNameTries = 8

	// A run that has just used the shell may take larger files past it, up to
	// this many bytes and never more than a tenth of what the bin holds. Then the
	// shell gets one again and trims the bin.
	recycleDirectRunBytes = 1 << 30
)

// recyclePastShell says how much of a volume's bin this run has filled past the
// shell since the shell last trimmed it.
type recyclePastShell struct {
	trimmed bool
	bytes   int64
}

var (
	recyclePastShellMu sync.Mutex
	recyclePastShells  = map[string]recyclePastShell{}
)

// recycleShellTrimmed notes that the shell has just put an item into the bin.
func recycleShellTrimmed(volRoot string) {
	recyclePastShellMu.Lock()
	defer recyclePastShellMu.Unlock()
	recyclePastShells[volRoot] = recyclePastShell{trimmed: true}
}

func recycleWentPastShell(volRoot string, size int64) {
	recyclePastShellMu.Lock()
	defer recyclePastShellMu.Unlock()
	p := recyclePastShells[volRoot]
	p.bytes += size
	recyclePastShells[volRoot] = p
}

// recycleMayPassShell decides by size whether a file may go into the bin past the
// shell. A file on its own is only held to the fixed limit, as it always was.
func recycleMayPassShell(volInfo recycleVolumeInfo, size int64, batch bool) bool {
	recyclePastShellMu.Lock()
	defer recyclePastShellMu.Unlock()
	p := recyclePastShells[volInfo.VolumeRoot]
	fits := p.bytes+size <= min(recycleDirectRunBytes, volInfo.MaxCapacityBytes/10)
	if size <= recycleDirectMaxBytes {
		return fits || !batch
	}
	return fits && p.trimmed
}

// recycleDirectAttributes are the attributes of an ordinary file. Any other -
// a system file, a link, a cloud placeholder, an offline or encrypted file -
// leaves the file to the shell.
const recycleDirectAttributes = windows.FILE_ATTRIBUTE_HIDDEN | windows.FILE_ATTRIBUTE_ARCHIVE |
	windows.FILE_ATTRIBUTE_NORMAL | windows.FILE_ATTRIBUTE_TEMPORARY | windows.FILE_ATTRIBUTE_SPARSE_FILE |
	windows.FILE_ATTRIBUTE_COMPRESSED | windows.FILE_ATTRIBUTE_NOT_CONTENT_INDEXED |
	windows.FILE_ATTRIBUTE_INTEGRITY_STREAM | windows.FILE_ATTRIBUTE_NO_SCRUB_DATA

// recycleFileDirect moves winPath into the bin of its volume. ok is false when
// it declined; the file is then still where it was. A folder goes the same way
// when everything in it is ordinary (FILEDO-1398).
//
// id is the item name to try first, "" for any.
//
// A path that fsx.LiteralOnly reports comes with its prefix. There is no shell to leave it to, so
// only the size of the bin limits it.
func recycleFileDirect(volInfo recycleVolumeInfo, winPath string, batch bool, id string) (rec recycleRecord, ok bool) {
	literal := fsx.LiteralOnly(winPath)
	if !literal && !recycleDirectName(winPath) || recycleBinOffByPolicy() {
		return recycleRecord{}, false
	}
	// The shell creates the user's bin folder, with its own rights and icon, on
	// first use; until then there is nowhere to move the file to.
	bin, err := os.Lstat(volInfo.RecycleBinDir)
	if err != nil || !bin.IsDir() {
		return recycleRecord{}, false
	}

	namePtr, err := windows.UTF16PtrFromString(winPath)
	if err != nil {
		return recycleRecord{}, false
	}
	// Shared with nobody and with the right to write: a file another program has
	// open, a running program and a read-only file all refuse this, and the shell
	// gives its usual answer. The rename below goes through the same handle, so
	// what was checked is what moves.
	h, err := windows.CreateFile(namePtr,
		windows.DELETE|windows.FILE_WRITE_DATA|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
		0, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	folder, size := false, int64(0)
	if err != nil && !literal {
		// Without the backup flag a folder does not open at all. It is read first:
		// nothing can list it while it is open for a rename. A file manager that
		// shows it does not stop the rename, an open file inside does.
		if size, folder = ordinaryFolderSize(winPath, volInfo.MaxCapacityBytes); !folder {
			return recycleRecord{}, false
		}
		h, err = windows.CreateFile(namePtr, windows.DELETE|windows.FILE_READ_ATTRIBUTES|windows.SYNCHRONIZE,
			windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING,
			windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	}
	if err != nil {
		return recycleRecord{}, false
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return recycleRecord{}, false
	}
	ordinary := uint32(recycleDirectAttributes)
	if folder {
		// A file put in its place since must not get in this way.
		if info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return recycleRecord{}, false
		}
		ordinary |= windows.FILE_ATTRIBUTE_DIRECTORY
	}
	if info.FileAttributes&^ordinary != 0 {
		return recycleRecord{}, false
	}
	if !folder {
		size = int64(info.FileSizeHigh)<<32 | int64(info.FileSizeLow)
	}
	if size > volInfo.MaxCapacityBytes || !literal && !recycleMayPassShell(volInfo, size, batch) {
		return recycleRecord{}, false
	}

	// The bin shows the name and folder as the volume stores them, not as typed.
	orig := storedSpelling(h, stripWin32PrefixForShell(winPath))
	ext := strings.TrimRight(filepath.Ext(orig), ". ")
	deletedAt := time.Now()
	record, err := recycleInfoRecord(orig, size, deletedAt)
	if err != nil {
		return recycleRecord{}, false
	}
	for try := 0; try < recycleDirectNameTries; try++ {
		if id == "" || try > 0 {
			id = recycleItemID()
		}
		infoPath := filepath.Join(volInfo.RecycleBinDir, "$I"+id+ext)
		dataPath := filepath.Join(volInfo.RecycleBinDir, "$R"+id+ext)
		// Record first: a record without its file is not shown by Windows, a file
		// without its record could not be put back.
		if err := writeNewFile(infoPath, record); err != nil {
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return recycleRecord{}, false
		}
		done := fsx.QueueRename(winPath, dataPath)
		err := renameOpenFile(h, dataPath)
		done()
		if err != nil {
			_ = os.Remove(infoPath)
			if errors.Is(err, os.ErrExist) {
				continue
			}
			return recycleRecord{}, false
		}
		recycleWentPastShell(volInfo.VolumeRoot, size)
		return recycleRecord{
			InfoPath:   infoPath,
			DataPath:   dataPath,
			OrigPath:   orig,
			VolumeRoot: volInfo.VolumeRoot,
			DeletedAt:  deletedAt,
		}, true
	}
	return recycleRecord{}, false
}

// ordinaryFolderSize is the size of all files below dir, as the shell records it.
// ok is false for a folder with something in it that is the shell's business: a
// link, a system file, a cloud placeholder, a name or a path the bin could not
// give back, a part that cannot be read, or more than limit bytes; and for a dir
// that is not a folder. A read-only
// file inside is an ordinary one: the shell takes it without a question too.
func ordinaryFolderSize(dir string, limit int64) (size int64, ok bool) {
	const ordinary = uint32(recycleDirectAttributes | windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_DIRECTORY)
	ok = true
	_ = fsx.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if p == dir {
			ok = err == nil && d.IsDir()
		} else if err == nil {
			fi, ierr := d.Info()
			if err = ierr; err == nil {
				data, known := fi.Sys().(*syscall.Win32FileAttributeData)
				if !known || data.FileAttributes&^ordinary != 0 || !fsx.PlainName(d.Name()) || tooLongForShell(p) {
					ok = false
				} else if !d.IsDir() {
					size += fi.Size()
				}
			}
		}
		if ok = ok && err == nil && size <= limit; !ok {
			return filepath.SkipAll
		}
		return nil
	})
	return size, ok
}

// recycleChunkDirect takes the ordinary files and folders of a batch past the shell and
// returns the items it left. One call of the shell costs the more the fuller the
// bin is - half a second with 19,000 items in it - and a move to another drive
// makes one for every few files.
func (b windowsRecycleBackend) recycleChunkDirect(volInfo recycleVolumeInfo, chunk []recycleBatchItem, recs []recycleRecord) []recycleBatchItem {
	var left []recycleBatchItem
	told := make(map[string]bool)
	// One after another: renames into one folder from several threads wait for each
	// other, 0.2 ms a file alone and 9 ms with four at once.
	for _, it := range chunk {
		rec, ok := recycleFileDirect(volInfo, it.winPath, true, "")
		if !ok {
			left = append(left, it)
			continue
		}
		recs[it.idx] = rec
		for _, p := range []string{it.winPath, recs[it.idx].InfoPath} {
			if dir := strings.ToLower(filepath.Dir(p)); !told[dir] {
				told[dir] = true
				b.NotifyChange(p)
			}
		}
	}
	return left
}

// shellPathEnd is the length of a path from which the shell is not asked to
// recycle. At MAX_PATH (260) SHFileOperationW deletes for good, without a word,
// because fofNoConfirmation answers its question; and it does so with every item
// of the call (FILEDO-1277). The end is set below that.
const shellPathEnd = windows.MAX_PATH - 12

// shellWouldDestroy reports an item that is too long for the shell itself or
// has something too long in it. A folder that cannot be read to its end counts
// as well: recycleByRename never destroys, whatever is in it.
func shellWouldDestroy(winPath string) bool {
	if tooLongForShell(winPath) {
		return true
	}
	fi, err := os.Lstat(winPath)
	if err != nil || !fi.IsDir() {
		return false
	}
	long := false
	_ = fsx.WalkDir(winPath, func(p string, _ os.DirEntry, err error) error {
		if long = err != nil || tooLongForShell(p); long {
			return filepath.SkipAll
		}
		return nil
	})
	return long
}

func tooLongForShell(p string) bool {
	p = strings.TrimPrefix(p, `\\?\`)
	if len(p) < shellPathEnd { // no fewer bytes than UTF-16 units
		return false
	}
	return len(utf16.Encode([]rune(p))) >= shellPathEnd
}

// recycleByRename puts a file or a whole folder into the bin of its volume as
// the shell does, by renaming it, and leaves it where it is when that fails.
func recycleByRename(volInfo recycleVolumeInfo, winPath string) (recycleRecord, error) {
	refuse := func(why string) (recycleRecord, error) {
		return recycleRecord{}, fmt.Errorf("cannot move %q to the Recycle Bin: %s; nothing was changed", winPath, why)
	}
	if bin, err := os.Lstat(volInfo.RecycleBinDir); err != nil || !bin.IsDir() {
		return refuse("it holds a path of 260 characters or more, which Windows deletes for good, and this drive has no Recycle Bin folder yet")
	}
	var size int64
	literal := false
	_ = fsx.WalkDir(winPath, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil {
			return nil
		}
		if p != winPath && !fsx.PlainName(d.Name()) {
			literal = true
			return filepath.SkipAll
		}
		if fi, ierr := d.Info(); ierr == nil && fi.Mode().IsRegular() {
			size += fi.Size()
		}
		return nil
	})
	if literal {
		return recycleRecord{}, literalOnlyError(winPath)
	}
	if volInfo.MaxCapacityBytes > 0 && size > volInfo.MaxCapacityBytes {
		return refuse(fmt.Sprintf("its %s are more than the Recycle Bin of this drive takes (%s)", formatBytesInt64(size), formatBytesInt64(volInfo.MaxCapacityBytes)))
	}

	orig := winPath
	if name, err := windows.UTF16PtrFromString(fsx.LongPath(winPath)); err == nil {
		h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
			nil, windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
		if err == nil {
			orig = storedSpelling(h, winPath)
			_ = windows.CloseHandle(h)
		}
	}
	ext := strings.TrimRight(filepath.Ext(orig), ". ")
	if len(ext) > 100 { // $R, the id and the ending are one name
		ext = ""
	}
	deletedAt := time.Now()
	record, err := recycleInfoRecord(orig, size, deletedAt)
	if err != nil {
		return recycleRecord{}, err
	}
	for try := 0; ; try++ {
		id := recycleItemID()
		infoPath := filepath.Join(volInfo.RecycleBinDir, "$I"+id+ext)
		dataPath := filepath.Join(volInfo.RecycleBinDir, "$R"+id+ext)
		err := writeNewFile(infoPath, record)
		if err == nil {
			if err = renameFolderPastHold(context.Background(), winPath, func() error { return fsx.RenameNoReplace(winPath, dataPath) }); err != nil {
				_ = os.Remove(infoPath)
			}
		}
		if err == nil {
			return recycleRecord{InfoPath: infoPath, DataPath: dataPath, OrigPath: orig, VolumeRoot: volInfo.VolumeRoot, DeletedAt: deletedAt}, nil
		}
		if try+1 >= recycleDirectNameTries || !errors.Is(err, os.ErrExist) && !errors.Is(err, fsx.ErrDestinationExists) {
			return recycleRecord{}, fmt.Errorf("cannot move %q to the Recycle Bin: %w", winPath, err)
		}
	}
}

// recycleDirectName says whether the spelling of a path is plain enough to be
// recorded in the bin as it stands.
func recycleDirectName(winPath string) bool {
	if len(winPath) < 4 || !isDriveLetter(winPath[0]) || winPath[1] != ':' || winPath[2] != '\\' {
		return false
	}
	// The shell's own limit; a short 8.3 name and a stream name are its business too.
	if len(winPath) >= windows.MAX_PATH || strings.ContainsAny(winPath[2:], `~:`) {
		return false
	}
	leaf := filepath.Base(winPath)
	return strings.TrimRight(leaf, " .") == leaf && !strings.Contains(filepath.Ext(leaf), " ")
}

// recycleInfoRecord is the version 2 $I record of Windows 10 and 11, the one
// parseRecycleInfoFile reads: version, size, deletion time, the length of the
// original path in characters with its closing NUL, and the path.
func recycleInfoRecord(origPath string, size int64, deletedAt time.Time) ([]byte, error) {
	path, err := windows.UTF16FromString(origPath)
	if err != nil {
		return nil, err
	}
	ft := windows.NsecToFiletime(deletedAt.UnixNano())
	b := make([]byte, 0, 28+2*len(path))
	b = binary.LittleEndian.AppendUint64(b, 2)
	b = binary.LittleEndian.AppendUint64(b, uint64(size))
	b = binary.LittleEndian.AppendUint32(b, ft.LowDateTime)
	b = binary.LittleEndian.AppendUint32(b, ft.HighDateTime)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(path)))
	for _, c := range path {
		b = binary.LittleEndian.AppendUint16(b, c)
	}
	return b, nil
}

// recycleItemID is the six characters Windows puts after $I and $R.
func recycleItemID() string {
	const alphabet = "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	var id [6]byte
	_, _ = rand.Read(id[:])
	for i, b := range id {
		id[i] = alphabet[int(b)%len(alphabet)]
	}
	return string(id[:])
}

// recycleBinOffByPolicy: with NoRecycleFiles set, Windows deletes instead of
// recycling. What happens then stays the shell's decision.
func recycleBinOffByPolicy() bool {
	for _, root := range []registry.Key{registry.CURRENT_USER, registry.LOCAL_MACHINE} {
		k, err := registry.OpenKey(root, `Software\Microsoft\Windows\CurrentVersion\Policies\Explorer`, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		v, _, verr := k.GetIntegerValue("NoRecycleFiles")
		k.Close()
		if verr == nil && v != 0 {
			return true
		}
	}
	return false
}

// storedSpelling is typed with the letter case the volume stores. A path that
// leads to the file under another name (a subst drive, a junction) stays as typed.
func storedSpelling(h windows.Handle, typed string) string {
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetFinalPathNameByHandle(h, &buf[0], uint32(len(buf)), 0)
	if err != nil || int(n) >= len(buf) {
		return typed
	}
	if stored := stripWin32PrefixForShell(windows.UTF16ToString(buf[:n])); strings.EqualFold(stored, typed) {
		return stored
	}
	return typed
}

func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if err := errors.Join(werr, f.Close()); err != nil {
		_ = os.Remove(path)
		return err
	}
	return nil
}

// fileRenameInfo is FILE_RENAME_INFO; the name follows it in the same buffer.
type fileRenameInfo struct {
	replaceIfExists uint32
	rootDirectory   windows.Handle
	fileNameLength  uint32
	fileName        [1]uint16
}

// renameOpenFile renames the open file on its own volume and never over an
// existing one. The handle needs the DELETE right.
func renameOpenFile(h windows.Handle, to string) error {
	name, err := windows.UTF16FromString(to)
	if err != nil {
		return err
	}
	head := int(unsafe.Offsetof(fileRenameInfo{}.fileName))
	size := max(head+2*len(name), int(unsafe.Sizeof(fileRenameInfo{})))
	buf := make([]uint64, (size+7)/8) // aligned for the handle inside
	info := (*fileRenameInfo)(unsafe.Pointer(&buf[0]))
	info.fileNameLength = uint32(2 * (len(name) - 1))
	copy(unsafe.Slice((*uint16)(unsafe.Add(unsafe.Pointer(info), head)), len(name)), name)
	return windows.SetFileInformationByHandle(h, windows.FileRenameInfo, (*byte)(unsafe.Pointer(info)), uint32(size))
}
