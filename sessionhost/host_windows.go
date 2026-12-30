//go:build windows

package sessionhost

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

const (
	hostMaxConcurrentClients = 32
	hostReadDeadline         = 5 * time.Second
	hostWriteDeadline        = 10 * time.Second
	hostDefaultShutdownGrace = 2 * time.Second
	hostIdlePollInterval     = 200 * time.Millisecond
	hostOutputPollInterval   = 25 * time.Millisecond
)

// HostOptions configures the per-user resident session host server.
type HostOptions struct {
	PipePath            string
	MutexName           string
	SkipMutex           bool
	SessionsDir         string
	LoadConfig          func() (Config, error)
	MemoryReader        MemoryReader
	CPUReader           func(ctx context.Context, window time.Duration) CPUSample
	IdleShutdown        time.Duration // <0 disables idle shutdown; 0 uses cli-settings.json idleShutdownSeconds
	StopGrace           time.Duration
	ShutdownGrace       time.Duration
	MessagesDir         string
	WatcherPollInterval time.Duration
	VerifyClient        func(conn net.Conn, expectedSID *windows.SID) error
	OnReady             func(pipePath string)
}

// Host owns all active and ended managed sessions for one signed-in user
// session and serves local same-user named-pipe IPC requests.
type Host struct {
	opts          HostOptions
	userSIDStr    string
	userSID       *windows.SID
	pipePath      string
	mutexName     string
	loadConfig    func() (Config, error)
	memoryReader  MemoryReader
	cpuReader     func(ctx context.Context, window time.Duration) CPUSample
	slots         *SlotManager
	slotWatchWG   sync.WaitGroup
	stopGrace     time.Duration
	shutdownGrace time.Duration
	verifyClient  func(conn net.Conn, expectedSID *windows.SID) error

	mu                 sync.Mutex
	sessions           map[string]*ManagedSession
	starting           int
	waiting            int
	lastActivity       time.Time
	idleOverride       time.Duration
	idleFromCfg        time.Duration
	shuttingDown       bool
	listening          bool
	runCtx             context.Context
	watcherWG          sync.WaitGroup
	watcherRunning     bool
	watcherMessagesDir string
	testBeforeInject   func(sessionID string)
	deliverInflight    map[string]*deliverInflightEntry
	recentDeliveries   map[string]recentDeliverRecord
	recentDeliverKeys  []string
}

// NewHost constructs a Host with safe defaults resolved for the current user session.
func NewHost(opts HostOptions) (*Host, error) {
	sidStr, sid, err := CurrentUserSID()
	if err != nil {
		return nil, err
	}
	pipePath := opts.PipePath
	if pipePath == "" {
		pipePath, err = DefaultPipePath()
		if err != nil {
			return nil, err
		}
	}
	mutexName := opts.MutexName
	if mutexName == "" {
		mutexName, err = DefaultMutexName()
		if err != nil {
			return nil, err
		}
	}
	loader := opts.LoadConfig
	if loader == nil {
		loader = LoadConfig
	}
	memReader := opts.MemoryReader
	if memReader == nil {
		memReader = SampleMemory
	}
	cpuReader := opts.CPUReader
	if cpuReader == nil {
		cpuReader = SampleCPU
	}
	stopGrace := opts.StopGrace
	if stopGrace <= 0 {
		stopGrace = DefaultStopGrace
	}
	shutdownGrace := opts.ShutdownGrace
	if shutdownGrace <= 0 {
		shutdownGrace = hostDefaultShutdownGrace
	}
	verifier := opts.VerifyClient
	if verifier == nil {
		verifier = verifyPipeClientSID
	}
	idleFromCfg := time.Duration(DefaultIdleShutdownSeconds) * time.Second
	var initLimits map[string]int
	initMaxWait := time.Duration(DefaultMaxSlotWaitSeconds) * time.Second
	initMessagesDir := opts.MessagesDir
	if cfg, cerr := loader(); cerr == nil {
		if opts.IdleShutdown == 0 {
			idleFromCfg = time.Duration(cfg.IdleShutdownSeconds) * time.Second
		}
		initLimits = cfg.Slots
		initMaxWait = time.Duration(cfg.MaxSlotWaitSeconds) * time.Second
		if initMessagesDir == "" {
			initMessagesDir = cfg.AgentsMessagesDir
		}
	}
	slotMgr, serr := NewSlotManager(initLimits, initMaxWait)
	if serr != nil {
		slotMgr, _ = NewSlotManager(nil, initMaxWait)
	}
	return &Host{
		opts:               opts,
		userSIDStr:         sidStr,
		userSID:            sid,
		pipePath:           pipePath,
		mutexName:          mutexName,
		loadConfig:         loader,
		memoryReader:       memReader,
		cpuReader:          cpuReader,
		slots:              slotMgr,
		stopGrace:          stopGrace,
		shutdownGrace:      shutdownGrace,
		verifyClient:       verifier,
		sessions:           make(map[string]*ManagedSession),
		lastActivity:       time.Now(),
		idleOverride:       opts.IdleShutdown,
		idleFromCfg:        idleFromCfg,
		watcherMessagesDir: initMessagesDir,
	}, nil
}

