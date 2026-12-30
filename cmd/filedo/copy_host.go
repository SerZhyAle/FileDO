//go:build windows

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/fsx"
)

// Bounds for in-process plain-file copy calls (FILEDO-2003).
const copyCallMaxItems = 16

// copyCallMaxBytes caps cumulative source bytes for one runCopyPlainFiles call.
// A variable so unit tests can exercise the cap without allocating 65 MiB.
var copyCallMaxBytes int64 = 64 << 20

// copyFlags mirrors the per-dispatch copy flags as an immutable value struct so
// isolated calls never read package-level copy* globals.
type copyFlags struct {
	Precount        bool
	Resume          bool
	Reset           bool
	Replace         bool
	ConflictPolicy  ConflictPolicy
	AllowPermanent  bool
	SkipEmptyDirs   bool
	KeepFolderDates bool
	KeepTree        bool
	BaseRoot        string
	Excludes        *copyExcludeFilter
}

func cliCopyFlags() copyFlags {
	return copyFlags{
		Precount:        copyPrecount,
		Resume:          copyResume,
		Reset:           copyReset,
		Replace:         copyReplace,
		ConflictPolicy:  copyConflictPolicy,
		AllowPermanent:  copyAllowPermanent,
		SkipEmptyDirs:   copySkipEmptyDirs,
		KeepFolderDates: copyKeepFolderDates,
		KeepTree:        copyKeepTree,
		BaseRoot:        copyBaseRoot,
		Excludes:        copyExcludes,
	}
}

// copyCallOptions configures an isolated per-call plain copy run.
type copyCallOptions struct {
	Context         context.Context
	Verb            string
	Modes           RunModes
	Atomic          bool
	Flags           copyFlags
	BenchKnobs      *benchStrategyKnobs
	ReceiptEnabled  bool
	AllowShadowRead bool
	LockRetryBudget time.Duration
	// WriteStdout defaults to false so isolated calls emit zero stdout bytes.
	WriteStdout   bool
	UndoOperation string
	UndoSummary   string
	OnNote        func(line string)
	OnProgress    func(doneFiles, totalFiles, doneBytes, totalBytes int64, currentFile string)
	BeforeCommit  func(dst string) error
	Handler       *InterruptHandler
}

// copyCallOutcome collects all structured results, items, notes, lock stats,
// and receipt entries for a single isolated copy call.
type copyCallOutcome struct {
	mu           sync.Mutex
	numbers      map[string]interface{}
	data         map[string]interface{}
	artifacts    map[string]string
	undo         *outcomeUndo
	items        []outcomeItem
	moreItems    int
	next         *outcomeNext
	notes        []string
	keptClashes  int64
	lockStats    lockRetryStats
	receiptItems []ProofReceiptItem
}

func newCopyCallOutcome() *copyCallOutcome {
	return &copyCallOutcome{
		numbers: make(map[string]interface{}),
	}
}

func (o *copyCallOutcome) Numbers() map[string]interface{} {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.numbers) == 0 {
		return nil
	}
	cp := make(map[string]interface{}, len(o.numbers))
	for k, v := range o.numbers {
		cp[k] = v
	}
	return cp
}

func (o *copyCallOutcome) Data() map[string]interface{} {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.data) == 0 {
		return nil
	}
	cp := make(map[string]interface{}, len(o.data))
	for k, v := range o.data {
		cp[k] = v
	}
	return cp
}

func (o *copyCallOutcome) Artifacts() map[string]string {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.artifacts) == 0 {
		return nil
	}
	cp := make(map[string]string, len(o.artifacts))
	for k, v := range o.artifacts {
		cp[k] = v
	}
	return cp
}

func (o *copyCallOutcome) Undo() *outcomeUndo {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.undo == nil {
		return nil
	}
	cp := *o.undo
	return &cp
}

func (o *copyCallOutcome) Items() []outcomeItem {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.items) == 0 {
		return nil
	}
	cp := make([]outcomeItem, len(o.items))
	copy(cp, o.items)
	return cp
}

func (o *copyCallOutcome) Next() *outcomeNext {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.next == nil {
		return nil
	}
	cp := *o.next
	return &cp
}

func (o *copyCallOutcome) Notes() []string {
	if o == nil {
		return nil
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.notes) == 0 {
		return nil
	}
	cp := make([]string, len(o.notes))
	copy(cp, o.notes)
	return cp
}

