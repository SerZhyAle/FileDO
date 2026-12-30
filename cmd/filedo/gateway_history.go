//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const defaultGatewayHistoryQueueCapacity = 256

var errGatewayHistoryClosed = errors.New("gateway history writer is closed")

type gatewayHistoryOptions struct {
	HistoryFile    string
	HistoryFileFn  func() (string, error)
	QueueCapacity  int
	CoalesceWindow time.Duration
}

// gatewayHistoryStats holds queue and flush counters for the resident gateway
// history writer goroutine.
type gatewayHistoryStats struct {
	QueueDepth       int    `json:"queueDepth"`
	QueueHighWater   int    `json:"queueHighWater"`
	QueueCapacity    int    `json:"queueCapacity"`
	Enqueued         uint64 `json:"enqueued"`
	Written          uint64 `json:"written"`
	Batches          uint64 `json:"batches"`
	CoalescedEntries uint64 `json:"coalescedEntries"`
	Flushes          uint64 `json:"flushes"`
	Folds            uint64 `json:"folds"`
	Errors           uint64 `json:"errors"`
	Closed           bool   `json:"closed"`
}

type gatewayHistoryItem struct {
	entry     HistoryEntry
	flushOnly bool
	forceFold bool
	done      chan error
}

// gatewayHistoryWriter serializes in-process history appends and folds on one
// background goroutine so concurrent gateway calls coalesce writes cleanly
// without contending on history.pending.jsonl or history.json.
type gatewayHistoryWriter struct {
	historyFile    string
	historyFileFn  func() (string, error)
	capacity       int
	coalesceWindow time.Duration

	mu      sync.Mutex
	notFull *sync.Cond
	queue   []gatewayHistoryItem
	closed  bool

	queueHighWater   int
	enqueued         uint64
	written          uint64
	batches          uint64
	coalescedEntries uint64
	flushes          uint64
	folds            uint64
	errorsCount      uint64
	lastErr          error

	notify chan struct{}
	done   chan struct{}

	closeOnce sync.Once
}

func newGatewayHistoryWriter(opts gatewayHistoryOptions) *gatewayHistoryWriter {
	capVal := opts.QueueCapacity
	if capVal <= 0 {
		capVal = defaultGatewayHistoryQueueCapacity
	}
	resolveFn := opts.HistoryFileFn
	if resolveFn == nil {
		if opts.HistoryFile != "" {
			fixed := opts.HistoryFile
			resolveFn = func() (string, error) { return fixed, nil }
		} else {
			resolveFn = historyFilePath
		}
	}
	w := &gatewayHistoryWriter{
		historyFile:    opts.HistoryFile,
		historyFileFn:  resolveFn,
		capacity:       capVal,
		coalesceWindow: opts.CoalesceWindow,
		notify:         make(chan struct{}, 1),
		done:           make(chan struct{}),
	}
	w.notFull = sync.NewCond(&w.mu)
	go w.run()
	return w
}

func (w *gatewayHistoryWriter) signal() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}

func isUndoableHistoryEntry(entry HistoryEntry) bool {
	return entry.Undo != nil && entry.Undo.Available && entry.Undo.RunID > 0
}

// Submit queues entry for serialized persistence. Undoable entries wait until
// their batch has been folded into history.json before returning.
func (w *gatewayHistoryWriter) Submit(entry HistoryEntry) error {
	waitFold := isUndoableHistoryEntry(entry)
	item := gatewayHistoryItem{
		entry:     entry,
		forceFold: waitFold,
	}
	if waitFold {
		item.done = make(chan error, 1)
	}

	w.mu.Lock()
	for len(w.queue) >= w.capacity && !w.closed {
		w.notFull.Wait()
	}
	if w.closed {
		w.mu.Unlock()
		return errGatewayHistoryClosed
	}
	w.queue = append(w.queue, item)
	w.enqueued++
	if len(w.queue) > w.queueHighWater {
		w.queueHighWater = len(w.queue)
	}
	w.signal()
	w.mu.Unlock()

	if item.done == nil {
		return nil
	}
	return <-item.done
}

