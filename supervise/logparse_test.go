package supervise

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestCollectorLinesTailAndSplitWrites(t *testing.T) {
	var log bytes.Buffer
	c := newCollector(&log, 0, 2, 0, nil)
	for _, part := range []string{"one\r\ntw", "o\nbuild fai", "led\nlast"} {
		_, _ = c.Write([]byte(part))
	}
	c.finish()
	if got := strings.Join(c.tailLines(), "|"); got != "build failed|last" {
		t.Fatalf("tail = %q", got)
	}
	if c.errCount != 1 || c.errorsHit[0] != (ErrorLine{Line: 3, Text: "build failed"}) {
		t.Fatalf("errors = %d %+v", c.errCount, c.errorsHit)
	}
	if log.String() != "one\r\ntwo\nbuild failed\nlast" || c.truncated {
		t.Fatalf("log = %q truncated = %v", log.String(), c.truncated)
	}
}

func TestCollectorCapsLogButKeepsParsing(t *testing.T) {
	var log bytes.Buffer
	c := newCollector(&log, 6, 0, 1, nil)
	n, err := c.Write([]byte("abc\ndefgh\nerror one\nerror two\n"))
	if err != nil || n != 30 {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if log.String() != "abc\nde" || !c.truncated {
		t.Fatalf("log = %q truncated = %v", log.String(), c.truncated)
	}
	if c.errCount != 2 || len(c.errorsHit) != 1 || c.errorsHit[0].Line != 3 {
		t.Fatalf("errors = %d %+v", c.errCount, c.errorsHit)
	}
}

func TestCollectorBoundsALongLine(t *testing.T) {
	c := newCollector(io.Discard, 0, 0, 0, nil)
	_, _ = c.Write(bytes.Repeat([]byte("x"), 3*maxLineBytes))
	_, _ = c.Write([]byte("\nnext\n"))
	if tail := c.tailLines(); len(tail) != 2 || len(tail[0]) != maxLineBytes || tail[1] != "next" {
		t.Fatalf("tail lengths wrong: %d lines", len(tail))
	}
}

func TestErrorPatterns(t *testing.T) {
	c := newCollector(io.Discard, 0, 0, 0, nil)
	for _, line := range []string{
		"main.go:3: error: x", "Program.cs(1,2): error CS0103: y", "--- FAIL: TestX", "FAIL\tfiledo/x",
		"panic: boom", "TypeError: z", "System.NullReferenceException: n", "error[E0308]: mismatched",
		"npm ERR! code 1", "Traceback (most recent call last):", "fatal: not a git repository",
		"0 errors, 3 failed", "10 errors", "error 0x80070005",
	} {
		if !c.isError(line) {
			t.Errorf("not matched: %q", line)
		}
	}
	for _, line := range []string{
		"    0 Error(s)", "0 errors", "0 failed", "FAIL 0", "Passed!  - Failed:     0, Passed:     5",
		"errors: 0", "ok  filedo/x", "errorlevel checked",
	} {
		if c.isError(line) {
			t.Errorf("matched: %q", line)
		}
	}
}

func TestCustomPatterns(t *testing.T) {
	custom, err := compilePatterns([]string{`^BOOM`})
	if err != nil {
		t.Fatal(err)
	}
	if !newCollector(io.Discard, 0, 0, 0, custom).isError("BOOM here") {
		t.Error("custom pattern ignored")
	}
	if _, err := compilePatterns([]string{`(`}); !errors.Is(err, ErrBadPattern) {
		t.Errorf("err = %v", err)
	}
}

func TestMovedPatternsCompile(t *testing.T) {
	if len(builtinPatterns()) == 0 {
		t.Fatal("builtinPatterns is empty")
	}
	for i, re := range builtinPatterns() {
		if re == nil {
			t.Fatalf("builtinPatterns[%d] is nil", i)
		}
	}
	if benignCounts.Get() == nil {
		t.Fatal("benignCounts is nil")
	}
}
