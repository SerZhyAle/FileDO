//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The process side of `filedo mcp` (FILEDO-1001): one child filedo per call, mostly started ahead (mcp_spare_windows.go).

// createMcpJob creates the server's kill-on-close job object with breakaway allowed, so normal children still
// end with the server while detached supervisors (CREATE_BREAKAWAY_FROM_JOB) can leave and outlive it.
func createMcpJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("limit job object: %w", err)
	}
	return job, nil
}

// mcpJoinJob puts the server itself into a kill-on-close job object, so every child is born inside it: there is no
// moment in which a child exists outside the job. The handle is never closed by hand - that would end the server
// too; the system closes it when the server ends or is killed, and every process still in the job ends with it.
func mcpJoinJob() error {
	job, err := createMcpJob()
	if err != nil {
		return err
	}
	if err := windows.AssignProcessToJobObject(job, windows.CurrentProcess()); err != nil {
		windows.CloseHandle(job)
		return fmt.Errorf("join job object: %w", err)
	}
	return nil
}

// runChild runs this executable with the argument array (no shell) and returns what it wrote on stdout and its
// exit code. Its stdin is the null device, so no question can hang. err means there is no exit code at all. After
// cancel is closed the child has mcpKillAfter to obey its stop file.
func (s *mcpServer) runChild(args []string, cancel <-chan struct{}) ([]byte, int, error) {
	s.childStarted()
	defer s.childDone()
	cmd, out, err := s.childFor(args)
	if err != nil {
		return nil, 0, err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-done:
			return
		case <-cancel:
		}
		select {
		case <-done:
		case <-time.After(mcpKillAfter):
			_ = cmd.Process.Kill()
		}
	}()
	err = cmd.Wait()
	close(done)
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			return nil, 0, err
		}
	}
	if cmd.ProcessState == nil {
		return nil, 0, os.ErrProcessDone
	}
	return out.Bytes(), cmd.ProcessState.ExitCode(), nil
}