// PipePath returns the named pipe path this host listens on.
func (h *Host) PipePath() string {
	return h.pipePath
}

// MutexName returns the single-instance mutex name owned by this host.
func (h *Host) MutexName() string {
	return h.mutexName
}

// Run acquires the single-instance mutex (unless SkipMutex), listens on the
// private same-user named pipe, serves requests until ctx ends or the idle
// timeout fires, and terminates all owned session Job Objects before returning.
func (h *Host) Run(ctx context.Context) error {
	var mtx *HostMutex
	if !h.opts.SkipMutex {
		var err error
		mtx, err = AcquireHostMutex(h.mutexName)
		if err != nil {
			return err
		}
		defer mtx.Release()
	}

	listener, err := ListenUserPipe(h.pipePath, h.userSIDStr)
	if err != nil {
		return fmt.Errorf("listen session host pipe %s: %w", h.pipePath, err)
	}

	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	stopClose := context.AfterFunc(runCtx, func() {
		_ = listener.Close()
	})
	defer stopClose()

	h.mu.Lock()
	h.lastActivity = time.Now()
	h.shuttingDown = false
	h.listening = true
	h.runCtx = runCtx
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		h.listening = false
		h.mu.Unlock()
	}()

	if h.opts.OnReady != nil {
		h.opts.OnReady(h.pipePath)
	}

	idleDone := make(chan struct{})
	go func() {
		defer close(idleDone)
		h.watchIdle(runCtx, cancel)
	}()

	var wg sync.WaitGroup
	slots := make(chan struct{}, hostMaxConcurrentClients)
	var serveErr error

acceptLoop:
	for {
		select {
		case slots <- struct{}{}:
		case <-runCtx.Done():
			break acceptLoop
		}
		conn, err := acceptPipeWithContext(runCtx, listener)
		if err != nil {
			<-slots
			if runCtx.Err() != nil {
				break acceptLoop
			}
			serveErr = fmt.Errorf("accept session host pipe: %w", err)
			cancel()
			break acceptLoop
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			defer conn.Close()
			defer func() {
				if r := recover(); r != nil {
					_ = r
				}
			}()
			h.serveConn(runCtx, conn)
		}()
	}

	h.mu.Lock()
	h.shuttingDown = true
	h.mu.Unlock()

	_ = listener.Close()
	cancel()
	<-idleDone
	wg.Wait()
	h.shutdownAllSessions()
	h.watcherWG.Wait()
	h.slotWatchWG.Wait()
	return serveErr
}

func (h *Host) watchIdle(ctx context.Context, cancel context.CancelFunc) {
	poll := hostIdlePollInterval
	h.mu.Lock()
	if h.idleOverride > 0 && h.idleOverride/4 < poll && h.idleOverride/4 >= 10*time.Millisecond {
		poll = h.idleOverride / 4
	}
	h.mu.Unlock()

	ticker := time.NewTicker(poll)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			h.mu.Lock()
			idle := h.idleOverride
			if idle == 0 {
				idle = h.idleFromCfg
			}
			active := h.starting + h.waiting + h.activeCountLocked()
			elapsed := time.Since(h.lastActivity)
			h.mu.Unlock()
			if idle > 0 && active == 0 && elapsed >= idle {
				cancel()
				return
			}
		}
	}
}

