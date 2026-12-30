//go:build windows

package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	defaultClientDialTimeout    = 2 * time.Second
	defaultClientStartTimeout   = 5 * time.Second
	defaultClientRequestTimeout = 35 * time.Second
	clientStartPollInterval     = 25 * time.Millisecond
)

// ClientOptions configures a named-pipe IPC client for the resident session host.
type ClientOptions struct {
	PipePath            string
	MutexName           string
	SessionsDir         string
	AutoStart           *bool
	Executable          string
	StartArgs           []string
	ExtraEnv            []string
	DialTimeout         time.Duration
	StartTimeout        time.Duration
	RequestTimeout      time.Duration
	IdleShutdownSeconds int
	CheckPipeOwner      func(net.Conn) bool
}

// Client talks to the per-user resident session host over its private local
// named pipe, optionally auto-starting the host detached on demand.
type Client struct {
	pipePath       string
	mutexName      string
	sessionsDir    string
	autoStart      bool
	executable     string
	startArgs      []string
	extraEnv       []string
	dialTimeout    time.Duration
	startTimeout   time.Duration
	requestTimeout time.Duration
	ownerCheck     func(net.Conn) bool
}

// NewClient constructs a Client with safe same-user defaults.
func NewClient(opts ClientOptions) (*Client, error) {
	_, sid, err := CurrentUserSID()
	if err != nil {
		return nil, err
	}
	defaultPipe, err := DefaultPipePath()
	if err != nil {
		return nil, err
	}
	defaultMutex, err := DefaultMutexName()
	if err != nil {
		return nil, err
	}

	pipePath := opts.PipePath
	if pipePath == "" {
		pipePath = defaultPipe
	}
	mutexName := opts.MutexName
	if mutexName == "" {
		mutexName = defaultMutex
	}
	autoStart := true
	if opts.AutoStart != nil {
		autoStart = *opts.AutoStart
	}
	exe := opts.Executable
	if exe == "" && autoStart {
		exe, err = os.Executable()
		if err != nil {
			return nil, fmt.Errorf("resolve executable path: %w", err)
		}
	}
	startArgs := opts.StartArgs
	if len(startArgs) == 0 {
		startArgs = []string{"session", InternalHostWord}
		if pipePath != defaultPipe {
			startArgs = append(startArgs, "--pipe", pipePath)
		}
		if mutexName != defaultMutex {
			startArgs = append(startArgs, "--mutex", mutexName)
		}
		if opts.IdleShutdownSeconds > 0 {
			startArgs = append(startArgs, "--idle", strconv.Itoa(opts.IdleShutdownSeconds))
		}
	}
	dialTimeout := opts.DialTimeout
	if dialTimeout <= 0 {
		dialTimeout = defaultClientDialTimeout
	}
	startTimeout := opts.StartTimeout
	if startTimeout <= 0 {
		startTimeout = defaultClientStartTimeout
	}
	reqTimeout := opts.RequestTimeout
	if reqTimeout <= 0 {
		reqTimeout = defaultClientRequestTimeout
	}
	ownerCheck := opts.CheckPipeOwner
	if ownerCheck == nil {
		ownerCheck = defaultOwnerCheck(sid)
	}

	return &Client{
		pipePath:       pipePath,
		mutexName:      mutexName,
		sessionsDir:    opts.SessionsDir,
		autoStart:      autoStart,
		executable:     exe,
		startArgs:      append([]string(nil), startArgs...),
		extraEnv:       append([]string(nil), opts.ExtraEnv...),
		dialTimeout:    dialTimeout,
		startTimeout:   startTimeout,
		requestTimeout: reqTimeout,
		ownerCheck:     ownerCheck,
	}, nil
}

