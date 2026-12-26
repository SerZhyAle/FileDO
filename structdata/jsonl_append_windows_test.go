package structdata

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestAppendKeepsEncodingAndEOL(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.jsonl")
	utf16le := func(s string) string {
		raw, err := EncodeBytes(s, FileMeta{Encoding: "utf-16le", BOM: true, TrailingNewline: strings.HasSuffix(s, "\n")})
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	for name, c := range map[string]struct{ before, after string }{
		"empty":   {"", "{\"a\":1}\n"},
		"no eol":  {"{}", "{}\n{\"a\":1}\n"},
		"crlf":    {"{}\r\n", "{}\r\n{\"a\":1}\r\n"},
		"bom":     {"\xEF\xBB\xBF", "\xEF\xBB\xBF{\"a\":1}\n"},
		"utf16le": {utf16le("{}\r\n{}"), utf16le("{}\r\n{}\r\n{\"a\":1}\r\n")},
	} {
		if err := os.WriteFile(path, []byte(c.before), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := AppendJSONL(ctx, path, AppendOptions{}, []byte(" { \"a\": 1 }\n")); err != nil {
			t.Fatal(name, err)
		}
		if got, _ := os.ReadFile(path); string(got) != c.after {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func TestAppendRefusals(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "a.jsonl")
	for _, bad := range []string{"", "  ", "{", "{\n}", "{} {}", "\"\xff\""} {
		if err := AppendJSONL(ctx, path, AppendOptions{}, []byte("{}"), []byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused record created the file")
	}
	if err := os.WriteFile(path, []byte("ab\x00cd"), 0o600); err != nil {
		t.Fatal(err)
	}
	var binary *BinaryError
	if err := AppendJSONL(ctx, path, AppendOptions{}, []byte("{}")); !errors.As(err, &binary) {
		t.Error("binary file:", err)
	}
}

func TestAppendLockedFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.jsonl")
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := AppendJSONL(cancelled, path, AppendOptions{}, []byte("{}")); !errors.Is(err, context.Canceled) {
		t.Error("cancel:", err)
	}
	// A second handle holding the lock keeps the appender out.
	holder, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	unlock := lockWhole(t, holder)
	defer unlock()
	if err := AppendJSONL(context.Background(), path, AppendOptions{RetryLocked: 30 * time.Millisecond}, []byte("{}")); !errors.Is(err, ErrLocked) {
		t.Error("locked:", err)
	}
}

func TestAppendConcurrent(t *testing.T) {
	const writers, each = 8, 25
	path := filepath.Join(t.TempDir(), "a.jsonl")
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range each {
				record := fmt.Sprintf(`{"w":%d,"i":%d,"pad":"%s"}`, w, i, strings.Repeat("x", 500*w))
				if err := AppendJSONL(context.Background(), path, AppendOptions{}, []byte(record)); err != nil {
					t.Error(err)
					return
				}
			}
		}()
	}
	wg.Wait()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	res, err := QueryJSONL(context.Background(), f, QueryOptions{})
	if err != nil || res.DamagedCount != 0 || res.TotalMatched != writers*each {
		t.Fatalf("%v: matched %d, damaged %d", err, res.TotalMatched, res.DamagedCount)
	}
	seen := map[string]bool{}
	for _, r := range res.Rows {
		seen[r.Object.Members[0].Value.Raw+"/"+r.Object.Members[1].Value.Raw] = true
	}
	if len(seen) != writers*each {
		t.Error("lost or merged records:", len(seen))
	}
}

func lockWhole(t *testing.T, f *os.File) func() {
	t.Helper()
	var o windows.Overlapped
	h := windows.Handle(f.Fd())
	if err := windows.LockFileEx(h, windows.LOCKFILE_EXCLUSIVE_LOCK, 0, math.MaxUint32, math.MaxUint32, &o); err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.UnlockFileEx(h, 0, math.MaxUint32, math.MaxUint32, &o) }
}
