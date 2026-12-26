//go:build windows

package shadowcopy

import (
	"bytes"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestParseTime(t *testing.T) {
	got, err := parseTime("20261223101112.500000+120")
	want := time.Date(2026, 12, 23, 8, 11, 12, 500e6, time.UTC)
	if err != nil || !got.Equal(want) {
		t.Fatalf("got %v, %v; want %v", got, err, want)
	}
	if _, err := parseTime(""); err == nil {
		t.Fatal("an empty value was read as a time")
	}
}

// TestLive makes a real copy, so it runs only when a variable names the drive
// (for example I:) and only for an administrator. It never takes C:.
func TestLive(t *testing.T) {
	drive := strings.ToUpper(os.Getenv("FILEDO_SHADOW_DRIVE"))
	if drive == "" {
		t.Skip("FILEDO_SHADOW_DRIVE is not set")
	}
	if len(drive) != 2 || drive[1] != ':' || drive == "C:" {
		t.Fatalf("a drive other than C: is needed, got %q", drive)
	}
	volume, err := VolumeName(drive + `\`)
	if err != nil {
		t.Fatal(err)
	}
	before, err := List(volume)
	if err != nil {
		t.Fatal(err)
	}
	space, err := SpaceOf(volume)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("copies before %d, space %+v", len(before), space)
	// Older copies must not be pushed out by a test.
	if len(before) > 0 {
		t.Skip("the drive has copies already")
	}

	dir, err := os.MkdirTemp(drive+`\`, "filedo-shadow-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	want := make([]byte, 1<<20)
	_, _ = rand.Read(want)
	path := filepath.Join(dir, "locked.bin")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	// No sharing at all: nobody else can open it.
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	var n uint32
	if err := windows.WriteFile(h, want, &n, nil); err != nil {
		t.Fatal(err)
	}
	if err := windows.FlushFileBuffers(h); err != nil {
		t.Fatal(err)
	}
	if f, err := os.Open(path); err == nil {
		f.Close()
		t.Fatal("the file is not locked")
	}

	start := time.Now()
	made, err := Make(drive + `\`)
	if err != nil {
		t.Fatal(err)
	}
	removed := false
	defer func() {
		if !removed {
			if err := Remove(made.ID); err != nil {
				t.Errorf("LEFT BEHIND %s: %v", made.ID, err)
			}
		}
	}()
	t.Logf("made %s in %v, provider %s", made.ID, time.Since(start), made.Provider)
	if !strings.EqualFold(made.Provider, SystemProvider) || !strings.EqualFold(made.Volume, volume) {
		t.Errorf("unexpected copy %+v", made)
	}
	if made.Made.Before(start.Add(-2*time.Second)) || made.Made.After(time.Now().Add(2*time.Second)) {
		t.Errorf("time of the copy %v, started %v", made.Made, start)
	}
	f, err := os.Open(made.Device + path[2:])
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(f)
	f.Close()
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("read %d bytes from the copy, equal %v, %v", len(got), bytes.Equal(got, want), err)
	}
	if err := Remove(made.ID); err != nil {
		t.Fatal(err)
	}
	removed = true
	after, err := List(volume)
	if err != nil || len(after) != len(before) {
		t.Fatalf("copies after %d, before %d, %v", len(after), len(before), err)
	}
	t.Logf("copies after %d", len(after))
}
