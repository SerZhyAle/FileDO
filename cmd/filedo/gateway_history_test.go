//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"
)

func TestGatewayHistoryWriterConcurrentCoalesceAndClose(t *testing.T) {
	hist, _ := journalDir(t)
	w := newGatewayHistoryWriter(gatewayHistoryOptions{
		HistoryFile:    hist,
		QueueCapacity:  64,
		CoalesceWindow: 15 * time.Millisecond,
	})

	const workers = 8
	const perWorker = 25
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				if err := w.Submit(journalEntry(fmt.Sprintf("w%d-%d", id, j))); err != nil {
					t.Errorf("Submit(%d-%d): %v", id, j, err)
				}
			}
		}(i)
	}
	wg.Wait()

	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	// Idempotent second Close.
	if err := w.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	// Submit after Close returns errGatewayHistoryClosed.
	if err := w.Submit(journalEntry("after-close")); !errors.Is(err, errGatewayHistoryClosed) {
		t.Fatalf("Submit after Close = %v, want errGatewayHistoryClosed", err)
	}

	raw, err := os.ReadFile(hist)
	if err != nil {
		t.Fatalf("history.json missing after Close: %v", err)
	}
	var entries []HistoryEntry
	if err := json.Unmarshal(raw, &entries); err != nil {
		t.Fatalf("unmarshal history.json: %v", err)
	}
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		seen[e.Command] = true
	}
	wantTotal := workers * perWorker
	if len(entries) != wantTotal || len(seen) != wantTotal {
		t.Fatalf("history entries = %d (distinct %d), want %d", len(entries), len(seen), wantTotal)
	}

	st := w.Stats()
	if st.Enqueued != uint64(wantTotal) || st.Written != uint64(wantTotal) || !st.Closed || st.Errors != 0 {
		t.Fatalf("unexpected history stats: %+v", st)
	}
	if st.Batches >= uint64(wantTotal) || st.CoalescedEntries == 0 || st.Folds == 0 {
		t.Fatalf("expected coalesced batches and folds: %+v", st)
	}
}

func TestGatewayHistoryWriterFlushAndUndoableSync(t *testing.T) {
	hist, _ := journalDir(t)
	w := newGatewayHistoryWriter(gatewayHistoryOptions{
		HistoryFile:   hist,
		QueueCapacity: 32,
	})
	t.Cleanup(func() { _ = w.Close() })

	if err := w.Submit(journalEntry("queued-1")); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(context.Background()); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	got, err := readMergedHistory(hist)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Command != "queued-1" {
		t.Fatalf("after Flush got %+v, want [queued-1]", got)
	}

	// Undoable entry must be synchronously folded into history.json before Submit returns.
	undoEntry := journalEntry("undo-move")
	undoEntry.Undo = &outcomeUndo{Available: true, RunID: 42}
	if err := w.Submit(undoEntry); err != nil {
		t.Fatalf("Submit undoable: %v", err)
	}
	raw, err := os.ReadFile(hist)
	if err != nil {
		t.Fatalf("history.json missing after undoable Submit: %v", err)
	}
	var persisted []HistoryEntry
	if err := json.Unmarshal(raw, &persisted); err != nil {
		t.Fatal(err)
	}
	if len(persisted) != 2 || persisted[1].Command != "undo-move" {
		t.Fatalf("persisted after undoable Submit = %+v, want [queued-1, undo-move]", persisted)
	}
	st := w.Stats()
	if st.Flushes < 1 || st.Folds < 2 {
		t.Fatalf("expected flushes >= 1 and folds >= 2, got %+v", st)
	}
}

func TestSaveToHistoryActiveWriterAndStandaloneFallback(t *testing.T) {
	hist, _ := journalDir(t)

	// Standalone path (no active writer) still works directly.
	prev := setActiveGatewayHistoryWriter(nil)
	t.Cleanup(func() { setActiveGatewayHistoryWriter(prev) })
	if err := saveToHistory(journalEntry("standalone")); err != nil {
		t.Fatalf("standalone saveToHistory: %v", err)
	}

	// Active writer intercepts saveToHistory.
	w := newGatewayHistoryWriter(gatewayHistoryOptions{HistoryFile: hist})
	setActiveGatewayHistoryWriter(w)
	if err := saveToHistory(journalEntry("via-writer")); err != nil {
		t.Fatalf("writer saveToHistory: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// After Close, saveToHistory falls back cleanly instead of failing.
	if err := saveToHistory(journalEntry("after-close-fallback")); err != nil {
		t.Fatalf("fallback saveToHistory: %v", err)
	}

	entries, err := readMergedHistory(hist)
	if err != nil {
		t.Fatal(err)
	}
	var cmds []string
	for _, e := range entries {
		cmds = append(cmds, e.Command)
	}
	if len(cmds) != 3 || cmds[0] != "standalone" || cmds[1] != "via-writer" || cmds[2] != "after-close-fallback" {
		t.Fatalf("got commands %v, want [standalone via-writer after-close-fallback]", cmds)
	}
}
