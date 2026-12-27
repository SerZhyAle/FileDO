//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/engineclient"
	"filedo/statedir"
)

func TestEngineServeVerbMain(t *testing.T) {
	for _, args := range [][]string{
		{"engine"},
		{"engine", "info"},
		{"engine", "serve", "--help"},
		{"--no-history", "engine", "serve", "-?"},
		{`.\engine`},
	} {
		if _, handled := engineVerbMain(args); handled {
			t.Errorf("engineVerbMain(%v) unexpectedly handled", args)
		}
	}

	runVerb := func(args ...string) (string, string, int) {
		t.Helper()
		var outBuf, errBuf strings.Builder
		oldOut, oldErr := appCmdOut, appCmdErr
		appCmdOut, appCmdErr = &outBuf, &errBuf
		defer func() { appCmdOut, appCmdErr = oldOut, oldErr }()
		code, handled := engineVerbMain(args)
		if !handled {
			t.Fatalf("engineVerbMain(%v) was not handled", args)
		}
		return outBuf.String(), errBuf.String(), code
	}

	out, _, code := runVerb("--json", "engine", "serve")
	var resp appCmdResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 10 || resp.Reason != reasonUnsupportedJSON {
		t.Errorf("--json engine serve: exit %d, err %v, out %q", code, err, out)
	}

	ev := filepath.Join(t.TempDir(), "ev.jsonl")
	_, errOut, code := runVerb("--events", ev, "engine", "serve")
	if code != 10 || !strings.Contains(errOut, "--events") {
		t.Errorf("--events engine serve: exit %d, stderr %q", code, errOut)
	}

	for _, bad := range [][]string{
		{"engine", "serve", "--idle-timeout"},
		{"engine", "serve", "--idle-timeout", "0s"},
		{"engine", "serve", "--idle-timeout", "-5s"},
		{"engine", "serve", "--idle-timeout=nope"},
		{"engine", "serve", "--unknown-flag"},
		{"engine", "serve", "--", "extra"},
	} {
		_, _, code := runVerb(bad...)
		if code != 10 {
			t.Errorf("engineVerbMain(%v): exit %d, want 10", bad, code)
		}
	}
}

