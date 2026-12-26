package statedir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// holdFile opens path with the given sharing and lets go after d.
func holdFile(t *testing.T, path string, share uint32, d time.Duration) {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, share, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { time.Sleep(d); windows.CloseHandle(h); close(done) }()
	t.Cleanup(func() { <-done })
}

func TestBusyStateFileIsWaitedFor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.json")
	if err := os.WriteFile(path, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	holdFile(t, path, 0, 120*time.Millisecond)
	if data, err := ReadFile(path); err != nil || string(data) != "old" {
		t.Fatalf("read of a file held for a moment: %q, %v", data, err)
	}
	// A plain reader without delete sharing: the rename over it is refused.
	holdFile(t, path, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, 120*time.Millisecond)
	if err := WriteFileAtomic(path, []byte("new"), 0o600); err != nil {
		t.Fatalf("write while a reader holds the file: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != "new" {
		t.Fatalf("file holds %q", data)
	}
	holdFile(t, path, 0, 120*time.Millisecond)
	if err := WriteFileInPlace(path, []byte("n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(path); string(data) != "n" {
		t.Fatalf("file holds %q", data)
	}
}

func TestMissingAndRefusedStateFilesAnswerAtOnce(t *testing.T) {
	dir := t.TempDir()
	begun := time.Now()
	if _, err := ReadFile(filepath.Join(dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := ReadFile(dir); err == nil {
		t.Fatal("a folder was read")
	}
	ro := filepath.Join(dir, "ro.json")
	if err := os.WriteFile(ro, []byte("x"), 0o444); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(ro, 0o600)
	_ = WriteFileAtomic(ro, []byte("y"), 0o444) // either answer, but no wait
	if d := time.Since(begun); d > time.Second {
		t.Fatalf("waited %v for files that will not change", d)
	}
}
