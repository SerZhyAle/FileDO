package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMoveAcrossVolumesKeepsEmptyFolders(t *testing.T) {
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()

	for _, withFile := range []bool{true, false} {
		work, _ := setupUndoTestEnv(t)
		src := filepath.Join(work, "src")
		dst := filepath.Join(work, "dst")
		dirs := []string{"empty", `deep\a\b`, "full"}
		for _, d := range dirs {
			if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if withFile {
			if err := os.WriteFile(filepath.Join(src, "full", "f.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		ans, raw, code := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
		if code != 0 {
			t.Fatalf("move (file=%v): code=%d raw=%s", withFile, code, raw)
		}
		for _, d := range dirs {
			if info, err := os.Stat(filepath.Join(dst, d)); err != nil || !info.IsDir() {
				t.Errorf("file=%v: %s missing at destination: %v", withFile, d, err)
			}
		}
		if fileExists(src) {
			t.Errorf("file=%v: source still there", withFile)
		}

		runID, ok := ans.Numbers["runId"].(float64)
		if !ok {
			t.Fatalf("file=%v: no runId: %s", withFile, raw)
		}
		if _, uraw, ucode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", int64(runID)), "--json"); ucode != 0 {
			t.Fatalf("undo (file=%v): code=%d raw=%s", withFile, ucode, uraw)
		}
		for _, d := range dirs {
			if info, err := os.Stat(filepath.Join(src, d)); err != nil || !info.IsDir() {
				t.Errorf("file=%v: %s not restored: %v", withFile, d, err)
			}
		}
		if fileExists(filepath.Join(dst, "deep")) || fileExists(filepath.Join(dst, "empty")) {
			t.Errorf("file=%v: empty folders left at destination after undo", withFile)
		}
	}
}

func TestApplyMovePlanKeepsEmptyFolders(t *testing.T) {
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()

	for _, withFile := range []bool{true, false} {
		work, _ := setupUndoTestEnv(t)
		src := filepath.Join(work, "src")
		dst := filepath.Join(work, "dst")
		dirs := []string{"empty", `deep\a\b`, "full"}
		for _, d := range dirs {
			if err := os.MkdirAll(filepath.Join(src, d), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if withFile {
			if err := os.WriteFile(filepath.Join(src, "full", "f.txt"), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		plan := filepath.Join(work, "plan.json")
		if _, raw, code := runJSONDispatch(t, "move", src, dst, "--dry-run", "--plan-out", plan, "--json"); code != 0 {
			t.Fatalf("move dry run (file=%v): code=%d raw=%s", withFile, code, raw)
		}
		ans, raw, code := runJSONDispatch(t, "apply", plan, "--yes", "--json")
		if code != 0 {
			t.Fatalf("apply (file=%v): code=%d raw=%s", withFile, code, raw)
		}
		for _, d := range dirs {
			if info, err := os.Stat(filepath.Join(dst, d)); err != nil || !info.IsDir() {
				t.Errorf("file=%v: %s missing at destination: %v", withFile, d, err)
			}
		}
		if fileExists(src) {
			t.Errorf("file=%v: source still there", withFile)
		}
		runID, ok := ans.Numbers["runId"].(float64)
		if !ok {
			t.Fatalf("file=%v: no runId: %s", withFile, raw)
		}
		if _, uraw, ucode := runJSONDispatch(t, "undo", fmt.Sprintf("%d", int64(runID)), "--json"); ucode != 0 {
			t.Fatalf("undo (file=%v): code=%d raw=%s", withFile, ucode, uraw)
		}
		for _, d := range dirs {
			if info, err := os.Stat(filepath.Join(src, d)); err != nil || !info.IsDir() {
				t.Errorf("file=%v: %s not restored: %v", withFile, d, err)
			}
		}
		if fileExists(filepath.Join(dst, "deep")) || fileExists(filepath.Join(dst, "empty")) {
			t.Errorf("file=%v: empty folders left at destination after undo", withFile)
		}
	}
}

// A folder move to another drive that was cut off is finished by the same
// command, with and without --resume, and the tree arrives in one piece. It
// used to put the rest into a folder inside the unfinished one.
func TestMoveTreeGoesOnAfterAnInterruption(t *testing.T) {
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()

	for _, row := range []struct {
		name   string
		extra  []string
		marked bool
		later  bool // the destination is a folder made long after the move
		inside bool // the source must land inside the destination
	}{
		{"same command", nil, true, false, false},
		{"--resume", []string{"--resume"}, true, false, false},
		{"--reset", []string{"--reset", "--replace"}, true, false, true},
		{"another folder of that name", nil, true, true, true},
		{"--resume without an interrupted move", []string{"--resume"}, false, false, true},
	} {
		work, _ := setupUndoTestEnv(t)
		src, dst := filepath.Join(work, "src"), filepath.Join(work, "dst")
		// What a move killed on its way leaves: a.txt moved, b.txt copied and not
		// yet removed at the source, c.txt begun, d.txt not looked at.
		writeFile(t, filepath.Join(src, "b.txt"), []byte("bb"))
		writeFile(t, filepath.Join(src, "sub", "c.txt"), []byte("cccc"))
		writeFile(t, filepath.Join(src, "sub", "d.txt"), []byte("d"))
		writeFile(t, filepath.Join(dst, "a.txt"), []byte("a"))
		writeFile(t, filepath.Join(dst, "b.txt"), []byte("bb"))
		writeFile(t, filepath.Join(dst, "sub", "c.txt.filedo-partial"), []byte("cc"))
		if row.marked {
			if row.later {
				old := checkpointNow
				checkpointNow = func() time.Time { return time.Now().Add(-time.Hour) }
				markMoveTree(src, dst, false)
				checkpointNow = old
			} else {
				markMoveTree(src, dst, false)
			}
		}
		_, raw, code := runJSONDispatch(t, append([]string{"move", src, dst, "--yes", "--json"}, row.extra...)...)
		if code != 0 {
			t.Fatalf("%s: code=%d %s", row.name, code, raw)
		}
		into := dst
		if row.inside {
			into = filepath.Join(dst, "src")
		}
		for rel, want := range map[string]string{"b.txt": "bb", `sub\c.txt`: "cccc", `sub\d.txt`: "d"} {
			if got, err := os.ReadFile(filepath.Join(into, rel)); err != nil || string(got) != want {
				t.Errorf("%s: %s is not at %s: %v", row.name, rel, into, err)
			}
		}
		if !row.inside && (fileExists(filepath.Join(dst, "src")) || fileExists(filepath.Join(dst, "sub", "c.txt.filedo-partial"))) {
			t.Errorf("%s: the tree is torn or an unfinished file is left", row.name)
		}
		if fileExists(src) {
			t.Errorf("%s: the source is still there", row.name)
		}
		if p, _ := moveTreeMarkPath(src, dst); !row.inside && fileExists(p) {
			t.Errorf("%s: the note of the finished move is still there", row.name)
		}
	}
}

func TestMoveTreeLeavesARunningMoveAlone(t *testing.T) {
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()

	work, _ := setupUndoTestEnv(t)
	src, dst := filepath.Join(work, "src"), filepath.Join(work, "dst")
	writeFile(t, filepath.Join(src, "a.txt"), []byte("a"))
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := moveTreeMarkPath(src, dst)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	m := moveTreeMark{runOwner: runOwner{PID: os.Getppid(), PIDStart: processStartTime(os.Getppid())}, Source: src, Destination: dst, StartedAt: now}
	m.Schema, m.Version, m.UpdatedAt = moveTreeSchema, moveTreeVersion, now
	if err := saveCheckpointJSON(p, m); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{nil, {"--resume"}} {
		_, raw, code := runJSONDispatch(t, append([]string{"move", src, dst, "--yes", "--json"}, extra...)...)
		if code != 10 || !fileExists(filepath.Join(src, "a.txt")) {
			t.Errorf("%v: a second move joined a running one: code=%d %s", extra, code, raw)
		}
	}
}
