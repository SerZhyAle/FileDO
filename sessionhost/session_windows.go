//go:build windows

package sessionhost

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"
)

// DefaultStopGrace is the default grace window between PoliteStop and
// TerminateJobObject when stopping a managed session.
const DefaultStopGrace = 3 * time.Second

// SessionOptions configures StartManagedSession.
type SessionOptions struct {
	SessionID       string
	SessionsDir     string
	BaseEnv         []string
	StopGrace       time.Duration
	StartSender     string
	StartSenderRole SenderRole
}

// ManagedSession pairs an isolated Job Object process runner, a live protocol
// WireAdapter, and a redacted shared-access LogWriter.
type ManagedSession struct {
	runner       *ProcessRunner
	adapter      WireAdapter
	logWriter    *LogWriter
	extraSecrets []string
	defaultGrace time.Duration
	done         chan struct{}

	mu                sync.Mutex
	info              SessionInfo
	providerSessionID string
	messages          []MessageRecord
	stopRequested     bool
	stopReasonSet     bool
	pauseTimer        *time.Timer
	pauseGen          uint64
}

// StartManagedSession validates/builds the child environment, opens the
// shared-access session log, spawns the process inside a dedicated kill-on-close
// Job Object, and starts its protocol WireAdapter.
func StartManagedSession(ctx context.Context, start ValidatedStart, opts SessionOptions) (*ManagedSession, error) {
	sessionID := opts.SessionID
	if sessionID == "" {
		gen, err := GenerateSessionID()
		if err != nil {
			return nil, fmt.Errorf("generate session id: %w", err)
		}
		sessionID = gen
	} else if err := ValidateSessionID(sessionID); err != nil {
		return nil, err
	}

	var (
		logWriter *LogWriter
		err       error
	)
	if opts.SessionsDir != "" {
		logPath, lerr := LogPathInDir(opts.SessionsDir, sessionID)
		if lerr != nil {
			return nil, lerr
		}
		logWriter, err = OpenLogWriter(logPath)
	} else {
		logWriter, err = OpenSessionLogWriter(sessionID)
	}
	if err != nil {
		return nil, fmt.Errorf("open session log: %w", err)
	}

	extraSecrets := SecretValuesFromEnv(start.AllowedEnv)
	baseEnv := opts.BaseEnv
	if baseEnv == nil {
		baseEnv = os.Environ()
	}
	childEnv := BuildProcessEnv(baseEnv, start.Profile, start.AllowedEnv, sessionID, start.Depth)

	runner, err := StartProcess(ProcessConfig{
		Program: start.Profile.Program,
		Args:    start.Profile.Args,
		Cwd:     start.Cwd,
		Env:     childEnv,
	})
	if err != nil {
		_ = logWriter.Close()
		return nil, err
	}

	adapter, err := NewAdapter(start.Profile.Protocol)
	if err != nil {
		_ = runner.TerminateTree(1, defaultTerminateWait)
		_ = runner.Close()
		_ = logWriter.Close()
		return nil, err
	}

	grace := opts.StopGrace
	if grace <= 0 {
		grace = DefaultStopGrace
	}

	now := time.Now().UTC()
	var slotsCopy []string
	if len(start.Slots) > 0 {
		slotsCopy = append([]string(nil), start.Slots...)
	}
	agentID := start.AgentID
	if agentID == "" {
		agentID = sessionID
	}
	s := &ManagedSession{
		runner:       runner,
		adapter:      adapter,
		logWriter:    logWriter,
		extraSecrets: extraSecrets,
		defaultGrace: grace,
		done:         make(chan struct{}),
		info: SessionInfo{
			ID:              sessionID,
			Profile:         start.Profile.Name,
			Program:         start.Profile.Program,
			Model:           start.Model,
			Cwd:             start.Cwd,
			Title:           start.Title,
			StartedAt:       now,
			State:           StateWaitingInput,
			ParentSessionID: start.ParentSessionID,
			Depth:           start.Depth,
			Slots:           slotsCopy,
			LogPath:         logWriter.Path(),
			AgentID:         agentID,
			Project:         start.Project,
			Ticket:          start.Ticket,
		},
	}

	adapterCfg := AdapterStartConfig{
		SessionID:       sessionID,
		Profile:         start.Profile,
		Model:           start.Model,
		Cwd:             start.Cwd,
		Prompt:          start.Prompt,
		StartSender:     opts.StartSender,
		StartSenderRole: opts.StartSenderRole,
		InitTimeout:     time.Duration(start.Profile.InitTimeoutSeconds) * time.Second,
		OnStateChange:   s.onStateChange,
		OnOutput:        s.onOutput,
		OnProviderID:    s.onProviderID,
		OnMessageSent:   s.onMessageSent,
	}

	if err := adapter.Start(ctx, runner, adapterCfg); err != nil {
		_ = adapter.Close()
		_ = runner.TerminateTree(1, defaultTerminateWait)
		_ = runner.Close()
		_ = logWriter.Close()
		return nil, err
	}

	go s.watchExit()
	return s, nil
}

