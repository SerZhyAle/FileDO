package diskvolume

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"filedo/shadowcopy"

	"golang.org/x/sys/windows"
)

func TestOpenPathWithID(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	h, err := openPath(path, windows.FILE_READ_ATTRIBUTES, 0)
	if err != nil {
		t.Fatal(err)
	}
	id, err := IDOf(h)
	windows.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	if h, err = openPathWithID(path, id, windows.FILE_READ_ATTRIBUTES); err != nil {
		t.Fatal(err)
	}
	windows.CloseHandle(h)
	id[0]++
	if h, err = openPathWithID(path, id, windows.FILE_READ_ATTRIBUTES); err == nil {
		windows.CloseHandle(h)
		t.Fatal("another id was accepted")
	}
}

// TestLiveOpenInCopy makes a real shadow copy, so it runs only for an
// administrator when FILEDO_SHADOW_DRIVE names a drive other than C: that has
// no copies.
func TestLiveOpenInCopy(t *testing.T) {
	drive := strings.ToUpper(os.Getenv("FILEDO_SHADOW_DRIVE"))
	if drive == "" {
		t.Skip("FILEDO_SHADOW_DRIVE is not set")
	}
	if len(drive) != 2 || drive[1] != ':' || drive == "C:" {
		t.Fatalf("a drive other than C: is needed, got %q", drive)
	}
	if err := EnableBackupPrivilege(); err != nil {
		t.Fatal(err)
	}
	volume, err := shadowcopy.VolumeName(drive + `\`)
	if err != nil {
		t.Fatal(err)
	}
	if before, err := shadowcopy.List(volume); err != nil || len(before) > 0 {
		t.Skipf("the drive has copies or they cannot be listed: %d, %v", len(before), err)
	}
	dir, err := os.MkdirTemp(drive+`\`, "filedo-locked-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path, other := filepath.Join(dir, "file"), filepath.Join(dir, "other-name")
	if err := os.WriteFile(path, []byte("contents"), 0o600); err != nil {
		t.Fatal(err)
	}
	// ReFS has no hard links; there only one name is checked.
	linked := os.Link(path, other) == nil
	h, err := openPath(path, windows.FILE_READ_ATTRIBUTES, 0)
	if err != nil {
		t.Fatal(err)
	}
	id, err := IDOf(h)
	windows.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}

	made, err := shadowcopy.Make(drive + `\`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := shadowcopy.Remove(made.ID); err != nil {
			t.Errorf("LEFT BEHIND %s: %v", made.ID, err)
		}
	}()
	if byID, err := OpenByID(made.Device+`\`, id, windows.FILE_GENERIC_READ); err != nil {
		t.Logf("by id: refused, %v", err)
	} else {
		windows.CloseHandle(byID)
		t.Log("by id: works")
	}
	rel := path[2:]
	if byPath, err := openPathWithID(made.Device+rel, id, windows.FILE_GENERIC_READ); err != nil {
		t.Errorf("by path: %v", err)
	} else {
		windows.CloseHandle(byPath)
	}
	in, err := OpenInCopy(made.Device, rel, id, windows.FILE_GENERIC_READ)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(in), "copy")
	defer f.Close()
	names, err := Names(in, made.Device+`\`)
	if err != nil || !slices.Contains(names, rel) || (linked && !slices.Contains(names, other[2:])) {
		t.Errorf("names %v, %v", names, err)
	}
	if sd, err := Descriptor(in); err != nil || len(sd) < 20 {
		t.Errorf("descriptor: %d bytes, %v", len(sd), err)
	}
	if got, err := io.ReadAll(f); err != nil || string(got) != "contents" {
		t.Errorf("%q %v", got, err)
	}
}
