//go:build windows

package main

// Bench-only strategy knobs (FILEDO-0602). Carried exclusively by one internal
// environment variable set by `filedo strategy-bench` for its child processes
// and read once at startup. Unset means shipped defaults with zero behaviour
// change; none of these knobs are user CLI flags or catalog entries.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/fsx"
)

const benchStrategyEnv = "FILEDO_BENCH_STRATEGY"

const (
	benchCopyLoop = "loop"
	benchCopyOS   = "os"

	benchCacheCached       = "cached"
	benchCacheWriteThrough = "write-through"
	benchCacheNoBuffering  = "no-buffering"

	benchSizeSequential = "sequential"
	benchSizeParallel   = "parallel"
	benchSizeSplit      = "split"

	benchSchedProbe    = "probe"
	benchSchedFeedback = "feedback"
)

// benchStrategyKnobs is the internal JSON payload carried via benchStrategyEnv.
type benchStrategyKnobs struct {
	Workers         int    `json:"workers,omitempty"`
	BufferBytes     int    `json:"bufferBytes,omitempty"`
	BatchSmallFiles *bool  `json:"batchSmallFiles,omitempty"`
	BatchSize       int    `json:"batchSize,omitempty"`
	CopyMethod      string `json:"copyMethod,omitempty"`
	CacheMode       string `json:"cacheMode,omitempty"`
	PerSizeClass    string `json:"perSizeClass,omitempty"`
	Scheduler       string `json:"scheduler,omitempty"`
}

func (k benchStrategyKnobs) isZero() bool {
	return k.Workers == 0 &&
		k.BufferBytes == 0 &&
		k.BatchSmallFiles == nil &&
		k.BatchSize == 0 &&
		k.CopyMethod == "" &&
		k.CacheMode == "" &&
		k.PerSizeClass == "" &&
		k.Scheduler == ""
}

func (k benchStrategyKnobs) validate() error {
	if k.Workers < 0 {
		return fmt.Errorf("bench knob workers must be >= 0, got %d", k.Workers)
	}
	if k.BufferBytes < 0 {
		return fmt.Errorf("bench knob bufferBytes must be >= 0, got %d", k.BufferBytes)
	}
	if k.BatchSize < 0 {
		return fmt.Errorf("bench knob batchSize must be >= 0, got %d", k.BatchSize)
	}
	switch k.CopyMethod {
	case "", benchCopyLoop, benchCopyOS:
	default:
		return fmt.Errorf("bench knob copyMethod %q unsupported", k.CopyMethod)
	}
	switch k.CacheMode {
	case "", benchCacheCached, benchCacheWriteThrough, benchCacheNoBuffering:
	default:
		return fmt.Errorf("bench knob cacheMode %q unsupported", k.CacheMode)
	}
	switch k.PerSizeClass {
	case "", benchSizeSequential, benchSizeParallel, benchSizeSplit:
	default:
		return fmt.Errorf("bench knob perSizeClass %q unsupported", k.PerSizeClass)
	}
	switch k.Scheduler {
	case "", benchSchedProbe, benchSchedFeedback:
	default:
		return fmt.Errorf("bench knob scheduler %q unsupported", k.Scheduler)
	}
	return nil
}

func parseBenchStrategyKnobs(raw string) (*benchStrategyKnobs, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	var k benchStrategyKnobs
	if err := json.Unmarshal([]byte(raw), &k); err != nil {
		return nil, fmt.Errorf("parse %s: %w", benchStrategyEnv, err)
	}
	if err := k.validate(); err != nil {
		return nil, err
	}
	if k.isZero() {
		return nil, nil
	}
	return &k, nil
}

