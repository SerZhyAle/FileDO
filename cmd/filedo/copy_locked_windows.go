//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"filedo/diskvolume"
	"filedo/fsx"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// The reading side of `copy` for a file another program holds locked
// (FILEDO-1042): after the time of --retry-locked, the bytes come from
// filedoserv, which reads a shadow copy of the volume. The partial file, the
// verify, the rename and the undo record stay ours. Only `copy` asks: a verb
// that deletes what it read, and backup, never do.

var (
	// shadowReadAllowed counts the `copy` verbs running; 0 means nobody asks.
	shadowReadAllowed atomic.Int32

	// askLockedFile is the service's call; tests replace it.
	askLockedFile = func(ctx context.Context, req servwire.Request) (*servwire.Answer, io.ReadCloser, error) {
		return servwire.NewClient().LockedFile(ctx, req)
	}

	// shadowSlots keeps a run within the two files the service reads at a time.
	shadowSlots = make(chan struct{}, 2)

	// shadowNotBefore is one moment per run, so every file of a run may come
	// from the same shadow copy.
	shadowNotBefore struct {
		sync.Mutex
		run, at time.Time
	}

	// shadowWritten holds, per destination, what was really written: the size
	// and time of the shadow copy may differ from those of the live file.
	shadowWritten sync.Map
)

const (
	shadowAnswerLimit = 2 * time.Minute // the service may have to make the shadow copy first
	shadowBusyLimit   = 30 * time.Second
	shadowBusyPause   = 250 * time.Millisecond
)

type shadowWrite struct {
	size     int64
	modified time.Time
}

// shadowKey is the spelling a destination is remembered by.
func shadowKey(path string) string { return strings.ToLower(shadowPath(path)) }

