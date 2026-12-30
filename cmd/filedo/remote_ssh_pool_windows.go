//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"filedo/gateway"

	"golang.org/x/sys/windows"
)

// Persistent SSH MCP client pool (FILEDO-1785).
//
// Each configured remote computer gets at most one long-lived child running
// `ssh -T -o BatchMode=yes -- <alias> filedo mcp`, started lazily on first use,
// placed inside a kill-on-close Windows Job Object, reused across calls, closed
// when idle, and reconnected once after an unexpected transport drop on reads.
// Calls to different hosts execute in parallel with no global lock across I/O.

const (
	defaultRemoteMCPIdleTimeout         = 5 * time.Minute
	defaultRemoteMCPConnectTimeout      = 30 * time.Second
	defaultRemoteMCPCloseGrace          = 2 * time.Second
	defaultRemoteMCPVersionProbeTimeout = 5 * time.Second
	defaultRemoteMCPWaitAfterEOF        = 500 * time.Millisecond

	remoteMCPErrorTailBytes     = 16 * 1024
	remoteMCPErrorDetailMaxLen  = 400
	remoteMCPHandshakeVersion   = "2025-11-25"
	remoteMCPVersionMaxLen      = 64
	remoteMCPNoRetryExplanation = "The operation was not retried; remote state is unknown."
)

type remoteMCPErrorKind string

const (
	remoteErrUnknownHost   remoteMCPErrorKind = "unknown_host"
	remoteErrUnreachable   remoteMCPErrorKind = "unreachable"
	remoteErrNoFileDO      remoteMCPErrorKind = "missing_filedo"
	remoteErrNoMCP         remoteMCPErrorKind = "missing_mcp"
	remoteErrNoTool        remoteMCPErrorKind = "missing_tool"
	remoteErrTransportDrop remoteMCPErrorKind = "transport_drop"
	remoteErrRemote        remoteMCPErrorKind = "remote_error"
	remoteErrPoolClosed    remoteMCPErrorKind = "pool_closed"
)

type remoteMCPError struct {
	Kind    remoteMCPErrorKind
	Host    string
	SSH     string
	Version string
	Tool    string
	Detail  string
	Message string
	Err     error
}

func (e *remoteMCPError) Error() string { return e.Message }
func (e *remoteMCPError) Unwrap() error { return e.Err }

type remoteMCPPoolOptions struct {
	Lookup func(name string) (remoteHost, error)
	// Launch starts a persistent remote MCP child process.
	// ctx is scoped to the dial/connect attempt and is canceled when dial returns;
	// implementations may use it to abort launch setup, but must not tie the
	// child process lifetime to ctx (for example, via exec.CommandContext).
	Launch         func(ctx context.Context, host remoteHost) (*remoteMCPProcess, error)
	VersionProbe   func(ctx context.Context, host remoteHost) string
	IdleTimeout    time.Duration // 0 => defaultRemoteMCPIdleTimeout; <0 => disabled
	ConnectTimeout time.Duration // 0 => defaultRemoteMCPConnectTimeout
	CloseGrace     time.Duration // 0 => defaultRemoteMCPCloseGrace
}

type remoteMCPProcess struct {
	stdin  io.WriteCloser
	stdout io.ReadCloser
	stderr *remoteStderrTail
	cmd    *exec.Cmd
	inJob  bool
	wait   func() error
	kill   func() error
	done   <-chan struct{}

	// Optional hook invoked right before wait begins when stdin/stdout EOF arrives.
	onStdoutDone func()

	mu      sync.Mutex
	waitErr error
	waited  bool
}

func (p *remoteMCPProcess) stderrText() string {
	if p == nil || p.stderr == nil {
		return ""
	}
	return p.stderr.String()
}

func (p *remoteMCPProcess) getWaitErr() (error, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.waitErr, p.waited
}

func (p *remoteMCPProcess) setWaitErr(err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waitErr = err
	p.waited = true
}

func (p *remoteMCPProcess) killProcess() {
	if p.kill != nil {
		_ = p.kill()
		return
	}
	if p.cmd != nil && p.cmd.Process != nil {
		_ = p.cmd.Process.Kill()
	}
}

type remoteStderrTail struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newRemoteStderrTail(max int) *remoteStderrTail {
	if max <= 0 {
		max = remoteMCPErrorTailBytes
	}
	return &remoteStderrTail{max: max}
}

func (t *remoteStderrTail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n := len(p)
	if n >= t.max {
		t.buf = append(t.buf[:0], p[n-t.max:]...)
		return n, nil
	}
	if len(t.buf)+n > t.max {
		drop := len(t.buf) + n - t.max
		copy(t.buf, t.buf[drop:])
		t.buf = t.buf[:len(t.buf)-drop]
	}
	t.buf = append(t.buf, p...)
	return n, nil
}

func (t *remoteStderrTail) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

type remoteMCPResult struct {
	Host              string
	Version           string
	Content           []map[string]interface{}
	StructuredContent json.RawMessage
	IsError           bool
	AnswerOnceUsed    bool
}

type remoteHostProbe struct {
	Host    string
	SSH     string
	Version string
	Tools   []string
}

// remoteMCPPoolStats holds diagnostics and counters for the shared SSH pool.
type remoteMCPPoolStats struct {
	KnownHosts     int    `json:"knownHosts"`
	ActiveSessions int    `json:"activeSessions"`
	BusySessions   int    `json:"busySessions"`
	IdleSessions   int    `json:"idleSessions"`
	InFlightCalls  int    `json:"inFlightCalls"`
	Dials          uint64 `json:"dials"`
	Reuses         uint64 `json:"reuses"`
	TotalCalls     uint64 `json:"totalCalls"`
	Reconnects     uint64 `json:"reconnects"`
	IdleTimeouts   uint64 `json:"idleTimeouts"`
	IdleTrims      uint64 `json:"idleTrims"`
	Closed         bool   `json:"closed"`
}

