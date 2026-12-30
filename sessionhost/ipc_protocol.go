package sessionhost

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	// IPCProtocolVersion is the wire protocol version spoken between the
	// resident session host and its local same-user named-pipe clients.
	IPCProtocolVersion = 1

	// InternalHostWord is the hidden internal subcommand word used to launch
	// the per-user resident session host ("filedo session _host").
	InternalHostWord = "_host"

	// IPC operation names.
	OpPing      = "ping"
	OpStart     = "start"
	OpList      = "list"
	OpStatus    = "status"
	OpOutput    = "output"
	OpMessage   = "message"
	OpInterrupt = "interrupt"
	OpStop      = "stop"
	OpResources = "resources"
	OpDeliver   = "deliver"

	// DeliveryViaSessionHost identifies delivery acks claimed by the session host (AGENT-MESSAGES 0.2 rule 7).
	DeliveryViaSessionHost = "session-host"

	// DeliverStatus values returned in IPCDeliverOutcome.Status.
	DeliverStatusDelivered        = "delivered"
	DeliverStatusAlreadyDelivered = "already-delivered"
	DeliverStatusFailed           = "failed"

	// StartStatus values returned in IPCStartResult.Status.
	StartStatusStarted  = "started"
	StartStatusSlotFull = "slot-full"

	// Host error codes returned in IPCResponse.ErrorCode.
	ErrCodeNotFound     = "not-found"
	ErrCodeEnded        = "ended"
	ErrCodeBadRequest   = "bad-request"
	ErrCodeProtocol     = "protocol"
	ErrCodeUnauthorized = "unauthorized"
	ErrCodeInternal     = "internal"

	ipcMaxRequestBytes  = 1 << 20 // 1 MiB
	ipcMaxResponseBytes = 2 << 20 // 2 MiB
	ipcMaxOutputBytes   = 512 * 1024
	ipcMaxFollowMs      = 30000
	ipcMaxStopGraceMs   = 60000
)

var (
	// ErrHostAlreadyRunning is returned when another session host instance
	// already owns the per-user per-session single-instance mutex.
	ErrHostAlreadyRunning = errors.New("session host is already running")

	// ErrHostNotRunning is returned when no resident session host is listening
	// on the target named pipe (and auto-start is disabled or not applicable).
	ErrHostNotRunning = errors.New("session host is not running")

	// ErrWrongPipeOwner is returned when the server side of the named pipe is
	// not owned by the expected Windows account SID.
	ErrWrongPipeOwner = errors.New("session host pipe owner verification failed")

	// ErrSessionNotFound is returned when a requested session id is unknown.
	ErrSessionNotFound = errors.New("session not found")
)

// HostError represents a structured non-policy error returned over IPC.
type HostError struct {
	Code    string
	Message string
}

func (e *HostError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Code != "" {
		return "session host error: " + e.Code
	}
	return "session host error"
}

// Unwrap lets callers match errors.Is(err, ErrSessionNotFound).
func (e *HostError) Unwrap() error {
	if e.Code == ErrCodeNotFound {
		return ErrSessionNotFound
	}
	return nil
}

// IPCRequest is the single newline-delimited JSON request frame sent per pipe connection.
type IPCRequest struct {
	Protocol  int                 `json:"protocol"`
	Op        string              `json:"op"`
	Start     *IPCStartParams     `json:"start,omitempty"`
	List      *IPCListParams      `json:"list,omitempty"`
	Status    *IPCStatusParams    `json:"status,omitempty"`
	Output    *IPCOutputParams    `json:"output,omitempty"`
	Message   *IPCMessageParams   `json:"message,omitempty"`
	Interrupt *IPCInterruptParams `json:"interrupt,omitempty"`
	Stop      *IPCStopParams      `json:"stop,omitempty"`
	Resources *IPCResourcesParams `json:"resources,omitempty"`
	Deliver   *IPCDeliverParams   `json:"deliver,omitempty"`
}

