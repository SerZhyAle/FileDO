package fsx

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"syscall"
	"time"
	"unicode/utf16"

	"filedo/callstat"

	"golang.org/x/sys/windows"
)

// B2 of SP-0027 (theme T4 of SP-0023): atomic, non-replacing writes.
//
// A copy writes `<name>.filedo-partial`, flushes it, sets its times, and only
// then renames it to the final name - with no replace unless the caller chose
// to replace that exact path. A failure, a stop or a crash therefore leaves
// either nothing under the final name or the whole file, never a truncated
// file that the next run would skip as "already copied" and that
// `compare .. del source` would trust. Go's os.Rename on Windows is
// MoveFileEx(REPLACE_EXISTING), so it is never the final step for user data.

// PartialSuffix marks a file that is still being written.
const PartialSuffix = ".filedo-partial"

// maxNameUnits is the longest name of one file or folder, in UTF-16 units.
const maxNameUnits = 255

// PartialName is the path of the unfinished copy of dst.
func PartialName(dst string) string { return SideName(dst, PartialSuffix) }

// SideName is path + suffix, for a file that FileDO keeps beside path. When that
// is longer than a name may be, the name is cut and a checksum of the whole name
// put in the place of the rest, so the same path always gives the same side name
// and two long names do not share one (FILEDO-1278).
func SideName(path, suffix string) string {
	at := strings.LastIndexAny(path, `\\/`) + 1
	name := path[at:]
	if len(name)+len(suffix) <= maxNameUnits { // no fewer bytes than UTF-16 units
		return path + suffix
	}
	units := utf16.Encode([]rune(name))
	if len(units)+len(suffix) <= maxNameUnits {
		return path + suffix
	}
	sum := sha256.Sum256([]byte(strings.ToLower(name)))
	mark := "~" + hex.EncodeToString(sum[:8])
	keep := max(maxNameUnits-len(mark)-len(suffix), 1)
	if utf16.IsSurrogate(rune(units[keep-1])) && units[keep-1] < 0xDC00 {
		keep-- // not half a character
	}
	return path[:at] + string(utf16.Decode(units[:keep])) + mark + suffix
}

// ErrDestinationExists is returned when a no-replace rename finds the final
// name taken - by another process, or by a file that appeared mid-copy.
var ErrDestinationExists = errors.New("destination already exists")

// IsPartialName reports whether a name is one of FileDO's in-progress files.
func IsPartialName(name string) bool {
	return strings.HasSuffix(strings.ToLower(name), PartialSuffix)
}

// RenameNoReplace moves src to dst; if dst exists it fails with
// ErrDestinationExists and changes nothing.
func RenameNoReplace(src, dst string) error {
	return moveFile(src, dst, false, true)
}

// RenameReplace moves src over dst - for the one case where the user chose to
// overwrite that exact path, and only after the new bytes are complete.
func RenameReplace(src, dst string) error {
	return moveFile(src, dst, true, true)
}

func moveFile(src, dst string, replace, writeThrough bool) error {
	from, err := windows.UTF16PtrFromString(LongPath(src))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(LongPath(dst))
	if err != nil {
		return err
	}
	var flags uint32
	if writeThrough {
		flags |= windows.MOVEFILE_WRITE_THROUGH
	}
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	done := QueueRename(src, dst)
	rename := func() error { return windows.MoveFileEx(from, to, flags) }
	if replace {
		err = boundedReplace(src, dst, rename)
	} else {
		err = rename()
	}
	done()
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS || err == windows.ERROR_FILE_EXISTS {
			return &os.LinkError{Op: "rename", Old: src, New: dst, Err: ErrDestinationExists}
		}
		return &os.LinkError{Op: "rename", Old: src, New: dst, Err: err}
	}
	return nil
}

// PartialFile is one in-progress write.
type PartialFile struct {
	*os.File
	final   string
	partial string
	done    bool
	closed  bool
	noFlush bool
	flushed bool // see Flush
	stoodIn bool // StandInFor already copied rights, creation time and streams

	keepFrom string // see KeepFrom
	attrs    uint32
	key      string // in livePartials
	lastCopy bool   // see AfterLost
}

// SkipFlush leaves the write-back of this file to Windows, as an ordinary copy
// does. It is for a new file whose source stays: after a power cut the copy can
// be missing or damaged, but nothing that existed before is lost.
func (p *PartialFile) SkipFlush() { p.noFlush = true }

