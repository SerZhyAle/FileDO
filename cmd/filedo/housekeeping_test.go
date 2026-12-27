//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func TestHousekeepingTakesTurns(t *testing.T) {
	dir := t.TempDir()
	state := func() (string, error) { return dir, nil }
	now := time.Now()
	full := housekeepingPlan{sweepReveals: true, reconcileUndoFull: true, reconcileCards: true, sweepLists: true}
	writeRest := housekeepingPlan{sweepReveals: true, reconcileUndoActive: true}
	for _, c := range []struct {
		what string
		args []string
		at   time.Duration
		want housekeepingPlan
	}{
		{"the first start", []string{"list", "x"}, 0, full},
		{"a reading command soon after it", []string{"read-text", "x"}, 3 * time.Second, housekeepingPlan{}},
		{"a write command soon after it", []string{"write-text", "x"}, 3 * time.Second, writeRest},
		{"an unknown verb counts as writing", []string{"future-verb", "x"}, 3 * time.Second, writeRest},
		{"a path as the first word counts as writing", []string{`C:\x`, "info"}, 3 * time.Second, writeRest},
		{"no word counts as writing", nil, 3 * time.Second, writeRest},
		{"undo always runs full", []string{"undo"}, 4 * time.Second, full},
		{"hist always runs full", []string{"hist"}, 4 * time.Second, full},
		{"job always runs full", []string{"job", "list"}, 4 * time.Second, full},
		{"run always runs full", []string{"run", "list"}, 4 * time.Second, full},
		{"its mark counts for reading commands", []string{"list"}, 13 * time.Second, housekeepingPlan{}},
		{"ten seconds later", []string{"list"}, 15 * time.Second, full},
		{"a clock set back", []string{"list"}, -time.Hour, full},
		{"and again soon after", []string{"list"}, time.Second - time.Hour, housekeepingPlan{}},
	} {
		if got := planHousekeeping(c.args, state, now.Add(c.at)); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.what, got, c.want)
		}
	}
	if got := planHousekeeping([]string{"list"}, func() (string, error) { return "", errors.New("no folder") }, now); got != full {
		t.Errorf("without a state folder every start tidies up: got %+v, want %+v", got, full)
	}
}

func TestHousekeepingUnknownVerbCountsAsWriting(t *testing.T) {
	dir := t.TempDir()
	state := func() (string, error) { return dir, nil }
	now := time.Now()
	if !housekeepingDue([]string{"write-text", "a.txt"}, state, now) {
		t.Fatal("first start should be full")
	}
	for _, args := range [][]string{
		{"unknown-verb", "x"},
		{"write-text", "x"},
		{"move", "a", "b"},
		{"delete", "a"},
		{"copy", "a", "b"},
		{"mkdir", "a"},
		{"touch", "a"},
		{`C:\some\path`, "info"},
		nil,
	} {
		p := planHousekeeping(args, state, now.Add(2*time.Second))
		if !p.sweepReveals || !p.reconcileUndoActive || p.reconcileUndoFull || p.reconcileCards || p.sweepLists {
			t.Errorf("args=%v: got %+v, want sweepReveals+reconcileUndoActive only", args, p)
		}
	}
}