type remoteMCPPool struct {
	lookup         func(name string) (remoteHost, error)
	launch         func(ctx context.Context, host remoteHost) (*remoteMCPProcess, error)
	versionProbe   func(ctx context.Context, host remoteHost) string
	idleTimeout    time.Duration
	connectTimeout time.Duration
	closeGrace     time.Duration

	mu       sync.Mutex
	closed   bool
	sessions map[string]*remoteHostEntry
	job      *remoteJobObject

	dials        atomic.Uint64
	reuses       atomic.Uint64
	totalCalls   atomic.Uint64
	reconnects   atomic.Uint64
	idleTimeouts atomic.Uint64
	idleTrims    atomic.Uint64
}

type remoteHostEntry struct {
	host      remoteHost
	connectMu sync.Mutex // serializes dial/reconnect for this host only

	mu        sync.Mutex
	closed    bool
	sess      *remoteMCPSession
	inFlight  int
	lastUsed  time.Time
	idleTimer *time.Timer
	idleGen   uint64
}

func newRemoteMCPPool(opts remoteMCPPoolOptions) *remoteMCPPool {
	idle := opts.IdleTimeout
	if idle == 0 {
		idle = defaultRemoteMCPIdleTimeout
	}
	connect := opts.ConnectTimeout
	if connect <= 0 {
		connect = defaultRemoteMCPConnectTimeout
	}
	grace := opts.CloseGrace
	if grace <= 0 {
		grace = defaultRemoteMCPCloseGrace
	}
	lookup := opts.Lookup
	if lookup == nil {
		lookup = resolveRemoteTarget
	}
	p := &remoteMCPPool{
		lookup:         lookup,
		idleTimeout:    idle,
		connectTimeout: connect,
		closeGrace:     grace,
		sessions:       make(map[string]*remoteHostEntry),
	}
	if opts.Launch != nil {
		p.launch = opts.Launch
		// Do not run real ssh during tests that inject a fake launcher unless
		// the test explicitly supplies a VersionProbe callback.
		p.versionProbe = opts.VersionProbe
	} else {
		p.launch = p.launchSSH
		if opts.VersionProbe != nil {
			p.versionProbe = opts.VersionProbe
		} else {
			p.versionProbe = p.probeRemoteVersionSSH
		}
	}
	return p
}

// sshCommandArgs builds the exact argument list for the system ssh client.
func sshCommandArgs(host remoteHost) ([]string, error) {
	if err := validateRemoteSSHTarget(host.SSH); err != nil {
		return nil, fmt.Errorf("invalid ssh target for remote computer %q: %w", host.Name, err)
	}
	return []string{"-T", "-o", "BatchMode=yes", "--", host.SSH, "filedo", "mcp"}, nil
}

func sshVersionProbeArgs(host remoteHost) ([]string, error) {
	if err := validateRemoteSSHTarget(host.SSH); err != nil {
		return nil, fmt.Errorf("invalid ssh target for remote computer %q: %w", host.Name, err)
	}
	return []string{"-T", "-o", "BatchMode=yes", "--", host.SSH, "filedo", "version"}, nil
}

func (p *remoteMCPPool) ensureJob() (*remoteJobObject, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, &remoteMCPError{Kind: remoteErrPoolClosed, Message: "remote host pool is closed"}
	}
	if p.job == nil {
		job, err := newRemoteJobObject()
		if err != nil {
			return nil, err
		}
		p.job = job
	}
	return p.job, nil
}

// launchSSH ignores ctx because the caller passes a dial-scoped context that is
// canceled once dial returns; the child lifetime is governed by session close
// and the pool's kill-on-close job object.
func (p *remoteMCPPool) launchSSH(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
	args, err := sshCommandArgs(host)
	if err != nil {
		return nil, err
	}
	job, err := p.ensureJob()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("ssh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	return startRemoteMCPCmd(cmd, job, true)
}

func (p *remoteMCPPool) probeRemoteVersionSSH(ctx context.Context, host remoteHost) string {
	args, err := sshVersionProbeArgs(host)
	if err != nil {
		return ""
	}
	job, err := p.ensureJob()
	if err != nil {
		return ""
	}
	probeCtx, cancel := context.WithTimeout(ctx, defaultRemoteMCPVersionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(probeCtx, "ssh", args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW)}
	cmd.WaitDelay = time.Second
	var out, errBuf remoteStderrTail
	out.max = 1024
	errBuf.max = 1024
	cmd.Stdout = &out
	cmd.Stderr = &errBuf
	if err := job.startSuspended(cmd); err != nil {
		return ""
	}
	if err := cmd.Wait(); err != nil {
		return ""
	}
	return parseRemoteVersionLine(out.String())
}

func parseRemoteVersionLine(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		s := strings.TrimSpace(line)
		if s == "" {
			continue
		}
		if hasControlChar(s) || len(s) > remoteMCPVersionMaxLen {
			return ""
		}
		// Strip leading "filedo " / "FileDO " prefix if present.
		lower := strings.ToLower(s)
		if strings.HasPrefix(lower, "filedo ") {
			s = strings.TrimSpace(s[len("filedo "):])
		}
		return s
	}
	return ""
}

