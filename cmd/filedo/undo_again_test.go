package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// An undo killed after it put the files back and before it noted that: the
// next undo of the run must see them as restored, not as conflicts.
func TestUndoAfterAnUndoCutShort(t *testing.T) {
	cases := []struct {
		name string
		args func(d string) []string
	}{
		{"delete", func(d string) []string { return []string{"delete", d + `\a.txt`, d + `\b.txt`, "--yes", "--json"} }},
		{"delete-folder", func(d string) []string { return []string{"delete", d + `\sub`, "--yes", "--json"} }},
		{"move", func(d string) []string {
			return []string{"move", d + `\a.txt`, d + `\b.txt`, d + `\out\`, "--yes", "--json"}
		}},
		{"move-replace", func(d string) []string {
			return []string{"move", d + `\a.txt`, "to", d + `\b.txt`, "--replace", "--yes", "--json"}
		}},
		{"copy-replace", func(d string) []string {
			return []string{"copy", d + `\a.txt`, d + `\b.txt`, "--replace", "--json"}
		}},
	}
	for _, c := range cases {
		for _, touched := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/touched=%v", c.name, touched), func(t *testing.T) {
				d, _ := setupUndoTestEnv(t)
				old := time.Now().Add(-48 * time.Hour).Truncate(time.Second)
				files := map[string]string{`a.txt`: "first file", `b.txt`: "the second file", `sub\c.txt`: "third"}
				for n, text := range files {
					p := filepath.Join(d, n)
					_ = os.MkdirAll(filepath.Dir(p), 0o755)
					if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
						t.Fatal(err)
					}
					_ = os.Chtimes(p, old, old)
				}
				_ = os.Chtimes(filepath.Join(d, "sub"), old, old)

				ans, raw, code := runJSONDispatch(t, c.args(d)...)
				if code != 0 || ans.Undo == nil {
					t.Fatalf("command: code=%d raw=%s", code, raw)
				}
				id := ans.Undo.RunID
				st, err := loadUndoRun(id)
				if err != nil {
					t.Fatal(err)
				}
				before, err := os.ReadFile(st.Path)
				if err != nil {
					t.Fatal(err)
				}
				if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(id), "--json"); code != 0 {
					t.Fatalf("first undo: code=%d raw=%s", code, raw)
				}
				if err := os.WriteFile(st.Path, before, 0o644); err != nil { // the notes are gone
					t.Fatal(err)
				}
				if touched { // the user worked on after the first undo: theirs now
					for _, n := range []string{`a.txt`, `b.txt`, `sub`} {
						_ = os.Chtimes(filepath.Join(d, n), time.Now(), time.Now())
					}
				}
				ans, raw, code = runJSONDispatch(t, "undo", fmt.Sprint(id), "--json")
				if ok := code == 0 && ans.Status == "done"; ok == touched {
					t.Fatalf("second undo: code=%d raw=%s", code, raw)
				}
				for n, text := range files {
					if got, _ := os.ReadFile(filepath.Join(d, n)); string(got) != text {
						t.Errorf("%s = %q, want %q", n, got, text)
					}
				}
			})
		}
	}
}

// A restore killed between its two renames leaves the newer version under a
// side name; the next undo puts the previous one back and clears the side name.
func TestUndoClearsTheSideNameOfARestoreCutShort(t *testing.T) {
	d, _ := setupUndoTestEnv(t)
	a, b := filepath.Join(d, "a.txt"), filepath.Join(d, "b.txt")
	_ = os.WriteFile(a, []byte("newer text"), 0o644)
	_ = os.WriteFile(b, []byte("older"), 0o644)
	ans, raw, code := runJSONDispatch(t, "copy", a, b, "--replace", "--json")
	if code != 0 || ans.Undo == nil {
		t.Fatalf("copy: code=%d raw=%s", code, raw)
	}
	if err := os.Rename(b, undoSwapName(b, time.Now())); err != nil {
		t.Fatal(err)
	}
	other := b + ".filedo-undo-notes.txt"
	_ = os.WriteFile(other, []byte("mine"), 0o644)
	if _, raw, code := runJSONDispatch(t, "undo", fmt.Sprint(ans.Undo.RunID), "--json"); code != 0 {
		t.Fatalf("undo: code=%d raw=%s", code, raw)
	}
	if got, _ := os.ReadFile(b); string(got) != "older" {
		t.Errorf("b.txt = %q, want the previous version", got)
	}
	left, _ := filepath.Glob(b + ".filedo-undo-*")
	if len(left) != 1 || left[0] != other {
		t.Errorf("left beside the file: %v, want only %s", left, other)
	}
}

func TestUndoWavePathsOverlap(t *testing.T) {
	w := newUndoWavePaths()
	w.add(`C:\d\one\a.txt`, "")
	w.add(`C:\d\two`)
	for p, want := range map[string]bool{
		"": false, `C:\d\one\a.txt`: true, `c:\D\ONE\A.TXT`: true, `C:\d\one`: true, `C:\d`: true, `C:\`: true,
		`C:\d\two\x\y`: true, `C:\d\two2`: false, `C:\d\one\b.txt`: false, `C:\d\one\a.txt2`: false, `E:\d\one`: false,
	} {
		if got := w.overlaps(p); got != want {
			t.Errorf("overlaps(%q) = %v, want %v", p, got, want)
		}
	}
}

func TestRenamesInTurn(t *testing.T) {
	for _, slowAt := range []int{-1, 0, 2, 9} {
		var mu sync.Mutex
		items, seen, running, most := make([]int, 10), map[int]int{}, 0, 0
		for i := range items {
			items[i] = i
		}
		renamesInTurn(4, items, nil, func(i, it int) {
			mu.Lock()
			running++
			most = max(most, running)
			mu.Unlock()
			if i == slowAt {
				time.Sleep(renameSlowAfter + 20*time.Millisecond)
			} else if i > slowAt && slowAt >= 0 {
				time.Sleep(5 * time.Millisecond)
			}
			mu.Lock()
			running--
			if i == it {
				seen[i]++
			}
			mu.Unlock()
		})
		for i := range items {
			if seen[i] != 1 {
				t.Errorf("slow at %d: item %d ran %d times", slowAt, i, seen[i])
			}
		}
		if side := slowAt >= 0 && slowAt < 9; (most > 1) != side {
			t.Errorf("slow at %d: up to %d at once", slowAt, most)
		}
	}
	ran := 0
	renamesInTurn(4, make([]int, 5), func() bool { return ran == 2 }, func(int, int) { ran++ })
	if ran != 2 {
		t.Errorf("a stop after two left %d done", ran)
	}
}

func TestHeldNoticesNameEachFolderOnce(t *testing.T) {
	var n folderNotices
	if n.keep(`C:\nowhere\a`) {
		t.Fatal("a message was kept although nobody gathers")
	}
	first, second := n.hold(), n.hold()
	for _, d := range []string{`C:\nowhere\a`, `c:\NOWHERE\A`, `C:\nowhere\b`} {
		if !n.keep(d) {
			t.Errorf("%s was not kept", d)
		}
	}
	first()
	if len(n.folders) != 2 {
		t.Errorf("kept %v after the first of two ended, want two folders", n.folders)
	}
	second()
	if n.holders != 0 || n.folders != nil || n.keep(`C:\nowhere\c`) {
		t.Errorf("still gathering after the end: %+v", n.folders)
	}
}
