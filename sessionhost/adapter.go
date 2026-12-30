package sessionhost

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

const readerBufSize = 64 * 1024

// StdioTransport provides the stdio pipes and exit signal used by a WireAdapter.
type StdioTransport interface {
	Stdin() io.WriteCloser
	CloseStdin() error
	Stdout() io.ReadCloser
	Stderr() io.ReadCloser
	Done() <-chan struct{}
}

// AdapterStartConfig configures WireAdapter.Start.
type AdapterStartConfig struct {
	SessionID       string
	Profile         Profile
	Model           string
	Cwd             string
	Prompt          string
	StartSender     string
	StartSenderRole SenderRole
	InitTimeout     time.Duration
	OnStateChange   func(State)
	OnOutput        func(stream string, line string)
	OnProviderID    func(string)
	OnMessageSent   func(MessageRecord)
}

func (c AdapterStartConfig) initTimeout() time.Duration {
	if c.InitTimeout > 0 {
		return c.InitTimeout
	}
	if c.Profile.InitTimeoutSeconds > 0 {
		return time.Duration(c.Profile.InitTimeoutSeconds) * time.Second
	}
	return DefaultInitTimeoutSeconds * time.Second
}

func (c AdapterStartConfig) startSender() (string, SenderRole) {
	role := c.StartSenderRole
	if !ValidSenderRole(role) {
		role = SenderRoleOwner
	}
	sender := strings.TrimSpace(c.StartSender)
	if sender == "" {
		sender = string(role)
	}
	return sender, role
}

// WireAdapter adapts a specific CLI stdio protocol to uniform session actions.
type WireAdapter interface {
	Protocol() Protocol
	Start(ctx context.Context, transport StdioTransport, cfg AdapterStartConfig) error
	SendMessage(ctx context.Context, sender string, senderRole SenderRole, text string) (DeliveryMode, error)
	Interrupt(ctx context.Context) (supported bool, err error)
	PoliteStop(ctx context.Context) error
	State() State
	ProviderSessionID() string
	WaitReaders(ctx context.Context) error
	Close() error
}

// NewAdapter constructs the WireAdapter for proto.
func NewAdapter(proto Protocol) (WireAdapter, error) {
	switch proto {
	case ProtocolClaudeStreamJSON:
		return newClaudeAdapter(), nil
	case ProtocolCodexAppServer:
		return newCodexAdapter(), nil
	case ProtocolACPStdio:
		return newACPAdapter(), nil
	case ProtocolRawStdio:
		return newRawAdapter(), nil
	default:
		return nil, fmt.Errorf("unsupported session protocol %q", proto)
	}
}

// readLines reads lines of arbitrary length from r, stripping trailing CR/LF,
// and calls onLine for each complete line (including a final non-empty line
// without a trailing newline).
func readLines(r io.Reader, onLine func(string)) {
	if r == nil {
		return
	}
	br := bufio.NewReaderSize(r, readerBufSize)
	for {
		line, err := br.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if onLine != nil {
				onLine(trimmed)
			}
		}
		if err != nil {
			return
		}
	}
}

func writeLineLocked(mu *sync.Mutex, w io.Writer, payload []byte) error {
	if w == nil {
		return io.ErrClosedPipe
	}
	buf := make([]byte, len(payload)+1)
	copy(buf, payload)
	buf[len(payload)] = '\n'
	mu.Lock()
	defer mu.Unlock()
	_, err := w.Write(buf)
	return err
}

func writeJSONLineLocked(mu *sync.Mutex, w io.Writer, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return writeLineLocked(mu, w, data)
}

func startReaderPair(stdout, stderr io.ReadCloser, onStdout func(string), onStderr func(string)) chan struct{} {
	done := make(chan struct{})
	var wg sync.WaitGroup
	if stdout != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			readLines(stdout, onStdout)
		}()
	}
	if stderr != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			readLines(stderr, onStderr)
		}()
	}
	go func() {
		wg.Wait()
		close(done)
	}()
	return done
}

func waitReadersDone(ctx context.Context, done <-chan struct{}) error {
	if done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

type jsonRPCResponse struct {
	Result json.RawMessage
	Err    *jsonRPCError
}

type jsonRPCError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *jsonRPCError) Error() string {
	return fmt.Sprintf("json-rpc error %d: %s", e.Code, e.Message)
}

func parseJSONRPCID(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, false
	}
	var id int64
	if err := json.Unmarshal(raw, &id); err != nil {
		return 0, false
	}
	return id, true
}

func flagValueFromArgs(args []string, flagName string) string {
	prefix := flagName + "="
	for i := 0; i < len(args); i++ {
		if args[i] == flagName && i+1 < len(args) {
			return strings.TrimSpace(args[i+1])
		}
		if strings.HasPrefix(args[i], prefix) {
			return strings.TrimSpace(strings.TrimPrefix(args[i], prefix))
		}
	}
	return ""
}

func hasFlagArg(args []string, flagName string) bool {
	for _, a := range args {
		if a == flagName {
			return true
		}
	}
	return false
}

func emitOutput(cb func(stream, line string), stream, line string) {
	if cb != nil {
		cb(stream, line)
	}
}

func emitState(cb func(State), state State) {
	if cb != nil {
		cb(state)
	}
}

func emitProviderID(cb func(string), id string) {
	if cb != nil && id != "" {
		cb(id)
	}
}

func emitMessageSent(cb func(MessageRecord), attr MessageAttribution, mode DeliveryMode) {
	if cb != nil {
		cb(MessageRecord{
			Sender:       attr.Sender,
			SenderRole:   attr.SenderRole,
			DeliveryMode: mode,
			SentAt:       time.Now().UTC(),
		})
	}
}