// startRemoteMCPCmd wires stdin/stdout/stderr for cmd, places cmd inside job
// (suspended before first instruction when suspended=true), and returns a
// process handle whose done channel closes after stdout closes and cmd.Wait ends.
func startRemoteMCPCmd(cmd *exec.Cmd, job *remoteJobObject, suspended bool) (*remoteMCPProcess, error) {
	if cmd.WaitDelay == 0 {
		cmd.WaitDelay = 2 * time.Second
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	tail := newRemoteStderrTail(remoteMCPErrorTailBytes)
	cmd.Stderr = tail

	inJob := false
	if suspended && job != nil {
		if err := job.startSuspended(cmd); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		inJob = true
	} else {
		if err := cmd.Start(); err != nil {
			_ = stdin.Close()
			_ = stdout.Close()
			return nil, err
		}
		if job != nil {
			if err := job.assign(cmd); err != nil {
				_ = cmd.Process.Kill()
				_ = cmd.Wait()
				_ = stdin.Close()
				_ = stdout.Close()
				return nil, err
			}
			inJob = true
		}
	}

	stdoutDone := make(chan struct{})
	done := make(chan struct{})
	var stdoutOnce sync.Once
	proc := &remoteMCPProcess{
		stdin:  stdin,
		stdout: stdout,
		stderr: tail,
		cmd:    cmd,
		inJob:  inJob,
		done:   done,
		onStdoutDone: func() {
			stdoutOnce.Do(func() { close(stdoutDone) })
		},
	}
	go func() {
		<-stdoutDone
		err := cmd.Wait()
		proc.setWaitErr(err)
		close(done)
	}()
	return proc, nil
}

// remoteJobObject wraps a Windows Job Object configured with KILL_ON_JOB_CLOSE.
type remoteJobObject struct {
	mu     sync.Mutex
	closed bool
	handle windows.Handle
}

func newRemoteJobObject() (*remoteJobObject, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, fmt.Errorf("create remote job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("configure remote job object: %w", err)
	}
	return &remoteJobObject{handle: job}, nil
}

func (j *remoteJobObject) startSuspended(cmd *exec.Cmd) error {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	} else {
		attr := *cmd.SysProcAttr
		attr.CreationFlags |= windows.CREATE_SUSPENDED
		cmd.SysProcAttr = &attr
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	h, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE|windows.PROCESS_SUSPEND_RESUME,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return fmt.Errorf("open child process for job assignment: %w", err)
	}
	defer windows.CloseHandle(h)

	if err := j.assignHandle(h); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	if err := resumeProcessHandle(h); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return err
	}
	return nil
}

func (j *remoteJobObject) assign(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	h, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(cmd.Process.Pid),
	)
	if err != nil {
		return fmt.Errorf("open child process for job assignment: %w", err)
	}
	defer windows.CloseHandle(h)
	return j.assignHandle(h)
}

func (j *remoteJobObject) assignHandle(h windows.Handle) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.closed || j.handle == 0 {
		return errors.New("remote job object is closed")
	}
	if err := windows.AssignProcessToJobObject(j.handle, h); err != nil {
		return fmt.Errorf("assign child process to job object: %w", err)
	}
	return nil
}

func (j *remoteJobObject) close() error {
	j.mu.Lock()
	if j.closed {
		j.mu.Unlock()
		return nil
	}
	j.closed = true
	h := j.handle
	j.handle = 0
	j.mu.Unlock()
	if h != 0 {
		return windows.CloseHandle(h)
	}
	return nil
}

var loadNtResumeProcess = sync.OnceValue(func() *windows.LazyProc {
	return windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess")
})

func resumeProcessHandle(h windows.Handle) error {
	proc := loadNtResumeProcess()
	if err := proc.Find(); err != nil {
		return fmt.Errorf("locate NtResumeProcess: %w", err)
	}
	status, _, _ := proc.Call(uintptr(h))
	if status != 0 {
		return fmt.Errorf("NtResumeProcess failed with NTSTATUS 0x%x", status)
	}
	return nil
}

func (p *remoteMCPPool) getOrCreateEntry(host remoteHost) (*remoteHostEntry, error) {
	key := strings.ToLower(host.Name)
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, &remoteMCPError{
			Kind:    remoteErrPoolClosed,
			Host:    host.Name,
			SSH:     host.SSH,
			Message: fmt.Sprintf("remote host pool is closed (cannot contact %q)", host.Name),
		}
	}
	if e, ok := p.sessions[key]; ok {
		return e, nil
	}
	e := &remoteHostEntry{host: host}
	p.sessions[key] = e
	return e, nil
}

func (p *remoteMCPPool) lookupHost(name string) (remoteHost, error) {
	host, err := p.lookup(name)
	if err != nil {
		return remoteHost{}, &remoteMCPError{
			Kind:    remoteErrUnknownHost,
			Host:    strings.TrimSpace(name),
			Message: err.Error(),
			Err:     err,
		}
	}
	return host, nil
}

func (p *remoteMCPPool) isClosed() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.closed
}

// Close stops every idle timer, closes all active host sessions cleanly, and
// closes the pool's kill-on-close job object.
func (p *remoteMCPPool) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	entries := make([]*remoteHostEntry, 0, len(p.sessions))
	for _, e := range p.sessions {
		entries = append(entries, e)
	}
	clear(p.sessions)
	job := p.job
	p.job = nil
	p.mu.Unlock()

	var wg sync.WaitGroup
	for _, e := range entries {
		sess := e.closeAndDetach()
		if sess == nil {
			continue
		}
		wg.Add(1)
		go func(s *remoteMCPSession) {
			defer wg.Done()
			s.close(p.closeGrace)
		}(sess)
	}
	wg.Wait()
	if job != nil {
		return job.close()
	}
	return nil
}

func (e *remoteHostEntry) stopIdleTimerLocked() {
	e.idleGen++
	if e.idleTimer != nil {
		e.idleTimer.Stop()
		e.idleTimer = nil
	}
}

func (e *remoteHostEntry) closeAndDetach() *remoteMCPSession {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.closed = true
	e.stopIdleTimerLocked()
	sess := e.sess
	e.sess = nil
	return sess
}

func (e *remoteHostEntry) dropSession(sess *remoteMCPSession) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.sess != sess {
		return false
	}
	e.stopIdleTimerLocked()
	e.sess = nil
	return true
}

// Stats returns a point-in-time snapshot of shared SSH pool occupancy and counters.
func (p *remoteMCPPool) Stats() remoteMCPPoolStats {
	p.mu.Lock()
	closed := p.closed
	entries := make([]*remoteHostEntry, 0, len(p.sessions))
	for _, e := range p.sessions {
		entries = append(entries, e)
	}
	p.mu.Unlock()

	stats := remoteMCPPoolStats{
		KnownHosts:   len(entries),
		Dials:        p.dials.Load(),
		Reuses:       p.reuses.Load(),
		TotalCalls:   p.totalCalls.Load(),
		Reconnects:   p.reconnects.Load(),
		IdleTimeouts: p.idleTimeouts.Load(),
		IdleTrims:    p.idleTrims.Load(),
		Closed:       closed,
	}
	for _, e := range entries {
		e.mu.Lock()
		if !e.closed && e.sess != nil {
			stats.ActiveSessions++
			if e.inFlight > 0 {
				stats.BusySessions++
			} else {
				stats.IdleSessions++
			}
			stats.InFlightCalls += e.inFlight
		}
		e.mu.Unlock()
	}
	return stats
}