// Flush writes the finished content through to the disk now, for a caller that
// reads it back before the commit. Nothing may be written after it: the commit
// does not flush again.
func (p *PartialFile) Flush() error {
	if err := callstat.Sync("flush.file", p.File); err != nil {
		return err
	}
	p.flushed = true
	return nil
}

// PartialPath returns the path to the underlying `.filedo-partial` file.
func (p *PartialFile) PartialPath() string {
	return p.partial
}

// CreatePartial opens `<dst>.filedo-partial` for a fresh write. A leftover
// partial from an earlier failed run is replaced: it is ours and incomplete.
func CreatePartial(dst string) (*PartialFile, error) {
	partial := PartialName(dst)
	f, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return newPartial(f, dst, partial), nil
}

// CreatePartialWriteThrough opens `<dst>.filedo-partial` with
// FILE_FLAG_WRITE_THROUGH so writes go straight through the OS write-behind
// cache. Used by the strategy bench's cache-mode knob.
func CreatePartialWriteThrough(dst string) (*PartialFile, error) {
	partial := PartialName(dst)
	p, err := windows.UTF16PtrFromString(LongPath(partial))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: partial, Err: err}
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.CREATE_ALWAYS,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_WRITE_THROUGH,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: partial, Err: err}
	}
	f := os.NewFile(uintptr(h), partial)
	return newPartial(f, dst, partial), nil
}

// CreatePartialExclusive reserves a partial name without changing an existing
// file. Use it when an existing partial cannot safely be assumed to be ours.
func CreatePartialExclusive(dst string) (*PartialFile, error) {
	partial := PartialName(dst)
	f, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	return newPartial(f, dst, partial), nil
}

// CreatePartialUnique opens a partial under a name of its own,
// `<dst>.<16 hex>.filedo-partial`, for a write that other processes may repeat
// on the same dst at the same time: under one shared name a writer truncates,
// renames or removes the bytes of another (FILEDO-1475).
func CreatePartialUnique(dst string) (*PartialFile, error) {
	var mark [8]byte
	if _, err := rand.Read(mark[:]); err != nil {
		return nil, err
	}
	partial := SideName(dst, "."+hex.EncodeToString(mark[:])+PartialSuffix)
	f, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	return newPartial(f, dst, partial), nil
}

// CreatePartialUniqueWriteThrough opens a uniquely named partial with
// FILE_FLAG_WRITE_THROUGH so concurrent writers never collide on the partial path.
func CreatePartialUniqueWriteThrough(dst string) (*PartialFile, error) {
	var mark [8]byte
	if _, err := rand.Read(mark[:]); err != nil {
		return nil, err
	}
	partial := SideName(dst, "."+hex.EncodeToString(mark[:])+PartialSuffix)
	p, err := windows.UTF16PtrFromString(LongPath(partial))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: partial, Err: err}
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE,
		nil,
		windows.CREATE_NEW,
		windows.FILE_ATTRIBUTE_NORMAL|windows.FILE_FLAG_WRITE_THROUGH,
		0,
	)
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: partial, Err: err}
	}
	f := os.NewFile(uintptr(h), partial)
	return newPartial(f, dst, partial), nil
}

// OpenPartialForResume opens an existing `<dst>.filedo-partial` at
// confirmedBytes, truncating any unconfirmed trailing bytes and seeking to
// confirmedBytes so the caller can append the remaining bytes and Commit.
func OpenPartialForResume(dst string, confirmedBytes int64) (*PartialFile, error) {
	if confirmedBytes < 0 {
		return nil, fmt.Errorf("invalid resume offset %d", confirmedBytes)
	}
	partial := PartialName(dst)
	info, err := os.Lstat(partial)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("partial file %q is not a regular file", partial)
	}
	if info.Size() < confirmedBytes {
		return nil, fmt.Errorf("partial file %q is shorter (%d bytes) than checkpoint (%d bytes)", partial, info.Size(), confirmedBytes)
	}
	f, err := os.OpenFile(partial, os.O_RDWR, 0o644)
	if err != nil {
		return nil, err
	}
	if info.Size() > confirmedBytes {
		if err := f.Truncate(confirmedBytes); err != nil {
			f.Close()
			return nil, err
		}
	}
	if _, err := f.Seek(confirmedBytes, io.SeekStart); err != nil {
		f.Close()
		return nil, err
	}
	return newPartial(f, dst, partial), nil
}

