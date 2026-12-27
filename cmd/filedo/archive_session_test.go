//go:build windows

package main

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"context"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// rawZipEntry is an entry whose record may say something else than its data.
type rawZipEntry struct {
	name     string
	body     []byte
	deflated bool
	claim    int64 // recorded size; 0 is the true one
	flags    uint16
	badCRC   bool
}

func writeRawZip(t *testing.T, path string, entries ...rawZipEntry) {
	t.Helper()
	var out bytes.Buffer
	w := zip.NewWriter(&out)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Store, Flags: e.flags, CRC32: crc32.ChecksumIEEE(e.body), UncompressedSize64: uint64(len(e.body))}
		data := e.body
		if e.deflated {
			var packed bytes.Buffer
			d, err := flate.NewWriter(&packed, flate.BestCompression)
			if err != nil {
				t.Fatal(err)
			}
			_, _ = d.Write(e.body)
			_ = d.Close()
			h.Method, data = zip.Deflate, packed.Bytes()
		}
		if e.claim > 0 {
			h.UncompressedSize64 = uint64(e.claim)
		}
		if e.badCRC {
			h.CRC32 ^= 1
		}
		h.CompressedSize64 = uint64(len(data))
		p, err := w.CreateRaw(h)
		if err == nil {
			_, err = p.Write(data)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
}

func sessionArchiveFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "target"), 0o700); err != nil {
		t.Fatal(err)
	}
	large := bytes.Repeat([]byte("0123456\n"), int(sessionMaxFile/8)+1)
	entries := []rawZipEntry{
		{name: "stored.txt", body: []byte("one\r\ntwo\nthree\r\n")},
		{name: "dir/deflated.txt", body: bytes.Repeat([]byte("a line of text <&>\n"), 200), deflated: true},
		{name: "bom.txt", body: []byte("\xef\xbb\xbf\xd0\xbf\nlast")},
		{name: "cp1251.txt", body: []byte{0xCF, 0xF0, 0xE8, 0xE2, 0xE5, 0xF2}},
		{name: "broken-chars.txt", body: []byte("ok \xff\xfe ok")},
		{name: "empty.txt"},
		{name: "folder/"},
		{name: "binary.bin", body: []byte{0x89, 'P', 'N', 'G', 0, 1, 2}},
		{name: "damaged.txt", body: []byte("the CRC is wrong"), badCRC: true},
		{name: "encrypted.txt", body: []byte("cipher"), flags: 1},
		{name: "large.txt", body: large, deflated: true},
		{name: "says-little.txt", body: large, deflated: true, claim: 10},
		{name: "says-much.txt", body: []byte("short"), deflated: true, claim: sessionMaxFile},
		{name: "says-huge.txt", body: []byte("short"), deflated: true, claim: 1 << 40},
		{name: "../outside.txt", body: []byte("a name to refuse on disk only")},
	}
	writeRawZip(t, filepath.Join(root, "a.zip"), entries...)
	writeRawZip(t, filepath.Join(root, "target", "t.zip"), entries[0])
	writeRawZip(t, filepath.Join(root, "locked.zip"), entries[0])
	if err := os.WriteFile(filepath.Join(root, "not.zip"), []byte("not a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "names.txt"), []byte("stored.txt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, filepath.Join(root, "linked"), filepath.Join(root, "target"))
	return root
}

// The answer made without a child is the command's own, field by field.
func TestSessionArchiveParity(t *testing.T) {
	root := sessionArchiveFixture(t)
	state := t.TempDir()
	whole := filepath.Join(root, "a.zip")
	for _, argv := range [][]string{
		{"archive", "extract", "a.zip", "--entry", "stored.txt", "--text"},
		{"archive", "extract", whole, "--entry=dir/deflated.txt", "--text", "nohist"},
		{"archive", "extract", whole, "--entry", `dir\deflated.txt`, "--base64"},
		{"archive", "extract", "a.zip", "--entry", "bom.txt", "--text", "--encoding", "utf-8"},
		{"archive", "extract", "a.zip", "--entry", "cp1251.txt", "--text", "--encoding=windows-1251"},
		{"archive", "extract", "a.zip", "--entry", "empty.txt", "--text"},
		{"archive", "extract", "a.zip", "--entry", "empty.txt", "--base64"},
		{"archive", "extract", "a.zip", "--entry", "binary.bin", "--base64", "--max-bytes", "1KB"},
		{"archive", "extract", "a.zip", "--entry", "../outside.txt", "--text"},
		{"archive", "extract", "a.zip", "--entry", "stored.txt", "--entry", "dir/deflated.txt", "--entry", "stored.txt", "--text"},
		{"archive", "extract", "a.zip", "--entry", "stored.txt", "--entry", "binary.bin", "--base64"},
	} {
		cli := exec.Command(filedoExe, append([]string{"--json", "--no-history"}, argv...)...)
		cli.Dir = root
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+state)
		want, err := cli.Output()
		if err != nil {
			t.Fatalf("cli %v: %v (%s)", argv, err, want)
		}
		ans, handled := tryInProcess(context.Background(), argv, root)
		if !handled {
			t.Errorf("%v: left to a child", argv)
			continue
		}
		got, _ := mcpAnswerResult(ans)["structuredContent"].(json.RawMessage)
		if !reflect.DeepEqual(steadyAnswer(t, got), steadyAnswer(t, want)) {
			t.Errorf("%v:\n got %s\nwant %s", argv, got, want)
		}
	}
}