// IPCStartParams carries parameters for OpStart.
type IPCStartParams struct {
	Profile            string            `json:"profile"`
	Command            string            `json:"command,omitempty"`
	Program            string            `json:"program,omitempty"`
	Args               []string          `json:"args,omitempty"`
	Cwd                string            `json:"cwd,omitempty"`
	Prompt             string            `json:"prompt,omitempty"`
	Title              string            `json:"title,omitempty"`
	Model              string            `json:"model,omitempty"`
	Env                map[string]string `json:"env,omitempty"`
	Slots              []string          `json:"slots,omitempty"`
	WaitSeconds        *int              `json:"waitSeconds,omitempty"`
	ParentSessionID    string            `json:"parentSessionId,omitempty"`
	ParentDepth        *int              `json:"parentDepth,omitempty"`
	CallerSessionID    string            `json:"callerSessionId,omitempty"`
	CallerSessionDepth string            `json:"callerSessionDepth,omitempty"`
	StartSender        string            `json:"startSender,omitempty"`
	StartSenderRole    SenderRole        `json:"startSenderRole,omitempty"`
	AgentID            string            `json:"agentId,omitempty"`
	Project            string            `json:"project,omitempty"`
	Ticket             string            `json:"ticket,omitempty"`
}

// IPCListParams carries parameters for OpList.
type IPCListParams struct {
	All bool `json:"all,omitempty"`
}

// IPCStatusParams carries parameters for OpStatus.
type IPCStatusParams struct {
	ID string `json:"id"`
}

// IPCOutputParams carries parameters for OpOutput.
type IPCOutputParams struct {
	ID       string `json:"id"`
	Offset   int64  `json:"offset,omitempty"`
	MaxBytes int    `json:"maxBytes,omitempty"`
	FollowMs int64  `json:"followMs,omitempty"`
}

// IPCMessageParams carries parameters for OpMessage.
type IPCMessageParams struct {
	ID         string     `json:"id"`
	Sender     string     `json:"sender,omitempty"`
	SenderRole SenderRole `json:"senderRole"`
	Text       string     `json:"text"`
}

// IPCInterruptParams carries parameters for OpInterrupt.
type IPCInterruptParams struct {
	ID string `json:"id"`
}

// IPCStopParams carries parameters for OpStop.
type IPCStopParams struct {
	ID      string `json:"id"`
	GraceMs int64  `json:"graceMs,omitempty"`
}

// IPCResourcesParams carries optional parameters for OpResources.
type IPCResourcesParams struct {
	CPUSampleMs int `json:"cpuSampleMs,omitempty"`
}

// IPCDeliverParams carries an AGENT-MESSAGES schema-1 coordination message for OpDeliver.
type IPCDeliverParams struct {
	MessagesDir string   `json:"messagesDir,omitempty"`
	MsgID       string   `json:"msgId"`
	At          string   `json:"at"`
	Kind        string   `json:"kind"`
	TargetType  string   `json:"targetType"`
	TargetValue string   `json:"targetValue"`
	SenderID    string   `json:"senderId"`
	SenderName  string   `json:"senderName,omitempty"`
	SenderProg  string   `json:"senderProgram,omitempty"`
	SenderProj  string   `json:"senderProject,omitempty"`
	SenderTkt   string   `json:"senderTicket,omitempty"`
	Authority   string   `json:"authority"`
	Text        string   `json:"text"`
	Ticket      string   `json:"ticket,omitempty"`
	Paths       []string `json:"paths,omitempty"`
	ExpiresAt   string   `json:"expiresAt,omitempty"`
}

// IPCDeliverOutcome reports the per-session delivery result from OpDeliver.
type IPCDeliverOutcome struct {
	SessionID    string       `json:"sessionId"`
	ReceiverID   string       `json:"receiverId"`
	Status       string       `json:"status"`
	Via          string       `json:"via,omitempty"`
	DeliveryMode DeliveryMode `json:"deliveryMode,omitempty"`
	Interrupted  bool         `json:"interrupted,omitempty"`
	Paused       bool         `json:"paused,omitempty"`
	PausedUntil  string       `json:"pausedUntil,omitempty"`
	AckPath      string       `json:"ackPath,omitempty"`
	Error        string       `json:"error,omitempty"`
}