// TrimIdle closes all currently idle host sessions while leaving busy sessions
// untouched, returning the number of sessions closed.
func (p *remoteMCPPool) TrimIdle() int {
	p.mu.Lock()
	entries := make([]*remoteHostEntry, 0, len(p.sessions))
	for _, e := range p.sessions {
		entries = append(entries, e)
	}
	p.mu.Unlock()

	var toClose []*remoteMCPSession
	for _, e := range entries {
		e.mu.Lock()
		if !e.closed && e.inFlight == 0 && e.sess != nil {
			e.stopIdleTimerLocked()
			toClose = append(toClose, e.sess)
			e.sess = nil
		}
		e.mu.Unlock()
	}
	return p.closeDetachedSessions(toClose)
}

// TrimIdleOldest closes up to maxToClose idle sessions ordered oldest-lastUsed
// first, leaving busy sessions untouched.
func (p *remoteMCPPool) TrimIdleOldest(maxToClose int) int {
	if maxToClose <= 0 {
		return 0
	}
	p.mu.Lock()
	entries := make([]*remoteHostEntry, 0, len(p.sessions))
	for _, e := range p.sessions {
		entries = append(entries, e)
	}
	p.mu.Unlock()

	type idleCandidate struct {
		entry    *remoteHostEntry
		lastUsed time.Time
	}
	var candidates []idleCandidate
	for _, e := range entries {
		e.mu.Lock()
		if !e.closed && e.inFlight == 0 && e.sess != nil {
			candidates = append(candidates, idleCandidate{entry: e, lastUsed: e.lastUsed})
		}
		e.mu.Unlock()
	}
	sort.Slice(candidates, func(i, j int) bool {
		return candidates[i].lastUsed.Before(candidates[j].lastUsed)
	})

	var toClose []*remoteMCPSession
	for _, c := range candidates {
		if len(toClose) >= maxToClose {
			break
		}
		c.entry.mu.Lock()
		if !c.entry.closed && c.entry.inFlight == 0 && c.entry.sess != nil {
			c.entry.stopIdleTimerLocked()
			toClose = append(toClose, c.entry.sess)
			c.entry.sess = nil
		}
		c.entry.mu.Unlock()
	}
	return p.closeDetachedSessions(toClose)
}

func (p *remoteMCPPool) closeDetachedSessions(sessions []*remoteMCPSession) int {
	if len(sessions) == 0 {
		return 0
	}
	var wg sync.WaitGroup
	for _, sess := range sessions {
		wg.Add(1)
		go func(s *remoteMCPSession) {
			defer wg.Done()
			s.close(p.closeGrace)
		}(sess)
	}
	wg.Wait()
	p.idleTrims.Add(uint64(len(sessions)))
	return len(sessions)
}

// TrimForPressure trims idle SSH sessions according to the gateway memory
// pressure level without disrupting in-flight calls.
func (p *remoteMCPPool) TrimForPressure(level gateway.PressureLevel) (int, error) {
	switch level {
	case gateway.PressureElevated:
		idle := p.Stats().IdleSessions
		if idle <= 0 {
			return 0, nil
		}
		return p.TrimIdleOldest((idle + 1) / 2), nil
	case gateway.PressureHigh:
		return p.TrimIdle(), nil
	default:
		return 0, nil
	}
}

func (p *remoteMCPPool) releaseSession(e *remoteHostEntry, sess *remoteMCPSession) {
	e.mu.Lock()
	if e.inFlight > 0 {
		e.inFlight--
	}
	e.lastUsed = time.Now()
	armIdle := !e.closed && e.sess == sess && e.inFlight == 0 && sess.isAlive() && p.idleTimeout > 0
	if armIdle {
		e.stopIdleTimerLocked()
		gen := e.idleGen
		e.idleTimer = time.AfterFunc(p.idleTimeout, func() {
			e.mu.Lock()
			if e.closed || gen != e.idleGen || e.inFlight > 0 || e.sess != sess {
				e.mu.Unlock()
				return
			}
			e.sess = nil
			e.idleTimer = nil
			e.mu.Unlock()
			p.idleTimeouts.Add(1)
			sess.close(p.closeGrace)
		})
	}
	e.mu.Unlock()
}

func (p *remoteMCPPool) acquireSession(ctx context.Context, e *remoteHostEntry) (*remoteMCPSession, bool, error) {
	// Fast path: reuse live session without taking connectMu.
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, false, &remoteMCPError{
			Kind:    remoteErrPoolClosed,
			Host:    e.host.Name,
			SSH:     e.host.SSH,
			Message: fmt.Sprintf("remote host pool is closed (cannot contact %q)", e.host.Name),
		}
	}
	if e.sess != nil && e.sess.isAlive() {
		sess := e.sess
		e.inFlight++
		e.lastUsed = time.Now()
		e.stopIdleTimerLocked()
		e.mu.Unlock()
		p.reuses.Add(1)
		return sess, true, nil
	}
	stale := e.sess
	e.sess = nil
	e.stopIdleTimerLocked()
	e.mu.Unlock()
	if stale != nil {
		stale.close(p.closeGrace)
	}

	// Slow path: serialize connect per host only (never across different hosts).
	e.connectMu.Lock()
	defer e.connectMu.Unlock()

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil, false, &remoteMCPError{
			Kind:    remoteErrPoolClosed,
			Host:    e.host.Name,
			SSH:     e.host.SSH,
			Message: fmt.Sprintf("remote host pool is closed (cannot contact %q)", e.host.Name),
		}
	}
	if e.sess != nil && e.sess.isAlive() {
		sess := e.sess
		e.inFlight++
		e.lastUsed = time.Now()
		e.stopIdleTimerLocked()
		e.mu.Unlock()
		p.reuses.Add(1)
		return sess, true, nil
	}
	if e.sess != nil {
		stale = e.sess
		e.sess = nil
		e.stopIdleTimerLocked()
	} else {
		stale = nil
	}
	e.mu.Unlock()
	if stale != nil {
		stale.close(p.closeGrace)
	}

	sess, err := p.dial(ctx, e.host)
	if err != nil {
		return nil, false, err
	}

	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		sess.close(0)
		return nil, false, &remoteMCPError{
			Kind:    remoteErrPoolClosed,
			Host:    e.host.Name,
			SSH:     e.host.SSH,
			Message: fmt.Sprintf("remote host pool is closed (cannot contact %q)", e.host.Name),
		}
	}
	e.sess = sess
	e.inFlight++
	e.lastUsed = time.Now()
	e.stopIdleTimerLocked()
	e.mu.Unlock()
	p.dials.Add(1)
	return sess, false, nil
}

