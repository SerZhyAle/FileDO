//go:build windows

package main

import (
	"path/filepath"
	"testing"
)

// FILEDO-1770: `select ... copy` and `select ... move` report `progress` with
// per-file entries (CLI-EVENT-STREAM rule 20) through openPolicyJob/moveList.

func TestProgressFilesSelectCopy(t *testing.T) {
	isolateState(t)
	src, sizes := progressTree(t)
	dst := filepath.Join(t.TempDir(), "dst")
	read := withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "select", src, "--then", "copy", dst, "--json"); code != 0 {
		t.Fatalf("select copy failed: code=%d raw=%s", code, raw)
	}
	events := read()
	wantEndings(t, events, "done", sizes)
	lastProgressTotals(t, events, 2, 3000)

	// Run again: both files are identical and must be reported once as skipped.
	read = withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "select", src, "--then", "copy", dst, "--json"); code != 0 {
		t.Fatalf("repeat select copy failed: code=%d raw=%s", code, raw)
	}
	events = read()
	wantEndings(t, events, "skipped", sizes)
	lastProgressTotals(t, events, 0, 0)
}

func TestProgressFilesSelectCopyFailed(t *testing.T) {
	isolateState(t)
	src := filepath.Join(t.TempDir(), "src")
	bad := filepath.Join(src, "bad.bin")
	writeFile(t, bad, patternBytes(100, 2))
	defer lockFile(t, bad)()
	read := withJobEvents(t)
	if _, _, code := runJSONDispatch(t, "select", src, "--then", "copy", filepath.Join(t.TempDir(), "dst"), "--json"); code == 0 {
		t.Fatal("select copy of an unreadable file reported success")
	}
	wantEndings(t, read(), "failed", map[string]int{"bad.bin": 100})
}

func TestProgressFilesSelectMoveSameVolume(t *testing.T) {
	isolateState(t)
	src, sizes := progressTree(t)
	dst := filepath.Join(filepath.Dir(src), "dst")
	read := withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "select", src, "--then", "move", dst, "--yes", "--permanent", "--json"); code != 0 {
		t.Fatalf("select move failed: code=%d raw=%s", code, raw)
	}
	events := read()
	wantEndings(t, events, "done", sizes)
	lastProgressTotals(t, events, 2, 3000)
	for _, ev := range events {
		list, _ := ev.Data["files"].([]interface{})
		for _, item := range list {
			if f, _ := item.(map[string]interface{}); f["state"] == "copying" {
				t.Errorf("a same-volume rename reported a byte step: %v", f)
			}
		}
	}
}

func TestProgressFilesSelectMoveAcrossVolumes(t *testing.T) {
	isolateState(t)
	saved := sameVolumePath
	sameVolumePath = func(a, b string) bool { return false }
	defer func() { sameVolumePath = saved }()
	src, sizes := progressTree(t)
	big := filepath.Join("sub", "big.bin")
	sizes[big] = 6 << 20
	writeFile(t, filepath.Join(src, big), patternBytes(sizes[big], 6))
	read := withJobEvents(t)
	if _, raw, code := runJSONDispatch(t, "select", src, "--then", "move", filepath.Join(t.TempDir(), "dst"), "--yes", "--permanent", "--json"); code != 0 {
		t.Fatalf("cross-volume select move failed: code=%d raw=%s", code, raw)
	}
	events := read()
	wantEndings(t, events, "done", sizes)
	lastProgressTotals(t, events, 3, 3000+(6<<20))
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
		t.Error("the large cross-volume file reported no byte step before it ended")
	}
}

func TestProgressFilesSelectMoveFailedAndKept(t *testing.T) {
	t.Run("failed", func(t *testing.T) {
		isolateState(t)
		saved := sameVolumePath
		sameVolumePath = func(a, b string) bool { return false }
		defer func() { sameVolumePath = saved }()
		src := filepath.Join(t.TempDir(), "src")
		bad := filepath.Join(src, "bad.bin")
		writeFile(t, bad, patternBytes(100, 7))
		defer lockFile(t, bad)()
		read := withJobEvents(t)
		if _, _, code := runJSONDispatch(t, "select", src, "--then", "move", filepath.Join(t.TempDir(), "dst"), "--yes", "--permanent", "--json"); code == 0 {
			t.Fatal("cross-volume select move of an unreadable file reported success")
		}
		wantEndings(t, read(), "failed", map[string]int{"bad.bin": 100})
	})

	t.Run("kept", func(t *testing.T) {
		isolateState(t)
		saved := sameVolumePath
		sameVolumePath = func(a, b string) bool { return false }
		defer func() { sameVolumePath = saved }()
		src, sizes := progressTree(t)
		dst := filepath.Join(t.TempDir(), "dst")
		writeFile(t, filepath.Join(dst, "a.bin"), patternBytes(10, 9))
		read := withJobEvents(t)
		_, raw, code := runJSONDispatch(t, "select", src, "--then", "move", dst, "--yes", "--permanent", "--on-conflict", "keep", "--json")
		if code != 0 {
			t.Fatalf("select move keep failed: code=%d raw=%s", code, raw)
		}
		endings, omitted := fileEndings(t, read())
		if omitted != 0 || len(endings) != len(sizes) {
			t.Fatalf("listed %v, omitted %d, want %v", endings, omitted, sizes)
		}
		for name := range sizes {
			want := "done"
			if name == "a.bin" {
				want = "skipped"
			}
			if e := endings[name]; len(e) != 1 || e[0]["state"] != want {
				t.Errorf("%s: %v, want one %s entry", name, e, want)
			}
		}
	})
}
