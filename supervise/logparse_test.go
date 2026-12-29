package supervise

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"sync"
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

func referenceBuiltinIsError(text string) bool {
	rest := benignCounts.ReplaceAllString(text, " ")
	for _, re := range builtinPatterns() {
		if re.MatchString(rest) {
			return true
		}
	}
	return false
}

func TestMaybeBuiltinErrorParity(t *testing.T) {
	c := newCollector(io.Discard, 0, 0, 0, nil)
	cases := []string{
		"", "ok", "abc", "compiling main.go", "step 12345 done",
		"FAIL", "foo\tFAIL", "fail", "Failed", "FAILED", "failure", "failures",
		"error", "ERROR", "Errors", "myError", "MyException", "fatal", "FATAL",
		"panic:", "panic: runtime error", "not panic: mid",
		"npm ERR!", "npm ERR! code ELIFECYCLE", "x npm ERR!",
		"Traceback (most recent call last):", "  Traceback (most recent call last):",
		"0 errors", "0 Error(s)", "0 failed", "0 failures", "errors: 0", "failed=0", "FAIL 0",
		"0 errors, 1 failed", "0 failed, 2 errors", "10 errors", "error 0x80070005",
		"errorlevel checked", "failover ready", "exceptionally fast",
		"bad utf8 \xff\xfe error: boom", "bad utf8 \xff\xfe ok line",
		"npm 0 errors ERR!", "0 errors panic: not start",
	}
	for _, raw := range cases {
		valid := strings.ToValidUTF8(raw, "\uFFFD")
		want := referenceBuiltinIsError(valid)
		got := c.isError(valid)
		if got != want {
			t.Errorf("isError(%q) = %v, want %v", raw, got, want)
		}
		if want && !maybeBuiltinError([]byte(raw)) {
			t.Errorf("maybeBuiltinError([]byte(%q)) = false, want true", raw)
		}
	}
}

func TestCollectorAsyncBackpressure(t *testing.T) {
	var log bytes.Buffer
	// Write more chunks than analyzerQueueChunks so the bounded channel applies backpressure.
	// Cap log well below total bytes to verify log truncation stays exact while all lines are analyzed.
	const totalLines = 6000
	const logCap = 2048
	custom, err := compilePatterns([]string{`^CUSTOM_FAULT_\d+$`})
	if err != nil {
		t.Fatal(err)
	}
	c := newCollector(&log, logCap, 5, 10, custom)
	c.startAsync()

	var expectedLog bytes.Buffer
	var chunk bytes.Buffer
	expectedErrors := 0
	for i := 1; i <= totalLines; i++ {
		var line string
		switch i {
		case 10, 1500, 3000, 4500:
			line = fmt.Sprintf("src/a.go:%d: error: fault %d\r\n", i, i)
			expectedErrors++
		case 2000, 5000:
			line = fmt.Sprintf("CUSTOM_FAULT_%d\n", i)
			expectedErrors++
		default:
			line = fmt.Sprintf("line %05d normal build output padding 0123456789abcdef\n", i)
		}
		if expectedLog.Len() < logCap {
			rem := logCap - expectedLog.Len()
			if len(line) <= rem {
				expectedLog.WriteString(line)
			} else {
				expectedLog.WriteString(line[:rem])
			}
		}
		chunk.WriteString(line)
		// Flush every 5 KiB (~80+ chunks > analyzerQueueChunks=64) plus test split-line boundaries.
		if chunk.Len() >= 5*1024 {
			_, _ = c.Write(chunk.Bytes())
			chunk.Reset()
		}
	}
	// Trailing line without newline.
	chunk.WriteString("final-no-newline")
	_, _ = c.Write(chunk.Bytes())
	c.finish()
	c.finish() // idempotent

	if !c.truncated || log.String() != expectedLog.String() {
		t.Fatalf("log truncated=%v len=%d want len=%d", c.truncated, log.Len(), expectedLog.Len())
	}
	if c.errCount != expectedErrors || len(c.errorsHit) != expectedErrors {
		t.Fatalf("errors = %d (%d kept), want %d", c.errCount, len(c.errorsHit), expectedErrors)
	}
	wantLines := []int{10, 1500, 2000, 3000, 4500, 5000}
	for idx, wantLine := range wantLines {
		if c.errorsHit[idx].Line != wantLine {
			t.Fatalf("errorsHit[%d].Line = %d, want %d (%q)", idx, c.errorsHit[idx].Line, wantLine, c.errorsHit[idx].Text)
		}
	}
	tail := c.tailLines()
	if len(tail) != 5 || tail[4] != "final-no-newline" || !strings.HasPrefix(tail[3], "line 06000 ") {
		t.Fatalf("tail = %q", tail)
	}
}

func TestCollectorAsyncSplitStreams(t *testing.T) {
	var outLog, errLog bytes.Buffer
	outC := newCollector(&outLog, 0, 4, 10, nil)
	errC := outC.split(&errLog)
	outC.startAsync()
	errC.startAsync()

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 1; i <= 200; i++ {
			if i == 100 {
				_, _ = outC.Write([]byte("stdout.go:1: error: bad stdout\n"))
			} else {
				_, _ = outC.Write([]byte(fmt.Sprintf("out %d\n", i)))
			}
		}
	}()
	go func() {
		defer wg.Done()
		for i := 1; i <= 150; i++ {
			if i == 75 {
				_, _ = errC.Write([]byte("stderr.go:2: fatal: bad stderr\n"))
			} else {
				_, _ = errC.Write([]byte(fmt.Sprintf("err %d\n", i)))
			}
		}
	}()
	wg.Wait()
	outC.finish()
	errC.finish()

	if outC.errCount != 2 || len(outC.errorsHit) != 2 {
		t.Fatalf("errors = %d %+v", outC.errCount, outC.errorsHit)
	}
	seen := map[string]int{}
	for _, e := range outC.errorsHit {
		seen[e.Stream] = e.Line
	}
	if seen["stdout"] != 100 || seen["stderr"] != 75 {
		t.Fatalf("stream attribution = %+v, errors = %+v", seen, outC.errorsHit)
	}
	if len(outC.tailLines()) != 4 {
		t.Fatalf("tail len = %d", len(outC.tailLines()))
	}
}

func TestCollectorAsyncSealAndFinish(t *testing.T) {
	var log bytes.Buffer
	// Use a custom pattern so the analyzer does real work while seal races with Write.
	c := newCollector(&log, 0, 5, 5, []*regexp.Regexp{regexp.MustCompile(`error:\s+\d+`)})
	c.startAsync()

	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		payload := bytes.Repeat([]byte("normal output line\n"), 200)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = c.Write(payload)
			}
		}
	}()
	// Write a few chunks, then seal and finish while writer goroutine keeps calling Write.
	_, _ = c.Write([]byte("before seal error: 1\n"))
	c.seal()
	snapLen := log.Len()
	c.finish()
	close(stop)
	<-done

	if log.Len() != snapLen {
		t.Fatalf("log grew after seal: %d -> %d", snapLen, log.Len())
	}
	if c.errCount < 1 {
		t.Fatalf("expected error written before seal to be recorded, got %d", c.errCount)
	}
}
