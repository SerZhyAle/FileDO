package gateway

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"sync"
)

const (
	// ProtocolVersion is the NDJSON gateway wire protocol version.
	ProtocolVersion = 1

	// Frame types spoken over the per-user gateway named pipe.
	TypeHello        = "hello"
	TypeHelloOK      = "hello_ok"
	TypeMCPMsg       = "mcp_msg"
	TypeCancel       = "cancel"
	TypeEngineCall   = "engine_call"
	TypeEngineResult = "engine_result"
	TypeStatus       = "status"
	TypeShutdown     = "shutdown"
	TypePing         = "ping"
	TypePong         = "pong"
	TypeRemoteCall   = "remote_call"
	TypeRemoteResult = "remote_result"

	// Connection modes carried in HelloPayload.Mode.
	ModeRelay   = "relay"
	ModeEngine  = "engine"
	ModeControl = "control"
	ModeThin    = "thin"

	// DefaultMaxFrameBytes caps a single NDJSON frame on the gateway pipe (16 MiB).
	DefaultMaxFrameBytes = 16 * 1024 * 1024
	// ControlMaxFrameBytes caps control/handshake frames (1 MiB).
	ControlMaxFrameBytes = 1 * 1024 * 1024
)

var (
	// ErrFrameTooLarge is returned when an encoded or received frame exceeds maxBytes.
	ErrFrameTooLarge = errors.New("gateway frame exceeds size limit")
	// ErrMalformedFrame is returned when a frame is not valid single-object NDJSON.
	ErrMalformedFrame = errors.New("gateway frame is malformed")
	// ErrUnsupportedProtocol is returned when a frame carries an unsupported protocol version.
	ErrUnsupportedProtocol = errors.New("gateway protocol version is unsupported")
	// ErrUnknownFrameType is returned when a frame carries an unrecognized type.
	ErrUnknownFrameType = errors.New("gateway frame type is unknown")
	// ErrInvalidFrame is returned when a frame violates per-type field requirements.
	ErrInvalidFrame = errors.New("gateway frame failed validation")
)

// HelloPayload carries client metadata sent on connection establishment.
type HelloPayload struct {
	Version       string            `json:"version"`
	Mode          string            `json:"mode,omitempty"`
	ClientPID     uint32            `json:"clientPid,omitempty"`
	Elevated      bool              `json:"elevated"`
	Cwd           string            `json:"cwd,omitempty"`
	NoHistory     bool              `json:"noHistory,omitempty"`
	Legacy        bool              `json:"legacy,omitempty"`
	ClientName    string            `json:"clientName,omitempty"`
	ClientVersion string            `json:"clientVersion,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
}

// HelloOKPayload carries server metadata returned in response to hello.
type HelloOKPayload struct {
	Version            string `json:"version"`
	ServerPID          uint32 `json:"serverPid"`
	Elevated           bool   `json:"elevated"`
	UnifiedSessionHost bool   `json:"unifiedSessionHost,omitempty"`
	SessionID          string `json:"sessionId,omitempty"`
	// ForwardRemote: the server's environment reaches remote computers the way
	// the client's does, so the client may use its shared SSH connections.
	ForwardRemote bool `json:"forwardRemote,omitempty"`
}

// CancelPayload requests cancellation of an in-flight call identified by Frame.ID.
type CancelPayload struct {
	Reason string `json:"reason,omitempty"`
}

// EngineCallPayload carries a one-shot CLI invocation request over the gateway pipe.
type EngineCallPayload struct {
	Argv         []string          `json:"argv"`
	WorkingDir   string            `json:"workingDir,omitempty"`
	Env          map[string]string `json:"env,omitempty"`
	Stdin        string            `json:"stdin,omitempty"`
	StreamEvents bool              `json:"streamEvents,omitempty"`
	TimeoutMs    int64             `json:"timeoutMs,omitempty"`
	NoHistory    bool              `json:"noHistory,omitempty"`
	// StdoutFile takes output too large or not UTF-8 to travel in the frame.
	StdoutFile string `json:"stdoutFile,omitempty"`
	// InProcessOnly refuses the call with errorCode "not_started" instead of spawning a worker.
	InProcessOnly bool `json:"inProcessOnly,omitempty"`
}

// EngineResultPayload carries the result of an engine_call frame.
type EngineResultPayload struct {
	ExitCode  int             `json:"exitCode"`
	Stdout    string          `json:"stdout,omitempty"`
	Stderr    string          `json:"stderr,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	InProcess bool            `json:"inProcess,omitempty"`
	// StdoutFile is set instead of Stdout when the output went to that file.
	StdoutFile string `json:"stdoutFile,omitempty"`
}