// windowsEpochOffsetSec is the offset in seconds between the Windows FILETIME
// epoch (1601-01-01T00:00:00Z) and the Unix epoch (1970-01-01T00:00:00Z).
const windowsEpochOffsetSec = int64(-11644473600)

// maxFiletimeDeltaSec and maxFiletimeRemTicks are math.MaxUint64 divided by
// 1e7 (100-ns ticks per second) and its remainder.
const (
	maxFiletimeDeltaSec = int64(1844674407370)
	maxFiletimeRemTicks = uint64(9551615)
	maxFiletimeSec      = maxFiletimeDeltaSec + windowsEpochOffsetSec
)

// FiletimeFromTime converts t to a Windows FILETIME without overflowing int64
// nanoseconds (which fails before 1677-09-21 and after 2262-04-11).
// Times before 1601-01-01 clamp to 0; times past the uint64 range clamp to
// MaxUint64.
func FiletimeFromTime(t time.Time) windows.Filetime {
	sec := t.Unix()
	if sec < windowsEpochOffsetSec {
		return windows.Filetime{}
	}
	if sec > maxFiletimeSec {
		return windows.Filetime{LowDateTime: 0xffffffff, HighDateTime: 0xffffffff}
	}
	delta := sec - windowsEpochOffsetSec
	rem := uint64(t.Nanosecond() / 100)
	if delta == maxFiletimeDeltaSec && rem > maxFiletimeRemTicks {
		return windows.Filetime{LowDateTime: 0xffffffff, HighDateTime: 0xffffffff}
	}
	ticks := uint64(delta)*10000000 + rem
	return windows.Filetime{
		LowDateTime:  uint32(ticks),
		HighDateTime: uint32(ticks >> 32),
	}
}

// TimeFromFiletime converts a Windows FILETIME to time.Time without overflowing
// int64 nanoseconds (which fails before 1677-09-21 and after 2262-04-11).
func TimeFromFiletime(ft windows.Filetime) time.Time {
	ticks := uint64(ft.HighDateTime)<<32 | uint64(ft.LowDateTime)
	sec := windowsEpochOffsetSec + int64(ticks/10000000)
	nsec := int64(ticks%10000000) * 100
	return time.Unix(sec, nsec)
}

// ModTimeOf returns info's modification time without Go's Windows
// Filetime.Nanoseconds int64 overflow (before 1677-09-21 or after 2262-04-11).
func ModTimeOf(info os.FileInfo) time.Time {
	if info == nil {
		return time.Time{}
	}
	if data, ok := info.Sys().(*syscall.Win32FileAttributeData); ok && data != nil {
		return TimeFromFiletime(windows.Filetime{
			LowDateTime:  data.LastWriteTime.LowDateTime,
			HighDateTime: data.LastWriteTime.HighDateTime,
		})
	}
	return info.ModTime()
}

// SetFileTimes sets a file or directory's access and modification times using
// Windows FILETIME directly, avoiding os.Chtimes' int64 nanosecond overflow
// for dates before 1677-09-21 or after 2262-04-11. A zero time leaves that
// field unchanged.
func SetFileTimes(path string, atime, mtime time.Time) error {
	if atime.IsZero() && mtime.IsZero() {
		return nil
	}
	name, err := windows.UTF16PtrFromString(LongPath(path))
	if err != nil {
		return &os.PathError{Op: "chtimes", Path: path, Err: err}
	}
	h, err := windows.CreateFile(
		name,
		windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return &os.PathError{Op: "chtimes", Path: path, Err: err}
	}
	defer windows.CloseHandle(h)
	var aPtr, wPtr *windows.Filetime
	var aFT, wFT windows.Filetime
	if !atime.IsZero() {
		aFT = FiletimeFromTime(atime)
		aPtr = &aFT
	}
	if !mtime.IsZero() {
		wFT = FiletimeFromTime(mtime)
		wPtr = &wFT
	}
	if err := windows.SetFileTime(h, nil, aPtr, wPtr); err != nil {
		return &os.PathError{Op: "chtimes", Path: path, Err: err}
	}
	return nil
}