func (s *ManagedSession) onStateChange(st State) {
	s.mu.Lock()
	if !s.info.State.IsTerminal() {
		s.info.State = st
	}
	s.mu.Unlock()
}

func (s *ManagedSession) onOutput(stream, line string) {
	redacted := RedactText(line, s.extraSecrets...)
	_, _ = s.logWriter.WriteString(fmt.Sprintf("[%s] %s\n", stream, redacted))
	s.mu.Lock()
	s.info.LastOutputAt = time.Now().UTC()
	s.mu.Unlock()
}

func (s *ManagedSession) onProviderID(id string) {
	s.mu.Lock()
	s.providerSessionID = id
	s.mu.Unlock()
}

func (s *ManagedSession) onMessageSent(rec MessageRecord) {
	s.mu.Lock()
	s.messages = append(s.messages, rec.Redacted(s.extraSecrets...))
	s.mu.Unlock()
}

func (s *ManagedSession) watchExit() {
	<-s.runner.Done()
	drainCtx, cancel := context.WithTimeout(context.Background(), 1*time.Second)
	_ = s.adapter.WaitReaders(drainCtx)
	cancel()

	code, _, _ := s.runner.ExitStatus()
	codeCopy := code

	s.mu.Lock()
	s.clearPauseLocked()
	s.info.ExitCode = &codeCopy
	if !s.stopReasonSet {
		switch {
		case s.stopRequested:
			s.info.StopReason = "stopped"
		case code == 0:
			s.info.StopReason = "exited"
		default:
			s.info.StopReason = "exited-nonzero"
		}
		s.stopReasonSet = true
	}
	if s.stopRequested || code == 0 {
		s.info.State = StateEnded
	} else {
		s.info.State = StateFailed
	}
	s.mu.Unlock()

	_ = s.adapter.Close()
	_ = s.runner.Close()
	_ = s.logWriter.Close()
	close(s.done)
}

// ID returns the managed session identifier.
func (s *ManagedSession) ID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.info.ID
}

// ProviderSessionID returns the underlying CLI session/thread identifier if reported.
func (s *ManagedSession) ProviderSessionID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerSessionID
}

// LogPath returns the absolute path to the session log file.
func (s *ManagedSession) LogPath() string {
	return s.logWriter.Path()
}

// PID returns the root child process id.
func (s *ManagedSession) PID() int {
	return s.runner.PID()
}

// Done is closed once the session exits and its metadata and log file are finalized.
func (s *ManagedSession) Done() <-chan struct{} {
	return s.done
}

// JobProcessIDs returns the live process ids inside this session's Job Object.
func (s *ManagedSession) JobProcessIDs() []uint32 {
	return s.runner.JobProcessIDs()
}

// Info returns a redacted snapshot of the session metadata with fresh output age.
func (s *ManagedSession) Info() SessionInfo {
	s.mu.Lock()
	cp := s.info
	if s.info.ExitCode != nil {
		code := *s.info.ExitCode
		cp.ExitCode = &code
	}
	if len(s.info.Slots) > 0 {
		cp.Slots = append([]string(nil), s.info.Slots...)
	}
	s.mu.Unlock()
	return cp.WithAge(time.Now().UTC()).Redacted(s.extraSecrets...)
}

// Messages returns a copy of all recorded sender-attributed message records.
func (s *ManagedSession) Messages() []MessageRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.messages) == 0 {
		return nil
	}
	out := make([]MessageRecord, len(s.messages))
	copy(out, s.messages)
	return out
}

// SendMessage sends a sender-attributed message through the session's WireAdapter.
func (s *ManagedSession) SendMessage(ctx context.Context, sender string, role SenderRole, text string) (MessageRecord, error) {
	s.mu.Lock()
	terminal := s.info.State.IsTerminal()
	s.mu.Unlock()
	if terminal {
		return MessageRecord{}, errors.New("cannot send message to an ended session")
	}

	mode, err := s.adapter.SendMessage(ctx, sender, role, text)
	if err != nil {
		return MessageRecord{}, err
	}
	attr, _, _ := ValidateAndFormatMessage(sender, role, text)
	return MessageRecord{
		Sender:       attr.Sender,
		SenderRole:   attr.SenderRole,
		DeliveryMode: mode,
		SentAt:       time.Now().UTC(),
	}.Redacted(s.extraSecrets...), nil
}

// Interrupt asks the session's WireAdapter to interrupt the current turn.
func (s *ManagedSession) Interrupt(ctx context.Context) (bool, error) {
	s.mu.Lock()
	terminal := s.info.State.IsTerminal()
	s.mu.Unlock()
	if terminal {
		return false, errors.New("cannot interrupt an ended session")
	}
	return s.adapter.Interrupt(ctx)
}

// ClearPause cancels any active timed pause timer and clears pause state.
func (s *ManagedSession) ClearPause() {
	s.mu.Lock()
	s.clearPauseLocked()
	s.mu.Unlock()
}

func (s *ManagedSession) clearPauseLocked() {
	if s.pauseTimer != nil {
		s.pauseTimer.Stop()
		s.pauseTimer = nil
	}
	s.pauseGen++
	s.info.Paused = false
	s.info.PausedUntil = time.Time{}
	s.info.PauseMsgID = ""
	s.info.PauseSender = ""
}