// Listening reports whether Run holds the session host's pipe now.
func (h *Host) Listening() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.listening
}

// ActiveSessionCount counts the sessions that are starting, waiting or running.
// A process that hosts more than sessions must not exit while it is not zero.
func (h *Host) ActiveSessionCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.starting + h.waiting + h.activeCountLocked()
}

func (h *Host) activeCountLocked() int {
	n := 0
	for _, s := range h.sessions {
		if !s.Info().State.IsTerminal() {
			n++
		}
	}
	return n
}

func (h *Host) touchActivity() {
	h.mu.Lock()
	h.lastActivity = time.Now()
	h.mu.Unlock()
}

func (h *Host) shutdownAllSessions() {
	h.mu.Lock()
	list := make([]*ManagedSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		list = append(list, s)
	}
	h.mu.Unlock()

	if len(list) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), h.shutdownGrace+defaultTerminateWait+time.Second)
	defer cancel()

	var wg sync.WaitGroup
	for _, s := range list {
		wg.Add(1)
		go func(sess *ManagedSession) {
			defer wg.Done()
			_, _ = sess.Stop(ctx, h.shutdownGrace)
			h.slots.Release(sess.ID())
		}(s)
	}
	wg.Wait()
}

func (h *Host) serveConn(ctx context.Context, conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(hostReadDeadline))
	line, err := readIPCMessage(conn, ipcMaxRequestBytes)
	if err != nil {
		return
	}

	// Windows permits ImpersonateNamedPipeClient only after at least one read.
	if err := h.verifyClient(conn, h.userSID); err != nil {
		h.writeResponse(conn, IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: ErrCodeUnauthorized,
			Error:     "client verification failed",
		})
		return
	}

	clientPID := pipeClientPID(conn)

	var req IPCRequest
	if err := json.Unmarshal(line, &req); err != nil {
		h.writeResponse(conn, IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: ErrCodeBadRequest,
			Error:     "invalid JSON request",
		})
		return
	}
	if req.Protocol != IPCProtocolVersion {
		h.writeResponse(conn, IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: ErrCodeProtocol,
			Error:     fmt.Sprintf("unsupported protocol version %d; expected %d", req.Protocol, IPCProtocolVersion),
		})
		return
	}

	h.touchActivity()
	resp := h.handleRequest(ctx, req, clientPID)
	h.touchActivity()
	h.writeResponse(conn, resp)
}

func (h *Host) writeResponse(conn net.Conn, resp IPCResponse) {
	resp.Protocol = IPCProtocolVersion
	_ = conn.SetWriteDeadline(time.Now().Add(hostWriteDeadline))
	if err := writeIPCMessage(conn, resp, ipcMaxResponseBytes); err != nil {
		_ = writeIPCMessage(conn, IPCResponse{
			Protocol:  IPCProtocolVersion,
			OK:        false,
			ErrorCode: ErrCodeInternal,
			Error:     "response exceeds maximum size",
		}, ipcMaxResponseBytes)
	}
}

