//go:build windows

package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

// Per-file edit turn serialization for read-modify-write verbs (FILEDO-1480).
//
// replace-text and data patch read a file, transform it, move the old version
// to the Recycle Bin (or call ReplaceFileW), and rename a staged partial into
// place. Without taking turns per file, concurrent runs collide on the Recycle
// Bin absence window (`target-missing`) or overwrite each other's changes
// silently. Taking turns via a per-canonical-path lock (in-process slot plus a
// Windows named mutex held on a locked OS thread) serializes writers across
// both goroutines and processes without creating lock files on disk; Windows
// automatically marks the mutex WAIT_ABANDONED if an owning process crashes.

const (
	defaultEditTurnWait = 30 * time.Second
	editTurnPollSlice   = 50 * time.Millisecond
	editTurnMutexPrefix = `Local\FileDO-Edit-`
)

// editTurnWaitOverride is a test seam for short timeout tests.
var editTurnWaitOverride time.Duration

var procOpenMutexW = windows.NewLazySystemDLL("kernel32.dll").NewProc("OpenMutexW")

type inProcEditSlot struct {
	ch   chan struct{}
	refs int
}

var (
	inProcEditMu    sync.Mutex
	inProcEditSlots = make(map[string]*inProcEditSlot)
)

// editTurnKey normalizes path to a stable canonical key without opening the
// target file itself, so a concurrent writer mid-recycle still hashes to the
// exact same key as the writer holding the turn.
func editTurnKey(path string) string {
	abs, err := fsx.Abs(path)
	if err != nil {
		abs = path
	}
	clean := trimTrailingSeparators(filepath.Clean(abs))
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if dir != "" && dir != clean {
		if resolvedDir, rerr := fsx.Resolve(dir); rerr == nil && resolvedDir != "" {
			clean = filepath.Join(resolvedDir, base)
		}
	}
	return strings.ToLower(filepath.Clean(clean))
}

func editTurnMutexName(canonicalKey string) string {
	sum := sha256.Sum256([]byte(canonicalKey))
	return editTurnMutexPrefix + hex.EncodeToString(sum[:16])
}

func editTurnWaitBudget() time.Duration {
	if editTurnWaitOverride > 0 {
		return editTurnWaitOverride
	}
	if b := activeLockRetryBudget(); b > defaultEditTurnWait {
		return b
	}
	return defaultEditTurnWait
}

func editTurnTimeoutErr(path string, waited time.Duration) error {
	return &jsonRefusalError{
		code:   12,
		reason: reasonFileInUse,
		err:    fmt.Errorf("target %q is still being edited by another FileDO command after %s; try again", path, waited.Round(100*time.Millisecond)),
	}
}

func acquireInProcEditTurn(ctx context.Context, key, displayPath string, deadline time.Time, waitLimit time.Duration) (func(), error) {
	inProcEditMu.Lock()
	slot, ok := inProcEditSlots[key]
	if !ok {
		slot = &inProcEditSlot{ch: make(chan struct{}, 1)}
		slot.ch <- struct{}{}
		inProcEditSlots[key] = slot
	}
	slot.refs++
	inProcEditMu.Unlock()

	releaseRef := func(putToken bool) {
		inProcEditMu.Lock()
		slot.refs--
		if slot.refs == 0 {
			delete(inProcEditSlots, key)
		}
		ch := slot.ch
		inProcEditMu.Unlock()
		if putToken {
			ch <- struct{}{}
		}
	}

	// Fast path when uncontended.
	select {
	case <-slot.ch:
		return func() { releaseRef(true) }, nil
	default:
	}

	ticker := time.NewTicker(editTurnPollSlice)
	defer ticker.Stop()
	for {
		rem := time.Until(deadline)
		if rem <= 0 {
			releaseRef(false)
			return nil, editTurnTimeoutErr(displayPath, waitLimit)
		}
		if ctx != nil && ctx.Err() != nil {
			releaseRef(false)
			return nil, errRunStopped
		}
		if runStopRequested() {
			releaseRef(false)
			return nil, errRunStopped
		}
		var ctxDone <-chan struct{}
		if ctx != nil {
			ctxDone = ctx.Done()
		}
		select {
		case <-slot.ch:
			return func() { releaseRef(true) }, nil
		case <-ctxDone:
			releaseRef(false)
			return nil, errRunStopped
		case <-ticker.C:
		}
	}
}

func openOrCreateEditMutex(namePtr *uint16) (windows.Handle, error) {
	h, err := windows.CreateMutex(nil, false, namePtr)
	if h != 0 && (err == nil || errors.Is(err, windows.ERROR_ALREADY_EXISTS)) {
		return h, nil
	}
	if h != 0 {
		_ = windows.CloseHandle(h)
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		r0, _, callErr := procOpenMutexW.Call(
			uintptr(windows.SYNCHRONIZE),
			0,
			uintptr(unsafe.Pointer(namePtr)),
		)
		if r0 != 0 {
			return windows.Handle(r0), nil
		}
		return 0, callErr
	}
	return 0, err
}

