package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

// A run that is allowed too little memory died with a dump of the Go runtime
// and exit code 2 (FILEDO-0998).
func TestTooLittleMemoryIsSaid(t *testing.T) {
	for _, c := range []struct {
		megabytes uintptr
		flag      uint32
		code      int
	}{
		{50, windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY, 13},
		{50, windows.JOB_OBJECT_LIMIT_JOB_MEMORY, 13},
		{128, windows.JOB_OBJECT_LIMIT_PROCESS_MEMORY, 0},
	} {
		out, code := runInJob(t, c.flag, c.megabytes<<20, "mkdir", filepath.Join(t.TempDir(), "d"), "--json", "nohist")
		if code != c.code || strings.Contains(out, "goroutine") || c.code != 0 && !strings.Contains(out, "64 MB of memory") {
			t.Errorf("%d MB (flag %#x): exit %d, want %d\n%s", c.megabytes, c.flag, code, c.code, out)
		}
	}
}

func newLimitedJob(t *testing.T, flag uint32, limit uintptr) windows.Handle {
	t.Helper()
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(job) })
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{ProcessMemoryLimit: limit, JobMemoryLimit: limit}
	info.BasicLimitInformation.LimitFlags = flag
	if _, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info))); err != nil {
		t.Fatal(err)
	}
	return job
}

// runInJob runs filedo in a job with a memory limit. The program is started
// suspended, so the limit is there before its first instruction.
func runInJob(t *testing.T, flag uint32, limit uintptr, args ...string) (string, int) {
	t.Helper()
	job := newLimitedJob(t, flag, limit)
	cmd := exec.Command(filedoExe, args...)
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+t.TempDir())
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_SUSPENDED}
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h, err := windows.OpenProcess(windows.PROCESS_ALL_ACCESS, false, uint32(cmd.Process.Pid))
	if err == nil {
		defer windows.CloseHandle(h)
		err = windows.AssignProcessToJobObject(job, h)
	}
	if err != nil {
		cmd.Process.Kill()
		cmd.Wait()
		t.Fatal(err)
	}
	windows.NewLazySystemDLL("ntdll.dll").NewProc("NtResumeProcess").Call(uintptr(h))
	cmd.Wait()
	return out.String(), cmd.ProcessState.ExitCode()
}