func encodeBenchStrategyKnobs(k benchStrategyKnobs) (string, error) {
	if err := k.validate(); err != nil {
		return "", err
	}
	if k.isZero() {
		return "", nil
	}
	data, err := json.Marshal(k)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

var (
	benchKnobsMu sync.RWMutex
	benchKnobs   *benchStrategyKnobs

	// benchSizeSplitThreshold separates small (parallel) and large (serialized)
	// files under perSizeClass="split". A variable so unit tests can lower it.
	benchSizeSplitThreshold int64 = 4 << 20

	// Internal counters inspected by unit tests to prove knob branches executed.
	benchNoBufOpens          atomic.Int64
	benchWriteThroughCreates atomic.Int64
	benchOSCopyCalls         atomic.Int64
	benchSizeSplitSerials    atomic.Int64
	benchFeedbackRuns        atomic.Int64
	benchFeedbackAdjusts     atomic.Int64
)

// loadBenchStrategyKnobs reads FILEDO_BENCH_STRATEGY once at process startup.
// Invalid payloads are ignored with a warning to stderr rather than breaking
// normal execution.
func loadBenchStrategyKnobs() {
	raw := os.Getenv(benchStrategyEnv)
	if strings.TrimSpace(raw) == "" {
		return
	}
	k, err := parseBenchStrategyKnobs(raw)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Warning: ignoring invalid %s: %v\n", benchStrategyEnv, err)
		return
	}
	benchKnobsMu.Lock()
	benchKnobs = k
	benchKnobsMu.Unlock()
}

func activeBenchKnobs() *benchStrategyKnobs {
	benchKnobsMu.RLock()
	k := benchKnobs
	benchKnobsMu.RUnlock()
	return k
}

// setBenchKnobsForTest installs knobs for a unit test and returns a restore func.
func setBenchKnobsForTest(k *benchStrategyKnobs) func() {
	benchKnobsMu.Lock()
	prev := benchKnobs
	benchKnobs = k
	benchKnobsMu.Unlock()
	return func() {
		benchKnobsMu.Lock()
		benchKnobs = prev
		benchKnobsMu.Unlock()
	}
}

func resetBenchCountersForTest() {
	benchNoBufOpens.Store(0)
	benchWriteThroughCreates.Store(0)
	benchOSCopyCalls.Store(0)
	benchSizeSplitSerials.Store(0)
	benchFeedbackRuns.Store(0)
	benchFeedbackAdjusts.Store(0)
}

// applyBenchCopyConfig applies active bench knobs onto a FastCopyConfig.
// When no bench knobs are set it returns cfg unchanged.
func applyBenchCopyConfig(cfg FastCopyConfig) FastCopyConfig {
	k := activeBenchKnobs()
	if k == nil {
		return cfg
	}
	if k.Workers > 0 {
		cfg.MaxConcurrentFiles = k.Workers
	}
	if k.PerSizeClass == benchSizeSequential {
		cfg.MaxConcurrentFiles = 1
	}
	if k.BufferBytes > 0 {
		b := clampBenchBuffer(k.BufferBytes, minCopyBuffer)
		cfg.MinBufferSize = b
		cfg.MaxBufferSize = b
	}
	if k.BatchSmallFiles != nil {
		if !*k.BatchSmallFiles {
			cfg.SmallFileBatchSize = 1
		} else {
			if k.BatchSize > 1 {
				cfg.SmallFileBatchSize = k.BatchSize
			} else if cfg.SmallFileBatchSize <= 1 {
				cfg.SmallFileBatchSize = 25
			}
			if cfg.SmallFileThreshold <= 0 {
				cfg.SmallFileThreshold = 2 << 20
			}
		}
	} else if k.BatchSize > 0 {
		cfg.SmallFileBatchSize = k.BatchSize
		if k.BatchSize > 1 && cfg.SmallFileThreshold <= 0 {
			cfg.SmallFileThreshold = 2 << 20
		}
	}
	switch k.CacheMode {
	case benchCacheCached:
		cfg.DirectIO = false
	case benchCacheWriteThrough, benchCacheNoBuffering:
		cfg.DirectIO = true
		cfg.ForceFlush = true
	}
	return cfg
}

func clampBenchBufferWithCap(req, floor, capBytes int) int {
	if req < floor {
		req = floor
	}
	if req > capBytes {
		req = capBytes
	}
	return req
}

func clampBenchBuffer(req, floor int) int {
	return clampBenchBufferWithCap(req, floor, copyBufferCap())
}

func benchWantsNoBufferingRead() bool {
	k := activeBenchKnobs()
	return k != nil && k.CacheMode == benchCacheNoBuffering
}

func benchWantsWriteThrough() bool {
	k := activeBenchKnobs()
	return k != nil && (k.CacheMode == benchCacheWriteThrough || k.CacheMode == benchCacheNoBuffering)
}

func benchWantsOSCopy() bool {
	k := activeBenchKnobs()
	return k != nil && k.CopyMethod == benchCopyOS
}

func benchWantsSizeSplit() bool {
	k := activeBenchKnobs()
	return k != nil && k.PerSizeClass == benchSizeSplit
}

