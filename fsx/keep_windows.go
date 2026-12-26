package fsx

import (
	"encoding/binary"
	"errors"
	"io"
	"os"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// What a copy keeps besides content and time: the named streams (the download
// mark is one) and the attributes the user sees or sets, as CopyFileEx does.

const keptAttributes = windows.FILE_ATTRIBUTE_READONLY | windows.FILE_ATTRIBUTE_HIDDEN |
	windows.FILE_ATTRIBUTE_SYSTEM | windows.FILE_ATTRIBUTE_TEMPORARY

// KeepFrom makes the finished file carry the named streams and the attributes
// of src, which must still be there when the partial is committed.
func (p *PartialFile) KeepFrom(src string) { p.keepFrom = src }

// takeKept writes the streams into the partial and notes the attributes, which
// are set under the final name: a read-only partial could not be renamed over.
func (p *PartialFile) takeKept() error {
	if p.keepFrom == "" {
		return nil
	}
	name, err := windows.UTF16PtrFromString(LongPath(p.keepFrom))
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(name, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: p.keepFrom, Err: err}
	}
	defer windows.CloseHandle(h)
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return &os.PathError{Op: "read attributes", Path: p.keepFrom, Err: err}
	}
	p.attrs = info.FileAttributes & keptAttributes
	for _, stream := range namedStreams(h) {
		if err := copyStream(p.keepFrom+stream, p.partial+stream); err != nil {
			return err
		}
	}
	return nil
}

func (p *PartialFile) setKept() {
	if p.attrs == 0 {
		return
	}
	if name, err := windows.UTF16PtrFromString(LongPath(p.final)); err == nil {
		_ = windows.SetFileAttributes(name, p.attrs|windows.FILE_ATTRIBUTE_ARCHIVE)
	}
}

// namedStreams lists the streams of an open file as ":name". A file system
// without streams answers with an error, and there is nothing to keep.
func namedStreams(h windows.Handle) (names []string) {
	buf := make([]byte, 1<<10)
	for {
		err := windows.GetFileInformationByHandleEx(h, windows.FileStreamInfo, &buf[0], uint32(len(buf)))
		if err == nil {
			break
		}
		if (!errors.Is(err, windows.ERROR_MORE_DATA) && !errors.Is(err, windows.ERROR_INSUFFICIENT_BUFFER)) || len(buf) >= 1<<20 {
			return nil
		}
		buf = make([]byte, 4*len(buf))
	}
	for at := 0; at+24 <= len(buf); {
		next := int(binary.LittleEndian.Uint32(buf[at:]))
		n := int(binary.LittleEndian.Uint32(buf[at+4:]))
		if at+24+n > len(buf) {
			break
		}
		if n > 0 {
			name := windows.UTF16ToString(unsafe.Slice((*uint16)(unsafe.Pointer(&buf[at+24])), n/2))
			if stream, ok := strings.CutSuffix(name, ":$DATA"); ok && stream != ":" {
				names = append(names, stream)
			}
		}
		if next == 0 {
			break
		}
		at += next
	}
	return names
}

func copyStream(from, to string) error {
	in, err := os.Open(from)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o644)
	if errors.Is(err, windows.ERROR_INVALID_NAME) || errors.Is(err, windows.ERROR_NOT_SUPPORTED) || errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return nil // the target drive (FAT, exFAT, some shares) has no streams
	}
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Close())
}
