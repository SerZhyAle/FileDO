package diskvolume

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
	"unsafe"

	"filedo/diskindex"

	"golang.org/x/sys/windows"
)

const (
	fsctlReadUsn       = 0x000900bb
	fsctlCreateUsn     = 0x000900e7
	fsctlQueryUsn      = 0x000900f4
	fsctlReadUnprivUsn = 0x000903ab

	journalBuffer = 1 << 20
)

// journalBuffers saves clearing a new megabyte for every question to the index.
var journalBuffers = sync.Pool{New: func() any {
	b := make([]byte, journalBuffer)
	return &b
}}

// Reason bits of a journal record (winioctl.h, USN_REASON_*).
const (
	ReasonDataOverwrite      = 0x1
	ReasonDataExtend         = 0x2
	ReasonDataTruncation     = 0x4
	ReasonFileCreate         = 0x100
	ReasonFileDelete         = 0x200
	ReasonSecurityChange     = 0x800
	ReasonRenameOldName      = 0x1000
	ReasonRenameNewName      = 0x2000
	ReasonBasicInfoChange    = 0x8000
	ReasonHardLinkChange     = 0x10000
	ReasonReparsePointChange = 0x100000
	ReasonClose              = 0x80000000
)

var (
	// ErrNoJournal is a volume whose change journal is off or being removed.
	ErrNoJournal = errors.New("diskvolume: the volume has no change journal")
	// ErrPositionGone is a read position the journal no longer holds.
	ErrPositionGone = errors.New("diskvolume: the journal no longer holds this position")
)

// Journal is the state of a volume's change journal. A saved position is usable
// while ID is unchanged and First <= position <= Next.
type Journal struct {
	ID              uint64
	First           int64
	Next            int64
	MaxSize         uint64
	AllocationDelta uint64
}

// Record is one change. Name is empty when the process has no administrator
// rights: Windows leaves names out of that read.
type Record struct {
	Usn        int64
	File       diskindex.ID
	Parent     diskindex.ID
	Reason     uint32
	Attributes uint32
	Name       string
	Time       time.Time // when the record was written; zero when it has none
}