func benchWantsFeedback() bool {
	k := activeBenchKnobs()
	return k != nil && k.Scheduler == benchSchedFeedback
}

// createBenchPartial creates a partial file honoring the active cacheMode knob.
func createBenchPartial(dst string) (*partialFile, error) {
	if benchWantsWriteThrough() {
		benchWriteThroughCreates.Add(1)
		return createPartialWriteThrough(dst)
	}
	return createPartial(dst)
}

// createBenchPartialUnique creates a uniquely named partial file honoring the
// active cacheMode knob so concurrent writers never share a partial path.
func createBenchPartialUnique(dst string) (*partialFile, error) {
	if benchWantsWriteThrough() {
		benchWriteThroughCreates.Add(1)
		return createPartialUniqueWriteThrough(dst)
	}
	return createPartialUnique(dst)
}

// unbufferedSeqReader adapts verifyReader (FILE_FLAG_NO_BUFFERING with sector
// alignment and safe buffered fallback) into an io.ReadCloser for sequential
// reads in copy, move, hash and compare.
type unbufferedSeqReader struct {
	r    verifyReader
	off  int64
	size int64
}

func (u *unbufferedSeqReader) Read(p []byte) (int, error) {
	if u.off >= u.size {
		return 0, io.EOF
	}
	rem := u.size - u.off
	if int64(len(p)) > rem {
		p = p[:int(rem)]
	}
	n, err := u.r.ReadAt(p, u.off)
	u.off += int64(n)
	if err == io.EOF && n > 0 && u.off < u.size {
		return n, nil
	}
	return n, err
}

func (u *unbufferedSeqReader) Close() error {
	return u.r.Close()
}

// openBenchSource opens path for reading, using FILE_FLAG_NO_BUFFERING when
// cacheMode=="no-buffering". When unset, callers keep their normal open path.
func openBenchSource(ctx context.Context, path string) (io.ReadCloser, error) {
	if benchWantsNoBufferingRead() {
		benchNoBufOpens.Add(1)
		vr, err := openForVerify(path)
		if err != nil {
			return nil, err
		}
		return &unbufferedSeqReader{r: vr, size: vr.Size()}, nil
	}
	return openFileWithLockRetry(ctx, path)
}

const (
	copyFileNoBufferingFlag = 0x00001000 // COPY_FILE_NO_BUFFERING
	copyProgressContinue    = 0          // PROGRESS_CONTINUE
	copyProgressCancel      = 1          // PROGRESS_CANCEL
)

var procCopyFileExW = kernel32.NewProc("CopyFileExW")

// osCopyProgressState carries per-call progress and cancellation state for the
// single process-wide LPPROGRESS_ROUTINE passed to CopyFileExW. It is stored in
// osCopyProgressStates by a monotonic uintptr ID so no Go pointer crosses the
// syscall boundary and no callback slot is leaked per file.
type osCopyProgressState struct {
	ctx             context.Context
	cancelFlag      atomic.Int32
	onBytes         func(int64)
	lastTransferred atomic.Int64
	lastMove        atomic.Int64
}

var (
	osCopyProgressOnce   sync.Once
	osCopyProgressPtr    uintptr
	osCopyProgressNextID atomic.Uintptr
	osCopyProgressStates sync.Map // uintptr -> *osCopyProgressState
)

func osCopyProgressRoutinePtr() uintptr {
	osCopyProgressOnce.Do(func() {
		osCopyProgressPtr = windows.NewCallback(osCopyProgressCallback)
	})
	return osCopyProgressPtr
}

func osCopyProgressCallback(
	totalFileSize int64,
	totalBytesTransferred int64,
	streamSize int64,
	streamBytesTransferred int64,
	streamNumber uint32,
	callbackReason uint32,
	hSourceFile uintptr,
	hDestinationFile uintptr,
	lpData uintptr,
) uintptr {
	raw, ok := osCopyProgressStates.Load(lpData)
	if !ok {
		return copyProgressContinue
	}
	st := raw.(*osCopyProgressState)
	if st.cancelFlag.Load() != 0 || (st.ctx != nil && st.ctx.Err() != nil) {
		return copyProgressCancel
	}
	if totalBytesTransferred > 0 {
		prev := st.lastTransferred.Load()
		if delta := totalBytesTransferred - prev; delta > 0 {
			st.lastTransferred.Store(totalBytesTransferred)
			st.lastMove.Store(time.Now().UnixNano())
			if st.onBytes != nil {
				st.onBytes(delta)
			}
		}
	}
	if st.cancelFlag.Load() != 0 || (st.ctx != nil && st.ctx.Err() != nil) {
		return copyProgressCancel
	}
	return copyProgressContinue
}

