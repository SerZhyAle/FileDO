//go:build windows

package main

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/servwire"
)

// The test binary also serves as the child process of the password test: it
// waits for its input to close.
func init() {
	if os.Getenv("FILEDOSERV_TEST_CHILD") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

func TestProcessesMaskPasswordAndLeaveOutAnother(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.Command(self, "--password", "hunter2-secret")
	child.Env = append(os.Environ(), "FILEDOSERV_TEST_CHILD=1")
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { in.Close(); _ = child.Wait() }()
	pid := uint32(child.Process.Pid)

	at := time.Date(2026, 12, 23, 12, 0, 0, 0, time.Local)
	v := &volumeSet{questions: testLog(t, &at)}
	ask := func(name string) *servwire.Answer {
		return v.handleQuestion(context.Background(), &servwire.Request{Op: servwire.OpProcesses,
			Processes: []servwire.ProcessRef{{PID: pid, Name: name}}})
	}
	a := ask(strings.ToUpper(filepath.Base(self)))
	if !a.OK || len(a.Processes) != 1 || a.Processes[0].Path == "" || a.Processes[0].Refused {
		t.Fatalf("answer %+v", a)
	}
	wire, _ := json.Marshal(a)
	if strings.Contains(string(wire), "hunter2") || !strings.Contains(a.Processes[0].CommandLine, "--password ***") {
		t.Fatalf("command line %q", a.Processes[0].CommandLine)
	}
	if a := ask("other.exe"); !a.OK || len(a.Processes) != 0 {
		t.Fatalf("another name: %+v", a.Processes)
	}
}

func TestProcessThatCannotBeOpenedIsRefused(t *testing.T) {
	if r := readProcess(uint32(os.Getpid()), nil); !r.Refused || r.Path != "" {
		t.Errorf("%+v", r)
	}
}
