//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

func journalDir(t *testing.T) (hist, pending string) {
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	t.Setenv("FILEDO_HISTORY_LIMIT", "1000")
	return filepath.Join(dir, "history.json"), filepath.Join(dir, historyPendingName)
}

func journalEntry(cmd string) HistoryEntry {
	return HistoryEntry{Timestamp: time.Now(), Command: cmd}
}

func journalAppend(t *testing.T, hist string, cmds ...string) {
	t.Helper()
	for _, c := range cmds {
		if _, err := appendPendingHistory(hist, journalEntry(c)); err != nil {
			t.Fatal(err)
		}
	}
}

func journalCommands(t *testing.T, hist string) string {
	t.Helper()
	h, err := readMergedHistory(hist)
	if err != nil {
		t.Fatal(err)
	}
	var s []string
	for _, e := range h {
		s = append(s, e.Command)
	}
	return strings.Join(s, ",")
}

func journalBackdate(t *testing.T, path string) {
	t.Helper()
	h, _, err := openHistoryJournal(path, windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ, windows.OPEN_EXISTING)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	old := windows.NsecToFiletime(time.Now().Add(-time.Minute).UnixNano())
	if err := windows.SetFileTime(h, &old, nil, nil); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryAppendManyMatchesRewrite(t *testing.T) {
	for _, c := range []struct{ have, add, limit int }{{1, 3, 10}, {9, 3, 10}, {10, 10, 10}, {4, 12, 10}, {3, 2, 2}, {5, 0, 10}} {
		var add []HistoryEntry
		for i := range c.add {
			add = append(add, historyAppendEntry(c.have+i))
		}
		out, ok, err := appendManyToHistoryBytes(historyAppendText(t, 0, c.have), add, c.limit)
		if err != nil || !ok {
			t.Fatalf("%+v: ok=%v err=%v", c, ok, err)
		}
		if want := historyAppendText(t, max(0, c.have+c.add-c.limit), c.have+c.add); !bytes.Equal(out, want) {
			t.Fatalf("%+v:\n%s\nwant:\n%s", c, out, want)
		}
	}
}

func TestHistoryJournalDue(t *testing.T) {
	hist, pending := journalDir(t)
	for i := range 2 {
		due, err := appendPendingHistory(hist, journalEntry("a"))
		if err != nil || due {
			t.Fatalf("append %d: due=%v err=%v", i, due, err)
		}
	}
	journalBackdate(t, pending)
	if due, err := appendPendingHistory(hist, journalEntry("a")); err != nil || !due {
		t.Fatalf("old journal: due=%v err=%v", due, err)
	}
	// A name reused at once must not inherit the old creation time.
	if err := os.Rename(pending, pending+".gone"); err != nil {
		t.Fatal(err)
	}
	journalAppend(t, hist, "a")
	if due, err := appendPendingHistory(hist, journalEntry("a")); err != nil || due {
		t.Fatalf("new journal: due=%v err=%v", due, err)
	}
	big := journalEntry(strings.Repeat("x", historyFoldMaxBytes))
	if due, err := appendPendingHistory(hist, big); err != nil || !due {
		t.Fatalf("big journal: due=%v err=%v", due, err)
	}
}

func TestHistoryJournalConcurrent(t *testing.T) {
	hist, _ := journalDir(t)
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := range 25 {
				if _, err := appendPendingHistory(hist, journalEntry(fmt.Sprintf("%d-%d", i, j))); err != nil {
					t.Error(err)
				}
				if j%10 == 5 {
					if err := foldPendingHistory(hist, nil, true); err != nil {
						t.Error(err)
					}
				}
			}
		}()
	}
	wg.Wait()
	if err := foldPendingHistory(hist, nil, true); err != nil {
		t.Fatal(err)
	}
	var h []HistoryEntry
	if err := json.Unmarshal(mustReadFile(t, hist), &h); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, e := range h {
		seen[e.Command] = true
	}
	if len(h) != 100 || len(seen) != 100 {
		t.Fatalf("entries=%d distinct=%d, want 100", len(h), len(seen))
	}
}

func TestHistoryFoldNotDue(t *testing.T) {
	hist, pending := journalDir(t)
	journalAppend(t, hist, "a")
	if err := foldPendingHistory(hist, nil, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending); err != nil {
		t.Fatalf("a young journal was drained: %v", err)
	}
	extra := journalEntry("b")
	if err := foldPendingHistory(hist, &extra, true); err != nil {
		t.Fatal(err)
	}
	if got := journalCommands(t, hist); got != "a,b" {
		t.Fatalf("got %s", got)
	}
}

