package engineclient

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

type chunkedReader struct {
	data      []byte
	chunkSize int
	pos       int
}

func (r *chunkedReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	n := r.chunkSize
	if n <= 0 || n > len(p) {
		n = len(p)
	}
	rem := len(r.data) - r.pos
	if n > rem {
		n = rem
	}
	copy(p, r.data[r.pos:r.pos+n])
	r.pos += n
	if r.pos >= len(r.data) {
		return n, io.EOF
	}
	return n, nil
}

func TestNDJSONMarshal_CallAndCancelFrames(t *testing.T) {
	raw, err := MarshalCallFrame("r1", []string{"exists", `C:\Work\file.txt`, "--json", "nohist"}, `C:\Work`, true, 10000)
	if err != nil {
		t.Fatalf("MarshalCallFrame failed: %v", err)
	}
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		t.Fatalf("call frame must end with LF: %q", string(raw))
	}
	var decoded NDJSONCallFrame
	if err := json.Unmarshal(bytes.TrimSpace(raw), &decoded); err != nil {
		t.Fatalf("unmarshal call frame failed: %v", err)
	}
	if decoded.SchemaVersion != 1 || decoded.Kind != FrameKindCall || decoded.RequestID != "r1" ||
		!slices.Equal(decoded.Argv, []string{"exists", `C:\Work\file.txt`, "--json", "nohist"}) ||
		decoded.WorkingDir != `C:\Work` || !decoded.StreamEvents || decoded.TimeoutMs != 10000 {
		t.Fatalf("unexpected decoded call frame: %+v", decoded)
	}

	cancelRaw, err := MarshalCancelFrame("r1")
	if err != nil {
		t.Fatalf("MarshalCancelFrame failed: %v", err)
	}
	if len(cancelRaw) == 0 || cancelRaw[len(cancelRaw)-1] != '\n' {
		t.Fatalf("cancel frame must end with LF: %q", string(cancelRaw))
	}
	var cDecoded NDJSONCancelFrame
	if err := json.Unmarshal(bytes.TrimSpace(cancelRaw), &cDecoded); err != nil {
		t.Fatalf("unmarshal cancel frame failed: %v", err)
	}
	if cDecoded.SchemaVersion != 1 || cDecoded.Kind != FrameKindCancel || cDecoded.RequestID != "r1" {
		t.Fatalf("unexpected decoded cancel frame: %+v", cDecoded)
	}

	if _, err := MarshalCallFrame(" ", []string{"exists"}, "", false, 0); err == nil {
		t.Errorf("expected error for empty requestId")
	}
	if _, err := MarshalCallFrame("r1", nil, "", false, 0); err == nil {
		t.Errorf("expected error for empty argv")
	}
	if _, err := MarshalCancelFrame(""); err == nil {
		t.Errorf("expected error for empty cancel requestId")
	}
}

func TestParseNDJSONFrame_EventsResultsUnknownsAndRedaction(t *testing.T) {
	evLine := `{"schemaVersion":1,"kind":"event","requestId":"r1","extraTop":true,"event":{"schemaVersion":1,"kind":"progress","futureEventField":"x","data":{"doneItems":3,"totalItems":0,"doneBytes":50,"totalBytes":100}}}`
	fEv, err := ParseNDJSONFrame([]byte(evLine))
	if err != nil {
		t.Fatalf("ParseNDJSONFrame(event) failed: %v", err)
	}
	if fEv.Kind != FrameKindEvent || fEv.RequestID != "r1" || fEv.Event == nil || fEv.Event.Progress == nil {
		t.Fatalf("unexpected event frame: %+v", fEv)
	}
	if !fEv.Event.Progress.ItemsIndeterminate || fEv.Event.Progress.BytesIndeterminate {
		t.Fatalf("unexpected indeterminate flags: %+v", fEv.Event.Progress)
	}

	// Unknown embedded event kind is ignored without error.
	unkEvLine := `{"schemaVersion":1,"kind":"event","requestId":"r1","event":{"schemaVersion":1,"kind":"future-event","data":{"a":1}}}`
	fUnkEv, err := ParseNDJSONFrame([]byte(unkEvLine))
	if err != nil {
		t.Fatalf("unknown embedded event kind must succeed: %v", err)
	}
	if fUnkEv.Event == nil || fUnkEv.Event.Kind != "future-event" || fUnkEv.Event.Kind.IsKnown() {
		t.Fatalf("unexpected unknown embedded event: %+v", fUnkEv.Event)
	}

	// Unknown frame kind is ignored without error.
	unkFrameLine := `{"schemaVersion":1,"kind":"heartbeat","requestId":"r1","extra":{"nested":1}}`
	fUnk, err := ParseNDJSONFrame([]byte(unkFrameLine))
	if err != nil {
		t.Fatalf("unknown frame kind must succeed: %v", err)
	}
	if fUnk.Kind != "heartbeat" || fUnk.Kind.IsKnownResponse() {
		t.Fatalf("unexpected unknown frame: %+v", fUnk)
	}

	// Valid result frame with unknown fields, undo, clashList, and raw message redacted from Summary.
	resLine := `{"schemaVersion":1,"kind":"result","requestId":"r1","unknownMember":42,"command":"copy","status":"done","verdict":"Done","exitCode":0,"message":"Copied C:\\SecretUser\\a.txt","numbers":{"filesCopied":2},"undo":{"available":true,"runId":9},"data":{"clashList":["a.txt"]}}`
	fRes, err := ParseNDJSONFrame([]byte(resLine))
	if err != nil {
		t.Fatalf("ParseNDJSONFrame(result) failed: %v", err)
	}
	if fRes.Kind != FrameKindResult || fRes.RequestID != "r1" || fRes.Result == nil {
		t.Fatalf("unexpected result frame: %+v", fRes)
	}
	if !fRes.Result.UndoAvailable || fRes.Result.UndoRunID != "9" || !slices.Equal(fRes.Result.ClashItems, []string{"a.txt"}) {
		t.Fatalf("unexpected undo/clash on result frame: %+v", fRes.Result)
	}
	if !fRes.Result.HasMessage {
		t.Fatalf("expected HasMessage=true")
	}

	// Concatenated JSON on a single line must fail as malformed.
	if _, err := ParseNDJSONFrame([]byte(resLine + ` {"extra":1}`)); err == nil {
		t.Fatalf("expected error for trailing JSON tokens")
	} else {
		var pe *NDJSONProtocolError
		if !errors.As(err, &pe) || !pe.IsMalformed() || pe.IsSchemaMismatch() {
			t.Fatalf("expected malformed NDJSONProtocolError, got %#v", err)
		}
	}
}

