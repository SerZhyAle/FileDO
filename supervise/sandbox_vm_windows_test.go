//go:build windows

package supervise

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"filedo/sandbox"
)

const vmMockEnv = "SUPERVISE_TEST_VM_MOCK"

func init() {
	spec := os.Getenv(vmMockEnv)
	if spec == "" {
		return
	}
	vmCheckAvailableFn = func() error { return nil }
	vmRunnerFn = func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
		switch {
		case spec == "ok":
			if opts.Stdout != nil {
				_, _ = io.WriteString(opts.Stdout, "vm-detached-ok\n")
			}
			return sandbox.VMResult{VMID: "vm-detached-1", ExitCode: 0, DurationMs: 5}, nil
		case strings.HasPrefix(spec, "hang|"):
			marker := strings.TrimPrefix(spec, "hang|")
			if opts.Stdout != nil {
				_, _ = io.WriteString(opts.Stdout, "vm-ready\n")
			}
			<-ctx.Done()
			if marker != "" {
				_ = os.WriteFile(marker, []byte("discarded"), 0o600)
			}
			return sandbox.VMResult{VMID: "vm-detached-hang", ExitCode: -1}, ctx.Err()
		default:
			return sandbox.VMResult{ExitCode: -1}, fmt.Errorf("unknown %s value %q", vmMockEnv, spec)
		}
	}
}