// LaunchDetachedHost starts the resident session host process hidden
// (CREATE_NO_WINDOW) and detached from the caller's process group (attempting
// CREATE_BREAKAWAY_FROM_JOB first, falling back when the caller job forbids it).
func LaunchDetachedHost(exe string, args []string, extraEnv []string) (int, error) {
	if exe == "" {
		return 0, errors.New("host executable path must not be empty")
	}
	const baseFlags = windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP | windows.CREATE_UNICODE_ENVIRONMENT
	var (
		cmd *exec.Cmd
		err error
	)
	for _, extra := range []uint32{windows.CREATE_BREAKAWAY_FROM_JOB, 0} {
		cmd = exec.Command(exe, args...)
		cmd.Stdin = nil
		cmd.Stdout = nil
		cmd.Stderr = nil
		if len(extraEnv) > 0 {
			cmd.Env = append(os.Environ(), extraEnv...)
		}
		cmd.SysProcAttr = &syscall.SysProcAttr{
			CreationFlags: baseFlags | extra,
		}
		if err = cmd.Start(); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			break
		}
	}
	if err != nil {
		return 0, fmt.Errorf("start session host: %w", err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// EnsureRunning verifies that a resident host is listening and verified on the
// pipe, auto-starting it detached if missing and AutoStart is enabled.
func (c *Client) EnsureRunning(ctx context.Context) error {
	dialCtx, cancel := context.WithTimeout(ctx, c.dialTimeout)
	conn, err := dialUserPipe(dialCtx, c.pipePath, c.ownerCheck)
	cancel()
	if err == nil {
		_ = conn.Close()
		return nil
	}
	if !errors.Is(err, ErrHostNotRunning) {
		return err
	}
	if !c.autoStart {
		return ErrHostNotRunning
	}

	if _, err := LaunchDetachedHost(c.executable, c.startArgs, c.extraEnv); err != nil {
		return err
	}

	deadline := time.Now().Add(c.startTimeout)
	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return fmt.Errorf("session host did not become ready within %s", c.startTimeout)
		}
		attemptTimeout := c.dialTimeout
		if remaining < attemptTimeout {
			attemptTimeout = remaining
		}
		aCtx, aCancel := context.WithTimeout(ctx, attemptTimeout)
		conn, err := dialUserPipe(aCtx, c.pipePath, c.ownerCheck)
		aCancel()
		if err == nil {
			_ = conn.Close()
			return nil
		}
		if !errors.Is(err, ErrHostNotRunning) {
			return err
		}
		timer := time.NewTimer(clientStartPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

func (c *Client) roundTrip(ctx context.Context, req IPCRequest, timeout time.Duration) (IPCResponse, error) {
	req.Protocol = IPCProtocolVersion
	if timeout <= 0 {
		timeout = c.requestTimeout
	}
	dialCtx, cancel := context.WithTimeout(ctx, c.dialTimeout)
	conn, err := dialUserPipe(dialCtx, c.pipePath, c.ownerCheck)
	cancel()
	if err != nil {
		return IPCResponse{}, err
	}
	defer conn.Close()

	deadline := time.Now().Add(timeout)
	if dl, ok := ctx.Deadline(); ok && dl.Before(deadline) {
		deadline = dl
	}
	_ = conn.SetDeadline(deadline)

	if err := writeIPCMessage(conn, req, ipcMaxRequestBytes); err != nil {
		return IPCResponse{}, fmt.Errorf("send ipc request: %w", err)
	}
	raw, err := readIPCMessage(conn, ipcMaxResponseBytes)
	if err != nil {
		return IPCResponse{}, fmt.Errorf("read ipc response: %w", err)
	}
	var resp IPCResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return IPCResponse{}, fmt.Errorf("decode ipc response: %w", err)
	}
	if !resp.OK {
		return resp, ipcResponseToError(resp)
	}
	return resp, nil
}

// Ping checks host liveness and protocol version without auto-starting.
func (c *Client) Ping(ctx context.Context) (IPCPingResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{Op: OpPing}, c.dialTimeout)
	if err != nil {
		return IPCPingResult{}, err
	}
	if resp.Ping == nil {
		return IPCPingResult{}, errors.New("missing ping result in ipc response")
	}
	return *resp.Ping, nil
}

// StartDetailed sends a start request, auto-starting the resident host on
// demand when AutoStart is enabled, and returns the full structured result
// including normal slot-full responses naming current holders.
func (c *Client) StartDetailed(ctx context.Context, req StartRequest, sender string, senderRole SenderRole) (IPCStartResult, error) {
	var callerSessionID, callerSessionDepth string
	if req.CallerEnv != nil {
		callerSessionID, _ = lookupSliceEnv(req.CallerEnv, EnvSessionID)
		callerSessionDepth, _ = lookupSliceEnv(req.CallerEnv, EnvSessionDepth)
	} else {
		callerSessionID, _ = os.LookupEnv(EnvSessionID)
		callerSessionDepth, _ = os.LookupEnv(EnvSessionDepth)
	}

	ipcReq := IPCRequest{
		Op: OpStart,
		Start: &IPCStartParams{
			Profile:            req.Profile,
			Command:            req.Command,
			Program:            req.Program,
			Args:               req.Args,
			Cwd:                req.Cwd,
			Prompt:             req.Prompt,
			Title:              req.Title,
			Model:              req.Model,
			Env:                req.Env,
			Slots:              req.Slots,
			WaitSeconds:        req.WaitSeconds,
			ParentSessionID:    req.ParentSessionID,
			ParentDepth:        req.ParentDepth,
			CallerSessionID:    callerSessionID,
			CallerSessionDepth: callerSessionDepth,
			StartSender:        sender,
			StartSenderRole:    senderRole,
			AgentID:            req.AgentID,
			Project:            req.Project,
			Ticket:             req.Ticket,
		},
	}

	timeout := c.requestTimeout
	if req.WaitSeconds != nil && *req.WaitSeconds > 0 {
		waitSecs := *req.WaitSeconds
		if waitSecs > MaxAllowedSlotWaitSeconds {
			waitSecs = MaxAllowedSlotWaitSeconds
		}
		need := time.Duration(waitSecs)*time.Second + 15*time.Second
		if need > timeout {
			timeout = need
		}
	}

	resp, err := c.roundTrip(ctx, ipcReq, timeout)
	if errors.Is(err, ErrHostNotRunning) && c.autoStart {
		if eerr := c.EnsureRunning(ctx); eerr != nil {
			return IPCStartResult{}, eerr
		}
		resp, err = c.roundTrip(ctx, ipcReq, timeout)
	}
	if err != nil {
		return IPCStartResult{}, err
	}
	if resp.Start == nil {
		return IPCStartResult{}, errors.New("missing start result in ipc response")
	}
	if resp.Start.SlotFull != nil {
		resp.Start.SlotFull.Waited = time.Duration(resp.Start.SlotFull.WaitedMs) * time.Millisecond
	}
	return *resp.Start, nil
}

// Start sends a start request, auto-starting the resident host on demand when
// AutoStart is enabled. When a requested slot is full, it returns *SlotFullError.
func (c *Client) Start(ctx context.Context, req StartRequest, sender string, senderRole SenderRole) (SessionInfo, error) {
	res, err := c.StartDetailed(ctx, req, sender, senderRole)
	if err != nil {
		return SessionInfo{}, err
	}
	if res.SlotFull != nil {
		return SessionInfo{}, res.SlotFull
	}
	return res.Session, nil
}

// List returns active (or all, when all is true) sessions without auto-starting
// the resident host. When the host is not running, an empty list with
// HostRunning=false is returned.
func (c *Client) List(ctx context.Context, all bool) (IPCListResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op:   OpList,
		List: &IPCListParams{All: all},
	}, c.requestTimeout)
	if errors.Is(err, ErrHostNotRunning) {
		return IPCListResult{Sessions: []SessionInfo{}, HostRunning: false}, nil
	}
	if err != nil {
		return IPCListResult{}, err
	}
	if resp.List == nil {
		return IPCListResult{Sessions: []SessionInfo{}, HostRunning: true}, nil
	}
	if resp.List.Sessions == nil {
		resp.List.Sessions = []SessionInfo{}
	}
	return *resp.List, nil
}

