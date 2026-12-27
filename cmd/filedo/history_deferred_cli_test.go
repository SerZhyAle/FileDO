//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/callstat"
	"filedo/statedir"
)

// runDispatchWithHistory executes one CLI command line in-process with history
// enabled, mirroring main.go's finishRun -> hl.Finish order.
func runDispatchWithHistory(t *testing.T, rawArgs ...string) (machineAnswer, string, int) {
	t.Helper()
	var buf bytes.Buffer
	savedMode := jsonOutputMode
	savedOut := jsonAnswerOut
	savedNoHist := noHistoryFlag
	savedInterrupt := globalInterruptHandler
	savedCopy := snapshotCopyFlags()
	savedDry := currentDryRun
	defer func() {
		jsonOutputMode = savedMode
		jsonAnswerOut = savedOut
		noHistoryFlag = savedNoHist
		globalInterruptHandler = savedInterrupt
		restoreCopyFlags(savedCopy)
		currentDryRun = savedDry
		resetRunOutcome()
	}()

	resetRunOutcome()
	credentialValues.Lock()
	credentialValues.v = nil
	credentialValues.Unlock()
	globalInterruptHandler = NewInterruptHandler()
	noHistoryFlag = false
	restoreCopyFlags(copyFlagsSnapshot{})
	currentDryRun = DryRunOptions{}

	argv := append([]string{"filedo.exe"}, rawArgs...)
	args, _, _, _, _, jsonMode, jsonErr := extractGlobalFlags(argv)
	jsonOutputMode = jsonMode
	jsonAnswerOut = &buf

	hl := NewHistoryLogger(args)
	if jsonErr != nil {
		beginRun(runActs, "unknown", "", rawArgs)
		reportRunError(jsonErr, hl)
	} else if len(args) < 2 {
		_ = refuseUnsupportedJSON("filedo", rawArgs, "no operation given")
	} else {
		dispatchLine(args[1:], hl, false)
	}
	finishRun()
	ended := callstat.Start("history")
	hl.Finish()
	ended()

	exitCode := globalExitCode
	raw := buf.String()
	var ans machineAnswer
	if jsonMode && strings.TrimSpace(raw) != "" {
		if err := json.Unmarshal([]byte(raw), &ans); err != nil {
			t.Fatalf("invalid JSON answer %q: %v", raw, err)
		}
	}
	return ans, raw, exitCode
}