func (p *remoteMCPPool) dial(ctx context.Context, host remoteHost) (*remoteMCPSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dialCtx, cancel := context.WithTimeout(ctx, p.connectTimeout)
	defer cancel()

	// dialCtx is canceled when dial returns; Launch must not bind child lifetime to it.
	proc, err := p.launch(dialCtx, host)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, p.classifyLaunchError(dialCtx, host, err, "", "")
	}
	if proc.cmd != nil && !proc.inJob {
		job, jerr := p.ensureJob()
		if jerr != nil {
			proc.killProcess()
			if proc.onStdoutDone != nil {
				proc.onStdoutDone()
			}
			_ = proc.stdin.Close()
			_ = proc.stdout.Close()
			return nil, jerr
		}
		if aerr := job.assign(proc.cmd); aerr != nil {
			proc.killProcess()
			if proc.onStdoutDone != nil {
				proc.onStdoutDone()
			}
			_ = proc.stdin.Close()
			_ = proc.stdout.Close()
			return nil, p.classifyLaunchError(dialCtx, host, aerr, proc.stderrText(), "")
		}
		proc.inJob = true
	}

	sess := newRemoteMCPSession(host, proc)
	if err := sess.handshake(dialCtx); err != nil {
		nonJSON := sess.nonJSONOutput()
		sess.close(0)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if proc.done != nil {
			select {
			case <-proc.done:
			case <-time.After(defaultRemoteMCPWaitAfterEOF):
			}
		}
		waitErr, _ := proc.getWaitErr()
		if waitErr != nil {
			err = waitErr
		}
		return nil, p.classifyLaunchError(context.Background(), host, err, proc.stderrText(), nonJSON)
	}
	return sess, nil
}

// probe verifies that hostName is reachable and answers `filedo mcp` (sending a
// live ping when reusing an existing session, and reconnecting once if a stale
// session drops).
func (p *remoteMCPPool) probe(ctx context.Context, hostName string) (remoteHostProbe, error) {
	p.totalCalls.Add(1)
	host, err := p.lookupHost(hostName)
	if err != nil {
		return remoteHostProbe{}, err
	}
	entry, err := p.getOrCreateEntry(host)
	if err != nil {
		return remoteHostProbe{}, err
	}
	for attempt := 0; attempt < 2; attempt++ {
		if attempt > 0 {
			p.reconnects.Add(1)
		}
		sess, reused, err := p.acquireSession(ctx, entry)
		if err != nil {
			return remoteHostProbe{}, err
		}
		if !reused {
			res := remoteHostProbe{
				Host:    host.Name,
				SSH:     host.SSH,
				Version: sess.version,
				Tools:   sess.toolNames(),
			}
			p.releaseSession(entry, sess)
			return res, nil
		}
		_, pingErr := sess.rpcCall(ctx, "ping", nil, "")
		if pingErr == nil {
			res := remoteHostProbe{
				Host:    host.Name,
				SSH:     host.SSH,
				Version: sess.version,
				Tools:   sess.toolNames(),
			}
			p.releaseSession(entry, sess)
			return res, nil
		}
		p.releaseSession(entry, sess)
		if !isRemoteTransportDrop(pingErr) || ctx.Err() != nil || p.isClosed() {
			return remoteHostProbe{}, pingErr
		}
		if entry.dropSession(sess) {
			sess.close(p.closeGrace)
		}
	}
	return remoteHostProbe{}, &remoteMCPError{
		Kind:    remoteErrUnreachable,
		Host:    host.Name,
		SSH:     host.SSH,
		Message: fmt.Sprintf("remote computer %q (ssh %q) is unreachable: ping dropped after reconnect. Check SSH reachability and key sign-in.", host.Name, host.SSH),
	}
}

// isRemoteGatedCallableTool names owner-gated MCP tools omitted from tools/list
// while disabled on the remote host, yet always recognized in tools/call so the
// remote returns its own structured switch-off refusal (exit 12) instead of
// failing locally as an unsupported tool.
func isRemoteGatedCallableTool(name string) bool {
	return name == mcpProgramToolName || name == mcpProgramChainToolName || name == mcpScriptToolName
}