func (h *Host) handleRequest(ctx context.Context, req IPCRequest, clientPID uint32) IPCResponse {
	switch req.Op {
	case OpPing:
		return IPCResponse{
			Protocol: IPCProtocolVersion,
			OK:       true,
			Ping: &IPCPingResult{
				HostPID:  os.Getpid(),
				Protocol: IPCProtocolVersion,
			},
		}
	case OpStart:
		if req.Start == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing start parameters"})
		}
		res, err := h.handleStart(ctx, *req.Start, clientPID)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Start: &res}
	case OpList:
		all := false
		if req.List != nil {
			all = req.List.All
		}
		res := h.handleList(all)
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, List: &res}
	case OpStatus:
		if req.Status == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing status parameters"})
		}
		res, err := h.handleStatus(*req.Status)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Status: &res}
	case OpOutput:
		if req.Output == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing output parameters"})
		}
		res, err := h.handleOutput(ctx, *req.Output)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Output: &res}
	case OpMessage:
		if req.Message == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing message parameters"})
		}
		res, err := h.handleMessage(ctx, *req.Message, clientPID)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Message: &res}
	case OpInterrupt:
		if req.Interrupt == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing interrupt parameters"})
		}
		res, err := h.handleInterrupt(ctx, *req.Interrupt)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Interrupt: &res}
	case OpStop:
		if req.Stop == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing stop parameters"})
		}
		res, err := h.handleStop(ctx, *req.Stop)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Stop: &res}
	case OpResources:
		var params IPCResourcesParams
		if req.Resources != nil {
			params = *req.Resources
		}
		res := h.handleResources(ctx, params)
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Resources: &res}
	case OpDeliver:
		if req.Deliver == nil {
			return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: "missing deliver parameters"})
		}
		res, err := h.handleDeliver(ctx, *req.Deliver)
		if err != nil {
			return errorToIPCResponse(err)
		}
		return IPCResponse{Protocol: IPCProtocolVersion, OK: true, Deliver: &res}
	default:
		return errorToIPCResponse(&HostError{Code: ErrCodeBadRequest, Message: fmt.Sprintf("unknown operation %q", req.Op)})
	}
}

func (h *Host) findSessionByPID(pid uint32) (SessionInfo, bool) {
	if pid == 0 {
		return SessionInfo{}, false
	}
	h.mu.Lock()
	list := make([]*ManagedSession, 0, len(h.sessions))
	for _, s := range h.sessions {
		list = append(list, s)
	}
	h.mu.Unlock()

	for _, s := range list {
		if uint32(s.PID()) == pid {
			return s.Info(), true
		}
		for _, memberPID := range s.JobProcessIDs() {
			if memberPID == pid {
				return s.Info(), true
			}
		}
	}
	return SessionInfo{}, false
}

func (h *Host) lookupSession(id string) (*ManagedSession, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	s, ok := h.sessions[id]
	return s, ok
}

