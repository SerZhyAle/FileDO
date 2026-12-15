package fsx

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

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
	return moveFile(src, dst, false)
}

// RenameReplace moves src over dst - for the one case where the user chose to
// overwrite that exact path, and only after the new bytes are complete.
func RenameReplace(src, dst string) error {
	return moveFile(src, dst, true)
}

func moveFile(src, dst string, replace bool) error {
	from, err := windows.UTF16PtrFromString(LongPath(src))
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(LongPath(dst))
	if err != nil {
		return err
	}
	flags := uint32(windows.MOVEFILE_WRITE_THROUGH)
	if replace {
		flags |= windows.MOVEFILE_REPLACE_EXISTING
	}
	if err := windows.MoveFileEx(from, to, flags); err != nil {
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
}

// PartialPath returns the path to the underlying `.filedo-partial` file.
func (p *PartialFile) PartialPath() string {
	return p.partial
}

// CreatePartial opens `<dst>.filedo-partial` for a fresh write. A leftover
// partial from an earlier failed run is replaced: it is ours and incomplete.
func CreatePartial(dst string) (*PartialFile, error) {
	partial := dst + PartialSuffix
	f, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_TRUNC, 0o644)
	if err != nil {
		return nil, err
	}
	return &PartialFile{File: f, final: dst, partial: partial}, nil
}

// CreatePartialExclusive reserves a partial name without changing an existing
// file. Use it when an existing partial cannot safely be assumed to be ours.
func CreatePartialExclusive(dst string) (*PartialFile, error) {
	partial := dst + PartialSuffix
	f, err := os.OpenFile(partial, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return nil, err
	}
	return &PartialFile{File: f, final: dst, partial: partial}, nil
}

// OpenPartialForResume opens an existing `<dst>.filedo-partial` at
// confirmedBytes, truncating any unconfirmed trailing bytes and seeking to
// confirmedBytes so the caller can append the remaining bytes and Commit.
func OpenPartialForResume(dst string, confirmedBytes int64) (*PartialFile, error) {
	if confirmedBytes < 0 {
		return nil, fmt.Errorf("invalid resume offset %d", confirmedBytes)
	}
	partial := dst + PartialSuffix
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
	return &PartialFile{File: f, final: dst, partial: partial}, nil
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
	if !modTime.IsZero() {
		ft := windows.NsecToFiletime(modTime.UnixNano())
		_ = windows.SetFileTime(windows.Handle(p.File.Fd()), nil, &ft, &ft)
	}
	if err := p.File.Sync(); err != nil {
		p.Abort()
		return err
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
	doRename := func() error {
		if replace {
			return RenameReplace(p.partial, p.final)
		}
		return RenameNoReplace(p.partial, p.final)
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
	p.done = true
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
	p.done = true
	if !p.closed {
		p.File.Close()
		p.closed = true
	}
	os.Remove(p.partial)
}

// CloseKeep closes the partial file handle while keeping the staged partial on
// disk so a later resumable copy can continue from a verified checkpoint.
func (p *PartialFile) CloseKeep() error {
	if p.done {
		return nil
	}
	p.done = true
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
	return out.Commit(info.ModTime(), opt.Replace)
}
