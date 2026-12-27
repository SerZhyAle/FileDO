package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestEventManager_Emission(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "filedo_events_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	eventsFile := filepath.Join(tempDir, "events.jsonl")

	em, err := InitEventManager(eventsFile)
	if err != nil {
		t.Fatalf("failed to init event manager: %v", err)
	}

	EmitRunEvent("test-1.0", "speed", "D:", []string{"D:", "speed", "100"})
	EmitStepEvent("write", "Writing test payload")
	EmitProgressEvent(5, 10, 500, 1000, 50.5, "Halfway done")
	EmitFindingEvent("defect", "Mismatch at sector 42", map[string]interface{}{"sector": 42})
	EmitNoteEvent("Redirected C: to TEMP")
	EmitResultEvent("Passed", map[string]interface{}{"speed": "120 MB/s"}, []string{}, []string{"report.log"})

	em.Close()

	// Read and verify JSON lines
	f, err := os.Open(eventsFile)
	if err != nil {
		t.Fatalf("failed to open events file: %v", err)
	}
	defer f.Close()

	var events []Event
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		var ev Event
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("failed to unmarshal JSON line '%s': %v", line, err)
		}
		events = append(events, ev)
	}

	if err := scanner.Err(); err != nil {
		t.Fatalf("scanner error: %v", err)
	}

	if len(events) != 6 {
		t.Fatalf("expected 6 events, got %d", len(events))
	}

	expectedKinds := []EventKind{
		EventKindRun,
		EventKindStep,
		EventKindProgress,
		EventKindFinding,
		EventKindNote,
		EventKindResult,
	}

	for i, expectedKind := range expectedKinds {
		if events[i].Kind != expectedKind {
			t.Errorf("event %d: expected kind %s, got %s", i, expectedKind, events[i].Kind)
		}
		if events[i].SchemaVersion != SchemaVersion {
			t.Errorf("event %d: expected schemaVersion %d, got %d", i, SchemaVersion, events[i].SchemaVersion)
		}
	}
}

// TestEventManager_FlushOnlyResultAndErrors: progress and info findings cause
// no flush, an error finding and the result each cause one, and Close adds
// none (FILEDO-1693, CLI-EVENT-STREAM rule 3).
func TestEventManager_FlushOnlyResultAndErrors(t *testing.T) {
	var flushes int
	saved := eventFlush
	eventFlush = func(name string, f interface{ Sync() error }) error {
		flushes++
		return nil
	}
	defer func() { eventFlush = saved }()

	em, err := InitEventManager(filepath.Join(t.TempDir(), "events.jsonl"))
	if err != nil {
		t.Fatalf("failed to init event manager: %v", err)
	}

	const n = 50
	for i := 0; i < n; i++ {
		EmitProgressEvent(int64(i), n, 0, 0, 0, "working")
		EmitFindingEvent("info", "match", map[string]interface{}{"line": i})
	}
	if flushes != 0 {
		t.Fatalf("%d progress and info events caused %d flushes, want 0", 2*n, flushes)
	}

	EmitFindingEvent("error", "could not read", nil)
	if flushes != 1 {
		t.Fatalf("error finding caused %d flushes, want 1", flushes)
	}

	EmitResultEvent("Failed", nil, nil, nil)
	if flushes != 2 {
		t.Fatalf("result event brought the flush count to %d, want 2", flushes)
	}

	em.Close()
	if flushes != 2 {
		t.Fatalf("Close caused a flush: count %d, want 2", flushes)
	}
}

