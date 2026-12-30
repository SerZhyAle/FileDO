//go:build windows

package sandbox

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

const (
	wsbStartTimeout   = 2 * time.Minute
	wsbShareTimeout   = 30 * time.Second
	wsbStopTimeout    = 30 * time.Second
	wsbListTimeout    = 15 * time.Second
	wsbExecCancelWait = 2 * time.Second

	wsbErrNotFoundHRESULT = uint32(0x8000100D) // -2147479539
	wsbErrWin32NotFound   = uint32(0x80070490)
	wsbErrHCSNotFound     = uint32(0x8037010D)
)

var (
	errVMAlreadyStopped = errors.New("windows sandbox already stopped")

	defaultWSBClient  wsbClient = &cliWSBClient{}
	vmLogPollInterval           = 25 * time.Millisecond
)

// VMRunOptions describes a single command execution inside a disposable
// Windows Sandbox VM.
type VMRunOptions struct {
	ID      string
	Program string
	Args    []string
	Dir     string
	Env     []string
	Stdout  io.Writer
	Stderr  io.Writer
}

// VMResult summarizes the outcome of a disposable Windows Sandbox run.
type VMResult struct {
	VMID       string          `json:"vmId,omitempty"`
	ExitCode   int             `json:"exitCode"`
	DurationMs int64           `json:"durationMs"`
	Collected  VMCollectResult `json:"collected"`
	CleanupErr error           `json:"-"`
}

type wsbClient interface {
	Start(ctx context.Context, configXML string) (string, error)
	Share(ctx context.Context, vmID string, share VMShare) error
	Exec(ctx context.Context, vmID, command, workDir string) (int, error)
	Stop(ctx context.Context, vmID string) error
	List(ctx context.Context) ([]string, error)
}

type wsbCmdError struct {
	op       string
	exitCode int
	stdout   string
	stderr   string
	cause    error
}

func (e *wsbCmdError) Error() string {
	detail := strings.TrimSpace(e.stderr)
	if detail == "" {
		detail = strings.TrimSpace(e.stdout)
	}
	if detail != "" {
		return fmt.Sprintf("wsb %s (exit %d): %s", e.op, e.exitCode, detail)
	}
	if e.cause != nil {
		return fmt.Sprintf("wsb %s (exit %d): %v", e.op, e.exitCode, e.cause)
	}
	return fmt.Sprintf("wsb %s failed with exit code %d", e.op, e.exitCode)
}

func (e *wsbCmdError) Unwrap() error {
	return e.cause
}

type cliWSBClient struct{}

func (c *cliWSBClient) runWSBCommand(ctx context.Context, op string, args ...string) (stdout, stderr []byte, exitCode int, err error) {
	wsbPath, rerr := ResolveWSBPath()
	if rerr != nil {
		return nil, nil, -1, rerr
	}
	cmd := exec.CommandContext(ctx, wsbPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.CREATE_NO_WINDOW,
	}
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	runErr := cmd.Run()
	stdout = outBuf.Bytes()
	stderr = errBuf.Bytes()
	if runErr != nil {
		exitCode = -1
		var exitErr *exec.ExitError
		if errors.As(runErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		}
		return stdout, stderr, exitCode, &wsbCmdError{
			op:       op,
			exitCode: exitCode,
			stdout:   string(stdout),
			stderr:   string(stderr),
			cause:    runErr,
		}
	}
	return stdout, stderr, 0, nil
}

func (c *cliWSBClient) Start(ctx context.Context, configXML string) (string, error) {
	startCtx, cancel := context.WithTimeout(ctx, wsbStartTimeout)
	defer cancel()

	args := []string{"start", "--raw"}
	if compact := compactWSBConfigXML(configXML); compact != "" {
		args = append(args, "--config", compact)
	}
	stdout, _, _, err := c.runWSBCommand(startCtx, "start", args...)
	if err != nil {
		return "", err
	}
	return parseWSBStartID(stdout)
}

