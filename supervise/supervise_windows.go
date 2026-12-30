//go:build windows

package supervise

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/sandbox"
)

// Status is how a supervised run ended.
type Status string

const (
	StatusPassed      Status = "passed"
	StatusFailed      Status = "failed"
	StatusTimedOut    Status = "timed-out"
	StatusWentSilent  Status = "went-silent"
	StatusCancelled   Status = "cancelled"
	StatusDidNotStart Status = "did-not-start"
)

// ErrDidNotStart marks a program that never ran: it was not found, or Windows refused to create it. A refusal for
// lack of rights also matches fs.ErrPermission.
var ErrDidNotStart = errors.New("did not start")

// MaxStdinBytes caps the size of standard input piped via StdinData or StdinPath.
const MaxStdinBytes int64 = 16 * 1024 * 1024

// ErrStdinTooLarge marks standard input exceeding MaxStdinBytes.
var ErrStdinTooLarge = errors.New("stdin exceeds maximum size")

// Config describes one supervised run. A zero limit means no limit; a zero size or count means the default.
type Config struct {
	Program string
	Args    []string
	Dir     string
	Env     []string `json:"-"` // nil: the caller's environment; never persisted
	LogPath string   // required; an existing file is replaced
	// StdinData, when non-empty, is piped to the child's standard input and closed for EOF; never persisted.
	StdinData []byte `json:"-"`
	// StdinPath, when set, is streamed to the child's standard input and closed for EOF.
	StdinPath string `json:",omitempty"`
	// ErrLogPath, when set, takes stderr, and LogPath then takes stdout alone; an existing file is replaced.
	ErrLogPath string `json:",omitempty"`
	// StopFilePath, when set, is written on cancellation before the job is terminated, giving the program up to
	// StopGrace (default 5s if zero) to exit on its own.
	StopFilePath string        `json:",omitempty"`
	StopGrace    time.Duration `json:",omitempty"`

	Timeout        time.Duration
	SilenceTimeout time.Duration

	MaxLogBytes   int64
	TailLines     int
	MaxErrorLines int
	ErrorPatterns []string // added to the built-in ones

	// KeepDescendants leaves what the program started running when the program ends by itself; a limit or a cancel
	// still ends the whole tree. Output those processes write after Run returns is lost.
	KeepDescendants bool `json:",omitempty"`

	// Sandbox configures optional Windows process isolation (light, strict, or vm).
	// Empty or TierNone preserves identical unsandboxed execution.
	Sandbox sandbox.Config `json:"sandbox,omitempty,omitzero"`
	// SandboxHint selects which parameter names appear in denial hints (API fields by default).
	SandboxHint SandboxHintStyle `json:"sandboxHint,omitempty"`

	// NoWindow keeps a console program from opening a window when the caller has no console of its own.
	NoWindow bool `json:"-"`

	// EchoStdout, when set, receives a live copy of stdout (or combined output when ErrLogPath is empty) on a
	// non-blocking background writer. A slow or failing writer never stalls the program or drops log bytes.
	EchoStdout io.Writer `json:"-"`
	// EchoStderr, when set alongside ErrLogPath, receives a live copy of stderr on a non-blocking background
	// writer. When it references the same writer as EchoStdout, both streams share one serialized echoer.
	EchoStderr io.Writer `json:"-"`
}

// Result is the short summary of a run.
type Result struct {
	Status            Status      `json:"status"`
	ExitCode          int         `json:"exitCode"`
	DurationMs        int64       `json:"durationMs"`
	CPUMs             int64       `json:"cpuMs"`
	PeakMemoryBytes   uint64      `json:"peakMemoryBytes"`
	Tail              []string    `json:"tail"`
	Errors            []ErrorLine `json:"errors"`
	ErrorCount        int         `json:"errorCount"`
	LogPath           string      `json:"logPath"`
	ErrLogPath        string      `json:"errLogPath,omitempty"`
	LogTruncated      bool        `json:"logTruncated"`
	KilledCount       int         `json:"killedCount"`
	KilledDescendants bool        `json:"killedDescendants"`
	SandboxTier       string      `json:"sandboxTier,omitempty"`
	SandboxDenied     bool        `json:"sandboxDenied,omitempty"`
	SandboxNote       string      `json:"sandboxNote,omitempty"`
}

