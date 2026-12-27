package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

// Inspect both physical files for leaks, including bytes the merged reader skips.
func rawTestHistory(t *testing.T, dir string) []byte {
	t.Helper()
	var raw []byte
	for _, name := range []string{"history.json", historyPendingName} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		raw = append(raw, data...)
		raw = append(raw, '\n')
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		t.Fatal("no history was recorded")
	}
	return raw
}

func clearTestHistory(t *testing.T, dir string) {
	t.Helper()
	for _, name := range []string{"history.json", historyPendingName} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
	}
}

func TestHistorySaveFoldsDueJournal(t *testing.T) {
	hist, pending := journalDir(t)
	first := journalEntry("first")
	first.Timestamp = first.Timestamp.Add(-2 * historyFoldInterval)
	if err := saveToHistory(first); err != nil {
		t.Fatal(err)
	}
	journalBackdate(t, pending)
	if err := saveToHistory(journalEntry("second")); err != nil {
		t.Fatal(err)
	}
	var entries []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 2 || entries[0].Command != "first" || entries[1].Command != "second" {
		t.Fatalf("due fold: %+v", entries)
	}
}

func TestHistoryDeferredUntilUndo(t *testing.T) {
	dir := isolateRunCards(t)
	for _, undo := range []*outcomeUndo{nil, {Available: true}, {RunID: 1}} {
		if err := saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: "list", Undo: undo}); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "history.json")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("ordinary saves touched history.json: %v", err)
	}
	if len(readTestHistory(t)) != 3 {
		t.Fatal("pending entries are missing")
	}
	entry := HistoryEntry{Timestamp: time.Now(), Command: "copy", Undo: &outcomeUndo{Available: true, RunID: 42}}
	if err := saveToHistory(entry); err != nil {
		t.Fatal(err)
	}
	var entries []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, path), &entries); err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 || entries[3].Undo == nil || entries[3].Undo.RunID != 42 {
		t.Fatalf("immediate history: %+v", entries)
	}
	if _, err := os.Stat(filepath.Join(dir, historyPendingName)); !os.IsNotExist(err) {
		t.Fatalf("pending journal after forced fold: %v", err)
	}
}

// TestHistoryCorruptFileIsPreserved is CLI-16: a history.json that does not
// parse is set aside, never overwritten by the next run's single entry.
func TestHistoryCorruptFileIsPreserved(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	wd, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	hist := filepath.Join(dir, "history.json")
	corrupt := []byte(`[{"timestamp":"2026-09-25T10:00:00Z","command":"device"`)
	if err := os.WriteFile(hist, corrupt, 0o644); err != nil {
		t.Fatal(err)
	}

	if err := saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: "folder"}); err != nil {
		t.Fatalf("saveToHistory: %v", err)
	}

	if err := foldPendingHistory(hist, nil, true); err != nil {
		t.Fatal(err)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "history.json.corrupt-*"))
	if len(matches) != 1 {
		t.Fatalf("want exactly one history.json.corrupt-* file, got %v", matches)
	}
	kept, _ := os.ReadFile(matches[0])
	if string(kept) != string(corrupt) {
		t.Fatalf("the corrupt file was altered:\n%s", kept)
	}
	var entries []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &entries); err != nil || len(entries) != 1 {
		t.Fatalf("the new history.json must hold the one new entry: n=%d err=%v", len(entries), err)
	}
}

// TestHistoryConcurrentWriters: two writers never lose each other's entries.
func TestHistoryConcurrentWriters(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	// An empty cwd, so no legacy history.json is imported into the count.
	wd, _ := os.Getwd()
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)
	const n = 20
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: "c", Target: strings.Repeat("x", i)}); err != nil {
				t.Errorf("saveToHistory: %v", err)
			}
		}(i)
	}
	wg.Wait()
	entries := readTestHistory(t)
	if len(entries) != n {
		t.Fatalf("history holds %d entries after %d concurrent writes", len(entries), n)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "history.json.*")); len(left) != 0 {
		t.Fatalf("temporary or lock files left behind: %v", left)
	}
}

// TestHistoryImportsLegacyFileOnce: the first run after the move copies the
// old cwd history into the state root and leaves the old file alone when opted in.
func TestHistoryImportsLegacyFileOnce(t *testing.T) {
	stateDir := t.TempDir()
	cwd := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	t.Setenv(statedir.EnvLegacy, "1")
	legacy := `[{"timestamp":"2026-01-01T00:00:00Z","command":"old","target":"","operation":"","fullCommand":"","parameters":null,"results":null,"duration":"","success":true}]`
	if err := os.WriteFile(filepath.Join(cwd, "history.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)

	if err := saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: "new"}); err != nil {
		t.Fatal(err)
	}
	entries := readTestHistory(t)
	if len(entries) != 2 || entries[0].Command != "old" || entries[1].Command != "new" {
		t.Fatalf("want the imported entry then the new one, got %+v", entries)
	}
	if got := string(mustReadFile(t, filepath.Join(cwd, "history.json"))); got != legacy {
		t.Fatal("the legacy history.json must be left untouched")
	}
}

