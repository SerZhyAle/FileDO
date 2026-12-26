package main

import (
	"os"
	"path/filepath"
	"testing"
)

// FILEDO-1476: --exact makes the destination the final path, never a parent.
func TestMoveExactNeverNests(t *testing.T) {
	work := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(work, "state"))
	src, taken, free := filepath.Join(work, "src"), filepath.Join(work, "taken"), filepath.Join(work, "free")
	for _, d := range []string{src, taken} {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "f.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	ans, raw, code := runJSONDispatch(t, "move", src, taken, "--exact", "--yes", "--json")
	if code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("onto an existing folder: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(src, "f.txt")); err != nil {
		t.Fatalf("source was touched: %v", err)
	}
	if left, err := os.ReadDir(taken); err != nil || len(left) != 0 {
		t.Fatalf("existing destination was touched: %v %v", left, err)
	}

	if _, raw, code = runJSONDispatch(t, "move", src, free, "--no-nest", "--yes", "--json"); code != 0 {
		t.Fatalf("onto a free name: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(free, "f.txt")); err != nil {
		t.Fatalf("not renamed to exactly the destination: %v", err)
	}
}
