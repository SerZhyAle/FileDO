//go:build windows

package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"strings"
	"testing"
	"time"

	"filedo/fsx"
)

// FILEDO-1124: small file operations wait for the disk, the shell and the
// garbage collector as little as their safety allows.

func currentGCPercent() int {
	p := debug.SetGCPercent(-1)
	debug.SetGCPercent(p)
	return p
}

func TestFirstCollectionEndsTheDeferral(t *testing.T) {
	prev := currentGCPercent()
	defer debug.SetGCPercent(prev)
	deferFirstGC()
	defer endDeferredGC()
	if p := currentGCPercent(); p != startGCPercent && p != savingGCPercent {
		t.Fatalf("target at the start = %d", p)
	}
	for i := 0; i < 200 && currentGCPercent() != savingGCPercent; i++ {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
	}
	if p := currentGCPercent(); p != savingGCPercent {
		t.Fatalf("target after a collection = %d, want %d", p, savingGCPercent)
	}
}

func TestRunModeTargetOutlivesTheDeferral(t *testing.T) {
	prev := currentGCPercent()
	defer debug.SetGCPercent(prev)
	deferFirstGC()
	restore := applyRunModeProcess(RunModes{Turbo: true})
	for i := 0; i < 5; i++ {
		runtime.GC()
		time.Sleep(5 * time.Millisecond)
	}
	if p := currentGCPercent(); p != 200 {
		t.Errorf("turbo target = %d, want 200", p)
	}
	restore()
	if p := currentGCPercent(); p != savingGCPercent {
		t.Errorf("target after the mode = %d, want %d", p, savingGCPercent)
	}
}

func TestMoveFlushesIntentAndFinishOnly(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	src, dst := filepath.Join(work, "a"), filepath.Join(work, "b")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	flushes := countJournalFlushes(t)
	ans, raw, code := runJSONDispatch(t, "move", src, dst, "--yes", "--json")
	if code != 0 || !fileExists(dst) || *flushes != 2 {
		t.Fatalf("move: code=%d flushes=%d, want 0 and 2\n%s", code, *flushes, raw)
	}
	runID, _ := ans.Data["runId"].(float64)
	st, err := loadUndoRun(int64(runID))
	if err != nil || st.Finished == nil || len(st.Entries) != 1 || st.Entries[0].Phase != undoPhaseDone {
		t.Fatalf("journal after move: %+v err=%v", st, err)
	}
}

// The recycled line must be on disk before the new file takes the place: it is
// the only sure pointer to the old content.
func TestReplaceTextFlushesUpToTheRecycledLine(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	p := filepath.Join(work, "t.txt")
	if err := os.WriteFile(p, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	oldText, newText := filepath.Join(work, "old"), filepath.Join(work, "new")
	for f, s := range map[string]string{oldText: "one", newText: "two"} {
		if err := os.WriteFile(f, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var flushed []string
	prev := flushUndoJournal
	flushUndoJournal = func(f *os.File) error {
		b, _ := os.ReadFile(f.Name())
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		flushed = append(flushed, lines[len(lines)-1])
		return prev(f)
	}
	defer func() { flushUndoJournal = prev }()
	ans, raw, code := runJSONDispatch(t, "replace-text", p, "--old-file", oldText, "--new-file", newText, "--json")
	if code != 0 || ans.Undo == nil || !ans.Undo.Available {
		t.Fatalf("replace-text: code=%d\n%s", code, raw)
	}
	if len(flushed) != 3 || !strings.Contains(flushed[0], `"phase":"intent"`) || !strings.Contains(flushed[1], `"phase":"recycled"`) || !strings.Contains(flushed[2], `"finish"`) {
		t.Fatalf("flushed after these lines: %q", flushed)
	}
}

func TestFolderRenameIsTriedAgainOncePastAHold(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	prev := lockRetrySleepFn
	defer func() { lockRetrySleepFn = prev }()
	refuse := func(times int) (func() error, *int) {
		n := 0
		return func() error {
			if n++; n <= times {
				return &os.PathError{Op: "rename", Path: dir, Err: errAccessDenied}
			}
			return nil
		}, &n
	}
	for _, c := range []struct {
		path         string
		times, calls int
		ok           bool
	}{
		{dir, 0, 1, true}, {dir, 2, 3, true},
		{dir, 99, 1 + len(passedHoldPauses), false},
		{file, 99, 1, false}, // a file that says so is refused for rights
	} {
		rename, n := refuse(c.times)
		err := renameFolderPastHold(nil, c.path, rename)
		if (err == nil) != c.ok || *n != c.calls {
			t.Errorf("%s refused %d times: err=%v after %d calls, want ok=%v after %d", c.path, c.times, err, *n, c.ok, c.calls)
		}
		if err != nil && !errors.Is(err, errAccessDenied) {
			t.Errorf("the refusal became %v", err)
		}
	}
}

// One open instead of three must give the fingerprint the checkpoints of
// earlier versions hold.
func TestFingerprintFromOneOpenIsTheSame(t *testing.T) {
	for _, size := range []int{0, 1, resumeSampleSize - 1, resumeSampleSize, resumeSampleSize + 1, 3 * resumeSampleSize} {
		p := filepath.Join(t.TempDir(), "f")
		data := make([]byte, size)
		for i := range data {
			data[i] = byte(i * 7 / 3)
		}
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		fp, err := computeFileFingerprint(p, nil)
		if err != nil {
			t.Fatal(err)
		}
		id, err := fsx.FileIDOf(p)
		if err != nil || !fp.HasID || fp.FileIndex != id.FileIndex || fp.VolSerial != id.VolSerial {
			t.Errorf("size %d: identity %+v, want %+v (%v)", size, fp, id, err)
		}
		if size == 0 {
			continue
		}
		n := min(size, resumeSampleSize)
		head, _ := hashFileRange(p, 0, n)
		tail, _ := hashFileRange(p, int64(size-n), n)
		if fp.HeadSHA256 != head || fp.TailSHA256 != tail || fp.HeadSampleLen != n || fp.TailLen != n || fp.TailOffset != int64(size-n) {
			t.Errorf("size %d: samples %+v", size, fp)
		}
		if msg := verifyFileFingerprint(p, nil, fp); msg != "" {
			t.Errorf("size %d: %s", size, msg)
		}
	}
}

func TestTextInfoReadsWholeFileFromOneOpen(t *testing.T) {
	for _, size := range []int{0, 5, binaryHeadProbeBytes - 1, binaryHeadProbeBytes, binaryHeadProbeBytes + 1, 40000} {
		p := filepath.Join(t.TempDir(), "f.txt")
		data := bytes.Repeat([]byte("line\r\n"), size/6+1)[:size]
		if err := os.WriteFile(p, data, 0o644); err != nil {
			t.Fatal(err)
		}
		want, _, err := analyzeTextBytes(p, data, "")
		if err != nil {
			t.Fatal(err)
		}
		got, err := inspectOneTextFile(p, int64(size), "")
		if err != nil || got.CRLFCount != want.CRLFCount || got.LineEndings != want.LineEndings || got.Encoding != want.Encoding || got.SizeBytes != int64(size) {
			t.Errorf("size %d: %+v, want %+v (%v)", size, got, want, err)
		}
	}
}
