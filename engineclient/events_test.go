package engineclient

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestEventTailer_PartialLinesAndOffsets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	tailer := NewEventTailer(path)

	// Missing file returns empty without error.
	if evs, err := tailer.Poll(); err != nil || len(evs) != 0 || tailer.Offset() != 0 {
		t.Fatalf("missing file Poll = (%v, %v, offset=%d), want empty/nil/0", evs, err, tailer.Offset())
	}

	line1 := `{"schemaVersion":1,"kind":"run","timestamp":"2026-12-26T05:00:00Z","data":{"version":"1.2","command":"copy","runId":"r1","origin":"agent","extraField":123}}` + "\n"
	split := len(line1) / 2
	if err := os.WriteFile(path, []byte(line1[:split]), 0o644); err != nil {
		t.Fatal(err)
	}

	// Partial line without newline must NOT advance offset.
	if evs, err := tailer.Poll(); err != nil || len(evs) != 0 || tailer.Offset() != 0 {
		t.Fatalf("partial line Poll = (%v, %v, offset=%d), want empty/nil/0", evs, err, tailer.Offset())
	}

	// Append remainder + CRLF complete line + trailing partial line.
	line2 := `{"schemaVersion":1,"kind":"future-kind","timestamp":"2026-12-26T05:00:01Z","data":{"foo":"bar"}}` + "\r\n"
	partial3 := `{"schemaVersion":1,"kind":"result","data":{"verdict":"Done"}}`
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString(line1[split:] + line2 + partial3)
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}

	evs, err := tailer.Poll()
	if err != nil {
		t.Fatalf("Poll failed: %v", err)
	}
	if len(evs) != 2 {
		t.Fatalf("got %d events, want 2: %+v", len(evs), evs)
	}
	if evs[0].Kind != EventKindRun || evs[0].Run == nil || evs[0].Run.Command != "copy" || evs[0].Run.RunID != "r1" {
		t.Fatalf("unexpected event[0]: %+v", evs[0])
	}
	if evs[1].Kind != "future-kind" || evs[1].Kind.IsKnown() {
		t.Fatalf("unknown kind should be preserved and marked unknown: %+v", evs[1])
	}
	wantOffset := int64(len(line1) + len(line2))
	if tailer.Offset() != wantOffset {
		t.Fatalf("Offset = %d, want %d", tailer.Offset(), wantOffset)
	}

	// Complete the third line.
	f, err = os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.WriteString("\n")
	_ = f.Close()
	if err != nil {
		t.Fatal(err)
	}

	evs, err = tailer.Poll()
	if err != nil {
		t.Fatalf("final Poll failed: %v", err)
	}
	if len(evs) != 1 || evs[0].Kind != EventKindResult || evs[0].Result == nil || evs[0].Result.Verdict != VerdictDone {
		t.Fatalf("unexpected final event: %+v", evs)
	}
	if tailer.Offset() != wantOffset+int64(len(partial3)+1) {
		t.Fatalf("final Offset = %d, want %d", tailer.Offset(), wantOffset+int64(len(partial3)+1))
	}
}

func TestParseEventLine_ProgressIndeterminateAndFinding(t *testing.T) {
	ev, err := ParseEventLine([]byte(`{"schemaVersion":1,"kind":"progress","data":{"doneItems":5,"totalItems":0,"doneBytes":1024,"totalBytes":0,"speedBps":512}}`))
	if err != nil {
		t.Fatalf("ParseEventLine failed: %v", err)
	}
	if ev.Progress == nil {
		t.Fatalf("expected Progress")
	}
	if !ev.Progress.ItemsIndeterminate || !ev.Progress.BytesIndeterminate || !ev.Progress.IsIndeterminate() {
		t.Fatalf("expected indeterminate progress, got %+v", ev.Progress)
	}
	if _, ok := ev.Progress.ItemsPercent(); ok {
		t.Fatalf("ItemsPercent must return ok=false when totalItems == 0")
	}
	if _, ok := ev.Progress.BytesPercent(); ok {
		t.Fatalf("BytesPercent must return ok=false when totalBytes == 0")
	}
	if _, ok := ev.Progress.Percent(); ok {
		t.Fatalf("Percent must return ok=false when totals are 0")
	}

	ev2, err := ParseEventLine([]byte(`{"schemaVersion":1,"kind":"progress","data":{"doneItems":1,"totalItems":4,"doneBytes":150,"totalBytes":100}}`))
	if err != nil {
		t.Fatalf("ParseEventLine failed: %v", err)
	}
	if ev2.Progress.IsIndeterminate() {
		t.Fatalf("expected determinate progress")
	}
	if pct, ok := ev2.Progress.Percent(); !ok || pct != 100 {
		t.Fatalf("clamped Percent = (%v, %v), want (100, true)", pct, ok)
	}
	if pct, ok := ev2.Progress.ItemsPercent(); !ok || pct != 25 {
		t.Fatalf("ItemsPercent = (%v, %v), want (25, true)", pct, ok)
	}

	fev, err := ParseEventLine([]byte(`{"schemaVersion":1,"kind":"finding","data":{"type":"error","message":"secret prose","details":{"reason":"fill-insufficient-space","fileBytes":100,"freeBytes":10}}}`))
	if err != nil {
		t.Fatalf("ParseEventLine(finding) failed: %v", err)
	}
	if fev.Finding == nil || fev.Finding.Code != "fill-insufficient-space" || fev.Finding.Counts["fileBytes"] != 100 || fev.Finding.Counts["freeBytes"] != 10 {
		t.Fatalf("unexpected finding: %+v", fev.Finding)
	}
}