// callTool invokes toolName on hostName with arguments. When retryOnDrop is
// true (read-only calls), an unexpected transport drop closes the dead session,
// reconnects once, and retries once. Write callers must pass retryOnDrop=false.
func (p *remoteMCPPool) callTool(
	ctx context.Context,
	hostName, toolName string,
	arguments map[string]json.RawMessage,
	retryOnDrop bool,
) (remoteMCPResult, error) {
	p.totalCalls.Add(1)
	host, err := p.lookupHost(hostName)
	if err != nil {
		return remoteMCPResult{}, err
	}
	entry, err := p.getOrCreateEntry(host)
	if err != nil {
		return remoteMCPResult{}, err
	}

	maxAttempts := 1
	if retryOnDrop {
		maxAttempts = 2
	}
	var lastDrop error
	for attempt := 0; attempt < maxAttempts; attempt++ {
		if attempt > 0 {
			p.reconnects.Add(1)
		}
		sess, _, err := p.acquireSession(ctx, entry)
		if err != nil {
			return remoteMCPResult{}, err
		}
		if !sess.hasTool(toolName) && !isRemoteGatedCallableTool(toolName) {
			ver := sess.version
			p.releaseSession(entry, sess)
			return remoteMCPResult{}, newRemoteNoToolError(host, ver, toolName)
		}
		args := arguments
		if args == nil {
			args = map[string]json.RawMessage{}
		}
		params := map[string]interface{}{
			"name":      toolName,
			"arguments": args,
		}
		if sess.answerOnce {
			params["_meta"] = map[string]interface{}{mcpMetaAnswerOnce: true}
		}

		rawResult, callErr := sess.rpcCall(ctx, "tools/call", params, toolName)
		p.releaseSession(entry, sess)
		if callErr == nil {
			res, perr := parseAndTagRemoteToolResult(host, sess.version, rawResult, sess.answerOnce)
			if perr != nil {
				return remoteMCPResult{}, perr
			}
			return res, nil
		}
		if ctx.Err() != nil {
			return remoteMCPResult{}, ctx.Err()
		}
		if !isRemoteTransportDrop(callErr) {
			return remoteMCPResult{}, callErr
		}
		lastDrop = callErr
		if entry.dropSession(sess) {
			sess.close(p.closeGrace)
		}
		if !retryOnDrop || p.isClosed() {
			break
		}
	}
	detail := ""
	if lastDrop != nil {
		detail = sanitizeRemoteDetail(lastDrop.Error())
	}
	msg := fmt.Sprintf("remote computer %q (ssh %q): connection dropped during %q (%s).", host.Name, host.SSH, toolName, detail)
	if !retryOnDrop {
		msg += " " + remoteMCPNoRetryExplanation
	}
	return remoteMCPResult{}, &remoteMCPError{
		Kind:    remoteErrTransportDrop,
		Host:    host.Name,
		SSH:     host.SSH,
		Tool:    toolName,
		Detail:  detail,
		Message: msg,
		Err:     lastDrop,
	}
}

func (p *remoteMCPPool) classifyLaunchError(ctx context.Context, host remoteHost, cause error, stderr, nonJSON string) error {
	combined := strings.ToLower(stderr + "\n" + nonJSON)
	if cause != nil {
		combined += "\n" + strings.ToLower(cause.Error())
	}
	detail := sanitizeRemoteDetail(firstNonEmpty(stderr, nonJSON, errString(cause)))

	if isMissingMCPOutput(combined) {
		version := ""
		if p.versionProbe != nil && ctx.Err() == nil {
			version = p.versionProbe(ctx, host)
		}
		var msg string
		if version != "" {
			msg = fmt.Sprintf(
				"remote computer %q (ssh %q) runs FileDO %s, which does not support \"filedo mcp\" (detail: %s). Update FileDO on %q.",
				host.Name, host.SSH, version, detail, host.Name,
			)
		} else {
			msg = fmt.Sprintf(
				"remote computer %q (ssh %q) has a FileDO version that does not support \"filedo mcp\" (detail: %s). Update FileDO on %q.",
				host.Name, host.SSH, detail, host.Name,
			)
		}
		return &remoteMCPError{
			Kind:    remoteErrNoMCP,
			Host:    host.Name,
			SSH:     host.SSH,
			Version: version,
			Detail:  detail,
			Message: msg,
			Err:     cause,
		}
	}

	if isMissingFileDOOutput(combined) {
		msg := fmt.Sprintf(
			"remote computer %q (ssh %q): FileDO is not installed or not on PATH there (detail: %s). Install FileDO on %q and ensure filedo.exe is on PATH for SSH sessions.",
			host.Name, host.SSH, detail, host.Name,
		)
		return &remoteMCPError{
			Kind:    remoteErrNoFileDO,
			Host:    host.Name,
			SSH:     host.SSH,
			Detail:  detail,
			Message: msg,
			Err:     cause,
		}
	}

	msg := fmt.Sprintf(
		"remote computer %q (ssh %q) is unreachable: %s. Check SSH reachability and key sign-in (ssh -T -o BatchMode=yes -- %s filedo mcp).",
		host.Name, host.SSH, detail, host.SSH,
	)
	return &remoteMCPError{
		Kind:    remoteErrUnreachable,
		Host:    host.Name,
		SSH:     host.SSH,
		Detail:  detail,
		Message: msg,
		Err:     cause,
	}
}

func isMissingMCPOutput(lower string) bool {
	return strings.Contains(lower, "unknown command") && strings.Contains(lower, "mcp")
}

