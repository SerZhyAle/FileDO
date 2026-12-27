//go:build windows

package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"filedo/fsx"
)

// Lock-resilient bounded retry and Windows Restart Manager holder diagnostics
// (FILEDO-0320).
//
// Default behavior is zero wait: sharing/lock violations fail immediately,
// enriched with locking process name and PID from Restart Manager. Passing
// `--retry-locked <duration>` enables a bounded retry window with short
// exponential backoff (50ms -> 100ms -> 200ms -> 250ms) that honors Ctrl-C and
// `--stop-file` cancellation.

const (
	lockRetryInitialBackoff = 50 * time.Millisecond
	lockRetryMaxBackoff     = 250 * time.Millisecond
)

// LockRetryOptions carries per-dispatch bounded lock-retry settings.
type LockRetryOptions struct {
	Budget             time.Duration
	Explicit           bool
	InheritedFromBatch bool
}

var currentLockRetry LockRetryOptions

func activeLockRetry() LockRetryOptions { return currentLockRetry }

func activeLockRetryBudget() time.Duration { return currentLockRetry.Budget }

func setActiveLockRetry(o LockRetryOptions) LockRetryOptions {
	prev := currentLockRetry
	currentLockRetry = o
	return prev
}

// Test seams for deterministic unit tests.
var (
	lockRetryNowFn    = time.Now
	lockRetrySleepFn  = lockRetrySleep
	lockFindHoldersFn = waitFindFileHolders
)

// lockRetrySummary is the structured summary attached to `data.lockRetry` in
// the `--json` machine-readable answer when at least one lock retry or lock
// conflict occurred during the run.
type lockRetrySummary struct {
	BudgetMs     int64        `json:"budgetMs,omitempty"`
	Retries      int          `json:"retries"`
	WaitedMs     int64        `json:"waitedMs,omitempty"`
	Cleared      bool         `json:"cleared"`
	ClearedCount int          `json:"clearedCount,omitempty"`
	FailedCount  int          `json:"failedCount,omitempty"`
	Holders      []waitHolder `json:"holders,omitempty"`
}

// parseLockRetryDuration parses a non-negative duration for `--retry-locked`.
// Accepts `0` / `0s` / `0ms` to explicitly disable retry (useful inside a batch
// that inherited a non-zero budget), or any positive duration accepted by
// `parseWaitDuration` (such as `500ms`, `5s`, `30s`, `1m`, or bare seconds).
func parseLockRetryDuration(raw string) (time.Duration, error) {
	s := strings.TrimSpace(strings.ToLower(raw))
	if s == "" {
		return 0, fmt.Errorf("empty duration")
	}
	if s == "0" || s == "0s" || s == "0ms" || s == "0m" || s == "0h" {
		return 0, nil
	}
	if v, err := strconv.ParseFloat(s, 64); err == nil && v == 0 {
		return 0, nil
	}
	return parseWaitDuration(raw)
}

// extractLockRetryFlags strips `--retry-locked <duration>` /
// `--retry-locked=<duration>` (alias `-retry-locked`) from args (stopping at
// `--`) and returns the remaining arguments.
func extractLockRetryFlags(args []string) (filtered []string, opts LockRetryOptions, err error) {
	filtered = make([]string, 0, len(args))
	endOpts := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if !endOpts && arg == "--" {
			endOpts = true
			filtered = append(filtered, arg)
			continue
		}
		if !endOpts {
			key, val, hasEq := splitFlagToken(arg)
			switch key {
			case "--retry-locked", "-retry-locked":
				raw, cerr := consumeFlagValue(args, &i, key, val, hasEq)
				if cerr != nil {
					return nil, LockRetryOptions{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    cerr,
					}
				}
				d, derr := parseLockRetryDuration(raw)
				if derr != nil {
					return nil, LockRetryOptions{}, &jsonRefusalError{
						code:   10,
						reason: reasonBadArgument,
						err:    fmt.Errorf("%s: %v", key, derr),
					}
				}
				opts.Budget = d
				opts.Explicit = true
				continue
			}
		}
		filtered = append(filtered, arg)
	}
	return filtered, opts, nil
}

func isLockRetryRedactionSafeFlag(lowerTok string) bool {
	key, _, _ := splitFlagToken(lowerTok)
	return key == "--retry-locked" || key == "-retry-locked"
}

func isLockRetryValueFlag(lowerTok string) bool {
	return lowerTok == "--retry-locked" || lowerTok == "-retry-locked"
}