func (c *cliWSBClient) Share(ctx context.Context, vmID string, share VMShare) error {
	shareCtx, cancel := context.WithTimeout(ctx, wsbShareTimeout)
	defer cancel()

	args := []string{
		"share",
		"--id", vmID,
		"-f", share.HostPath,
		"-s", share.GuestPath,
	}
	if share.ReadWrite {
		args = append(args, "-w")
	}
	_, _, _, err := c.runWSBCommand(shareCtx, "share", args...)
	return err
}

func (c *cliWSBClient) Exec(ctx context.Context, vmID, command, workDir string) (int, error) {
	args := []string{
		"exec",
		"--id", vmID,
		"-r", "System",
		"-c", command,
	}
	if strings.TrimSpace(workDir) != "" {
		args = append(args, "-d", workDir)
	}
	_, _, exitCode, err := c.runWSBCommand(ctx, "exec", args...)
	return exitCode, err
}

func (c *cliWSBClient) Stop(ctx context.Context, vmID string) error {
	if strings.TrimSpace(vmID) == "" {
		return nil
	}
	stopCtx, cancel := context.WithTimeout(ctx, wsbStopTimeout)
	defer cancel()

	_, _, _, err := c.runWSBCommand(stopCtx, "stop", "stop", "--id", vmID, "--raw")
	if err == nil {
		return nil
	}
	if isWSBAlreadyStoppedError(err) {
		return nil
	}
	if ctx.Err() == nil {
		if ids, listErr := c.List(ctx); listErr == nil {
			found := false
			for _, id := range ids {
				if strings.EqualFold(strings.TrimSpace(id), strings.TrimSpace(vmID)) {
					found = true
					break
				}
			}
			if !found {
				return nil
			}
		}
	}
	return err
}

func (c *cliWSBClient) List(ctx context.Context) ([]string, error) {
	listCtx, cancel := context.WithTimeout(ctx, wsbListTimeout)
	defer cancel()

	stdout, _, _, err := c.runWSBCommand(listCtx, "list", "list", "--raw")
	if err != nil {
		return nil, err
	}
	return parseWSBListIDs(stdout)
}

func compactWSBConfigXML(raw string) string {
	lines := strings.Split(raw, "\n")
	var b strings.Builder
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			b.WriteString(trimmed)
		}
	}
	return b.String()
}

func parseWSBStartID(raw []byte) (string, error) {
	text := string(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	start := strings.IndexByte(text, '{')
	end := strings.LastIndexByte(text, '}')
	if start < 0 || end <= start {
		return "", fmt.Errorf("wsb start returned invalid JSON: %q", strings.TrimSpace(text))
	}
	var payload struct {
		ID        string `json:"Id"`
		SandboxID string `json:"SandboxId"`
	}
	if err := json.Unmarshal([]byte(text[start:end+1]), &payload); err != nil {
		return "", fmt.Errorf("parse wsb start JSON: %w", err)
	}
	id := strings.TrimSpace(payload.ID)
	if id == "" {
		id = strings.TrimSpace(payload.SandboxID)
	}
	if id == "" {
		return "", fmt.Errorf("wsb start JSON missing Id: %q", strings.TrimSpace(text[start:end+1]))
	}
	return id, nil
}

func parseWSBListIDs(raw []byte) ([]string, error) {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF}))
	if len(trimmed) == 0 {
		return nil, nil
	}

	var objStart = bytes.IndexByte(trimmed, '{')
	var arrStart = bytes.IndexByte(trimmed, '[')
	if objStart >= 0 && (arrStart < 0 || objStart < arrStart) {
		end := bytes.LastIndexByte(trimmed, '}')
		if end <= objStart {
			return nil, fmt.Errorf("wsb list returned invalid JSON: %q", string(trimmed))
		}
		var payload struct {
			WindowsSandboxEnvironments []json.RawMessage `json:"WindowsSandboxEnvironments"`
		}
		if err := json.Unmarshal(trimmed[objStart:end+1], &payload); err != nil {
			return nil, fmt.Errorf("parse wsb list JSON: %w", err)
		}
		return extractWSBIDs(payload.WindowsSandboxEnvironments)
	}

	if arrStart >= 0 {
		end := bytes.LastIndexByte(trimmed, ']')
		if end <= arrStart {
			return nil, fmt.Errorf("wsb list returned invalid JSON array: %q", string(trimmed))
		}
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed[arrStart:end+1], &items); err != nil {
			return nil, fmt.Errorf("parse wsb list JSON array: %w", err)
		}
		return extractWSBIDs(items)
	}

	return nil, fmt.Errorf("wsb list returned unexpected output: %q", string(trimmed))
}

