//go:build windows

package engineclient

import (
	"os"
	"os/exec"
	"strconv"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestJobHelperProcess(t *testing.T) {
	if os.Getenv("ENGINECLIENT_JOB_HELPER") != "1" {
		return
	}
	time.Sleep(30 * time.Second)
	os.Exit(0)
}

func TestJobObject_AssignResumeAndTerminate(t *testing.T) {
	job, err := createKillOnCloseJob()
	if err != nil {
		t.Fatalf("createKillOnCloseJob: %v", err)
	}
	defer windows.CloseHandle(job)

	cmd := exec.Command(os.Args[0], "-test.run=^TestJobHelperProcess$")
	cmd.Env = append(os.Environ(), "ENGINECLIENT_JOB_HELPER=1")
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED,
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("cmd.Start: %v", err)
	}
	if err := assignProcessAndResume(job, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("assignProcessAndResume: %v", err)
	}
	if err := terminateJob(job, 16); err != nil {
		t.Fatalf("terminateJob: %v", err)
	}
	_ = cmd.Wait()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 16 {
		t.Fatalf("expected exit code 16, got %v (pid %s)", cmd.ProcessState, strconv.Itoa(cmd.Process.Pid))
	}
}

func TestJobObject_KillOnClose(t *testing.T) {
	job, err := createKillOnCloseJob()
	if err != nil {
		t.Fatalf("createKillOnCloseJob: %v", err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestJobHelperProcess$")
	cmd.Env = append(os.Environ(), "ENGINECLIENT_JOB_HELPER=1")
	cmd.SysProcAttr = &windows.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_SUSPENDED,
	}
	if err := cmd.Start(); err != nil {
		_ = windows.CloseHandle(job)
		t.Fatalf("cmd.Start: %v", err)
	}
	if err := assignProcessAndResume(job, uint32(cmd.Process.Pid)); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = windows.CloseHandle(job)
		t.Fatalf("assignProcessAndResume: %v", err)
	}

	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()

	if err := windows.CloseHandle(job); err != nil {
		t.Fatalf("CloseHandle(job): %v", err)
	}

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("child survived after closing JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE handle")
	}
}