const (
	pollEvery = 25 * time.Millisecond
	// drainGrace is how long the output may keep coming after the program itself ended, before whatever it left
	// behind is terminated.
	drainGrace       = 2 * time.Second
	defaultStopGrace = 5 * time.Second
	killWait         = 5 * time.Second

	// pipeBufferBytes overrides the 4 KiB Windows CreatePipe default so noisy child processes do not stall.
	pipeBufferBytes = 256 * 1024
	pumpReadBytes   = 64 * 1024

	jobBasicAccounting = 1
	jobBasicProcessIDs = 3
)

// Run starts the program in its own kill-on-close job object and returns when it and every process it started
// have ended, or, with KeepDescendants, when the program itself has ended. Cancelling ctx stops the tree.
//
// An error with Status did-not-start means nothing ran. An error with any other status means the run happened but
// its record is incomplete (the log could not be written). A non-zero exit code is not an error.
func Run(ctx context.Context, cfg Config) (Result, error) {
	res := Result{Status: StatusDidNotStart, ExitCode: -1, Tail: []string{}, Errors: []ErrorLine{}, LogPath: cfg.LogPath,
		ErrLogPath: cfg.ErrLogPath}

	custom, err := compilePatterns(cfg.ErrorPatterns)
	if err != nil {
		return res, err
	}
	normSandbox, sandboxActive, err := prepareSandboxConfig(cfg)
	if err != nil {
		applySandboxRefusal(&res, cfg.Sandbox, normSandbox, err)
		return res, notStarted(err)
	}
	if sandboxActive {
		res.SandboxTier = string(normSandbox.Tier)
	}
	if ctx.Err() != nil {
		res.Status = StatusCancelled
		return res, nil
	}
	if sandboxActive && normSandbox.Tier == sandbox.TierVM {
		return runVMSandbox(ctx, cfg, normSandbox, custom)
	}

	var stdinFile *os.File
	if len(cfg.StdinData) > 0 && cfg.StdinPath != "" {
		return res, notStarted(errors.New("both StdinData and StdinPath are set"))
	}
	if int64(len(cfg.StdinData)) > MaxStdinBytes {
		return res, notStarted(fmt.Errorf("%w: %d bytes (max %d)", ErrStdinTooLarge, len(cfg.StdinData), MaxStdinBytes))
	}
	if cfg.StdinPath != "" {
		f, serr := openSharedRead(cfg.StdinPath)
		if serr != nil {
			return res, notStarted(fmt.Errorf("open stdin: %w", serr))
		}
		info, serr := f.Stat()
		if serr != nil {
			_ = f.Close()
			return res, notStarted(fmt.Errorf("stat stdin: %w", serr))
		}
		if info.IsDir() {
			_ = f.Close()
			return res, notStarted(errors.New("stdin path is a directory"))
		}
		if info.Size() > MaxStdinBytes {
			_ = f.Close()
			return res, notStarted(fmt.Errorf("%w: %d bytes (max %d)", ErrStdinTooLarge, info.Size(), MaxStdinBytes))
		}
		stdinFile = f
	}
	stdinHandedOff := false
	defer func() {
		if !stdinHandedOff && stdinFile != nil {
			_ = stdinFile.Close()
		}
	}()

	var cmd *exec.Cmd
	if !sandboxActive {
		cmd = programCommand(cfg.Program, cfg.Args, cfg.Dir)
		if cmd.Err != nil {
			return res, notStarted(cmd.Err)
		}
		cmd.Dir = cfg.Dir
		cmd.Env = cfg.Env
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.CreationFlags = windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT

		if cfg.NoWindow {
			cmd.SysProcAttr.CreationFlags |= windows.CREATE_NO_WINDOW
		}
	}

	log, err := os.Create(cfg.LogPath)
	if err != nil {
		return res, fmt.Errorf("create log: %w", err)
	}
	defer log.Close()
	var errLog *os.File
	if cfg.ErrLogPath != "" {
		if errLog, err = os.Create(cfg.ErrLogPath); err != nil {
			return res, fmt.Errorf("create error log: %w", err)
		}
		defer errLog.Close()
	}

	var job windows.Handle
	if !sandboxActive {
		job, err = newKillJob()
		if err != nil {
			return res, notStarted(err)
		}
		defer windows.CloseHandle(job)
	}

	// left is set when the readers stay with kept processes: Close would wait until the last of them ends.
	left := false
	closeReader := func(f *os.File) {
		if !left {
			f.Close()
		}
	}
	var stdinR, stdinW *os.File
	if len(cfg.StdinData) > 0 || stdinFile != nil {
		stdinR, stdinW, err = newOutputPipe(pipeBufferBytes)
		if err != nil {
			return res, notStarted(err)
		}
		if cmd != nil {
			cmd.Stdin = stdinR
		}
	}
	defer func() {
		if !stdinHandedOff && stdinW != nil {
			_ = stdinW.Close()
		}
	}()

	r, w, err := newOutputPipe(pipeBufferBytes)
	if err != nil {
		if stdinR != nil {
			_ = stdinR.Close()
		}
		return res, notStarted(err)
	}
	defer closeReader(r)
	if cmd != nil {
		cmd.Stdout, cmd.Stderr = w, w
	}
	readers, writers := []*os.File{r}, []*os.File{w}
	var ew *os.File
	if errLog != nil {
		var er *os.File
		er, ew, err = newOutputPipe(pipeBufferBytes)
		if err != nil {
			w.Close()
			if stdinR != nil {
				_ = stdinR.Close()
			}
			return res, notStarted(err)
		}
		defer closeReader(er)
		if cmd != nil {
			cmd.Stderr = ew
		}
		readers, writers = append(readers, er), append(writers, ew)
	}

	var (
		sandboxInfo     *sandbox.LaunchInfo
		teardownErr     error
		teardownSandbox = func() {}
		rootPID         uint32
		started         time.Time
	)
	if sandboxActive {
		prog, progArgs, startedFile := sandboxLaunchProgram(cfg.Program, cfg.Args, cfg.Dir)
		launchSandbox := withStrictStartedFileGrant(normSandbox, startedFile)
		opts := sandbox.LaunchOptions{
			Program:  prog,
			Args:     progArgs,
			Dir:      cfg.Dir,
			Env:      cfg.Env,
			Stdout:   windows.Handle(w.Fd()),
			Stderr:   windows.Handle(w.Fd()),
			NoWindow: cfg.NoWindow,
		}
		if stdinR != nil {
			opts.Stdin = windows.Handle(stdinR.Fd())
		}
		if ew != nil {
			opts.Stderr = windows.Handle(ew.Fd())
		}
		sandboxInfo, err = sandbox.Launch(launchSandbox, opts)
		for _, f := range writers {
			f.Close()
		}
		if stdinR != nil {
			_ = stdinR.Close()
		}
		if err != nil {
			applySandboxRefusal(&res, cfg.Sandbox, normSandbox, err)
			return res, notStarted(err)
		}
		teardownSandbox = func() {
			if sandboxInfo != nil && sandboxInfo.Teardown != nil {
				if terr := sandboxInfo.Teardown(); terr != nil && teardownErr == nil {
					teardownErr = terr
				}
			}
		}
		defer teardownSandbox()
		job = sandboxInfo.JobHandle
		rootPID = uint32(sandboxInfo.PID)
		started = time.Now()
	} else {
		err = cmd.Start()
		for _, f := range writers {
			f.Close()
		}
		if stdinR != nil {
			_ = stdinR.Close()
		}
		if err != nil {
			return res, notStarted(err)
		}
		started = time.Now()
		rootPID = uint32(cmd.Process.Pid)
		if err := adopt(job, rootPID); err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return res, notStarted(err)
		}
	}

	var stdinDone chan struct{}
	var stdinStop atomic.Bool
	var stdinMu sync.Mutex
	stdinClosed := false
	if stdinW != nil {
		stdinHandedOff = true
		stdinDone = make(chan struct{})
		data := cfg.StdinData
		f := stdinFile
		wPipe := stdinW
		go func() {
			defer close(stdinDone)
			if f != nil {
				defer f.Close()
				buf := make([]byte, pumpReadBytes)
				remaining := MaxStdinBytes
				for remaining > 0 && !stdinStop.Load() {
					want := len(buf)
					if int64(want) > remaining {
						want = int(remaining)
					}
					n, rerr := f.Read(buf[:want])
					if n > 0 {
						remaining -= int64(n)
						if err := writeAllStdin(wPipe, buf[:n], &stdinStop); err != nil {
							break
						}
					}
					if rerr != nil {
						break
					}
				}
			} else {
				for len(data) > 0 && !stdinStop.Load() {
					n := min(len(data), pumpReadBytes)
					if err := writeAllStdin(wPipe, data[:n], &stdinStop); err != nil {
						break
					}
					data = data[n:]
				}
			}
			stdinMu.Lock()
			stdinClosed = true
			_ = wPipe.Close()
			stdinMu.Unlock()
		}()
	}

	sink := newCollector(log, cfg.MaxLogBytes, cfg.TailLines, cfg.MaxErrorLines, custom)
	sinks := []*collector{sink}
	if errLog != nil {
		sinks = append(sinks, sink.split(errLog))
	}
	var streamEchoes []*liveEcho
	var uniqueEchoes []*liveEcho
	if cfg.EchoStdout != nil {
		e := newLiveEcho(cfg.EchoStdout)
		streamEchoes = append(streamEchoes, e)
		uniqueEchoes = append(uniqueEchoes, e)
	} else {
		streamEchoes = append(streamEchoes, nil)
	}
	if errLog != nil {
		switch {
		case cfg.EchoStderr == nil:
			streamEchoes = append(streamEchoes, nil)
		case sameEchoWriter(cfg.EchoStdout, cfg.EchoStderr):
			streamEchoes = append(streamEchoes, streamEchoes[0])
		default:
			e := newLiveEcho(cfg.EchoStderr)
			streamEchoes = append(streamEchoes, e)
			uniqueEchoes = append(uniqueEchoes, e)
		}
	}
	for _, s := range sinks {
		s.startAsync()
		defer s.finish()
	}
	var lastByte atomic.Int64 // nanoseconds after started
	drained := make(chan struct{})
	var pumps sync.WaitGroup
	for i := range readers {
		pumps.Add(1)
		go func(r *os.File, sink *collector, echo *liveEcho) {
			defer pumps.Done()
			defer func() {
				if sink.isSealed() {
					r.Close() // the run returned without it
				}
			}()
			buf := make([]byte, pumpReadBytes)
			for {
				n, err := r.Read(buf)
				if n > 0 {
					lastByte.Store(int64(time.Since(started)))
					_, _ = sink.Write(buf[:n])
					echo.enqueue(buf[:n])
				}
				if err != nil {
					return
				}
			}
		}(readers[i], sinks[i], streamEchoes[i])
	}
	go func() {
		pumps.Wait()
		close(drained)
	}()
	exited := make(chan error, 1)
	sandboxExitCode := -1
	if sandboxActive {
		go func() {
			code, werr := waitSandboxedProcess(sandboxInfo.ProcessHandle)
			sandboxExitCode = code
			exited <- werr
		}()
	} else {
		go func() { exited <- cmd.Wait() }()
	}

	var stopped Status
	var waitErr error
	gracefulExit := false
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()
watch:
	for {
		select {
		case waitErr = <-exited:
			break watch
		case <-ctx.Done():
			stopped = StatusCancelled
		case <-ticker.C:
			switch {
			case cfg.Timeout > 0 && time.Since(started) >= cfg.Timeout:
				stopped = StatusTimedOut
			case cfg.SilenceTimeout > 0 && time.Since(started)-time.Duration(lastByte.Load()) >= cfg.SilenceTimeout:
				stopped = StatusWentSilent
			}
		}
		if stopped != "" {
			if stopped == StatusCancelled && cfg.StopFilePath != "" {
				if os.WriteFile(cfg.StopFilePath, nil, 0o600) == nil {
					grace := cfg.StopGrace
					if grace <= 0 {
						grace = defaultStopGrace
					}
					timer := time.NewTimer(grace)
					select {
					case waitErr = <-exited:
						timer.Stop()
						gracefulExit = true
						break watch
					case <-timer.C:
					}
				}
			}
			res.KilledCount, res.KilledDescendants = terminate(job, rootPID, true)
			waitErr = <-exited
			break watch
		}
	}
	res.DurationMs = time.Since(started).Milliseconds()

	keep := stopped == "" && cfg.KeepDescendants
	var keepErr error
	if stopped == "" {
		select {
		case <-drained:
		case <-time.After(drainGrace):
		case <-ctx.Done():
		}
		if stdinDone != nil {
			stdinStop.Store(true)
			if keep {
				stdinMu.Lock()
				if !stdinClosed {
					_ = windows.CancelIoEx(windows.Handle(stdinW.Fd()), nil)
				}
				stdinMu.Unlock()
			} else {
				select {
				case <-stdinDone:
				case <-time.After(drainGrace):
					stdinMu.Lock()
					if !stdinClosed {
						_ = windows.CancelIoEx(windows.Handle(stdinW.Fd()), nil)
					}
					stdinMu.Unlock()
				}
			}
			<-stdinDone
		}

		if keep {
			keepErr = releaseJob(job)
		} else {
			res.KilledCount, res.KilledDescendants = terminate(job, rootPID, false)
		}
	} else if gracefulExit {
		select {
		case <-drained:
		case <-time.After(drainGrace):
		}
		res.KilledCount, res.KilledDescendants = terminate(job, rootPID, false)
	}
	if stdinDone != nil {
		stdinStop.Store(true)
		if keep {
			stdinMu.Lock()
			if !stdinClosed {
				_ = windows.CancelIoEx(windows.Handle(stdinW.Fd()), nil)
			}
			stdinMu.Unlock()
		} else {
			select {
			case <-stdinDone:
			case <-time.After(drainGrace):
				stdinMu.Lock()
				if !stdinClosed {
					_ = windows.CancelIoEx(windows.Handle(stdinW.Fd()), nil)
				}
				stdinMu.Unlock()
			}
		}
		<-stdinDone
	}

	if keep {
		select {
		case <-drained:
		default:
			left = true
			for _, e := range uniqueEchoes {
				e.seal()
			}
			for _, s := range sinks {
				s.seal()
			}
		}
	} else {
		select {
		case <-drained:
		case <-time.After(killWait):
			for _, f := range readers {
				f.Close()
			}
			<-drained
		}
	}
	for _, s := range sinks {
		s.finish()
		res.LogTruncated = res.LogTruncated || s.truncated
	}
	for _, e := range uniqueEchoes {
		e.close(echoFlushGrace)
	}

	if sandboxActive {
		if waitErr == nil {
			res.ExitCode = sandboxExitCode
		}
	} else if cmd.ProcessState != nil {
		res.ExitCode = cmd.ProcessState.ExitCode()
	}
	switch {
	case stopped != "":
		res.Status = stopped
	case res.ExitCode == 0:
		res.Status = StatusPassed
	default:
		res.Status = StatusFailed
	}
	res.CPUMs, res.PeakMemoryBytes = usage(job)
	res.Tail = sink.tailLines()
	res.Errors = append(res.Errors, sink.errorsHit...)
	res.ErrorCount = sink.errCount
	if sandboxActive {
		annotateSandboxOutcome(&res, normSandbox, cfg.SandboxHint)
		teardownSandbox()
	}

	var exitErr *exec.ExitError
	if waitErr != nil && !errors.As(waitErr, &exitErr) {
		return res, fmt.Errorf("wait for program: %w", waitErr)
	}
	if keepErr != nil {
		return res, fmt.Errorf("leave the started processes running: %w", keepErr)
	}
	if teardownErr != nil {
		return res, fmt.Errorf("sandbox teardown: %w", teardownErr)
	}
	for _, s := range sinks {
		if s.logErr != nil && !errors.Is(s.logErr, io.ErrClosedPipe) {
			return res, fmt.Errorf("write log: %w", s.logErr)
		}
	}
	return res, nil
}