// SyncAndClose sets modTime, flushes the partial to disk, and closes the
// handle so an unbuffered read-back verifier can reopen it before renaming.
func (p *PartialFile) SyncAndClose(modTime time.Time) error {
	if p.done {
		return errors.New("partial file already finished")
	}
	if p.closed {
		return nil
	}
	if err := p.takeKept(); err != nil {
		p.Abort()
		return err
	}
	if !modTime.IsZero() {
		ft := FiletimeFromTime(modTime)
		_ = windows.SetFileTime(windows.Handle(p.File.Fd()), nil, &ft, &ft)
	}
	if !p.noFlush && !p.flushed {
		flushed := callstat.Start("flush.file")
		err := p.File.Sync()
		flushed()
		if err != nil {
			p.Abort()
			return err
		}
	}
	if err := p.File.Close(); err != nil {
		p.closed = true
		p.Abort()
		return err
	}
	p.closed = true
	return nil
}

// CommitWithVerify flushes and closes the partial, optionally runs verify on
// the closed partial path before renaming, and renames it into place.
func (p *PartialFile) CommitWithVerify(modTime time.Time, replace bool, verify func(partialPath string) error) error {
	return p.CommitWithRetry(modTime, replace, verify, nil)
}

// CommitWithRetry flushes and closes the partial, optionally runs verify on
// the closed partial path before renaming, and renames it into place through
// retry (when non-nil) so transient lock errors can be retried before the
// staged partial is aborted.
func (p *PartialFile) CommitWithRetry(modTime time.Time, replace bool, verify func(partialPath string) error, retry func(func() error) error) error {
	if err := p.SyncAndClose(modTime); err != nil {
		return err
	}
	if verify != nil {
		if err := verify(p.partial); err != nil {
			p.Abort()
			return err
		}
	}
	if replace && !p.stoodIn {
		if err := KeepWhenReplaced(p.final, p.partial); err != nil {
			p.Abort()
			return err
		}
	}
	doRename := func() error {
		return moveFile(p.partial, p.final, replace, !p.noFlush)
	}
	var err error
	if retry != nil {
		err = retry(doRename)
	} else {
		err = doRename()
	}
	if err != nil {
		p.Abort()
		return err
	}
	p.finish()
	p.setKept()
	return nil
}

// Commit flushes the partial, gives it the source's modification time (and
// access time), closes it and renames it into place. With replace false an
// existing destination is never overwritten.
func (p *PartialFile) Commit(modTime time.Time, replace bool) error {
	return p.CommitWithVerify(modTime, replace, nil)
}

// Abort closes and removes the partial. It is safe to call more than once and
// after commit; every error path and every stop ends here.
func (p *PartialFile) Abort() {
	if p.done {
		return
	}
	p.finish()
	if !p.closed {
		p.File.Close()
		p.closed = true
	}
	if p.lastCopy && RenameNoReplace(p.partial, p.final) == nil {
		p.setKept()
		return
	}
	os.Remove(p.partial)
}

// CloseKeep closes the partial file handle while keeping the staged partial on
// disk so a later resumable copy can continue from a verified checkpoint.
func (p *PartialFile) CloseKeep() error {
	if p.done {
		return nil
	}
	p.finish()
	return p.File.Close()
}

// CopyOptions tunes CopyFile.
type CopyOptions struct {
	// Replace allows an existing destination to be overwritten - only when the
	// user asked for that exact path.
	Replace bool
	// BufferSize is the copy buffer; zero means 1 MiB.
	BufferSize int
	// Progress, when set, is told how many bytes each write added.
	Progress func(n int64)
}

// CopyFile copies src to dst through a partial file and a no-replace
// rename, honouring ctx between buffers. The source's modification time is
// carried over. It refuses a destination that is the source itself.
func CopyFile(ctx context.Context, src, dst string, opt CopyOptions) error {
	if same, err := SameFile(src, dst); err != nil {
		return err
	} else if same {
		return fmt.Errorf("%q and %q are the same file", src, dst)
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if !opt.Replace {
		if _, err := os.Lstat(dst); err == nil {
			return &os.LinkError{Op: "copy", Old: src, New: dst, Err: ErrDestinationExists}
		}
	}
	out, err := CreatePartial(dst)
	if err != nil {
		return err
	}
	defer out.Abort()

	size := opt.BufferSize
	if size <= 0 {
		size = 1 << 20
	}
	buf := make([]byte, size)
	for {
		if ctx != nil {
			if err := ctx.Err(); err != nil {
				return err
			}
		}
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, werr := out.Write(buf[:n]); werr != nil {
				return werr
			}
			if opt.Progress != nil {
				opt.Progress(int64(n))
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	return out.Commit(ModTimeOf(info), opt.Replace)
}