// copyFileViaOS copies src to dst through a `.filedo-partial` staging file
// using Windows CopyFileExW with a progress callback, no-progress watchdog
// (COPY-11), cancellation and abandoned-thread bound (COPY-15), then
// atomically renames into place.
func copyFileViaOS(ctx context.Context, src string, info os.FileInfo, dst string, opt fileCopyOptions, cacheMode string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return errRunStopped
	}
	if !copyAttemptAllowed() {
		return errTooManyStalledReads
	}
	if !opt.Host.isIsolated() {
		benchOSCopyCalls.Add(1)
	}
	partialName := fsx.PartialName(dst)

	srcPtr, err := windows.UTF16PtrFromString(fsx.LongPath(src))
	if err != nil {
		return fmt.Errorf("cannot open the source: %w", err)
	}
	dstPtr, err := windows.UTF16PtrFromString(fsx.LongPath(partialName))
	if err != nil {
		return fmt.Errorf("cannot create the target: %w", err)
	}

	var cancelFlag int32
	st := &osCopyProgressState{
		ctx:     ctx,
		onBytes: opt.OnBytes,
	}
	st.lastMove.Store(time.Now().UnixNano())
	cbID := osCopyProgressNextID.Add(1)
	osCopyProgressStates.Store(cbID, st)
	cbPtr := osCopyProgressRoutinePtr()

	requestCancel := func() {
		atomic.StoreInt32(&cancelFlag, 1)
		st.cancelFlag.Store(1)
	}

	var flags uint32
	if cacheMode == benchCacheNoBuffering || cacheMode == benchCacheWriteThrough {
		flags |= copyFileNoBufferingFlag
	}

	var state atomic.Int32
	done := make(chan struct{})
	var r1 uintptr
	var callErr error

	go func() {
		defer osCopyProgressStates.Delete(cbID)
		r1, _, callErr = procCopyFileExW.Call(
			uintptr(unsafe.Pointer(srcPtr)),
			uintptr(unsafe.Pointer(dstPtr)),
			cbPtr,
			cbID,
			uintptr(unsafe.Pointer(&cancelFlag)),
			uintptr(flags),
		)
		if r1 == 0 && (flags&copyFileNoBufferingFlag) != 0 && (callErr == windows.ERROR_INVALID_PARAMETER || callErr == windows.ERROR_NOT_SUPPORTED) {
			flags &^= copyFileNoBufferingFlag
			r1, _, callErr = procCopyFileExW.Call(
				uintptr(unsafe.Pointer(srcPtr)),
				uintptr(unsafe.Pointer(dstPtr)),
				cbPtr,
				cbID,
				uintptr(unsafe.Pointer(&cancelFlag)),
				uintptr(flags),
			)
		}
		if !state.CompareAndSwap(copyLoopRunning, copyLoopFinished) {
			abandonedCopies.Add(-1)
			_ = os.Remove(partialName)
		}
		close(done)
	}()

	abandon := func() bool {
		if state.CompareAndSwap(copyLoopRunning, copyLoopAbandoned) {
			abandonedCopies.Add(1)
			return true
		}
		return false
	}

	if opt.Handler != nil {
		remove := opt.Handler.AddCleanup(func() {
			requestCancel()
			select {
			case <-done:
			case <-time.After(copyDiscardWait):
			}
			_ = os.Remove(partialName)
		})
		defer remove()
	}

	var tick <-chan time.Time
	if opt.NoProgress > 0 {
		period := opt.NoProgress / 4
		if period > 250*time.Millisecond {
			period = 250 * time.Millisecond
		}
		if period < 10*time.Millisecond {
			period = 10 * time.Millisecond
		}
		t := time.NewTicker(period)
		defer t.Stop()
		tick = t.C
	}

	stalled := false
	waitDone := true
	for waitDone {
		select {
		case <-done:
			waitDone = false
		case <-ctx.Done():
			requestCancel()
			select {
			case <-done:
			case <-time.After(copyStopGrace):
				if abandon() {
					return errRunStopped
				}
				<-done
			}
			waitDone = false
		case <-tick:
			lastMove := time.Unix(0, st.lastMove.Load())
			if time.Since(lastMove) <= opt.NoProgress {
				continue
			}
			stalled = true
			requestCancel()
			if abandon() {
				return &copyStallError{after: opt.NoProgress}
			}
			<-done
			waitDone = false
		}
	}

	if r1 == 0 {
		_ = os.Remove(partialName)
		if stalled {
			return &copyStallError{after: opt.NoProgress}
		}
		if ctx.Err() != nil || atomic.LoadInt32(&cancelFlag) != 0 {
			return errRunStopped
		}
		return fmt.Errorf("CopyFileExW failed: %w", callErr)
	}

	if mt := fsx.ModTimeOf(info); !mt.IsZero() {
		_ = fsx.SetFileTimes(partialName, mt, mt)
	}
	if opt.CloneCopy && info.Size() > cloneCopyMinSize {
		flush := func() error { return flushClonedPartial(partialName, info.Mode().Perm()&0o200 == 0) }
		if err := opt.Host.withLockRetry(ctx, dst, flush); err != nil {
			_ = os.Remove(partialName)
			if ctx.Err() != nil {
				return errRunStopped
			}
			return fmt.Errorf("cannot finish the target: %w", err)
		}
	}
	if opt.BeforeCommit != nil {
		if berr := opt.BeforeCommit(dst); berr != nil {
			_ = os.Remove(partialName)
			return berr
		}
	}
	doRename := func() error {
		if opt.Replace {
			if err := fsx.KeepWhenReplaced(dst, partialName); err != nil {
				return err
			}
			return renameReplace(partialName, dst)
		}
		return renameNoReplace(partialName, dst)
	}
	if err := opt.Host.withLockRetry(ctx, dst, doRename); err != nil {
		_ = os.Remove(partialName)
		if ctx.Err() != nil {
			return errRunStopped
		}
		return fmt.Errorf("cannot finish the target: %w", err)
	}
	if info.Mode().Perm()&0o200 == 0 {
		_ = os.Chmod(dst, info.Mode().Perm())
	}
	if opt.OnBytes != nil && info.Size() > 0 {
		if rem := info.Size() - st.lastTransferred.Load(); rem > 0 {
			opt.OnBytes(rem)
		}
	}
	return nil
}

