package main

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

// FILEDO-1339: full mode reads every byte, and a spent budget leaves the file unjudged.
func TestCheckFullReadsWholeFile(t *testing.T) {
	const size = 300*1024 + 17
	p := filepath.Join(t.TempDir(), "a.bin")
	writeFile(t, p, patternBytes(size, 1))
	read := func(mode checkMode, deadline time.Time) (checkOutcome, int64) {
		cfg := &checkConfig{threshold: time.Minute, mode: mode, deadline: deadline}
		var used int32
		var n int64
		r := checkFile(context.Background(), checkJob{path: p, size: size}, cfg, make([]byte, 64*1024), nil, &used, &n)
		return r.outcome, n
	}
	if o, n := read(modeFull, time.Time{}); o != checkOK || n != size {
		t.Errorf("full: outcome %d, read %d of %d", o, n, size)
	}
	if o, n := read(modeQuick, time.Time{}); o != checkOK || n != 64*1024 {
		t.Errorf("quick: outcome %d, read %d", o, n)
	}
	if o, _ := read(modeFull, time.Now().Add(-time.Second)); o != checkOverBudget {
		t.Errorf("full past the budget: outcome %d", o)
	}
}