func (h *Host) handleStart(ctx context.Context, params IPCStartParams, clientPID uint32) (IPCStartResult, error) {
	// Always reload cli-settings.json so disabling sessions or changing profiles,
	// maxSessions, or maxDepth takes effect immediately.
	cfg, err := h.loadConfig()
	if err != nil {
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}
	if err := h.slots.Reconfigure(cfg.Slots, time.Duration(cfg.MaxSlotWaitSeconds)*time.Second); err != nil {
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}

	callerParentInfo, inManagedSession := h.findSessionByPID(clientPID)

	// Build an explicit non-nil callerEnv slice so ResolveLineage never reads
	// the host process's own environment.
	callerEnv := make([]string, 0, 2)
	if params.CallerSessionID != "" {
		callerEnv = append(callerEnv, EnvSessionID+"="+params.CallerSessionID)
	}
	if params.CallerSessionDepth != "" {
		callerEnv = append(callerEnv, EnvSessionDepth+"="+params.CallerSessionDepth)
	}

	parentSessionID := params.ParentSessionID
	var parentDepthPtr *int
	if params.ParentDepth != nil {
		d := *params.ParentDepth
		parentDepthPtr = &d
	}

	if inManagedSession {
		// Server-verified caller identity wins over self-reported parent id
		// and can only raise (never lower) the effective depth.
		parentSessionID = callerParentInfo.ID
		d := callerParentInfo.Depth
		if parentDepthPtr == nil || d > *parentDepthPtr {
			parentDepthPtr = &d
		}
		callerEnv = []string{
			EnvSessionID + "=" + callerParentInfo.ID,
			EnvSessionDepth + "=" + strconv.Itoa(callerParentInfo.Depth),
		}
	}

	startSender := params.StartSender
	startSenderRole := params.StartSenderRole
	if inManagedSession {
		startSenderRole = SenderRoleAgent
		if startSender == "" {
			startSender = callerParentInfo.ID
		}
	}

	h.mu.Lock()
	if h.opts.IdleShutdown == 0 {
		h.idleFromCfg = time.Duration(cfg.IdleShutdownSeconds) * time.Second
	}
	if h.shuttingDown {
		h.mu.Unlock()
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: "session host is shutting down"}
	}
	if !inManagedSession && parentSessionID != "" {
		if known, ok := h.sessions[parentSessionID]; ok {
			d := known.Info().Depth
			if parentDepthPtr == nil || d > *parentDepthPtr {
				parentDepthPtr = &d
			}
		}
	}
	if !inManagedSession && params.CallerSessionID != "" {
		if known, ok := h.sessions[params.CallerSessionID]; ok {
			d := known.Info().Depth
			if parentDepthPtr == nil || d > *parentDepthPtr {
				parentDepthPtr = &d
			}
		}
	}

	startReq := StartRequest{
		Profile:         params.Profile,
		Command:         params.Command,
		Program:         params.Program,
		Args:            params.Args,
		Cwd:             params.Cwd,
		Prompt:          params.Prompt,
		Title:           params.Title,
		Model:           params.Model,
		Env:             params.Env,
		Slots:           params.Slots,
		WaitSeconds:     params.WaitSeconds,
		ParentSessionID: parentSessionID,
		ParentDepth:     parentDepthPtr,
		AgentID:         params.AgentID,
		Project:         params.Project,
		Ticket:          params.Ticket,
		CallerEnv:       callerEnv,
	}

	validated, verr := ValidateStart(cfg, startReq, 0)
	h.mu.Unlock()
	if verr != nil {
		return IPCStartResult{}, verr
	}

	// Evaluate the physical memory floor before claiming any slot.
	if err := CheckMemoryFloor(cfg.MinFreeMemoryMB, h.memoryReader); err != nil {
		return IPCStartResult{}, err
	}

	sessionID, err := GenerateSessionID()
	if err != nil {
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: fmt.Sprintf("generate session id: %v", err)}
	}

	acquiredSlots := false
	releaseSlots := func() {
		if acquiredSlots {
			acquiredSlots = false
			h.slots.Release(sessionID)
		}
	}
	defer releaseSlots()

	if len(validated.Slots) > 0 {
		holder := SlotHolder{
			SessionID: sessionID,
			Profile:   validated.Profile.Name,
			Title:     RedactText(validated.Title, SecretValuesFromEnv(validated.AllowedEnv)...),
			StartedAt: time.Now().UTC(),
		}
		h.mu.Lock()
		h.waiting++
		h.mu.Unlock()
		aerr := h.slots.Acquire(ctx, holder, validated.Slots, validated.SlotWait)
		h.mu.Lock()
		h.waiting--
		h.lastActivity = time.Now()
		h.mu.Unlock()
		if aerr != nil {
			if sfe, ok := IsSlotFull(aerr); ok {
				return IPCStartResult{
					Status:   StartStatusSlotFull,
					SlotFull: sfe,
				}, nil
			}
			if ctx.Err() != nil {
				return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: "session host is shutting down"}
			}
			return IPCStartResult{}, refusef(ReasonUnknownSlot, "%s", aerr.Error())
		}
		acquiredSlots = true
	}

	h.mu.Lock()
	if h.shuttingDown {
		h.mu.Unlock()
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: "session host is shutting down"}
	}
	active := h.starting + h.activeCountLocked()
	if active >= cfg.MaxSessions {
		h.mu.Unlock()
		return IPCStartResult{}, refusef(ReasonSessionLimit, "session limit reached (%d/%d active)", active, cfg.MaxSessions)
	}
	h.starting++
	h.mu.Unlock()

	reserved := true
	releaseReservation := func() {
		if reserved {
			reserved = false
			h.mu.Lock()
			h.starting--
			h.mu.Unlock()
		}
	}
	defer releaseReservation()

	sess, err := StartManagedSession(ctx, validated, SessionOptions{
		SessionID:       sessionID,
		SessionsDir:     h.opts.SessionsDir,
		StopGrace:       h.stopGrace,
		StartSender:     startSender,
		StartSenderRole: startSenderRole,
	})
	if err != nil {
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}

	h.mu.Lock()
	reserved = false
	h.starting--
	shuttingDown := h.shuttingDown
	h.sessions[sess.ID()] = sess
	h.lastActivity = time.Now()
	if h.opts.MessagesDir == "" && cfg.AgentsMessagesDir != "" {
		h.watcherMessagesDir = cfg.AgentsMessagesDir
	}
	if !shuttingDown {
		h.ensureWatcherStartedLocked()
	}
	h.mu.Unlock()

	if shuttingDown {
		stopCtx, cancel := context.WithTimeout(context.Background(), h.shutdownGrace)
		_, _ = sess.Stop(stopCtx, h.shutdownGrace)
		cancel()
		releaseSlots()
		return IPCStartResult{}, &HostError{Code: ErrCodeInternal, Message: "session host is shutting down"}
	}

	// Transfer slot ownership to the session exit watcher so slots are freed on
	// normal exit, polite stop, forced Job Object tree kill, or external kill.
	acquiredSlots = false
	if len(validated.Slots) > 0 {
		id := sess.ID()
		doneCh := sess.Done()
		h.slotWatchWG.Add(1)
		go func() {
			defer h.slotWatchWG.Done()
			<-doneCh
			h.slots.Release(id)
		}()
	}

	return IPCStartResult{
		Status:  StartStatusStarted,
		Session: sess.Info(),
	}, nil
}

