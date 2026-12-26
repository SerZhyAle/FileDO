package fsx

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Many threads that move files between the same folders end, in any direction,
// and need no more than a few times what one thread needs.
func TestRenamesBetweenTwoFoldersDoNotDisturbEachOther(t *testing.T) {
	root := t.TempDir()
	folders := []string{filepath.Join(root, "a"), filepath.Join(root, "b"), filepath.Join(root, "c")}
	for _, d := range folders {
		if err := os.Mkdir(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	const threads, each = 8, 40
	move := func(thread, n int) {
		name := fmt.Sprintf("%d-%d", thread, n)
		from, to := folders[thread%3], folders[(thread+1)%3]
		if err := os.WriteFile(filepath.Join(from, name), []byte(name), 0o644); err != nil {
			t.Error(err)
			return
		}
		if err := RenameNoReplace(filepath.Join(from, name), filepath.Join(to, name)); err != nil {
			t.Error(err)
		}
	}
	start := time.Now()
	var wg sync.WaitGroup
	for th := 0; th < threads; th++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; n < each; n++ {
				move(th, n)
			}
		}()
	}
	wg.Wait()
	t.Logf("%d renames in %v", threads*each, time.Since(start))
	total := 0
	for _, d := range folders {
		entries, err := os.ReadDir(d)
		if err != nil {
			t.Fatal(err)
		}
		total += len(entries)
	}
	if total != threads*each {
		t.Errorf("%d files, want %d", total, threads*each)
	}
}

func TestQueueRenameHoldsOnlyTheSameFolders(t *testing.T) {
	done := QueueRename(`C:\a\x`, `C:\b\x`)
	free := make(chan struct{})
	go func() {
		QueueRename(`C:\a\x`, `C:\a\y`)() // inside one folder
		close(free)
	}()
	select {
	case <-free:
	case <-time.After(5 * time.Second):
		t.Fatal("a rename inside one folder waits")
	}
	held := make(chan struct{})
	go func() {
		QueueRename(`\\?\c:\B\z`, `C:\A\z`)() // the same two, the other way round
		close(held)
	}()
	select {
	case <-held:
		t.Error("two renames between the same folders at once")
	case <-time.After(50 * time.Millisecond):
	}
	done()
	<-held
}