// Every error, every form that writes and every place where a read can hang
// belongs to a child.
func TestSessionArchiveLeavesToChild(t *testing.T) {
	root := sessionArchiveFixture(t)
	name, err := windows.UTF16PtrFromString(filepath.Join(root, "locked.zip"))
	if err != nil {
		t.Fatal(err)
	}
	locked, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(locked)

	leaves := func(args ...string) {
		t.Helper()
		argv := append([]string{"archive"}, args...)
		if ans, handled := tryInProcess(context.Background(), argv, root); handled {
			t.Errorf("%v: answered without a child: %+v", argv, ans)
		}
	}
	for _, entry := range []string{"missing.txt", "folder/", "binary.bin", "damaged.txt", "encrypted.txt", "large.txt",
		"says-little.txt", "says-much.txt", "says-huge.txt"} {
		leaves("extract", "a.zip", "--entry", entry, "--text")
		leaves("extract", "a.zip", "--entry", "stored.txt", "--entry", entry, "--text", "--max-bytes", "64MB")
		if entry != "binary.bin" {
			leaves("extract", "a.zip", "--entry", entry, "--base64", "--max-bytes", "64MB")
		}
	}
	for _, path := range []string{"not.zip", "locked.zip", "missing.zip", "target", `linked\t.zip`, `\\no-such-server\share\a.zip`} {
		leaves("extract", path, "--entry", "stored.txt", "--text")
	}
	leaves("extract", "a.zip", "--entry", "stored.txt", "--text", "--max-bytes", "1")
	leaves("extract", "a.zip", "--entry", "stored.txt", "--text", "--base64")
	leaves("extract", "a.zip", "--entry", "broken-chars.txt", "--text", "--encoding", "utf-8")
	leaves("extract", "a.zip", "--entry", "stored.txt", "--text", "--dry-run")
	leaves("extract", "a.zip", "--entries-from", "names.txt", "--text")
	leaves("extract", "a.zip", "--entry", "stored.txt", "--out", "out.txt")
	leaves("extract", "a.zip", "--entry", "stored.txt", "--out", "out.txt", "--text")
	leaves("extract", "a.zip", "to", "out")
	leaves("list", "a.zip")
	leaves("test", "a.zip")
	leaves("add", "a.zip", "names.txt")
	leaves("a.zip")
	leaves()
	for _, made := range []string{"out", "out.txt"} {
		if _, err := os.Lstat(filepath.Join(root, made)); !os.IsNotExist(err) {
			t.Errorf("%s was written inside the resident process: %v", made, err)
		}
	}

	four := make([]string, 0, 12)
	for range 5 { // each entry is under its limit, the call is not
		four = append(four, "--entry", "full.txt")
	}
	writeRawZip(t, filepath.Join(root, "full.zip"), rawZipEntry{name: "full.txt", body: make([]byte, sessionMaxFile), deflated: true})
	leaves(append([]string{"extract", "full.zip", "--base64", "--max-bytes", "64MB"}, four...)...)
	if _, handled := tryInProcess(context.Background(), []string{"archive", "extract", "full.zip", "--base64", "--entry", "full.txt"}, root); !handled {
		t.Error("an entry of exactly the limit was left to a child")
	}

	saved := sessionMaxArchive
	defer func() { sessionMaxArchive = saved }()
	sessionMaxArchive = 64
	leaves("extract", "a.zip", "--entry", "stored.txt", "--text")
}