func installVMMock(
	t *testing.T,
	checkFn func() error,
	runFn func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error),
) {
	t.Helper()
	savedCheck := vmCheckAvailableFn
	savedRun := vmRunnerFn
	t.Cleanup(func() {
		vmCheckAvailableFn = savedCheck
		vmRunnerFn = savedRun
	})
	if checkFn != nil {
		vmCheckAvailableFn = checkFn
	}
	if runFn != nil {
		vmRunnerFn = runFn
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestRunVMSandboxFeatureOffRefusal(t *testing.T) {
	testStore(t)
	var calls atomic.Int32
	installVMMock(t,
		func() error {
			return fmt.Errorf("%w: feature disabled in test", sandbox.ErrTierUnavailable)
		},
		func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
			calls.Add(1)
			return sandbox.VMResult{VMID: "should-not-run", ExitCode: 0}, nil
		},
	)

	dir := t.TempDir()
	existingLog := filepath.Join(dir, "existing.log")
	existingErr := filepath.Join(dir, "existing.err")
	const origLog = "original-stdout\n"
	const origErr = "original-stderr\n"
	if err := os.WriteFile(existingLog, []byte(origLog), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingErr, []byte(origErr), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Run(context.Background(), Config{
		Program:    "cmd.exe",
		LogPath:    existingLog,
		ErrLogPath: existingErr,
		Sandbox:    sandbox.Config{Tier: sandbox.TierVM},
	})
	if !errors.Is(err, ErrDidNotStart) || !errors.Is(err, ErrSandboxUnavailable) || !errors.Is(err, sandbox.ErrTierUnavailable) {
		t.Fatalf("err = %v, want wrapped ErrDidNotStart + ErrSandboxUnavailable", err)
	}
	if res.Status != StatusDidNotStart || res.ExitCode != -1 || res.SandboxTier != "vm" || !res.SandboxDenied {
		t.Fatalf("res = %+v", res)
	}
	if calls.Load() != 0 {
		t.Fatalf("runner called %d times, want 0", calls.Load())
	}
	if got, rerr := os.ReadFile(existingLog); rerr != nil || string(got) != origLog {
		t.Fatalf("existingLog corrupted: %q, %v", got, rerr)
	}
	if got, rerr := os.ReadFile(existingErr); rerr != nil || string(got) != origErr {
		t.Fatalf("existingErr corrupted: %q, %v", got, rerr)
	}

	absentLog := filepath.Join(dir, "absent.log")
	if _, err := Run(context.Background(), Config{
		Program: "cmd.exe",
		LogPath: absentLog,
		Sandbox: sandbox.Config{Tier: sandbox.TierVM},
	}); !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("absent log err = %v", err)
	}
	if exists(absentLog) {
		t.Fatalf("absentLog should not be created on refusal: %s", absentLog)
	}

	// StartDetached also refuses before spawning or creating records/logs.
	t.Setenv(sandbox.EnvVMDisable, "1")
	installVMMock(t, sandbox.CheckVMAvailable, nil)
	if _, err := StartDetached(Config{
		Program: "cmd.exe",
		LogPath: existingLog,
		Sandbox: sandbox.Config{Tier: sandbox.TierVM},
	}); !errors.Is(err, ErrDidNotStart) || !errors.Is(err, ErrSandboxUnavailable) {
		t.Fatalf("StartDetached vm-off err = %v", err)
	}
	if recs, rerr := ListRuns(); rerr != nil || len(recs) != 0 {
		t.Fatalf("ListRuns after vm-off refusal = (%+v, %v)", recs, rerr)
	}
	if got, rerr := os.ReadFile(existingLog); rerr != nil || string(got) != origLog {
		t.Fatalf("existingLog modified after StartDetached refusal: %q, %v", got, rerr)
	}
}

func TestRunVMSandboxConfigAndKeepDescendantsRefusal(t *testing.T) {
	testStore(t)
	var calls atomic.Int32
	installVMMock(t,
		func() error { return nil },
		func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
			calls.Add(1)
			return sandbox.VMResult{VMID: "should-not-run", ExitCode: 0}, nil
		},
	)

	// KeepDescendants is rejected even when VM is available and even when VM is disabled.
	for _, disable := range []string{"", "1"} {
		t.Run("keep-descendants-disable-"+disable, func(t *testing.T) {
			t.Setenv(sandbox.EnvVMDisable, disable)
			if disable == "1" {
				installVMMock(t, sandbox.CheckVMAvailable, nil)
			} else {
				installVMMock(t, func() error { return nil }, nil)
			}
			logPath := filepath.Join(t.TempDir(), "no-log.txt")
			res, err := Run(context.Background(), Config{
				Program:         "cmd.exe",
				LogPath:         logPath,
				KeepDescendants: true,
				Sandbox:         sandbox.Config{Tier: sandbox.TierVM},
			})
			if !errors.Is(err, ErrDidNotStart) || !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("err = %v, want ErrDidNotStart + ErrInvalidConfig", err)
			}
			if res.Status != StatusDidNotStart || !res.SandboxDenied || res.SandboxTier != "vm" {
				t.Fatalf("res = %+v", res)
			}
			if exists(logPath) {
				t.Fatalf("log created on KeepDescendants refusal")
			}
		})
	}

	if _, err := StartDetached(Config{
		Program:         "cmd.exe",
		KeepDescendants: true,
		Sandbox:         sandbox.Config{Tier: sandbox.TierVM},
	}); !errors.Is(err, ErrDidNotStart) || !errors.Is(err, sandbox.ErrInvalidConfig) {
		t.Fatalf("StartDetached KeepDescendants err = %v", err)
	}

	// Invalid VM configs and stdin fail closed with ErrInvalidConfig.
	installVMMock(t, func() error { return nil }, nil)
	cases := []struct {
		name string
		cfg  Config
	}{
		{name: "max-processes", cfg: Config{Program: "cmd.exe", Sandbox: sandbox.Config{Tier: sandbox.TierVM, MaxProcesses: 2}}},
		{name: "cpu-rate", cfg: Config{Program: "cmd.exe", Sandbox: sandbox.Config{Tier: sandbox.TierVM, CPURatePercent: 50}}},
		{name: "mem-too-small", cfg: Config{Program: "cmd.exe", Sandbox: sandbox.Config{Tier: sandbox.TierVM, MaxMemoryBytes: 512 << 20}}},
		{name: "stdin-data", cfg: Config{Program: "cmd.exe", StdinData: []byte("abc"), Sandbox: sandbox.Config{Tier: sandbox.TierVM}}},
		{name: "stdin-path", cfg: Config{Program: "cmd.exe", StdinPath: filepath.Join(t.TempDir(), "in.txt"), Sandbox: sandbox.Config{Tier: sandbox.TierVM}}},
		{name: "empty-program", cfg: Config{Program: "  ", Sandbox: sandbox.Config{Tier: sandbox.TierVM}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tc.cfg.LogPath = filepath.Join(t.TempDir(), "refused.log")
			res, err := Run(context.Background(), tc.cfg)
			if !errors.Is(err, ErrDidNotStart) || !errors.Is(err, sandbox.ErrInvalidConfig) {
				t.Fatalf("%s err = %v, want ErrDidNotStart + ErrInvalidConfig", tc.name, err)
			}
			if res.Status != StatusDidNotStart || !res.SandboxDenied || res.SandboxTier != "vm" {
				t.Fatalf("%s res = %+v", tc.name, res)
			}
			if exists(tc.cfg.LogPath) {
				t.Fatalf("%s unexpectedly created log file", tc.name)
			}
		})
	}
	if calls.Load() != 0 {
		t.Fatalf("runner called %d times on refused configs, want 0", calls.Load())
	}
}