// TestHistoryOverrideDirDoesNotImportLegacy: an overridden state root does not
// import legacy files from cwd and prints no note.
func TestHistoryOverrideDirDoesNotImportLegacy(t *testing.T) {
	stateDir := t.TempDir()
	cwd := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	legacy := `[{"timestamp":"2026-01-01T00:00:00Z","command":"old","target":"","operation":"","fullCommand":"","parameters":null,"results":null,"duration":"","success":true}]`
	if err := os.WriteFile(filepath.Join(cwd, "history.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	wd, _ := os.Getwd()
	if err := os.Chdir(cwd); err != nil {
		t.Fatal(err)
	}
	defer os.Chdir(wd)

	if err := saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: "new"}); err != nil {
		t.Fatal(err)
	}
	entries := readTestHistory(t)
	if len(entries) != 1 || entries[0].Command != "new" {
		t.Fatalf("want only the new entry, got %+v", entries)
	}
	if got := string(mustReadFile(t, filepath.Join(cwd, "history.json"))); got != legacy {
		t.Fatal("the legacy history.json must be left untouched")
	}
}

// TestHelpWritesNoHistory is CLI-31: help, the history listing and a bare
// start leave no history.json anywhere.
func TestHelpWritesNoHistory(t *testing.T) {
	for _, args := range [][]string{{"help"}, {"?"}, {"hist"}} {
		wd := t.TempDir()
		out, _ := run(t, wd, args...)
		if exists(filepath.Join(wd, "history.json")) || exists(filepath.Join(wd, historyPendingName)) {
			t.Errorf("filedo %v wrote history.json:\n%s", args, out)
		}
	}
}

func mustReadFile(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestHistoryCanonicalCommandTargetKindAndOutcome(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	hl1 := NewHistoryLogger([]string{"folder", `D:\Work`, "copy", `D:\Out`})
	hl1.SetTargetKind("folder")
	hl1.SetCommand("copy", `D:\Work`, "copy")
	hl1.SetOutcome("copy", "Done", 0, "", "")
	hl1.Finish()

	hl2 := NewHistoryLogger([]string{"missing-item", "info"})
	hl2.SetTargetKind("missing")
	hl2.SetCommand("info", "missing-item", "info")
	hl2.SetOutcome("info", "Not proven", 11, "target-missing", `target "missing-item" does not exist`)
	hl2.Finish()

	entries := readTestHistory(t)
	if len(entries) != 2 {
		t.Fatalf("entries len=%d, want 2: %+v", len(entries), entries)
	}
	if entries[0].Command != "copy" || entries[0].TargetKind != "folder" || entries[0].ExitCode != 0 || entries[0].Verdict != "Done" || !entries[0].Success {
		t.Errorf("entry 0 unexpected: %+v", entries[0])
	}
	if entries[1].Command != "info" || entries[1].ExitCode != 11 || entries[1].Verdict != "Not proven" || entries[1].Reason != "target-missing" || entries[1].Success {
		t.Errorf("entry 1 unexpected: %+v", entries[1])
	}

	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	histErr := ShowLastHistory(5)
	_ = w.Close()
	os.Stdout = origOut
	outBytes, _ := io.ReadAll(r)
	_ = r.Close()
	if histErr != nil {
		t.Fatalf("ShowLastHistory: %v", histErr)
	}
	out := string(outBytes)
	if !strings.Contains(out, "exit 11") || !strings.Contains(out, "Not proven") || !strings.Contains(out, "target-missing") {
		t.Errorf("ShowLastHistory missing unified outcome details:\n%s", out)
	}
}

func TestHistoryUnifiedOutcomeFeed(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	resetRunOutcome()
	defer resetRunOutcome()

	var jsonBuf bytes.Buffer
	origJSONMode := jsonOutputMode
	origJSONOut := jsonAnswerOut
	jsonOutputMode = true
	jsonAnswerOut = &jsonBuf
	defer func() {
		jsonOutputMode = origJSONMode
		jsonAnswerOut = origJSONOut
	}()

	hl := NewHistoryLogger([]string{"filedo", "delete", `D:\Work\tmp.txt`, "--json"})
	hl.SetCommand("delete", `D:\Work\tmp.txt`, "delete")
	activeHistoryLogger = hl

	beginRun(runActs, "delete", `D:\Work\tmp.txt`, []string{"delete", `D:\Work\tmp.txt`})
	runNumber("deletedFiles", 3)
	runNumber("deletedBytes", int64(4096))
	runArtifact("manifest", `D:\Work\manifest.txt`)
	runUndo(true, "recycle-bin", 42)
	runDetailFile(`D:\Work\details.json`)
	runSummary("Deleted 3 files (4.0 KB)")
	finishRun()
	hl.Finish()

	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(jsonBuf.Bytes()), &ans); err != nil {
		t.Fatalf("unmarshal machineAnswer: %v\nraw: %s", err, jsonBuf.String())
	}

	entries := readTestHistory(t)
	if len(entries) != 1 {
		t.Fatalf("entries len=%d, want 1", len(entries))
	}
	e := entries[0]
	if e.ElapsedMs != ans.ElapsedMs {
		t.Errorf("history elapsedMs=%d != json elapsedMs=%d", e.ElapsedMs, ans.ElapsedMs)
	}
	if e.Duration == "0s" || e.Duration == "" {
		t.Errorf("history duration=%q must not truncate sub-second run to 0s", e.Duration)
	}
	if got, ok := resultInt64(e.Results, "deletedFiles"); !ok || got != 3 {
		t.Errorf("history results.deletedFiles=%v, want 3", e.Results["deletedFiles"])
	}
	if e.Artifacts["manifest"] != `D:\Work\manifest.txt` {
		t.Errorf("history artifacts=%+v, want manifest path", e.Artifacts)
	}
	if e.Undo == nil || !e.Undo.Available || e.Undo.RunID != 42 || e.Undo.Command != "filedo undo 42" {
		t.Errorf("history undo=%+v, want runId 42", e.Undo)
	}
	if e.DetailFile != `D:\Work\details.json` || ans.DetailFile != `D:\Work\details.json` {
		t.Errorf("detailFile mismatch: history=%q json=%q", e.DetailFile, ans.DetailFile)
	}
	if e.ResultSummary != "Deleted 3 files (4.0 KB)" {
		t.Errorf("resultSummary=%q", e.ResultSummary)
	}

	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	histErr := ShowLastHistory(5)
	_ = w.Close()
	os.Stdout = origOut
	outBytes, _ := io.ReadAll(r)
	_ = r.Close()
	if histErr != nil {
		t.Fatalf("ShowLastHistory: %v", histErr)
	}
	out := string(outBytes)
	for _, want := range []string{"Deleted 3 files (4.0 KB)", "Artifacts: manifest=D:\\Work\\manifest.txt", "Undo: #42 (filedo undo 42)", "Detail file: D:\\Work\\details.json"} {
		if !strings.Contains(out, want) {
			t.Errorf("ShowLastHistory missing %q:\n%s", want, out)
		}
	}
}