// Flush waits until all previously queued entries have been written and folded
// into history.json, or until ctx expires.
func (w *gatewayHistoryWriter) Flush(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	req := gatewayHistoryItem{
		flushOnly: true,
		forceFold: true,
		done:      make(chan error, 1),
	}

	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		select {
		case <-w.done:
			w.mu.Lock()
			err := w.lastErr
			w.mu.Unlock()
			return err
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	w.queue = append(w.queue, req)
	if len(w.queue) > w.queueHighWater {
		w.queueHighWater = len(w.queue)
	}
	w.signal()
	w.mu.Unlock()

	select {
	case err := <-req.done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close stops accepting new entries, drains the queue, folds all pending files
// into history.json, and waits for the writer goroutine to exit. It is idempotent.
func (w *gatewayHistoryWriter) Close() error {
	w.closeOnce.Do(func() {
		w.mu.Lock()
		w.closed = true
		w.notFull.Broadcast()
		w.signal()
		w.mu.Unlock()
		<-w.done
	})
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastErr
}

// Stats returns a point-in-time snapshot of queue depth and flush counters.
func (w *gatewayHistoryWriter) Stats() gatewayHistoryStats {
	w.mu.Lock()
	defer w.mu.Unlock()
	return gatewayHistoryStats{
		QueueDepth:       len(w.queue),
		QueueHighWater:   w.queueHighWater,
		QueueCapacity:    w.capacity,
		Enqueued:         w.enqueued,
		Written:          w.written,
		Batches:          w.batches,
		CoalescedEntries: w.coalescedEntries,
		Flushes:          w.flushes,
		Folds:            w.folds,
		Errors:           w.errorsCount,
		Closed:           w.closed,
	}
}

func (w *gatewayHistoryWriter) recordErr(err error) {
	if err == nil {
		return
	}
	w.mu.Lock()
	w.errorsCount++
	w.lastErr = err
	w.mu.Unlock()
}

func (w *gatewayHistoryWriter) recordBatchWritten(count int) {
	w.mu.Lock()
	w.batches++
	w.written += uint64(count)
	if count > 1 {
		w.coalescedEntries += uint64(count - 1)
	}
	w.mu.Unlock()
}

func (w *gatewayHistoryWriter) recordFold(isExplicitFlush bool) {
	w.mu.Lock()
	w.folds++
	if isExplicitFlush {
		w.flushes++
	}
	w.mu.Unlock()
}

func (w *gatewayHistoryWriter) hasUrgentLocked() bool {
	for i := range w.queue {
		if w.queue[i].flushOnly || w.queue[i].forceFold {
			return true
		}
	}
	return false
}

func (w *gatewayHistoryWriter) run() {
	defer close(w.done)
	dirtyFiles := make(map[string]bool)

	for {
		w.mu.Lock()
		for len(w.queue) == 0 && !w.closed {
			w.mu.Unlock()
			<-w.notify
			w.mu.Lock()
		}
		if len(w.queue) == 0 && w.closed {
			w.mu.Unlock()
			break
		}
		shouldCoalesce := w.coalesceWindow > 0 && !w.closed && !w.hasUrgentLocked()
		w.mu.Unlock()

		if shouldCoalesce {
			timer := time.NewTimer(w.coalesceWindow)
			select {
			case <-timer.C:
			case <-w.notify:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
			}
		}

		w.mu.Lock()
		if len(w.queue) == 0 {
			closing := w.closed
			w.mu.Unlock()
			if closing {
				break
			}
			continue
		}
		batch := w.queue
		w.queue = nil
		w.notFull.Broadcast()
		w.mu.Unlock()

		w.processBatch(batch, dirtyFiles)
	}

	w.foldAllDirty(dirtyFiles, false)
}

func (w *gatewayHistoryWriter) processBatch(batch []gatewayHistoryItem, dirtyFiles map[string]bool) {
	var runFile string
	var runEntries []HistoryEntry
	var runWaiters []chan error

	flushRun := func(force bool, explicitFlush bool) error {
		var batchErr error
		if len(runEntries) > 0 {
			due, err := appendPendingHistoryBatch(runFile, runEntries)
			if err != nil {
				batchErr = err
				w.recordErr(err)
			} else {
				w.recordBatchWritten(len(runEntries))
				dirtyFiles[runFile] = true
				if force || due {
					if ferr := foldPendingHistory(runFile, nil, force); ferr != nil {
						batchErr = ferr
						w.recordErr(ferr)
					} else {
						delete(dirtyFiles, runFile)
						w.recordFold(explicitFlush)
					}
				}
			}
			runEntries = nil
		} else if force && runFile != "" {
			if ferr := foldPendingHistory(runFile, nil, true); ferr != nil {
				batchErr = ferr
				w.recordErr(ferr)
			} else {
				delete(dirtyFiles, runFile)
				w.recordFold(explicitFlush)
			}
		}
		for _, ch := range runWaiters {
			ch <- batchErr
		}
		runWaiters = nil
		runFile = ""
		return batchErr
	}

	for _, item := range batch {
		if item.flushOnly {
			err := flushRun(true, false)
			if ferr := w.foldAllDirty(dirtyFiles, true); ferr != nil && err == nil {
				err = ferr
			}
			if item.done != nil {
				item.done <- err
			}
			continue
		}

		historyFile, err := w.historyFileFn()
		if err != nil {
			w.recordErr(err)
			if item.done != nil {
				item.done <- err
			}
			continue
		}
		if runFile != "" && runFile != historyFile {
			_ = flushRun(false, false)
		}
		runFile = historyFile
		runEntries = append(runEntries, item.entry)
		if item.done != nil {
			runWaiters = append(runWaiters, item.done)
		}
		if item.forceFold {
			_ = flushRun(true, false)
		}
	}
	_ = flushRun(false, false)
}

func (w *gatewayHistoryWriter) foldAllDirty(dirtyFiles map[string]bool, explicitFlush bool) error {
	var firstErr error
	if len(dirtyFiles) == 0 && explicitFlush {
		if hf, err := w.historyFileFn(); err == nil && hf != "" {
			if historyNeedsFold(hf) {
				dirtyFiles[hf] = true
			}
		}
	}
	if len(dirtyFiles) == 0 && explicitFlush {
		w.mu.Lock()
		w.flushes++
		w.mu.Unlock()
		return nil
	}
	for file := range dirtyFiles {
		if err := foldPendingHistory(file, nil, true); err != nil {
			w.recordErr(err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		delete(dirtyFiles, file)
		w.recordFold(explicitFlush)
	}
	return firstErr
}

func historyNeedsFold(historyFile string) bool {
	dir := filepath.Dir(historyFile)
	if _, err := os.Stat(filepath.Join(dir, historyPendingName)); err == nil {
		return true
	}
	folds, err := historyFoldFiles(dir)
	return err == nil && len(folds) > 0
}

// appendPendingHistoryBatch marshals entries into one NDJSON payload and writes
// them to history.pending.jsonl in a single handle open.
func appendPendingHistoryBatch(historyFile string, entries []HistoryEntry) (due bool, err error) {
	if len(entries) == 0 {
		return false, nil
	}
	var buf bytes.Buffer
	for _, entry := range entries {
		line, err := json.Marshal(entry)
		if err != nil {
			return false, err
		}
		buf.Write(line)
		buf.WriteByte('\n')
	}
	payload := buf.Bytes()
	path := filepath.Join(filepath.Dir(historyFile), historyPendingName)
	h, existed, err := openHistoryJournal(path, windows.FILE_APPEND_DATA|windows.FILE_WRITE_ATTRIBUTES,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, windows.OPEN_ALWAYS)
	if err != nil {
		return false, err
	}
	defer windows.CloseHandle(h)
	if !existed {
		now := windows.NsecToFiletime(time.Now().UnixNano())
		if err := windows.SetFileTime(h, &now, nil, nil); err != nil {
			return false, &os.PathError{Op: "set creation time", Path: path, Err: err}
		}
	}
	written := 0
	for written < len(payload) {
		var n uint32
		if err := windows.WriteFile(h, payload[written:], &n, nil); err != nil {
			return false, &os.PathError{Op: "write", Path: path, Err: err}
		}
		if n == 0 {
			return false, fmt.Errorf("%s: short write (%d of %d bytes)", path, written, len(payload))
		}
		written += int(n)
	}
	if !existed {
		return false, nil
	}
	var fi windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &fi); err != nil {
		return false, nil
	}
	age := time.Since(time.Unix(0, fi.CreationTime.Nanoseconds()))
	size := int64(fi.FileSizeHigh)<<32 | int64(fi.FileSizeLow)
	return age >= historyFoldInterval || size >= historyFoldMaxBytes, nil
}

var (
	activeGatewayHistoryWriterMu  sync.RWMutex
	activeGatewayHistoryWriterPtr *gatewayHistoryWriter
)

func activeGatewayHistoryWriter() *gatewayHistoryWriter {
	activeGatewayHistoryWriterMu.RLock()
	defer activeGatewayHistoryWriterMu.RUnlock()
	return activeGatewayHistoryWriterPtr
}

func setActiveGatewayHistoryWriter(w *gatewayHistoryWriter) *gatewayHistoryWriter {
	activeGatewayHistoryWriterMu.Lock()
	prev := activeGatewayHistoryWriterPtr
	activeGatewayHistoryWriterPtr = w
	activeGatewayHistoryWriterMu.Unlock()
	return prev
}