func TestRunVMSandboxHappyPathLogsEchoTailAndErrors(t *testing.T) {
	t.Run("split-logs-echo-tail-errors-and-truncation", func(t *testing.T) {
		var gotCfg sandbox.Config
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				gotCfg = cfg
				_, _ = io.WriteString(opts.Stdout, "line-1\nline-2\nCUSTOM_HIT one\nline-4\n")
				_, _ = io.WriteString(opts.Stderr, "err-line-1\nCUSTOM_HIT two\n")
				return sandbox.VMResult{VMID: "vm-1", ExitCode: 0, DurationMs: 42}, nil
			},
		)

		dir := t.TempDir()
		logPath := filepath.Join(dir, "out.log")
		errLogPath := filepath.Join(dir, "err.log")
		var echoOut, echoErr syncBuffer

		rawRO := filepath.Join(dir, "ro")
		res, err := Run(context.Background(), Config{
			Program:       "tool.exe",
			LogPath:       logPath,
			ErrLogPath:    errLogPath,
			MaxLogBytes:   20,
			TailLines:     2,
			MaxErrorLines: 1,
			ErrorPatterns: []string{"CUSTOM_HIT"},
			EchoStdout:    &echoOut,
			EchoStderr:    &echoErr,
			Sandbox: sandbox.Config{
				Tier:          sandbox.TierVM,
				ReadOnlyPaths: []string{rawRO, rawRO},
			},
		})
		if err != nil {
			t.Fatalf("Run: %v", err)
		}
		if res.Status != StatusPassed || res.ExitCode != 0 || res.SandboxTier != "vm" || res.SandboxDenied || res.SandboxNote != "" {
			t.Fatalf("res = %+v", res)
		}
		if !res.LogTruncated {
			t.Fatalf("expected LogTruncated=true: %+v", res)
		}
		if len(gotCfg.ReadOnlyPaths) != 1 || gotCfg.Tier != sandbox.TierVM {
			t.Fatalf("expected canonicalized deduped ReadOnlyPaths passed to runner, got %+v", gotCfg)
		}
		if res.LogPath != logPath || res.ErrLogPath != errLogPath {
			t.Fatalf("log paths mismatch: %+v", res)
		}
		if len(res.Tail) != 2 {
			t.Fatalf("Tail = %q, want 2 lines", res.Tail)
		}
		allowedTail := map[string]bool{
			"line-1":         true,
			"line-2":         true,
			"CUSTOM_HIT one": true,
			"line-4":         true,
			"err-line-1":     true,
			"CUSTOM_HIT two": true,
		}
		for _, line := range res.Tail {
			if !allowedTail[line] {
				t.Fatalf("unexpected tail line %q in %q", line, res.Tail)
			}
		}
		if res.ErrorCount != 2 || len(res.Errors) != 1 {
			t.Fatalf("Errors = %+v (ErrorCount=%d)", res.Errors, res.ErrorCount)
		}
		if !strings.Contains(echoOut.String(), "line-4") || !strings.Contains(echoErr.String(), "CUSTOM_HIT two") {
			t.Fatalf("echo out=%q err=%q", echoOut.String(), echoErr.String())
		}
		if outData, _ := os.ReadFile(logPath); len(outData) != 20 {
			t.Fatalf("out log len = %d, want 20", len(outData))
		}
		if errData, _ := os.ReadFile(errLogPath); len(errData) != 20 {
			t.Fatalf("err log len = %d, want 20", len(errData))
		}
	})

	t.Run("combined-log-and-shared-echo", func(t *testing.T) {
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				_, _ = io.WriteString(opts.Stdout, "stdout-part\n")
				_, _ = io.WriteString(opts.Stderr, "stderr-part\n")
				return sandbox.VMResult{VMID: "vm-2", ExitCode: 0}, nil
			},
		)
		logPath := filepath.Join(t.TempDir(), "combined.log")
		var shared syncBuffer
		res, err := Run(context.Background(), Config{
			Program:    "tool.exe",
			LogPath:    logPath,
			EchoStdout: &shared,
			EchoStderr: &shared,
			Sandbox:    sandbox.Config{Tier: sandbox.TierVM},
		})
		if err != nil || res.Status != StatusPassed || res.SandboxTier != "vm" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if data, _ := os.ReadFile(logPath); !strings.Contains(string(data), "stdout-part") || !strings.Contains(string(data), "stderr-part") {
			t.Fatalf("combined log missing streams: %q", string(data))
		}
		if !strings.Contains(shared.String(), "stdout-part") || !strings.Contains(shared.String(), "stderr-part") {
			t.Fatalf("shared echo missing streams: %q", shared.String())
		}
	})
}