// Status returns metadata, provider session id, and sender-attributed message
// records for one session.
func (c *Client) Status(ctx context.Context, id string) (IPCStatusResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op:     OpStatus,
		Status: &IPCStatusParams{ID: id},
	}, c.requestTimeout)
	if err != nil {
		return IPCStatusResult{}, err
	}
	if resp.Status == nil {
		return IPCStatusResult{}, errors.New("missing status result in ipc response")
	}
	return *resp.Status, nil
}

// Output reads session output from a byte offset with optional bounded follow.
// When the host is not running, it falls back to reading the saved session log
// file from disk.
func (c *Client) Output(ctx context.Context, params IPCOutputParams) (IPCOutputResult, error) {
	timeout := c.requestTimeout
	if params.FollowMs > 0 {
		need := time.Duration(params.FollowMs)*time.Millisecond + 5*time.Second
		if need > timeout {
			timeout = need
		}
	}
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op:     OpOutput,
		Output: &params,
	}, timeout)
	if errors.Is(err, ErrHostNotRunning) {
		return c.readSavedOutput(params)
	}
	if err != nil {
		return IPCOutputResult{}, err
	}
	if resp.Output == nil {
		return IPCOutputResult{}, errors.New("missing output result in ipc response")
	}
	return *resp.Output, nil
}

