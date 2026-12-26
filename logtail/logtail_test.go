//go:build windows

package logtail

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// The tests call look directly, so none of them waits for a poll.
type tail struct {
	t     *testing.T
	path  string
	tl    *Tailer
	lines []Line
}

func write(t *testing.T, path string, b []byte, flag int) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|flag, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.Write(b); err != nil {
		t.Fatal(err)
	}
}

func start(t *testing.T, content []byte, o Options) *tail {
	t.Helper()
	x := &tail{t: t, path: filepath.Join(t.TempDir(), "app.log")}
	write(t, x.path, content, os.O_TRUNC)
	o.Path = x.path
	tl, err := Open(o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tl.Close() })
	tl.emit = func(l Line) error { x.lines = append(x.lines, l); return nil }
	x.tl = tl
	return x
}

func (x *tail) add(s string) { x.t.Helper(); write(x.t, x.path, []byte(s), os.O_APPEND) }

func (x *tail) look() {
	x.t.Helper()
	if err := x.tl.look(context.Background()); err != nil {
		x.t.Fatal(err)
	}
}

func (x *tail) want(texts ...string) {
	x.t.Helper()
	x.look()
	var got []string
	for _, l := range x.lines {
		got = append(got, l.Text)
	}
	x.lines = nil
	if !reflect.DeepEqual(got, texts) {
		x.t.Fatalf("lines = %q, want %q", got, texts)
	}
}

func TestOnlyNewLinesOrAll(t *testing.T) {
	x := start(t, []byte("old\r\n"), Options{})
	x.add("new\r\n\n")
	x.want("new", "")

	all := start(t, []byte("old\n"), Options{FromStart: true})
	all.add("new\n")
	all.want("old", "new")
}

func TestLineInTwoPiecesOnce(t *testing.T) {
	x := start(t, nil, Options{})
	x.add("hal")
	x.want()
	x.add("f\r")
	x.want()
	x.add("\n")
	x.want("half")
}

func TestRotationByRename(t *testing.T) {
	x := start(t, nil, Options{})
	x.add("one\n")
	x.want("one")
	x.add("two\nunfinished")
	if err := os.Rename(x.path, x.path+".1"); err != nil {
		t.Fatalf("rename while followed: %v", err)
	}
	x.want("two")
	write(t, x.path+".1", []byte(" end"), os.O_APPEND) // the writer still holds the old name
	x.want()
	write(t, x.path, []byte("three\n"), os.O_EXCL)
	x.want("unfinished end", "three")
}

func TestRotationByDeleteAndCreate(t *testing.T) {
	x := start(t, nil, Options{})
	x.add("last")
	if err := os.Remove(x.path); err != nil {
		t.Fatalf("delete while followed: %v", err)
	}
	x.want()
	write(t, x.path, []byte("first\n"), os.O_EXCL)
	x.want("last", "first")
}

// A delete without POSIX semantics keeps the name taken while a handle is open.
func TestDeletePendingReleasesTheName(t *testing.T) {
	x := start(t, nil, Options{})
	x.add("last\n")
	ptr, err := windows.UTF16PtrFromString(x.path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(ptr, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	remove := byte(1)
	err = windows.SetFileInformationByHandle(h, windows.FileDispositionInfo, &remove, 1)
	windows.CloseHandle(h)
	if err != nil {
		t.Fatal(err)
	}
	x.want("last")
	write(t, x.path, []byte("first\n"), os.O_EXCL)
	x.want("first")
}

func TestTruncation(t *testing.T) {
	x := start(t, nil, Options{})
	x.add("a long first line\n")
	x.want("a long first line")
	write(t, x.path, []byte("short\n"), os.O_TRUNC)
	x.want("short")
}

func encode(order binary.AppendByteOrder, s string) []byte {
	var b []byte
	for _, u := range utf16.Encode([]rune(s)) {
		b = order.AppendUint16(b, u)
	}
	return b
}

func TestEncodingsWithSplitCharacters(t *testing.T) {
	const text = "ключ 𝄞 \u0a00\r\nnext\n" // U+0A00 holds the byte of a line feed
	cases := map[string][]byte{
		"utf-8":     []byte(text),
		"utf-8 bom": []byte("\ufeff" + text),
		"utf-16le":  encode(binary.LittleEndian, "\ufeff"+text),
		"utf-16be":  encode(binary.BigEndian, "\ufeff"+text),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			x := start(t, nil, Options{})
			for _, c := range raw { // one byte at a time splits every character and mark
				write(t, x.path, []byte{c}, os.O_APPEND)
				x.look()
			}
			x.want("ключ 𝄞 \u0a00", "next")
		})
	}
}