func writeAllStdin(w *os.File, p []byte, stop *atomic.Bool) error {
	for len(p) > 0 && !stop.Load() {
		n, err := w.Write(p)
		if err != nil {
			return err
		}
		p = p[n:]
	}
	return nil
}

func notStarted(err error) error {
	if errors.Is(err, fs.ErrPermission) ||
		errors.Is(err, ErrStdinTooLarge) ||
		errors.Is(err, sandbox.ErrTierUnavailable) ||
		errors.Is(err, sandbox.ErrInvalidConfig) {
		return fmt.Errorf("%w: %w", ErrDidNotStart, err)
	}
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("%w: %w: %w", ErrDidNotStart, fs.ErrPermission, err)
	}
	return fmt.Errorf("%w: %v", ErrDidNotStart, err)
}

// newOutputPipe creates an anonymous pipe with an explicit OS buffer size so high-volume child output
// does not stall on the 4 KiB Windows default. Both ends start non-inheritable; os/exec duplicates the
// write handle into the child when starting it.
func newOutputPipe(size uint32) (*os.File, *os.File, error) {
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, size); err != nil {
		return nil, nil, err
	}
	return os.NewFile(uintptr(r), "|0"), os.NewFile(uintptr(w), "|1"), nil
}

func newKillJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("create job object: %w", err)
	}
	if err := setJobLimits(job, windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE); err != nil {
		windows.CloseHandle(job)
		return 0, fmt.Errorf("limit job object: %w", err)
	}
	return job, nil
}