// isLockError reports whether err is a transient Windows file-lock / sharing
// violation that may clear if retried briefly. Permanent errors such as
// missing paths, ACL access denied, or disk full return false immediately.
// ERROR_UNABLE_TO_REMOVE_REPLACED (1175) leaves both files under their original
// names in ReplaceFileW, so retrying it is safe; 1176 and 1177 are excluded.
func isLockError(err error) bool {
	if err == nil {
		return false
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		return errno == errSharingViolation || errno == errLockViolation || errno == errUserMappedFileSection || errno == errUnableToRemoveReplaced
	}
	return false
}

// lockConflictError wraps an unresolved lock/sharing violation with Restart
// Manager process diagnostics and retry metrics while preserving the underlying
// error chain for errno classification and exit codes.
type lockConflictError struct {
	Path     string
	Holders  []waitHolder
	Retries  int
	WaitedMs int64
	Err      error
}

func (e *lockConflictError) Unwrap() error { return e.Err }

func (e *lockConflictError) Error() string {
	base := ""
	if e.Err != nil {
		base = e.Err.Error()
	}
	var details []string
	if len(e.Holders) > 0 {
		details = append(details, fmt.Sprintf("locked by %s", formatWaitHolders(e.Holders)))
	}
	if e.Retries > 0 {
		word := "times"
		if e.Retries == 1 {
			word = "time"
		}
		details = append(details, fmt.Sprintf("retried %d %s over %s", e.Retries, word, formatWaitDuration(time.Duration(e.WaitedMs)*time.Millisecond)))
	}
	if len(details) == 0 {
		return base
	}
	if base == "" {
		return strings.Join(details, "; ")
	}
	return fmt.Sprintf("%s (%s)", base, strings.Join(details, "; "))
}

func lockRetryContext(ctx context.Context) context.Context {
	if ctx != nil {
		return ctx
	}
	if globalInterruptHandler != nil {
		return globalInterruptHandler.Context()
	}
	return context.Background()
}

func lockRetrySleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	if runStopRequested() {
		return errRunStopped
	}
	c := lockRetryContext(ctx)
	if c.Err() != nil {
		return errRunStopped
	}
	timer := time.NewTimer(d)
	defer timer.Stop()

	var ihDone <-chan struct{}
	if globalInterruptHandler != nil {
		ihDone = globalInterruptHandler.Context().Done()
	}
	select {
	case <-timer.C:
		if runStopRequested() {
			return errRunStopped
		}
		return nil
	case <-c.Done():
		return errRunStopped
	case <-ihDone:
		return errRunStopped
	}
}

// lockedPaths is where to look for the holder: at the file inside a folder when
// the error names it, else at the paths of the operation.
func lockedPaths(err error, paths []string) []string {
	var held *heldInsideError
	if errors.As(err, &held) {
		return []string{held.Path}
	}
	return paths
}

func findHoldersAcrossPaths(paths []string) (string, []waitHolder) {
	primary := ""
	for _, p := range paths {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if primary == "" {
			primary = p
		}
		if holders := lockFindHoldersFn(p); len(holders) > 0 {
			return p, holders
		}
	}
	return primary, nil
}

// findHoldersForError is findHoldersAcrossPaths, except after a replacement that
// was given up: its holder would hold Restart Manager too (FILEDO-1372).
func findHoldersForError(err error, paths []string) (string, []waitHolder) {
	var given *fsx.ReplaceTimeoutError
	if !errors.As(err, &given) {
		return findHoldersAcrossPaths(paths)
	}
	for _, p := range paths {
		if holders := replaceHoldersFn(p); len(holders) > 0 {
			return p, holders
		}
	}
	if len(paths) > 0 {
		return paths[0], nil
	}
	return "", nil
}

// withLockRetry executes fn and, on a transient Windows file-lock violation,
// retries up to activeLockRetryBudget() with short backoff while honoring stop
// signals. On an unresolved lock (either with zero budget or after the budget
// expires), it queries Windows Restart Manager for the locking process name
// and PID, records the diagnostic in the run outcome, and returns a
// *lockConflictError wrapping the original error.
func withLockRetry(ctx context.Context, path string, fn func() error) error {
	return withLockRetryPaths(ctx, []string{path}, fn)
}