// The bytes unpacked are bounded by what is read, not only by what is recorded.
func TestCopyZipEntryStopsAfterTheRecordedSize(t *testing.T) {
	root := sessionArchiveFixture(t)
	zr, err := zip.OpenReader(filepath.Join(root, "a.zip"))
	if err != nil && !errors.Is(err, zip.ErrInsecurePath) {
		t.Fatal(err)
	}
	defer zr.Close()
	f := findArchiveEntry(zr.File, "says-little.txt")
	rc, err := f.Open()
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if n, err := copyZipEntry(io.Discard, rc, f); n > 11 || err == nil {
		t.Errorf("unpacked %d bytes, %v; want at most 11 and an error", n, err)
	}
	// The same without the check of the zip reader itself.
	if n, err := copyZipEntry(io.Discard, strings.NewReader(strings.Repeat("x", 1000)), f); n != 11 || !errors.Is(err, errArchiveContent) {
		t.Errorf("copied %d bytes, %v; want 11 and a content error", n, err)
	}
}

func TestSessionArchiveStopAndPanic(t *testing.T) {
	root := sessionArchiveFixture(t)
	argv := []string{"archive", "extract", "a.zip", "--entry", "stored.txt", "--text"}
	stopped, stop := context.WithCancel(context.Background())
	stop()
	if ans, handled := tryInProcess(stopped, argv, root); !handled || ans.Status != "stopped" || ans.ExitCode != 16 {
		t.Errorf("stopped: handled=%v %+v", handled, ans)
	}
	late, release := context.WithTimeout(context.Background(), 0)
	defer release()
	if ans, handled := tryInProcess(late, argv, root); !handled || ans.Reason != reasonTimeout {
		t.Errorf("timed out: handled=%v %+v", handled, ans)
	}
	saved := inspectOpen
	defer func() { inspectOpen = saved }()
	inspectOpen = func(string) (*os.File, error) { panic("test") }
	if _, handled := tryInProcess(context.Background(), argv, root); handled {
		t.Error("a panic was answered in-process")
	}
}

// `read_archive` can only read: a value stays the value of its flag, a writing
// option is not an argument, and one of --text and --base64 is always there.
func TestMcpReadArchiveOnlyReads(t *testing.T) {
	root := sessionArchiveFixture(t)
	t.Chdir(root)
	whole := filepath.Join(root, "a.zip")
	for _, c := range []struct {
		arguments map[string]interface{}
		want      []string
	}{
		{map[string]interface{}{"path": "a.zip", "entry": "stored.txt"},
			[]string{"archive", "extract", whole, "--entry=stored.txt", "--text", "nohist"}},
		{map[string]interface{}{"path": "a.zip", "entry": []string{"--out=x", "nohist"}, "encoding": "utf-8", "base64": false},
			[]string{"archive", "extract", whole, "--entry=--out=x", "--entry=nohist", "--encoding=utf-8", "--text", "nohist"}},
		{map[string]interface{}{"path": "a.zip", "entry": []string{"binary.bin"}, "base64": true, "max-bytes": "2MB"},
			[]string{"archive", "extract", whole, "--entry=binary.bin", "--max-bytes=2MB", "--base64", "nohist"}},
	} {
		if line, err := mcpTestLine(t, "read_archive", c.arguments); err != nil || !slices.Equal(line, c.want) {
			t.Errorf("%v: %q %v, want %q", c.arguments, line, err, c.want)
		}
	}
	for _, name := range []string{"out", "to", "replace", "entries-from", "permanent", "dry-run", "text"} {
		if line, err := mcpTestLine(t, "read_archive", map[string]interface{}{"path": "a.zip", "entry": "a", name: "x"}); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("read_archive takes %q: %q %v", name, line, err)
		}
	}
	for _, arguments := range []map[string]interface{}{{"path": "a.zip"}, {"entry": "a"}, {"path": "a.zip", "entry": ""}, {"path": `C:\`, "entry": "a"}} {
		if line, err := mcpTestLine(t, "read_archive", arguments); err == nil {
			t.Errorf("read_archive accepts %v: %q", arguments, line)
		}
	}
	// An empty list names nothing to read; the command refuses it, and no file is made.
	line, err := mcpTestLine(t, "read_archive", map[string]interface{}{"path": "a.zip", "entry": []string{}})
	if err == nil && (strings.Contains(strings.Join(line, " "), "--out") || !slices.Contains(line, "--text")) {
		t.Errorf("no entry: %q", line)
	}
}