func (c *Client) readSavedOutput(params IPCOutputParams) (IPCOutputResult, error) {
	if err := ValidateSessionID(params.ID); err != nil {
		return IPCOutputResult{}, refusef(ReasonInvalidInput, "%s", err.Error())
	}
	if params.Offset < 0 {
		return IPCOutputResult{}, refusef(ReasonInvalidInput, "offset must be non-negative")
	}
	maxBytes := params.MaxBytes
	if maxBytes <= 0 {
		maxBytes = defaultMaxBytes
	}
	if maxBytes > ipcMaxOutputBytes {
		maxBytes = ipcMaxOutputBytes
	}
	var (
		logPath string
		err     error
	)
	if c.sessionsDir != "" {
		logPath, err = LogPathInDir(c.sessionsDir, params.ID)
	} else {
		logPath, err = LogPath(params.ID)
	}
	if err != nil {
		return IPCOutputResult{}, err
	}
	chunk, err := ReadLogChunk(logPath, params.Offset, maxBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return IPCOutputResult{}, ErrHostNotRunning
		}
		return IPCOutputResult{}, err
	}
	return IPCOutputResult{
		ID:         params.ID,
		Data:       string(chunk.Data),
		Offset:     chunk.Offset,
		NextOffset: chunk.NextOffset,
		TotalSize:  chunk.TotalSize,
		EOF:        chunk.EOF,
		Done:       chunk.NextOffset >= chunk.TotalSize,
		LogPath:    logPath,
	}, nil
}

// Message sends a sender-attributed message into a running session.
func (c *Client) Message(ctx context.Context, id, sender string, role SenderRole, text string) (IPCMessageResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op: OpMessage,
		Message: &IPCMessageParams{
			ID:         id,
			Sender:     sender,
			SenderRole: role,
			Text:       text,
		},
	}, c.requestTimeout)
	if err != nil {
		return IPCMessageResult{}, err
	}
	if resp.Message == nil {
		return IPCMessageResult{}, errors.New("missing message result in ipc response")
	}
	return *resp.Message, nil
}

// Interrupt interrupts the active turn of a running session without killing it.
func (c *Client) Interrupt(ctx context.Context, id string) (IPCInterruptResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op:        OpInterrupt,
		Interrupt: &IPCInterruptParams{ID: id},
	}, c.requestTimeout)
	if err != nil {
		return IPCInterruptResult{}, err
	}
	if resp.Interrupt == nil {
		return IPCInterruptResult{}, errors.New("missing interrupt result in ipc response")
	}
	return *resp.Interrupt, nil
}

// Stop politely stops a session and terminates its process tree after grace.
func (c *Client) Stop(ctx context.Context, id string, grace time.Duration) (SessionInfo, error) {
	var graceMs int64
	if grace > 0 {
		graceMs = grace.Milliseconds()
		if graceMs == 0 {
			graceMs = 1
		}
	}
	timeout := c.requestTimeout
	if grace > 0 {
		need := grace + 10*time.Second
		if need > timeout {
			timeout = need
		}
	}
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op: OpStop,
		Stop: &IPCStopParams{
			ID:      id,
			GraceMs: graceMs,
		},
	}, timeout)
	if err != nil {
		return SessionInfo{}, err
	}
	if resp.Stop == nil {
		return SessionInfo{}, errors.New("missing stop result in ipc response")
	}
	return resp.Stop.Session, nil
}

// Resources queries live host RAM, CPU, and slot state without auto-starting
// the resident session host.
func (c *Client) Resources(ctx context.Context, params IPCResourcesParams) (IPCResourcesResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op:        OpResources,
		Resources: &params,
	}, c.requestTimeout)
	if err != nil {
		return IPCResourcesResult{}, err
	}
	if resp.Resources == nil {
		return IPCResourcesResult{}, errors.New("missing resources result in ipc response")
	}
	if resp.Resources.Slots == nil {
		resp.Resources.Slots = []SlotState{}
	}
	return *resp.Resources, nil
}

// Deliver pushes an AGENT-MESSAGES schema-1 message to matching live hosted
// sessions without auto-starting the resident host. When no host is running,
// it returns HostRunning=false with empty Outcomes and a nil error.
func (c *Client) Deliver(ctx context.Context, params IPCDeliverParams) (IPCDeliverResult, error) {
	resp, err := c.roundTrip(ctx, IPCRequest{
		Op:      OpDeliver,
		Deliver: &params,
	}, c.requestTimeout)
	if errors.Is(err, ErrHostNotRunning) {
		return IPCDeliverResult{
			MsgID:       params.MsgID,
			Outcomes:    []IPCDeliverOutcome{},
			HostRunning: false,
		}, nil
	}
	if err != nil {
		return IPCDeliverResult{}, err
	}
	if resp.Deliver == nil {
		return IPCDeliverResult{
			MsgID:       params.MsgID,
			Outcomes:    []IPCDeliverOutcome{},
			HostRunning: true,
		}, nil
	}
	if resp.Deliver.Outcomes == nil {
		resp.Deliver.Outcomes = []IPCDeliverOutcome{}
	}
	return *resp.Deliver, nil
}