func TestRunVMSandboxNonZeroExitAndHints(t *testing.T) {
	t.Run("network-off-cli-hint", func(t *testing.T) {
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				_, _ = io.WriteString(opts.Stderr, "dial tcp example.com:443: no such host\n")
				return sandbox.VMResult{VMID: "vm-net", ExitCode: 7}, nil
			},
		)
		res, err := Run(context.Background(), Config{
			Program:     "curl.exe",
			LogPath:     filepath.Join(t.TempDir(), "net.log"),
			Sandbox:     sandbox.Config{Tier: sandbox.TierVM, AllowNetwork: false},
			SandboxHint: SandboxHintCLI,
		})
		if err != nil || res.Status != StatusFailed || res.ExitCode != 7 || !res.SandboxDenied || res.SandboxTier != "vm" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if !strings.Contains(res.SandboxNote, "sandbox (vm)") || !strings.Contains(res.SandboxNote, "--sandbox-net") {
			t.Fatalf("unexpected note: %q", res.SandboxNote)
		}
	})

	t.Run("access-denied-mcp-hint", func(t *testing.T) {
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				_, _ = io.WriteString(opts.Stderr, "Access is denied.\n")
				return sandbox.VMResult{VMID: "vm-acl", ExitCode: 5}, nil
			},
		)
		res, err := Run(context.Background(), Config{
			Program:     "tool.exe",
			LogPath:     filepath.Join(t.TempDir(), "acl.log"),
			Sandbox:     sandbox.Config{Tier: sandbox.TierVM},
			SandboxHint: SandboxHintMCPScript,
		})
		if err != nil || res.Status != StatusFailed || res.ExitCode != 5 || !res.SandboxDenied {
			t.Fatalf("res=%+v err=%v", res, err)
		}
		if !strings.Contains(res.SandboxNote, "sandbox (vm)") || !strings.Contains(res.SandboxNote, "SandboxReadOnly") || !strings.Contains(res.SandboxNote, "SandboxReadWrite") {
			t.Fatalf("unexpected note: %q", res.SandboxNote)
		}
	})

	t.Run("ordinary-failure-not-denied", func(t *testing.T) {
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				_, _ = io.WriteString(opts.Stdout, "bad argument\n")
				return sandbox.VMResult{VMID: "vm-ord", ExitCode: 2}, nil
			},
		)
		res, err := Run(context.Background(), Config{
			Program: "tool.exe",
			LogPath: filepath.Join(t.TempDir(), "ord.log"),
			Sandbox: sandbox.Config{Tier: sandbox.TierVM},
		})
		if err != nil || res.Status != StatusFailed || res.ExitCode != 2 || res.SandboxDenied || res.SandboxNote != "" || res.SandboxTier != "vm" {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("pre-start-runner-error-did-not-start", func(t *testing.T) {
		boom := errors.New("wsb start exploded")
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				return sandbox.VMResult{ExitCode: -1}, boom
			},
		)
		res, err := Run(context.Background(), Config{
			Program: "tool.exe",
			LogPath: filepath.Join(t.TempDir(), "pre.log"),
			Sandbox: sandbox.Config{Tier: sandbox.TierVM},
		})
		if !errors.Is(err, ErrDidNotStart) || res.Status != StatusDidNotStart || res.ExitCode != -1 || !res.SandboxDenied || !strings.Contains(res.SandboxNote, "sandbox (vm)") {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})

	t.Run("post-start-runner-error-failed", func(t *testing.T) {
		boom := errors.New("wsb exec disconnected")
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				return sandbox.VMResult{VMID: "vm-started", ExitCode: -1}, boom
			},
		)
		res, err := Run(context.Background(), Config{
			Program: "tool.exe",
			LogPath: filepath.Join(t.TempDir(), "post.log"),
			Sandbox: sandbox.Config{Tier: sandbox.TierVM},
		})
		if err == nil || errors.Is(err, ErrDidNotStart) || res.Status != StatusFailed || !res.SandboxDenied || !strings.Contains(res.SandboxNote, "sandbox (vm)") {
			t.Fatalf("res=%+v err=%v", res, err)
		}
	})
}

