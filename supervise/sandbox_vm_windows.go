//go:build windows

package supervise

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"filedo/sandbox"
)

// Package-level hooks allow fast deterministic unit tests without booting a real Windows Sandbox VM.
var (
	vmCheckAvailableFn = sandbox.CheckVMAvailable
	vmRunnerFn         = sandbox.RunVM
)

func checkVMAvailable() error {
	fn := vmCheckAvailableFn
	if fn == nil {
		fn = sandbox.CheckVMAvailable
	}
	if err := fn(); err != nil {
		if !errors.Is(err, ErrSandboxUnavailable) {
			return fmt.Errorf("%w: %w", ErrSandboxUnavailable, err)
		}
		return err
	}
	return nil
}

type vmStreamWriter struct {
	started  time.Time
	lastByte *atomic.Int64
	sink     *collector
	echo     *liveEcho
}

func (w *vmStreamWriter) Write(p []byte) (int, error) {
	if len(p) > 0 {
		w.lastByte.Store(int64(time.Since(w.started)))
		_, _ = w.sink.Write(p)
		w.echo.enqueue(p)
	}
	return len(p), nil
}

type vmOutcome struct {
	vmRes sandbox.VMResult
	err   error
}

func runVMSandbox(ctx context.Context, cfg Config, normSandbox sandbox.Config, custom []*regexp.Regexp) (Result, error) {
	res := Result{
		Status:      StatusDidNotStart,
		ExitCode:    -1,
		Tail:        []string{},
		Errors:      []ErrorLine{},
		LogPath:     cfg.LogPath,
		ErrLogPath:  cfg.ErrLogPath,
		SandboxTier: string(sandbox.TierVM),
	}

	if strings.TrimSpace(cfg.Program) == "" {
		err := fmt.Errorf("%w: program path must not be empty", sandbox.ErrInvalidConfig)
		applySandboxRefusal(&res, cfg.Sandbox, normSandbox, err)
		return res, notStarted(err)
	}

	logFile, err := os.Create(cfg.LogPath)
	if err != nil {
		return res, fmt.Errorf("create log: %w", err)
	}
	defer logFile.Close()

	var errLog *os.File
	if cfg.ErrLogPath != "" {
		if errLog, err = os.Create(cfg.ErrLogPath); err != nil {
			return res, fmt.Errorf("create error log: %w", err)
		}
		defer errLog.Close()
	}

	sink := newCollector(logFile, cfg.MaxLogBytes, cfg.TailLines, cfg.MaxErrorLines, custom)
	errSink := sink
	sinks := []*collector{sink}
	if errLog != nil {
		errSink = sink.split(errLog)
		sinks = append(sinks, errSink)
	}

	var outEcho, errEcho *liveEcho
	var uniqueEchoes []*liveEcho
	if cfg.EchoStdout != nil {
		outEcho = newLiveEcho(cfg.EchoStdout)
		uniqueEchoes = append(uniqueEchoes, outEcho)
	}
	if errLog != nil {
		switch {
		case cfg.EchoStderr == nil:
			errEcho = nil
		case sameEchoWriter(cfg.EchoStdout, cfg.EchoStderr):
			errEcho = outEcho
		default:
			errEcho = newLiveEcho(cfg.EchoStderr)
			uniqueEchoes = append(uniqueEchoes, errEcho)
		}
	} else {
		errEcho = outEcho
	}

	for _, s := range sinks {
		s.startAsync()
	}
	var finishOnce sync.Once
	finishSinks := func() {
		finishOnce.Do(func() {
			for _, s := range sinks {
				s.finish()
				res.LogTruncated = res.LogTruncated || s.truncated
			}
		})
	}
	var closeEchoOnce sync.Once
	closeEchoes := func() {
		closeEchoOnce.Do(func() {
			for _, e := range uniqueEchoes {
				e.close(echoFlushGrace)
			}
		})
	}
	defer closeEchoes()
	defer finishSinks()

	started := time.Now()
	var lastByte atomic.Int64
	stdoutWriter := &vmStreamWriter{started: started, lastByte: &lastByte, sink: sink, echo: outEcho}
	stderrWriter := &vmStreamWriter{started: started, lastByte: &lastByte, sink: errSink, echo: errEcho}

	runner := vmRunnerFn
	if runner == nil {
		runner = sandbox.RunVM
	}
	vmCtx, cancelVM := context.WithCancel(context.Background())
	defer cancelVM()

	vmDone := make(chan vmOutcome, 1)
	go func() {
		vmRes, rerr := runner(vmCtx, normSandbox, sandbox.VMRunOptions{
			Program: cfg.Program,
			Args:    cfg.Args,
			Dir:     cfg.Dir,
			Env:     cfg.Env,
			Stdout:  stdoutWriter,
			Stderr:  stderrWriter,
		})
		vmDone <- vmOutcome{vmRes: vmRes, err: rerr}
	}()

	var (
		stopped Status
		outcome vmOutcome
	)
	ticker := time.NewTicker(pollEvery)
	defer ticker.Stop()

watch:
	for {
		select {
		case outcome = <-vmDone:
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
					case outcome = <-vmDone:
						timer.Stop()
						break watch
					case <-timer.C:
					}
				}
			}
			cancelVM()
			outcome = <-vmDone
			break watch
		}
	}

	res.DurationMs = time.Since(started).Milliseconds()
	finishSinks()
	closeEchoes()
	res.Tail = sink.tailLines()
	res.Errors = append(res.Errors, sink.errorsHit...)
	res.ErrorCount = sink.errCount

	switch {
	case stopped != "":
		res.Status = stopped
		res.ExitCode = outcome.vmRes.ExitCode
		if outcome.vmRes.CleanupErr != nil {
			return res, fmt.Errorf("sandbox teardown: %w", outcome.vmRes.CleanupErr)
		}
		if outcome.err != nil && !errors.Is(outcome.err, context.Canceled) && !errors.Is(outcome.err, context.DeadlineExceeded) {
			return res, fmt.Errorf("vm sandbox: %w", outcome.err)
		}
	case outcome.err != nil:
		if errors.Is(outcome.err, sandbox.ErrTierUnavailable) ||
			errors.Is(outcome.err, sandbox.ErrInvalidConfig) ||
			strings.TrimSpace(outcome.vmRes.VMID) == "" {
			res.Status = StatusDidNotStart
			res.ExitCode = -1
			applySandboxRefusal(&res, cfg.Sandbox, normSandbox, outcome.err)
			return res, notStarted(outcome.err)
		}
		res.Status = StatusFailed
		res.ExitCode = outcome.vmRes.ExitCode
		applySandboxRefusal(&res, cfg.Sandbox, normSandbox, outcome.err)
		return res, fmt.Errorf("vm sandbox: %w", outcome.err)
	default:
		res.ExitCode = outcome.vmRes.ExitCode
		if res.ExitCode == 0 {
			res.Status = StatusPassed
		} else {
			res.Status = StatusFailed
		}
		annotateSandboxOutcome(&res, normSandbox, cfg.SandboxHint)
		if outcome.vmRes.CleanupErr != nil {
			return res, fmt.Errorf("sandbox teardown: %w", outcome.vmRes.CleanupErr)
		}
	}

	for _, s := range sinks {
		if s.logErr != nil && !errors.Is(s.logErr, io.ErrClosedPipe) {
			return res, fmt.Errorf("write log: %w", s.logErr)
		}
	}
	return res, nil
}
