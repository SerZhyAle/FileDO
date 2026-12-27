package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A state file held by another program is unknown, not empty (FILEDO-1183).
func TestHistoryBusyFileKeepsEveryLine(t *testing.T) {
	isolateRunCards(t)
	save := func(command string) error {
		return saveToHistory(HistoryEntry{Timestamp: time.Now(), Command: command, Undo: &outcomeUndo{Available: true, RunID: 1}})
	}
	for _, c := range []string{"one", "two"} {
		if err := save(c); err != nil {
			t.Fatal(err)
		}
	}
	path, err := historyFilePath()
	if err != nil {
		t.Fatal(err)
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	hold := func() windows.Handle {
		h, err := windows.CreateFile(p, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}

	h, freed := hold(), make(chan struct{})
	go func() { time.Sleep(150 * time.Millisecond); windows.CloseHandle(h); close(freed) }()
	if err := save("three"); err != nil {
		t.Fatal(err)
	}
	<-freed
	h = hold() // longer than the wait: said, not written over
	err = save("four")
	windows.CloseHandle(h)
	if err == nil {
		t.Fatal("a history that could not be read was taken for an empty one")
	}
	if h := readTestHistory(t); len(h) != 3 || h[0].Command != "one" || h[2].Command != "three" {
		t.Fatalf("history after busy moments: %+v", h)
	}
}

func TestHistoryLimitsUnknownDropNothing(t *testing.T) {
	dir := isolateRunCards(t)
	if err := os.WriteFile(filepath.Join(dir, "cli-settings.json"), []byte(`{"historyLimit": 12`), 0o600); err != nil {
		t.Fatal(err)
	}
	if n := historyLimit(); n != historyLimitMax {
		t.Fatalf("limit from settings that do not parse: %d, want %d", n, historyLimitMax)
	}
	if p := loadUndoRetentionPolicy(); p.MaxRuns != undoMaxRunsMax {
		t.Fatalf("undo limits from settings that do not parse: %+v", p)
	}
}
