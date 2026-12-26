//go:build windows

package fileident

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func read(path string) Facts { return Read(path, path) }

func write(t *testing.T, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestDownloadMark(t *testing.T) {
	path := write(t, "got.txt", []byte("hello"))
	stream := "[ZoneTransfer]\r\nZoneId=3\r\nReferrerUrl=https://private.example/a\r\nHostUrl=https://private.example/b\r\n"
	if err := os.WriteFile(path+":Zone.Identifier", []byte(stream), 0o644); err != nil {
		t.Skipf("no alternate data streams here: %v", err)
	}
	f := read(path)
	if f.Mark == nil || !f.Mark.Present || f.Mark.ZoneID == nil || *f.Mark.ZoneID != 3 {
		t.Fatalf("mark = %+v", f.Mark)
	}
	out, err := json.Marshal(f.Mark)
	if err != nil {
		t.Fatal(err)
	}
	if all := string(out) + f.Mark.String(); strings.Contains(all, "private.example") {
		t.Fatalf("an address of the mark leaked: %s", all)
	}
}

func TestTextFile(t *testing.T) {
	f := read(write(t, "plain.exe", []byte("just words")))
	if f.Binary != nil || f.Mark != nil {
		t.Fatalf("binary = %+v, mark = %+v", f.Binary, f.Mark)
	}
	if f.Access == nil || f.Access.Unverified != "" || len(f.Access.Read) == 0 || len(f.Access.Change) == 0 {
		t.Fatalf("access = %+v", f.Access)
	}
	t.Log(f.Access)
}

func TestRunningExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	f := read(exe)
	want := map[string]string{"amd64": "x64", "386": "x86", "arm64": "ARM64"}[runtime.GOARCH]
	if f.Binary == nil || f.Binary.Kind != KindProgram || f.Binary.Architecture != want || len(f.Binary.Unverified) != 0 {
		t.Fatalf("binary = %+v", f.Binary)
	}
	if f.Mark == nil || f.Mark.Present {
		t.Fatalf("mark = %+v", f.Mark)
	}
}

func TestSystemLibraryHasVersion(t *testing.T) {
	f := read(filepath.Join(os.Getenv("SystemRoot"), "System32", "kernel32.dll"))
	if f.Binary == nil || f.Binary.Kind != KindLibrary || f.Binary.FileVersion == "" || f.Binary.ProductVersion == "" ||
		f.Binary.FileVersionText == "" || f.Binary.ProductVersionText == "" {
		t.Fatalf("binary = %+v", f.Binary)
	}
}

func TestTruncatedHeader(t *testing.T) {
	f := read(write(t, "cut.exe", []byte("MZ\x90\x00\x03")))
	if f.Binary == nil || f.Binary.Unverified["architecture"] == "" {
		t.Fatalf("binary = %+v", f.Binary)
	}
	if !strings.Contains(f.Binary.String(), CouldNotVerify) || f.Access == nil {
		t.Fatalf("card = %s, access = %+v", f.Binary, f.Access)
	}
}