// stageFileViaOS stages a cross-volume move into `<dst>.filedo-partial` via
// CopyFileExW and returns the closed PartialFile plus its SHA-256 hex digest.
func stageFileViaOS(src, dst string, info os.FileInfo, cacheMode string, onBytes ...func(int64)) (*fsx.PartialFile, string, error) {
	if runStopRequested() {
		return nil, "", errRunStopped
	}
	benchOSCopyCalls.Add(1)
	partialName := fsx.PartialName(dst)
	srcPtr, err := windows.UTF16PtrFromString(fsx.LongPath(src))
	if err != nil {
		return nil, "", err
	}
	dstPtr, err := windows.UTF16PtrFromString(fsx.LongPath(partialName))
	if err != nil {
		return nil, "", err
	}
	var flags uint32
	if cacheMode == benchCacheNoBuffering || cacheMode == benchCacheWriteThrough {
		flags |= copyFileNoBufferingFlag
	}
	// Both attempts report through one registered callback state.
	var cbPtr, cbID uintptr
	if len(onBytes) > 0 && onBytes[0] != nil {
		cbID = osCopyProgressNextID.Add(1)
		osCopyProgressStates.Store(cbID, &osCopyProgressState{onBytes: onBytes[0]})
		defer osCopyProgressStates.Delete(cbID)
		cbPtr = osCopyProgressRoutinePtr()
	}
	r1, _, callErr := procCopyFileExW.Call(
		uintptr(unsafe.Pointer(srcPtr)),
		uintptr(unsafe.Pointer(dstPtr)),
		cbPtr,
		cbID,
		0,
		uintptr(flags),
	)
	if r1 == 0 && (flags&copyFileNoBufferingFlag) != 0 && (callErr == windows.ERROR_INVALID_PARAMETER || callErr == windows.ERROR_NOT_SUPPORTED) {
		flags &^= copyFileNoBufferingFlag
		r1, _, callErr = procCopyFileExW.Call(
			uintptr(unsafe.Pointer(srcPtr)),
			uintptr(unsafe.Pointer(dstPtr)),
			cbPtr,
			cbID,
			0,
			uintptr(flags),
		)
	}
	if r1 == 0 {
		_ = os.Remove(partialName)
		return nil, "", fmt.Errorf("CopyFileExW failed: %w", callErr)
	}
	partial, err := fsx.OpenPartialForResume(dst, info.Size())
	if err != nil {
		_ = os.Remove(partialName)
		return nil, "", err
	}
	sum, _, herr := hashFileBufferedSHA256(context.Background(), partialName)
	if herr != nil {
		partial.Abort()
		return nil, "", herr
	}
	shaHex := hex.EncodeToString(sum[:])
	if isVerifiedMode() {
		if err := partial.SyncAndClose(fsx.ModTimeOf(info)); err != nil {
			partial.Abort()
			return nil, "", err
		}
		if err := verifyWrittenFileHex(context.Background(), partial.PartialPath(), shaHex, info.Size()); err != nil {
			partial.Abort()
			return nil, "", err
		}
	}
	return partial, shaHex, nil
}