func TestEngineServeProtocolAndSchemaVersion(t *testing.T) {
	dir := t.TempDir()
	existing := filepath.Join(dir, "present.txt")
	if err := os.WriteFile(existing, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := &engineServer{
		idleTimeout: 10 * time.Second,
		out:         outW,
	}
	done := make(chan int, 1)
	go func() {
		code := srv.serve(inR, outW)
		_ = outW.Close()
		done <- code
	}()

	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	sendAndRead := func(line string) (engineclient.NDJSONFrame, []byte) {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write failed: %v", err)
		}
		if !sc.Scan() {
			t.Fatalf("stdout closed unexpectedly (err=%v) after %s", sc.Err(), line)
		}
		raw := append([]byte(nil), sc.Bytes()...)
		frame, err := engineclient.ParseNDJSONFrame(raw)
		if err != nil {
			t.Fatalf("ParseNDJSONFrame(%q) failed: %v", raw, err)
		}
		if frame.Kind != engineclient.FrameKindResult || frame.Result == nil {
			t.Fatalf("expected result frame, got %+v", frame)
		}
		return frame, raw
	}

	// Valid exists call with unknown extra field and relative path via workingDir.
	f, _ := sendAndRead(fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"r1","argv":["exists","present.txt","missing.txt","--resolve","--json","nohist"],"workingDir":%q,"unknownExtra":true}`, dir))
	if f.RequestID != "r1" || f.Result.ExitCode != 0 || f.Result.Verdict != engineclient.VerdictDone {
		t.Fatalf("r1 unexpected: %+v / %+v", f, f.Result)
	}
	if f.Result.Numbers["existingPaths"] != json.Number("1") || f.Result.Numbers["missingPaths"] != json.Number("1") {
		t.Fatalf("r1 numbers unexpected: %+v", f.Result.Numbers)
	}

	// In-process query processes.
	f, _ = sendAndRead(`{"schemaVersion":1,"kind":"call","requestId":"r2","argv":["query","processes","--limit","5","--json","nohist"]}`)
	if f.RequestID != "r2" || f.Result.Command != "query processes" || f.Result.ExitCode != 0 || f.Result.Verdict != engineclient.VerdictDone {
		t.Fatalf("r2 unexpected: %+v / %+v", f, f.Result)
	}

	// Malformed JSON, non-integer schemaVersion, higher-MAJOR and 0 refused cleanly as Not proven.
	refusals := []struct {
		line       string
		wantReason string
	}{
		{`{not json`, reasonBadArgument},
		{`{"schemaVersion":"1","kind":"call","requestId":"s1","argv":["exists","present.txt"]}`, reasonBadArgument},
		{`{"schemaVersion":1.5,"kind":"call","requestId":"s2","argv":["exists","present.txt"]}`, reasonBadArgument},
		{`{"schemaVersion":null,"kind":"call","requestId":"s3","argv":["exists","present.txt"]}`, reasonBadArgument},
		{`{"kind":"call","requestId":"s4","argv":["exists","present.txt"]}`, reasonBadArgument},
		{`{"schemaVersion":2,"kind":"call","requestId":"s5","argv":["exists","present.txt"]}`, "unsupported"},
		{`{"schemaVersion":99,"kind":"call","requestId":"s6","argv":["exists","present.txt"]}`, "unsupported"},
		{`{"schemaVersion":0,"kind":"call","requestId":"s7","argv":["exists","present.txt"]}`, "unsupported"},
		{`{"schemaVersion":1,"kind":"bogus","requestId":"s8"}`, "unsupported"},
		{`{"schemaVersion":1,"kind":"call","requestId":"s9","argv":[]}`, reasonBadArgument},
		{`{"schemaVersion":1,"kind":"call","requestId":"s10","argv":["engine","serve"]}`, reasonBadArgument},
		{fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"s11","argv":["exists","x"],"workingDir":%q}`, filepath.Join(dir, "no-such-dir")), "target-missing"},
	}
	for _, tc := range refusals {
		fr, _ := sendAndRead(tc.line)
		if fr.Result.Verdict != engineclient.VerdictNotProven || fr.Result.Reason != tc.wantReason {
			t.Errorf("line %s: verdict=%q reason=%q exit=%d, want Not proven / %q",
				tc.line, fr.Result.Verdict, fr.Result.Reason, fr.Result.ExitCode, tc.wantReason)
		}
	}

	// Cancel frame is accepted silently without emitting a result frame.
	if _, err := io.WriteString(inW, `{"schemaVersion":1,"kind":"cancel","requestId":"r1"}`+"\n"); err != nil {
		t.Fatal(err)
	}

	// 1,000 sequential small exists calls run in-process without child spawning.
	for i := 0; i < 1000; i++ {
		req := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"b%d","argv":["exists",%q,"--json","nohist"]}`, i, existing)
		if _, err := io.WriteString(inW, req+"\n"); err != nil {
			t.Fatalf("call %d write: %v", i, err)
		}
		if !sc.Scan() {
			t.Fatalf("call %d scan failed: %v", i, sc.Err())
		}
		var out struct {
			SchemaVersion int    `json:"schemaVersion"`
			Kind          string `json:"kind"`
			RequestID     string `json:"requestId"`
			ExitCode      int    `json:"exitCode"`
		}
		if err := json.Unmarshal(sc.Bytes(), &out); err != nil {
			t.Fatalf("call %d unmarshal: %v", i, err)
		}
		if out.SchemaVersion != 1 || out.Kind != "result" || out.RequestID != fmt.Sprintf("b%d", i) || out.ExitCode != 0 {
			t.Fatalf("call %d unexpected: %+v", i, out)
		}
	}

	_ = inW.Close()
	if code := <-done; code != 0 {
		t.Fatalf("serve exit code %d, want 0", code)
	}
}

func TestEngineServeSubprocessLifecycleAndIsolation(t *testing.T) {
	// Idle timeout exits cleanly with code 0 without closing stdin.
	idleDir := t.TempDir()
	idleCmd := exec.Command(filedoExe, "engine", "serve", "--idle-timeout", "250ms")
	idleCmd.Env = append(os.Environ(), statedir.EnvOverride+"="+idleDir)
	idleIn, err := idleCmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer idleIn.Close()
	if err := idleCmd.Start(); err != nil {
		t.Fatal(err)
	}
	idleDone := make(chan error, 1)
	go func() { idleDone <- idleCmd.Wait() }()
	select {
	case err := <-idleDone:
		if err != nil {
			t.Fatalf("idle timeout exited with error: %v (code %d)", err, idleCmd.ProcessState.ExitCode())
		}
	case <-time.After(5 * time.Second):
		_ = idleCmd.Process.Kill()
		t.Fatal("idle timeout did not exit within 5s")
	}

	// Start two concurrent resident sessions with distinct isolated FILEDO_STATE_DIRs.
	startSession := func(stateDir string) (*exec.Cmd, io.WriteCloser, *bufio.Scanner, *bytes.Buffer) {
		t.Helper()
		cmd := exec.Command(filedoExe, "engine", "serve", "--idle-timeout", "30s")
		cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatal(err)
		}
		var errBuf bytes.Buffer
		cmd.Stderr = &errBuf
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
		return cmd, in, sc, &errBuf
	}

	workA := t.TempDir()
	workB := t.TempDir()
	stateA := t.TempDir()
	stateB := t.TempDir()
	fileA := filepath.Join(workA, "alpha.txt")
	fileB := filepath.Join(workB, "beta.txt")
	if err := os.WriteFile(fileA, []byte("aaaa"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("bbbbbb"), 0o600); err != nil {
		t.Fatal(err)
	}

	cmdA, inA, scA, errA := startSession(stateA)
	cmdB, inB, scB, errB := startSession(stateB)

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	runPair := func(label string, in io.WriteCloser, sc *bufio.Scanner, workDir, wantFile, absentFile string) {
		defer wg.Done()
		// 1) In-process exists (relative path resolved against workingDir).
		req1 := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"%s-1","argv":["exists",%q,%q],"workingDir":%q}`+"\n",
			label, filepath.Base(wantFile), filepath.Base(absentFile), workDir)
		if _, err := io.WriteString(in, req1); err != nil {
			errs <- err
			return
		}
		if !sc.Scan() {
			errs <- fmt.Errorf("%s req1 scan failed: %v", label, sc.Err())
			return
		}
		f1, err := engineclient.ParseNDJSONFrame(sc.Bytes())
		if err != nil || f1.RequestID != label+"-1" || f1.Result.ExitCode != 0 ||
			f1.Result.Numbers["existingPaths"] != json.Number("1") || f1.Result.Numbers["missingPaths"] != json.Number("1") {
			errs <- fmt.Errorf("%s req1 unexpected: frame=%+v err=%v raw=%q", label, f1, err, sc.Text())
			return
		}

		// 2) Child-executed `info` honoring workingDir, --json, and default nohist.
		req2 := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"%s-2","argv":["info",%q],"workingDir":%q}`+"\n",
			label, filepath.Base(wantFile), workDir)
		if _, err := io.WriteString(in, req2); err != nil {
			errs <- err
			return
		}
		if !sc.Scan() {
			errs <- fmt.Errorf("%s req2 scan failed: %v", label, sc.Err())
			return
		}
		f2, err := engineclient.ParseNDJSONFrame(sc.Bytes())
		if err != nil || f2.RequestID != label+"-2" || f2.Result.ExitCode != 0 || f2.Result.Command != "info" {
			errs <- fmt.Errorf("%s req2 unexpected: frame=%+v err=%v raw=%q", label, f2, err, sc.Text())
			return
		}
	}

	wg.Add(2)
	go runPair("A", inA, scA, workA, fileA, fileB)
	go runPair("B", inB, scB, workB, fileB, fileA)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// Capture child handles before EOF so we can verify zero orphans after exit.
	childrenA := childrenOf(t, cmdA.Process.Pid)
	childrenB := childrenOf(t, cmdB.Process.Pid)
	_ = inA.Close()
	_ = inB.Close()
	if err := cmdA.Wait(); err != nil {
		t.Errorf("session A exit err: %v (stderr=%q)", err, errA.String())
	}
	if err := cmdB.Wait(); err != nil {
		t.Errorf("session B exit err: %v (stderr=%q)", err, errB.String())
	}
	for _, h := range append(childrenA, childrenB...) {
		if err := waitForObjectBounded(h, 5*time.Second); err != nil {
			t.Errorf("orphan child survived EOF shutdown: %v", err)
		}
	}

	// Default nohist: neither isolated state dir should have history.json.
	for name, sd := range map[string]string{"stateA": stateA, "stateB": stateB} {
		for _, file := range []string{"history.json", historyPendingName} {
			if _, err := os.Stat(filepath.Join(sd, file)); !os.IsNotExist(err) {
				t.Errorf("%s unexpectedly wrote %s (err=%v)", name, file, err)
			}
		}
	}
}

func waitForObjectBounded(h windows.Handle, timeout time.Duration) error {
	defer windows.CloseHandle(h)
	ms := uint32(timeout / time.Millisecond)
	ev, err := windows.WaitForSingleObject(h, ms)
	if err != nil {
		return err
	}
	if ev != windows.WAIT_OBJECT_0 {
		return fmt.Errorf("process handle did not signal within %s (status=%d)", timeout, ev)
	}
	return nil
}

func TestEngineServeManifestAdvertisement(t *testing.T) {
	raw, err := os.ReadFile("cli-commands.json")
	if err != nil {
		t.Fatalf("read cli-commands.json: %v", err)
	}
	m, err := engineclient.ParseManifest(raw)
	if err != nil {
		t.Fatalf("ParseManifest: %v", err)
	}
	if !m.HasOperation(engineclient.DefaultResidentVerb) {
		t.Fatalf("manifest does not advertise %q", engineclient.DefaultResidentVerb)
	}
	if !m.HasOption(engineclient.DefaultResidentVerb, "--idle-timeout") {
		t.Fatalf("manifest entry %q missing --idle-timeout option", engineclient.DefaultResidentVerb)
	}
}

func startEngineSubprocess(t *testing.T, stateDir string) (*exec.Cmd, io.WriteCloser, *bufio.Scanner, *bytes.Buffer) {
	t.Helper()
	cmd := exec.Command(filedoExe, "engine", "serve", "--idle-timeout", "30s")
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var errBuf bytes.Buffer
	cmd.Stderr = &errBuf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)
	t.Cleanup(func() {
		_ = in.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	})
	return cmd, in, sc, &errBuf
}

func TestEngineServeEventTailerPartialAndIndeterminate(t *testing.T) {
	evPath := filepath.Join(t.TempDir(), "ev.jsonl")
	tailer := &engineEventTailer{path: evPath}

	// Missing file returns nothing.
	if evs, err := tailer.poll(); err != nil || len(evs) != 0 {
		t.Fatalf("missing file poll: evs=%v err=%v", evs, err)
	}

	// Partial line without newline must not advance offset.
	line1 := "\xef\xbb\xbf" + `{"schemaVersion":1,"kind":"step","timestamp":"2026-12-26T10:00:00Z","data":{"name":"scan","description":"Scanning"}}` + "\r\n"
	line2 := `{"schemaVersion":1,"kind":"progress","timestamp":"2026-12-26T10:00:01Z","data":{"doneItems":3,"totalItems":0,"doneBytes":512,"totalBytes":0,"speedBps":128}}` + "\n"
	if err := os.WriteFile(evPath, []byte(line1[:25]), 0o600); err != nil {
		t.Fatal(err)
	}
	if evs, err := tailer.poll(); err != nil || len(evs) != 0 || tailer.offset != 0 {
		t.Fatalf("partial poll unexpected: evs=%d offset=%d err=%v", len(evs), tailer.offset, err)
	}

	// Complete first two lines plus a trailing incomplete line.
	content := line1 + line2 + `{"schemaVersion":1,"kind":"note"`
	if err := os.WriteFile(evPath, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	evs, err := tailer.poll()
	if err != nil || len(evs) != 2 {
		t.Fatalf("complete poll: len=%d err=%v", len(evs), err)
	}
	wantOffset := int64(len(line1) + len(line2))
	if tailer.offset != wantOffset {
		t.Fatalf("tailer offset=%d, want %d", tailer.offset, wantOffset)
	}

	wrapped, err := json.Marshal(engineEventFrame{
		SchemaVersion: engineSchemaVersion,
		Kind:          "event",
		RequestID:     "e1",
		Event:         evs[1],
	})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := engineclient.ParseNDJSONFrame(wrapped)
	if err != nil {
		t.Fatalf("ParseNDJSONFrame: %v", err)
	}
	if frame.Kind != engineclient.FrameKindEvent || frame.Event == nil || frame.Event.Progress == nil {
		t.Fatalf("unexpected frame: %+v", frame)
	}
	if frame.Event.Progress.TotalItems != 0 || frame.Event.Progress.TotalBytes != 0 || !frame.Event.Progress.IsIndeterminate() {
		t.Fatalf("indeterminate progress lost: %+v", frame.Event.Progress)
	}

	// Polling again with only the incomplete trailer still yields nothing.
	if evs2, err := tailer.poll(); err != nil || len(evs2) != 0 || tailer.offset != wantOffset {
		t.Fatalf("trailer poll unexpected: evs=%d offset=%d err=%v", len(evs2), tailer.offset, err)
	}
}

func TestEngineServeStreamEventsLiveAndCleanup(t *testing.T) {
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	stopDir := t.TempDir()
	workDir := t.TempDir()
	srcDir := filepath.Join(workDir, "src")
	dstDir := filepath.Join(workDir, "dst")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := bytes.Repeat([]byte("A"), 4096)
	for i := 0; i < 50; i++ {
		if err := os.WriteFile(filepath.Join(srcDir, fmt.Sprintf("%03d.bin", i)), body, 0o600); err != nil {
			t.Fatal(err)
		}
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	srv := &engineServer{
		exe:         filedoExe,
		stopDir:     stopDir,
		idleTimeout: 10 * time.Second,
		out:         outW,
	}
	done := make(chan int, 1)
	go func() {
		code := srv.serve(inR, outW)
		_ = outW.Close()
		done <- code
	}()

	sc := bufio.NewScanner(outR)
	sc.Buffer(make([]byte, 64*1024), 4*1024*1024)

	req1 := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"ev1","argv":["copy",%q,%q],"streamEvents":true}`+"\n", srcDir, dstDir)
	if _, err := io.WriteString(inW, req1); err != nil {
		t.Fatal(err)
	}

	seenRun := false
	seenStepOrProgress := false
	seenEventResult := false
	var resFrame engineclient.NDJSONFrame
	for sc.Scan() {
		fr, err := engineclient.ParseNDJSONFrame(sc.Bytes())
		if err != nil {
			t.Fatalf("ParseNDJSONFrame(%q): %v", sc.Text(), err)
		}
		if fr.RequestID != "ev1" {
			t.Fatalf("unexpected requestId %q", fr.RequestID)
		}
		if fr.Kind == engineclient.FrameKindEvent && fr.Event != nil {
			switch fr.Event.Kind {
			case engineclient.EventKindRun:
				seenRun = true
			case engineclient.EventKindStep, engineclient.EventKindProgress:
				seenStepOrProgress = true
			case engineclient.EventKindResult:
				seenEventResult = true
			}
			continue
		}
		if fr.Kind == engineclient.FrameKindResult {
			resFrame = fr
			break
		}
	}
	if resFrame.Result == nil || resFrame.Result.ExitCode != 0 || resFrame.Result.Verdict != engineclient.VerdictDone {
		t.Fatalf("ev1 result unexpected: %+v / %+v", resFrame, resFrame.Result)
	}
	if !seenRun || !seenStepOrProgress || !seenEventResult {
		t.Fatalf("ev1 missing expected event kinds: run=%v stepOrProgress=%v result=%v", seenRun, seenStepOrProgress, seenEventResult)
	}

	// Second call without streamEvents must immediately return its result with zero leaked events.
	req2 := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"ev2","argv":["exists",%q],"streamEvents":false}`+"\n", dstDir)
	if _, err := io.WriteString(inW, req2); err != nil {
		t.Fatal(err)
	}
	if !sc.Scan() {
		t.Fatalf("ev2 scan failed: %v", sc.Err())
	}
	fr2, err := engineclient.ParseNDJSONFrame(sc.Bytes())
	if err != nil || fr2.Kind != engineclient.FrameKindResult || fr2.RequestID != "ev2" || fr2.Result.ExitCode != 0 {
		t.Fatalf("ev2 unexpected (possible leaked event after result): frame=%+v err=%v raw=%q", fr2, err, sc.Text())
	}

	_ = inW.Close()
	if code := <-done; code != 0 {
		t.Fatalf("serve exit code %d, want 0", code)
	}
	srv.shutdown()

	entries, err := os.ReadDir(stopDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("stopDir left temp files behind: %v", names)
	}
}

func TestEngineServeInBandCancelAndGrace(t *testing.T) {
	// 1. Live in-band cancel of a running `wait` call ends Stopped (exit 16) with no event after result.
	stateDir := t.TempDir()
	workDir := t.TempDir()
	missingFlag := filepath.Join(workDir, "never-created.flag")
	_, in, sc, errBuf := startEngineSubprocess(t, stateDir)

	req := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"c1","argv":["wait",%q,"--exists","--timeout","60s"],"streamEvents":true}`+"\n", missingFlag)
	if _, err := io.WriteString(in, req); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 32)
	go func() {
		defer close(lines)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()

	readLine := func(timeout time.Duration) string {
		t.Helper()
		select {
		case ln, ok := <-lines:
			if !ok {
				t.Fatalf("stdout closed early (stderr=%q, scanErr=%v)", errBuf.String(), sc.Err())
			}
			return ln
		case <-time.After(timeout):
			t.Fatalf("timed out waiting for frame after %s (stderr=%q)", timeout, errBuf.String())
			return ""
		}
	}

	// Wait until the first event frame confirms the child is running.
	firstRaw := readLine(5 * time.Second)
	firstFrame, err := engineclient.ParseNDJSONFrame([]byte(firstRaw))
	if err != nil || firstFrame.Kind != engineclient.FrameKindEvent || firstFrame.RequestID != "c1" {
		t.Fatalf("expected initial event for c1, got %q (err=%v)", firstRaw, err)
	}
	cancelStart := time.Now()
	if _, err := io.WriteString(in, `{"schemaVersion":1,"kind":"cancel","requestId":"c1"}`+"\n"); err != nil {
		t.Fatal(err)
	}

	var resultFrame engineclient.NDJSONFrame
	for {
		raw := readLine(5 * time.Second)
		fr, err := engineclient.ParseNDJSONFrame([]byte(raw))
		if err != nil {
			t.Fatalf("ParseNDJSONFrame(%q): %v", raw, err)
		}
		if fr.Kind == engineclient.FrameKindEvent {
			continue
		}
		resultFrame = fr
		break
	}
	if time.Since(cancelStart) > 4*time.Second {
		t.Errorf("cancel took too long: %s", time.Since(cancelStart))
	}
	if resultFrame.RequestID != "c1" || resultFrame.Result == nil ||
		resultFrame.Result.Verdict != engineclient.VerdictStopped || resultFrame.Result.ExitCode != 16 {
		t.Fatalf("c1 cancel result unexpected: %+v / %+v", resultFrame, resultFrame.Result)
	}

	// Confirm the very next frame for a follow-up call is its result (zero trailing events from c1).
	req2 := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"c2","argv":["exists",%q]}`+"\n", workDir)
	if _, err := io.WriteString(in, req2); err != nil {
		t.Fatal(err)
	}
	nextRaw := readLine(5 * time.Second)
	nextFrame, err := engineclient.ParseNDJSONFrame([]byte(nextRaw))
	if err != nil || nextFrame.Kind != engineclient.FrameKindResult || nextFrame.RequestID != "c2" || nextFrame.Result.ExitCode != 0 {
		t.Fatalf("c2 unexpected (trailing event after c1 result?): %q (err=%v)", nextRaw, err)
	}

	// 2. Bounded grace kills an unresponsive child cleanly after cancelGrace.
	graceSrv := &engineServer{
		exe:         "ping.exe",
		stopDir:     t.TempDir(),
		cancelGrace: 150 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(50 * time.Millisecond)
		cancel()
	}()
	start := time.Now()
	_, _, killed, err := graceSrv.runChild(ctx, []string{"-n", "20", "127.0.0.1"}, "", filepath.Join(graceSrv.stopDir, "g.stop"))
	elapsed := time.Since(start)
	if err != nil {
		t.Fatalf("grace runChild err: %v", err)
	}
	if !killed {
		t.Fatalf("expected unresponsive child to be killed after grace (elapsed=%s)", elapsed)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("grace kill exceeded bound: %s", elapsed)
	}
}

func TestEngineServeDefectBeforeStopStaysFailed(t *testing.T) {
	stateDir := t.TempDir()
	workDir := t.TempDir()
	sample := filepath.Join(workDir, "sample.txt")
	if err := os.WriteFile(sample, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingFlag := filepath.Join(workDir, "never-created.flag")
	batchFile := filepath.Join(workDir, "defect-then-wait.lst")
	batchText := fmt.Sprintf("hash \"%s\" --sha256 --expect 0000000000000000000000000000000000000000000000000000000000000000\nwait \"%s\" --exists --timeout 60s\n", sample, missingFlag)
	if err := os.WriteFile(batchFile, []byte(batchText), 0o600); err != nil {
		t.Fatal(err)
	}

	_, in, sc, errBuf := startEngineSubprocess(t, stateDir)
	req := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"d1","argv":["from",%q],"streamEvents":true}`+"\n", batchFile)
	if _, err := io.WriteString(in, req); err != nil {
		t.Fatal(err)
	}
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		for sc.Scan() {
			lines <- sc.Text()
		}
	}()
	readLine := func(timeout time.Duration) string {
		t.Helper()
		select {
		case ln, ok := <-lines:
			if !ok {
				t.Fatalf("stdout closed early (stderr=%q, scanErr=%v)", errBuf.String(), sc.Err())
			}
			return ln
		case <-time.After(timeout):
			t.Fatalf("timed out waiting for frame after %s (stderr=%q)", timeout, errBuf.String())
			return ""
		}
	}

	cancelSent := false
	var resultFrame engineclient.NDJSONFrame
	for {
		raw := readLine(10 * time.Second)
		fr, err := engineclient.ParseNDJSONFrame([]byte(raw))
		if err != nil {
			t.Fatalf("ParseNDJSONFrame(%q): %v", raw, err)
		}
		if fr.Kind == engineclient.FrameKindEvent && fr.Event != nil {
			if !cancelSent && (fr.Event.Kind == engineclient.EventKindFinding ||
				(fr.Event.Kind == engineclient.EventKindStep && fr.Event.Step != nil && strings.EqualFold(fr.Event.Step.Name, "wait"))) {
				cancelSent = true
				if _, err := io.WriteString(in, `{"schemaVersion":1,"kind":"cancel","requestId":"d1"}`+"\n"); err != nil {
					t.Fatal(err)
				}
			}
			continue
		}
		if fr.Kind == engineclient.FrameKindResult {
			resultFrame = fr
			break
		}
	}
	if !cancelSent {
		t.Fatalf("defect/wait event never fired before result: %+v", resultFrame.Result)
	}
	if resultFrame.RequestID != "d1" || resultFrame.Result == nil ||
		resultFrame.Result.Verdict != engineclient.VerdictFailed || resultFrame.Result.ExitCode != 1 {
		t.Fatalf("defect-before-stop lost Failed verdict: %+v / %+v", resultFrame, resultFrame.Result)
	}

	// Next call gets its result directly with no event trailing d1's result.
	req2 := fmt.Sprintf(`{"schemaVersion":1,"kind":"call","requestId":"d2","argv":["exists",%q]}`+"\n", sample)
	if _, err := io.WriteString(in, req2); err != nil {
		t.Fatal(err)
	}
	nextRaw := readLine(5 * time.Second)
	nextFrame, err := engineclient.ParseNDJSONFrame([]byte(nextRaw))
	if err != nil || nextFrame.Kind != engineclient.FrameKindResult || nextFrame.RequestID != "d2" || nextFrame.Result.ExitCode != 0 {
		t.Fatalf("d2 unexpected: %q (err=%v)", nextRaw, err)
	}
}