// IPCDeliverResult is returned by OpDeliver.
type IPCDeliverResult struct {
	MsgID       string              `json:"msgId"`
	Matched     int                 `json:"matched"`
	Delivered   int                 `json:"delivered"`
	Outcomes    []IPCDeliverOutcome `json:"outcomes"`
	HostRunning bool                `json:"hostRunning"`
}

// IPCResponse is the single newline-delimited JSON response frame returned per pipe connection.
type IPCResponse struct {
	Protocol    int                 `json:"protocol"`
	OK          bool                `json:"ok"`
	ErrorCode   string              `json:"errorCode,omitempty"`
	Error       string              `json:"error,omitempty"`
	MemoryFloor *MemoryFloorError   `json:"memoryFloor,omitempty"`
	Ping        *IPCPingResult      `json:"ping,omitempty"`
	Start       *IPCStartResult     `json:"start,omitempty"`
	List        *IPCListResult      `json:"list,omitempty"`
	Status      *IPCStatusResult    `json:"status,omitempty"`
	Output      *IPCOutputResult    `json:"output,omitempty"`
	Message     *IPCMessageResult   `json:"message,omitempty"`
	Interrupt   *IPCInterruptResult `json:"interrupt,omitempty"`
	Stop        *IPCStopResult      `json:"stop,omitempty"`
	Resources   *IPCResourcesResult `json:"resources,omitempty"`
	Deliver     *IPCDeliverResult   `json:"deliver,omitempty"`
}

// IPCPingResult is returned by OpPing.
type IPCPingResult struct {
	HostPID  int `json:"hostPid"`
	Protocol int `json:"protocol"`
}

// IPCStartResult is returned by OpStart.
type IPCStartResult struct {
	Status   string         `json:"status,omitempty"`
	Session  SessionInfo    `json:"session,omitzero"`
	SlotFull *SlotFullError `json:"slotFull,omitempty"`
}

// IPCListResult is returned by OpList.
type IPCListResult struct {
	Sessions    []SessionInfo `json:"sessions"`
	HostPID     int           `json:"hostPid,omitempty"`
	HostRunning bool          `json:"hostRunning"`
}

// IPCStatusResult is returned by OpStatus.
type IPCStatusResult struct {
	Session           SessionInfo     `json:"session"`
	ProviderSessionID string          `json:"providerSessionId,omitempty"`
	Messages          []MessageRecord `json:"messages,omitempty"`
}

// IPCOutputResult is returned by OpOutput.
type IPCOutputResult struct {
	ID         string `json:"id"`
	Data       string `json:"data"`
	Offset     int64  `json:"offset"`
	NextOffset int64  `json:"nextOffset"`
	TotalSize  int64  `json:"totalSize"`
	EOF        bool   `json:"eof"`
	Done       bool   `json:"done"`
	State      State  `json:"state,omitempty"`
	LogPath    string `json:"logPath,omitempty"`
}

// IPCMessageResult is returned by OpMessage.
type IPCMessageResult struct {
	ID     string        `json:"id"`
	Record MessageRecord `json:"record"`
	State  State         `json:"state"`
}

// IPCInterruptResult is returned by OpInterrupt.
type IPCInterruptResult struct {
	ID        string `json:"id"`
	Supported bool   `json:"supported"`
	State     State  `json:"state"`
}

// IPCStopResult is returned by OpStop.
type IPCStopResult struct {
	Session SessionInfo `json:"session"`
}

// IPCMemoryResource reports live host memory and the configured floor.
type IPCMemoryResource struct {
	Status          string  `json:"status"`
	AvailableMB     *uint64 `json:"availableMB,omitempty"`
	TotalMB         *uint64 `json:"totalMB,omitempty"`
	AvailableBytes  *uint64 `json:"availableBytes,omitempty"`
	TotalBytes      *uint64 `json:"totalBytes,omitempty"`
	MinFreeMemoryMB uint64  `json:"minFreeMemoryMB"`
	Error           string  `json:"error,omitempty"`
}

