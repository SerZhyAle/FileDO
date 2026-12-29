//go:build windows

package main

import (
	"bufio"
	"encoding/base64"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// rangesRun starts `read-text <args> --ranges-stdin --json` in this process.
// send writes one line of requests; next reads one answer line.
func rangesRun(t *testing.T, args ...string) (send func(string), next func() map[string]interface{}, end func() int) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, filepath.Join(dir, "state"))
	savedMode, savedOut, savedIn, savedNoHist := jsonOutputMode, jsonAnswerOut, readRangesInput, noHistoryFlag
	savedInterrupt := globalInterruptHandler
	resetRunOutcome()
	globalInterruptHandler = NewInterruptHandler()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	jsonOutputMode, jsonAnswerOut, readRangesInput, noHistoryFlag = true, outW, inR, true
	done := make(chan int, 1)
	go func() {
		line := append([]string{"read-text", "--ranges-stdin"}, args...)
		dispatchLine(line, NewHistoryLogger(line), false)
		finishRun()
		outW.Close()
		inR.Close()
		done <- globalExitCode
	}()
	answers := bufio.NewReader(outR)
	t.Cleanup(func() {
		inW.Close()
		jsonOutputMode, jsonAnswerOut, readRangesInput, noHistoryFlag = savedMode, savedOut, savedIn, savedNoHist
		globalInterruptHandler = savedInterrupt
		resetRunOutcome()
	})
	send = func(s string) {
		t.Helper()
		if _, err := io.WriteString(inW, s+"\n"); err != nil {
			t.Fatalf("send %q: %v", s, err)
		}
	}
	next = func() map[string]interface{} {
		t.Helper()
		raw, err := answers.ReadBytes('\n')
		if err != nil {
			t.Fatalf("no answer line: %v", err)
		}
		var m map[string]interface{}
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("answer %q: %v", raw, err)
		}
		return m
	}
	end = func() int {
		inW.Close()
		return <-done
	}
	return send, next, end
}

// FILEDO-1860.
func TestReadTextRangesOneHandle(t *testing.T) {
	file := filepath.Join(t.TempDir(), "boxes.bin")
	if err := os.WriteFile(file, []byte("\x00\x00\x00\x06ftyp0123456789"), 0o644); err != nil {
		t.Fatal(err)
	}
	send, next, end := rangesRun(t, file)
	open := next()
	if open["event"] != "open" || open["sizeBytes"] != float64(18) {
		t.Fatalf("open: %v", open)
	}
	ask := func(request, want string) map[string]interface{} {
		t.Helper()
		send(request)
		a := next() // arrives before the next request is written
		got, err := base64.StdEncoding.DecodeString(a["base64"].(string))
		if a["event"] != "range" || err != nil || string(got) != want {
			t.Fatalf("%q: %v", request, a)
		}
		return a
	}
	ask("\ufeff0 4", "\x00\x00\x00\x06")
	ask("4 4", "ftyp")
	if a := ask("-3", "789"); a["endOfFile"] != true || a["offset"] != float64(15) {
		t.Errorf("tail: %v", a)
	}

	// The handle is shared: the file may be written, and the next request sees it.
	if err := os.WriteFile(file, []byte("abcdef"), 0o644); err != nil {
		t.Fatalf("write beside the held handle: %v", err)
	}
	ask("1 2", "bc")

	send("")
	send("one two three")
	if a := next(); a["event"] != "error" || a["request"] != "one two three" || a["exitCode"] != float64(10) {
		t.Errorf("bad request: %v", a)
	}
	ask("0 1", "a") // the session goes on

	send("0 0") // a length of nothing
	next()
	code := make(chan int, 1)
	go func() { code <- end() }()
	final := next()
	numbers, _ := final["numbers"].(map[string]interface{})
	if numbers["requests"] != float64(7) || numbers["requestsFailed"] != float64(2) {
		t.Errorf("final numbers: %v", final)
	}
	if c := <-code; c != 10 || final["exitCode"] != float64(10) {
		t.Errorf("exit %d, answer %v", c, final["exitCode"])
	}
}

func TestReadTextRangesLockedFile(t *testing.T) {
	file := filepath.Join(t.TempDir(), "held.bin")
	if err := os.WriteFile(file, []byte("held"), 0o644); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(file)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)

	_, next, end := rangesRun(t, file)
	code := make(chan int, 1)
	var final map[string]interface{}
	go func() { code <- end() }()
	final = next()
	if final["reason"] != reasonFileInUse {
		t.Errorf("reason is %v: %v", final["reason"], final)
	}
	if c := <-code; c == 0 {
		t.Error("a locked file ended with exit 0")
	}
}

func TestReadTextRangesRefusals(t *testing.T) {
	for _, extra := range [][]string{{"b"}, {"--lines", "1"}, {"--offset", "1"}, {"--base64"}, {"--if-exists"}, {"--from-dir", "d"}} {
		if _, err := parseReadTextArgs(append([]string{"a", "--ranges-stdin"}, extra...)); err == nil {
			t.Errorf("--ranges-stdin took %v", extra)
		}
	}
	if _, err := parseReadTextArgsMode([]string{"--ranges-stdin"}, false); err == nil {
		t.Error("select --then took --ranges-stdin")
	}
	for line, want := range map[string]bool{
		"read-text a --ranges-stdin":   true,
		"nohist rtext -ranges-stdin a": true,
		"read-text a":                  false,
		"read-text -- --ranges-stdin":  false,
		"tail a --jsonl":               true,
		"tail a --ranges-stdin":        false,
		"copy a b --ranges-stdin":      false,
	} {
		if got := wantsStreamJSONL(strings.Fields(line)); got != want {
			t.Errorf("%q: %v, want %v", line, got, want)
		}
	}
}
