package main

// Black-box tests for the two halves of the supervisor contract: the exit-code
// vocabulary of CLI-EVENT-STREAM rule 11, and the `run`-first/`result`-last
// shape of the channel itself (rules 3, 9 and 10).
//
// They drive the freshly built exe that TestMain in fdsec_cli_test.go produces,
// because an exit code is only observable from outside the process - which is
// the same reason the fdsec acceptance suite is black-box.
//
// Run them with:  go test ./cmd/filedo/ -count=1 -vet=off

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeTestFill writes one FILL file with fill's own per-file writer - the
// bytes a real `fill` leaves on a disk. The fixture used to write a header by
// hand, which is how it missed that folder and network fills wrote files
// `fill verify` could not read (SP-0026 CAP-02).
func writeTestFill(t *testing.T, dir string, seq int64) string {
	t.Helper()
	p := filepath.Join(dir, capacityFileName(seq, 5, "01000000", "0c0ffee0"))
	if _, err := writeFillFile(context.Background(), p, 256<<10, nil); err != nil {
		t.Fatal(err)
	}
	return p
}

// genuineFillDir is what an honest drive reads back after a fill that ran to
// the end: the capacity verbs are told the scratch volume has no free space
// left, so the two files cover it.
func genuineFillDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	writeTestFill(t, dir, 1)
	writeTestFill(t, dir, 2)
	t.Setenv(testFreeBytesEnv, "0")
	return dir
}

