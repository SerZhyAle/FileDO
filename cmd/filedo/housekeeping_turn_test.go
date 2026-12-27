package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// FILEDO-1691: the turn decision reads the shared mark and never renews it, so the install-record
// step can decide before tidyUp renews the mark once.
func TestHousekeepingTurnDueReadsOnly(t *testing.T) {
	dir := t.TempDir()
	stateDir := func() (string, error) { return dir, nil }
	mark := filepath.Join(dir, housekeepingMark)
	now := time.Unix(1_700_000_000, 0)

	if !housekeepingTurnDue([]string{"version"}, stateDir, now) {
		t.Fatal("no mark yet: the start is a turn")
	}
	if _, err := os.Stat(mark); err == nil {
		t.Fatal("housekeepingTurnDue must not write the mark")
	}

	if !housekeepingRestDue(stateDir, now, false) {
		t.Fatal("no mark yet: housekeepingRestDue must be due")
	}
	if _, err := os.Stat(mark); err != nil {
		t.Fatalf("housekeepingRestDue must renew the mark: %v", err)
	}
	// Mkdir stamps the mark with the wall clock, which can lag or lead now under load.
	// Set the mark time explicitly so the rest-window checks do not depend on wall-clock timing.
	if err := os.Chtimes(mark, now, now); err != nil {
		t.Fatalf("set mark time: %v", err)
	}

	soon := now.Add(time.Second)
	if housekeepingTurnDue([]string{"version"}, stateDir, soon) {
		t.Fatal("a start 1 s after the turn is not a turn")
	}
	if !housekeepingTurnDue([]string{"hist"}, stateDir, soon) {
		t.Fatal("a writing verb (hist) is always a turn")
	}
	if !housekeepingTurnDue([]string{"version"}, stateDir, now.Add(housekeepingRest+time.Second)) {
		t.Fatal("after the 10 s mark the next start is a turn")
	}
}