func (h *Host) handleList(all bool) IPCListResult {
	h.mu.Lock()
	list := make([]SessionInfo, 0, len(h.sessions))
	for _, s := range h.sessions {
		info := s.Info()
		if !all && info.State.IsTerminal() {
			continue
		}
		list = append(list, info)
	}
	h.mu.Unlock()

	sort.Slice(list, func(i, j int) bool {
		if !list[i].StartedAt.Equal(list[j].StartedAt) {
			return list[i].StartedAt.Before(list[j].StartedAt)
		}
		return list[i].ID < list[j].ID
	})
	return IPCListResult{
		Sessions:    list,
		HostPID:     os.Getpid(),
		HostRunning: true,
	}
}

func (h *Host) handleStatus(params IPCStatusParams) (IPCStatusResult, error) {
	if err := ValidateSessionID(params.ID); err != nil {
		return IPCStatusResult{}, refusef(ReasonInvalidInput, "%s", err.Error())
	}
	s, ok := h.lookupSession(params.ID)
	if !ok {
		return IPCStatusResult{}, &HostError{Code: ErrCodeNotFound, Message: fmt.Sprintf("session %q not found", params.ID)}
	}
	return IPCStatusResult{
		Session:           s.Info(),
		ProviderSessionID: s.ProviderSessionID(),
		Messages:          s.Messages(),
	}, nil
}