// releaseJob lifts kill-on-close, so closing the handle leaves the processes of the job running.
func releaseJob(job windows.Handle) error {
	return setJobLimits(job, 0)
}

func setJobLimits(job windows.Handle, flags uint32) error {
	info := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	info.BasicLimitInformation.LimitFlags = flags
	_, err := windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	return err
}

// adopt puts the suspended process into the job and only then lets it run, so nothing it starts can be outside.
func adopt(job windows.Handle, pid uint32) error {
	process, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return fmt.Errorf("open process: %w", err)
	}
	defer windows.CloseHandle(process)
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		return fmt.Errorf("join job object: %w", err)
	}
	return resume(pid)
}

// resume wakes the only thread of a process created suspended; os/exec does not hand its handle out.
func resume(pid uint32) error {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return fmt.Errorf("list threads: %w", err)
	}
	defer windows.CloseHandle(snapshot)

	entry := windows.ThreadEntry32{}
	entry.Size = uint32(unsafe.Sizeof(entry))
	resumed := 0
	for err = windows.Thread32First(snapshot, &entry); err == nil; err = windows.Thread32Next(snapshot, &entry) {
		if entry.OwnerProcessID != pid {
			continue
		}
		thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
		if err != nil {
			return fmt.Errorf("open thread: %w", err)
		}
		_, err = windows.ResumeThread(thread)
		windows.CloseHandle(thread)
		if err != nil {
			return fmt.Errorf("resume thread: %w", err)
		}
		resumed++
	}
	if resumed == 0 {
		return errors.New("no thread to resume")
	}
	return nil
}