// fakeFillDir is what a fake controller leaves behind when it wraps its
// address space: the first file reads back as the second one. It is the one
// defect this repository can stage on a real disk without a fake disk.
func fakeFillDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	first := writeTestFill(t, dir, 1)
	second := writeTestFill(t, dir, 2)
	data, err := os.ReadFile(second)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(first, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

// TestExitCodeVocabulary is the table T2 asks for: one verb of each kind, with
// the code it must exit and the verdict its `result` event must carry. Before
// the outcome layer existed every one of these rows exited 0, so a failed check
// and a passed one were the same thing to any caller.
// emptyBatch is a batch file holding only a comment.
func emptyBatch(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "empty.lst")
	if err := os.WriteFile(p, []byte("# nothing to run\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestExitCodeVocabulary(t *testing.T) {
	genuine := genuineFillDir(t)
	fake := fakeFillDir(t)
	plain := t.TempDir()
	missing := filepath.Join(t.TempDir(), "no-such-folder")

	// SP-0126: a container verb's del with nobody to answer is the usage
	// class - kept original, verified container, and not a Done.
	unanswered := t.TempDir()
	if err := os.WriteFile(filepath.Join(unanswered, "plain.txt"), []byte("an original nobody will be asked about"), 0o644); err != nil {
		t.Fatal(err)
	}

	// SP-0130: compare's rows. cmpA and cmpB hold the same three files;
	// cmpDiff holds one file more.
	cmpA := filepath.Join(t.TempDir(), "cmp-a")
	cmpB := filepath.Join(t.TempDir(), "cmp-b")
	cmpDiff := filepath.Join(t.TempDir(), "cmp-c")
	compareTree(t, cmpA)
	compareTree(t, cmpB)
	compareTree(t, cmpDiff)
	writeFile(t, filepath.Join(cmpDiff, "only-here.txt"), []byte("one side only"))

	cases := []struct {
		name     string
		args     []string
		wantCode int
		wantVerd string
		prepare  func(*testing.T, string)
	}{
		{
			name:     "a judging verb that found nothing wrong",
			args:     []string{genuine, "fill", "verify"},
			wantCode: 0,
			wantVerd: "Passed",
		},
		{
			name:     "a judging verb that found a defect",
			args:     []string{fake, "fill", "verify"},
			wantCode: 1,
			wantVerd: "Failed",
		},
		{
			name:     "a verb that could not judge - the target is not there",
			args:     []string{"folder", missing, "info"},
			wantCode: 11,
			wantVerd: "Not proven",
		},
		{
			name:     "a bare missing folder still closes the stream",
			args:     []string{missing + "\\"},
			wantCode: 11,
			wantVerd: "Not proven",
		},
		{
			name:     "an unreadable batch list still closes the stream",
			args:     []string{"from", filepath.Join(t.TempDir(), "missing.lst")},
			wantCode: 11,
			wantVerd: "Not proven",
		},
		{
			name:     "an acting verb that did what it was asked",
			args:     []string{plain, "info"},
			wantCode: 0,
			wantVerd: "Done",
		},
		{
			// SP-0130 R3: the default compare is still an act - a
			// difference is information, and the verdict is Done.
			name:     "a comparison that reports a difference and is not a judge",
			args:     []string{"cmp", cmpDiff, cmpA},
			wantCode: 0,
			wantVerd: "Done",
		},
		{
			// SP-0130 R1: --strict is the judging mode.
			name:     "a comparison that judges the trees equal",
			args:     []string{"cmp", cmpA, cmpB, "--strict"},
			wantCode: 0,
			wantVerd: "Passed",
		},
		{
			name:     "a comparison that judges the trees differ",
			args:     []string{"cmp", cmpDiff, cmpA, "--strict"},
			wantCode: 1,
			wantVerd: "Failed",
		},
		{
			name:     "a check bounded by a hard file limit",
			args:     []string{"check", cmpA, "--max-files", "2", "--single-reader", "off", "--workers", "20"},
			wantCode: 0,
			wantVerd: "Passed",
		},
		{
			name:     "a resumed check with every file already verified",
			args:     []string{"check", cmpA, "--resume"},
			wantCode: 0,
			wantVerd: "Passed",
			prepare: func(t *testing.T, wd string) {
				if out, code := run(t, wd, "check", cmpA); code != 0 {
					t.Fatalf("seed check exited %d\n%s", code, out)
				}
			},
		},
		{
			// DUP-11: it printed an error and exited 0 with no result.
			name:     "a duplicate list that is not there",
			args:     []string{"cd", "from", "list", filepath.Join(t.TempDir(), "missing.lst")},
			wantCode: 11,
			wantVerd: "Not proven",
		},
		{
			// CLI-11: `from` opens the run itself, so even an empty batch
			// ends with a result.
			name:     "a verb-first line from a batch",
			args:     []string{"from", emptyBatch(t)},
			wantCode: 0,
			wantVerd: "Done",
		},
		{
			// SP-0195: the usage class is 10, whatever the verb that was
			// misspelt or misused; nothing about the target is claimed.
			name:     "a verb word nobody knows",
			args:     []string{"frobnicate"},
			wantCode: 10,
			wantVerd: "Not proven",
		},
		{
			name:     "a speed size that is no number",
			args:     []string{plain, "speed", "bogus"},
			wantCode: 10,
			wantVerd: "Not proven",
		},
		{
			name:     "a check read buffer out of range",
			args:     []string{"check", cmpA, "--buf-kb", "0"},
			wantCode: 10,
			wantVerd: "Not proven",
		},
		{
			// A source and a target that are one folder conflict in the
			// words themselves: usage, and nothing is compared or deleted.
			name:     "a comparison of a folder with itself",
			args:     []string{"cmp", cmpA, cmpA},
			wantCode: 10,
			wantVerd: "Not proven",
		},
		{
			// SP-0126: a del nobody could answer is the usage class - never
			// a Done.
			name:     "a delete nobody could answer",
			args:     []string{filepath.Join(unanswered, "plain.txt"), "secure", "p:pw", "del"},
			wantCode: 10,
			wantVerd: "Not proven",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wd := t.TempDir()
			if c.prepare != nil {
				c.prepare(t, wd)
			}
			events := filepath.Join(wd, "events.jsonl")
			args := append([]string{"--events", events}, c.args...)
			out, code := run(t, wd, args...)
			if code != c.wantCode {
				t.Errorf("exit code %d, want %d\n%s", code, c.wantCode, out)
			}
			result := lastResult(t, events)
			if got := result["verdict"]; got != c.wantVerd {
				t.Errorf("verdict %q, want %q\n%s", got, c.wantVerd, out)
			}
		})
	}
}

// TestContainerVerbKeepsItsOwnClasses is rule 12: a container verb's digits are
// FDSEC-BEHAVIOUR section 7.1 and mean something else, so they are left alone -
// and the `result` event is what carries the verdict across that seam.
func TestContainerVerbKeepsItsOwnClasses(t *testing.T) {
	wd, _ := workdir(t)
	events := filepath.Join(wd, "events.jsonl")
	src := filepath.Join(wd, "plain.txt")

	if out, code := run(t, wd, src, "secure", "p:correct-horse-battery", "to", "box.fd-sec"); code != 0 {
		t.Fatalf("secure exited %d\n%s", code, out)
	}
	container := filepath.Join(wd, "box.fd-sec")
	if !exists(container) {
		t.Fatalf("no container at %s", container)
	}

	out, code := run(t, wd, "--events", events, "fdsec", "verify", container, "wrong-password")
	if code != fdsecExitCredentialOrTamper {
		t.Errorf("exit code %d, want the FDSEC-BEHAVIOUR class %d\n%s", code, fdsecExitCredentialOrTamper, out)
	}
	if got := lastResult(t, events)["verdict"]; got != "Failed" {
		t.Errorf("verdict %q, want %q - the digit is FDSEC-BEHAVIOUR's, the verdict is this contract's\n%s", got, "Failed", out)
	}
}

// TestEventStreamShape is the producer half of T1: a supervised run of each of
// the four target verbs writes a stream whose first line is `run` and whose
// last line is `result`, every line a complete JSON object carrying the schema
// version (rules 3, 6, 9 and 10).
func TestEventStreamShape(t *testing.T) {
	plain := t.TempDir()
	genuine := genuineFillDir(t)
	wdFdsec, _ := workdir(t)

	if out, code := run(t, wdFdsec, filepath.Join(wdFdsec, "plain.txt"), "secure", "p:correct-horse-battery", "to", "box.fd-sec"); code != 0 {
		t.Fatalf("secure exited %d\n%s", code, out)
	}

	cases := []struct {
		name string
		wd   string
		args []string
	}{
		{"folder info", plain, []string{plain, "info"}},
		{"fill verify", genuine, []string{genuine, "fill", "verify"}},
		{"file info", wdFdsec, []string{"file", filepath.Join(wdFdsec, "box.fd-sec"), "info"}},
		{"container verify", wdFdsec, []string{"fdsec", "verify",
			filepath.Join(wdFdsec, "box.fd-sec"), "correct-horse-battery"}},
		{"fdsec missing sub-verb", wdFdsec, []string{"fdsec"}},
		{"missing container unsecure", wdFdsec, []string{filepath.Join(wdFdsec, "missing.fd-sec"), "unsecure", "p:any"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			wd := t.TempDir()
			events := filepath.Join(wd, "events.jsonl")
			args := append([]string{"--events", events}, c.args...)
			out, _ := run(t, wd, args...)

			evs := readEvents(t, events)
			if len(evs) < 2 {
				t.Fatalf("expected at least a run and a result, got %d events\n%s", len(evs), out)
			}
			if evs[0]["kind"] != "run" {
				t.Errorf("first event is %v, want run", evs[0]["kind"])
			}
			if evs[len(evs)-1]["kind"] != "result" {
				t.Errorf("last event is %v, want result", evs[len(evs)-1]["kind"])
			}
			for i, ev := range evs {
				if ev["schemaVersion"] != float64(SchemaVersion) {
					t.Errorf("event %d carries schemaVersion %v, want %d", i, ev["schemaVersion"], SchemaVersion)
				}
				ts, ok := ev["timestamp"].(string)
				if !ok || ts == "" {
					t.Errorf("event %d carries no timestamp", i)
					continue
				}
				if _, err := time.Parse(time.RFC3339Nano, ts); err != nil || (!strings.HasSuffix(ts, "Z") && !strings.Contains(ts[10:], "+") && !strings.Contains(ts[10:], "-")) {
					t.Errorf("event %d timestamp %q is not RFC 3339 with an offset: %v", i, ts, err)
				}
			}
		})
	}
}

func TestRecoveredPanicEndsNotProven(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events.jsonl")
	savedRun, savedExit, savedEvents, savedInterrupt := currentRun, globalExitCode, globalEventManager, globalInterruptHandler
	defer func() {
		currentRun, globalExitCode, globalEventManager, globalInterruptHandler = savedRun, savedExit, savedEvents, savedInterrupt
	}()
	currentRun = &runOutcome{numbers: make(map[string]interface{})}
	globalExitCode = 0
	globalInterruptHandler = nil
	em, err := InitEventManager(events)
	if err != nil {
		t.Fatal(err)
	}
	defer em.Close()

	func() {
		defer finishRun()
		defer recoverRunPanic()
		beginRun(runActs, "panic-test", "", nil)
		panic("test panic")
	}()
	if globalExitCode != 2 {
		t.Fatalf("panic set exit %d, want 2", globalExitCode)
	}
	if got := lastResult(t, events)["verdict"]; got != "Not proven" {
		t.Fatalf("panic result verdict %q, want Not proven", got)
	}
}

func TestForcedExitEndsNotProven(t *testing.T) {
	dir := t.TempDir()
	events := filepath.Join(dir, "events.jsonl")
	savedRun, savedExit, savedEvents := currentRun, globalExitCode, globalEventManager
	defer func() { currentRun, globalExitCode, globalEventManager = savedRun, savedExit, savedEvents }()
	currentRun = &runOutcome{numbers: make(map[string]interface{})}
	globalExitCode = 0
	em, err := InitEventManager(events)
	if err != nil {
		t.Fatal(err)
	}
	defer em.Close()
	beginRun(runActs, "force-test", "", nil)
	if got := finishForcedRun(); got != 2 {
		t.Fatalf("forced exit code %d, want 2", got)
	}
	if got := lastResult(t, events)["verdict"]; got != "Not proven" {
		t.Fatalf("forced exit verdict %q, want Not proven", got)
	}
}

func TestFdsecSealedNameIsNotInEvents(t *testing.T) {
	dir, payload := workdir(t)
	const sealedName = "sealed-event-token.txt"
	if err := os.WriteFile(filepath.Join(dir, sealedName), payload, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, code := run(t, dir, sealedName, "secure", "p:correct-horse-battery", "to", "box.fd-sec"); code != 0 {
		t.Fatalf("secure exited %d\n%s", code, out)
	}
	if err := os.WriteFile(filepath.Join(dir, sealedName), []byte("collision"), 0o644); err != nil {
		t.Fatal(err)
	}
	events := filepath.Join(dir, "events.jsonl")
	out, code := run(t, dir, "--events", events, "box.fd-sec", "unsecure", "p:correct-horse-battery")
	if code != fdsecExitUsage {
		t.Fatalf("unsecure collision exited %d, want %d\n%s", code, fdsecExitUsage, out)
	}
	raw, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), sealedName) {
		t.Fatalf("sealed name reached the events file:\n%s", raw)
	}

	revealEvents := filepath.Join(dir, "reveal-events.jsonl")
	if out, code := run(t, dir, "--events", revealEvents, "box.fd-sec", "reveal", "p:correct-horse-battery"); code != 0 {
		t.Fatalf("reveal exited %d\n%s", code, out)
	}
	revealRaw, err := os.ReadFile(revealEvents)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(revealRaw), sealedName) {
		t.Fatalf("sealed name reached reveal events:\n%s", revealRaw)
	}
}

