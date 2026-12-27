//go:build windows

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestExtractLockRetryFlags_ValidInvalidAndStopToken(t *testing.T) {
	t.Run("valid forms", func(t *testing.T) {
		cases := []struct {
			args     []string
			wantDur  time.Duration
			wantLeft []string
		}{
			{[]string{"move", "a", "b", "--retry-locked", "5s"}, 5 * time.Second, []string{"move", "a", "b"}},
			{[]string{"delete", "a", "--retry-locked=500ms"}, 500 * time.Millisecond, []string{"delete", "a"}},
			{[]string{"copy", "a", "b", "-retry-locked", "30s"}, 30 * time.Second, []string{"copy", "a", "b"}},
			{[]string{"move", "a", "b", "--retry-locked", "0"}, 0, []string{"move", "a", "b"}},
			{[]string{"move", "a", "b", "--retry-locked=0s"}, 0, []string{"move", "a", "b"}},
		}
		for _, tc := range cases {
			got, opts, err := extractLockRetryFlags(tc.args)
			if err != nil {
				t.Fatalf("extractLockRetryFlags(%v) unexpected error: %v", tc.args, err)
			}
			if !opts.Explicit || opts.Budget != tc.wantDur {
				t.Fatalf("extractLockRetryFlags(%v) = (explicit=%v, budget=%v), want (true, %v)", tc.args, opts.Explicit, opts.Budget, tc.wantDur)
			}
			if strings.Join(got, "|") != strings.Join(tc.wantLeft, "|") {
				t.Fatalf("extractLockRetryFlags(%v) left = %v, want %v", tc.args, got, tc.wantLeft)
			}
		}
	})

	t.Run("stop token preserves literal", func(t *testing.T) {
		got, opts, err := extractLockRetryFlags([]string{"move", "--", "--retry-locked", "5s"})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if opts.Explicit || opts.Budget != 0 {
			t.Fatalf("expected no option after --, got %+v", opts)
		}
		if len(got) != 4 || got[2] != "--retry-locked" {
			t.Fatalf("unexpected remaining args: %v", got)
		}
	})

	t.Run("invalid values fail with exit 10", func(t *testing.T) {
		badCases := [][]string{
			{"move", "a", "b", "--retry-locked"},
			{"move", "a", "b", "--retry-locked", "-5s"},
			{"move", "a", "b", "--retry-locked=notaduration"},
		}
		for _, args := range badCases {
			_, _, err := extractLockRetryFlags(args)
			if err == nil {
				t.Fatalf("expected error for %v", args)
			}
			if code := failureExitCode(err); code != 10 {
				t.Fatalf("extractLockRetryFlags(%v) exit code = %d, want 10 (err=%v)", args, code, err)
			}
		}
	})
}

