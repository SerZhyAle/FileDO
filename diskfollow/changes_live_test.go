package diskfollow

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The live run of FILEDO-1026: the sequence of evidence/journal-reasons.txt in a
// scratch folder of a real volume. It runs only when asked for:
// FILEDO_LIVE_FOLDERS names the scratch folders, separated by ";".
func TestLiveFolderChanges(t *testing.T) {
	list := os.Getenv("FILEDO_LIVE_FOLDERS")
	if list == "" {
		t.Skip("FILEDO_LIVE_FOLDERS is not set")
	}
	for _, scratch := range filepath.SplitList(list) {
		dir, err := os.MkdirTemp(scratch, "live1026-")
		must(t, err)
		defer os.RemoveAll(dir)
		sums := NewSums(dir)
		f := Open(context.Background(), &Disk{Root: filepath.VolumeName(dir) + `\`, Folder: dir},
			Options{Changes: sums.Add, Log: t.Logf})
		must(t, f.Poll())
		step := func(what string, act func() error) {
			must(t, act())
			time.Sleep(200 * time.Millisecond)
			must(t, f.Poll())
			t.Logf("%s:", what)
			for _, l := range sums.Take() {
				t.Logf("  %s created %d deleted %d changed %d movedIn %d movedOut %d bytes %d",
					l.Path, l.Created, l.Deleted, l.Changed, l.MovedIn, l.MovedOut, l.Bytes)
			}
		}
		one, two := filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt")
		sub := filepath.Join(dir, "sub")
		moved := filepath.Join(sub, "two.txt")
		step("create a file of 5 bytes", func() error { return os.WriteFile(one, []byte("hello"), 0o644) })
		step("write 11 bytes over it", func() error { return os.WriteFile(one, []byte("hello again"), 0o644) })
		step("rename it", func() error { return os.Rename(one, two) })
		step("make a folder", func() error { return os.Mkdir(sub, 0o755) })
		step("move the file into it", func() error { return os.Rename(two, moved) })
		step("delete the file", func() error { return os.Remove(moved) })
		step("delete the folder", func() error { return os.Remove(sub) })
	}
}