// TestRunEventRedactsCredentials is rule 13 on this channel specifically: the
// events file outlives the run and a supervisor may log it, so it is a log.
func TestRunEventRedactsCredentials(t *testing.T) {
	wd, _ := workdir(t)
	events := filepath.Join(wd, "events.jsonl")
	const secret = "events-pa55phrase-not-a-real-one"

	out, code := run(t, wd, "--events", events, filepath.Join(wd, "plain.txt"), "secure", "p:"+secret)
	if code != 0 {
		t.Fatalf("secure exited %d\n%s", code, out)
	}
	raw, err := os.ReadFile(events)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("the credential reached the events file:\n%s", raw)
	}
}

// readEvents parses the channel: one JSON object per line, and a line that does
// not parse is a defect rather than something to skip past (rule 3).
func readEvents(t *testing.T, path string) []map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("reading the events file: %v", err)
	}
	var out []map[string]interface{}
	for i, line := range strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var ev map[string]interface{}
		if err := json.Unmarshal([]byte(line), &ev); err != nil {
			t.Fatalf("line %d is not a JSON object: %v\n%s", i+1, err, line)
		}
		out = append(out, ev)
	}
	return out
}

// lastResult returns the data of the last `result` event, which is the only
// place a verdict may be read from (rule 10).
func lastResult(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	evs := readEvents(t, path)
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i]["kind"] != "result" {
			continue
		}
		data, ok := evs[i]["data"].(map[string]interface{})
		if !ok {
			t.Fatalf("the result event carries no data: %v", evs[i])
		}
		return data
	}
	t.Fatalf("no result event in %s - the run said nothing", path)
	return nil
}