func TestRunVMSandboxTimeoutSilenceCancelAndStopFile(t *testing.T) {
	t.Run("timeout-discards-vm", func(t *testing.T) {
		var discarded atomic.Bool
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				<-ctx.Done()
				discarded.Store(true)
				return sandbox.VMResult{VMID: "vm-to", ExitCode: -1}, ctx.Err()
			},
		)
		res, err := Run(context.Background(), Config{
			Program: "sleep.exe",
			LogPath: filepath.Join(t.TempDir(), "to.log"),
			Timeout: 80 * time.Millisecond,
			Sandbox: sandbox.Config{Tier: sandbox.TierVM},
		})
		if err != nil || res.Status != StatusTimedOut || res.SandboxTier != "vm" || !discarded.Load() {
			t.Fatalf("res=%+v err=%v discarded=%v", res, err, discarded.Load())
		}
	})

	t.Run("silence-timeout-fed-by-stream", func(t *testing.T) {
		var discarded atomic.Bool
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				for i := 0; i < 4; i++ {
					time.Sleep(40 * time.Millisecond)
					_, _ = fmt.Fprintf(opts.Stdout, "beat-%d\n", i)
				}
				<-ctx.Done()
				discarded.Store(true)
				return sandbox.VMResult{VMID: "vm-sil", ExitCode: -1}, ctx.Err()
			},
		)
		start := time.Now()
		res, err := Run(context.Background(), Config{
			Program:        "chatty.exe",
			LogPath:        filepath.Join(t.TempDir(), "sil.log"),
			SilenceTimeout: 110 * time.Millisecond,
			Sandbox:        sandbox.Config{Tier: sandbox.TierVM},
		})
		elapsed := time.Since(start)
		if err != nil || res.Status != StatusWentSilent || res.SandboxTier != "vm" || !discarded.Load() {
			t.Fatalf("res=%+v err=%v discarded=%v", res, err, discarded.Load())
		}
		if elapsed < 220*time.Millisecond {
			t.Fatalf("silence fired too early (%v); streamed beats did not reset timer", elapsed)
		}
	})

	t.Run("context-cancel-discards-vm", func(t *testing.T) {
		var discarded atomic.Bool
		ready := make(chan struct{})
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				close(ready)
				<-ctx.Done()
				discarded.Store(true)
				return sandbox.VMResult{VMID: "vm-cancel", ExitCode: -1}, ctx.Err()
			},
		)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		var res Result
		var runErr error
		go func() {
			defer close(done)
			res, runErr = Run(ctx, Config{
				Program: "hang.exe",
				LogPath: filepath.Join(t.TempDir(), "cancel.log"),
				Sandbox: sandbox.Config{Tier: sandbox.TierVM},
			})
		}()
		<-ready
		cancel()
		<-done
		if runErr != nil || res.Status != StatusCancelled || res.SandboxTier != "vm" || !discarded.Load() {
			t.Fatalf("res=%+v err=%v discarded=%v", res, runErr, discarded.Load())
		}
	})

	t.Run("stop-file-graceful-exit", func(t *testing.T) {
		stopPath := filepath.Join(t.TempDir(), "child.stop")
		ready := make(chan struct{})
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				close(ready)
				for {
					if exists(stopPath) {
						_, _ = io.WriteString(opts.Stdout, "graceful-exit\n")
						return sandbox.VMResult{VMID: "vm-grace", ExitCode: 16}, nil
					}
					select {
					case <-ctx.Done():
						return sandbox.VMResult{VMID: "vm-grace", ExitCode: -1}, ctx.Err()
					case <-time.After(10 * time.Millisecond):
					}
				}
			},
		)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		var res Result
		var runErr error
		go func() {
			defer close(done)
			res, runErr = Run(ctx, Config{
				Program:      "grace.exe",
				LogPath:      filepath.Join(t.TempDir(), "grace.log"),
				StopFilePath: stopPath,
				StopGrace:    2 * time.Second,
				Sandbox:      sandbox.Config{Tier: sandbox.TierVM},
			})
		}()
		<-ready
		cancel()
		<-done
		if runErr != nil || res.Status != StatusCancelled || res.ExitCode != 16 || res.SandboxTier != "vm" {
			t.Fatalf("res=%+v err=%v", res, runErr)
		}
	})

	t.Run("stop-file-grace-expiry-discards-vm", func(t *testing.T) {
		stopPath := filepath.Join(t.TempDir(), "child.stop")
		ready := make(chan struct{})
		var discarded atomic.Bool
		installVMMock(t,
			func() error { return nil },
			func(ctx context.Context, cfg sandbox.Config, opts sandbox.VMRunOptions) (sandbox.VMResult, error) {
				close(ready)
				<-ctx.Done()
				discarded.Store(true)
				return sandbox.VMResult{VMID: "vm-expire", ExitCode: -1}, ctx.Err()
			},
		)
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		var res Result
		var runErr error
		go func() {
			defer close(done)
			res, runErr = Run(ctx, Config{
				Program:      "ignore-stop.exe",
				LogPath:      filepath.Join(t.TempDir(), "expire.log"),
				StopFilePath: stopPath,
				StopGrace:    80 * time.Millisecond,
				Sandbox:      sandbox.Config{Tier: sandbox.TierVM},
			})
		}()
		<-ready
		cancel()
		<-done
		if runErr != nil || res.Status != StatusCancelled || !exists(stopPath) || !discarded.Load() {
			t.Fatalf("res=%+v err=%v stopExists=%v discarded=%v", res, runErr, exists(stopPath), discarded.Load())
		}
	})
}