func writeSeedHistoryFile(t *testing.T, path string, entries []HistoryEntry) {
	t.Helper()
	data, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryDeferredReadNoFlushAndUnchanged(t *testing.T) {
	hist, pending := journalDir(t)
	seed := []HistoryEntry{
		{Timestamp: time.Now().Add(-2 * time.Minute), Command: "list", Success: true},
		{Timestamp: time.Now().Add(-1 * time.Minute), Command: "sizes", Success: true},
	}
	writeSeedHistoryFile(t, hist, seed)
	// Backdate mtime so any rewrite would visibly change it even within one tick.
	past := time.Now().Add(-10 * time.Second)
	if err := os.Chtimes(hist, past, past); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(hist)
	if err != nil {
		t.Fatal(err)
	}

	probe := filepath.Join(t.TempDir(), "probe.txt")
	if err := os.WriteFile(probe, []byte("hello deferred history\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	statDir := t.TempDir()
	t.Setenv(callstat.EnvSwitch, "1")
	t.Setenv(callstat.EnvDir, statDir)
	callstat.Called = time.Now().Add(-5 * time.Millisecond)
	t.Cleanup(func() { callstat.Called = time.Time{} })

	callstat.Begin("filedo", "test", []string{"read-text", probe, "--json"}, func(string) bool { return true })
	_, raw, code := runDispatchWithHistory(t, "read-text", probe, "--json")
	callstat.Finish(code)
	if code != 0 {
		t.Fatalf("read-text failed: code=%d raw=%s", code, raw)
	}

	afterInfo, err := os.Stat(hist)
	if err != nil {
		t.Fatal(err)
	}
	if !afterInfo.ModTime().Equal(beforeInfo.ModTime()) || afterInfo.Size() != beforeInfo.Size() {
		t.Fatalf("history.json changed on read: before=(%v,%d) after=(%v,%d)",
			beforeInfo.ModTime(), beforeInfo.Size(), afterInfo.ModTime(), afterInfo.Size())
	}
	pInfo, err := os.Stat(pending)
	if err != nil || pInfo.Size() == 0 {
		t.Fatalf("expected non-empty pending journal %s: info=%v err=%v", pending, pInfo, err)
	}

	files, _ := filepath.Glob(filepath.Join(statDir, "calls-*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("expected 1 callstat file, got %v", files)
	}
	var line callstat.Line
	if err := json.Unmarshal(mustReadFile(t, files[0]), &line); err != nil {
		t.Fatalf("parse callstat line: %v", err)
	}
	if st, ok := line.Stages["flush.state"]; ok {
		t.Fatalf("read-text recorded flush.state stage: %+v (all=%+v)", st, line.Stages)
	}
}

func TestHistoryDeferredVisibleImmediatelyInQueries(t *testing.T) {
	hist, _ := journalDir(t)
	probe := filepath.Join(t.TempDir(), "probe.txt")
	if err := os.WriteFile(probe, []byte("line one\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, raw, code := runDispatchWithHistory(t, "read-text", probe, "--json")
	if code != 0 {
		t.Fatalf("read-text failed: code=%d raw=%s", code, raw)
	}
	if _, err := os.Stat(hist); !os.IsNotExist(err) {
		t.Fatalf("expected history.json to stay deferred after read-text, stat err=%v", err)
	}

	ans, hraw, hcode := runJSONDispatch(t, "hist", "5", "--json")
	if hcode != 0 {
		t.Fatalf("hist --json failed: code=%d raw=%s", hcode, hraw)
	}
	entries, ok := ans.Data["entries"].([]interface{})
	if !ok || len(entries) != 1 {
		t.Fatalf("expected 1 entry in hist --json, got %#v", ans.Data["entries"])
	}
	entryMap, _ := entries[0].(map[string]interface{})
	if cmd, _ := entryMap["command"].(string); cmd != "read-text" {
		t.Fatalf("expected read-text in hist --json, got %q", cmd)
	}

	var showErr error
	text := captureStdout(t, func() { showErr = ShowLastHistory(5) })
	if showErr != nil {
		t.Fatalf("ShowLastHistory failed: %v", showErr)
	}
	if !strings.Contains(text, "read-text") {
		t.Fatalf("ShowLastHistory output missing read-text: %q", text)
	}
}

func TestHistoryDeferredUndoableFlushesImmediately(t *testing.T) {
	hist, pending := journalDir(t)
	if err := saveToHistory(journalEntry("read-text")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(hist); !os.IsNotExist(err) {
		t.Fatalf("non-undoable save touched history.json: err=%v", err)
	}

	undoEntry := journalEntry("delete")
	undoEntry.Undo = &outcomeUndo{Available: true, RunID: 42}
	if err := saveToHistory(undoEntry); err != nil {
		t.Fatal(err)
	}

	var got []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &got); err != nil {
		t.Fatalf("history.json unreadable immediately after undoable save: %v", err)
	}
	if len(got) != 2 || got[0].Command != "read-text" || got[1].Command != "delete" {
		t.Fatalf("unexpected history.json entries: %+v", got)
	}
	if got[1].Undo == nil || !got[1].Undo.Available || got[1].Undo.RunID != 42 {
		t.Fatalf("missing undo metadata in flushed entry: %+v", got[1].Undo)
	}
	if _, err := os.Stat(pending); !os.IsNotExist(err) {
		t.Fatalf("pending journal still exists after immediate undoable fold: err=%v", err)
	}
}

func TestHistoryDeferredCrashAfterAnswerLosesNoRecord(t *testing.T) {
	hist, pending := journalDir(t)
	probe := filepath.Join(t.TempDir(), "probe.txt")
	if err := os.WriteFile(probe, []byte("answered\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(filedoExe, "read-text", probe, "--json")
	cmd.Dir = t.TempDir()
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+filepath.Dir(hist))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("filedoExe read-text failed: %v\n%s", err, out)
	}

	if _, err := os.Stat(hist); !os.IsNotExist(err) {
		t.Fatalf("expected history.json absent before fold, stat err=%v", err)
	}
	if fi, err := os.Stat(pending); err != nil || fi.Size() == 0 {
		t.Fatalf("expected non-empty pending journal %s: info=%v err=%v", pending, fi, err)
	}
	merged, err := readMergedHistory(hist)
	if err != nil {
		t.Fatal(err)
	}
	if len(merged) != 1 || merged[0].Command != "read-text" {
		t.Fatalf("lost record after process exit: %+v", merged)
	}
	if err := foldPendingHistory(hist, nil, true); err != nil {
		t.Fatal(err)
	}
	var folded []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &folded); err != nil {
		t.Fatal(err)
	}
	if len(folded) != 1 || folded[0].Command != "read-text" {
		t.Fatalf("lost record after fold: %+v", folded)
	}
}

func TestHistoryDeferredOlderBuildInterleavedNoLoss(t *testing.T) {
	hist, _ := journalDir(t)
	base := []HistoryEntry{
		{Timestamp: time.Now().Add(-3 * time.Minute), Command: "old-initial", Success: true},
	}
	data, err := json.MarshalIndent(base, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := statedir.WriteFileAtomic(hist, data, 0o644); err != nil {
		t.Fatal(err)
	}

	// New build appends before the older build rewrites history.json directly.
	if _, err := appendPendingHistory(hist, journalEntry("new-before")); err != nil {
		t.Fatal(err)
	}

	// Older shipped build reads history.json, appends its own entry, and writes it back atomically.
	var oldHist []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &oldHist); err != nil {
		t.Fatal(err)
	}
	oldHist = append(oldHist, journalEntry("old-interleaved"))
	oldBytes, err := json.MarshalIndent(oldHist, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := statedir.WriteFileAtomic(hist, oldBytes, 0o644); err != nil {
		t.Fatal(err)
	}

	// New build appends after the older build's write, then folds.
	if _, err := appendPendingHistory(hist, journalEntry("new-after")); err != nil {
		t.Fatal(err)
	}
	if err := foldPendingHistory(hist, nil, true); err != nil {
		t.Fatal(err)
	}

	var final []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &final); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{
		"old-initial":     false,
		"new-before":      false,
		"old-interleaved": false,
		"new-after":       false,
	}
	for _, e := range final {
		if _, ok := want[e.Command]; ok {
			want[e.Command] = true
		}
	}
	if len(final) != len(want) {
		t.Fatalf("expected %d entries, got %d: %+v", len(want), len(final), final)
	}
	for name, seen := range want {
		if !seen {
			t.Fatalf("missing entry %q in final history: %+v", name, final)
		}
	}
}
