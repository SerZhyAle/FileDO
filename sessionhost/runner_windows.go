//go:build windows

package sessionhost

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	sessionStdinPipeBytes  = 64 * 1024
	sessionOutputPipeBytes = 256 * 1024
	jobBasicProcessIDs     = 3
	defaultTerminateWait   = 2 * time.Second
)

// ProcessConfig describes a child process to launch inside an isolated
// kill-on-close Windows Job Object with redirected stdio pipes.
type ProcessConfig struct {
	Program string
	Args    []string
	Cwd     string
	Env     []string
}

// ProcessRunner owns a single session process tree inside a dedicated Windows
// Job Object (JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE) with CREATE_NO_WINDOW and
// separate stdin, stdout, and stderr pipes.
type ProcessRunner struct {
	cmd    *exec.Cmd
	job    windows.Handle
	pid    uint32
	stdin  *os.File
	stdout *os.File
	stderr *os.File
	done   chan struct{}

	mu          sync.Mutex
	stdinClosed bool
	exited      bool
	exitCode    int
	waitErr     error
	closed      bool
}

// StartProcess launches cfg inside a new kill-on-close Windows Job Object.
// The child is created suspended, assigned to the job, and only then resumed
// so no descendant can escape the job.
func StartProcess(cfg ProcessConfig) (*ProcessRunner, error) {
	if cfg.Program == "" {
		return nil, errors.New("program must not be empty")
	}

	job, err := newKillOnCloseJob()
	if err != nil {
		return nil, err
	}

	stdinR, stdinW, err := createSessionPipe(sessionStdinPipeBytes)
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("create stdin pipe: %w", err)
	}
	stdoutR, stdoutW, err := createSessionPipe(sessionOutputPipeBytes)
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("create stdout pipe: %w", err)
	}
	stderrR, stderrW, err := createSessionPipe(sessionOutputPipeBytes)
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("create stderr pipe: %w", err)
	}

	cmd := exec.Command(cfg.Program, cfg.Args...)
	cmd.Dir = cfg.Cwd
	if cfg.Env != nil {
		cmd.Env = cfg.Env
	}
	cmd.Stdin = stdinR
	cmd.Stdout = stdoutW
	cmd.Stderr = stderrW
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | windows.CREATE_NO_WINDOW,
	}

	if err := cmd.Start(); err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		_ = stderrR.Close()
		_ = stderrW.Close()
		_ = windows.CloseHandle(job)
		return nil, fmt.Errorf("start process %q: %w", cfg.Program, err)
	}

	// Close child-side pipe ends in the parent immediately so EOF propagates.
	_ = stdinR.Close()
	_ = stdoutW.Close()
	_ = stderrW.Close()

	pid := uint32(cmd.Process.Pid)
	if err := assignJobAndResume(job, pid); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stderrR.Close()
		_ = windows.CloseHandle(job)
		return nil, err
	}

	r := &ProcessRunner{
		cmd:    cmd,
		job:    job,
		pid:    pid,
		stdin:  stdinW,
		stdout: stdoutR,
		stderr: stderrR,
		done:   make(chan struct{}),
	}

	go func() {
		werr := cmd.Wait()
		code := 0
		if werr != nil {
			var ee *exec.ExitError
			if errors.As(werr, &ee) {
				code = ee.ExitCode()
			} else if cmd.ProcessState != nil {
				code = cmd.ProcessState.ExitCode()
			} else {
				code = -1
			}
		} else if cmd.ProcessState != nil {
			code = cmd.ProcessState.ExitCode()
		}
		r.mu.Lock()
		r.exited = true
		r.exitCode = code
		r.waitErr = werr
		r.mu.Unlock()
		close(r.done)
	}()

	return r, nil
}

// PID returns the root child process id.
func (r *ProcessRunner) PID() int {
	return int(r.pid)
}

// Stdin returns the writable stdin pipe for the child process.
func (r *ProcessRunner) Stdin() io.WriteCloser {
	return r.stdin
}

// CloseStdin closes the child's stdin pipe idempotently.
func (r *ProcessRunner) CloseStdin() error {
	r.mu.Lock()
	if r.stdinClosed || r.stdin == nil {
		r.mu.Unlock()
		return nil
	}
	r.stdinClosed = true
	f := r.stdin
	r.mu.Unlock()
	return f.Close()
}