// jobProcesses lists the processes alive in the job.
func jobProcesses(job windows.Handle) []uint32 {
	// Two DWORD counters, then the ids. 4096 ids is far above any real tree; a longer list comes back cut.
	const header = 8
	buf := make([]byte, header+4096*int(unsafe.Sizeof(uintptr(0))))
	err := windows.QueryInformationJobObject(job, jobBasicProcessIDs,
		uintptr(unsafe.Pointer(&buf[0])), uint32(len(buf)), nil)
	if err != nil && !errors.Is(err, windows.ERROR_MORE_DATA) {
		return nil
	}
	count := *(*uint32)(unsafe.Pointer(&buf[4]))
	ids := unsafe.Slice((*uintptr)(unsafe.Pointer(&buf[header])), count)
	out := make([]uint32, len(ids))
	for i, id := range ids {
		out[i] = uint32(id)
	}
	return out
}

// terminate ends the whole tree and waits until the job is empty. It reports how many processes were alive, and
// whether any of them was not the program itself. rootRuns false means the program has already exited.
func terminate(job windows.Handle, root uint32, rootRuns bool) (int, bool) {
	count, descendants := 0, false
	for _, id := range jobProcesses(job) {
		if id == root {
			if rootRuns {
				count++
			}
			continue
		}
		count++
		descendants = true
	}
	_ = windows.TerminateJobObject(job, 1)
	for deadline := time.Now().Add(killWait); len(jobProcesses(job)) > 0 && time.Now().Before(deadline); {
		time.Sleep(10 * time.Millisecond)
	}
	return count, descendants
}

// usage returns the CPU time (user + kernel) of every process the job ever held and its peak committed memory.
func usage(job windows.Handle) (cpuMs int64, peak uint64) {
	var accounting struct {
		TotalUserTime, TotalKernelTime                                    int64 // 100 ns units
		ThisPeriodTotalUserTime, ThisPeriodTotalKernelTime                int64
		TotalPageFaultCount, TotalProcesses, ActiveProcesses, TotalKilled uint32
	}
	if windows.QueryInformationJobObject(job, jobBasicAccounting,
		uintptr(unsafe.Pointer(&accounting)), uint32(unsafe.Sizeof(accounting)), nil) == nil {
		cpuMs = (accounting.TotalUserTime + accounting.TotalKernelTime) / 10_000
	}
	var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	if windows.QueryInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits)), nil) == nil {
		peak = uint64(limits.PeakJobMemoryUsed)
	}
	return cpuMs, peak
}