func TestOutcome_UnifiedVocabularyAndTextLine(t *testing.T) {
	dir := t.TempDir()

	// Missing target gives unified exit 11 across target-first, fdsec and vd.
	for _, tc := range []struct {
		args    []string
		wantCmd string
	}{
		{[]string{filepath.Join(dir, "missing.dat"), "info"}, "info"},
		// The text names the word that was typed (FILEDO-0968 C4); JSON keeps the canonical verb.
		{[]string{filepath.Join(dir, "missing-dir"), "cd"}, "cd"},
		{[]string{filepath.Join(dir, "missing-dir"), "speed"}, "speed"},
		{[]string{"fdsec", "verify", filepath.Join(dir, "missing.fd-sec"), "p:pw"}, "fdsec verify"},
		{[]string{"vd", "mount", filepath.Join(dir, "missing.fdd")}, "vd mount"},
	} {
		out, code := run(t, dir, tc.args...)
		if code != 11 {
			t.Errorf("filedo %v: exit %d, want 11\n%s", tc.args, code, out)
		}
		wantResult := "Result: " + tc.wantCmd + " | Not proven (exit 11"
		if !strings.Contains(out, wantResult) {
			t.Errorf("filedo %v: output missing %q\n%s", tc.args, wantResult, out)
		}
	}

	// Unknown command gives exit 10 and concise 1-line hint, not full usage.
	outUnknown, codeUnknown := run(t, dir, "frobnicate")
	if codeUnknown != 10 {
		t.Errorf("unknown command exited %d, want 10\n%s", codeUnknown, outUnknown)
	}
	if !strings.Contains(outUnknown, "Run 'filedo -?' or 'filedo commands' for help.") {
		t.Errorf("unknown command missing concise help hint\n%s", outUnknown)
	}
	if strings.Count(outUnknown, "\n") > 25 {
		t.Errorf("unknown command dumped too much output (%d lines)\n%s", strings.Count(outUnknown, "\n"), outUnknown)
	}
	if !strings.Contains(outUnknown, "Result: frobnicate | Not proven (exit 10, reason: bad-argument)") {
		t.Errorf("unknown command missing Result line\n%s", outUnknown)
	}

	// Text-mode wipe with no confirmation exits 10 and keeps the file.
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	outWipe, codeWipe := run(t, dir, victim, "wipe")
	if codeWipe != 10 || !exists(victim) {
		t.Errorf("unconfirmed wipe: exit=%d kept=%v\n%s", codeWipe, exists(victim), outWipe)
	}
	if !strings.Contains(outWipe, "Result: wipe | Not proven (exit 10, reason: needs-confirmation)") {
		t.Errorf("unconfirmed wipe missing Result line\n%s", outWipe)
	}
}

