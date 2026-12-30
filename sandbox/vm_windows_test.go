//go:build windows

package sandbox

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeWSBClient struct {
	mu sync.Mutex

	startFn func(ctx context.Context, configXML string) (string, error)
	shareFn func(ctx context.Context, vmID string, share VMShare) error
	execFn  func(ctx context.Context, vmID, command, workDir string) (int, error)
	stopFn  func(ctx context.Context, vmID string) error
	listFn  func(ctx context.Context) ([]string, error)

	calls       []string
	startXML    string
	shares      []VMShare
	execCommand string
	execWorkDir string
	stoppedIDs  []string
}

func (f *fakeWSBClient) record(name string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, name)
}

func (f *fakeWSBClient) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeWSBClient) Start(ctx context.Context, configXML string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "start")
	f.startXML = configXML
	fn := f.startFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, configXML)
	}
	return "fake-vm-id-1", nil
}

func (f *fakeWSBClient) Share(ctx context.Context, vmID string, share VMShare) error {
	f.mu.Lock()
	f.calls = append(f.calls, "share")
	f.shares = append(f.shares, share)
	fn := f.shareFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, vmID, share)
	}
	return nil
}

func (f *fakeWSBClient) Exec(ctx context.Context, vmID, command, workDir string) (int, error) {
	f.mu.Lock()
	f.calls = append(f.calls, "exec")
	f.execCommand = command
	f.execWorkDir = workDir
	fn := f.execFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, vmID, command, workDir)
	}
	return 0, nil
}

func (f *fakeWSBClient) Stop(ctx context.Context, vmID string) error {
	f.mu.Lock()
	f.calls = append(f.calls, "stop")
	f.stoppedIDs = append(f.stoppedIDs, vmID)
	fn := f.stopFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, vmID)
	}
	return nil
}

func (f *fakeWSBClient) List(ctx context.Context) ([]string, error) {
	f.record("list")
	f.mu.Lock()
	fn := f.listFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx)
	}
	return nil, nil
}

func setupVMTestEnv(t *testing.T, available bool, fake *fakeWSBClient) string {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv("FILEDO_STATE_DIR", stateDir)

	savedProbe := vmProbeOverride
	savedClient := defaultWSBClient
	savedPoll := vmLogPollInterval
	t.Cleanup(func() {
		vmProbeOverride = savedProbe
		defaultWSBClient = savedClient
		vmLogPollInterval = savedPoll
	})

	vmLogPollInterval = 5 * time.Millisecond
	if fake != nil {
		defaultWSBClient = fake
	}
	if available {
		vmProbeOverride = func() (VMProbeResult, error) {
			return VMProbeResult{Available: true, WSBPath: `C:\fake\wsb.exe`}, nil
		}
	} else {
		vmProbeOverride = func() (VMProbeResult, error) {
			return VMProbeResult{Available: false, Reason: "disabled by test"}, ErrTierUnavailable
		}
	}
	return stateDir
}