func TestHistoryLegacyEntriesRemainReadable(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	legacy := `[{"timestamp":"2026-01-01T00:00:00Z","command":"sizes","target":"D:\\Old","operation":"sizes","fullCommand":"filedo sizes D:\\Old","parameters":{},"results":{},"duration":"0s","success":true}]`
	if err := os.WriteFile(filepath.Join(stateDir, "history.json"), []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}

	resetRunOutcome()
	defer resetRunOutcome()

	hl := NewHistoryLogger([]string{"filedo", "sizes", `D:\New`})
	hl.SetCommand("sizes", `D:\New`, "sizes")
	activeHistoryLogger = hl
	beginRun(runActs, "sizes", `D:\New`, []string{"sizes", `D:\New`})
	runNumber("totalFiles", 5)
	runNumber("totalBytes", int64(2048))
	finishRun()
	hl.Finish()

	resetRunOutcome()
	beginRun(runActs, "hist", "", []string{"hist", "5"})
	if err := handleHistoryCommandJSON([]string{"hist", "5"}); err != nil {
		t.Fatalf("handleHistoryCommandJSON: %v", err)
	}
	entries, ok := currentRun.data["entries"].([]HistoryEntry)
	if !ok || len(entries) != 2 {
		t.Fatalf("entries=%T len=%d, want 2 HistoryEntry items", currentRun.data["entries"], len(entries))
	}
	if entries[0].ElapsedMs != 0 || entries[0].Undo != nil || len(entries[0].Artifacts) != 0 {
		t.Errorf("legacy entry unexpectedly altered: %+v", entries[0])
	}
	if got, ok := resultInt64(entries[1].Results, "totalFiles"); !ok || got != 5 {
		t.Errorf("new entry missing totalFiles: %+v", entries[1].Results)
	}
	if entries[1].ResultSummary == "" {
		t.Errorf("new entry expected auto-generated summary from unified numbers")
	}
}

