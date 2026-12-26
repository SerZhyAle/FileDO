package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// A stop in the middle of a wave counted the files it kept from running
// (FILEDO-1168). Wherever the stop lands, the number told is the number on disk.
func TestStopCountsOnlyWhatWasDone(t *testing.T) {
	const files = 400
	landed := false
	saved := sameVolumePath
	defer func() { sameVolumePath = saved }()
	count := func(dir string) int {
		des, _ := os.ReadDir(dir)
		return len(des)
	}
	for _, verb := range []string{"move", "move across volumes", "delete"} {
		sameVolumePath = func(a, b string) bool { return verb == "move" }
		work, fb := setupUndoTestEnv(t)
		prev := undoRecycle
		undoRecycle = fb
		src, dst := filepath.Join(work, "src"), filepath.Join(work, "dst")
		for _, d := range []string{src, dst} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		for i := 0; i < files; i++ {
			if err := os.WriteFile(filepath.Join(src, fmt.Sprintf("f%03d", i)), []byte("x"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			for fileExists(filepath.Join(src, "f020")) {
			}
			globalInterruptHandler.interrupted.Store(true) // the one runJSONDispatch made
		}()
		args, key := []string{"move", src + `\*`, dst, "--yes", "--json"}, "movedFiles"
		if verb == "delete" {
			args, key = []string{"delete", src + `\*`, "--permanent", "--yes", "--json"}, "deletedFiles"
		}
		ans, raw, _ := runJSONDispatch(t, args...)
		<-done
		undoRecycle = prev
		gone := files - count(src)
		if told, _ := ans.Numbers[key].(float64); int(told) != gone {
			t.Errorf("%s: %v files told, %d gone from the source\n%.600s", verb, ans.Numbers[key], gone, raw)
		}
		landed = landed || gone < files
		t.Logf("%s: stopped after %d of %d", verb, gone, files)
	}
	if !landed {
		t.Skip("every run was over before the stop")
	}
}