func assertNoSandboxLeftovers(t *testing.T) {
	t.Helper()
	journals, err := ListJournals()
	if err != nil {
		t.Fatalf("ListJournals: %v", err)
	}
	if len(journals) != 0 {
		t.Fatalf("expected zero journals, got %+v", journals)
	}
	jdir, err := JournalDir()
	if err != nil {
		t.Fatalf("JournalDir: %v", err)
	}
	entries, err := os.ReadDir(jdir)
	if err != nil {
		t.Fatalf("ReadDir %s: %v", jdir, err)
	}
	for _, e := range entries {
		if strings.HasPrefix(strings.ToLower(e.Name()), tempDirPrefix) {
			t.Fatalf("leftover staging temp dir %q found", e.Name())
		}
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

func TestRunVM_FeatureOffRefusal(t *testing.T) {
	t.Run("override unavailable", func(t *testing.T) {
		fake := &fakeWSBClient{}
		setupVMTestEnv(t, false, fake)

		_, err := RunVM(context.Background(), Config{Tier: TierVM}, VMRunOptions{
			ID:      "refuse-1",
			Program: "cmd.exe",
		})
		if !errors.Is(err, ErrTierUnavailable) {
			t.Fatalf("err = %v, want ErrTierUnavailable", err)
		}
		if fake.callCount() != 0 {
			t.Fatalf("expected zero wsb calls, got %v", fake.calls)
		}
		assertNoSandboxLeftovers(t)
	})

	t.Run("disabled by env", func(t *testing.T) {
		fake := &fakeWSBClient{}
		setupVMTestEnv(t, true, fake)
		vmProbeOverride = nil
		t.Setenv(EnvVMDisable, "1")

		_, err := RunVM(context.Background(), Config{Tier: TierVM}, VMRunOptions{
			ID:      "refuse-env",
			Program: "cmd.exe",
		})
		if !errors.Is(err, ErrTierUnavailable) {
			t.Fatalf("err = %v, want ErrTierUnavailable", err)
		}
		if fake.callCount() != 0 {
			t.Fatalf("expected zero wsb calls, got %v", fake.calls)
		}
		assertNoSandboxLeftovers(t)
	})

	t.Run("invalid config", func(t *testing.T) {
		fake := &fakeWSBClient{}
		setupVMTestEnv(t, true, fake)

		_, err := RunVM(context.Background(), Config{Tier: TierVM, MaxProcesses: 1}, VMRunOptions{
			ID:      "refuse-cfg",
			Program: "cmd.exe",
		})
		if !errors.Is(err, ErrInvalidConfig) {
			t.Fatalf("err = %v, want ErrInvalidConfig", err)
		}
		if fake.callCount() != 0 {
			t.Fatalf("expected zero wsb calls, got %v", fake.calls)
		}
		assertNoSandboxLeftovers(t)
	})
}

func TestRunVM_HappyPathStreamingAndCollection(t *testing.T) {
	fake := &fakeWSBClient{}
	setupVMTestEnv(t, true, fake)

	roDir := t.TempDir()
	rwDir := t.TempDir()
	outsideDir := t.TempDir()
	toolPath := filepath.Join(outsideDir, "tool.cmd")
	if err := os.WriteFile(toolPath, []byte("@echo off\r\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	const runID = "happy-1"
	const vmID = "vm-happy-1"
	var (
		journalBeforeStart bool
		journalHasVMOnExec bool
		sawLiveStdout      bool
		sawLiveStderr      bool
		stopBeforeCollect  bool
		stdoutBuf          syncBuffer
		stderrBuf          syncBuffer
	)

	fake.startFn = func(ctx context.Context, configXML string) (string, error) {
		entry, err := ReadJournal(runID)
		if err == nil && entry.ID == runID && entry.VMID == "" && entry.Tier == TierVM {
			journalBeforeStart = true
		}
		if strings.ContainsAny(configXML, "\r\n") {
			t.Errorf("expected compact single-line XML, got %q", configXML)
		}
		return vmID, nil
	}

	fake.shareFn = func(ctx context.Context, id string, share VMShare) error {
		if id != vmID {
			t.Errorf("share id = %q, want %q", id, vmID)
		}
		entry, err := ReadJournal(runID)
		if err != nil || entry.VMID != vmID {
			t.Errorf("expected journal VMID=%q before share, got %+v (err=%v)", vmID, entry, err)
		}
		return nil
	}

	fake.execFn = func(ctx context.Context, id, command, workDir string) (int, error) {
		entry, err := ReadJournal(runID)
		if err == nil && entry.VMID == vmID {
			journalHasVMOnExec = true
		}
		jdir, err := JournalDir()
		if err != nil {
			return -1, err
		}
		ctrlDir := filepath.Join(jdir, tempDirPrefix+runID, "ctrl")
		stdoutPath := filepath.Join(ctrlDir, VMCtrlStdout)
		stderrPath := filepath.Join(ctrlDir, VMCtrlStderr)
		if err := os.WriteFile(stdoutPath, []byte("chunk1\n"), 0o600); err != nil {
			return -1, err
		}
		if err := os.WriteFile(stderrPath, []byte("err1\n"), 0o600); err != nil {
			return -1, err
		}

		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			if strings.Contains(stdoutBuf.String(), "chunk1") {
				sawLiveStdout = true
			}
			if strings.Contains(stderrBuf.String(), "err1") {
				sawLiveStderr = true
			}
			if sawLiveStdout && sawLiveStderr {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Write trailing bytes and staged output before exiting.
		if err := os.WriteFile(stdoutPath, []byte("chunk1\ntrailing\n"), 0o600); err != nil {
			return -1, err
		}
		if err := os.WriteFile(stderrPath, []byte("err1\ntrailerr\n"), 0o600); err != nil {
			return -1, err
		}
		stageRW := filepath.Join(jdir, tempDirPrefix+runID, "rw-0")
		if err := os.WriteFile(filepath.Join(stageRW, "result.txt"), []byte("collected!"), 0o600); err != nil {
			return -1, err
		}
		if err := os.WriteFile(filepath.Join(ctrlDir, VMCtrlExitCode), []byte("0"), 0o600); err != nil {
			return -1, err
		}
		return 0, nil
	}

	fake.stopFn = func(ctx context.Context, id string) error {
		if _, err := os.Stat(filepath.Join(rwDir, "result.txt")); os.IsNotExist(err) {
			stopBeforeCollect = true
		}
		return nil
	}

	res, err := RunVM(context.Background(), Config{
		Tier:           TierVM,
		ReadOnlyPaths:  []string{roDir},
		ReadWritePaths: []string{rwDir},
	}, VMRunOptions{
		ID:      runID,
		Program: toolPath,
		Dir:     rwDir,
		Stdout:  &stdoutBuf,
		Stderr:  &stderrBuf,
	})
	if err != nil {
		t.Fatalf("RunVM: %v", err)
	}
	if !journalBeforeStart {
		t.Fatalf("expected journal to be written before wsb start")
	}
	if !journalHasVMOnExec {
		t.Fatalf("expected journal to contain VMID before wsb exec")
	}
	if !sawLiveStdout || !sawLiveStderr {
		t.Fatalf("expected live streaming during exec: sawLiveStdout=%v sawLiveStderr=%v", sawLiveStdout, sawLiveStderr)
	}
	if !stopBeforeCollect {
		t.Fatalf("expected VM to be stopped before result collection")
	}
	if res.VMID != vmID || res.ExitCode != 0 || res.CleanupErr != nil {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Collected.FilesCopied != 1 || res.Collected.BytesCopied != int64(len("collected!")) {
		t.Fatalf("unexpected collected counts: %+v", res.Collected)
	}
	if got := stdoutBuf.String(); got != "chunk1\ntrailing\n" {
		t.Fatalf("stdout = %q, want %q", got, "chunk1\ntrailing\n")
	}
	if got := stderrBuf.String(); got != "err1\ntrailerr\n" {
		t.Fatalf("stderr = %q, want %q", got, "err1\ntrailerr\n")
	}
	if data, err := os.ReadFile(filepath.Join(rwDir, "result.txt")); err != nil || string(data) != "collected!" {
		t.Fatalf("result.txt = %q (err=%v)", string(data), err)
	}

	// Verify ctrl (RW), ro (RO), rw-0 (RW), and bin (RO) shares were all mounted.
	shareGuest := make(map[string]bool)
	for _, s := range fake.shares {
		shareGuest[s.GuestPath] = s.ReadWrite
	}
	for guest, wantRW := range map[string]bool{
		VMGuestCtrlDir:                    true,
		filepath.Join(VMGuestRORoot, "0"): false,
		filepath.Join(VMGuestRWRoot, "0"): true,
		VMGuestBinDir:                     false,
	} {
		gotRW, ok := shareGuest[guest]
		if !ok || gotRW != wantRW {
			t.Fatalf("share %s: present=%v rw=%v, want present=true rw=%v (all=%+v)", guest, ok, gotRW, wantRW, fake.shares)
		}
	}

	if !slices.Equal(fake.stoppedIDs, []string{vmID}) {
		t.Fatalf("stoppedIDs = %v, want [%s]", fake.stoppedIDs, vmID)
	}
	assertNoSandboxLeftovers(t)
}

func TestRunVM_NonZeroExitCodePropagation(t *testing.T) {
	fake := &fakeWSBClient{}
	setupVMTestEnv(t, true, fake)

	rwDir := t.TempDir()
	const runID = "nonzero-1"
	var stderrBuf syncBuffer

	fake.execFn = func(ctx context.Context, vmID, command, workDir string) (int, error) {
		jdir, _ := JournalDir()
		ctrlDir := filepath.Join(jdir, tempDirPrefix+runID, "ctrl")
		_ = os.WriteFile(filepath.Join(ctrlDir, VMCtrlStderr), []byte("boom\n"), 0o600)
		_ = os.WriteFile(filepath.Join(ctrlDir, VMCtrlExitCode), []byte("7\r\n"), 0o600)
		stageRW := filepath.Join(jdir, tempDirPrefix+runID, "rw-0")
		_ = os.WriteFile(filepath.Join(stageRW, "diag.log"), []byte("details"), 0o600)
		return 7, &wsbCmdError{op: "exec", exitCode: 7, cause: errors.New("exit status 7")}
	}

	res, err := RunVM(context.Background(), Config{
		Tier:           TierVM,
		ReadWritePaths: []string{rwDir},
	}, VMRunOptions{
		ID:      runID,
		Program: "cmd.exe",
		Stderr:  &stderrBuf,
	})
	if err != nil {
		t.Fatalf("RunVM returned unexpected error for guest exit code 7: %v", err)
	}
	if res.ExitCode != 7 {
		t.Fatalf("ExitCode = %d, want 7", res.ExitCode)
	}
	if got := stderrBuf.String(); got != "boom\n" {
		t.Fatalf("stderr = %q, want %q", got, "boom\n")
	}
	if _, err := os.Stat(filepath.Join(rwDir, "diag.log")); err != nil {
		t.Fatalf("expected diag.log to be collected: %v", err)
	}
	if len(fake.stoppedIDs) != 1 {
		t.Fatalf("expected Stop to be called once, got %v", fake.stoppedIDs)
	}
	assertNoSandboxLeftovers(t)
}

func TestRunVM_CancelMidRunDiscardsVM(t *testing.T) {
	fake := &fakeWSBClient{}
	setupVMTestEnv(t, true, fake)

	rwDir := t.TempDir()
	const runID = "cancel-1"
	const vmID = "vm-cancel-1"
	startedCh := make(chan struct{})

	fake.startFn = func(ctx context.Context, configXML string) (string, error) {
		return vmID, nil
	}
	fake.execFn = func(ctx context.Context, id, command, workDir string) (int, error) {
		jdir, _ := JournalDir()
		ctrlDir := filepath.Join(jdir, tempDirPrefix+runID, "ctrl")
		stageRW := filepath.Join(jdir, tempDirPrefix+runID, "rw-0")
		_ = os.WriteFile(filepath.Join(ctrlDir, VMCtrlStdout), []byte("partial\n"), 0o600)
		_ = os.WriteFile(filepath.Join(stageRW, "uncommitted.txt"), []byte("must-not-land"), 0o600)
		close(startedCh)
		<-ctx.Done()
		return -1, ctx.Err()
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		<-startedCh
		cancel()
	}()

	var stdoutBuf syncBuffer
	res, err := RunVM(ctx, Config{
		Tier:           TierVM,
		ReadWritePaths: []string{rwDir},
	}, VMRunOptions{
		ID:      runID,
		Program: "cmd.exe",
		Stdout:  &stdoutBuf,
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
	if res.CleanupErr != nil {
		t.Fatalf("unexpected CleanupErr: %v", res.CleanupErr)
	}
	if !slices.Equal(fake.stoppedIDs, []string{vmID}) {
		t.Fatalf("stoppedIDs = %v, want [%s]", fake.stoppedIDs, vmID)
	}
	if _, err := os.Stat(filepath.Join(rwDir, "uncommitted.txt")); !os.IsNotExist(err) {
		t.Fatalf("uncommitted.txt must not be collected on cancel, err=%v", err)
	}
	assertNoSandboxLeftovers(t)
}

func TestRunVM_ShareAndExecFailureStillStopsAndCleansUp(t *testing.T) {
	t.Run("share_failure", func(t *testing.T) {
		fake := &fakeWSBClient{}
		setupVMTestEnv(t, true, fake)
		roDir := t.TempDir()
		shareCalls := 0
		fake.shareFn = func(ctx context.Context, vmID string, share VMShare) error {
			shareCalls++
			if shareCalls == 2 {
				return errors.New("share rejected")
			}
			return nil
		}

		_, err := RunVM(context.Background(), Config{
			Tier:          TierVM,
			ReadOnlyPaths: []string{roDir},
		}, VMRunOptions{
			ID:      "share-fail",
			Program: "cmd.exe",
		})
		if err == nil || !strings.Contains(err.Error(), "share rejected") {
			t.Fatalf("expected share failure, got: %v", err)
		}
		if slices.Contains(fake.calls, "exec") {
			t.Fatalf("exec must not be called after share failure")
		}
		if len(fake.stoppedIDs) != 1 {
			t.Fatalf("expected Stop on share failure, got %v", fake.stoppedIDs)
		}
		assertNoSandboxLeftovers(t)
	})

	t.Run("exec_infra_failure", func(t *testing.T) {
		fake := &fakeWSBClient{}
		setupVMTestEnv(t, true, fake)
		rwDir := t.TempDir()
		const runID = "exec-fail"

		fake.execFn = func(ctx context.Context, vmID, command, workDir string) (int, error) {
			jdir, _ := JournalDir()
			stageRW := filepath.Join(jdir, tempDirPrefix+runID, "rw-0")
			_ = os.WriteFile(filepath.Join(stageRW, "partial.txt"), []byte("nope"), 0o600)
			return -1, errors.New("transport lost")
		}

		_, err := RunVM(context.Background(), Config{
			Tier:           TierVM,
			ReadWritePaths: []string{rwDir},
		}, VMRunOptions{
			ID:      runID,
			Program: "cmd.exe",
		})
		if err == nil || !strings.Contains(err.Error(), "transport lost") {
			t.Fatalf("expected exec infra failure, got: %v", err)
		}
		if len(fake.stoppedIDs) != 1 {
			t.Fatalf("expected Stop on exec failure, got %v", fake.stoppedIDs)
		}
		if _, statErr := os.Stat(filepath.Join(rwDir, "partial.txt")); !os.IsNotExist(statErr) {
			t.Fatalf("partial.txt must not be collected after exec failure, err=%v", statErr)
		}
		assertNoSandboxLeftovers(t)
	})

	t.Run("stop_failure_keeps_journal", func(t *testing.T) {
		fake := &fakeWSBClient{}
		setupVMTestEnv(t, true, fake)
		const runID = "stop-fail"

		fake.stopFn = func(ctx context.Context, vmID string) error {
			return errors.New("hypervisor busy")
		}

		res, err := RunVM(context.Background(), Config{Tier: TierVM}, VMRunOptions{
			ID:      runID,
			Program: "cmd.exe",
		})
		if err == nil || !strings.Contains(err.Error(), "hypervisor busy") {
			t.Fatalf("expected stop error, got: %v", err)
		}
		if res.CleanupErr == nil {
			t.Fatalf("expected res.CleanupErr to be set on stop failure")
		}
		entry, rerr := ReadJournal(runID)
		if rerr != nil {
			t.Fatalf("expected journal to remain after stop failure: %v", rerr)
		}
		if _, serr := os.Stat(entry.TempDir); serr != nil {
			t.Fatalf("expected staging dir to remain after stop failure: %v", serr)
		}
	})
}

func TestSweepStale_DefaultStopVMStopsOrphanAndIgnoresAlreadyStopped(t *testing.T) {
	fake := &fakeWSBClient{}
	setupVMTestEnv(t, true, fake)

	jdir, err := JournalDir()
	if err != nil {
		t.Fatalf("JournalDir: %v", err)
	}
	deadTemp := filepath.Join(jdir, "tmp-orphan-1")
	goneTemp := filepath.Join(jdir, "tmp-gone-1")
	liveTemp := filepath.Join(jdir, "tmp-live-1")
	for _, d := range []string{deadTemp, goneTemp, liveTemp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	livePID, liveCreated, err := CurrentProcessIdentity()
	if err != nil {
		t.Fatal(err)
	}

	if _, err := WriteJournal(JournalEntry{
		ID:             "orphan-1",
		Tier:           TierVM,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		VMID:           "vm-orphan-1",
		TempDir:        deadTemp,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteJournal(JournalEntry{
		ID:             "gone-1",
		Tier:           TierVM,
		OwnerPID:       99999999,
		OwnerCreatedAt: 1,
		VMID:           "vm-gone-1",
		TempDir:        goneTemp,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteJournal(JournalEntry{
		ID:             "live-1",
		Tier:           TierVM,
		OwnerPID:       livePID,
		OwnerCreatedAt: liveCreated,
		VMID:           "vm-live-1",
		TempDir:        liveTemp,
	}); err != nil {
		t.Fatal(err)
	}

	fake.stopFn = func(ctx context.Context, vmID string) error {
		if vmID == "vm-gone-1" {
			return &wsbCmdError{
				op:       "stop",
				exitCode: -2147479539,
				stderr:   "Указанный ИД Windows Sandbox не найден.",
			}
		}
		return nil
	}

	report, err := SweepStale()
	if err != nil {
		t.Fatalf("SweepStale: %v (report=%+v)", err, report)
	}
	if report.Scanned != 3 || report.Swept != 2 || report.SkippedLive != 1 || report.StoppedVMs != 2 || report.RemovedTemps != 2 || report.RemovedRecords != 2 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if !slices.Contains(fake.stoppedIDs, "vm-orphan-1") || !slices.Contains(fake.stoppedIDs, "vm-gone-1") || slices.Contains(fake.stoppedIDs, "vm-live-1") {
		t.Fatalf("unexpected stoppedIDs: %v", fake.stoppedIDs)
	}
	if _, err := os.Stat(deadTemp); !os.IsNotExist(err) {
		t.Fatalf("deadTemp still exists: %v", err)
	}
	if _, err := os.Stat(goneTemp); !os.IsNotExist(err) {
		t.Fatalf("goneTemp still exists: %v", err)
	}
	if _, err := os.Stat(liveTemp); err != nil {
		t.Fatalf("liveTemp should remain: %v", err)
	}
	remaining, err := ListJournals()
	if err != nil || len(remaining) != 1 || remaining[0].ID != "live-1" {
		t.Fatalf("remaining journals = %+v (err=%v), want [live-1]", remaining, err)
	}
}

func TestWSBParsersAndHelpers(t *testing.T) {
	compact := compactWSBConfigXML("<Configuration>\r\n  <Networking>Disable</Networking>\r\n</Configuration>\r\n")
	if compact != "<Configuration><Networking>Disable</Networking></Configuration>" {
		t.Fatalf("compactWSBConfigXML = %q", compact)
	}

	id, err := parseWSBStartID([]byte("\xef\xbb\xbf{\r\n  \"Id\": \"abc-123\"\r\n}\r\n"))
	if err != nil || id != "abc-123" {
		t.Fatalf("parseWSBStartID = (%q, %v)", id, err)
	}
	id2, err := parseWSBStartID([]byte(`banner{"SandboxId":"xyz-789"}`))
	if err != nil || id2 != "xyz-789" {
		t.Fatalf("parseWSBStartID SandboxId = (%q, %v)", id2, err)
	}
	if _, err := parseWSBStartID([]byte("not json")); err == nil {
		t.Fatalf("expected error on invalid start JSON")
	}

	ids, err := parseWSBListIDs([]byte(`{"WindowsSandboxEnvironments":[{"Id":"id-1"},{"SandboxId":"id-2"},"id-3"]}`))
	if err != nil || !slices.Equal(ids, []string{"id-1", "id-2", "id-3"}) {
		t.Fatalf("parseWSBListIDs = (%v, %v)", ids, err)
	}
	empty, err := parseWSBListIDs([]byte(`{"WindowsSandboxEnvironments":[]}`))
	if err != nil || len(empty) != 0 {
		t.Fatalf("parseWSBListIDs empty = (%v, %v)", empty, err)
	}
	arr, err := parseWSBListIDs([]byte(`[{"Id":"a"},{"Id":"b"}]`))
	if err != nil || !slices.Equal(arr, []string{"a", "b"}) {
		t.Fatalf("parseWSBListIDs array = (%v, %v)", arr, err)
	}

	if !isWSBAlreadyStoppedError(errVMAlreadyStopped) {
		t.Fatalf("expected errVMAlreadyStopped to match")
	}
	if !isWSBAlreadyStoppedError(&wsbCmdError{op: "stop", exitCode: -2147479539}) {
		t.Fatalf("expected HRESULT 0x8000100D to match")
	}
	if !isWSBAlreadyStoppedError(&wsbCmdError{op: "stop", exitCode: 1, stderr: "sandbox does not exist"}) {
		t.Fatalf("expected English text to match")
	}
	if !isWSBAlreadyStoppedError(&wsbCmdError{op: "stop", exitCode: 1, stderr: "Указанный ИД Windows Sandbox не найден."}) {
		t.Fatalf("expected Russian text to match")
	}
	if isWSBAlreadyStoppedError(&wsbCmdError{op: "stop", exitCode: 1, stderr: "hypervisor busy"}) {
		t.Fatalf("unexpected match for unrelated error")
	}
}