func TestInterruptHandler_StopFile(t *testing.T) {
	tempDir, err := os.MkdirTemp("", "filedo_stop_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer os.RemoveAll(tempDir)

	stopFile := filepath.Join(tempDir, "test.stop")

	ih := NewInterruptHandler()
	ih.WatchStopFile(stopFile)

	// The context is cancelled before the cleanups run (T1), so the test waits
	// for both rather than reading the cleanup's mark the instant the context
	// is done.
	var cleanedFlag atomic.Bool
	ih.AddCleanup(func() {
		cleanedFlag.Store(true)
	})

	if ih.IsCancelled() {
		t.Fatal("handler should not be cancelled before stop file is created")
	}

	// Create stop file
	if err := os.WriteFile(stopFile, []byte("stop"), 0644); err != nil {
		t.Fatalf("failed to write stop file: %v", err)
	}

	// Rule 15 promises detection within 250 ms. Leave a small scheduler margin
	// while still making a regression from the 100 ms poll visible quickly.
	deadline := time.Now().Add(250 * time.Millisecond)
	for time.Now().Before(deadline) {
		if ih.IsCancelled() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}

	if !ih.IsCancelled() {
		t.Fatal("handler failed to cancel within deadline after stop file was created")
	}

	cleanupDeadline := time.Now().Add(time.Second)
	for !cleanedFlag.Load() && time.Now().Before(cleanupDeadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !cleanedFlag.Load() {
		t.Fatal("cleanup function was not invoked on stop")
	}
}

// TestEventSample_V1 is rung 1 of the CLI-EVENT-STREAM conformance ladder.
// The committed stream is generated, never edited: set FILEDO_WRITE_EVENT_SAMPLE=1
// to refresh it after deliberately changing the schema.
func TestEventSample_V1(t *testing.T) {
	checkOrWriteEventVector(t, "sample-v1.jsonl", generatedEventSample)
}

// TestBackupRetentionVector_V1 generates and verifies the CLI-EVENT-STREAM 0.18
// rung-1 vector for backup dated retention (`keep-days` + `keep-monthly`).
func TestBackupRetentionVector_V1(t *testing.T) {
	checkOrWriteEventVector(t, "backup-retention-v1.jsonl", generatedBackupRetentionSample)
}

func checkOrWriteEventVector(t *testing.T, name string, build func(t *testing.T) []byte) {
	t.Helper()
	path := filepath.Join("testdata", "events", name)
	got := build(t)
	if os.Getenv("FILEDO_WRITE_EVENT_SAMPLE") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read generated sample: %v", err)
	}
	if !bytes.Equal(want, got) {
		t.Fatalf("%s differs from the producer-generated stream; rerun with FILEDO_WRITE_EVENT_SAMPLE=1", path)
	}

	// Opt-in, as FDSEC_CATALOG_VECTORS and FDD_CATALOG_VECTORS are for their formats: point
	// CLI_EVENT_STREAM_CATALOG_VECTORS at the catalog's cli-event-stream/vectors folder and the fixture
	// must also be that folder's sample byte for byte. Nothing but this test reads the catalog, and only
	// when asked; the product never does.
	if catDir := os.Getenv("CLI_EVENT_STREAM_CATALOG_VECTORS"); catDir != "" {
		cat, err := os.ReadFile(filepath.Join(catDir, name))
		if err != nil {
			t.Fatalf("read the catalog's %s: %v", name, err)
		}
		if !bytes.Equal(want, cat) {
			t.Fatalf("the catalog's %s differs from %s", name, path)
		}
	}
}

func generatedEventSample(t *testing.T) []byte {
	return runDeterministicSample(t, "sample", "C:\\sample", []string{"sample", "p:masked"},
		"write", "Writing a deterministic sample",
		map[string]interface{}{"files": 3, "bytes": 1024, "archiveBytes": 512, "generation": 1, "retiredGeneration": 0, "keepCount": 3},
	)
}

func generatedBackupRetentionSample(t *testing.T) []byte {
	return runDeterministicSample(t, "backup", "D:\\X", []string{"backup", "D:\\X", "to", "E:\\Bak", "stem", "X", "keep-days", "7", "keep-monthly", "y"},
		"verify", "Reading the new backup back before older ones are retired",
		map[string]interface{}{"files": 42, "bytes": 1048576, "archiveBytes": 524288, "retiredCount": 2, "keptCount": 10, "keepDays": 7, "monthlyKept": 3},
	)
}

func runDeterministicSample(t *testing.T, command, target string, args []string, stepName, stepDesc string, numbers map[string]interface{}) []byte {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "sample.jsonl")
	oldManager, oldNow := globalEventManager, eventNow
	em, err := InitEventManager(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		globalEventManager = oldManager
		eventNow = oldNow
	}()
	now := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	eventNow = func() time.Time {
		v := now
		now = now.Add(time.Millisecond)
		return v
	}

	EmitRunEvent("2609241200", command, target, args)
	EmitStepEvent(stepName, stepDesc)
	EmitProgressEvent(1, 2, 512, 1024, 256.5, "Halfway done")
	EmitFindingEvent("example", "An example finding", map[string]interface{}{"index": 1})
	EmitNoteEvent("An example note")
	EmitResultEvent("Done", numbers, nil, nil)
	em.Close()

	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
