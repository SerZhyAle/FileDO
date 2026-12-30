package gateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
)

func TestProtocolRoundTripAllFrameTypes(t *testing.T) {
	frames := []Frame{
		{
			Protocol: ProtocolVersion,
			Type:     TypeHello,
			ID:       "1",
			Hello: &HelloPayload{
				Version:       "2612291200",
				Mode:          "mcp",
				ClientPID:     1234,
				Elevated:      false,
				Cwd:           `P:\WINDOWS\FileDo`,
				NoHistory:     true,
				ClientName:    "test-agent",
				ClientVersion: "1.0",
				Env:           map[string]string{"FOO": "bar"},
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeHelloOK,
			ID:       "1",
			OK:       BoolPtr(true),
			HelloOK: &HelloOKPayload{
				Version:            "2612291200",
				ServerPID:          5678,
				Elevated:           false,
				UnifiedSessionHost: true,
				SessionID:          "sess-1",
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeMCPMsg,
			ID:       "2",
			Payload:  json.RawMessage(`{"jsonrpc":"2.0","id":1,"method":"ping"}`),
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeCancel,
			ID:       "2",
			Cancel:   &CancelPayload{Reason: "client cancelled"},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeEngineCall,
			ID:       "3",
			EngineCall: &EngineCallPayload{
				Argv:         []string{"exists", "a.txt", "--json"},
				WorkingDir:   `P:\WINDOWS\FileDo`,
				NoHistory:    true,
				TimeoutMs:    5000,
				StreamEvents: false,
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeEngineResult,
			ID:       "3",
			OK:       BoolPtr(true),
			EngineResult: &EngineResultPayload{
				ExitCode:  0,
				Stdout:    `{"ok":true}` + "\n",
				InProcess: true,
				Result:    json.RawMessage(`{"exists":true}`),
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeStatus,
			ID:       "4",
			OK:       BoolPtr(true),
			Status: &StatusPayload{
				Running:            true,
				PID:                5678,
				Version:            "2612291200",
				PipePath:           `\\.\pipe\FileDO_Gateway_test`,
				UnifiedSessionHost: true,
				ConnectedAgents:    3,
				ActiveOperations:   1,
				IdleSpares:         2,
				Memory: &MemorySnapshot{
					WorkingSetMB:  42,
					PrivateMB:     38,
					HeapAllocMB:   12,
					BudgetMB:      512,
					PressureLevel: PressureNormal,
					TrimCount:     0,
				},
				Caches: json.RawMessage(`{"versionCache":{"hits":10}}`),
				Config: &ConfigSnapshot{Enabled: true, MemoryBudgetMB: 512},
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeShutdown,
			ID:       "5",
			Shutdown: &ShutdownPayload{Force: false, Reason: "update", ActiveSessions: 1, Stopping: true},
		},
		{
			Protocol:    ProtocolVersion,
			Type:        TypePing,
			ID:          "6",
			TimestampMs: 1700000000000,
		},
		{
			Protocol:    ProtocolVersion,
			Type:        TypePong,
			ID:          "6",
			OK:          BoolPtr(true),
			TimestampMs: 1700000000001,
			ServerPID:   5678,
		},
	}

	var buf bytes.Buffer
	w := NewFrameWriter(&buf, DefaultMaxFrameBytes)
	for _, f := range frames {
		if err := w.WriteFrame(f); err != nil {
			t.Fatalf("WriteFrame(%s) failed: %v", f.Type, err)
		}
	}

	r := NewFrameReader(&buf, DefaultMaxFrameBytes)
	for i, want := range frames {
		got, err := r.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame[%d] (%s) failed: %v", i, want.Type, err)
		}
		if got.Protocol != want.Protocol || got.Type != want.Type || got.ID != want.ID {
			t.Fatalf("frame[%d] mismatch: got=%+v want=%+v", i, got, want)
		}
	}
	if _, err := r.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after last frame, got %v", err)
	}
}

func TestProtocolFrameSizeCapAndAlignment(t *testing.T) {
	bigPayload := `"` + strings.Repeat("a", 512) + `"`
	f := Frame{
		Protocol: ProtocolVersion,
		Type:     TypeMCPMsg,
		ID:       "big",
		Payload:  json.RawMessage(bigPayload),
	}
	if _, err := EncodeFrame(f, 256); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge on EncodeFrame, got %v", err)
	}

	// Reader rejects oversized line, drains to '\n', and decodes the next valid frame.
	smallLine, err := EncodeFrame(Frame{Protocol: ProtocolVersion, Type: TypePing, ID: "ok"}, 256)
	if err != nil {
		t.Fatalf("EncodeFrame(small) failed: %v", err)
	}
	var stream bytes.Buffer
	stream.WriteString(`{"protocol":1,"type":"mcp_msg","payload":"` + strings.Repeat("x", 400) + `"}` + "\n")
	stream.Write(smallLine)

	r := NewFrameReader(&stream, 256)
	if _, err := r.ReadFrame(); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("expected ErrFrameTooLarge from ReadFrame, got %v", err)
	}
	next, err := r.ReadFrame()
	if err != nil {
		t.Fatalf("expected stream aligned for next frame, got %v", err)
	}
	if next.Type != TypePing || next.ID != "ok" {
		t.Fatalf("unexpected next frame: %+v", next)
	}
}

func TestProtocolRejectsMalformedFrames(t *testing.T) {
	cases := []struct {
		name string
		line string
		want error
	}{
		{"empty", "", ErrMalformedFrame},
		{"whitespace", "   \r\n", ErrMalformedFrame},
		{"truncated", `{"protocol":1,"type":"ping"`, ErrMalformedFrame},
		{"array", `[]`, ErrMalformedFrame},
		{"string", `"hello"`, ErrMalformedFrame},
		{"number", `123`, ErrMalformedFrame},
		{"null", `null`, ErrMalformedFrame},
		{"trailing garbage", `{"protocol":1,"type":"ping"} {}`, ErrMalformedFrame},
		{"unknown field", `{"protocol":1,"type":"ping","extra":1}`, ErrMalformedFrame},
		{"missing protocol", `{"type":"ping"}`, ErrUnsupportedProtocol},
		{"wrong protocol", `{"protocol":2,"type":"ping"}`, ErrUnsupportedProtocol},
		{"string protocol", `{"protocol":"1","type":"ping"}`, ErrUnsupportedProtocol},
		{"float protocol", `{"protocol":1.0,"type":"ping"}`, ErrUnsupportedProtocol},
		{"unknown type", `{"protocol":1,"type":"bogus"}`, ErrUnknownFrameType},
		{"hello missing payload", `{"protocol":1,"type":"hello"}`, ErrInvalidFrame},
		{"hello_ok missing ok", `{"protocol":1,"type":"hello_ok"}`, ErrInvalidFrame},
		{"hello_ok missing body", `{"protocol":1,"type":"hello_ok","ok":true}`, ErrInvalidFrame},
		{"mcp_msg empty", `{"protocol":1,"type":"mcp_msg"}`, ErrInvalidFrame},
		{"cancel empty id", `{"protocol":1,"type":"cancel"}`, ErrInvalidFrame},
		{"engine_call empty argv", `{"protocol":1,"type":"engine_call","engineCall":{"argv":[]}}`, ErrInvalidFrame},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := DecodeFrame([]byte(tc.line), DefaultMaxFrameBytes); !errors.Is(err, tc.want) {
				t.Fatalf("DecodeFrame(%s) got err=%v, want %v", tc.name, err, tc.want)
			}
		})
	}
}

