//go:build windows && (amd64 || arm64)

package syswatch

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"filedo/histstore"
)

// loadChildEnv tells the test binary to run as the program that takes memory.
const loadChildEnv = "SYSWATCH_LOAD_CHILD"

// TestLoadChildHelper is the program of TestLiveLoadNamesTheProgramThatTookMemory: it takes
// 256 MB, says it is ready and waits until its standard input is closed. It runs only as a child.
func TestLoadChildHelper(t *testing.T) {
	if os.Getenv(loadChildEnv) != "1" {
		t.Skip("runs only as the child of TestLiveLoadNamesTheProgramThatTookMemory")
	}
	held := make([]byte, 256<<20)
	for i := 0; i < len(held); i += 4096 {
		held[i] = 1
	}
	fmt.Println("ready")
	_, _ = io.Copy(io.Discard, os.Stdin)
	runtime.KeepAlive(held)
}

// TestLiveLoadNamesTheProgramThatTookMemory: the child takes 256 MB; the next sample names it with at
// least that much private memory, and every processor value is between 0 and 100 %.
func TestLiveLoadNamesTheProgramThatTookMemory(t *testing.T) {
	s := NewSampler()
	before, err := s.Sample(time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}

	cmd := exec.Command(os.Args[0], "-test.run=^TestLoadChildHelper$")
	cmd.Env = append(os.Environ(), loadChildEnv+"=1")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = stdin.Close()
		_ = cmd.Wait()
	}()
	ready, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil || !strings.HasPrefix(ready, "ready") {
		t.Fatalf("child did not start: %q, %v", ready, err)
	}

	after, err := s.Sample(time.Now().UnixMilli())
	if err != nil {
		t.Fatal(err)
	}
	pid := uint32(cmd.Process.Pid)
	for _, p := range before.Sample.Procs {
		if p.PID == pid {
			t.Fatalf("the child is named before it started")
		}
	}
	var got *histstore.LoadProc
	for i := range after.Sample.Procs {
		if after.Sample.Procs[i].PID == pid {
			got = &after.Sample.Procs[i]
		}
	}
	if got == nil {
		t.Fatalf("the child (pid %d) is not named; %d rows", pid, len(after.Sample.Procs))
	}
	if got.Private < 256<<20 {
		t.Errorf("child private %d bytes, want at least 256 MB", got.Private)
	}
	if !strings.EqualFold(got.Name, filepath.Base(os.Args[0])) {
		t.Errorf("child named %q, want %q", got.Name, filepath.Base(os.Args[0]))
	}
	if after.Sample.CPU < 0 || after.Sample.CPU > 100 {
		t.Errorf("system cpu %.2f outside 0..100", after.Sample.CPU)
	}
	for _, p := range after.Sample.Procs {
		if p.CPU < 0 || p.CPU > 100 {
			t.Errorf("pid %d cpu %.2f outside 0..100", p.PID, p.CPU)
		}
	}
	if after.K != "load" || after.T == 0 || after.Sample.MemTotal == 0 || after.Sample.CommitLimit < after.Sample.Commit {
		t.Errorf("line %+v: not a load line of this computer", after)
	}
	t.Logf("child: pid %d, private %d MB, working %d MB, cpu %.2f %%; system cpu %.2f %%; rows %d",
		got.PID, got.Private>>20, got.Working>>20, got.CPU, after.Sample.CPU, len(after.Sample.Procs))
}

// TestLiveLoadSampleTime: one sample takes a few milliseconds; the mean is logged for the ticket.
func TestLiveLoadSampleTime(t *testing.T) {
	s := NewSampler()
	const n = 50
	start := time.Now()
	for range n {
		if _, err := s.Sample(time.Now().UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	mean := time.Since(start) / n
	t.Logf("mean time of one sample: %v over %d samples", mean, n)
	if mean > 200*time.Millisecond {
		t.Errorf("one sample takes %v", mean)
	}
}
