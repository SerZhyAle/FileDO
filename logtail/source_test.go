//go:build windows

package logtail

import (
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// replace renames a new file over the log, as a program that saves its file does.
func (x *tail) replace(s string) {
	x.t.Helper()
	write(x.t, x.path+".new", []byte(s), os.O_TRUNC)
	if err := os.Rename(x.path+".new", x.path); err != nil {
		x.t.Fatalf("the log could not be replaced while it was followed: %v", err)
	}
}

func TestReplacedByRename(t *testing.T) {
	x := start(t, []byte("old\n"), Options{})
	if x.tl.f.guard == nil {
		t.Skip("this volume grants no oplock")
	}
	x.replace("a\nb\n")
	x.look()
	x.want("a", "b")
	x.add("c\n") // takes the guard off
	x.look()
	x.want("c")
	x.replace("d\n")
	x.look()
	x.want("d")
}

// What was written since the last look is handed over although the file is gone.
func TestReplacedWithUnreadLines(t *testing.T) {
	x := start(t, []byte("old\n"), Options{})
	if x.tl.f.guard == nil {
		t.Skip("this volume grants no oplock")
	}
	x.add("unread\nhalf")
	x.tl.f.waitGuard(t)
	x.tl.f.watch()
	x.replace("new\n")
	x.look()
	x.want("unread", "half", "new")
}

func (s *source) waitGuard(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
		s.mu.Lock()
		off := s.guard == nil
		s.mu.Unlock()
		if off {
			return
		}
	}
	t.Fatal("a write did not take the guard off")
}

func TestOpenedAloneByAnother(t *testing.T) {
	x := start(t, []byte("old\n"), Options{})
	if x.tl.f.guard == nil {
		t.Skip("this volume grants no oplock")
	}
	p, _ := windows.UTF16PtrFromString(x.path)
	h, err := windows.CreateFile(p, windows.FILE_APPEND_DATA, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("the log could not be opened alone while it was followed: %v", err)
	}
	f := os.NewFile(uintptr(h), x.path)
	if _, err := f.WriteString("one\n"); err != nil {
		t.Fatal(err)
	}
	x.look()
	x.want()
	f.Close()
	x.look()
	x.want("one")
	x.add("two\n")
	x.look()
	x.want("two")
}

// The writer goes on for a moment in the file it has renamed.
func TestRenamedAndStillWritten(t *testing.T) {
	x := start(t, []byte("old\n"), Options{})
	w, err := openForAppend(x.path)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if err := os.Rename(x.path, x.path+".1"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.WriteString("late\n"); err != nil {
		t.Fatal(err)
	}
	x.look()
	x.want("late")
	if _, err := w.WriteString("later\n"); err != nil {
		t.Fatal(err)
	}
	write(t, x.path, []byte("new\n"), 0)
	x.look()
	x.want("later", "new")
}

func openForAppend(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(p, windows.FILE_APPEND_DATA, shareAll, nil, windows.OPEN_EXISTING, 0, 0)
	return os.NewFile(uintptr(h), path), err
}
