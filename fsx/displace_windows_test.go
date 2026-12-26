package fsx

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// FILEDO-1402: a file that is written over keeps its rights and creation time,
// whether the old one is moved away first or replaced by the rename.
func TestANewFileKeepsTheRightsOfTheOneItReplaces(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	for _, displaced := range []bool{true, false} {
		dir := t.TempDir()
		path := filepath.Join(dir, "Private.txt")
		if err := os.WriteFile(path, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command("icacls", path, "/inheritance:r", "/grant", "*"+user.User.Sid.String()+":F").CombinedOutput(); err != nil {
			t.Fatalf("icacls: %s", out)
		}
		want := dacl(t, path)
		p, err := CreatePartial(path)
		if err != nil {
			t.Fatal(err)
		}
		defer p.Abort()
		if _, err := p.Write([]byte("new")); err != nil {
			t.Fatal(err)
		}
		if err := p.SyncAndClose(time.Time{}); err != nil {
			t.Fatal(err)
		}
		if displaced {
			// Another file on its way to the bin changes nothing; the name counts
			// without its case.
			if err := BeforeDisplaced(filepath.Join(dir, "other.txt")); err != nil {
				t.Fatal(err)
			}
			if dacl(t, p.PartialPath()) == want {
				t.Fatal("rights taken from a file that was not displaced")
			}
			if err := BeforeDisplaced(filepath.Join(dir, "PRIVATE.TXT")); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
		}
		if err := p.Commit(time.Time{}, !displaced); err != nil {
			t.Fatal(err)
		}
		if got := dacl(t, path); got != want {
			t.Errorf("displaced %v:\n got %s\nwant %s", displaced, got, want)
		}
		livePartialsMu.Lock()
		if n := len(livePartials); n != 0 {
			t.Errorf("%d partials still noted", n)
		}
		livePartialsMu.Unlock()
	}
}