// Stdout returns the readable stdout pipe from the child process.
func (r *ProcessRunner) Stdout() io.ReadCloser {
	return r.stdout
}

// Stderr returns the readable stderr pipe from the child process.
func (r *ProcessRunner) Stderr() io.ReadCloser {
	return r.stderr
}

// Done is closed after the root child process exits and cmd.Wait returns.
func (r *ProcessRunner) Done() <-chan struct{} {
	return r.done
}

// ExitStatus returns the child's exit code once it has exited.
func (r *ProcessRunner) ExitStatus() (int, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.exitCode, r.exited, r.waitErr
}

// JobProcessIDs returns the process ids currently alive inside this runner's
// Job Object. The lock is held over the query: Close, on another goroutine,
// would otherwise close the handle in between, and the number could by then
// name another object.
func (r *ProcessRunner) JobProcessIDs() []uint32 {
	r.mu.Lock()
	defer r.mu.Unlock()
	job := r.job
	if job == 0 {
		return nil
	}
	const header = 8
	buf := make([]byte, header+4096*int(unsafe.Sizeof(uintptr(0))))
	err := windows.QueryInformationJobObject(
		job,
		jobBasicProcessIDs,
		uintptr(unsafe.Pointer(&buf[0])),
		uint32(len(buf)),
		nil,
	)
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return nil
	}
	count := *(*uint32)(unsafe.Pointer(&buf[4]))
	if count == 0 {
		return nil
	}
	ids := unsafe.Slice((*uintptr)(unsafe.Pointer(&buf[header])), count)
	out := make([]uint32, len(ids))
	for i, id := range ids {
		out[i] = uint32(id)
	}
	return out
}

// TerminateTree calls TerminateJobObject on this runner's job only and waits
// up to waitTimeout for all processes in the job to exit.
func (r *ProcessRunner) TerminateTree(exitCode uint32, waitTimeout time.Duration) error {
	if waitTimeout <= 0 {
		waitTimeout = defaultTerminateWait
	}
	r.mu.Lock()
	if r.job == 0 {
		r.mu.Unlock()
		return nil
	}
	// Under the lock, so that Close cannot retire the handle first.
	err := windows.TerminateJobObject(r.job, exitCode)
	r.mu.Unlock()
	deadline := time.Now().Add(waitTimeout)
	for len(r.JobProcessIDs()) > 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	return err
}

// Close releases all remaining parent-side pipe and Job Object handles.
// Calling Close more than once is safe.
func (r *ProcessRunner) Close() error {
	_ = r.CloseStdin()
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return nil
	}
	r.closed = true
	job := r.job
	r.job = 0
	stdout := r.stdout
	stderr := r.stderr
	r.mu.Unlock()

	var firstErr error
	if job != 0 {
		if err := windows.CloseHandle(job); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if stdout != nil {
		if err := stdout.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	if stderr != nil {
		if err := stderr.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func createSessionPipe(size uint32) (*os.File, *os.File, error) {
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, size); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(r), "|0"), os.NewFile(uintptr(w), "|1"), nil
}

func newKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("set job object limits: %w", err)
	}
	return job, nil
}

func assignJobAndResume(job windows.Handle, pid uint32) error {
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("open child process %d: %w", pid, err)
	}
	defer windows.CloseHandle(proc)
	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		return fmt.Errorf("assign child process %d to job object: %w", pid, err)
	}
	return resumeThreads(pid)
}

func resumeThreads(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("snapshot threads for pid %d: %w", pid, err)
	}
	defer windows.CloseHandle(snapshot)

	var entry windows.ThreadEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	resumed := 0
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		th, oerr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if oerr != nil {
			return fmt.Errorf("open thread %d: %w", entry.ThreadID, oerr)
		}
		_, rerr := windows.ResumeThread(th)
		_ = windows.CloseHandle(th)
		if rerr != nil {
			return fmt.Errorf("resume thread %d: %w", entry.ThreadID, rerr)
		}
		resumed++
	}
	if resumed == 0 {
		return fmt.Errorf("no thread found to resume for pid %d", pid)
	}
	return nil
}