func TestParseNDJSONFrame_SchemaVersionGate(t *testing.T) {
	badFrames := []struct {
		name string
		line string
	}{
		{"missing schemaVersion", `{"kind":"result","requestId":"r1","command":"exists","exitCode":0}`},
		{"string schemaVersion", `{"schemaVersion":"1","kind":"result","requestId":"r1"}`},
		{"float 1.0 schemaVersion", `{"schemaVersion":1.0,"kind":"result","requestId":"r1"}`},
		{"float 1.5 schemaVersion", `{"schemaVersion":1.5,"kind":"result","requestId":"r1"}`},
		{"bool schemaVersion", `{"schemaVersion":true,"kind":"result","requestId":"r1"}`},
		{"null schemaVersion", `{"schemaVersion":null,"kind":"result","requestId":"r1"}`},
		{"negative schemaVersion", `{"schemaVersion":-1,"kind":"result","requestId":"r1"}`},
		{"zero schemaVersion", `{"schemaVersion":0,"kind":"result","requestId":"r1"}`},
		{"higher major 2", `{"schemaVersion":2,"kind":"result","requestId":"r1"}`},
		{"higher major 99", `{"schemaVersion":99,"kind":"event","requestId":"r1","event":{"schemaVersion":1,"kind":"note"}}`},
		{"embedded event higher major", `{"schemaVersion":1,"kind":"event","requestId":"r1","event":{"schemaVersion":2,"kind":"progress","data":{}}}`},
		{"embedded event string schema", `{"schemaVersion":1,"kind":"event","requestId":"r1","event":{"schemaVersion":"1","kind":"progress","data":{}}}`},
	}
	for _, tc := range badFrames {
		t.Run(tc.name, func(t *testing.T) {
			_, err := ParseNDJSONFrame([]byte(tc.line))
			if err == nil {
				t.Fatalf("expected schema error for %s", tc.name)
			}
			var pe *NDJSONProtocolError
			if !errors.As(err, &pe) || !pe.IsSchemaMismatch() || pe.IsMalformed() {
				t.Fatalf("expected SchemaMismatch NDJSONProtocolError, got %#v", err)
			}
			if strings.Contains(pe.Error(), `"`) || strings.Contains(pe.Error(), "r1") {
				t.Fatalf("protocol error leaked raw payload: %q", pe.Error())
			}
		})
	}
}

func TestNDJSONReader_ChunkedPartialUTF8MultiFrameAndErrors(t *testing.T) {
	stream := "\xEF\xBB\xBF\r\n" +
		`{"schemaVersion":1,"kind":"event","requestId":"r1","event":{"schemaVersion":1,"kind":"note","data":{"text":"Привіт 🌍"}}}` + "\r\n" +
		"\n" +
		`{"schemaVersion":1,"kind":"future-kind","requestId":"r1","payload":"ignore-me"}` + "\n" +
		`{"schemaVersion":1,"kind":"result","requestId":"r1","command":"info","status":"done","verdict":"Done","exitCode":0,"message":"Привіт"}` + "\n"

	for _, chunkSize := range []int{1, 3, 7, 17, 1024} {
		nr := NewNDJSONReader(&chunkedReader{data: []byte(stream), chunkSize: chunkSize}, 0)
		var kinds []NDJSONFrameKind
		for {
			f, err := nr.ReadFrame()
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("chunkSize=%d ReadFrame failed: %v", chunkSize, err)
			}
			kinds = append(kinds, f.Kind)
		}
		want := []NDJSONFrameKind{FrameKindEvent, "future-kind", FrameKindResult}
		if !slices.Equal(kinds, want) {
			t.Fatalf("chunkSize=%d got kinds %v, want %v", chunkSize, kinds, want)
		}
	}

	// Truncated final line without LF returns ndjson-truncated.
	trunc := NewNDJSONReader(&chunkedReader{data: []byte(`{"schemaVersion":1,"kind":"result"`), chunkSize: 5}, 0)
	if _, err := trunc.ReadFrame(); err == nil {
		t.Fatalf("expected truncated error")
	} else {
		var pe *NDJSONProtocolError
		if !errors.As(err, &pe) || pe.Code != "ndjson-truncated" || !pe.IsMalformed() {
			t.Fatalf("got %#v, want ndjson-truncated", err)
		}
	}

	// Oversized line without LF returns ndjson-line-too-long.
	long := NewNDJSONReader(strings.NewReader(strings.Repeat("a", 128)), 64)
	if _, err := long.ReadFrame(); err == nil {
		t.Fatalf("expected line-too-long error")
	} else {
		var pe *NDJSONProtocolError
		if !errors.As(err, &pe) || pe.Code != "ndjson-line-too-long" || !pe.IsMalformed() {
			t.Fatalf("got %#v, want ndjson-line-too-long", err)
		}
	}
}