// IPCResourcesResult is returned by OpResources.
type IPCResourcesResult struct {
	HostPID     int               `json:"hostPid,omitempty"`
	HostRunning bool              `json:"hostRunning"`
	Memory      IPCMemoryResource `json:"memory"`
	CPU         CPUSample         `json:"cpu"`
	SlotsStatus string            `json:"slotsStatus"`
	SlotsError  string            `json:"slotsError,omitempty"`
	Slots       []SlotState       `json:"slots"`
}

func isRefusalCode(code string) bool {
	switch RefusalReason(code) {
	case ReasonDisabled,
		ReasonUnknownProfile,
		ReasonCustomCommand,
		ReasonEnvNotAllowed,
		ReasonEnvInvalid,
		ReasonDepthLimit,
		ReasonSessionLimit,
		ReasonUnknownSlot,
		ReasonMemoryFloor,
		ReasonInvalidInput:
		return true
	default:
		return false
	}
}

func errorToIPCResponse(err error) IPCResponse {
	if err == nil {
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true}
	}
	if mfe, ok := IsMemoryFloorError(err); ok {
		mfeCopy := *mfe
		mfeCopy.Reason = RedactText(mfeCopy.Reason)
		return IPCResponse{
			Protocol:    IPCProtocolVersion,
			OK:          false,
			ErrorCode:   string(ReasonMemoryFloor),
			Error:       mfeCopy.Reason,
			MemoryFloor: &mfeCopy,
		}
	}
	var re *RefusalError
	if errors.As(err, &re) {
		return IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: string(re.Reason),
			Error:     RedactText(re.Message),
		}
	}
	var he *HostError
	if errors.As(err, &he) {
		return IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: he.Code,
			Error:     RedactText(he.Message),
		}
	}
	if errors.Is(err, ErrSessionNotFound) {
		return IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: ErrCodeNotFound,
			Error:     RedactText(err.Error()),
		}
	}
	return IPCResponse{
		Protocol:  IPCProtocolVersion,
		OK:        false,
		ErrorCode: ErrCodeInternal,
		Error:     RedactText(err.Error()),
	}
}

func ipcResponseToError(resp IPCResponse) error {
	if resp.OK {
		return nil
	}
	if resp.MemoryFloor != nil {
		mfe := *resp.MemoryFloor
		if mfe.Reason == "" {
			mfe.Reason = resp.Error
		}
		return &RefusalError{
			Reason:  ReasonMemoryFloor,
			Message: mfe.Reason,
			Cause:   &mfe,
		}
	}
	if isRefusalCode(resp.ErrorCode) {
		return &RefusalError{
			Reason:  RefusalReason(resp.ErrorCode),
			Message: resp.Error,
		}
	}
	return &HostError{
		Code:    resp.ErrorCode,
		Message: resp.Error,
	}
}

func readIPCMessage(r io.Reader, maxBytes int) ([]byte, error) {
	lr := io.LimitReader(r, int64(maxBytes)+1)
	br := bufio.NewReaderSize(lr, 8*1024)
	line, err := br.ReadBytes('\n')
	if err != nil {
		if errors.Is(err, io.EOF) && len(line) > 0 {
			if len(line) > maxBytes {
				return nil, fmt.Errorf("ipc message exceeds %d bytes", maxBytes)
			}
			return line, nil
		}
		return nil, err
	}
	if len(line) > maxBytes {
		return nil, fmt.Errorf("ipc message exceeds %d bytes", maxBytes)
	}
	return line, nil
}

func writeIPCMessage(w io.Writer, v any, maxBytes int) error {
	data, err := json.Marshal(v)
	if err != nil {
		return err
	}
	if len(data)+1 > maxBytes {
		return fmt.Errorf("ipc message exceeds %d bytes", maxBytes)
	}
	data = append(data, '\n')
	_, err = w.Write(data)
	return err
}

func lookupSliceEnv(env []string, key string) (string, bool) {
	for _, entry := range env {
		eq := strings.IndexByte(entry, '=')
		if eq <= 0 {
			continue
		}
		if strings.EqualFold(entry[:eq], key) {
			return entry[eq+1:], true
		}
	}
	return "", false
}