func TestDetachedVMSandboxRunAndCancel(t *testing.T) {
	dir := testStore(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// 1. Detached happy path.
	t.Setenv(vmMockEnv, "ok")
	installVMMock(t, func() error { return nil }, nil)
	started, err := StartDetached(Config{
		Program: "tool.exe",
		Sandbox: sandbox.Config{Tier: sandbox.TierVM},
	})
	if err != nil {
		t.Fatalf("StartDetached vm ok: %v", err)
	}
	waited, err := WaitRun(ctx, started.ID)
	if err != nil || waited.Status != StatusPassed || waited.Result == nil || waited.Result.SandboxTier != "vm" || waited.Result.ExitCode != 0 {
		t.Fatalf("WaitRun vm ok: %+v, err=%v", waited, err)
	}
	if data, rerr := os.ReadFile(waited.Config.LogPath); rerr != nil || !strings.Contains(string(data), "vm-detached-ok") {
		t.Fatalf("detached vm log = %q, err=%v", string(data), rerr)
	}

	// 2. Detached cancel discards VM and removes .stop file.
	marker := filepath.Join(t.TempDir(), "discarded.marker")
	t.Setenv(vmMockEnv, "hang|"+marker)
	installVMMock(t, func() error { return nil }, nil)
	hung, err := StartDetached(Config{
		Program: "hang.exe",
		Sandbox: sandbox.Config{Tier: sandbox.TierVM},
	})
	if err != nil {
		t.Fatalf("StartDetached vm hang: %v", err)
	}
	for {
		if data, _ := os.ReadFile(hung.Config.LogPath); strings.Contains(string(data), "vm-ready") {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("detached vm hang did not write vm-ready")
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancelled, err := CancelRun(ctx, hung.ID)
	if err != nil || cancelled.Status != StatusCancelled || cancelled.Result == nil || cancelled.Result.SandboxTier != "vm" {
		t.Fatalf("CancelRun vm: %+v, err=%v", cancelled, err)
	}
	if !exists(marker) {
		t.Fatalf("detached cancel did not discard VM (missing %s)", marker)
	}
	if exists(runFile(dir, hung.ID, ".stop")) {
		t.Fatalf("detached cancel left .stop file behind")
	}
}