// withLockRetryPaths is like withLockRetry for two-path operations (such as
// rename) where either source or destination may hold the lock.
func withLockRetryPaths(ctx context.Context, paths []string, fn func() error) error {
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

	budget := activeLockRetryBudget()
	if budget <= 0 {
		lockedPath, holders := findHoldersForError(err, lockedPaths(err, paths))
		runRecordLockConflict(lockedPath, holders, 0, 0)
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
		if runStopRequested() || (ctx != nil && ctx.Err() != nil) {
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
			runRecordLockRetryCleared(lockedPath, retries, waitedMs)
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
	runRecordLockConflict(lockedPath, holders, retries, waitedMs)
	return &lockConflictError{
		Path:     lockedPath,
		Holders:  holders,
		Retries:  retries,
		WaitedMs: waitedMs,
		Err:      err,
	}
}

func openFileWithLockRetry(ctx context.Context, path string) (*os.File, error) {
	var f *os.File
	err := withLockRetry(ctx, path, func() error {
		var oerr error
		f, oerr = os.Open(path)
		return oerr
	})
	return f, err
}

func readFileWithLockRetry(ctx context.Context, path string) ([]byte, error) {
	var data []byte
	err := withLockRetry(ctx, path, func() error {
		var rerr error
		data, rerr = os.ReadFile(path)
		return rerr
	})
	return data, err
}

func removeWithLockRetry(ctx context.Context, path string) error {
	return withLockRetry(ctx, path, func() error {
		return fsx.Remove(path)
	})
}

func renameNoReplaceWithLockRetry(ctx context.Context, src, dst string) error {
	return withLockRetryPaths(ctx, []string{src, dst}, func() error {
		return renameFolderPastHold(ctx, src, func() error { return fsx.RenameNoReplace(src, dst) })
	})
}

func renameReplaceWithLockRetry(ctx context.Context, src, dst string) error {
	return withLockRetryPaths(ctx, []string{dst, src}, func() error {
		return renameFolderPastHold(ctx, src, func() error { return fsx.RenameReplace(src, dst) })
	})
}

func recycleWithLockRetry(ctx context.Context, path string) (recycleRecord, error) {
	var rec recycleRecord
	err := withLockRetry(ctx, path, func() error {
		var rerr error
		rec, rerr = undoRecycle.Recycle(path)
		return rerr
	})
	return rec, err
}

func recycleBatchWithLockRetry(ctx context.Context, br batchRecycleBackend, paths []string) ([]recycleRecord, []error) {
	recs, errs := br.RecycleBatch(paths)
	for i, err := range errs {
		if err != nil && isLockError(err) {
			if activeLockRetryBudget() > 0 {
				recs[i], errs[i] = recycleWithLockRetry(ctx, paths[i])
			} else {
				lockedPath, holders := findHoldersForError(err, lockedPaths(err, []string{paths[i]}))
				runRecordLockConflict(lockedPath, holders, 0, 0)
				errs[i] = &lockConflictError{
					Path:    lockedPath,
					Holders: holders,
					Err:     err,
				}
			}
		}
	}
	return recs, errs
}

func recyclePathsWithLockRetry(ctx context.Context, paths []string) ([]recycleRecord, []error) {
	recs := make([]recycleRecord, len(paths))
	errs := make([]error, len(paths))
	if len(paths) == 0 {
		return recs, errs
	}
	if len(paths) == 1 {
		recs[0], errs[0] = recycleWithLockRetry(ctx, paths[0])
		return recs, errs
	}
	if br, ok := undoRecycle.(batchRecycleBackend); ok {
		return recycleBatchWithLockRetry(ctx, br, paths)
	}
	for i, p := range paths {
		recs[i], errs[i] = recycleWithLockRetry(ctx, p)
	}
	return recs, errs
}

func restoreRecycleWithLockRetry(ctx context.Context, rec recycleRecord, origPath string) error {
	return withLockRetryPaths(ctx, []string{origPath, rec.DataPath}, func() error {
		return undoRecycle.RestoreFile(rec, origPath)
	})
}

func commitPartialWithLockRetry(ctx context.Context, p *fsx.PartialFile, finalPath string, modTime time.Time, replace bool, verify func(string) error) error {
	return p.CommitWithRetry(modTime, replace, verify, func(fn func() error) error {
		return withLockRetryPaths(ctx, []string{finalPath, p.PartialPath()}, fn)
	})
}

func replaceOriginalWithLockRetry(ctx context.Context, p *fsx.PartialFile, finalPath string, modTime time.Time) error {
	return p.ReplaceOriginalWithRetry(modTime, func(fn func() error) error {
		return withLockRetryPaths(ctx, []string{finalPath, p.PartialPath()}, fn)
	})
}