func TestStartAtEndOfUTF16(t *testing.T) {
	old := encode(binary.LittleEndian, "\ufeffold\n")
	next := encode(binary.LittleEndian, "new\n")
	x := start(t, append(old, next[0]), Options{}) // half a code unit is there already
	write(t, x.path, next[1:], os.O_APPEND)
	x.want("new")
}

func TestFiltersJoinedWithOr(t *testing.T) {
	x := start(t, nil, Options{Contains: []string{"ERROR"}, Patterns: []string{`code=\d+`}})
	x.add("ERROR x\nfine\ny code=7\ncode=none\n")
	x.want("ERROR x", "y code=7")

	if _, err := Open(Options{Path: x.path, Patterns: []string{"("}}); err == nil {
		t.Fatal("a bad pattern was accepted")
	}
}

func TestOverLongLineCutAndMarked(t *testing.T) {
	exact := strings.Repeat("e", MaxLine)
	x := start(t, nil, Options{})
	x.add(exact + "\r\n")
	x.look()
	x.add(strings.Repeat("a", MaxLine-1) + "ж" + strings.Repeat("b", 2*MaxLine))
	x.look()
	x.add("tail\nafter\n")
	x.look()
	want := []Line{{Text: exact}, {Text: strings.Repeat("a", MaxLine-1), Truncated: true}, {Text: "after"}}
	if !reflect.DeepEqual(x.lines, want) {
		for _, l := range x.lines {
			t.Logf("len=%d truncated=%v", len(l.Text), l.Truncated)
		}
		t.Fatal("wrong lines")
	}
}

func TestMissingFile(t *testing.T) {
	_, err := Open(Options{Path: filepath.Join(t.TempDir(), "none.log")})
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v, want os.ErrNotExist", err)
	}
}

func TestStopLeavesNoHandle(t *testing.T) {
	x := start(t, nil, Options{Poll: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := make(chan string, 8)
	done := make(chan error, 1)
	go func() {
		done <- x.tl.Run(ctx, func(l Line) error { seen <- l.Text; return nil })
	}()
	x.add("whole\nrest")
	recv := func(want string) {
		t.Helper()
		select {
		case got := <-seen:
			if got != want {
				t.Fatalf("line = %q, want %q", got, want)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("no line %q", want)
		}
	}
	recv("whole")
	cancel()
	recv("rest")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	ptr, err := windows.UTF16PtrFromString(x.path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(ptr, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatalf("a handle is still open: %v", err)
	}
	windows.CloseHandle(h)
}

// Truncated and written again beyond the old position: the size alone looks like growth.
func TestRefilledPastTheOldPosition(t *testing.T) {
	x := start(t, []byte("old\n"), Options{})
	x.add("one\n")
	x.want("one")
	write(t, x.path, []byte("a longer first line\nsecond\n"), os.O_TRUNC)
	x.want("a longer first line", "second")
	x.add("third\n")
	x.want("third")
	write(t, x.path, []byte("another first line that is longer than all of them before\n"), os.O_TRUNC)
	x.want("another first line that is longer than all of them before")
}

// A writer that puts new lines over its closing tag has not begun a new file.
func TestClosingTagWrittenOver(t *testing.T) {
	x := start(t, []byte("<log>\n<e>1</e>\n</log>"), Options{})
	f, err := os.OpenFile(x.path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte("<e>2</e>\n<e>3</e>\n</log>"), 15); err != nil {
		t.Fatal(err)
	}
	x.look()
	for _, l := range x.lines {
		if l.Text == "<log>" || l.Text == "<e>1</e>" {
			t.Fatalf("the log was handed over from the start again: %v", x.lines)
		}
	}
}