func isMissingFileDOOutput(lower string) bool {
	if !strings.Contains(lower, "filedo") {
		return false
	}
	for _, needle := range []string{
		"is not recognized",
		"command not found",
		"not found",
		"cannot find the file",
		"no such file or directory",
		"failed to run",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func newRemoteNoToolError(host remoteHost, version, tool string) error {
	var msg string
	if version != "" {
		msg = fmt.Sprintf(
			"remote computer %q (ssh %q) runs FileDO %s, which does not support function %q. Update FileDO on %q.",
			host.Name, host.SSH, version, tool, host.Name,
		)
	} else {
		msg = fmt.Sprintf(
			"remote computer %q (ssh %q) does not support function %q. Update FileDO on %q.",
			host.Name, host.SSH, tool, host.Name,
		)
	}
	return &remoteMCPError{
		Kind:    remoteErrNoTool,
		Host:    host.Name,
		SSH:     host.SSH,
		Version: version,
		Tool:    tool,
		Message: msg,
	}
}

func isRemoteTransportDrop(err error) bool {
	var re *remoteMCPError
	return errors.As(err, &re) && re.Kind == remoteErrTransportDrop
}

// --- Session ---

type remoteRPCResponse struct {
	result json.RawMessage
	errObj *mcpError
	err    error
}

type remoteMCPSession struct {
	host remoteHost
	proc *remoteMCPProcess

	writeMu sync.Mutex

	mu         sync.Mutex
	nextID     int64
	pending    map[int64]chan remoteRPCResponse
	dead       bool
	deadErr    error
	closedByUs bool
	nonJSON    *remoteStderrTail

	version    string
	answerOnce bool
	tools      map[string]bool

	closeOnce sync.Once
}

func newRemoteMCPSession(host remoteHost, proc *remoteMCPProcess) *remoteMCPSession {
	s := &remoteMCPSession{
		host:    host,
		proc:    proc,
		pending: make(map[int64]chan remoteRPCResponse),
		nonJSON: newRemoteStderrTail(remoteMCPErrorTailBytes),
		tools:   make(map[string]bool),
	}
	go s.readLoop()
	return s
}

func (s *remoteMCPSession) isAlive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return !s.dead && !s.closedByUs
}

func (s *remoteMCPSession) hasTool(name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tools[name]
}

func (s *remoteMCPSession) toolNames() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := make([]string, 0, len(s.tools))
	for k := range s.tools {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}

func (s *remoteMCPSession) nonJSONOutput() string {
	return s.nonJSON.String()
}

func (s *remoteMCPSession) handshake(ctx context.Context) error {
	initParams := map[string]interface{}{
		"protocolVersion": remoteMCPHandshakeVersion,
		"capabilities":    map[string]interface{}{},
		"clientInfo":      map[string]interface{}{"name": "filedo", "version": version},
	}
	rawInit, err := s.rpcCall(ctx, "initialize", initParams, "")
	if err != nil {
		return err
	}
	var initRes struct {
		ServerInfo struct {
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"serverInfo"`
		Capabilities struct {
			Experimental map[string]json.RawMessage `json:"experimental"`
		} `json:"capabilities"`
	}
	if err := json.Unmarshal(rawInit, &initRes); err != nil {
		return fmt.Errorf("invalid initialize response: %w", err)
	}
	s.mu.Lock()
	s.version = strings.TrimSpace(initRes.ServerInfo.Version)
	_, s.answerOnce = initRes.Capabilities.Experimental[mcpMetaAnswerOnce]
	s.mu.Unlock()

	if err := s.sendNotification("notifications/initialized", nil); err != nil {
		return err
	}

	rawTools, err := s.rpcCall(ctx, "tools/list", map[string]interface{}{}, "")
	if err != nil {
		return err
	}
	var listRes struct {
		Tools []struct {
			Name string `json:"name"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(rawTools, &listRes); err != nil {
		return fmt.Errorf("invalid tools/list response: %w", err)
	}
	tools := make(map[string]bool, len(listRes.Tools))
	for _, t := range listRes.Tools {
		if t.Name != "" {
			tools[t.Name] = true
		}
	}
	s.mu.Lock()
	s.tools = tools
	s.mu.Unlock()
	return nil
}

func (s *remoteMCPSession) rpcCall(ctx context.Context, method string, params interface{}, toolName string) (json.RawMessage, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	respCh := make(chan remoteRPCResponse, 1)
	s.mu.Lock()
	if s.dead || s.closedByUs {
		err := s.deadErr
		if err == nil {
			err = io.EOF
		}
		s.mu.Unlock()
		return nil, s.transportDropErr(toolName, err)
	}
	s.nextID++
	id := s.nextID
	s.pending[id] = respCh
	s.mu.Unlock()

	req := map[string]interface{}{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
	}
	if params != nil {
		req["params"] = params
	}
	if err := s.writeJSON(req); err != nil {
		s.removePending(id)
		s.markDead(err)
		return nil, s.transportDropErr(toolName, err)
	}

	select {
	case resp := <-respCh:
		if resp.err != nil {
			return nil, s.transportDropErr(toolName, resp.err)
		}
		if resp.errObj != nil {
			if toolName != "" && resp.errObj.Code == mcpInvalidParams &&
				strings.Contains(strings.ToLower(resp.errObj.Message), "unknown tool") {
				return nil, newRemoteNoToolError(s.host, s.version, toolName)
			}
			return nil, &remoteMCPError{
				Kind:    remoteErrRemote,
				Host:    s.host.Name,
				SSH:     s.host.SSH,
				Version: s.version,
				Tool:    toolName,
				Detail:  sanitizeRemoteDetail(resp.errObj.Message),
				Message: fmt.Sprintf("remote computer %q (ssh %q): %s", s.host.Name, s.host.SSH, sanitizeRemoteDetail(resp.errObj.Message)),
			}
		}
		return resp.result, nil
	case <-ctx.Done():
		s.removePending(id)
		go s.sendCancelBestEffort(id)
		return nil, ctx.Err()
	}
}

func (s *remoteMCPSession) removePending(id int64) {
	s.mu.Lock()
	delete(s.pending, id)
	s.mu.Unlock()
}

func (s *remoteMCPSession) sendCancelBestEffort(id int64) {
	if !s.isAlive() {
		return
	}
	_ = s.sendNotification("notifications/cancelled", map[string]interface{}{"requestId": id})
}

func (s *remoteMCPSession) sendNotification(method string, params interface{}) error {
	msg := map[string]interface{}{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	return s.writeJSON(msg)
}

func (s *remoteMCPSession) writeJSON(msg interface{}) error {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(msg); err != nil {
		return err
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	if s.proc == nil || s.proc.stdin == nil {
		return io.ErrClosedPipe
	}
	_, err := s.proc.stdin.Write(b.Bytes())
	return err
}

func (s *remoteMCPSession) readLoop() {
	defer func() {
		if s.proc.onStdoutDone != nil {
			s.proc.onStdoutDone()
		}
	}()
	reader := bufio.NewReader(s.proc.stdout)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte{0xEF, 0xBB, 0xBF}))
		if len(line) > 0 {
			if !json.Valid(line) {
				_, _ = s.nonJSON.Write(append(line, '\n'))
				s.markDead(fmt.Errorf("unexpected non-JSON output: %s", sanitizeRemoteDetail(string(line))))
				return
			}
			var msg struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Result  json.RawMessage `json:"result"`
				Error   *mcpError       `json:"error"`
			}
			if uerr := json.Unmarshal(line, &msg); uerr != nil || msg.JSONRPC != "2.0" {
				_, _ = s.nonJSON.Write(append(line, '\n'))
				s.markDead(fmt.Errorf("invalid JSON-RPC message: %s", sanitizeRemoteDetail(string(line))))
				return
			}
			if len(msg.ID) > 0 && !bytes.Equal(bytes.TrimSpace(msg.ID), []byte("null")) {
				if id, ok := parseJSONRPCIntID(msg.ID); ok {
					s.deliver(id, remoteRPCResponse{result: msg.Result, errObj: msg.Error})
				}
			}
		}
		if err != nil {
			if s.proc.onStdoutDone != nil {
				s.proc.onStdoutDone()
			}
			if s.proc.done != nil {
				select {
				case <-s.proc.done:
				case <-time.After(defaultRemoteMCPWaitAfterEOF):
				}
			}
			if werr, ok := s.proc.getWaitErr(); ok && werr != nil && errors.Is(err, io.EOF) {
				err = werr
			}
			if stderr := s.proc.stderrText(); strings.TrimSpace(stderr) != "" && errors.Is(err, io.EOF) {
				err = fmt.Errorf("EOF (%s)", sanitizeRemoteDetail(stderr))
			}
			s.markDead(err)
			return
		}
	}
}

func (s *remoteMCPSession) deliver(id int64, resp remoteRPCResponse) {
	s.mu.Lock()
	ch, ok := s.pending[id]
	if ok {
		delete(s.pending, id)
	}
	s.mu.Unlock()
	if ok {
		ch <- resp
	}
}

func (s *remoteMCPSession) markDead(err error) {
	if err == nil {
		err = io.EOF
	}
	s.mu.Lock()
	if s.dead {
		s.mu.Unlock()
		return
	}
	s.dead = true
	s.deadErr = err
	pending := s.pending
	s.pending = make(map[int64]chan remoteRPCResponse)
	s.mu.Unlock()
	for _, ch := range pending {
		ch <- remoteRPCResponse{err: err}
	}
}

func (s *remoteMCPSession) close(grace time.Duration) {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.closedByUs = true
		s.mu.Unlock()

		s.writeMu.Lock()
		if s.proc.stdin != nil {
			_ = s.proc.stdin.Close()
		}
		s.writeMu.Unlock()

		finished := false
		if s.proc.done != nil && grace > 0 {
			select {
			case <-s.proc.done:
				finished = true
			case <-time.After(grace):
			}
		}
		if !finished {
			s.proc.killProcess()
			if s.proc.stdout != nil {
				_ = s.proc.stdout.Close()
			}
			if s.proc.done != nil {
				select {
				case <-s.proc.done:
				case <-time.After(2 * time.Second):
				}
			}
		}
		if s.proc.stdout != nil {
			_ = s.proc.stdout.Close()
		}
		s.markDead(io.EOF)
	})
}