func TestHousekeepingActiveUndoKillAndRetry(t *testing.T) {
	workDir, fake := setupUndoTestEnv(t)
	stateDir, err := statedir.Dir()
	if err != nil {
		t.Fatal(err)
	}

	// Prime the 10 s mark so the retry runs under write-rest housekeeping.
	mark := filepath.Join(stateDir, housekeepingMark)
	if err := os.Mkdir(mark, 0o700); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(workDir, "item.txt")
	if err := os.WriteFile(target, []byte("first"), 0o600); err != nil {
		t.Fatal(err)
	}
	partial := filepath.Join(workDir, "retry.txt.filedo-partial")
	if err := os.WriteFile(partial, []byte("live-retry"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Simulate a killed delete run whose item was recycled and whose active-<id>
	// marker carries a dead PID.
	undoDir, err := undoJournalDir()
	if err != nil {
		t.Fatal(err)
	}
	firstRec, err := fake.Recycle(target)
	if err != nil {
		t.Fatal(err)
	}
	const runID = 901
	logPath := undoRunLogPath(undoDir, runID)
	activePath := undoActivePath(undoDir, runID)
	header := undoJournalLine{Kind: undoJournalHeader, RunID: runID, CreatedAt: time.Now().Add(-time.Second), Operation: "delete", Undoable: true, Storage: "recycle"}
	entry := undoJournalLine{Kind: undoJournalEntry, Seq: 1, Op: undoOpDelete, Phase: undoPhaseIntent, Src: target, Size: 5}
	if err := appendUndoLinesToRun(logPath, []undoJournalLine{header, entry}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(activePath, []byte("999999\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Within 1 s of the mark, write-rest housekeeping runs active-only reconcile.
	p := planHousekeeping([]string{"delete", target}, func() (string, error) { return stateDir, nil }, time.Now().Add(time.Second))
	if !p.reconcileUndoActive || p.reconcileUndoFull || p.reconcileCards || p.sweepLists {
		t.Fatalf("unexpected plan: %+v", p)
	}
	reconcileActiveUndoRuns()

	if _, err := os.Stat(activePath); !os.IsNotExist(err) {
		t.Fatalf("active marker should have been reconciled and removed, stat err: %v", err)
	}

	// Retry creates and deletes the same path within 1 s; the killed run has
	// already been reconciled to firstRec, so the retry gets its own record.
	if err := os.WriteFile(target, []byte("second"), 0o600); err != nil {
		t.Fatal(err)
	}
	secondRec, err := fake.Recycle(target)
	if err != nil {
		t.Fatal(err)
	}
	if secondRec.DataPath == firstRec.DataPath {
		t.Fatalf("retry reused the first recycle record: %q", secondRec.DataPath)
	}
	st, err := loadUndoRunFromPath(logPath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Finished == nil || st.Finished.Status != "interrupted" {
		t.Fatalf("expected interrupted finish line, got %+v", st.Finished)
	}
	if len(st.Entries) != 1 || st.Entries[0].Phase != undoPhaseDone || st.Entries[0].RecycleData != firstRec.DataPath {
		t.Fatalf("expected entry reconciled to its own recycle record %q, got %+v", firstRec.DataPath, st.Entries)
	}
	if _, err := os.Stat(partial); err != nil {
		t.Fatalf("retry partial file should not be removed: %v", err)
	}
}

func TestHousekeepingCommands(t *testing.T) {
	for _, c := range []struct {
		line string
		read bool
	}{
		{"LS", true}, {"rtext x", true}, {"query processes", true}, {"QUERY Path", true},
		{"find-text", true}, {"compare", true}, {"checksum x", true}, {"commands", true},
		{"wait", true}, {"archive list x", true}, {"archive LIST x", false},
		{"archive extract x to dir", false}, {"archive", false}, {"query", false},
		{"query job", false}, {"query future", false}, {"unknown", false}, {"info", false},
		{"checksum x --write=y", false}, {"hash x -out y", false}, {"copy x y --replace", false},
		{"delete x", false}, {"move x y", false}, {"fdsec list", false}, {"job list", false},
		{"hist", false}, {"run list", false},
	} {
		if got := housekeepingRead(strings.Fields(c.line)); got != c.read {
			t.Errorf("%s: read = %v, want %v", c.line, got, c.read)
		}
	}
}

func TestHousekeepingJSON(t *testing.T) {
	for _, c := range []struct {
		line string
		due  bool
	}{
		{"--json --stop-file x read-text input.txt", false},
		{"--no-history list . --json", false},
		{"--json --quiet --stop-file list --events events --origin agent --run-id list rtext input.txt", false},
		{"--json undo list", true},
		{"--json --stop-file list undo list", true},
	} {
		t.Run(c.line, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.WriteFile(filepath.Join(dir, "input.txt"), []byte("hello"), 0o600); err != nil {
				t.Fatal(err)
			}
			leftover := filepath.Join(revealRoot(dir), fdsecRevealDirPrefix+"leftover")
			if err := os.MkdirAll(leftover, 0o700); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(dir, housekeepingMark), 0o700); err != nil {
				t.Fatal(err)
			}
			out, code := run(t, dir, strings.Fields(c.line)...)
			if code != 0 || !json.Valid([]byte(out)) {
				t.Fatalf("exit %d, expected one JSON answer, got %q", code, out)
			}
			if _, err := os.Stat(leftover); (c.due && !os.IsNotExist(err)) || (!c.due && err != nil) {
				t.Fatalf("due = %v, stat leftover: %v", c.due, err)
			}
		})
	}
}