// shadowPath is the absolute path without a long-path prefix.
func shadowPath(path string) string {
	if strings.HasPrefix(path, `\\?\UNC\`) {
		return `\\` + path[len(`\\?\UNC\`):]
	}
	path = strings.TrimPrefix(path, `\\?\`)
	if abs, err := fsx.Abs(path); err == nil {
		return abs
	}
	return path
}

// allowShadowRead lets the files of a `copy` verb be read through the service
// until the returned function is called.
func allowShadowRead() func() {
	shadowReadAllowed.Add(1)
	return func() { shadowReadAllowed.Add(-1) }
}

func runNotBefore() time.Time {
	currentRun.mu.Lock()
	run := currentRun.startedAt
	currentRun.mu.Unlock()
	shadowNotBefore.Lock()
	defer shadowNotBefore.Unlock()
	if shadowNotBefore.at.IsZero() || !shadowNotBefore.run.Equal(run) {
		shadowNotBefore.run = run
		shadowNotBefore.at = run
		if run.IsZero() {
			shadowNotBefore.at = time.Now()
		}
	}
	return shadowNotBefore.at
}

// lockedSource reports whether err, the failure of a copy of src, comes from a
// lock on the source; a locked destination is not the service's business. The
// time of --retry-locked is used up before it answers true.
func lockedSource(ctx context.Context, src string, err error) bool {
	if !isLockError(err) {
		return false
	}
	var errno syscall.Errno
	probe := func() error {
		f, oerr := os.Open(src)
		if oerr == nil {
			f.Close()
		}
		return oerr
	}
	perr := probe()
	if perr == nil {
		// A byte-range lock lets the file open and fails the read.
		return errors.As(err, &errno) && errno == errLockViolation
	}
	if !isLockError(perr) {
		return false
	}
	var retried *lockConflictError
	if errors.As(err, &retried) {
		return true
	}
	// The OS copy path does not retry by itself.
	return isLockError(withLockRetry(ctx, src, probe))
}

// shadowSourceID names a locked file as the service takes it: the serial number
// of its volume and its file id. A lock does not stop an open for attributes.
func shadowSourceID(src string) (uint32, string, error) {
	f, err := openForAttributes(src)
	if err != nil {
		return 0, "", err
	}
	defer windows.CloseHandle(f)
	var serial uint32
	if err := windows.GetVolumeInformationByHandle(f, nil, 0, &serial, nil, nil, nil, 0); err != nil {
		return 0, "", err
	}
	id, err := diskvolume.IDOf(f)
	if err != nil {
		return 0, "", err
	}
	return serial, hex.EncodeToString(id[:]), nil
}

func openForAttributes(path string) (windows.Handle, error) {
	p, err := windows.UTF16PtrFromString(fsx.LongPath(path))
	if err != nil {
		return windows.InvalidHandle, err
	}
	return windows.CreateFile(p, windows.FILE_READ_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
}

// askShadow gets the answer and the bytes, waiting out a busy service. With an
// error the answer is the service's refusal, or nil when there was none.
func askShadow(ctx context.Context, req servwire.Request) (*servwire.Answer, io.ReadCloser, context.CancelFunc, error) {
	deadline := time.Now().Add(shadowBusyLimit)
	for {
		callCtx, cancel := context.WithCancel(ctx)
		answered := make(chan struct{})
		go func() {
			// A stop file cancels no context.
			tick := time.NewTicker(100 * time.Millisecond)
			defer tick.Stop()
			limit := time.After(shadowAnswerLimit)
			for {
				select {
				case <-answered:
					return
				case <-callCtx.Done():
					return
				case <-limit:
					cancel()
					return
				case <-tick.C:
					if runStopRequested() {
						cancel()
						return
					}
				}
			}
		}()
		a, r, err := askLockedFile(callCtx, req)
		close(answered)
		if err == nil {
			return a, r, cancel, nil
		}
		cancel()
		if a == nil || a.Refusal != servwire.RefusalBusy || time.Now().After(deadline) {
			return a, nil, nil, err
		}
		if serr := lockRetrySleep(ctx, shadowBusyPause); serr != nil {
			return nil, nil, nil, serr
		}
	}
}

// copyFromShadow writes dst from the service's reading of src. used is false
// when the service gave nothing whole: the caller keeps its own error, and no
// file or partial file is left.
func copyFromShadow(ctx context.Context, src string, info os.FileInfo, dst string, opt fileCopyOptions) (used bool, err error) {
	volume, id, err := shadowSourceID(src)
	if err != nil {
		return false, nil
	}
	select {
	case shadowSlots <- struct{}{}:
		defer func() { <-shadowSlots }()
	case <-ctx.Done():
		return true, errRunStopped
	}
	notBefore := runNotBefore()
	a, body, cancel, err := askShadow(ctx, servwire.Request{Volume: volume, FileID: id, NotBefore: &notBefore})
	if err != nil {
		if ctx.Err() != nil || runStopRequested() {
			return true, errRunStopped
		}
		// No service, a switched-off one or an older one: say what would help.
		// Any other refusal is about this file, and rights would not change it.
		if a == nil || a.Refusal == servwire.RefusalSwitchedOff ||
			a.Refusal == servwire.RefusalBadRequest || a.Refusal == servwire.RefusalProtocol {
			runNoteShadowUnavailable()
		}
		return false, nil
	}
	defer cancel()
	defer body.Close()

	out, err := createPartial(dst)
	if err != nil {
		return true, fmt.Errorf("cannot create the target: %w", err)
	}
	handles := newCopyHandles(fsx.PartialName(dst), out.File)
	if opt.Handler != nil {
		remove := opt.Handler.AddCleanup(func() { handles.discard(copyDiscardWait) })
		defer remove()
	}

	hasher := sha256.New()
	// A buffer of its own: the caller's went back to its pool with the failed
	// attempt.
	written, err := copyStreamWatched(ctx, io.MultiWriter(out, hasher), body, make([]byte, minCopyBuffer),
		opt.NoProgress, opt.OnBytes, func() { cancel() }, nil)
	if err == nil && written != a.File.Size {
		err = servwire.ErrShort
	}
	if err != nil {
		handles.discard(copyDiscardWait)
		if isStopError(err) {
			return true, err
		}
		if errors.Is(err, servwire.ErrShort) || errors.Is(err, servwire.ErrChecksum) ||
			errors.Is(err, servwire.ErrRefused) || isCopyStall(err) {
			return false, nil
		}
		return true, err
	}

	var sum [sha256.Size]byte
	copy(sum[:], hasher.Sum(nil))
	var verifyFn func(string) error
	if opt.Verify {
		verifyFn = func(p string) error { return verifyWrittenFile(ctx, p, sum, written) }
	}
	modified := a.File.Modified
	if modified.IsZero() {
		modified = info.ModTime()
	}
	if err := commitPartialWithLockRetry(ctx, out, dst, modified, opt.Replace, verifyFn); err != nil {
		if ctx.Err() != nil {
			return true, errRunStopped
		}
		if isVerifyMismatch(err) {
			return true, err
		}
		return true, fmt.Errorf("cannot finish the target: %w", err)
	}
	if info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(dst, info.Mode().Perm())
	}

	shadowWritten.Store(shadowKey(dst), shadowWrite{size: written, modified: modified})
	runRecordShadowRead(src, a.File.CopiedAt)
	msg := fmt.Sprintf("Read from a shadow copy of %s: %s (newer data its program has not written to disk is not in it)",
		a.File.CopiedAt.Local().Format("2006-01-02 15:04:05"), src)
	fmt.Println(msg)
	EmitNoteEvent(msg)

	shaHex := hex.EncodeToString(sum[:])
	if opt.Verify && opt.OnVerified != nil {
		opt.OnVerified(sum)
	}
	if opt.OnHash != nil {
		opt.OnHash(written, shaHex)
	}
	if isReceiptEnabled() {
		recordReceiptFile("copied", src, dst, written, shaHex, opt.Verify)
	}
	return true, nil
}