// StatusPayload carries resident gateway diagnostics.
type StatusPayload struct {
	Running            bool            `json:"running"`
	PID                int             `json:"pid,omitempty"`
	Version            string          `json:"version,omitempty"`
	PipePath           string          `json:"pipePath,omitempty"`
	Elevated           bool            `json:"elevated,omitempty"`
	UnifiedSessionHost bool            `json:"unifiedSessionHost,omitempty"`
	UptimeMs           int64           `json:"uptimeMs,omitempty"`
	ConnectedAgents    int             `json:"connectedAgents,omitempty"`
	ActiveOperations   int             `json:"activeOperations,omitempty"`
	IdleSpares         int             `json:"idleSpares,omitempty"`
	ActiveSessions     int             `json:"activeSessions,omitempty"`
	Memory             *MemorySnapshot `json:"memory,omitempty"`
	Caches             json.RawMessage `json:"caches,omitempty"`
	Config             *ConfigSnapshot `json:"config,omitempty"`
}

// ShutdownPayload carries coordinated shutdown request or acknowledgement fields.
type ShutdownPayload struct {
	Force           bool   `json:"force,omitempty"`
	Reason          string `json:"reason,omitempty"`
	Stopping        bool   `json:"stopping,omitempty"`
	ActiveSessions  int    `json:"activeSessions,omitempty"`
	ConnectedAgents int    `json:"connectedAgents,omitempty"`
}

// Frame is one newline-delimited JSON envelope on the gateway IPC channel.
type Frame struct {
	Protocol     int                  `json:"protocol"`
	Type         string               `json:"type"`
	ID           string               `json:"id,omitempty"`
	OK           *bool                `json:"ok,omitempty"`
	ErrorCode    string               `json:"errorCode,omitempty"`
	Error        string               `json:"error,omitempty"`
	Hello        *HelloPayload        `json:"hello,omitempty"`
	HelloOK      *HelloOKPayload      `json:"helloOk,omitempty"`
	Payload      json.RawMessage      `json:"payload,omitempty"`
	Cancel       *CancelPayload       `json:"cancel,omitempty"`
	EngineCall   *EngineCallPayload   `json:"engineCall,omitempty"`
	EngineResult *EngineResultPayload `json:"engineResult,omitempty"`
	Status       *StatusPayload       `json:"status,omitempty"`
	Shutdown     *ShutdownPayload     `json:"shutdown,omitempty"`
	TimestampMs  int64                `json:"timestampMs,omitempty"`
	ServerPID    int                  `json:"serverPid,omitempty"`
}

// BoolPtr returns a pointer to b for constructing Frame.OK cleanly.
func BoolPtr(b bool) *bool { return &b }

// ValidFrameType reports whether t is one of the recognized gateway frame types.
func ValidFrameType(t string) bool {
	switch t {
	case TypeHello,
		TypeHelloOK,
		TypeMCPMsg,
		TypeCancel,
		TypeEngineCall,
		TypeEngineResult,
		TypeStatus,
		TypeShutdown,
		TypePing,
		TypePong,
		TypeRemoteCall,
		TypeRemoteResult:
		return true
	default:
		return false
	}
}

// ValidateFrame verifies protocol version, frame type, and per-type invariants.
func ValidateFrame(f Frame) error {
	if f.Protocol != ProtocolVersion {
		return fmt.Errorf("%w: got %d, want %d", ErrUnsupportedProtocol, f.Protocol, ProtocolVersion)
	}
	if !ValidFrameType(f.Type) {
		return fmt.Errorf("%w: %q", ErrUnknownFrameType, f.Type)
	}
	switch f.Type {
	case TypeHello:
		if f.Hello == nil {
			return fmt.Errorf("%w: hello frame requires hello payload", ErrInvalidFrame)
		}
	case TypeHelloOK:
		if f.OK == nil {
			return fmt.Errorf("%w: hello_ok frame requires ok field", ErrInvalidFrame)
		}
		if *f.OK && f.HelloOK == nil {
			return fmt.Errorf("%w: successful hello_ok frame requires helloOk payload", ErrInvalidFrame)
		}
	case TypeMCPMsg:
		if len(bytes.TrimSpace(f.Payload)) == 0 || !json.Valid(f.Payload) {
			return fmt.Errorf("%w: mcp_msg frame requires valid JSON payload", ErrInvalidFrame)
		}
	case TypeCancel:
		if strings.TrimSpace(f.ID) == "" {
			return fmt.Errorf("%w: cancel frame requires non-empty id", ErrInvalidFrame)
		}
	case TypeEngineCall:
		if f.EngineCall == nil || len(f.EngineCall.Argv) == 0 {
			return fmt.Errorf("%w: engine_call frame requires non-empty engineCall.argv", ErrInvalidFrame)
		}
	case TypeRemoteCall:
		if len(bytes.TrimSpace(f.Payload)) == 0 {
			return fmt.Errorf("%w: remote_call frame requires a payload", ErrInvalidFrame)
		}
	}
	if len(bytes.TrimSpace(f.Payload)) > 0 && !json.Valid(f.Payload) {
		return fmt.Errorf("%w: payload must be valid JSON", ErrInvalidFrame)
	}
	if len(f.Status.caches()) > 0 && !json.Valid(f.Status.caches()) {
		return fmt.Errorf("%w: status.caches must be valid JSON", ErrInvalidFrame)
	}
	if f.EngineResult != nil && len(bytes.TrimSpace(f.EngineResult.Result)) > 0 && !json.Valid(f.EngineResult.Result) {
		return fmt.Errorf("%w: engineResult.result must be valid JSON", ErrInvalidFrame)
	}
	return nil
}