func TestProtocolConcurrentWriter(t *testing.T) {
	pr, pw := io.Pipe()
	w := NewFrameWriter(pw, ControlMaxFrameBytes)
	r := NewFrameReader(pr, ControlMaxFrameBytes)

	const workers = 8
	const perWorker = 20
	total := workers * perWorker

	var wg sync.WaitGroup
	wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func(id int) {
			defer wg.Done()
			for j := 0; j < perWorker; j++ {
				if err := w.WriteFrame(Frame{
					Protocol:    ProtocolVersion,
					Type:        TypePing,
					TimestampMs: int64(id*1000 + j),
				}); err != nil {
					t.Errorf("WriteFrame failed: %v", err)
					return
				}
			}
		}(i)
	}
	go func() {
		wg.Wait()
		_ = pw.Close()
	}()

	seen := 0
	for {
		f, err := r.ReadFrame()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("ReadFrame failed after %d frames: %v", seen, err)
		}
		if f.Type != TypePing {
			t.Fatalf("unexpected frame type %q", f.Type)
		}
		seen++
	}
	if seen != total {
		t.Fatalf("got %d frames, want %d", seen, total)
	}
}

func TestProtocolThinModeRoundTrip(t *testing.T) {
	if ProtocolVersion != 1 {
		t.Fatalf("ProtocolVersion = %d, want 1", ProtocolVersion)
	}
	if ModeRelay != "relay" || ModeEngine != "engine" || ModeControl != "control" || ModeThin != "thin" {
		t.Fatalf("unexpected mode constants: relay=%q engine=%q control=%q thin=%q",
			ModeRelay, ModeEngine, ModeControl, ModeThin)
	}

	frames := []Frame{
		{
			Protocol: ProtocolVersion,
			Type:     TypeHello,
			ID:       "thin-hello",
			Hello: &HelloPayload{
				Version:   "2612291200",
				Mode:      ModeThin,
				ClientPID: 4242,
				Elevated:  false,
				Cwd:       `P:\WINDOWS\FileDo`,
				NoHistory: true,
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeHelloOK,
			ID:       "thin-hello",
			OK:       BoolPtr(true),
			HelloOK: &HelloOKPayload{
				Version:   "2612291200",
				ServerPID: 5678,
				Elevated:  false,
			},
		},
		{
			Protocol:  ProtocolVersion,
			Type:      TypeHelloOK,
			ID:        "thin-mismatch",
			OK:        BoolPtr(false),
			ErrorCode: "version_mismatch",
			Error:     "version mismatch",
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeEngineCall,
			ID:       "thin-call",
			EngineCall: &EngineCallPayload{
				Argv:          []string{"exists", "a.txt", "--json"},
				WorkingDir:    `P:\WINDOWS\FileDo`,
				NoHistory:     true,
				InProcessOnly: true,
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeEngineResult,
			ID:       "thin-call",
			OK:       BoolPtr(true),
			EngineResult: &EngineResultPayload{
				ExitCode:  0,
				Stdout:    "{\"data\":{\"text\":\"<tag>&\\\"v\\\"\"}}\n",
				InProcess: true,
			},
		},
		{
			Protocol: ProtocolVersion,
			Type:     TypeCancel,
			ID:       "thin-call",
			Cancel:   &CancelPayload{Reason: "ctrl-c"},
		},
		// Existing relay/engine/control call omitting InProcessOnly stays compatible.
		{
			Protocol: ProtocolVersion,
			Type:     TypeEngineCall,
			ID:       "legacy-call",
			EngineCall: &EngineCallPayload{
				Argv: []string{"list", ".", "--json"},
			},
		},
	}

	var buf bytes.Buffer
	w := NewFrameWriter(&buf, DefaultMaxFrameBytes)
	for _, f := range frames {
		if err := w.WriteFrame(f); err != nil {
			t.Fatalf("WriteFrame(%s) failed: %v", f.ID, err)
		}
	}

	r := NewFrameReader(&buf, DefaultMaxFrameBytes)
	for i, want := range frames {
		got, err := r.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame[%d] (%s) failed: %v", i, want.ID, err)
		}
		if got.Type != want.Type || got.ID != want.ID {
			t.Fatalf("frame[%d] mismatch: got=%+v want=%+v", i, got, want)
		}
		if want.Hello != nil && (got.Hello == nil || got.Hello.Mode != want.Hello.Mode) {
			t.Fatalf("frame[%d] hello mode mismatch: got=%+v want=%+v", i, got.Hello, want.Hello)
		}
		if want.EngineCall != nil && (got.EngineCall == nil || got.EngineCall.InProcessOnly != want.EngineCall.InProcessOnly) {
			t.Fatalf("frame[%d] engineCall.inProcessOnly mismatch: got=%+v want=%+v", i, got.EngineCall, want.EngineCall)
		}
		if want.EngineResult != nil && (got.EngineResult == nil || got.EngineResult.Stdout != want.EngineResult.Stdout || got.EngineResult.Stderr != "" || !got.EngineResult.InProcess) {
			t.Fatalf("frame[%d] engineResult mismatch: got=%+v want=%+v", i, got.EngineResult, want.EngineResult)
		}
	}
	if _, err := r.ReadFrame(); !errors.Is(err, io.EOF) {
		t.Fatalf("expected io.EOF after last frame, got %v", err)
	}
}
