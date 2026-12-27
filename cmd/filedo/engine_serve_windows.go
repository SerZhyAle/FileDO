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
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/callstat"
)

// Process lifecycle and lazy warm-spare management for `filedo engine serve`
// (FILEDO-1628, WINDOWS-FILE-ENGINE v0.1 rule 9).

const (
	engineSpareWord      = "__engine-spare"
	engineSpares         = 1
	engineSpareIdleAfter = 60 * time.Second
	engineStopGrace      = 5 * time.Second
	engineKillAfter      = 5 * time.Second
)

type engineSpareRequest struct {
	Argv       []string `json:"argv"`
	WorkingDir string   `json:"workingDir,omitempty"`
}

type engineSpare struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bytes.Buffer
}

// engineJoinJob puts the server itself into a kill-on-close Job Object so every
// child process born from it ends automatically when the server exits or is
// terminated. The handle is intentionally never closed manually.
func engineJoinJob() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return fmt.Errorf("create job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("limit job object: %w", err)
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("join job object: %w", err)
	}
	return nil
}

// becomeEngineCall waits for one JSON engineSpareRequest line on stdin and
// replaces os.Args (and working directory, when specified). Unlike MCP spares,
// mcpCallChild stays false so host applications keep standard Recycle Bin and
// undo semantics.
func becomeEngineCall() bool {
	line, err := bufio.NewReader(os.Stdin).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return false
	}
	line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("\xef\xbb\xbf")))
	if len(line) == 0 {
		return false
	}
	var req engineSpareRequest
	if err := json.Unmarshal(line, &req); err != nil || len(req.Argv) == 0 {
		return false
	}
	if req.WorkingDir != "" {
		if err := os.Chdir(req.WorkingDir); err != nil {
			return false
		}
	}
	callstat.Called = time.Now()
	if null, err := os.Open(os.DevNull); err == nil {
		os.Stdin = null
		_ = windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(null.Fd()))
	}
	os.Args = append(os.Args[:1:1], req.Argv...)
	return true
}

func startEngineSpare(exe string) (*engineSpare, error) {
	out := &bytes.Buffer{}
	cmd := exec.Command(exe, engineSpareWord)
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW),
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = in.Close()
		return nil, err
	}
	return &engineSpare{cmd: cmd, in: in, out: out}, nil
}

func (p *engineSpare) give(args []string, workingDir string) error {
	line, err := json.Marshal(engineSpareRequest{Argv: args, WorkingDir: workingDir})
	if err == nil {
		_, err = p.in.Write(append(line, '\n'))
	}
	if cerr := p.in.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
	return err
}

func (p *engineSpare) release() {
	_ = p.in.Close()
	go func() { _ = p.cmd.Wait() }()
}

func (s *engineServer) fillSpares() {
	if s.spares == nil || s.exe == "" {
		return
	}
	for !s.stopping && len(s.spares)+s.warming < min(s.want, cap(s.spares)) {
		s.warming++
		go s.prepareSpare()
	}
}

func (s *engineServer) prepareSpare() {
	p, err := startEngineSpare(s.exe)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warming--
	if err != nil {
		return
	}
	if !s.stopping && len(s.spares) < min(s.want, cap(s.spares)) {
		s.spares <- p
		return
	}
	p.release()
}

func (s *engineServer) childStarted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy++
	s.want = engineSpares
	s.stopSpareTimer()
}

func (s *engineServer) childDone() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy--
	if s.busy == 0 {
		s.restSpares()
	}
}

func (s *engineServer) restSpares() {
	s.stopSpareTimer()
	if s.stopping || s.spareIdleAfter <= 0 {
		return
	}
	gen := s.spareGen
	s.spareTimer = time.AfterFunc(s.spareIdleAfter, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if gen != s.spareGen || s.stopping {
			return
		}
		s.want = 0
		s.trimSpares()
	})
}

func (s *engineServer) stopSpareTimer() {
	s.spareGen++
	if s.spareTimer != nil {
		s.spareTimer.Stop()
		s.spareTimer = nil
	}
}

func (s *engineServer) trimSpares() {
	if s.spares == nil {
		return
	}
	for len(s.spares) > s.want {
		select {
		case p := <-s.spares:
			p.release()
		default:
			return
		}
	}
}

func (s *engineServer) childFor(args []string, workingDir string) (*exec.Cmd, *bytes.Buffer, error) {
	var p *engineSpare
	if s.spares != nil {
		select {
		case p = <-s.spares:
		default:
		}
	}
	s.mu.Lock()
	s.want = engineSpares
	s.fillSpares()
	s.mu.Unlock()

	if p != nil && p.give(args, workingDir) == nil {
		return p.cmd, p.out, nil
	}
	out := &bytes.Buffer{}
	cmd := exec.Command(s.exe, args...)
	if workingDir != "" {
		cmd.Dir = workingDir
	}
	cmd.Stdout = out
	cmd.Stderr = os.Stderr
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: childCreationFlags(windows.CREATE_NO_WINDOW),
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	return cmd, out, nil
}

func (s *engineServer) cancelGraceOrDefault() time.Duration {
	if s != nil && s.cancelGrace > 0 {
		return s.cancelGrace
	}
	return engineStopGrace
}

func (s *engineServer) runChild(ctx context.Context, args []string, workingDir, stopFile string) ([]byte, int, bool, error) {
	s.childStarted()
	defer s.childDone()

	cmd, out, err := s.childFor(args, workingDir)
	if err != nil {
		return nil, 0, false, err
	}
	var killed atomic.Bool
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
			return
		case <-ctx.Done():
		}
		createEngineStopFile(stopFile)
		timer := time.NewTimer(s.cancelGraceOrDefault())
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			killed.Store(true)
			_ = cmd.Process.Kill()
		}
	}()
	err = cmd.Wait()
	close(done)
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return nil, 0, killed.Load(), err
		}
	}
	if cmd.ProcessState == nil {
		return nil, 0, killed.Load(), os.ErrProcessDone
	}
	return out.Bytes(), cmd.ProcessState.ExitCode(), killed.Load(), nil
}