func acquireOSMutexTurn(ctx context.Context, mutexName, displayPath string, deadline time.Time, waitLimit time.Duration) (func(), error) {
	namePtr, err := windows.UTF16PtrFromString(mutexName)
	if err != nil {
		return nil, err
	}

	acquiredCh := make(chan error, 1)
	releaseCh := make(chan struct{})
	doneCh := make(chan struct{})

	// A Windows mutex is thread-affine (re-entrant on the owning OS thread and
	// releasable only by that thread). Locking a small helper goroutine to one
	// OS thread keeps ownership sound across Go scheduler migrations.
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()

		var h windows.Handle
		for {
			if ctx != nil && ctx.Err() != nil {
				acquiredCh <- errRunStopped
				return
			}
			if runStopRequested() {
				acquiredCh <- errRunStopped
				return
			}
			var oerr error
			h, oerr = openOrCreateEditMutex(namePtr)
			if oerr == nil {
				break
			}
			if !errors.Is(oerr, windows.ERROR_ACCESS_DENIED) || time.Now().After(deadline) {
				if errors.Is(oerr, windows.ERROR_ACCESS_DENIED) {
					acquiredCh <- editTurnTimeoutErr(displayPath, waitLimit)
				} else {
					acquiredCh <- fmt.Errorf("cannot open edit lock for %q: %w", displayPath, oerr)
				}
				return
			}
			time.Sleep(editTurnPollSlice)
		}

		for {
			if ctx != nil && ctx.Err() != nil {
				_ = windows.CloseHandle(h)
				acquiredCh <- errRunStopped
				return
			}
			if runStopRequested() {
				_ = windows.CloseHandle(h)
				acquiredCh <- errRunStopped
				return
			}
			rem := time.Until(deadline)
			if rem <= 0 {
				_ = windows.CloseHandle(h)
				acquiredCh <- editTurnTimeoutErr(displayPath, waitLimit)
				return
			}
			slice := min(rem, editTurnPollSlice)
			waitMs := max(uint32(slice/time.Millisecond), 1)
			ev, werr := windows.WaitForSingleObject(h, waitMs)
			switch ev {
			case windows.WAIT_OBJECT_0, windows.WAIT_ABANDONED:
				acquiredCh <- nil
				<-releaseCh
				_ = windows.ReleaseMutex(h)
				_ = windows.CloseHandle(h)
				close(doneCh)
				return
			case uint32(windows.WAIT_TIMEOUT):
				continue
			default:
				_ = windows.CloseHandle(h)
				if werr == nil {
					werr = fmt.Errorf("WaitForSingleObject returned %d", ev)
				}
				acquiredCh <- fmt.Errorf("cannot wait on edit lock for %q: %w", displayPath, werr)
				return
			}
		}
	}()

	if err := <-acquiredCh; err != nil {
		return nil, err
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			close(releaseCh)
			<-doneCh
		})
	}, nil
}

// acquireEditTurns acquires per-file exclusive turns for every unique path in
// sorted canonical key order so overlapping multi-file edits never deadlock.
func acquireEditTurns(ctx context.Context, paths []string) (func(), error) {
	if len(paths) == 0 {
		return func() {}, nil
	}
	type targetKey struct {
		key  string
		path string
	}
	seen := make(map[string]struct{}, len(paths))
	items := make([]targetKey, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			continue
		}
		k := editTurnKey(p)
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		items = append(items, targetKey{key: k, path: p})
	}
	if len(items) == 0 {
		return func() {}, nil
	}
	sort.Slice(items, func(i, j int) bool { return items[i].key < items[j].key })

	waitLimit := editTurnWaitBudget()
	deadline := time.Now().Add(waitLimit)
	releases := make([]func(), 0, len(items)*2)
	releaseAll := func() {
		for i := len(releases) - 1; i >= 0; i-- {
			releases[i]()
		}
	}

	for _, it := range items {
		relInProc, err := acquireInProcEditTurn(ctx, it.key, it.path, deadline, waitLimit)
		if err != nil {
			releaseAll()
			return nil, err
		}
		releases = append(releases, relInProc)

		relOS, err := acquireOSMutexTurn(ctx, editTurnMutexName(it.key), it.path, deadline, waitLimit)
		if err != nil {
			releaseAll()
			return nil, err
		}
		releases = append(releases, relOS)
	}

	var once sync.Once
	return func() {
		once.Do(releaseAll)
	}, nil
}

func commitPartialPastOpenTarget(ctx context.Context, p *fsx.PartialFile, finalPath string, modTime time.Time, replace bool, verify func(string) error) error {
	return p.CommitWithRetry(modTime, replace, verify, func(fn func() error) error {
		return withLockRetryPaths(ctx, []string{finalPath, p.PartialPath()}, func() error {
			return renamePastOpenTarget(ctx, finalPath, fn)
		})
	})
}

func replaceOriginalPastOpenTarget(ctx context.Context, p *fsx.PartialFile, finalPath string, modTime time.Time) error {
	return p.ReplaceOriginalWithRetry(modTime, func(fn func() error) error {
		return withLockRetryPaths(ctx, []string{finalPath, p.PartialPath()}, func() error {
			return renamePastOpenTarget(ctx, finalPath, fn)
		})
	})
}
