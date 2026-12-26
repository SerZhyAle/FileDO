//go:build windows

package fileholders

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"golang.org/x/sys/windows"
)

// findSelf is FindAll that does not leave the test process out.
func findSelf(t *testing.T, files ...string) ([]Holder, []string, error) {
	t.Helper()
	return findAll(files, 0, list)
}

func holdsSelf(holders []Holder) *Holder {
	for i := range holders {
		if holders[i].PID == uint32(os.Getpid()) {
			return &holders[i]
		}
	}
	return nil
}

func testFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "held.txt")
	if err := os.WriteFile(path, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHeldFileNamedAndReleasedFileEmpty(t *testing.T) {
	path := testFile(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	holders, refused, err := findSelf(t, path)
	f.Close()
	if err != nil || len(refused) != 0 {
		t.Fatalf("held: err=%v refused=%v", err, refused)
	}
	h := holdsSelf(holders)
	if h == nil || h.Name == "" || h.Path == "" || h.Session == nil {
		t.Fatalf("held file not fully named: %+v", holders)
	}
	holders, refused, err = findSelf(t, path)
	if err != nil || len(refused) != 0 || len(holders) != 0 {
		t.Fatalf("released: holders=%+v refused=%v err=%v", holders, refused, err)
	}
}

// A held file is one question to Windows, not two (FILEDO-1186).
func TestTheHolderIsNamedByOneQuestion(t *testing.T) {
	path := testFile(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	asked := 0
	old := getRmList
	defer func() { getRmList = old }()
	getRmList = func(a ...uintptr) (uintptr, uintptr, error) { asked++; return old(a...) }
	holders, _, err := findSelf(t, path)
	if err != nil || holdsSelf(holders) == nil {
		t.Fatalf("holders=%+v err=%v", holders, err)
	}
	if asked != 1 {
		t.Errorf("Windows was asked %d times", asked)
	}
}

func TestMissingFileHasNoHolder(t *testing.T) {
	holders, err := Find(filepath.Join(t.TempDir(), "absent.txt"))
	if err != nil || len(holders) != 0 {
		t.Fatalf("holders=%+v err=%v", holders, err)
	}
}

func TestFolderIsRefusedAndItsFilesAreNot(t *testing.T) {
	path := testFile(t)
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	dir := filepath.Dir(path)
	holders, refused, err := findSelf(t, dir, path)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(refused, []string{dir}) {
		t.Fatalf("refused=%v", refused)
	}
	if holdsSelf(holders) == nil {
		t.Fatalf("holder of the file lost: %+v", holders)
	}
}

func TestRefusedLookupIsIsolatedAndOtherErrorsFail(t *testing.T) {
	files := []string{"a", "b", "bad", "c", "d"}
	_, refused, err := findAll(files, 0, func(batch []string) ([]processInfo, error) {
		if slices.Contains(batch, "bad") {
			return nil, rmError("list", uintptr(windows.ERROR_ACCESS_DENIED))
		}
		return nil, nil
	})
	if err != nil || !slices.Equal(refused, []string{"bad"}) {
		t.Fatalf("refused=%v err=%v", refused, err)
	}
	_, _, err = findAll(files, 0, func([]string) ([]processInfo, error) {
		return nil, rmError("start", uintptr(windows.ERROR_WRITE_FAULT))
	})
	if err == nil {
		t.Fatal("a failed lookup came back as an answer")
	}
}