func extractWSBIDs(items []json.RawMessage) ([]string, error) {
	out := make([]string, 0, len(items))
	for _, item := range items {
		t := bytes.TrimSpace(item)
		if len(t) == 0 {
			continue
		}
		if t[0] == '"' {
			var id string
			if err := json.Unmarshal(t, &id); err != nil {
				return nil, fmt.Errorf("parse wsb list string id: %w", err)
			}
			if id = strings.TrimSpace(id); id != "" {
				out = append(out, id)
			}
			continue
		}
		var env struct {
			ID        string `json:"Id"`
			SandboxID string `json:"SandboxId"`
		}
		if err := json.Unmarshal(t, &env); err != nil {
			return nil, fmt.Errorf("parse wsb list entry: %w", err)
		}
		id := strings.TrimSpace(env.ID)
		if id == "" {
			id = strings.TrimSpace(env.SandboxID)
		}
		if id != "" {
			out = append(out, id)
		}
	}
	return out, nil
}

func isWSBAlreadyStoppedError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errVMAlreadyStopped) {
		return true
	}
	var cmdErr *wsbCmdError
	if errors.As(err, &cmdErr) {
		switch uint32(cmdErr.exitCode) {
		case wsbErrNotFoundHRESULT, wsbErrWin32NotFound, wsbErrHCSNotFound:
			return true
		}
	}
	lower := strings.ToLower(err.Error())
	for _, needle := range []string{
		"not found",
		"already stopped",
		"not running",
		"does not exist",
		"не найден",
		"nicht gefunden",
		"introuvable",
		"не знайдено",
		"0x8000100d",
		"8000100d",
		"0x8037010d",
		"8037010d",
	} {
		if strings.Contains(lower, needle) {
			return true
		}
	}
	return false
}

func stopVMByDefaultClient(vmID string) error {
	if strings.TrimSpace(vmID) == "" || defaultWSBClient == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), wsbStopTimeout)
	defer cancel()
	err := defaultWSBClient.Stop(ctx, vmID)
	if isWSBAlreadyStoppedError(err) {
		return nil
	}
	return err
}

func openSharedReadOnly(path string) (*os.File, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(
		p,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_ATTRIBUTE_NORMAL,
		0,
	)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

type logFileCursor struct {
	path   string
	offset int64
	dst    io.Writer
	buf    [8192]byte
}

func (c *logFileCursor) drain() error {
	if c.dst == nil || c.path == "" {
		return nil
	}
	f, err := openSharedReadOnly(c.path)
	if err != nil {
		if isNotFoundErr(err) {
			return nil
		}
		return err
	}
	defer f.Close()

	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Size() <= c.offset {
		return nil
	}
	if _, err := f.Seek(c.offset, io.SeekStart); err != nil {
		return err
	}
	for {
		n, rerr := f.Read(c.buf[:])
		if n > 0 {
			if _, werr := c.dst.Write(c.buf[:n]); werr != nil {
				c.offset += int64(n)
				return werr
			}
			c.offset += int64(n)
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				return nil
			}
			return rerr
		}
	}
}

