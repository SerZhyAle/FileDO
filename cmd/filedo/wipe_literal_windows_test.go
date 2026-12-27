//go:build windows

package main

import (
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

// FILEDO-1723: a delete removes the entry the folder listed, also when os.Root
// would refuse its name or read it as a sibling's.
func TestLiteralNames_AreDeletedAsListed(t *testing.T) {
	for _, workers := range []int{1, 4} {
		dir := filepath.Join(t.TempDir(), "target")
		x := `\\?\` + dir + `\`
		for _, d := range []string{``, `d`, `d.`, `NUL`, `d.\sub `} {
			if err := os.Mkdir(x+d, 0o755); err != nil {
				t.Skipf("this volume does not take such names: %v", err)
			}
		}
		files := []string{`f`, `f.`, `f `, `aux`, `d\in`, `d\f.`, `d\NUL`, `d.\in`, `d.\NUL`, `d.\sub \trailing.`, `NUL\con`}
		for _, f := range files {
			if err := os.WriteFile(x+f, []byte("x"), 0o644); err != nil {
				t.Skipf("this volume does not take such names: %v", err)
			}
		}
		if err := os.Chmod(x+`d.\NUL`, 0o444); err != nil {
			t.Fatal(err)
		}
		// A junction with such a name is removed itself; its target stays.
		outside := t.TempDir()
		victim := filepath.Join(outside, "victim.txt")
		writeFile(t, victim, []byte("keep-me"))
		createTestJunction(t, x+`jj`, outside)
		if err := os.Rename(x+`jj`, x+`j.`); err != nil {
			t.Fatal(err)
		}

		root, _, _, _, err := openVerifiedRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		// One entry alone: its ordinary-spelled sibling stays.
		if err := removeEntryInRoot(root, x+`f.`, `f.`, false); err != nil {
			t.Errorf("remove f.: %v", err)
		}
		_ = root.Close()
		if _, err := os.Lstat(x + `f.`); !os.IsNotExist(err) {
			t.Errorf("f. is still there: %v", err)
		}
		if _, err := os.Lstat(x + `f`); err != nil {
			t.Errorf("f was taken for f.: %v", err)
		}

		var freed atomic.Int64
		if err := parallelRemoveAllCounted(dir, workers, nil, &freed); err != nil {
			t.Errorf("%d workers: %v", workers, err)
		}
		if _, err := os.Lstat(dir); !os.IsNotExist(err) {
			t.Errorf("%d workers: the folder is still there: %v", workers, err)
			_ = os.RemoveAll(x[:len(x)-1])
		}
		// One byte each; f. went first.
		if want := int64(len(files) - 1); freed.Load() != want {
			t.Errorf("%d workers: freed %d bytes, want %d", workers, freed.Load(), want)
		}
		if b, err := os.ReadFile(victim); err != nil || string(b) != "keep-me" {
			t.Errorf("%d workers: the junction's target was touched: %q (%v)", workers, b, err)
		}
	}
}
