package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// The short check must refuse exactly what the whole check refuses.
func TestCreationGuardAgreesWithTheWholeCheck(t *testing.T) {
	root := t.TempDir()
	temp := filepath.Join(root, "Temporary")
	t.Setenv("TEMP", temp)
	t.Setenv("TMP", temp)
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(root, "deep", "state"))
	for _, d := range []string{temp, filepath.Join(root, "deep", "state"), filepath.Join(root, "plain", "sub")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	file := filepath.Join(root, "plain", "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	windir := os.Getenv("SystemRoot")
	paths := []string{
		file, filepath.Join(root, "plain", "new.txt"), filepath.Join(root, "plain", "missing", "new.txt"),
		filepath.Join(root, "plain", "sub"), filepath.Join(root, "plain", "sub", "."),
		filepath.Join(root, "plain", "trailing. "), filepath.Join(root, "plain", "file.txt:stream"),
		filepath.Join(root, "plain", "FILEDO~1.EXE"), filepath.Join(root, "plain", "filedo.exe"),
		temp, strings.ToUpper(temp), filepath.Join(temp, "inside.txt"), root,
		filepath.Join(root, "deep"), filepath.Join(root, "deep", "state"), filepath.Join(root, "deep", "state", "a.json"),
		filepath.Join(windir, "new.txt"), filepath.Join(windir, "System32", "drivers", "etc", "hosts"), windir,
		filepath.Join(os.Getenv("ProgramFiles"), "Anything", "new.txt"), os.Getenv("ProgramFiles"),
		os.Getenv("USERPROFILE"), filepath.Dir(os.Getenv("USERPROFILE")), `C:\`, `C:`, `\\localhost\C$`,
		`\\localhost\C$\Windows\new.txt`, `\\?\C:\Windows\new.txt`,
		filepath.Join(filepath.Dir(runningFileDOExecutable()), "new.txt"),
		filepath.Join(filepath.Dir(runningFileDOExecutable()), filepath.Base(runningFileDOExecutable())),
	}
	var guard creationGuard
	refused := 0
	for range 2 { // the second round answers from what it remembers
		for _, p := range paths {
			info, err := os.Lstat(p)
			if err != nil {
				info = nil
			}
			whole, short := checkCreationProtectedPath(p), guard.check(p, info)
			if fmt.Sprint(whole) != fmt.Sprint(short) {
				t.Errorf("%q: whole check %v, short check %v", p, whole, short)
			}
			if whole != nil {
				refused++
			}
		}
	}
	if refused < 20 {
		t.Errorf("only %d refusals: the paths of this test prove too little", refused)
	}
}

func waveFixture(t *testing.T, n int) (src, dst string) {
	t.Helper()
	t.Setenv("FILEDO_STATE_DIR", filepath.Join(t.TempDir(), "state"))
	prev := undoRecycle
	undoRecycle = newFakeRecycleBackend(t)
	t.Cleanup(func() { undoRecycle = prev })
	root := t.TempDir()
	src, dst = filepath.Join(root, "src"), filepath.Join(root, "dst")
	for _, d := range []string{src, dst} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := range n {
		name := fmt.Sprintf("f%03d.txt", i)
		if err := os.WriteFile(filepath.Join(src, name), []byte("new "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return src, dst
}

func countFlushes(t *testing.T) *atomic.Int64 {
	t.Helper()
	var n atomic.Int64
	was := flushUndoJournal
	flushUndoJournal = func(f *os.File) error { n.Add(1); return was(f) }
	t.Cleanup(func() { flushUndoJournal = was })
	return &n
}

func TestReplaceCopyFlushesOncePerWave(t *testing.T) {
	src, dst := waveFixture(t, copyWaveFiles*2+5)
	flushes := countFlushes(t)
	if err := runCopyWithPolicy("copy", src, dst, ConflictReplace, false); err != nil {
		t.Fatal(err)
	}
	if n := flushes.Load(); n > 5 { // three waves, the end of the run
		t.Errorf("%d journal flushes for three waves", n)
	}
	if err := os.WriteFile(filepath.Join(src, "f000.txt"), []byte("newer still"), 0o644); err != nil {
		t.Fatal(err)
	}
	flushes.Store(0)
	if err := runCopyWithPolicy("copy", src, dst, ConflictReplace, true); err != nil {
		t.Fatal(err)
	}
	if n := flushes.Load(); n != 0 {
		t.Errorf("%d journal flushes for a run that cannot be undone", n)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "f000.txt")); string(got) != "newer still" {
		t.Errorf("the file was not replaced: %q", got)
	}
}

// One file in the middle of a wave cannot be written. The ones before it are
// copied and can be undone, the ones after it were never touched.
func TestReplaceCopyFailureInsideAWave(t *testing.T) {
	src, dst := waveFixture(t, 9)
	kept := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	for _, name := range []string{"f001.txt", "f004.txt", "f007.txt"} {
		p := filepath.Join(dst, name)
		if err := os.WriteFile(p, []byte("old "+name), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(p, kept, kept); err != nil {
			t.Fatal(err)
		}
	}
	held, err := os.OpenFile(filepath.Join(dst, "f004.txt"), os.O_RDWR, 0) // without FILE_SHARE_DELETE
	if err != nil {
		t.Fatal(err)
	}
	err = runCopyWithPolicy("copy", src, dst, ConflictReplace, true)
	held.Close()
	if err == nil {
		t.Fatal("a held destination was replaced")
	}
	want := map[string]string{"f000.txt": "new f000.txt", "f001.txt": "new f001.txt", "f003.txt": "new f003.txt",
		"f004.txt": "old f004.txt", "f005.txt": "", "f007.txt": "old f007.txt"}
	for name, text := range want {
		got, _ := os.ReadFile(filepath.Join(dst, name))
		if string(got) != text {
			t.Errorf("%s: %q, want %q", name, got, text)
		}
	}
	left, _ := filepath.Glob(filepath.Join(dst, "*"+".filedo-partial"))
	if len(left) != 0 {
		t.Errorf("partial files left: %v", left)
	}
}

func TestReplaceCopyIsUndoneAcrossWaves(t *testing.T) {
	src, dst := waveFixture(t, copyWaveFiles+10)
	for _, name := range []string{"f002.txt", "f070.txt"} {
		if err := os.WriteFile(filepath.Join(dst, name), []byte("old "+name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := runCopyWithPolicy("copy", src, dst, ConflictReplace, false); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "f070.txt")); string(got) != "new f070.txt" {
		t.Fatalf("not replaced: %q", got)
	}
	dir, err := undoJournalDir()
	if err != nil {
		t.Fatal(err)
	}
	runs, _ := filepath.Glob(filepath.Join(dir, "run-*.jsonl"))
	if len(runs) != 1 {
		t.Fatalf("runs: %v", runs)
	}
	st, err := loadUndoRunFromPath(runs[0])
	if err != nil {
		t.Fatal(err)
	}
	res := executeUndoRun(st.Header.RunID, st, nil)
	if res.failed+res.conflicts+res.lost != 0 {
		t.Fatalf("undo: %+v", res)
	}
	names, _ := os.ReadDir(dst)
	if len(names) != 2 {
		t.Errorf("%d files left after undo, want the 2 old ones", len(names))
	}
	if got, _ := os.ReadFile(filepath.Join(dst, "f002.txt")); string(got) != "old f002.txt" {
		t.Errorf("the old version is not back: %q", got)
	}
}

// A file written after the plan was made is copied as it is now, and one that
// never settles is named as changed.
func TestStageChangingSourceReadsTheNewVersion(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "a.txt"), filepath.Join(dir, "out", "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	planned, err := os.Lstat(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("the new text"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := copyFileStageVerified(src, dst, planned); !errors.Is(err, errSourceChanged) {
		t.Fatalf("one reading: %v", err)
	}
	p, _, info, err := stageChangingSource(src, dst, planned)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Abort()
	if info.Size() != int64(len("the new text")) {
		t.Errorf("size %d is not that of the version copied", info.Size())
	}
}