func startVMLogTailer(stdoutPath string, stdout io.Writer, stderrPath string, stderr io.Writer) func() {
	if stdout == nil && stderr == nil {
		return func() {}
	}
	poll := vmLogPollInterval
	if poll <= 0 {
		poll = 25 * time.Millisecond
	}
	outCursor := &logFileCursor{path: stdoutPath, dst: stdout}
	errCursor := &logFileCursor{path: stderrPath, dst: stderr}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})

	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(poll)
		defer ticker.Stop()
		for {
			_ = outCursor.drain()
			_ = errCursor.drain()
			select {
			case <-stopCh:
				_ = outCursor.drain()
				_ = errCursor.drain()
				return
			case <-ticker.C:
			}
		}
	}()

	var once sync.Once
	return func() {
		once.Do(func() {
			close(stopCh)
			<-doneCh
		})
	}
}

func readVMExitCode(path string) (code int, exists bool, err error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if isNotFoundErr(err) {
			return 0, false, nil
		}
		return 0, false, err
	}
	trimmed := strings.TrimSpace(string(bytes.TrimPrefix(data, []byte{0xEF, 0xBB, 0xBF})))
	if trimmed == "" {
		return 0, false, fmt.Errorf("empty exit code file %q", path)
	}
	code, err = strconv.Atoi(trimmed)
	if err != nil {
		return 0, false, fmt.Errorf("parse exit code %q: %w", trimmed, err)
	}
	return code, true, nil
}

// RunVM validates availability and config, stages the command and workspace,
// executes it inside a disposable headless Windows Sandbox VM, streams output
// logs, collects declared result folders on normal exit, and unconditionally
// stops the VM and removes temporary artifacts.
func RunVM(ctx context.Context, cfg Config, opts VMRunOptions) (VMResult, error) {
	return runVMWithClient(ctx, cfg, opts, defaultWSBClient)
}