func TestHistoryPrivacyScreeningAndErrorPreservation(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	resetRunOutcome()
	defer resetRunOutcome()

	var jsonBuf bytes.Buffer
	origJSONMode := jsonOutputMode
	origJSONOut := jsonAnswerOut
	jsonOutputMode = true
	jsonAnswerOut = &jsonBuf
	defer func() {
		jsonOutputMode = origJSONMode
		jsonAnswerOut = origJSONOut
	}()

	args := []string{"filedo", `C:\vault\blob.fd-sec`, "unsecure", "p:TopSecret123"}
	rememberCredentialValues(args[1:])
	hl := NewHistoryLogger(args)
	hl.SetCommand("unsecure", `C:\vault\blob.fd-sec`, "unsecure")
	activeHistoryLogger = hl

	beginRun(runActs, "unsecure", `C:\vault\blob.fd-sec`, args[1:])
	runArtifactWithHistory("restored", `C:\vault\sealed-payroll.xlsx`, `C:\vault`)
	runSummary("unsecure p:TopSecret123 done")
	finishRun()
	hl.Finish()

	rawHist := string(rawTestHistory(t, stateDir))
	if strings.Contains(rawHist, "TopSecret123") {
		t.Fatalf("password leaked into history.json:\n%s", rawHist)
	}
	if strings.Contains(rawHist, "sealed-payroll.xlsx") {
		t.Fatalf("sealed filename leaked into history.json:\n%s", rawHist)
	}

	var ans machineAnswer
	if err := json.Unmarshal(bytes.TrimSpace(jsonBuf.Bytes()), &ans); err != nil {
		t.Fatalf("unmarshal machineAnswer: %v", err)
	}
	if ans.Artifacts["restored"] != `C:\vault\sealed-payroll.xlsx` {
		t.Errorf("live --json answer should keep full restored path, got %+v", ans.Artifacts)
	}

	entries := readTestHistory(t)
	if len(entries) != 1 {
		t.Fatalf("want one history entry, got %d", len(entries))
	}
	if entries[0].Artifacts["restored"] != `C:\vault` {
		t.Errorf("history artifact should store parent dir only, got %+v", entries[0].Artifacts)
	}
}

func TestHistoryBatchLineIsolation(t *testing.T) {
	resetRunOutcome()
	defer resetRunOutcome()

	beginRun(runActs, "from", "batch.lst", []string{"from", "batch.lst"})

	beginHistoryLine()
	runNumber("copiedFiles", 2)
	runArtifact("destination", `D:\Out1`)
	runUndo(true, "recycle-bin", 7)
	runDetailFile(`D:\Out1\detail.json`)
	runSummary("line 1")
	snap1 := finishHistoryLine()

	beginHistoryLine()
	runNumber("hashedFiles", 4)
	runArtifact("manifest", `D:\Out2\sha256.txt`)
	snap2 := finishHistoryLine()

	if snap1.numbers["copiedFiles"] != 2 || snap1.undo == nil || snap1.undo.RunID != 7 {
		t.Errorf("snap1 unexpected: %+v", snap1)
	}
	if _, leaked := snap2.numbers["copiedFiles"]; leaked {
		t.Errorf("snap2 inherited line 1 numbers: %+v", snap2.numbers)
	}
	if snap2.undo != nil || snap2.detailFile != "" || snap2.summary != "" {
		t.Errorf("snap2 inherited line 1 metadata: %+v", snap2)
	}
	if snap2.artifacts["manifest"] != `D:\Out2\sha256.txt` || snap2.artifacts["destination"] != "" {
		t.Errorf("snap2 artifacts unexpected: %+v", snap2.artifacts)
	}
}

func TestShowLastHistoryOrigin(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)

	entries := []HistoryEntry{
		{
			Timestamp:   time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC),
			Command:     "sizes",
			Target:      `D:\Legacy`,
			Operation:   "sizes",
			FullCommand: `filedo sizes D:\Legacy`,
			Duration:    "1s",
			Success:     true,
		},
		{
			Timestamp:   time.Date(2026, 12, 23, 10, 5, 0, 0, time.UTC),
			Command:     "copy",
			Target:      `D:\Src`,
			Operation:   "copy",
			FullCommand: `filedo copy D:\Src D:\Dst`,
			Duration:    "2s",
			Success:     true,
			Origin:      "owner",
		},
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, "history.json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	origOut := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = w
	histErr := ShowLastHistory(5)
	_ = w.Close()
	os.Stdout = origOut
	outBytes, _ := io.ReadAll(r)
	_ = r.Close()
	if histErr != nil {
		t.Fatalf("ShowLastHistory: %v", histErr)
	}
	out := string(outBytes)
	if !strings.Contains(out, "    Origin: owner\n") {
		t.Errorf("ShowLastHistory missing origin line:\n%s", out)
	}
	if strings.Count(out, "Origin:") != 1 {
		t.Errorf("ShowLastHistory expected exactly 1 Origin line (legacy entry omitted):\n%s", out)
	}
}
