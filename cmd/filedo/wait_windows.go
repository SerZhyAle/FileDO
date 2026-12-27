//go:build windows

package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/fileholders"
)

// Windows-native primitives for `filedo wait` (FILEDO-0301):
//   - local vs network path classification (GetDriveTypeW + UNC check)
//   - exclusive open probe and holder lookup (package fileholders)
//   - shared read open (FILE_SHARE_READ|FILE_SHARE_WRITE|FILE_SHARE_DELETE)
//   - directory change notifications (FindFirstChangeNotificationW)
//   - process wait handle and exit code query (OpenProcess / GetExitCodeProcess)
//   - interruptible WaitForMultipleObjects with a reusable cancel event

// waitHolder describes one process Windows reports as holding an open handle to a file.
type waitHolder struct {
	PID     uint32 `json:"pid"`
	Name    string `json:"name"`
	Service string `json:"service,omitempty"`
}

// waitIsNetworkPath reports whether path targets a UNC share or a mapped network drive
// (DRIVE_REMOTE). Local drives use OS directory notifications; network paths poll every 1 s
// (FILEDO-0301 open choice 1).
func waitIsNetworkPath(path string) bool {
	p := strings.TrimSpace(path)
	if p == "" {
		return false
	}
	if hasPrefixFold(p, `\\?\UNC\`) {
		return true
	}
	if strings.HasPrefix(p, `\\?\`) || strings.HasPrefix(p, `\\.\`) {
		rest := p[4:]
		if len(rest) >= 2 && isASCIILetter(rest[:1]) && rest[1] == ':' {
			return waitDriveIsRemote(rest[:2] + `\`)
		}
		return false
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, "//") {
		return true
	}
	if len(p) >= 2 && isASCIILetter(p[:1]) && p[1] == ':' {
		return waitDriveIsRemote(p[:2] + `\`)
	}
	return false
}

func waitDriveIsRemote(root string) bool {
	ptr, err := windows.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	return windows.GetDriveType(ptr) == windows.DRIVE_REMOTE
}

// waitProbeUnlocked tests whether nobody holds an open handle that prevents opening path
// exclusively. Returns (true, false, nil) when the file can be opened exclusively,
// (false, true, nil) on a sharing/lock violation, (false, false, os.ErrNotExist) when
// absent, or another error on permission/I/O problems.
func waitProbeUnlocked(path string) (unlocked bool, locked bool, err error) {
	ptr, perr := windows.UTF16PtrFromString(path)
	if perr != nil {
		return false, false, perr
	}
	h, cerr := windows.CreateFile(
		ptr,
		windows.GENERIC_READ|windows.GENERIC_WRITE,
		0, // exclusive: fails with ERROR_SHARING_VIOLATION if any other handle is open
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if cerr == nil {
		_ = windows.CloseHandle(h)
		return true, false, nil
	}
	if cerr == windows.ERROR_ACCESS_DENIED {
		// Read-only attribute or read-only ACL: fall back to exclusive read open.
		h2, cerr2 := windows.CreateFile(
			ptr,
			windows.GENERIC_READ,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_ATTRIBUTE_NORMAL,
			0,
		)
		if cerr2 == nil {
			_ = windows.CloseHandle(h2)
			return true, false, nil
		}
		cerr = cerr2
	}
	if cerr == windows.ERROR_SHARING_VIOLATION || cerr == windows.ERROR_LOCK_VIOLATION {
		return false, true, nil
	}
	if cerr == windows.ERROR_FILE_NOT_FOUND || cerr == windows.ERROR_PATH_NOT_FOUND {
		return false, false, os.ErrNotExist
	}
	return false, false, cerr
}

// waitFindFileHolders asks Windows Restart Manager which processes currently hold path.
// Best-effort: returns nil when the lookup is refused or reports no holders.
func waitFindFileHolders(path string) []waitHolder {
	found, err := fileholders.Find(path)
	if err != nil || len(found) == 0 {
		return nil
	}
	out := make([]waitHolder, 0, len(found))
	for _, h := range found {
		out = append(out, waitHolder{PID: h.PID, Name: h.Name, Service: h.Service})
	}
	return out
}

// waitOpenSharedRead opens path for reading while sharing read, write and delete so waiting
// on a log never blocks its writer or rotation.
func waitOpenSharedRead(path string) (*os.File, error) {
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		ptr,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		if err == windows.ERROR_FILE_NOT_FOUND || err == windows.ERROR_PATH_NOT_FOUND {
			return nil, os.ErrNotExist
		}
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

// waitDirWatcher wraps a Windows FindFirstChangeNotification handle on the nearest
// existing ancestor directory of a local target path.
type waitDirWatcher struct {
	handle  windows.Handle
	dir     string
	subtree bool
}

func newWaitDirWatcher(targetPath string) *waitDirWatcher {
	parent := filepath.Dir(targetPath)
	dir := parent
	subtree := false
	for {
		fi, err := os.Stat(dir)
		if err == nil && fi.IsDir() {
			break
		}
		next := filepath.Dir(dir)
		if next == dir {
			return nil
		}
		dir = next
		subtree = true
	}
	const filter = windows.FILE_NOTIFY_CHANGE_FILE_NAME |
		windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE |
		windows.FILE_NOTIFY_CHANGE_LAST_WRITE
	h, err := windows.FindFirstChangeNotification(dir, subtree, filter)
	if err != nil || h == windows.InvalidHandle || h == 0 {
		return nil
	}
	return &waitDirWatcher{
		handle:  h,
		dir:     dir,
		subtree: subtree,
	}
}

func (w *waitDirWatcher) Handle() windows.Handle {
	if w == nil {
		return 0
	}
	return w.handle
}

func (w *waitDirWatcher) Reset() bool {
	if w == nil || w.handle == 0 || w.handle == windows.InvalidHandle {
		return false
	}
	return windows.FindNextChangeNotification(w.handle) == nil
}

func (w *waitDirWatcher) Close() {
	if w == nil || w.handle == 0 || w.handle == windows.InvalidHandle {
		return
	}
	_ = windows.FindCloseChangeNotification(w.handle)
	w.handle = 0
}

// waitOpenProcess opens a waitable handle for pid. Returns os.ErrNotExist when the process
// is not running (already exited or invalid PID).
func waitOpenProcess(pid uint32) (windows.Handle, error) {
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		if errors.Is(err, windows.ERROR_INVALID_PARAMETER) || errors.Is(err, syscall.Errno(87)) {
			return 0, os.ErrNotExist
		}
		return 0, err
	}
	return h, nil
}

// waitProcessExitCode checks without blocking whether process handle h has exited.
func waitProcessExitCode(h windows.Handle) (exited bool, exitCode int, err error) {
	ev, werr := windows.WaitForSingleObject(h, 0)
	if werr != nil {
		return false, 0, werr
	}
	switch ev {
	case windows.WAIT_OBJECT_0:
		var code uint32
		if gerr := windows.GetExitCodeProcess(h, &code); gerr != nil {
			return true, 0, gerr
		}
		return true, int(int32(code)), nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, 0, nil
	default:
		return false, 0, werr
	}
}

// waitCancelEvent bridges a Go context cancellation to a Win32 event handle so
// WaitForMultipleObjects wakes immediately on Ctrl+C or --stop-file.
type waitCancelEvent struct {
	handle windows.Handle
	stopCh chan struct{}
}

func newWaitCancelEvent(ctx context.Context) *waitCancelEvent {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil
	}
	ce := &waitCancelEvent{
		handle: ev,
		stopCh: make(chan struct{}),
	}
	go func() {
		select {
		case <-ctx.Done():
			_ = windows.SetEvent(ev)
		case <-ce.stopCh:
		}
	}()
	return ce
}

func (ce *waitCancelEvent) Close() {
	if ce == nil {
		return
	}
	close(ce.stopCh)
	if ce.handle != 0 && ce.handle != windows.InvalidHandle {
		_ = windows.CloseHandle(ce.handle)
		ce.handle = 0
	}
}

// Windows MAXIMUM_WAIT_OBJECTS limit for WaitForMultipleObjects.
const waitMaximumObjects = 64

// waitHandleBatch returns up to maxCount handles starting at start (wrapping
// around) so WaitForMultipleObjects never exceeds waitMaximumObjects (64).
func waitHandleBatch(handles []windows.Handle, start, maxCount int) (batch []windows.Handle, indices []int, nextStart int) {
	if maxCount <= 0 || len(handles) == 0 {
		return nil, nil, 0
	}
	if len(handles) <= maxCount {
		batch = make([]windows.Handle, len(handles))
		indices = make([]int, len(handles))
		for i, h := range handles {
			batch[i] = h
			indices[i] = i
		}
		return batch, indices, 0
	}
	start %= len(handles)
	if start < 0 {
		start += len(handles)
	}
	batch = make([]windows.Handle, maxCount)
	indices = make([]int, maxCount)
	for i := 0; i < maxCount; i++ {
		idx := (start + i) % len(handles)
		batch[i] = handles[idx]
		indices[i] = idx
	}
	return batch, indices, (start + maxCount) % len(handles)
}

// waitSleepOrSignal waits until any handle in handles is signaled, ctx is canceled, or
// maxWait elapses. Returns signaledIdx >= 0 if handles[signaledIdx] fired, -1 on timeout,
// or canceled=true if ctx was canceled.
func waitSleepOrSignal(ctx context.Context, ce *waitCancelEvent, handles []windows.Handle, maxWait time.Duration) (signaledIdx int, canceled bool) {
	if maxWait <= 0 {
		return -1, ctx.Err() != nil
	}
	if ctx.Err() != nil {
		return -1, true
	}
	if len(handles) == 0 {
		t := time.NewTimer(maxWait)
		defer t.Stop()
		select {
		case <-ctx.Done():
			return -1, true
		case <-t.C:
			return -1, false
		}
	}

	waitHandles := make([]windows.Handle, 0, min(len(handles)+1, waitMaximumObjects))
	cancelIdx := -1
	if ce != nil && ce.handle != 0 {
		cancelIdx = 0
		waitHandles = append(waitHandles, ce.handle)
	}
	offset := len(waitHandles)
	limit := waitMaximumObjects - offset
	if len(handles) > limit {
		handles = handles[:limit]
	}
	waitHandles = append(waitHandles, handles...)

	ms := uint32(maxWait.Milliseconds())
	if ms == 0 {
		ms = 1
	}
	ev, _ := windows.WaitForMultipleObjects(waitHandles, false, ms)
	if cancelIdx >= 0 && ev == windows.WAIT_OBJECT_0+uint32(cancelIdx) {
		return -1, true
	}
	if ev >= windows.WAIT_OBJECT_0+uint32(offset) && ev < windows.WAIT_OBJECT_0+uint32(len(waitHandles)) {
		return int(ev-windows.WAIT_OBJECT_0) - offset, false
	}
	return -1, ctx.Err() != nil
}