func (s *remoteMCPSession) transportDropErr(tool string, cause error) error {
	detail := sanitizeRemoteDetail(errString(cause))
	msg := fmt.Sprintf("remote computer %q (ssh %q): connection lost (%s)", s.host.Name, s.host.SSH, detail)
	if tool != "" {
		msg = fmt.Sprintf("remote computer %q (ssh %q): connection lost during %q (%s)", s.host.Name, s.host.SSH, tool, detail)
	}
	return &remoteMCPError{
		Kind:    remoteErrTransportDrop,
		Host:    s.host.Name,
		SSH:     s.host.SSH,
		Version: s.version,
		Tool:    tool,
		Detail:  detail,
		Message: msg,
		Err:     cause,
	}
}

// --- Attribution and helpers ---

func parseAndTagRemoteToolResult(host remoteHost, version string, raw json.RawMessage, requestedAnswerOnce bool) (remoteMCPResult, error) {
	var parsed struct {
		Content           []map[string]interface{} `json:"content"`
		StructuredContent json.RawMessage          `json:"structuredContent"`
		IsError           bool                     `json:"isError"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return remoteMCPResult{}, &remoteMCPError{
			Kind:    remoteErrRemote,
			Host:    host.Name,
			SSH:     host.SSH,
			Version: version,
			Message: fmt.Sprintf("remote computer %q (ssh %q) returned an invalid tool result: %v", host.Name, host.SSH, err),
			Err:     err,
		}
	}

	structured := bytes.TrimSpace(parsed.StructuredContent)
	if len(structured) > 0 && !bytes.Equal(structured, []byte("null")) {
		if tagged, ok := tagRemoteJSONHost(structured, host.Name); ok {
			structured = tagged
		}
	} else {
		structured = nil
	}

	answerOnceUsed := false
	for i := range parsed.Content {
		item := parsed.Content[i]
		if item["type"] != "text" {
			continue
		}
		text, ok := item["text"].(string)
		if !ok {
			continue
		}
		trimmed := strings.TrimSpace(text)
		if requestedAnswerOnce && trimmed == mcpAnswerOnceText {
			answerOnceUsed = true
			continue
		}
		if strings.HasPrefix(trimmed, "{") && json.Valid([]byte(trimmed)) {
			if tagged, ok := tagRemoteJSONHost([]byte(trimmed), host.Name); ok {
				item["text"] = string(tagged)
				continue
			}
		}
		if parsed.IsError && !strings.Contains(strings.ToLower(text), strings.ToLower(host.Name)) {
			item["text"] = fmt.Sprintf("remote computer %q: %s", host.Name, text)
		}
	}

	return remoteMCPResult{
		Host:              host.Name,
		Version:           version,
		Content:           parsed.Content,
		StructuredContent: structured,
		IsError:           parsed.IsError,
		AnswerOnceUsed:    answerOnceUsed,
	}, nil
}

// tagRemoteJSONHost sets top-level "host" on a JSON object while preserving all
// other keys and numeric precision verbatim.
func tagRemoteJSONHost(raw []byte, hostName string) (json.RawMessage, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return raw, false
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return raw, false
	}
	hostJSON, err := json.Marshal(hostName)
	if err != nil {
		return raw, false
	}
	obj["host"] = hostJSON
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(obj); err != nil {
		return raw, false
	}
	return json.RawMessage(bytes.TrimSpace(b.Bytes())), true
}

func parseJSONRPCIntID(raw json.RawMessage) (int64, bool) {
	var id int64
	if err := json.Unmarshal(bytes.TrimSpace(raw), &id); err == nil {
		return id, true
	}
	return 0, false
}

func sanitizeRemoteDetail(s string) string {
	s = strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == '\t' {
			return ' '
		}
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > remoteMCPErrorDetailMaxLen {
		s = strings.TrimSpace(s[:remoteMCPErrorDetailMaxLen-2]) + ".."
	}
	return s
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func errString(err error) string {
	if err == nil {
		return "no error detail"
	}
	return err.Error()
}