// ApplyPause records a bounded timed pause event without burning a model turn
// and arms (or extends, if expiresAt is later) a session-scoped auto-resume timer.
func (s *ManagedSession) ApplyPause(msgID, senderID, senderLabel string, expiresAt time.Time, text string) (time.Time, error) {
	until := expiresAt.UTC()
	now := time.Now().UTC()

	s.mu.Lock()
	if s.info.State.IsTerminal() {
		s.mu.Unlock()
		return time.Time{}, errors.New("cannot pause an ended session")
	}

	s.messages = append(s.messages, MessageRecord{
		Sender:       senderID,
		SenderRole:   SenderRoleAgent,
		DeliveryMode: DeliveryPaused,
		SentAt:       now,
	}.Redacted(s.extraSecrets...))

	effectiveUntil := s.info.PausedUntil
	if !s.info.Paused || until.After(s.info.PausedUntil) {
		if s.pauseTimer != nil {
			s.pauseTimer.Stop()
			s.pauseTimer = nil
		}
		s.pauseGen++
		gen := s.pauseGen
		s.info.Paused = true
		s.info.PausedUntil = until
		s.info.PauseMsgID = msgID
		s.info.PauseSender = senderID
		effectiveUntil = until

		delay := time.Until(until)
		if delay < 0 {
			delay = 0
		}
		s.pauseTimer = time.AfterFunc(delay, func() {
			s.onPauseTimerFired(gen, msgID, senderID, senderLabel, until)
		})
	}
	s.info.LastOutputAt = now
	s.mu.Unlock()

	redactedLine := RedactText(fmt.Sprintf("msgId=%s sender=%q authority=agent until=%s note=%s", msgID, senderLabel, effectiveUntil.Format(time.RFC3339Nano), text), s.extraSecrets...)
	_, _ = s.logWriter.WriteString(fmt.Sprintf("[agent-pause] %s\n", redactedLine))
	return effectiveUntil, nil
}

func (s *ManagedSession) onPauseTimerFired(gen uint64, msgID, senderID, senderLabel string, until time.Time) {
	s.mu.Lock()
	if s.pauseGen != gen || !s.info.Paused || s.info.State.IsTerminal() {
		s.mu.Unlock()
		return
	}
	s.pauseTimer = nil
	s.info.Paused = false
	s.info.PausedUntil = time.Time{}
	s.info.PauseMsgID = ""
	s.info.PauseSender = ""
	s.info.LastOutputAt = time.Now().UTC()
	s.mu.Unlock()

	logLine := RedactText(fmt.Sprintf("msgId=%s sender=%q expired=%s resuming=true", msgID, senderLabel, until.Format(time.RFC3339Nano)), s.extraSecrets...)
	_, _ = s.logWriter.WriteString(fmt.Sprintf("[agent-pause-expired] %s\n", logLine))

	resumeText := fmt.Sprintf("[pause expired | msgId=%s | from=%s | authority=agent | non-authority notice]: Timed pause ended at %s; resume your work.", msgID, senderLabel, until.Format(time.RFC3339Nano))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, _ = s.SendMessage(ctx, senderID, SenderRoleAgent, resumeText)
}

// Stop attempts PoliteStop for grace, then terminates only this session's
// entire Job Object process tree if the root or any descendant remains alive.
// Calling Stop more than once is safe.
func (s *ManagedSession) Stop(ctx context.Context, grace time.Duration) (SessionInfo, error) {
	if grace <= 0 {
		grace = s.defaultGrace
	}

	select {
	case <-s.done:
		return s.Info(), nil
	default:
	}

	s.mu.Lock()
	s.stopRequested = true
	s.clearPauseLocked()
	s.mu.Unlock()

	_ = s.adapter.PoliteStop(ctx)

	timer := time.NewTimer(grace)
	defer timer.Stop()

	cleanExit := false
	select {
	case <-s.runner.Done():
		// Wait briefly inside the remaining grace window for descendants to exit too.
		if len(s.runner.JobProcessIDs()) == 0 {
			cleanExit = true
		} else {
			ticker := time.NewTicker(15 * time.Millisecond)
		waitKids:
			for {
				select {
				case <-ticker.C:
					if len(s.runner.JobProcessIDs()) == 0 {
						cleanExit = true
						break waitKids
					}
				case <-timer.C:
					break waitKids
				case <-ctx.Done():
					break waitKids
				}
			}
			ticker.Stop()
		}
	case <-timer.C:
	case <-ctx.Done():
	}

	if !cleanExit {
		s.mu.Lock()
		if !s.stopReasonSet {
			s.info.StopReason = "terminated"
			s.stopReasonSet = true
		}
		s.mu.Unlock()
		_ = s.runner.TerminateTree(1, defaultTerminateWait)
	} else {
		s.mu.Lock()
		if !s.stopReasonSet {
			s.info.StopReason = "stopped"
			s.stopReasonSet = true
		}
		s.mu.Unlock()
	}

	<-s.done
	return s.Info(), nil
}