func TestOutcome_StoppedContainerAndRevealClose(t *testing.T) {
	savedOut, savedMode, savedJSON := jsonAnswerOut, machineOutputMode, jsonOutputMode
	defer func() {
		jsonAnswerOut, machineOutputMode, jsonOutputMode = savedOut, savedMode, savedJSON
		resetRunOutcome()
	}()

	resetRunOutcome()
	machineOutputMode = true
	beginRun(runActs, "fdsec verify", "a.fd-sec", []string{"fdsec", "verify", "a.fd-sec"})
	recordContainerStop()
	finishRun()
	if globalExitCode != 16 {
		t.Fatalf("stopped fdsec verify: exit=%d, want 16", globalExitCode)
	}

	resetRunOutcome()
	machineOutputMode = true
	beginRun(runActs, "vd verify", "a.fdd", []string{"vd", "verify", "a.fdd"})
	recordContainerStop()
	finishRun()
	if globalExitCode != 16 {
		t.Fatalf("stopped vd verify: exit=%d, want 16", globalExitCode)
	}

	resetRunOutcome()
	machineOutputMode = true
	beginRun(runActs, "reveal", "a.fd-sec", []string{"a.fd-sec", "reveal"})
	currentRun.mu.Lock()
	currentRun.revealClosed = true
	currentRun.mu.Unlock()
	recordContainerStop()
	finishRun()
	if globalExitCode != 0 {
		t.Fatalf("reveal clean sandbox close: exit=%d, want 0", globalExitCode)
	}
}