func (h *Host) handleOutput(ctx context.Context, params IPCOutputParams) (IPCOutputResult, error) {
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
	followMs := params.FollowMs
	if followMs < 0 {
		followMs = 0
	}
	if followMs > ipcMaxFollowMs {
		followMs = ipcMaxFollowMs
	}

	s, hasSess := h.lookupSession(params.ID)
	var (
		logPath string
		err     error
	)
	if hasSess {
		logPath = s.LogPath()
	} else if h.opts.SessionsDir != "" {
		logPath, err = LogPathInDir(h.opts.SessionsDir, params.ID)
	} else {
		logPath, err = LogPath(params.ID)
	}
	if err != nil {
		return IPCOutputResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}

	chunk, err := ReadLogChunk(logPath, params.Offset, maxBytes)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return IPCOutputResult{}, &HostError{Code: ErrCodeNotFound, Message: fmt.Sprintf("session %q not found", params.ID)}
		}
		return IPCOutputResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}

	if len(chunk.Data) == 0 && followMs > 0 && hasSess && !s.Info().State.IsTerminal() {
		timer := time.NewTimer(time.Duration(followMs) * time.Millisecond)
		defer timer.Stop()
		ticker := time.NewTicker(hostOutputPollInterval)
		defer ticker.Stop()

	followLoop:
		for {
			select {
			case <-s.Done():
				// Final read after session exit and log flush.
				if c2, err2 := ReadLogChunk(logPath, params.Offset, maxBytes); err2 == nil {
					chunk = c2
				}
				break followLoop
			case <-ticker.C:
				c2, err2 := ReadLogChunk(logPath, params.Offset, maxBytes)
				if err2 != nil {
					return IPCOutputResult{}, &HostError{Code: ErrCodeInternal, Message: err2.Error()}
				}
				chunk = c2
				if len(chunk.Data) > 0 {
					break followLoop
				}
			case <-timer.C:
				break followLoop
			case <-ctx.Done():
				break followLoop
			}
		}
	}

	var state State
	terminal := true
	if hasSess {
		state = s.Info().State
		terminal = state.IsTerminal()
	}
	return IPCOutputResult{
		ID:         params.ID,
		Data:       string(chunk.Data),
		Offset:     chunk.Offset,
		NextOffset: chunk.NextOffset,
		TotalSize:  chunk.TotalSize,
		EOF:        chunk.EOF,
		Done:       terminal && chunk.NextOffset >= chunk.TotalSize,
		State:      state,
		LogPath:    logPath,
	}, nil
}

func (h *Host) handleMessage(ctx context.Context, params IPCMessageParams, clientPID uint32) (IPCMessageResult, error) {
	if err := ValidateSessionID(params.ID); err != nil {
		return IPCMessageResult{}, refusef(ReasonInvalidInput, "%s", err.Error())
	}
	s, ok := h.lookupSession(params.ID)
	if !ok {
		return IPCMessageResult{}, &HostError{Code: ErrCodeNotFound, Message: fmt.Sprintf("session %q not found", params.ID)}
	}
	if s.Info().State.IsTerminal() {
		return IPCMessageResult{}, &HostError{Code: ErrCodeEnded, Message: fmt.Sprintf("session %q has already ended", params.ID)}
	}

	sender := params.Sender
	role := params.SenderRole
	if callerInfo, inManaged := h.findSessionByPID(clientPID); inManaged {
		// Prevent a process running inside a managed session from spoofing owner.
		role = SenderRoleAgent
		if sender == "" {
			sender = callerInfo.ID
		}
	}

	rec, err := s.SendMessage(ctx, sender, role, params.Text)
	if err != nil {
		if s.Info().State.IsTerminal() {
			return IPCMessageResult{}, &HostError{Code: ErrCodeEnded, Message: err.Error()}
		}
		return IPCMessageResult{}, &HostError{Code: ErrCodeBadRequest, Message: err.Error()}
	}
	return IPCMessageResult{
		ID:     params.ID,
		Record: rec,
		State:  s.Info().State,
	}, nil
}

func (h *Host) handleInterrupt(ctx context.Context, params IPCInterruptParams) (IPCInterruptResult, error) {
	if err := ValidateSessionID(params.ID); err != nil {
		return IPCInterruptResult{}, refusef(ReasonInvalidInput, "%s", err.Error())
	}
	s, ok := h.lookupSession(params.ID)
	if !ok {
		return IPCInterruptResult{}, &HostError{Code: ErrCodeNotFound, Message: fmt.Sprintf("session %q not found", params.ID)}
	}
	if s.Info().State.IsTerminal() {
		return IPCInterruptResult{}, &HostError{Code: ErrCodeEnded, Message: fmt.Sprintf("session %q has already ended", params.ID)}
	}
	supported, err := s.Interrupt(ctx)
	if err != nil {
		return IPCInterruptResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}
	return IPCInterruptResult{
		ID:        params.ID,
		Supported: supported,
		State:     s.Info().State,
	}, nil
}