// benchFeedbackController dynamically adjusts the active worker concurrency
// within [1, maxWorkers] from observed window throughput (bytes/s or items/s).
type benchFeedbackController struct {
	maxWorkers int
	windowDur  time.Duration

	mu          sync.Mutex
	cond        *sync.Cond
	limit       int
	active      int
	windowBytes int64
	windowItems int64
	lastEval    time.Time
	prevRate    float64
	dir         int
	adjusts     int64
}

func newBenchFeedbackController(maxWorkers int) *benchFeedbackController {
	if maxWorkers < 1 {
		maxWorkers = 1
	}
	initial := maxWorkers / 2
	if initial < 1 {
		initial = 1
	}
	if initial > 4 {
		initial = 4
	}
	c := &benchFeedbackController{
		maxWorkers: maxWorkers,
		windowDur:  100 * time.Millisecond,
		limit:      initial,
		lastEval:   time.Now(),
		dir:        1,
	}
	c.cond = sync.NewCond(&c.mu)
	benchFeedbackRuns.Add(1)
	return c
}

func (c *benchFeedbackController) acquire(stopped func() bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	for c.active >= c.limit {
		if stopped != nil && stopped() {
			return false
		}
		c.cond.Wait()
	}
	if stopped != nil && stopped() {
		return false
	}
	c.active++
	return true
}

func (c *benchFeedbackController) release(bytes, items int64) {
	c.mu.Lock()
	c.active--
	if c.active < 0 {
		c.active = 0
	}
	c.windowBytes += bytes
	c.windowItems += items
	now := time.Now()
	if elapsed := now.Sub(c.lastEval); elapsed >= c.windowDur && (c.windowBytes > 0 || c.windowItems > 0) {
		rate := float64(c.windowBytes) / elapsed.Seconds()
		if rate == 0 {
			rate = float64(c.windowItems) / elapsed.Seconds()
		}
		c.stepRateLocked(rate)
		c.windowBytes = 0
		c.windowItems = 0
		c.lastEval = now
	}
	c.cond.Broadcast()
	c.mu.Unlock()
}

// stepRateLocked updates the worker limit from the latest window throughput.
// Hill-climbing: keep stepping in dir while throughput improves >5%; reverse
// direction when throughput drops >10%.
func (c *benchFeedbackController) stepRateLocked(rate float64) int {
	if c.maxWorkers <= 1 || rate <= 0 {
		return c.limit
	}
	next := c.limit
	switch {
	case c.prevRate == 0:
		next = c.limit + c.dir
	case rate < c.prevRate*0.90:
		c.dir = -c.dir
		next = c.limit + c.dir
	case rate > c.prevRate*1.05:
		next = c.limit + c.dir
	default:
		// Steady plateau: probe gently in current direction until bounds.
		next = c.limit + c.dir
	}
	if next < 1 {
		next = 1
		c.dir = 1
	} else if next > c.maxWorkers {
		next = c.maxWorkers
		c.dir = -1
	}
	if next != c.limit {
		c.limit = next
		c.adjusts++
		benchFeedbackAdjusts.Add(1)
	}
	c.prevRate = rate
	return c.limit
}

func (c *benchFeedbackController) wakeAll() {
	c.mu.Lock()
	c.cond.Broadcast()
	c.mu.Unlock()
}

// Ensure sha256 import is used cleanly when needed in helpers.
var _ = sha256.Size