func (s *StatusPayload) caches() []byte {
	if s == nil {
		return nil
	}
	return bytes.TrimSpace(s.Caches)
}

// EncodeFrame validates and encodes f as a single NDJSON line ending with '\n'.
func EncodeFrame(f Frame, maxBytes int) ([]byte, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	if err := ValidateFrame(f); err != nil {
		return nil, err
	}
	data, err := json.Marshal(f)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidFrame, err)
	}
	if len(data)+1 > maxBytes {
		return nil, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(data)+1, maxBytes)
	}
	return append(data, '\n'), nil
}

// DecodeFrame parses and validates a single NDJSON frame line.
func DecodeFrame(line []byte, maxBytes int) (Frame, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	if len(line) > maxBytes {
		return Frame{}, fmt.Errorf("%w: %d > %d bytes", ErrFrameTooLarge, len(line), maxBytes)
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return Frame{}, fmt.Errorf("%w: expected a JSON object", ErrMalformedFrame)
	}

	var rawFields map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &rawFields); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrMalformedFrame, err)
	}
	rawProto, ok := rawFields["protocol"]
	if !ok {
		return Frame{}, fmt.Errorf("%w: missing protocol field", ErrUnsupportedProtocol)
	}
	protoStr := string(bytes.TrimSpace(rawProto))
	if protoStr == "" || strings.ContainsAny(protoStr, ".eE\"tfn[{") {
		return Frame{}, fmt.Errorf("%w: protocol must be integer %d", ErrUnsupportedProtocol, ProtocolVersion)
	}
	protoVal, err := strconv.Atoi(protoStr)
	if err != nil {
		return Frame{}, fmt.Errorf("%w: invalid protocol %q", ErrUnsupportedProtocol, protoStr)
	}
	if protoVal != ProtocolVersion {
		return Frame{}, fmt.Errorf("%w: got %d, want %d", ErrUnsupportedProtocol, protoVal, ProtocolVersion)
	}

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var frame Frame
	if err := dec.Decode(&frame); err != nil {
		return Frame{}, fmt.Errorf("%w: %v", ErrMalformedFrame, err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return Frame{}, fmt.Errorf("%w: trailing data after JSON object", ErrMalformedFrame)
	}
	if err := ValidateFrame(frame); err != nil {
		return Frame{}, err
	}
	return frame, nil
}

// FrameReader reads bounded NDJSON frames from a persistent stream using one
// buffered reader so back-to-back pipelined frames are never lost.
type FrameReader struct {
	br       *bufio.Reader
	maxBytes int
}

// NewFrameReader returns a FrameReader enforcing maxBytes per line.
func NewFrameReader(r io.Reader, maxBytes int) *FrameReader {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	bufSize := 64 * 1024
	if maxBytes < bufSize {
		bufSize = maxBytes
	}
	if bufSize < 128 {
		bufSize = 128
	}
	return &FrameReader{
		br:       bufio.NewReaderSize(r, bufSize),
		maxBytes: maxBytes,
	}
}

// ReadFrame reads, decodes, and validates the next NDJSON frame.
// When a frame exceeds maxBytes, ReadFrame drains the rest of the line so the
// stream remains aligned and returns ErrFrameTooLarge.
func (r *FrameReader) ReadFrame() (Frame, error) {
	line, err := r.readBoundedLine()
	if err != nil {
		return Frame{}, err
	}
	return DecodeFrame(line, r.maxBytes)
}

func (r *FrameReader) readBoundedLine() ([]byte, error) {
	var buf []byte
	tooLarge := false
	for {
		chunk, err := r.br.ReadSlice('\n')
		if !tooLarge {
			if len(buf)+len(chunk) > r.maxBytes {
				tooLarge = true
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == nil {
			if tooLarge {
				return nil, fmt.Errorf("%w: exceeded %d bytes", ErrFrameTooLarge, r.maxBytes)
			}
			return buf, nil
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if errors.Is(err, io.EOF) {
			if tooLarge {
				return nil, fmt.Errorf("%w: exceeded %d bytes", ErrFrameTooLarge, r.maxBytes)
			}
			if len(buf) == 0 {
				return nil, io.EOF
			}
			return buf, nil
		}
		return nil, err
	}
}

// FrameWriter writes bounded NDJSON frames safely from concurrent goroutines.
type FrameWriter struct {
	mu       sync.Mutex
	w        io.Writer
	maxBytes int
}

// NewFrameWriter returns a FrameWriter enforcing maxBytes per encoded line.
func NewFrameWriter(w io.Writer, maxBytes int) *FrameWriter {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxFrameBytes
	}
	return &FrameWriter{
		w:        w,
		maxBytes: maxBytes,
	}
}

// WriteFrame validates, encodes, and writes f atomically under the writer mutex.
func (w *FrameWriter) WriteFrame(f Frame) error {
	data, err := EncodeFrame(f, w.maxBytes)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	_, err = w.w.Write(data)
	return err
}
