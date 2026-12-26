//go:build windows

package main

import (
	"os"
	"testing"
	"time"

	"filedo/fsx"
)

func TestReplaceWaitGoesIntoTheAnswer(t *testing.T) {
	saved := replaceHoldersFn
	t.Cleanup(func() { replaceHoldersFn = saved })
	replaceHoldersFn = func(string) []waitHolder { return []waitHolder{{PID: 7, Name: "scanner.exe"}} }

	ended := observeReplaceWait(`C:\x\new.txt`, `C:\x\old.txt`)
	ended(1500*time.Millisecond, nil)

	var stats lockRetryStats
	stats.addReplaceWait(replaceWaitFile{Path: "a", WaitedMs: 1500, Replaced: true})
	stats.addReplaceWait(replaceWaitFile{Path: "b", WaitedMs: 500})
	var numbers, data map[string]interface{}
	stats.applyToOutcome(&numbers, &data, 0)
	got, ok := data["replaceWait"].(replaceWaitSummary)
	if !ok || got.Count != 2 || got.WaitedMs != 2000 || len(got.Files) != 2 {
		t.Fatalf("data.replaceWait = %#v", data["replaceWait"])
	}
	if data["lockRetry"] != nil {
		t.Errorf("a wait alone must not read as a lock retry: %#v", data["lockRetry"])
	}

	currentRun.mu.Lock()
	defer currentRun.mu.Unlock()
	files := currentRun.lockStats.replaceWaits
	if len(files) == 0 {
		t.Fatal("the observed wait was not recorded")
	}
	last := files[len(files)-1]
	if !last.Replaced || last.WaitedMs != 1500 || last.Reason != replaceWaitHeldReason || len(last.Holders) != 1 {
		t.Errorf("recorded wait = %#v", last)
	}
	currentRun.lockStats.replaceWaits, currentRun.lockStats.replaceWaitCount, currentRun.lockStats.replaceWaitedMs = nil, 0, 0
	given := &os.LinkError{Op: "rename", Err: &fsx.ReplaceTimeoutError{Waited: time.Second}}
	if !isLockError(given) {
		t.Error("a given-up replacement must read as a file in use")
	}

	// Restart Manager would wait on the holder again, so it is not asked.
	savedFind := lockFindHoldersFn
	t.Cleanup(func() { lockFindHoldersFn = savedFind })
	lockFindHoldersFn = func(string) []waitHolder { t.Error("Restart Manager was asked"); return nil }
	replaceHoldersFn = func(string) []waitHolder { return []waitHolder{{PID: 7, Name: "scanner.exe"}} }
	path, holders := findHoldersForError(given, []string{`C:\x\old.txt`})
	if path != `C:\x\old.txt` || len(holders) != 1 {
		t.Errorf("holders of a given-up replacement = %q %v", path, holders)
	}
}