func snapshotStateEntries(dir string) []string {
	if dir == "" {
		return nil
	}
	var out []string
	for _, rel := range []string{"history.json", historyPendingName, "undo"} {
		p := filepath.Join(dir, rel)
		fi, err := os.Stat(p)
		if err != nil {
			continue
		}
		if !fi.IsDir() {
			out = append(out, fmt.Sprintf("%s:%d:%d", rel, fi.Size(), fi.ModTime().UnixNano()))
			continue
		}
		entries, err := os.ReadDir(p)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if efi, ierr := e.Info(); ierr == nil {
				out = append(out, fmt.Sprintf("%s/%s:%d:%d", rel, e.Name(), efi.Size(), efi.ModTime().UnixNano()))
			}
		}
	}
	slices.Sort(out)
	return out
}

func TestEngineServeBatchFailureFieldsFileInUseAndIsolatedUndo(t *testing.T) {
	standaloneDir, _ := statedir.Dir()
	beforeStandalone := snapshotStateEntries(standaloneDir)

	stateDir := t.TempDir()
	workDir := t.TempDir()
	_, in, sc, errBuf := startEngineSubprocess(t, stateDir)

	sendCall := func(reqID string, argv []string) (engineclient.NDJSONFrame, map[string]interface{}) {
		t.Helper()
		payload, err := json.Marshal(map[string]interface{}{
			"schemaVersion": 1,
			"kind":          "call",
			"requestId":     reqID,
			"argv":          argv,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := in.Write(append(payload, '\n')); err != nil {
			t.Fatal(err)
		}
		if !sc.Scan() {
			t.Fatalf("%s scan failed: err=%v stderr=%q", reqID, sc.Err(), errBuf.String())
		}
		rawBytes := sc.Bytes()
		fr, err := engineclient.ParseNDJSONFrame(rawBytes)
		if err != nil {
			t.Fatalf("%s ParseNDJSONFrame(%q): %v", reqID, rawBytes, err)
		}
		if fr.Kind != engineclient.FrameKindResult || fr.RequestID != reqID || fr.Result == nil {
			t.Fatalf("%s unexpected frame: %+v", reqID, fr)
		}
		var rawMap map[string]interface{}
		dec := json.NewDecoder(bytes.NewReader(rawBytes))
		dec.UseNumber()
		if err := dec.Decode(&rawMap); err != nil {
			t.Fatalf("%s raw decode: %v", reqID, err)
		}
		return fr, rawMap
	}

	// 1. Multi-item batch clash (25 clashes + 1 fresh file) preserves items, moreItems, clashList, numbers, data.
	srcClash := filepath.Join(workDir, "src-clash")
	dstClash := filepath.Join(workDir, "dst-clash")
	if err := os.MkdirAll(srcClash, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstClash, 0o755); err != nil {
		t.Fatal(err)
	}
	clashArgv := []string{"copy"}
	for i := 0; i < 25; i++ {
		name := fmt.Sprintf("f%02d.txt", i)
		sp := filepath.Join(srcClash, name)
		dp := filepath.Join(dstClash, name)
		if err := os.WriteFile(sp, []byte("new-content"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dp, []byte("old-different-length"), 0o600); err != nil {
			t.Fatal(err)
		}
		clashArgv = append(clashArgv, sp)
	}
	fresh := filepath.Join(srcClash, "fresh.txt")
	if err := os.WriteFile(fresh, []byte("fresh"), 0o600); err != nil {
		t.Fatal(err)
	}
	clashArgv = append(clashArgv, fresh, dstClash)

	clashFr, _ := sendCall("clash1", clashArgv)
	if len(clashFr.Result.Items) != maxOutcomeItems || clashFr.Result.MoreItems < 5 {
		t.Fatalf("clash items/moreItems unexpected: len(items)=%d moreItems=%d", len(clashFr.Result.Items), clashFr.Result.MoreItems)
	}
	if clashFr.Result.ClashList == "" || !strings.HasPrefix(strings.ToLower(clashFr.Result.ClashList), strings.ToLower(stateDir)) {
		t.Fatalf("clashList missing or not under isolated stateDir: %q (stateDir=%q)", clashFr.Result.ClashList, stateDir)
	}
	if fmt.Sprint(clashFr.Result.Numbers["clashListItems"]) != "25" {
		t.Fatalf("clashListItems=%v, want 25", clashFr.Result.Numbers["clashListItems"])
	}

	// 2. Locked file returns file-in-use (exit 2), and multi-item failure populates failedList.
	srcBusy := filepath.Join(workDir, "src-busy")
	dstBusy := filepath.Join(workDir, "dst-busy")
	if err := os.MkdirAll(srcBusy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstBusy, 0o755); err != nil {
		t.Fatal(err)
	}
	okFile := filepath.Join(srcBusy, "ok.txt")
	lockedFile := filepath.Join(srcBusy, "locked.txt")
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(lockedFile, []byte("locked"), 0o600); err != nil {
		t.Fatal(err)
	}
	p16, err := windows.UTF16PtrFromString(lockedFile)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p16, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Use move/hash because `copy` may transparently shadow-read a locked source via filedoserv.
	moveBusyFr, _ := sendCall("busy1", []string{"move", lockedFile, dstBusy, "--yes"})
	if moveBusyFr.Result.ExitCode != 2 || moveBusyFr.Result.Verdict != engineclient.VerdictNotProven || moveBusyFr.Result.Reason != reasonFileInUse {
		windows.CloseHandle(h)
		t.Fatalf("locked move unexpected: exit=%d verdict=%q reason=%q",
			moveBusyFr.Result.ExitCode, moveBusyFr.Result.Verdict, moveBusyFr.Result.Reason)
	}
	hashBusyFr, _ := sendCall("busy-hash", []string{"hash", lockedFile})
	windows.CloseHandle(h)
	if hashBusyFr.Result.ExitCode != 2 || hashBusyFr.Result.Verdict != engineclient.VerdictNotProven || hashBusyFr.Result.Reason != reasonFileInUse {
		t.Fatalf("locked hash unexpected: exit=%d verdict=%q reason=%q",
			hashBusyFr.Result.ExitCode, hashBusyFr.Result.Verdict, hashBusyFr.Result.Reason)
	}

	// Lock the destination file so multi-item copy fails that item and emits failedList even when filedoserv runs.
	lockedDst := filepath.Join(dstBusy, "locked.txt")
	if err := os.WriteFile(lockedDst, []byte("old-locked-destination"), 0o600); err != nil {
		t.Fatal(err)
	}
	dp16, err := windows.UTF16PtrFromString(lockedDst)
	if err != nil {
		t.Fatal(err)
	}
	dh, err := windows.CreateFile(dp16, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	multiBusyFr, _ := sendCall("busy2", []string{"copy", okFile, lockedFile, dstBusy, "replace"})
	windows.CloseHandle(dh)
	if multiBusyFr.Result.ExitCode == 0 || multiBusyFr.Result.Verdict != engineclient.VerdictNotProven {
		t.Fatalf("multi copy with locked destination unexpected: exit=%d verdict=%q reason=%q",
			multiBusyFr.Result.ExitCode, multiBusyFr.Result.Verdict, multiBusyFr.Result.Reason)
	}
	if multiBusyFr.Result.FailedList == "" || !strings.HasPrefix(strings.ToLower(multiBusyFr.Result.FailedList), strings.ToLower(stateDir)) {
		t.Fatalf("failedList missing or not under isolated stateDir: %q", multiBusyFr.Result.FailedList)
	}
	if len(multiBusyFr.Result.Items) == 0 {
		t.Fatalf("multi copy with locked destination missing items")
	}

	// 3. Isolated undo round-trip (Restored + Conflict) with undo, undoAvailable, undoRunId projected.
	moveSrc1 := filepath.Join(workDir, "u1.txt")
	moveDst1 := filepath.Join(workDir, "move-dst1")
	if err := os.MkdirAll(moveDst1, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moveSrc1, []byte("undo-one"), 0o600); err != nil {
		t.Fatal(err)
	}
	moveFr1, moveRaw1 := sendCall("mv1", []string{"move", moveSrc1, moveDst1, "--yes"})
	if moveFr1.Result.ExitCode != 0 || !moveFr1.Result.UndoAvailable || moveFr1.Result.UndoRunID == "" {
		t.Fatalf("mv1 undo metadata unexpected: exit=%d avail=%v runId=%q raw=%v",
			moveFr1.Result.ExitCode, moveFr1.Result.UndoAvailable, moveFr1.Result.UndoRunID, moveRaw1)
	}
	if moveRaw1["undoAvailable"] != true || moveRaw1["undo"] == nil || moveRaw1["undoRunId"] == nil {
		t.Fatalf("mv1 raw frame missing projected undo fields: undo=%v undoAvailable=%v undoRunId=%v",
			moveRaw1["undo"], moveRaw1["undoAvailable"], moveRaw1["undoRunId"])
	}
	undoFr1, _ := sendCall("un1", []string{"undo", moveFr1.Result.UndoRunID})
	if undoFr1.Result.ExitCode != 0 || fmt.Sprint(undoFr1.Result.Numbers["restoredCount"]) != "1" {
		t.Fatalf("un1 unexpected: exit=%d numbers=%v", undoFr1.Result.ExitCode, undoFr1.Result.Numbers)
	}
	if _, err := os.Stat(moveSrc1); err != nil {
		t.Fatalf("u1.txt was not restored: %v", err)
	}

	moveSrc2 := filepath.Join(workDir, "u2.txt")
	moveDst2 := filepath.Join(workDir, "move-dst2")
	if err := os.MkdirAll(moveDst2, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(moveSrc2, []byte("undo-two"), 0o600); err != nil {
		t.Fatal(err)
	}
	moveFr2, _ := sendCall("mv2", []string{"move", moveSrc2, moveDst2, "--yes"})
	if moveFr2.Result.ExitCode != 0 || !moveFr2.Result.UndoAvailable || moveFr2.Result.UndoRunID == "" {
		t.Fatalf("mv2 undo metadata unexpected: exit=%d avail=%v runId=%q",
			moveFr2.Result.ExitCode, moveFr2.Result.UndoAvailable, moveFr2.Result.UndoRunID)
	}
	if err := os.WriteFile(moveSrc2, []byte("conflicting-new"), 0o600); err != nil {
		t.Fatal(err)
	}
	undoFr2, _ := sendCall("un2", []string{"undo", moveFr2.Result.UndoRunID})
	if fmt.Sprint(undoFr2.Result.Numbers["conflictCount"]) != "1" {
		t.Fatalf("un2 conflictCount=%v, want 1", undoFr2.Result.Numbers["conflictCount"])
	}
	if _, ok := undoFr2.Result.Data["conflicts"]; !ok {
		t.Fatalf("un2 missing data.conflicts: %+v", undoFr2.Result.Data)
	}

	// Default nohist keeps isolated history.json absent, and standalone state dir is untouched.
	for _, file := range []string{"history.json", historyPendingName} {
		if _, err := os.Stat(filepath.Join(stateDir, file)); !os.IsNotExist(err) {
			t.Errorf("%s unexpectedly wrote %s (err=%v)", "isolated stateDir", file, err)
		}
	}
	afterStandalone := snapshotStateEntries(standaloneDir)
	if !slices.Equal(beforeStandalone, afterStandalone) {
		t.Fatalf("standalone state dir changed:\nbefore=%v\nafter =%v", beforeStandalone, afterStandalone)
	}
}
