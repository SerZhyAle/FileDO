//go:build windows

package supervise

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// The test binary is its own child program.
const helperEnv = "SUPERVISE_TEST_HELPER"

func TestMain(m *testing.M) {
	// Started by StartDetached: this process is the supervisor of a recorded run.
	if len(os.Args) == 4 && os.Args[2] == InternalWord {
		id, err := strconv.Atoi(os.Args[3])
		if err == nil {
			err = Supervise(context.Background(), id)
		}
		if err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	switch os.Getenv(helperEnv) {
	case "":
		os.Exit(m.Run())
	case "fail":
		fmt.Println("starting")
		fmt.Fprintln(os.Stderr, "x.go:7: error: broken")
		fmt.Println("done")
		os.Exit(3)
	case "sleep":
		time.Sleep(30 * time.Second)
	case "hang":
		startGrandchild()
		time.Sleep(30 * time.Second)
	case "leave":
		startGrandchild()
	case "graceful":
		stopPath := ""
		if len(os.Args) > 1 {
			stopPath = os.Args[1]
		}
		fmt.Fprintln(os.Stderr, "ready")
		for {
			if stopPath != "" {
				if _, err := os.Stat(stopPath); err == nil {
					fmt.Fprintln(os.Stderr, "stderr-note")
					fmt.Println(`{"ok":true}`)
					os.Exit(16)
				}
			}
			time.Sleep(15 * time.Millisecond)
		}
	case "ignore-stop":
		fmt.Fprintln(os.Stderr, "ready")
		time.Sleep(30 * time.Second)
	case "burst":
		for i := 1; i <= 5000; i++ {
			if i == 2500 {
				fmt.Fprintln(os.Stderr, "worker.go:42: error: burst fault")
			}
			fmt.Printf("step %05d compiling package filedo/module_%03d.go\n", i, i%100)
		}
	case "live":
		fmt.Println("first")
		_ = os.Stdout.Sync()
		time.Sleep(600 * time.Millisecond)
		fmt.Println("second")
	case "echo-split":
		for i := 0; i < 40; i++ {
			fmt.Fprintf(os.Stdout, "out-%02d\n", i)
			fmt.Fprintf(os.Stderr, "err-%02d\n", i)
		}
	case "echo-fail":
		fmt.Println("part-1")
		_ = os.Stdout.Sync()
		time.Sleep(100 * time.Millisecond)
		fmt.Println("part-2")
		os.Exit(3)
	}
	os.Exit(0)
}

func startGrandchild() {
	c := exec.Command(os.Args[0])
	c.Env = append(os.Environ(), helperEnv+"=sleep")
	c.Stdout, c.Stderr = os.Stdout, os.Stderr
	if err := c.Start(); err != nil {
		panic(err)
	}
	fmt.Println("grandchild", c.Process.Pid)
}

func helper(t *testing.T, mode string) Config {
	return Config{
		Program: os.Args[0],
		Env:     append(os.Environ(), helperEnv+"="+mode),
		LogPath: filepath.Join(t.TempDir(), "run.log"),
	}
}

func assertGone(t *testing.T, tail []string) {
	t.Helper()
	for _, line := range tail {
		text, ok := strings.CutPrefix(line, "grandchild ")
		if !ok {
			continue
		}
		pid, err := strconv.Atoi(text)
		if err != nil {
			t.Fatal(err)
		}
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
		if err != nil {
			return
		}
		defer windows.CloseHandle(h)
		if s, _ := windows.WaitForSingleObject(h, 1000); s != windows.WAIT_OBJECT_0 {
			t.Errorf("grandchild %d survived", pid)
		}
		return
	}
	t.Errorf("no grandchild line in %q", tail)
}

func TestRunFailingCommand(t *testing.T) {
	cfg := helper(t, "fail")
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusFailed || res.ExitCode != 3 || res.KilledCount != 0 || res.PeakMemoryBytes == 0 {
		t.Fatalf("result = %+v", res)
	}
	if res.ErrorCount != 1 || res.Errors[0] != (ErrorLine{Line: 2, Text: "x.go:7: error: broken"}) {
		t.Fatalf("errors = %+v", res.Errors)
	}
	log, _ := os.ReadFile(cfg.LogPath)
	if got := strings.ReplaceAll(string(log), "\r", ""); got != "starting\nx.go:7: error: broken\ndone\n" {
		t.Fatalf("log = %q", got)
	}
}

func TestRunStopsTheWholeTree(t *testing.T) {
	for _, want := range []Status{StatusTimedOut, StatusWentSilent, StatusCancelled} {
		t.Run(string(want), func(t *testing.T) {
			cfg := helper(t, "hang")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			switch want {
			case StatusTimedOut:
				cfg.Timeout = 500 * time.Millisecond
			case StatusWentSilent:
				cfg.SilenceTimeout = 500 * time.Millisecond
			case StatusCancelled:
				time.AfterFunc(500*time.Millisecond, cancel)
			}
			res, err := Run(ctx, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if res.Status != want || res.KilledCount < 2 || !res.KilledDescendants {
				t.Fatalf("result = %+v", res)
			}
			assertGone(t, res.Tail)
		})
	}
}

func TestRunEndsWhatTheProgramLeftBehind(t *testing.T) {
	res, err := Run(context.Background(), helper(t, "leave"))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPassed || res.KilledCount != 1 || !res.KilledDescendants {
		t.Fatalf("result = %+v", res)
	}
	assertGone(t, res.Tail)
}

func TestRunDidNotStart(t *testing.T) {
	cfg := helper(t, "fail")
	cfg.Program = filepath.Join(t.TempDir(), "missing.exe")
	res, err := Run(context.Background(), cfg)
	if !errors.Is(err, ErrDidNotStart) || res.Status != StatusDidNotStart {
		t.Fatalf("status = %s err = %v", res.Status, err)
	}
}

func TestRunBadPatternLaunchesNothing(t *testing.T) {
	cfg := helper(t, "fail")
	cfg.ErrorPatterns = []string{"("}
	if _, err := Run(context.Background(), cfg); !errors.Is(err, ErrBadPattern) {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(cfg.LogPath); !os.IsNotExist(err) {
		t.Fatalf("log was created: %v", err)
	}
}

func TestRunHighVolumeSplitErrLog(t *testing.T) {
	cfg := helper(t, "burst")
	cfg.ErrLogPath = filepath.Join(t.TempDir(), "err.log")
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPassed || res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}
	if res.ErrorCount != 1 || len(res.Errors) != 1 || res.Errors[0] != (ErrorLine{Line: 1, Text: "worker.go:42: error: burst fault", Stream: "stderr"}) {
		t.Fatalf("errors = %d %+v", res.ErrorCount, res.Errors)
	}
	outBytes, err := os.ReadFile(cfg.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Count(string(outBytes), "\n"); lines != 5000 {
		t.Fatalf("stdout lines = %d, want 5000", lines)
	}
	errBytes, err := os.ReadFile(cfg.ErrLogPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(errBytes)); got != "worker.go:42: error: burst fault" {
		t.Fatalf("err log = %q", got)
	}
	if len(res.Tail) != DefaultTailLines || res.Tail[len(res.Tail)-1] != "step 05000 compiling package filedo/module_000.go" {
		t.Fatalf("tail = %q", res.Tail)
	}
}

func TestRunGracefulStopFile(t *testing.T) {
	t.Run("exits-gracefully", func(t *testing.T) {
		tmp := t.TempDir()
		stopPath := filepath.Join(tmp, "child.stop")
		cfg := helper(t, "graceful")
		cfg.Args = []string{stopPath}
		cfg.ErrLogPath = filepath.Join(tmp, "run.err.log")
		cfg.StopFilePath = stopPath
		cfg.StopGrace = 3 * time.Second

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if data, _ := os.ReadFile(cfg.ErrLogPath); len(data) > 0 {
					cancel()
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()

		res, err := Run(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != StatusCancelled || res.ExitCode != 16 || res.KilledCount != 0 || res.KilledDescendants {
			t.Fatalf("result = %+v", res)
		}
		outBytes, err := os.ReadFile(cfg.LogPath)
		if err != nil || strings.TrimSpace(string(outBytes)) != `{"ok":true}` {
			t.Fatalf("stdout = %q, err=%v", string(outBytes), err)
		}
		errBytes, err := os.ReadFile(cfg.ErrLogPath)
		if err != nil || !strings.Contains(string(errBytes), "stderr-note") {
			t.Fatalf("stderr = %q, err=%v", string(errBytes), err)
		}
	})

	t.Run("terminates-after-grace", func(t *testing.T) {
		tmp := t.TempDir()
		stopPath := filepath.Join(tmp, "child.stop")
		cfg := helper(t, "ignore-stop")
		cfg.ErrLogPath = filepath.Join(tmp, "run.err.log")
		cfg.StopFilePath = stopPath
		cfg.StopGrace = 200 * time.Millisecond

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			deadline := time.Now().Add(3 * time.Second)
			for time.Now().Before(deadline) {
				if data, _ := os.ReadFile(cfg.ErrLogPath); len(data) > 0 {
					cancel()
					return
				}
				time.Sleep(15 * time.Millisecond)
			}
		}()

		res, err := Run(ctx, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != StatusCancelled || res.ExitCode != 1 || res.KilledCount < 1 {
			t.Fatalf("result = %+v", res)
		}
		if _, err := os.Stat(stopPath); err != nil {
			t.Fatalf("stop file was not written: %v", err)
		}
	})
}

type notifyWriter struct {
	mu      sync.Mutex
	buf     bytes.Buffer
	firstCh chan time.Time
	once    sync.Once
}

func (w *notifyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.mu.Unlock()
	if strings.Contains(string(p), "first") {
		w.once.Do(func() { w.firstCh <- time.Now() })
	}
	return n, err
}

func (w *notifyWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

type blockingWriter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() { close(w.entered) })
	<-w.release
	return len(p), nil
}

type failingWriter struct {
	calls atomic.Int32
}

func (w *failingWriter) Write(p []byte) (int, error) {
	w.calls.Add(1)
	return 0, errors.New("broken pipe")
}

// serialCheckWriter panics or flags any overlapping Write calls without holding a mutex on buf.
type serialCheckWriter struct {
	active  atomic.Int32
	overlap atomic.Bool
	mu      sync.Mutex
	buf     bytes.Buffer
}

func (w *serialCheckWriter) Write(p []byte) (int, error) {
	if w.active.Add(1) > 1 {
		w.overlap.Store(true)
	}
	defer w.active.Add(-1)
	time.Sleep(time.Millisecond)
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func (w *serialCheckWriter) String() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}

type uncomparableWriter struct {
	tags []string
	buf  *bytes.Buffer
}

func (w uncomparableWriter) Write(p []byte) (int, error) {
	return w.buf.Write(p)
}

func killProcessPID(pid int) {
	if pid <= 0 {
		return
	}
	h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, uint32(pid))
	if err != nil {
		return
	}
	defer windows.CloseHandle(h)
	_ = windows.TerminateProcess(h, 1)
	_, _ = windows.WaitForSingleObject(h, 1000)
}

func TestConfigEchoFieldsOmittedFromJSON(t *testing.T) {
	var out bytes.Buffer
	cfg := Config{
		Program:    "cmd.exe",
		LogPath:    "out.log",
		EchoStdout: &out,
		EchoStderr: &out,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "Echo") || strings.Contains(string(raw), "echo") {
		t.Fatalf("JSON unexpectedly contains echo fields: %s", raw)
	}
	var base Config
	base.Program, base.LogPath = cfg.Program, cfg.LogPath
	baseRaw, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(raw, baseRaw) {
		t.Fatalf("JSON with echo differs from default: %s != %s", raw, baseRaw)
	}
	var decoded Config
	if err := json.Unmarshal([]byte(`{"Program":"cmd.exe","EchoStdout":"x","EchoStderr":"y"}`), &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.EchoStdout != nil || decoded.EchoStderr != nil {
		t.Fatalf("decoded echo fields must stay nil: %+v", decoded)
	}
	u1 := uncomparableWriter{tags: []string{"a"}, buf: &out}
	u2 := uncomparableWriter{tags: []string{"a"}, buf: &out}
	if sameEchoWriter(u1, u2) {
		t.Fatal("uncomparable writers should not compare equal")
	}
}

func TestRunEchoLiveArrival(t *testing.T) {
	w := &notifyWriter{firstCh: make(chan time.Time, 1)}
	cfg := helper(t, "live")
	cfg.EchoStdout = w
	res, err := Run(context.Background(), cfg)
	doneAt := time.Now()
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPassed || res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}
	var firstAt time.Time
	select {
	case firstAt = <-w.firstCh:
	default:
		t.Fatal("first line never reached EchoStdout")
	}
	if lead := doneAt.Sub(firstAt); lead < 350*time.Millisecond {
		t.Fatalf("first line arrived only %v before Run returned, want live streaming", lead)
	}
	echoed := strings.ReplaceAll(w.String(), "\r", "")
	if echoed != "first\nsecond\n" {
		t.Fatalf("echo = %q, want %q", echoed, "first\nsecond\n")
	}
	logBytes, err := os.ReadFile(cfg.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(logBytes), "\r", ""); got != "first\nsecond\n" {
		t.Fatalf("log = %q", got)
	}
}

func TestRunEchoSlowWriterDoesNotBlockOrDropLog(t *testing.T) {
	baseCfg := helper(t, "burst")
	if _, err := Run(context.Background(), baseCfg); err != nil {
		t.Fatal(err)
	}
	wantLog, err := os.ReadFile(baseCfg.LogPath)
	if err != nil {
		t.Fatal(err)
	}

	bw := &blockingWriter{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(bw.release) })
	cfg := helper(t, "burst")
	cfg.EchoStdout = bw
	start := time.Now()
	res, err := Run(context.Background(), cfg)
	elapsed := time.Since(start)
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != StatusPassed || res.ExitCode != 0 {
		t.Fatalf("result = %+v", res)
	}
	select {
	case <-bw.entered:
	default:
		t.Fatal("blocking echo writer was never invoked")
	}
	if elapsed > 2*time.Second {
		t.Fatalf("Run took %v with a blocked echo writer", elapsed)
	}
	gotLog, err := os.ReadFile(cfg.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotLog, wantLog) {
		t.Fatalf("log differs: got %d bytes, want %d bytes", len(gotLog), len(wantLog))
	}
}

func TestRunEchoFailingWriterStopsSilently(t *testing.T) {
	fw := &failingWriter{}
	cfg := helper(t, "echo-fail")
	cfg.EchoStdout = fw
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatalf("echo failure surfaced as Run error: %v", err)
	}
	if res.Status != StatusFailed || res.ExitCode != 3 {
		t.Fatalf("result = %+v", res)
	}
	if got := fw.calls.Load(); got != 1 {
		t.Fatalf("failing writer called %d times, want 1", got)
	}
	logBytes, err := os.ReadFile(cfg.LogPath)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.ReplaceAll(string(logBytes), "\r", ""); got != "part-1\npart-2\n" {
		t.Fatalf("log = %q", got)
	}
}

func TestRunEchoSplitAndSharedWriter(t *testing.T) {
	t.Run("separate", func(t *testing.T) {
		var outBuf, errBuf bytes.Buffer
		cfg := helper(t, "echo-split")
		cfg.ErrLogPath = filepath.Join(t.TempDir(), "err.log")
		cfg.EchoStdout = &outBuf
		cfg.EchoStderr = &errBuf
		res, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != StatusPassed || res.ExitCode != 0 {
			t.Fatalf("result = %+v", res)
		}
		outText := strings.ReplaceAll(outBuf.String(), "\r", "")
		errText := strings.ReplaceAll(errBuf.String(), "\r", "")
		if !strings.Contains(outText, "out-00\n") || !strings.Contains(outText, "out-39\n") || strings.Contains(outText, "err-") {
			t.Fatalf("stdout echo = %q", outText)
		}
		if !strings.Contains(errText, "err-00\n") || !strings.Contains(errText, "err-39\n") || strings.Contains(errText, "out-") {
			t.Fatalf("stderr echo = %q", errText)
		}
	})

	t.Run("shared", func(t *testing.T) {
		sw := &serialCheckWriter{}
		cfg := helper(t, "echo-split")
		cfg.ErrLogPath = filepath.Join(t.TempDir(), "err.log")
		cfg.EchoStdout = sw
		cfg.EchoStderr = sw
		res, err := Run(context.Background(), cfg)
		if err != nil {
			t.Fatal(err)
		}
		if res.Status != StatusPassed || res.ExitCode != 0 {
			t.Fatalf("result = %+v", res)
		}
		if sw.overlap.Load() {
			t.Fatal("shared echo writer received concurrent Write calls")
		}
		combined := strings.ReplaceAll(sw.String(), "\r", "")
		if !strings.Contains(combined, "out-39\n") || !strings.Contains(combined, "err-39\n") {
			t.Fatalf("shared echo missing stream lines: %q", combined)
		}
	})
}

func TestLiveEchoSealAndFlushGrace(t *testing.T) {
	var buf bytes.Buffer
	e := newLiveEcho(&buf)
	e.enqueue([]byte("before\n"))
	e.seal()
	e.enqueue([]byte("after\n"))
	e.close(echoFlushGrace)
	if got := buf.String(); got != "before\n" {
		t.Fatalf("sealed echo = %q, want %q", got, "before\n")
	}

	bw := &blockingWriter{entered: make(chan struct{}), release: make(chan struct{})}
	t.Cleanup(func() { close(bw.release) })
	stalled := newLiveEcho(bw)
	stalled.enqueue([]byte("one"))
	<-bw.entered
	for i := 0; i < echoQueueChunks+50; i++ {
		stalled.enqueue([]byte("overflow"))
	}
	start := time.Now()
	stalled.close(80 * time.Millisecond)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("stalled close waited %v", elapsed)
	}
}

func TestRunEchoKeepDescendantsSealsOnLeak(t *testing.T) {
	var outBuf bytes.Buffer
	cfg := helper(t, "leave")
	cfg.KeepDescendants = true
	cfg.EchoStdout = &outBuf
	res, err := Run(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	for _, line := range res.Tail {
		if text, ok := strings.CutPrefix(line, "grandchild "); ok {
			pid, _ = strconv.Atoi(text)
		}
	}
	t.Cleanup(func() { killProcessPID(pid) })
	if res.Status != StatusPassed || pid == 0 {
		t.Fatalf("result = %+v", res)
	}
	if !strings.Contains(outBuf.String(), fmt.Sprintf("grandchild %d", pid)) {
		t.Fatalf("echo = %q, missing grandchild %d", outBuf.String(), pid)
	}
}