// openVolume opens the volume of root ("C:\") for journal calls and names the
// read call that handle allows: without administrator rights a traverse-only
// handle and the read that leaves names out.
func openVolume(root string) (windows.Handle, uint32, error) {
	if len(root) < 2 || root[1] != ':' {
		return windows.InvalidHandle, 0, fmt.Errorf("diskvolume: %q is not a drive root", root)
	}
	access, read := uint32(windows.GENERIC_READ|windows.GENERIC_WRITE), uint32(fsctlReadUsn)
	if !windows.GetCurrentProcessToken().IsElevated() {
		access, read = windows.SYNCHRONIZE|windows.FILE_TRAVERSE, fsctlReadUnprivUsn
	}
	h, err := openPath(`\\.\`+root[:2], access, 0)
	if err != nil {
		return h, 0, fmt.Errorf("diskvolume: open volume %s: %w", root[:2], err)
	}
	return h, read, nil
}

func journalError(what, root string, err error) error {
	switch {
	case errors.Is(err, windows.ERROR_JOURNAL_NOT_ACTIVE), errors.Is(err, windows.ERROR_JOURNAL_DELETE_IN_PROGRESS):
		err = errors.Join(ErrNoJournal, err)
	case errors.Is(err, windows.ERROR_JOURNAL_ENTRY_DELETED):
		err = errors.Join(ErrPositionGone, err)
	}
	return fmt.Errorf("diskvolume: %s journal of %s: %w", what, root, err)
}

func queryJournal(h windows.Handle) (Journal, error) {
	var words [10]uint64 // aligned for the kernel
	out := (*[80]byte)(unsafe.Pointer(&words))
	var n uint32
	if err := windows.DeviceIoControl(h, fsctlQueryUsn, nil, 0, &out[0], uint32(len(out)), &n, nil); err != nil {
		return Journal{}, err
	}
	if n < 56 {
		return Journal{}, errors.New("short answer")
	}
	le := binary.LittleEndian
	return Journal{ID: le.Uint64(out[0:]), First: int64(le.Uint64(out[8:])), Next: int64(le.Uint64(out[16:])),
		MaxSize: le.Uint64(out[40:]), AllocationDelta: le.Uint64(out[48:])}, nil
}

// QueryJournal returns the state of the journal of the volume root.
func QueryJournal(root string) (Journal, error) {
	h, _, err := openVolume(root)
	if err != nil {
		return Journal{}, err
	}
	defer windows.CloseHandle(h)
	j, err := queryJournal(h)
	if err != nil {
		return j, journalError("query", root, err)
	}
	return j, nil
}

// ReadJournal calls fn for the records of journal id from the position from up
// to the journal's end as it is when the read begins, and returns the position
// to read from next time. On an error the returned position is that of the
// first batch not delivered.
func ReadJournal(ctx context.Context, root string, id uint64, from int64, fn func(Record)) (int64, error) {
	h, code, err := openVolume(root)
	if err != nil {
		return from, err
	}
	defer windows.CloseHandle(h)
	now, err := queryJournal(h)
	if err != nil {
		return from, journalError("query", root, err)
	}
	bp := journalBuffers.Get().(*[]byte)
	defer journalBuffers.Put(bp)
	buf := *bp
	le := binary.LittleEndian
	for {
		if err := ctx.Err(); err != nil {
			return from, err
		}
		// READ_USN_JOURNAL_DATA_V1. The kernel refuses an input buffer that is
		// not aligned to 8 bytes, which a byte array on the stack need not be.
		var words [6]uint64
		in := (*[48]byte)(unsafe.Pointer(&words))
		le.PutUint64(in[0:], uint64(from))
		le.PutUint32(in[8:], 0xffffffff)
		le.PutUint64(in[32:], id)
		le.PutUint16(in[40:], 2)
		le.PutUint16(in[42:], 3)
		var n uint32
		if err := windows.DeviceIoControl(h, code, &in[0], uint32(len(in)), &buf[0], uint32(len(buf)), &n, nil); err != nil {
			return from, journalError("read", root, err)
		}
		if n < 8 {
			return from, nil
		}
		next := int64(le.Uint64(buf))
		parseRecords(buf[8:n], fn)
		if next == from || n == 8 || next >= now.Next {
			return next, nil
		}
		from = next
	}
}

// recordTime turns a record's FILETIME into a time.
func recordTime(ft uint64) time.Time {
	if ft == 0 {
		return time.Time{}
	}
	f := windows.Filetime{LowDateTime: uint32(ft), HighDateTime: uint32(ft >> 32)}
	return time.Unix(0, f.Nanoseconds())
}

// parseRecords reads USN_RECORD_V2 and V3; other versions are passed over.
func parseRecords(b []byte, fn func(Record)) {
	le := binary.LittleEndian
	for len(b) >= 8 {
		l := int(le.Uint32(b))
		if l < 8 || l > len(b) {
			return
		}
		rec := b[:l]
		b = b[l:]
		var r Record
		var nameAt int
		switch major := le.Uint16(rec[4:]); {
		case major == 2 && l >= 60:
			copy(r.File[:8], rec[8:16])
			copy(r.Parent[:8], rec[16:24])
			r.Usn = int64(le.Uint64(rec[24:]))
			r.Time = recordTime(le.Uint64(rec[32:]))
			r.Reason = le.Uint32(rec[40:])
			r.Attributes = le.Uint32(rec[52:])
			nameAt = 56
		case major == 3 && l >= 76:
			copy(r.File[:], rec[8:24])
			copy(r.Parent[:], rec[24:40])
			r.Usn = int64(le.Uint64(rec[40:]))
			r.Time = recordTime(le.Uint64(rec[48:]))
			r.Reason = le.Uint32(rec[56:])
			r.Attributes = le.Uint32(rec[68:])
			nameAt = 72
		default:
			continue
		}
		nameLen, nameOff := int(le.Uint16(rec[nameAt:])), int(le.Uint16(rec[nameAt+2:]))
		if nameLen > 0 && nameOff+nameLen <= l {
			u := make([]uint16, nameLen/2)
			for i := range u {
				u[i] = le.Uint16(rec[nameOff+2*i:])
			}
			r.Name = windows.UTF16ToString(u)
		}
		fn(r)
	}
}

// RaiseJournal gives the volume a change journal of at least size bytes, and
// reports whether it changed anything. A journal that is large enough is left
// alone; none is ever made smaller. It needs administrator rights and changes a
// setting of the volume: only the service's install calls it, never a test.
func RaiseJournal(root string, size uint64) (bool, error) {
	h, _, err := openVolume(root)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	j, err := queryJournal(h)
	switch {
	case errors.Is(err, windows.ERROR_JOURNAL_NOT_ACTIVE):
		j = Journal{}
	case err != nil:
		return false, journalError("query", root, err)
	case j.MaxSize >= size:
		return false, nil
	}
	var words [2]uint64 // CREATE_USN_JOURNAL_DATA, aligned as the read's input
	in := (*[16]byte)(unsafe.Pointer(&words))
	binary.LittleEndian.PutUint64(in[0:], size)
	binary.LittleEndian.PutUint64(in[8:], max(j.AllocationDelta, size/8))
	var n uint32
	if err := windows.DeviceIoControl(h, fsctlCreateUsn, &in[0], uint32(len(in)), nil, 0, &n, nil); err != nil {
		return false, journalError("raise", root, err)
	}
	return true, nil
}
