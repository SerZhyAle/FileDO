package main

import (
	"os"
	"path/filepath"
	"testing"
)

// FILEDO-1640: the copy paths outside the parallel engine and move name the
// files in their `progress` events (CLI-EVENT-STREAM rule 20).

func wantEndings(t *testing.T, events []jobEvent, state string, sizes map[string]int) {
	t.Helper()
	endings, omitted := fileEndings(t, events)
	if omitted != 0 || len(endings) != len(sizes) {
		t.Fatalf("listed %v, omitted %d, want %v", endings, omitted, sizes)
	}
	for name, size := range sizes {
		e := endings[name]
		if len(e) != 1 || e[0]["state"] != state || e[0]["totalBytes"] != float64(size) {
			t.Errorf("%s: %v, want one %s entry of %d bytes", name, e, state, size)
			continue
		}
		if state == "done" && e[0]["doneBytes"] != float64(size) {
			t.Errorf("%s: %v, want %d bytes done", name, e, size)
		}
	}
}

// tree writes a two-level source and returns it with its sizes by relative name.
func progressTree(t *testing.T) (string, map[string]int) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src")
	sizes := map[string]int{"a.bin": 1000, filepath.Join("sub", "b.bin"): 2000}
	for name, size := range sizes {
		writeFile(t, filepath.Join(src, name), patternBytes(size, 3))
	}
	return src, sizes
}

func TestProgressFilesPlainCopy(t *testing.T) {
	for name, set := range map[string]func(){
		"plain":    func() {},
		"resume":   func() { copyResume = true },
		"verified": func() { setActiveRunModes(RunModes{Verified: true}) },
	} {
		t.Run(name, func(t *testing.T) {
			isolateState(t)
			resume, modes := copyResume, activeRunModes()
			defer func() { copyResume = resume; setActiveRunModes(modes) }()
			set()
			src, sizes := progressTree(t)
			dst := filepath.Join(t.TempDir(), "dst")
			read := withJobEvents(t)
			if err := copyDirectory(src, dst); err != nil {
				t.Fatal(err)
			}
			wantEndings(t, read(), "done", sizes)

			read = withJobEvents(t)
			if err := copyDirectory(src, dst); err != nil {
				t.Fatal(err)
			}
			wantEndings(t, read(), "skipped", sizes)
		})
	}
}

func TestProgressFilesSingleFile(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "one.bin")
	writeFile(t, src, patternBytes(500, 4))
	read := withJobEvents(t)
	if err := copyFile("copy", src, filepath.Join(t.TempDir(), "two.bin"), nil); err != nil {
		t.Fatal(err)
	}
	wantEndings(t, read(), "done", map[string]int{"one.bin": 500})
}

func TestProgressFilesPlainFailed(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "bad.bin")
	writeFile(t, src, patternBytes(100, 2))
	defer lockFile(t, src)()
	read := withJobEvents(t)
	if err := copyFile("copy", src, filepath.Join(t.TempDir(), "out.bin"), nil); err == nil {
		t.Fatal("a copy of an unreadable file reported success")
	}
	wantEndings(t, read(), "failed", map[string]int{"bad.bin": 100})
}

func TestProgressFilesSafeCopy(t *testing.T) {
	isolateState(t)
	src, sizes := progressTree(t)
	read := withJobEvents(t)
	if err := SafeCopy(src, filepath.Join(t.TempDir(), "dst")); err != nil {
		t.Fatal(err)
	}
	wantEndings(t, read(), "done", sizes)
}

func TestProgressFilesMoveRename(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "one.bin")
	writeFile(t, src, patternBytes(700, 5))
	read := withJobEvents(t)
	if err := handleMoveCommand([]string{src, filepath.Join(filepath.Dir(src), "two.bin"), "--yes", "--permanent"}, &HistoryLogger{}); err != nil {
		t.Fatal(err)
	}
	events := read()
	wantEndings(t, events, "done", map[string]int{"one.bin": 700})
	for _, ev := range events {
		list, _ := ev.Data["files"].([]interface{})
		for _, item := range list {
			if f, _ := item.(map[string]interface{}); f["state"] == "copying" {
				t.Errorf("a rename reported a byte step: %v", f)
			}
		}
	}
}

func TestProgressFilesMoveAcrossVolumes(t *testing.T) {
	isolateState(t)
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()
	src, sizes := progressTree(t)
	big := filepath.Join("sub", "big.bin")
	sizes[big] = 6 << 20
	writeFile(t, filepath.Join(src, big), patternBytes(sizes[big], 6))
	read := withJobEvents(t)
	if err := handleMoveCommand([]string{src, filepath.Join(t.TempDir(), "dst"), "--yes", "--permanent"}, &HistoryLogger{}); err != nil {
		t.Fatal(err)
	}
	events := read()
	wantEndings(t, events, "done", sizes)
	partway := false
	for _, ev := range events {
		list, _ := ev.Data["files"].([]interface{})
		for _, item := range list {
			f, _ := item.(map[string]interface{})
			done, _ := f["doneBytes"].(float64)
			if f["name"] == big && f["state"] == "copying" && done > 0 && done < float64(sizes[big]) {
				partway = true
			}
		}
	}
	if !partway {
		t.Error("the large file reported no byte step before it ended")
	}
}

func TestProgressFilesMoveFailed(t *testing.T) {
	isolateState(t)
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()
	src := filepath.Join(t.TempDir(), "bad.bin")
	writeFile(t, src, patternBytes(100, 7))
	defer lockFile(t, src)()
	read := withJobEvents(t)
	if err := handleMoveCommand([]string{src, filepath.Join(t.TempDir(), "out.bin"), "--yes", "--permanent"}, &HistoryLogger{}); err == nil {
		t.Fatal("a move of an unreadable file reported success")
	}
	wantEndings(t, read(), "failed", map[string]int{"bad.bin": 100})
}

func TestProgressFilesMoveKept(t *testing.T) {
	isolateState(t)
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()
	src, sizes := progressTree(t)
	dst := filepath.Join(t.TempDir(), "dst")
	// An existing target folder receives the source under its own name.
	writeFile(t, filepath.Join(dst, "src", "a.bin"), patternBytes(10, 9))
	read := withJobEvents(t)
	// The run ends with the "files were kept" class; its stream is what is read.
	_ = handleMoveCommand([]string{src, dst, "--yes", "--permanent", "--on-conflict", "keep"}, &HistoryLogger{})
	endings, _ := fileEndings(t, read())
	for name := range sizes {
		want := "done"
		if name == "a.bin" {
			want = "skipped"
		}
		if e := endings[name]; len(e) != 1 || e[0]["state"] != want {
			t.Errorf("%s: %v, want one %s entry", name, e, want)
		}
	}
}

func TestProgressFilesWindowsStageBytes(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "big.bin")
	writeFile(t, src, patternBytes(4<<20, 8))
	info, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	var got int64

	partial, _, err := stageFileViaOS(src, filepath.Join(t.TempDir(), "out.bin"), info, "", func(n int64) { got += n })
	if err != nil {
		t.Fatal(err)
	}
	partial.Abort()
	if got != info.Size() {
		t.Errorf("the callback reported %d of %d bytes", got, info.Size())
	}
}