func TestLockRetry_TransientLockClearsAndRecordsMetrics(t *testing.T) {
	resetRunOutcome()
	prevOpt := setActiveLockRetry(LockRetryOptions{Budget: 3 * time.Second, Explicit: true})
	prevNow := lockRetryNowFn
	prevSleep := lockRetrySleepFn
	prevHolders := lockFindHoldersFn
	prevOut := jsonAnswerOut
	prevJSON := jsonOutputMode
	defer func() {
		setActiveLockRetry(prevOpt)
		lockRetryNowFn = prevNow
		lockRetrySleepFn = prevSleep
		lockFindHoldersFn = prevHolders
		jsonAnswerOut = prevOut
		jsonOutputMode = prevJSON
		resetRunOutcome()
	}()

	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	lockRetryNowFn = func() time.Time { return now }
	lockRetrySleepFn = func(_ context.Context, d time.Duration) error {
		now = now.Add(d)
		return nil
	}
	holderCalls := 0
	lockFindHoldersFn = func(string) []waitHolder {
		holderCalls++
		return nil
	}

	var buf bytes.Buffer
	jsonAnswerOut = &buf
	jsonOutputMode = true
	beginRun(runActs, "move", `C:\tmp\locked.txt`, []string{"move", `C:\tmp\locked.txt`, `C:\tmp\dst.txt`})

	attempts := 0
	err := withLockRetry(context.Background(), `C:\tmp\locked.txt`, func() error {
		attempts++
		if attempts <= 2 {
			return &os.PathError{Op: "rename", Path: `C:\tmp\locked.txt`, Err: errSharingViolation}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("expected transient lock to clear, got: %v", err)
	}
	if attempts != 3 {
		t.Fatalf("attempts = %d, want 3", attempts)
	}
	if holderCalls != 0 {
		t.Fatalf("Restart Manager should not be queried when lock clears, calls = %d", holderCalls)
	}

	finishRun()
	var ans map[string]interface{}
	if uerr := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ans); uerr != nil {
		t.Fatalf("json parse failed: %v\nraw: %s", uerr, buf.String())
	}
	if ans["status"] != "done" {
		t.Fatalf("status = %v, want done", ans["status"])
	}
	nums, _ := ans["numbers"].(map[string]interface{})
	if nums["lockRetries"] != float64(2) {
		t.Fatalf("numbers.lockRetries = %v, want 2", nums["lockRetries"])
	}
	if nums["locksCleared"] != float64(1) {
		t.Fatalf("numbers.locksCleared = %v, want 1", nums["locksCleared"])
	}
	data, _ := ans["data"].(map[string]interface{})
	lr, _ := data["lockRetry"].(map[string]interface{})
	if lr["cleared"] != true {
		t.Fatalf("data.lockRetry.cleared = %v, want true", lr["cleared"])
	}
}

func TestLockRetry_BudgetExhaustedReportsHoldersInErrorAndJSON(t *testing.T) {
	resetRunOutcome()
	prevOpt := setActiveLockRetry(LockRetryOptions{Budget: 400 * time.Millisecond, Explicit: true})
	prevNow := lockRetryNowFn
	prevSleep := lockRetrySleepFn
	prevHolders := lockFindHoldersFn
	prevOut := jsonAnswerOut
	prevJSON := jsonOutputMode
	defer func() {
		setActiveLockRetry(prevOpt)
		lockRetryNowFn = prevNow
		lockRetrySleepFn = prevSleep
		lockFindHoldersFn = prevHolders
		jsonAnswerOut = prevOut
		jsonOutputMode = prevJSON
		resetRunOutcome()
	}()

	now := time.Date(2026, 12, 14, 18, 0, 0, 0, time.UTC)
	lockRetryNowFn = func() time.Time { return now }
	lockRetrySleepFn = func(_ context.Context, d time.Duration) error {
		now = now.Add(d)
		return nil
	}
	lockFindHoldersFn = func(string) []waitHolder {
		return []waitHolder{{PID: 4242, Name: "MsMpEng.exe", Service: "WinDefend"}}
	}

	var buf bytes.Buffer
	jsonAnswerOut = &buf
	jsonOutputMode = true
	beginRun(runActs, "delete", `C:\tmp\busy.txt`, []string{"delete", `C:\tmp\busy.txt`})

	err := withLockRetry(context.Background(), `C:\tmp\busy.txt`, func() error {
		return &os.PathError{Op: "remove", Path: `C:\tmp\busy.txt`, Err: errSharingViolation}
	})
	if err == nil {
		t.Fatal("expected error after budget exhaustion")
	}
	if !isFileInUseError(err) {
		t.Fatalf("expected isFileInUseError(err)=true, got false: %v", err)
	}
	if !strings.Contains(err.Error(), "MsMpEng.exe") || !strings.Contains(err.Error(), "PID 4242") {
		t.Fatalf("error message missing holder diagnostics: %v", err)
	}
	runItem("failed", `C:\tmp\busy.txt`, err.Error())
	runFailure(err)
	finishRun()

	var ans map[string]interface{}
	if uerr := json.Unmarshal(bytes.TrimSpace(buf.Bytes()), &ans); uerr != nil {
		t.Fatalf("json parse failed: %v\nraw: %s", uerr, buf.String())
	}
	items, _ := ans["items"].([]interface{})
	if len(items) != 1 {
		t.Fatalf("expected 1 merged item, got %d (%v)", len(items), items)
	}
	it0, _ := items[0].(map[string]interface{})
	holders, _ := it0["holders"].([]interface{})
	if len(holders) != 1 {
		t.Fatalf("items[0].holders = %v, want 1 holder", it0["holders"])
	}
	h0, _ := holders[0].(map[string]interface{})
	if h0["name"] != "MsMpEng.exe" || h0["pid"] != float64(4242) {
		t.Fatalf("items[0].holders[0] = %v, want MsMpEng.exe PID 4242", h0)
	}
	data, _ := ans["data"].(map[string]interface{})
	lr, _ := data["lockRetry"].(map[string]interface{})
	if lr["cleared"] != false {
		t.Fatalf("data.lockRetry.cleared = %v, want false", lr["cleared"])
	}
	next, _ := ans["next"].(map[string]interface{})
	if next["retryable"] != true {
		t.Fatalf("next.retryable = %v, want true", next["retryable"])
	}
	if hint, _ := next["hint"].(string); !strings.Contains(hint, "MsMpEng.exe") {
		t.Fatalf("next.hint missing holder name: %q", hint)
	}
}

func TestLockRetry_ZeroBudgetFailsImmediatelyWithHolders(t *testing.T) {
	resetRunOutcome()
	prevOpt := setActiveLockRetry(LockRetryOptions{})
	prevSleep := lockRetrySleepFn
	prevHolders := lockFindHoldersFn
	defer func() {
		setActiveLockRetry(prevOpt)
		lockRetrySleepFn = prevSleep
		lockFindHoldersFn = prevHolders
		resetRunOutcome()
	}()

	sleepCalls := 0
	lockRetrySleepFn = func(_ context.Context, _ time.Duration) error {
		sleepCalls++
		return nil
	}
	lockFindHoldersFn = func(string) []waitHolder {
		return []waitHolder{{PID: 777, Name: "Code.exe"}}
	}

	err := withLockRetry(context.Background(), `C:\tmp\held.txt`, func() error {
		return &os.PathError{Op: "rename", Path: `C:\tmp\held.txt`, Err: errSharingViolation}
	})
	if err == nil {
		t.Fatal("expected immediate failure")
	}
	if sleepCalls != 0 {
		t.Fatalf("expected 0 sleeps with zero budget, got %d", sleepCalls)
	}
	if !strings.Contains(err.Error(), "Code.exe (PID 777)") {
		t.Fatalf("expected holder diagnostics on zero-budget error, got: %v", err)
	}
	var lc *lockConflictError
	if !errors.As(err, &lc) || lc.Retries != 0 || len(lc.Holders) != 1 {
		t.Fatalf("unexpected lockConflictError: %#v", lc)
	}
}

func TestLockRetry_NonTransientErrorsFailImmediately(t *testing.T) {
	resetRunOutcome()
	prevOpt := setActiveLockRetry(LockRetryOptions{Budget: 5 * time.Second, Explicit: true})
	prevSleep := lockRetrySleepFn
	prevHolders := lockFindHoldersFn
	defer func() {
		setActiveLockRetry(prevOpt)
		lockRetrySleepFn = prevSleep
		lockFindHoldersFn = prevHolders
		resetRunOutcome()
	}()

	sleepCalls := 0
	lockRetrySleepFn = func(_ context.Context, _ time.Duration) error {
		sleepCalls++
		return nil
	}
	holderCalls := 0
	lockFindHoldersFn = func(string) []waitHolder {
		holderCalls++
		return nil
	}

	for _, nonTransient := range []error{
		&os.PathError{Op: "open", Path: `C:\tmp\denied.txt`, Err: errAccessDenied},
		&os.PathError{Op: "open", Path: `C:\tmp\missing.txt`, Err: syscall.ERROR_FILE_NOT_FOUND},
	} {
		attempts := 0
		err := withLockRetry(context.Background(), `C:\tmp\x.txt`, func() error {
			attempts++
			return nonTransient
		})
		if err != nonTransient {
			t.Fatalf("got %v, want original error %v", err, nonTransient)
		}
		if attempts != 1 || sleepCalls != 0 || holderCalls != 0 {
			t.Fatalf("non-transient error triggered retry/sleep/RM: attempts=%d sleeps=%d holders=%d", attempts, sleepCalls, holderCalls)
		}
	}
}

func TestLockRetry_HonorsStopSignalDuringWait(t *testing.T) {
	prevOpt := setActiveLockRetry(LockRetryOptions{Budget: 10 * time.Second, Explicit: true})
	defer setActiveLockRetry(prevOpt)

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(40 * time.Millisecond)
		cancel()
	}()

	start := time.Now()
	err := withLockRetry(ctx, `C:\tmp\stop.txt`, func() error {
		return &os.PathError{Op: "remove", Path: `C:\tmp\stop.txt`, Err: errSharingViolation}
	})
	elapsed := time.Since(start)
	if !errors.Is(err, errRunStopped) {
		t.Fatalf("expected errRunStopped, got %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("stop signal took too long to abort retry: %v", elapsed)
	}
}

func TestLockRetry_RedactCredentialArgsPreservesFlag(t *testing.T) {
	got := redactCredentialArgs([]string{"filedo.exe", `C:\tmp\doc.txt`, "secure", "--retry-locked", "5s", "p:secret123"})
	joined := strings.Join(got, " ")
	if !strings.Contains(joined, "--retry-locked 5s") {
		t.Fatalf("expected --retry-locked 5s preserved, got: %s", joined)
	}
	if strings.Contains(joined, "secret123") {
		t.Fatalf("password leaked: %s", joined)
	}
}

func TestLockRetry_RealWindowsExclusiveLockMoveAndDelete(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "transient.txt")
	dst := filepath.Join(dir, "moved.txt")
	if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	openExclusive := func(p string) windows.Handle {
		t.Helper()
		ptr, err := windows.UTF16PtrFromString(p)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.CreateFile(ptr, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
		if err != nil {
			t.Fatalf("CreateFile exclusive failed: %v", err)
		}
		return h
	}

	t.Run("transient lock clears within retry budget", func(t *testing.T) {
		resetRunOutcome()
		prev := setActiveLockRetry(LockRetryOptions{Budget: 3 * time.Second, Explicit: true})
		defer func() {
			setActiveLockRetry(prev)
			resetRunOutcome()
		}()

		h := openExclusive(src)
		go func() {
			time.Sleep(150 * time.Millisecond)
			_ = windows.CloseHandle(h)
		}()

		if err := renameNoReplaceWithLockRetry(context.Background(), src, dst); err != nil {
			t.Fatalf("renameNoReplaceWithLockRetry failed: %v", err)
		}
		if _, err := os.Stat(dst); err != nil {
			t.Fatalf("moved file missing at %s: %v", dst, err)
		}
	})

	t.Run("persistent lock fails promptly after budget", func(t *testing.T) {
		resetRunOutcome()
		prev := setActiveLockRetry(LockRetryOptions{Budget: 120 * time.Millisecond, Explicit: true})
		defer func() {
			setActiveLockRetry(prev)
			resetRunOutcome()
		}()

		h := openExclusive(dst)
		defer windows.CloseHandle(h)

		err := removeWithLockRetry(context.Background(), dst)
		if err == nil {
			t.Fatal("expected lock failure on held file")
		}
		if !isFileInUseError(err) {
			t.Fatalf("expected file-in-use error, got: %v", err)
		}
		var lc *lockConflictError
		if !errors.As(err, &lc) || lc.Retries < 1 {
			t.Fatalf("expected lockConflictError with retries >= 1, got %#v", lc)
		}
	})
}

func TestLockError_UnableToRemoveReplaced(t *testing.T) {
	wrap := func(errno syscall.Errno) error {
		return &os.LinkError{Op: "replace", Old: `C:\tmp\a.partial`, New: `C:\tmp\a.md`, Err: errno}
	}
	if !isLockError(wrap(windows.ERROR_UNABLE_TO_REMOVE_REPLACED)) {
		t.Fatal("expected ERROR_UNABLE_TO_REMOVE_REPLACED (1175) to be a transient lock error")
	}
	if isLockError(wrap(syscall.Errno(1176))) || isLockError(wrap(syscall.Errno(1177))) {
		t.Fatal("expected ReplaceFileW errors 1176 and 1177 not to be retried as lock errors")
	}
	if classifyIOError(wrap(windows.ERROR_UNABLE_TO_REMOVE_REPLACED)) != ioErrEnvironment {
		t.Fatal("expected ERROR_UNABLE_TO_REMOVE_REPLACED (1175) to classify as ioErrEnvironment")
	}

	target := filepath.Join(t.TempDir(), "target.md")
	if err := os.WriteFile(target, []byte("old"), 0o644); err != nil {
		t.Fatal(err)
	}

	attempts := 0
	err := renamePastOpenTarget(context.Background(), target, func() error {
		attempts++
		if attempts < 3 {
			return wrap(windows.ERROR_UNABLE_TO_REMOVE_REPLACED)
		}
		return nil
	})
	if err != nil || attempts != 3 {
		t.Fatalf("renamePastOpenTarget(1175): err=%v attempts=%d, want nil after 3 attempts", err, attempts)
	}

	for _, code := range []syscall.Errno{1176, 1177} {
		attempts = 0
		err = renamePastOpenTarget(context.Background(), target, func() error {
			attempts++
			return wrap(code)
		})
		if !errors.Is(err, code) || attempts != 1 {
			t.Fatalf("renamePastOpenTarget(%d): err=%v attempts=%d, want immediate return on 1st attempt", code, err, attempts)
		}
	}
}
