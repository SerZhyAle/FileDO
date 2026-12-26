// Package coordlock takes, reads, reclaims and releases a coordination lock file
// (FILEDO-1248, design of FILEDO-0962 section 2).
//
// The lock is one JSON record. It is written whole under a temporary name and
// published by a no-replace rename, so no reader sees a half-written lock. It
// names its owner by computer, process number and process creation time, and is
// taken over only when that owner is proven gone - never by age. A file that is
// not a lock record is never changed or deleted.
//
// statedir.Lock is deliberately not the base: it takes over by file age.
package coordlock

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	mathrand "math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unsafe"

	"filedo/fsx"

	"golang.org/x/sys/windows"
)

const (
	recordFormat  = "filedo-lock"
	recordVersion = 1
	// maxRecordSize bounds what is read of a file that may be anything.
	maxRecordSize = 64 << 10
	// maxReason keeps a record, with its recoveredFrom, far below maxRecordSize.
	maxReason = 4 << 10

	pollBase   = 25 * time.Millisecond
	pollJitter = 50 * time.Millisecond
	// busyLimit is how long a momentary handle of another program is waited out where the caller asked for no wait.
	busyLimit = 2 * time.Second
)

// Record is the content of a lock file.
type Record struct {
	Format  string `json:"format"`
	Version int    `json:"version"`
	PID     int    `json:"pid"`
	// Created is the owner's creation time from GetProcessTimes (100 ns since 1601).
	Created       int64     `json:"processCreated"`
	Computer      string    `json:"computer"`
	Program       string    `json:"program,omitempty"`
	AcquiredAt    time.Time `json:"acquiredAt"`
	Reason        string    `json:"reason,omitempty"`
	Token         string    `json:"token"`
	RecoveredFrom *Record   `json:"recoveredFrom,omitempty"`
}

// OwnerState is what is known about the owner of a record.
type OwnerState string

const (
	OwnerAlive   OwnerState = "alive"
	OwnerGone    OwnerState = "gone"
	OwnerUnknown OwnerState = "unknown"
)

var (
	// ErrHeld means the lock belongs to an owner that is not proven gone, or the file is momentarily in use.
	ErrHeld = errors.New("the lock is held")
	// ErrNotLock means the file at the path is not a lock record; it was left as it is.
	ErrNotLock = errors.New("not a FileDO lock file")
	// ErrNotHeld means there is no lock to release.
	ErrNotHeld = errors.New("there is no lock")
	// ErrRefused means a release without the token and not by the owner.
	ErrRefused = errors.New("release refused: neither the token nor the owner")
	// ErrOwnerNotAlive means the owner named for a new lock is not a live process.
	ErrOwnerNotAlive = errors.New("the owner process is not alive")

	errBusy = errors.New("the lock file is in use")
)

// HeldError carries the holder. It matches ErrHeld or ErrRefused.
type HeldError struct {
	Path   string
	Holder *Record // nil when the file could not be read
	Owner  OwnerState
	kind   error
}

func (e *HeldError) Error() string {
	if e.Holder == nil {
		return fmt.Sprintf("%v: %s", e.kind, e.Path)
	}
	return fmt.Sprintf("%v: %s (process %d on %s, owner %s)", e.kind, e.Path, e.Holder.PID, e.Holder.Computer, e.Owner)
}

func (e *HeldError) Unwrap() error { return e.kind }

// Options of Acquire.
type Options struct {
	// OwnerPID is the process that owns the lock; it must be alive.
	OwnerPID int
	Reason   string
	// Wait is how long to keep trying while the lock is held; zero answers at once.
	Wait time.Duration
}

// Proof of the right to release: the token, or without one the owner's process number.
type Proof struct {
	Token    string
	OwnerPID int
}

// State of a lock path.
type State string

const (
	StateFree    State = "free"
	StateHeld    State = "held"
	StateNotLock State = "not a lock file"
)

// Info is what Status reports. Record and Owner are set only for StateHeld.
type Info struct {
	State  State
	Record *Record
	Owner  OwnerState
	// Age is for showing only; it never decides anything.
	Age time.Duration
}

// Seams for the tests: another computer and a process that may not be queried.
var (
	queryProcess = queryLiveProcess
	computerName = os.Hostname
)

// queryLiveProcess returns the creation time of a process. gone is true only when
// no process has this number or it has exited; every other failure is an error,
// so a refused query never reads as "not alive".
func queryLiveProcess(pid int) (created int64, gone bool, err error) {
	if pid <= 0 || int64(pid) > int64(^uint32(0)) {
		return 0, false, fmt.Errorf("invalid process number %d", pid)
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return 0, true, nil
	}
	if err != nil {
		return 0, false, err
	}
	defer windows.CloseHandle(h)
	const stillActive = 259
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return 0, false, err
	}
	if code != stillActive {
		return 0, true, nil
	}
	var creation, exit, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(h, &creation, &exit, &kernel, &user); err != nil {
		return 0, false, err
	}
	return int64(creation.HighDateTime)<<32 | int64(creation.LowDateTime), false, nil
}