// A fold that died before or after writing history.json loses and repeats nothing.
func TestHistoryFoldRecovers(t *testing.T) {
	hist, pending := journalDir(t)
	journalAppend(t, hist, "a")
	if err := drainPendingHistory(pending); err != nil {
		t.Fatal(err)
	}
	folds, _ := historyFoldFiles(filepath.Dir(hist))
	if len(folds) != 1 {
		t.Fatalf("folds=%v", folds)
	}
	left := filepath.Join(filepath.Dir(hist), folds[0])
	lines := mustReadFile(t, left)
	journalAppend(t, hist, "b")
	if got := journalCommands(t, hist); got != "a,b" {
		t.Fatalf("before the fold: %s", got)
	}
	if err := foldPendingHistory(hist, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, lines, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := journalCommands(t, hist); got != "a,b" {
		t.Fatalf("reading beside a folded leftover: %s", got)
	}
	if err := foldPendingHistory(hist, nil, false); err != nil {
		t.Fatal(err)
	}
	if got := journalCommands(t, hist); got != "a,b" {
		t.Fatalf("after folding the leftover: %s", got)
	}
}

// An older build writes history.json itself between two journal lines.
func TestHistoryFoldBesideOlderBuild(t *testing.T) {
	hist, _ := journalDir(t)
	t.Chdir(t.TempDir())
	journalAppend(t, hist, "new")
	if err := writeFoldedHistory(hist, nil, []HistoryEntry{journalEntry("old")}); err != nil {
		t.Fatal(err)
	}
	if err := foldPendingHistory(hist, nil, true); err != nil {
		t.Fatal(err)
	}
	if got := journalCommands(t, hist); got != "old,new" {
		t.Fatalf("got %s", got)
	}
}

func TestHistoryFoldCorruptHistory(t *testing.T) {
	hist, _ := journalDir(t)
	if err := os.WriteFile(hist, []byte(`[{"command":`), 0o644); err != nil {
		t.Fatal(err)
	}
	journalAppend(t, hist, "a")
	if err := foldPendingHistory(hist, nil, true); err != nil {
		t.Fatal(err)
	}
	if kept, _ := filepath.Glob(hist + ".corrupt-*"); len(kept) != 1 {
		t.Fatalf("kept=%v", kept)
	}
	if got := journalCommands(t, hist); got != "a" {
		t.Fatalf("got %s", got)
	}
}

// A held history.json is not folded over (this one waits the 2 s of statedir).
func TestHistoryFoldBusyHistory(t *testing.T) {
	hist, _ := journalDir(t)
	if err := os.WriteFile(hist, historyAppendText(t, 0, 1), 0o644); err != nil {
		t.Fatal(err)
	}
	journalAppend(t, hist, "a")
	h, _, err := openHistoryJournal(hist, windows.GENERIC_READ, 0, windows.OPEN_EXISTING)
	if err != nil {
		t.Fatal(err)
	}
	ferr := foldPendingHistory(hist, nil, true)
	windows.CloseHandle(h)
	if ferr == nil {
		t.Fatal("a busy history.json was folded over")
	}
	if folds, _ := historyFoldFiles(filepath.Dir(hist)); len(folds) != 1 {
		t.Fatalf("folds=%v", folds)
	}
	if got := journalCommands(t, hist); got != "file,a" {
		t.Fatalf("got %s", got)
	}
}

func TestReadMergedHistory(t *testing.T) {
	hist, pending := journalDir(t)
	if got := journalCommands(t, hist); got != "" {
		t.Fatalf("empty state: %s", got)
	}
	// A cut line, a blank one, a line glued to a cut one and a cut tail.
	text := "{\"timestamp\":\"2026\n\n{\"timest{\"timestamp\":\"2026-01-02T03:04:05Z\",\"command\":\"glued\"}\n{\"timestamp\":"
	if err := os.WriteFile(pending, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	before := historyAppendText(t, 0, 12)
	if err := os.WriteFile(hist, before, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FILEDO_HISTORY_LIMIT", "10")
	h, err := readMergedHistory(hist)
	if err != nil || len(h) != 10 || h[9].Command != "glued" {
		t.Fatalf("n=%d err=%v", len(h), err)
	}
	if !bytes.Equal(mustReadFile(t, hist), before) {
		t.Fatal("the reader rewrote history.json")
	}
}