func (h *Host) handleStop(ctx context.Context, params IPCStopParams) (IPCStopResult, error) {
	if err := ValidateSessionID(params.ID); err != nil {
		return IPCStopResult{}, refusef(ReasonInvalidInput, "%s", err.Error())
	}
	s, ok := h.lookupSession(params.ID)
	if !ok {
		return IPCStopResult{}, &HostError{Code: ErrCodeNotFound, Message: fmt.Sprintf("session %q not found", params.ID)}
	}
	graceMs := params.GraceMs
	if graceMs > ipcMaxStopGraceMs {
		graceMs = ipcMaxStopGraceMs
	}
	var grace time.Duration
	if graceMs > 0 {
		grace = time.Duration(graceMs) * time.Millisecond
	}
	info, err := s.Stop(ctx, grace)
	if err != nil {
		return IPCStopResult{}, &HostError{Code: ErrCodeInternal, Message: err.Error()}
	}
	// Release synchronously so callers issuing an immediate next start see the slot free.
	h.slots.Release(params.ID)
	return IPCStopResult{Session: info}, nil
}

func (h *Host) handleResources(ctx context.Context, params IPCResourcesParams) IPCResourcesResult {
	slotsStatus := MetricStatusOK
	slotsError := ""
	var minFreeMB uint64

	cfg, cfgErr := h.loadConfig()
	if cfgErr != nil {
		slotsStatus = MetricStatusUnknown
		slotsError = RedactText(cfgErr.Error())
	} else {
		minFreeMB = cfg.MinFreeMemoryMB
		if h.opts.IdleShutdown == 0 {
			h.mu.Lock()
			h.idleFromCfg = time.Duration(cfg.IdleShutdownSeconds) * time.Second
			h.mu.Unlock()
		}
		if rerr := h.slots.Reconfigure(cfg.Slots, time.Duration(cfg.MaxSlotWaitSeconds)*time.Second); rerr != nil {
			slotsStatus = MetricStatusUnknown
			slotsError = RedactText(rerr.Error())
		}
	}

	memSample := h.memoryReader()
	memRes := IPCMemoryResource{
		Status:          MetricStatusUnknown,
		MinFreeMemoryMB: minFreeMB,
	}
	if memSample.Status == MetricStatusOK && memSample.AvailableMB != nil && memSample.TotalMB != nil {
		availMB := *memSample.AvailableMB
		totalMB := *memSample.TotalMB
		memRes.Status = MetricStatusOK
		memRes.AvailableMB = &availMB
		memRes.TotalMB = &totalMB
		if memSample.AvailableBytes != nil {
			b := *memSample.AvailableBytes
			memRes.AvailableBytes = &b
		}
		if memSample.TotalBytes != nil {
			b := *memSample.TotalBytes
			memRes.TotalBytes = &b
		}
	} else {
		msg := RedactText(memSample.Error)
		if msg == "" {
			msg = "physical memory could not be read"
		}
		memRes.Error = msg
	}

	var window time.Duration
	if params.CPUSampleMs > 0 {
		window = time.Duration(params.CPUSampleMs) * time.Millisecond
	}
	cpuSample := h.cpuReader(ctx, window)
	cpuRes := CPUSample{Status: MetricStatusUnknown}
	if cpuSample.Status == MetricStatusOK && cpuSample.Percent != nil {
		pct := *cpuSample.Percent
		cpuRes.Status = MetricStatusOK
		cpuRes.Percent = &pct
		if cpuSample.SampleMs != nil {
			ms := *cpuSample.SampleMs
			cpuRes.SampleMs = &ms
		}
	} else {
		msg := RedactText(cpuSample.Error)
		if msg == "" {
			msg = "CPU utilization could not be read"
		}
		cpuRes.Error = msg
	}

	slots := h.slots.Snapshot()
	if slots == nil {
		slots = []SlotState{}
	}

	return IPCResourcesResult{
		HostPID:     os.Getpid(),
		HostRunning: true,
		Memory:      memRes,
		CPU:         cpuRes,
		SlotsStatus: slotsStatus,
		SlotsError:  slotsError,
		Slots:       slots,
	}
}