func programName(pid int) string {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:n]))
}

// ownerState judges the owner of a record.
func ownerState(rec *Record) OwnerState {
	here, err := computerName()
	if err != nil || !strings.EqualFold(here, rec.Computer) {
		return OwnerUnknown
	}
	created, gone, err := queryProcess(rec.PID)
	switch {
	case err != nil:
		return OwnerUnknown
	case gone || created != rec.Created:
		return OwnerGone
	}
	return OwnerAlive
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func newRecord(opt Options) (*Record, error) {
	created, gone, err := queryProcess(opt.OwnerPID)
	if err != nil {
		return nil, fmt.Errorf("%w: process %d: %v", ErrOwnerNotAlive, opt.OwnerPID, err)
	}
	if gone {
		return nil, fmt.Errorf("%w: process %d", ErrOwnerNotAlive, opt.OwnerPID)
	}
	computer, err := computerName()
	if err != nil {
		return nil, err
	}
	token, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	reason := opt.Reason
	if len(reason) > maxReason {
		reason = strings.ToValidUTF8(reason[:maxReason], "")
	}
	return &Record{
		Format: recordFormat, Version: recordVersion,
		PID: opt.OwnerPID, Created: created, Computer: computer, Program: programName(opt.OwnerPID),
		Reason: reason, Token: token,
	}, nil
}

// Acquire takes the lock at path. A held lock gives an error matching ErrHeld,
// after opt.Wait when it is set; a cancelled ctx ends the wait with its error.
func Acquire(ctx context.Context, path string, opt Options) (*Record, error) {
	rec, err := newRecord(opt)
	if err != nil {
		return nil, err
	}
	deadline := time.Now().Add(opt.Wait)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err := attempt(path, rec)
		if err == nil {
			return rec, nil
		}
		if !errors.Is(err, ErrHeld) && !errors.Is(err, errBusy) {
			return nil, err
		}
		left := time.Until(deadline)
		if left <= 0 {
			if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
				return nil, err
			}
			if errors.Is(err, errBusy) {
				return nil, &HeldError{Path: path, Owner: OwnerUnknown, kind: ErrHeld}
			}
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(min(left, pollBase+mathrand.N(pollJitter))):
		}
	}
}

// attempt is one try: publish on a free path, or reclaim from a gone owner.
func attempt(path string, rec *Record) error {
	defer serialize(path)()
	old, err := peek(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return publish(path, rec, nil)
	case err != nil:
		return err
	}
	if state := ownerState(old); state != OwnerGone {
		return &HeldError{Path: path, Holder: old, Owner: state, kind: ErrHeld}
	}

	// Judge and delete through one handle that shares no delete access, so no
	// other competitor can swap the file between the check and the removal.
	f, err := openRecord(path, true)
	if errors.Is(err, os.ErrNotExist) {
		return publish(path, rec, nil)
	}
	if err != nil {
		return err
	}
	old, err = readRecord(f)
	if err == nil {
		if state := ownerState(old); state != OwnerGone {
			err = &HeldError{Path: path, Holder: old, Owner: state, kind: ErrHeld}
		} else {
			err = deleteOpen(f)
		}
	}
	f.Close()
	if err != nil {
		return err
	}
	return publish(path, rec, old)
}

// publish writes the whole record beside path and renames it into place without
// replacing. No temporary file survives a return.
func publish(path string, rec *Record, from *Record) error {
	rec.AcquiredAt = time.Now().UTC()
	rec.RecoveredFrom = nil
	if from != nil {
		former := *from
		former.RecoveredFrom = nil
		rec.RecoveredFrom = &former
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return err
	}
	name, err := randomHex(8)
	if err != nil {
		return err
	}
	temp := filepath.Join(filepath.Dir(path), ".filedolock-"+name+".tmp")
	f, err := os.OpenFile(fsx.LongPath(temp), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer os.Remove(fsx.LongPath(temp)) // after a successful rename there is nothing under this name
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	err = fsx.RenameNoReplace(temp, path)
	switch {
	case errors.Is(err, fsx.ErrDestinationExists):
		return errBusy
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION), errors.Is(err, windows.ERROR_ACCESS_DENIED):
		// A name still "delete pending" answers access denied.
		if _, serr := os.Lstat(fsx.LongPath(path)); !errors.Is(serr, os.ErrNotExist) {
			return errBusy
		}
	}
	return err
}

// openRecord opens the file at path without following a link. With forDelete the
// handle may delete the file and lets no one else open it for deleting.
func openRecord(path string, forDelete bool) (*os.File, error) {
	name, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	access := uint32(windows.GENERIC_READ)
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	if forDelete {
		access |= windows.DELETE
		share = windows.FILE_SHARE_READ
	}
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	switch {
	case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
		return nil, errBusy
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		// "Delete pending" answers access denied, so it is busy while the caller
		// has time left; a refusal that lasts is reported as itself.
		return nil, fmt.Errorf("%w: %w", errBusy, &os.PathError{Op: "open", Path: path, Err: err})
	case err != nil:
		return nil, &os.PathError{Op: "open", Path: path, Err: err}
	}
	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		windows.CloseHandle(h)
		return nil, &os.PathError{Op: "stat", Path: path, Err: err}
	}
	if info.FileAttributes&(windows.FILE_ATTRIBUTE_DIRECTORY|windows.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("%w: %s", ErrNotLock, path)
	}
	return os.NewFile(uintptr(h), path), nil
}