func TestParseEventLine_VersionGate(t *testing.T) {
	cases := []struct {
		name     string
		line     string
		wantCode string
	}{
		{"invalid json", `{not json`, "event-json-invalid"},
		{"missing schemaVersion", `{"kind":"note"}`, "event-schema-invalid"},
		{"null schemaVersion", `{"schemaVersion":null,"kind":"note"}`, "event-schema-invalid"},
		{"float schemaVersion", `{"schemaVersion":1.0,"kind":"note"}`, "event-schema-invalid"},
		{"string schemaVersion", `{"schemaVersion":"1","kind":"note"}`, "event-schema-invalid"},
		{"negative schemaVersion", `{"schemaVersion":-1,"kind":"note"}`, "event-schema-invalid"},
		{"zero schemaVersion", `{"schemaVersion":0,"kind":"note"}`, "event-schema-unsupported"},
		{"higher major schemaVersion", `{"schemaVersion":2,"kind":"note"}`, "event-schema-unsupported"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseEventLine([]byte(tc.line))
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			var pe *EventProtocolError
			if !errors.As(err, &pe) || pe.Code != tc.wantCode {
				t.Fatalf("got err=%v, want EventProtocolError code=%q", err, tc.wantCode)
			}
		})
	}
}

func TestEventTailer_StopsOnHigherMajorSchema(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events.jsonl")
	content := `{"schemaVersion":1,"kind":"step","data":{"name":"scan"}}` + "\n" +
		`{"schemaVersion":2,"kind":"result","data":{"verdict":"Done"}}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	tailer := NewEventTailer(path)
	evs, err := tailer.Poll()
	if err == nil {
		t.Fatalf("expected protocol error on schemaVersion 2")
	}
	if len(evs) != 1 || evs[0].Kind != EventKindStep {
		t.Fatalf("expected valid event before error, got %+v", evs)
	}
	var pe *EventProtocolError
	if !errors.As(tailer.ProtocolError(), &pe) || pe.Code != "event-schema-unsupported" {
		t.Fatalf("ProtocolError = %v, want event-schema-unsupported", tailer.ProtocolError())
	}
}

func TestCrossCheckVerdict(t *testing.T) {
	if got := CrossCheckVerdict(VerdictFailed, 1, "copy", true); got != VerdictFailed {
		t.Fatalf("defect must outrank cancel: got %q", got)
	}
	if got := CrossCheckVerdict(VerdictFailed, 20, "unsecure", false); got != VerdictFailed {
		t.Fatalf("container exit 20 Failed must stay Failed: got %q", got)
	}
	if got := CrossCheckVerdict(VerdictStopped, 16, "copy", true); got != VerdictStopped {
		t.Fatalf("clean stop exit 16 must be Stopped: got %q", got)
	}
	if got := CrossCheckVerdict(VerdictStopped, 0, "reveal", true); got != VerdictStopped {
		t.Fatalf("reveal clean stop exit 0 must be Stopped: got %q", got)
	}
	if got := CrossCheckVerdict(VerdictStopped, 0, "copy", true); got != VerdictNotProven {
		t.Fatalf("non-reveal stop exit 0 must be Not proven: got %q", got)
	}
	if got := CrossCheckVerdict(VerdictDone, 1, "copy", false); got != VerdictNotProven {
		t.Fatalf("Done vs exit 1 disagreement must be Not proven: got %q", got)
	}
	if got := CrossCheckVerdict(VerdictPassed, 0, "check", false); got != VerdictPassed {
		t.Fatalf("Passed vs exit 0 must be Passed: got %q", got)
	}
}
