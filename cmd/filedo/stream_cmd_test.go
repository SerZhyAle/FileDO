//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// streamOut is a standard output the test can read while the verb still runs.
type streamOut struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *streamOut) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *streamOut) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitFor returns once the output holds text; it fails after two seconds.
func (s *streamOut) waitFor(t *testing.T, text string) {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if strings.Contains(s.String(), text) {
			return
		}
	}
	t.Errorf("no %q in %s", text, s.String())
}

// runStreamForTest runs one line in process in machine mode. act runs beside it;
// stop asks the run to end, as Ctrl+C does.
func runStreamForTest(t *testing.T, line []string, act func(out *streamOut, stop func())) (lines []map[string]interface{}, code int) {
	t.Helper()
	resetRunOutcome()
	oldJSON, oldOut, oldIH := jsonOutputMode, jsonAnswerOut, globalInterruptHandler
	out := &streamOut{}
	jsonOutputMode, jsonAnswerOut = true, out
	ih := newInterruptHandlerNoSignals()
	globalInterruptHandler = ih
	defer func() {
		jsonOutputMode, jsonAnswerOut, globalInterruptHandler = oldJSON, oldOut, oldIH
		resetRunOutcome()
	}()
	done := make(chan struct{})
	if act != nil {
		go func() { defer close(done); act(out, ih.Interrupt) }()
	} else {
		close(done)
	}
	line = append(line, "nohist")
	_ = dispatchLine(line, NewHistoryLogger(append([]string{"filedo"}, line...)), false)
	finishRun()
	<-done
	for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
		m := map[string]interface{}{}
		if err := json.Unmarshal([]byte(l), &m); err != nil {
			t.Fatalf("line %q does not parse alone: %v", l, err)
		}
		lines = append(lines, m)
	}
	return lines, globalExitCode
}

func TestWatchCommandStream(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a.txt"), filepath.Join(dir, "b.txt")
	lines, code := runStreamForTest(t, []string{"watch", dir, "--jsonl", "--debounce", "0", "--duration", "1500ms"},
		func(out *streamOut, _ func()) {
			out.waitFor(t, `"start"`)
			_ = os.WriteFile(a, []byte("1"), 0o644)
			out.waitFor(t, `"created"`)
			_ = os.WriteFile(a, []byte("22"), 0o644)
			out.waitFor(t, `"modified"`)
			_ = os.Rename(a, b)
			out.waitFor(t, `"renamed"`)
			_ = os.Remove(b)
			out.waitFor(t, `"deleted"`)
		})
	if code != 0 {
		t.Fatalf("a --duration that ran out: exit %d, %v", code, lines)
	}
	last := lines[len(lines)-1]
	data, _ := last["data"].(map[string]interface{})
	if last["command"] != "watch" || data == nil || data["renamed"].(float64) != 1 {
		t.Fatalf("the last line is not the answer: %v", last)
	}
}

func TestTailCommandFiltersThroughReplacement(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "a.log")
	if err := os.WriteFile(log, []byte("ERR old\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines, code := runStreamForTest(t, []string{"tail", log, "--jsonl", "--contains", "ERR", "--pattern", "^WARN"},
		func(out *streamOut, stop func()) {
			defer stop()
			out.waitFor(t, `"start"`)
			f, err := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
			if err != nil {
				t.Error(err)
				return
			}
			_, _ = f.WriteString("skip\nERR one\n")
			_ = f.Close()
			out.waitFor(t, "ERR one")
			_ = os.Rename(log, log+".1")
			_ = os.WriteFile(log, []byte("WARN two\n"), 0o644)
			out.waitFor(t, "WARN two")
		})
	if code != 16 {
		t.Fatalf("a stop by the caller: exit %d, %v", code, lines)
	}
	text := ""
	for _, l := range lines {
		if l["event"] == "line" {
			text += l["text"].(string) + ";"
		}
	}
	if text != "ERR one;WARN two;" {
		t.Fatalf("lines: %q", text)
	}
}

func TestStreamCommandAnswers(t *testing.T) {
	dir := t.TempDir()
	for _, c := range []struct {
		line []string
		code int
	}{
		{[]string{"watch", dir, "--duration", "100ms"}, 0},
		{[]string{"watch", filepath.Join(dir, "none")}, 11},
		{[]string{"tail", filepath.Join(dir, "none")}, 11},
		{[]string{"tail", dir, "--pattern", "("}, 10},
		{[]string{"watch"}, 10},
		{[]string{"watch", dir, "--what"}, 10},
	} {
		lines, code := runStreamForTest(t, c.line, nil)
		if code != c.code || len(lines) != 1 {
			t.Errorf("%v: exit %d, want %d, %v", c.line, code, c.code, lines)
		}
	}
	if !wantsStreamJSONL([]string{"nohist", "tail", "x", "--jsonl"}) || wantsStreamJSONL([]string{"copy", "tail", "--jsonl"}) {
		t.Error("wantsStreamJSONL")
	}
}