func readRecord(f *os.File) (*Record, error) {
	data, err := io.ReadAll(io.LimitReader(f, maxRecordSize+1))
	if err != nil {
		return nil, err
	}
	var rec Record
	if len(data) > maxRecordSize || json.Unmarshal(data, &rec) != nil ||
		rec.Format != recordFormat || rec.Version != recordVersion ||
		rec.PID <= 0 || rec.Created <= 0 || rec.Computer == "" || rec.Token == "" {
		return nil, fmt.Errorf("%w: %s", ErrNotLock, f.Name())
	}
	return &rec, nil
}

// peek reads the record without getting in anyone's way.
func peek(path string) (*Record, error) {
	f, err := openRecord(path, false)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readRecord(f)
}

// deleteOpen removes the file behind the handle. The POSIX form frees the name at
// once; a file system without it gets the classic form, which frees it on close.
func deleteOpen(f *os.File) error {
	const del, posix = uint32(0x1), uint32(0x2)
	h := windows.Handle(f.Fd())
	flags := del | posix
	err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfoEx,
		(*byte)(unsafe.Pointer(&flags)), uint32(unsafe.Sizeof(flags)))
	if err == nil {
		return nil
	}
	classic := byte(1)
	if err := windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &classic, 1); err != nil {
		return &os.PathError{Op: "remove", Path: f.Name(), Err: err}
	}
	return nil
}

// serialize holds a named mutex for one attempt, so that no taker on this
// computer publishes between a reclaim's delete and its publish and so loses
// recoveredFrom. It is best effort: exclusivity rests on the file protocol alone,
// and a mutex that cannot be had is done without.
func serialize(path string) (unlock func()) {
	full, err := filepath.Abs(path)
	if err != nil {
		full = path
	}
	sum := sha256.Sum256([]byte(strings.ToLower(full)))
	name, err := windows.UTF16PtrFromString(`Global\FileDO-coordlock-` + hex.EncodeToString(sum[:16]))
	if err != nil {
		return func() {}
	}
	h, err := windows.CreateMutex(nil, false, name)
	if h == 0 {
		return func() {}
	}
	runtime.LockOSThread() // a mutex belongs to the thread that took it
	event, err := windows.WaitForSingleObject(h, uint32(busyLimit/time.Millisecond))
	owned := err == nil && (event == windows.WAIT_OBJECT_0 || event == windows.WAIT_ABANDONED)
	return func() {
		if owned {
			_ = windows.ReleaseMutex(h)
		}
		windows.CloseHandle(h)
		runtime.UnlockOSThread()
	}
}

// retryBusy waits out a momentary handle of another program.
func retryBusy(op func() error) error {
	deadline := time.Now().Add(busyLimit)
	for {
		err := op()
		if !errors.Is(err, errBusy) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(pollBase)
	}
}

// Status reports what is at path and changes nothing.
func Status(path string) (Info, error) {
	var rec *Record
	err := retryBusy(func() (err error) {
		rec, err = peek(path)
		return err
	})
	switch {
	case errors.Is(err, os.ErrNotExist):
		return Info{State: StateFree}, nil
	case errors.Is(err, ErrNotLock):
		return Info{State: StateNotLock}, nil
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return Info{}, err
	case errors.Is(err, errBusy):
		return Info{State: StateHeld, Owner: OwnerUnknown}, nil
	case err != nil:
		return Info{}, err
	}
	return Info{State: StateHeld, Record: rec, Owner: ownerState(rec), Age: time.Since(rec.AcquiredAt)}, nil
}

// Release removes the lock at path for the holder of the token or for its owner,
// and returns the removed record.
func Release(path string, proof Proof) (*Record, error) {
	var rec *Record
	err := retryBusy(func() error {
		f, err := openRecord(path, true)
		switch {
		case errors.Is(err, os.ErrNotExist):
			return fmt.Errorf("%w: %w", ErrNotHeld, err)
		case err != nil:
			return err
		}
		defer f.Close()
		if rec, err = readRecord(f); err != nil {
			return err
		}
		if !mayRelease(rec, proof) {
			return &HeldError{Path: path, Holder: rec, Owner: ownerState(rec), kind: ErrRefused}
		}
		return deleteOpen(f)
	})
	if errors.Is(err, errBusy) && !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		err = &HeldError{Path: path, Owner: OwnerUnknown, kind: ErrHeld}
	}
	if err != nil {
		return nil, err
	}
	return rec, nil
}

func mayRelease(rec *Record, proof Proof) bool {
	if proof.Token != "" {
		return proof.Token == rec.Token // a wrong one means another lock
	}
	// The owner is this very process: same computer, number and creation time.
	return proof.OwnerPID == rec.PID && ownerState(rec) == OwnerAlive
}