func (o *copyCallOutcome) KeptClashes() int64 {
	if o == nil {
		return 0
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.keptClashes
}

// copyHost decouples the copy engine from process-wide dispatch globals,
// run modes, outcome recorders, and stdout. A nil *copyHost (or cliCopyHost())
// delegates directly to existing CLI globals with zero behavior change.
type copyHost struct {
	isolated        bool
	ctx             context.Context
	modes           RunModes
	atomic          bool
	flags           copyFlags
	bench           *benchStrategyKnobs
	receiptEnabled  bool
	allowShadowRead bool
	lockRetryBudget time.Duration
	writeStdout     bool
	onNote          func(line string)
	onProgress      func(doneFiles, totalFiles, doneBytes, totalBytes int64, currentFile string)
	beforeCommit    func(dst string) error
	handler         *InterruptHandler
	outcome         *copyCallOutcome
	shadowWritten   sync.Map
}

// cliCopyHost returns the default CLI host delegating to package-level globals.
func cliCopyHost() *copyHost {
	return nil
}

// newIsolatedCopyHost constructs an isolated per-call host that never reads or
// writes package-level copy/run-mode/outcome globals.
func newIsolatedCopyHost(opt copyCallOptions) *copyHost {
	ctx := opt.Context
	if ctx == nil {
		ctx = context.Background()
	}
	var benchCopy *benchStrategyKnobs
	if opt.BenchKnobs != nil {
		cp := *opt.BenchKnobs
		if opt.BenchKnobs.BatchSmallFiles != nil {
			b := *opt.BenchKnobs.BatchSmallFiles
			cp.BatchSmallFiles = &b
		}
		benchCopy = &cp
	}
	return &copyHost{
		isolated:        true,
		ctx:             ctx,
		modes:           opt.Modes,
		atomic:          opt.Atomic,
		flags:           opt.Flags,
		bench:           benchCopy,
		receiptEnabled:  opt.ReceiptEnabled,
		allowShadowRead: opt.AllowShadowRead,
		lockRetryBudget: opt.LockRetryBudget,
		writeStdout:     opt.WriteStdout,
		onNote:          opt.OnNote,
		onProgress:      opt.OnProgress,
		beforeCommit:    opt.BeforeCommit,
		handler:         opt.Handler,
		outcome:         newCopyCallOutcome(),
	}
}

func (h *copyHost) isIsolated() bool {
	return h != nil && h.isolated
}

func (h *copyHost) context() context.Context {
	if h.isIsolated() {
		if h.ctx != nil {
			return h.ctx
		}
		return context.Background()
	}
	if globalInterruptHandler != nil {
		return globalInterruptHandler.Context()
	}
	return context.Background()
}

func (h *copyHost) interruptHandler() *InterruptHandler {
	if h.isIsolated() {
		return h.handler
	}
	return globalInterruptHandler
}

func (h *copyHost) stopRequested() bool {
	if h.isIsolated() {
		return h.ctx != nil && h.ctx.Err() != nil
	}
	return runStopRequested()
}

func (h *copyHost) timeBudgetExpired() bool {
	if h.isIsolated() {
		return false
	}
	return guardTimeBudgetExpired()
}

func (h *copyHost) isAtomic() bool {
	if h.isIsolated() {
		return h.atomic
	}
	return isAtomicMode()
}

func (h *copyHost) isVerified() bool {
	if h.isIsolated() {
		return h.modes.Verified
	}
	return isVerifiedMode()
}

func (h *copyHost) isTurbo() bool {
	if h.isIsolated() {
		return h.modes.Turbo
	}
	return isTurboMode()
}

func (h *copyHost) isBackground() bool {
	if h.isIsolated() {
		return h.modes.Background
	}
	return isBackgroundMode()
}

func (h *copyHost) isReceiptEnabled() bool {
	if h.isIsolated() {
		return h.receiptEnabled
	}
	return isReceiptEnabled()
}

func (h *copyHost) copyFlags() copyFlags {
	if h.isIsolated() {
		return h.flags
	}
	return cliCopyFlags()
}

func (h *copyHost) benchKnobs() *benchStrategyKnobs {
	if h.isIsolated() {
		return h.bench
	}
	return activeBenchKnobs()
}

func (h *copyHost) benchWantsOSCopy() bool {
	k := h.benchKnobs()
	return k != nil && k.CopyMethod == benchCopyOS
}

func (h *copyHost) benchWantsNoBufferingRead() bool {
	k := h.benchKnobs()
	return k != nil && k.CacheMode == benchCacheNoBuffering
}

func (h *copyHost) benchWantsWriteThrough() bool {
	k := h.benchKnobs()
	return k != nil && (k.CacheMode == benchCacheWriteThrough || k.CacheMode == benchCacheNoBuffering)
}

func (h *copyHost) benchCacheMode() string {
	if k := h.benchKnobs(); k != nil {
		return k.CacheMode
	}
	return ""
}

func (h *copyHost) copyBufferCap() int {
	if h.isIsolated() {
		return copyBufferCapForModes(h.modes.Background, h.modes.Turbo)
	}
	return copyBufferCap()
}

func (h *copyHost) scaledBufferSize(defaultBytes, turboBytes, bgBytes int) int {
	if k := h.benchKnobs(); k != nil && k.BufferBytes > 0 {
		return clampBenchBufferWithCap(k.BufferBytes, 4096, h.copyBufferCap())
	}
	if h.isBackground() {
		return bgBytes
	}
	if h.isTurbo() {
		return turboBytes
	}
	return defaultBytes
}

func (h *copyHost) takeCopyBuffer(size int) ([]byte, func()) {
	if h.isIsolated() {
		return takeCopyBufferWithCap(size, h.copyBufferCap())
	}
	return takeCopyBuffer(size)
}

func (h *copyHost) openBenchSource(ctx context.Context, path string) (io.ReadCloser, error) {
	if h.isIsolated() {
		if h.benchWantsNoBufferingRead() {
			vr, err := openForVerify(path)
			if err != nil {
				return nil, err
			}
			return &unbufferedSeqReader{r: vr, size: vr.Size()}, nil
		}
		return h.openFileWithLockRetry(ctx, path)
	}
	return openBenchSource(ctx, path)
}

func (h *copyHost) createBenchPartial(dst string) (*partialFile, error) {
	if h.isIsolated() {
		if h.benchWantsWriteThrough() {
			return createPartialWriteThrough(dst)
		}
		return createPartial(dst)
	}
	return createBenchPartial(dst)
}

func (h *copyHost) shadowReadEnabled() bool {
	if h.isIsolated() {
		return h.allowShadowRead
	}
	return shadowReadAllowed.Load() != 0
}

func (h *copyHost) deleteShadowWritten(dst string) {
	if h.isIsolated() {
		h.shadowWritten.Delete(shadowKey(dst))
		return
	}
	shadowWritten.Delete(shadowKey(dst))
}

func (h *copyHost) takeShadowWritten(absDst string) (shadowWrite, bool) {
	if h.isIsolated() {
		w, ok := h.shadowWritten.LoadAndDelete(shadowKey(absDst))
		if !ok {
			return shadowWrite{}, false
		}
		return w.(shadowWrite), true
	}
	w, ok := shadowWritten.LoadAndDelete(shadowKey(absDst))
	if !ok {
		return shadowWrite{}, false
	}
	return w.(shadowWrite), true
}

func (h *copyHost) storeShadowWritten(dst string, w shadowWrite) {
	if h.isIsolated() {
		h.shadowWritten.Store(shadowKey(dst), w)
		return
	}
	shadowWritten.Store(shadowKey(dst), w)
}

func (h *copyHost) lockRetryBudgetForCall() time.Duration {
	if h.isIsolated() {
		return h.lockRetryBudget
	}
	return activeLockRetryBudget()
}

func (h *copyHost) withLockRetry(ctx context.Context, path string, fn func() error) error {
	return h.withLockRetryPaths(ctx, []string{path}, fn)
}

func (h *copyHost) withLockRetryPaths(ctx context.Context, paths []string, fn func() error) error {
	if !h.isIsolated() {
		return withLockRetryPaths(ctx, paths, fn)
	}
	err := fn()
	if err == nil {
		return nil
	}
	var existing *lockConflictError
	if errors.As(err, &existing) {
		return err
	}
	if !isLockError(err) {
		return err
	}

	budget := h.lockRetryBudget
	if budget <= 0 {
		lockedPath, holders := findHoldersForError(err, lockedPaths(err, paths))
		h.recordLockConflict(lockedPath, holders, 0, 0)
		return &lockConflictError{
			Path:    lockedPath,
			Holders: holders,
			Err:     err,
		}
	}

	start := lockRetryNowFn()
	deadline := start.Add(budget)
	backoff := lockRetryInitialBackoff
	retries := 0

	for {
		if ctx != nil && ctx.Err() != nil {
			return errRunStopped
		}
		now := lockRetryNowFn()
		remaining := deadline.Sub(now)
		if remaining <= 0 {
			break
		}
		wait := backoff
		if wait > remaining {
			wait = remaining
		}
		if serr := lockRetrySleepFn(ctx, wait); serr != nil {
			return serr
		}
		retries++
		err = fn()
		if err == nil {
			waitedMs := lockRetryNowFn().Sub(start).Milliseconds()
			if waitedMs < 0 {
				waitedMs = 0
			}
			lockedPath := ""
			if len(paths) > 0 {
				lockedPath = paths[0]
			}
			h.recordLockRetryCleared(lockedPath, retries, waitedMs)
			return nil
		}
		if errors.As(err, &existing) {
			return err
		}
		if !isLockError(err) {
			return err
		}
		backoff *= 2
		if backoff > lockRetryMaxBackoff {
			backoff = lockRetryMaxBackoff
		}
	}

	waitedMs := lockRetryNowFn().Sub(start).Milliseconds()
	if waitedMs < 0 {
		waitedMs = 0
	}
	lockedPath, holders := findHoldersForError(err, paths)
	h.recordLockConflict(lockedPath, holders, retries, waitedMs)
	return &lockConflictError{
		Path:     lockedPath,
		Holders:  holders,
		Retries:  retries,
		WaitedMs: waitedMs,
		Err:      err,
	}
}

func (h *copyHost) openFileWithLockRetry(ctx context.Context, path string) (*os.File, error) {
	if !h.isIsolated() {
		return openFileWithLockRetry(ctx, path)
	}
	var f *os.File
	err := h.withLockRetry(ctx, path, func() error {
		var oerr error
		f, oerr = os.Open(path)
		return oerr
	})
	return f, err
}

func (h *copyHost) commitPartialWithLockRetry(ctx context.Context, p *fsx.PartialFile, finalPath string, modTime time.Time, replace bool, verify func(string) error) error {
	if !h.isIsolated() {
		return commitPartialWithLockRetry(ctx, p, finalPath, modTime, replace, verify)
	}
	return p.CommitWithRetry(modTime, replace, verify, func(fn func() error) error {
		return h.withLockRetryPaths(ctx, []string{finalPath, p.PartialPath()}, fn)
	})
}

func (h *copyHost) sharedUndo(disabled bool) *copyUndoRecorder {
	if h.isIsolated() {
		return nil
	}
	if s := sharedCopyUndo; s != nil && s.disabled == disabled {
		return s
	}
	return nil
}

func (h *copyHost) hasSharedUndo() bool {
	if h.isIsolated() {
		return false
	}
	return sharedCopyUndo != nil
}

func (h *copyHost) recordNumber(key string, value interface{}) {
	if !h.isIsolated() {
		runNumber(key, value)
		return
	}
	h.outcome.mu.Lock()
	if h.outcome.numbers == nil {
		h.outcome.numbers = make(map[string]interface{})
	}
	h.outcome.numbers[key] = value
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordData(key string, value interface{}) {
	if !h.isIsolated() {
		runData(key, value)
		return
	}
	h.outcome.mu.Lock()
	if h.outcome.data == nil {
		h.outcome.data = make(map[string]interface{})
	}
	h.outcome.data[key] = value
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordSetData(m map[string]interface{}) {
	if !h.isIsolated() {
		runSetData(m)
		return
	}
	if len(m) == 0 {
		return
	}
	h.outcome.mu.Lock()
	if h.outcome.data == nil {
		h.outcome.data = make(map[string]interface{}, len(m))
	}
	for k, v := range m {
		h.outcome.data[k] = v
	}
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordItem(kind, path, reason string) {
	if !h.isIsolated() {
		runItem(kind, path, reason)
		return
	}
	item := outcomeItem{
		Kind:   kind,
		Path:   redactCredentialText(path),
		Reason: redactCredentialText(reason),
	}
	h.outcome.mu.Lock()
	mergeLockedOutcomeItem(&h.outcome.items, &h.outcome.moreItems, item)
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordConflictItem(kind, path, newPath, policy, reason string) {
	if !h.isIsolated() {
		runConflictItem(kind, path, newPath, policy, reason)
		return
	}
	item := outcomeItem{
		Kind:    kind,
		Path:    redactCredentialText(path),
		NewPath: redactCredentialText(newPath),
		Policy:  policy,
		Reason:  redactCredentialText(reason),
	}
	h.outcome.mu.Lock()
	mergeLockedOutcomeItem(&h.outcome.items, &h.outcome.moreItems, item)
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordArtifact(role, path string) {
	if !h.isIsolated() {
		runArtifact(role, path)
		return
	}
	role = strings.TrimSpace(role)
	path = strings.TrimSpace(path)
	if role == "" || path == "" {
		return
	}
	h.outcome.mu.Lock()
	if h.outcome.artifacts == nil {
		h.outcome.artifacts = make(map[string]string)
	}
	h.outcome.artifacts[role] = path
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordNext(n outcomeNext) {
	if !h.isIsolated() {
		runNext(n)
		return
	}
	if n.isEmpty() {
		return
	}
	h.outcome.mu.Lock()
	mergeNext(&h.outcome.next, n)
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordUndo(available bool, storage string, runID int64) {
	if !h.isIsolated() {
		runUndo(available, storage, runID)
		return
	}
	storage = strings.TrimSpace(storage)
	if storage == "" {
		if available {
			storage = "recycle-bin"
		} else {
			storage = "none"
		}
	}
	u := &outcomeUndo{
		Available: available,
		Storage:   storage,
	}
	if available && runID > 0 {
		u.RunID = runID
		u.Command = fmt.Sprintf("filedo undo %d", runID)
	}
	h.outcome.mu.Lock()
	h.outcome.undo = u
	h.outcome.mu.Unlock()
}

func (h *copyHost) clearUndo() {
	if !h.isIsolated() {
		clearRunUndo()
		return
	}
	h.outcome.mu.Lock()
	h.outcome.undo = nil
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordKeptClash() {
	if !h.isIsolated() {
		clashKeptCount.Add(1)
		return
	}
	h.outcome.mu.Lock()
	h.outcome.keptClashes++
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordReceiptFile(action, src, dst string, sizeBytes int64, shaHex string, verified bool) {
	if !h.isIsolated() {
		recordReceiptFile(action, src, dst, sizeBytes, shaHex, verified)
		return
	}
	if !h.receiptEnabled {
		return
	}
	item := ProofReceiptItem{
		Action:   action,
		Path:     receiptAbsPath(dst),
		Source:   receiptAbsPath(src),
		SHA256:   strings.ToLower(strings.TrimSpace(shaHex)),
		Verified: verified,
		Status:   "ok",
	}
	if sizeBytes >= 0 {
		sz := sizeBytes
		item.SizeBytes = &sz
	}
	h.outcome.mu.Lock()
	h.outcome.receiptItems = append(h.outcome.receiptItems, item)
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordReceiptFileFromDisk(action, src, dst string, verified bool) {
	if !h.isIsolated() {
		recordReceiptFileFromDisk(action, src, dst, verified)
		return
	}
	if !h.receiptEnabled || strings.TrimSpace(dst) == "" {
		return
	}
	sum, sz, err := hashFileBufferedSHA256(h.context(), dst)
	if err == nil {
		h.recordReceiptFile(action, src, dst, sz, hex.EncodeToString(sum[:]), verified)
		return
	}
	if fi, serr := os.Lstat(dst); serr == nil && fi.Mode().IsRegular() {
		h.recordReceiptFile(action, src, dst, fi.Size(), "", verified)
	}
}

func (h *copyHost) recordLockConflict(path string, holders []waitHolder, retries int, waitedMs int64) {
	if !h.isIsolated() {
		runRecordLockConflict(path, holders, retries, waitedMs)
		return
	}
	var holdersCopy []waitHolder
	if len(holders) > 0 {
		holdersCopy = make([]waitHolder, len(holders))
		copy(holdersCopy, holders)
	}
	reason := reasonFileInUse
	if len(holdersCopy) > 0 {
		reason = fmt.Sprintf("locked by %s", formatWaitHolders(holdersCopy))
	}
	item := outcomeItem{
		Kind:    "locked",
		Path:    redactCredentialText(path),
		Reason:  redactCredentialText(reason),
		Holders: holdersCopy,
		Retries: retries,
	}
	h.outcome.mu.Lock()
	h.outcome.lockStats.addConflict(holdersCopy, retries, waitedMs)
	mergeLockedOutcomeItem(&h.outcome.items, &h.outcome.moreItems, item)
	h.outcome.mu.Unlock()
}

func (h *copyHost) recordLockRetryCleared(path string, retries int, waitedMs int64) {
	if !h.isIsolated() {
		runRecordLockRetryCleared(path, retries, waitedMs)
		return
	}
	h.outcome.mu.Lock()
	h.outcome.lockStats.addCleared(retries, waitedMs)
	h.outcome.mu.Unlock()
}

func (h *copyHost) forgetLockConflict(path string) {
	if !h.isIsolated() {
		runForgetLockConflict(path)
		return
	}
	want := redactCredentialText(path)
	h.outcome.mu.Lock()
	defer h.outcome.mu.Unlock()
	for i, item := range h.outcome.items {
		if item.Kind == "locked" && strings.EqualFold(item.Path, want) {
			h.outcome.items = append(h.outcome.items[:i], h.outcome.items[i+1:]...)
			h.outcome.lockStats.failedCount--
			if h.outcome.lockStats.failedCount <= 0 {
				h.outcome.lockStats.failedCount, h.outcome.lockStats.holders = 0, nil
			}
			return
		}
	}
}

func (h *copyHost) recordProducedHash(shaHex string, sizeBytes int64) {
	if !h.isIsolated() {
		recordProducedCopyHash(shaHex, sizeBytes)
		return
	}
	h.recordSetData(map[string]interface{}{
		"sha256":    shaHex,
		"algorithm": "sha256",
		"sizeBytes": sizeBytes,
	})
}

func (h *copyHost) recordAtomicRollbackOutcome(report atomicRollbackReport, runID int64, storage string) {
	if !h.isIsolated() {
		recordAtomicRollbackOutcome(report, runID, storage)
		return
	}
	h.recordData("atomic", report)
	h.recordNumber("atomicRevertedItems", report.RevertedItems)
	h.recordData("artifactsRemaining", !report.RollbackClean)
	if report.RollbackClean {
		h.clearUndo()
		if report.RolledBack {
			h.printf("Atomic rollback complete: %d item(s) reverted cleanly; zero partial changes remain.\n",
				report.RevertedItems)
		} else {
			h.println("Atomic preflight/abort: zero partial changes remain.")
		}
		return
	}
	h.recordNumber("atomicUnrevertedItems", report.UnrevertedCount)
	if runID > 0 {
		if storage == "" {
			storage = "recycle-bin"
		}
		h.recordUndo(true, storage, runID)
		h.recordNext(outcomeNext{
			Retryable:        true,
			SuggestedCommand: fmt.Sprintf("filedo undo %d", runID),
			Hint:             "Close any program holding the un-reverted item(s) and retry undo.",
		})
	}
	h.printf("ATOMIC ROLLBACK INCOMPLETE: %d item(s) could not be reverted:\n", report.UnrevertedCount)
	for _, u := range report.Unreverted {
		h.printf("  [%s] %s (%s)\n", u.Status, u.Path, u.Reason)
	}
}

func (h *copyHost) recordAtomicSuccess() {
	if !h.isIsolated() {
		recordAtomicSuccess()
		return
	}
	if !h.atomic {
		return
	}
	h.recordData("atomic", atomicRollbackReport{
		Enabled:       true,
		RolledBack:    false,
		RollbackClean: true,
	})
}

func (h *copyHost) printf(format string, args ...interface{}) {
	if !h.isIsolated() {
		fmt.Printf(format, args...)
		return
	}
	msg := fmt.Sprintf(format, args...)
	if h.writeStdout {
		fmt.Print(msg)
	}
	if h.onNote != nil {
		h.onNote(msg)
	}
}

func (h *copyHost) println(args ...interface{}) {
	if !h.isIsolated() {
		fmt.Println(args...)
		return
	}
	msg := fmt.Sprintln(args...)
	if h.writeStdout {
		fmt.Print(msg)
	}
	if h.onNote != nil {
		h.onNote(msg)
	}
}

func (h *copyHost) notef(format string, args ...interface{}) {
	if !h.isIsolated() {
		notef(format, args...)
		return
	}
	h.printf(format, args...)
}

func (h *copyHost) progressf(format string, args ...interface{}) {
	if !h.isIsolated() {
		progressf(format, args...)
		return
	}
	if h.writeStdout {
		fmt.Printf(format, args...)
	}
}

func (h *copyHost) emitNote(msg string) {
	if !h.isIsolated() {
		EmitNoteEvent(msg)
		return
	}
	if h.onNote != nil {
		h.onNote(msg)
	}
}

func (h *copyHost) emitProgress(p *CopyProgress) {
	if !h.isIsolated() {
		showProgress(p)
		return
	}
	if h.onProgress != nil {
		h.onProgress(p.GetProcessedFiles(), p.GetTotalFiles(), p.GetCopiedSize(), p.GetTotalSize(), p.GetCurrentFile())
	}
	if h.writeStdout {
		processedFiles := p.GetProcessedFiles()
		copiedSize := p.GetCopiedSize()
		damagedFiles := atomic.LoadInt64(&p.DamagedFiles)
		currentFile := p.GetCurrentFile()
		if len(currentFile) > 50 {
			parts := strings.Split(currentFile, string(os.PathSeparator))
			if len(parts) > 2 {
				currentFile = "..." + string(os.PathSeparator) + parts[len(parts)-2] + string(os.PathSeparator) + parts[len(parts)-1]
			}
		}
		damagedInfo := ""
		if damagedFiles > 0 {
			damagedInfo = fmt.Sprintf(", %d damaged", damagedFiles)
		}
		fmt.Printf("\rCopying: %s [%s, ETA: %s%s]",
			currentFile,
			p.countsText(processedFiles, copiedSize),
			p.etaText(copiedSize),
			damagedInfo)
	}
}

func (h *copyHost) reportResumeInterruption(err error, dst string, confirmedBytes, totalBytes int64, kept bool) {
	if !h.isIsolated() {
		reportResumeInterruption(err, dst, confirmedBytes, totalBytes, kept)
		return
	}
	reason := "Transfer interrupted"
	switch {
	case isStopError(err):
		reason = "Transfer stopped"
	case isDiskFullError(err):
		reason = "Destination drive ran out of space"
	case isReadOnlyOrAccessTargetError(err):
		reason = "Destination became read-only or denied write access"
	}
	if kept && confirmedBytes > 0 {
		pct := 0.0
		if totalBytes > 0 {
			pct = float64(confirmedBytes) / float64(totalBytes) * 100
		}
		msg := fmt.Sprintf("\n%s: kept partial progress at %.1f%% (%s / %s) for up to 7 days; final destination %s was left untouched.\n",
			reason, pct, formatFileSize(confirmedBytes), formatFileSize(totalBytes), dst)
		h.printf("%s", msg)
		return
	}
	h.printf("\n%s: no durable checkpoint was reached yet, so temporary partial data was cleaned up and final destination %s was left untouched.\n",
		reason, dst)
}

func (h *copyHost) enableJobEvents() bool {
	return !h.isIsolated()
}

func (h *copyHost) beforeCommitHook() func(dst string) error {
	if h == nil {
		return nil
	}
	return h.beforeCommit
}

// copyPlainItem names one source/destination pair for runCopyPlainFiles.
type copyPlainItem struct {
	Src string
	Dst string
}

// copyPlainResult summarizes an isolated runCopyPlainFiles execution.
type copyPlainResult struct {
	Verb         string
	Copied       int64
	CopiedBytes  int64
	AlreadyThere int64
	Kept         int64
	Unverified   int64
	Failed       int64
	Verified     int64
	VerifyFailed int64
	Resumed      int64
	CreatedDirs  int
	UndoRunID    int64
	Undoable     bool
	UndoStorage  string
	Stopped      bool
	Outcome      *copyCallOutcome
	Err          error
}

type resolvedPlainItem struct {
	src  string
	dst  string
	info os.FileInfo
}

// runCopyPlainFiles copies 1..copyCallMaxItems regular files totaling at most
// copyCallMaxBytes through the command's own plainCopyRun, skipDecision,
// copyOneFile, and copyUndoRecorder paths using an isolated copyHost. It reads
// and mutates zero package-level copy/run-mode/outcome globals and emits zero
// stdout bytes unless opt.WriteStdout is explicitly set.
func runCopyPlainFiles(items []copyPlainItem, opt copyCallOptions) (copyPlainResult, error) {
	verb := strings.TrimSpace(opt.Verb)
	if verb == "" {
		verb = "copy"
	}
	res := copyPlainResult{Verb: verb}
	if len(items) == 0 || len(items) > copyCallMaxItems {
		err := exitClassf(10, "%s: expected 1..%d plain files, got %d", verb, copyCallMaxItems, len(items))
		res.Err = err
		return res, err
	}

	host := newIsolatedCopyHost(opt)
	res.Outcome = host.outcome
	if host.stopRequested() {
		res.Stopped = true
		res.Err = errRunStopped
		return res, errRunStopped
	}

	resolved := make([]resolvedPlainItem, 0, len(items))
	seenDst := make(map[string]struct{}, len(items))
	var totalBytes int64
	for _, it := range items {
		if err := refuseCopyPaths(verb, it.Src, it.Dst); err != nil {
			res.Err = err
			return res, err
		}
		info, err := statWithTimeout(it.Src, FileOperationTimeout)
		if err != nil {
			err = fmt.Errorf("cannot stat source file: %w", err)
			res.Err = err
			return res, err
		}
		if !info.Mode().IsRegular() {
			err := exitClassf(10, "%s: source %q is not a regular file", verb, it.Src)
			res.Err = err
			return res, err
		}
		totalBytes += info.Size()
		if totalBytes > copyCallMaxBytes {
			err := exitClassf(10, "%s: total size %d exceeds per-call limit %d bytes", verb, totalBytes, copyCallMaxBytes)
			res.Err = err
			return res, err
		}
		dst, err := resolveSingleFileTargetNoCreate(verb, it.Src, it.Dst)
		if err != nil {
			res.Err = err
			return res, err
		}
		key := strings.ToLower(filepath.Clean(dst))
		if abs, aerr := fsx.Abs(dst); aerr == nil {
			key = strings.ToLower(abs)
		}
		if _, dup := seenDst[key]; dup {
			err := exitClassf(10, "%s: duplicate target path %q in one call", verb, dst)
			res.Err = err
			return res, err
		}
		seenDst[key] = struct{}{}
		resolved = append(resolved, resolvedPlainItem{src: it.Src, dst: dst, info: info})
	}

	summary := opt.UndoSummary
	if summary == "" {
		if len(resolved) == 1 {
			summary = fmt.Sprintf("%s -> %s", resolved[0].src, resolved[0].dst)
		} else {
			summary = fmt.Sprintf("%d item(s) -> %s", len(resolved), filepath.Dir(resolved[0].dst))
		}
	}

	undoOp := strings.TrimSpace(opt.UndoOperation)
	if undoOp == "" {
		undoOp = verb
	}
	run := newPlainCopyRunWithHost(verb, nil, host)
	run.singleFile = len(resolved) == 1
	run.undo = newCopyUndoRecorderSummaryWithHost(undoOp, summary, host.flags.AllowPermanent, host)
	run.progress.TotalsKnown = true
	run.progress.AddTotalFiles(int64(len(resolved)))
	run.progress.AddTotalSize(totalBytes)

	var earlyErr error
	for _, item := range resolved {
		if host.stopRequested() {
			break
		}
		if _, excluded := run.stats.excludes.matchFile(item.src, item.info.Name(), item.info.Name()); excluded {
			continue
		}
		run.progress.SetCurrentFile(item.src)
		if err := run.undo.mkdirAll(filepath.Dir(item.dst)); err != nil {
			dirErr := fmt.Errorf("error creating target directory: %w", err)
			if run.singleFile && run.stats.copied.Load() == 0 {
				earlyErr = dirErr
				break
			}
			run.stats.recordFailure(item.dst, dirErr)
			continue
		}
		run.copyOne(item.src, item.dst, item.info)
	}

	if earlyErr != nil {
		res.Err = earlyErr
		res.CreatedDirs = run.undo.createdDirCount()
		return res, earlyErr
	}

	copied := run.stats.copied.Load()
	createdDirs := run.undo.createdDirCount()
	if (copied > 0 || createdDirs > 0) && (!host.isAtomic() || (run.stats.failed.Load() == 0 && !host.stopRequested())) {
		artDst := filepath.Dir(resolved[0].dst)
		if len(resolved) == 1 {
			artDst = resolved[0].dst
		}
		if abs, aerr := fsx.Abs(artDst); aerr == nil {
			artDst = abs
		}
		host.recordArtifact("destination", artDst)
		if run.singleFile && copied == 1 && host.isVerified() && run.lastHash != "" {
			host.recordProducedHash(run.lastHash, run.lastSize)
		}
	}

	undoStatus := "completed"
	if host.stopRequested() {
		undoStatus = "stopped"
	} else if run.stats.failed.Load() > 0 {
		if copied > 0 {
			undoStatus = "partial"
		} else {
			undoStatus = "failed"
		}
	}

	finishErr := run.stats.finish()
	run.undo.finish(undoStatus, copied)
	host.progressf("\n")

	res.Copied = run.stats.copied.Load()
	res.CopiedBytes = run.stats.copiedBytes.Load()
	res.AlreadyThere = run.stats.alreadyThere.Load()
	res.Kept = run.stats.kept.Load()
	res.Unverified = run.stats.unverified.Load()
	res.Failed = run.stats.failed.Load()
	res.Verified = run.stats.verified.Load()
	res.VerifyFailed = run.stats.verifyFailed.Load()
	res.Resumed = run.stats.resumed.Load()
	res.CreatedDirs = createdDirs
	res.UndoRunID = run.undo.lastRunID()
	if u := host.outcome.Undo(); u != nil {
		res.Undoable = u.Available
		res.UndoStorage = u.Storage
	}
	if host.stopRequested() {
		res.Stopped = true
		finishErr = errRunStopped
	}
	res.Err = finishErr
	return res, finishErr
}