func runVMWithClient(ctx context.Context, cfg Config, opts VMRunOptions, client wsbClient) (res VMResult, retErr error) {
	res.ExitCode = -1
	if ctx == nil {
		ctx = context.Background()
	}

	if err := CheckVMAvailable(); err != nil {
		return res, err
	}
	norm, err := ValidateVMConfig(cfg)
	if err != nil {
		return res, err
	}
	if strings.TrimSpace(opts.Program) == "" {
		return res, fmt.Errorf("%w: program path must not be empty", ErrInvalidConfig)
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	if client == nil {
		return res, fmt.Errorf("%w: windows sandbox client is not configured", ErrTierUnavailable)
	}

	// Best-effort cleanup of orphaned VMs from dead supervisors.
	_, _ = SweepStale()

	id := opts.ID
	if id == "" {
		id, err = NewJournalID()
		if err != nil {
			return res, err
		}
	}
	if !isSafeJournalID(id) {
		return res, fmt.Errorf("%w: invalid vm run id %q", ErrInvalidConfig, id)
	}

	journalDir, err := JournalDir()
	if err != nil {
		return res, err
	}
	tempDir := filepath.Join(journalDir, tempDirPrefix+id)
	pid, createdAt, err := CurrentProcessIdentity()
	if err != nil {
		return res, err
	}
	journalEntry := JournalEntry{
		ID:             id,
		Tier:           TierVM,
		OwnerPID:       pid,
		OwnerCreatedAt: createdAt,
		TempDir:        tempDir,
		CreatedAt:      time.Now().UTC(),
	}
	if _, err := WriteJournal(journalEntry); err != nil {
		return res, fmt.Errorf("write vm sandbox journal: %w", err)
	}

	var (
		vmID        string
		vmStopOnce  sync.Once
		vmStopErr   error
		cleanupOnce sync.Once
	)
	stopVM := func() error {
		vmStopOnce.Do(func() {
			if strings.TrimSpace(vmID) == "" {
				return
			}
			stopCtx, cancel := context.WithTimeout(context.Background(), wsbStopTimeout)
			defer cancel()
			if serr := client.Stop(stopCtx, vmID); serr != nil && !isWSBAlreadyStoppedError(serr) {
				vmStopErr = serr
			}
		})
		return vmStopErr
	}
	defer cleanupOnce.Do(func() {
		var errs []error
		if serr := stopVM(); serr != nil {
			errs = append(errs, fmt.Errorf("stop vm %s: %w", vmID, serr))
		}
		if vmStopErr == nil {
			if _, serr := os.Lstat(tempDir); serr == nil {
				if rerr := removeAllReleased(tempDir); rerr != nil {
					errs = append(errs, fmt.Errorf("remove vm staging dir %s: %w", tempDir, rerr))
				}
			}
			if len(errs) == 0 {
				if rerr := RemoveJournal(id); rerr != nil {
					errs = append(errs, fmt.Errorf("remove vm journal %s: %w", id, rerr))
				}
			}
		}
		if len(errs) > 0 {
			res.CleanupErr = errors.Join(errs...)
		}
	})

	staged, err := StageVMRun(norm, VMStageOptions{
		ID:      id,
		Program: opts.Program,
		Args:    opts.Args,
		Dir:     opts.Dir,
		Env:     opts.Env,
	})
	if err != nil {
		return res, err
	}

	started := time.Now()
	startedID, err := client.Start(ctx, compactWSBConfigXML(staged.WSBConfigXML))
	if strings.TrimSpace(startedID) != "" {
		vmID = strings.TrimSpace(startedID)
		res.VMID = vmID
	}
	if err != nil {
		res.DurationMs = time.Since(started).Milliseconds()
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		return res, fmt.Errorf("start vm sandbox: %w", err)
	}
	if vmID == "" {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, errors.New("start vm sandbox: empty VM id returned")
	}
	if err := ctx.Err(); err != nil {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}

	journalEntry.VMID = vmID
	if _, err := WriteJournal(journalEntry); err != nil {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("update vm sandbox journal with vm id: %w", err)
	}

	for _, share := range staged.Shares {
		if err := ctx.Err(); err != nil {
			res.DurationMs = time.Since(started).Milliseconds()
			return res, err
		}
		if err := client.Share(ctx, vmID, share); err != nil {
			res.DurationMs = time.Since(started).Milliseconds()
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return res, fmt.Errorf("share %s -> %s: %w", share.HostPath, share.GuestPath, err)
		}
	}

	stopTailer := startVMLogTailer(staged.StdoutPath, opts.Stdout, staged.StderrPath, opts.Stderr)
	defer stopTailer()

	execCtx, cancelExec := context.WithCancel(ctx)
	defer cancelExec()

	type execOutcome struct {
		exitCode int
		err      error
	}
	execCh := make(chan execOutcome, 1)
	go func() {
		code, eerr := client.Exec(execCtx, vmID, staged.GuestCommand, staged.GuestDir)
		execCh <- execOutcome{exitCode: code, err: eerr}
	}()

	var out execOutcome
	select {
	case out = <-execCh:
	case <-ctx.Done():
		cancelExec()
		stopTailer()
		_ = stopVM()
		timer := time.NewTimer(wsbExecCancelWait)
		select {
		case <-execCh:
			timer.Stop()
		case <-timer.C:
		}
		res.DurationMs = time.Since(started).Milliseconds()
		return res, ctx.Err()
	}

	if err := ctx.Err(); err != nil {
		stopTailer()
		_ = stopVM()
		res.DurationMs = time.Since(started).Milliseconds()
		return res, err
	}

	stopTailer()

	code, hasExitFile, rerr := readVMExitCode(staged.ExitCodePath)
	if rerr != nil {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("read vm exit code: %w", rerr)
	}
	if hasExitFile {
		res.ExitCode = code
	} else if out.err != nil {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("wsb exec failed: %w", out.err)
	} else {
		res.ExitCode = out.exitCode
	}

	if stopErr := stopVM(); stopErr != nil {
		res.CleanupErr = stopErr
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("stop vm %s: %w", vmID, stopErr)
	}

	collected, cerr := CollectVMResults(staged)
	if cerr != nil {
		res.DurationMs = time.Since(started).Milliseconds()
		return res, fmt.Errorf("collect vm results: %w", cerr)
	}
	res.Collected = collected
	res.DurationMs = time.Since(started).Milliseconds()
	return res, nil
}
