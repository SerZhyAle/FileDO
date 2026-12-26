//go:build windows && (amd64 || arm64)

package syswatch

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"filedo/histstore"

	"golang.org/x/sys/windows"
)

func TestSizesOfTheStructures(t *testing.T) {
	if n := unsafe.Offsetof(properties{}.Name); n != 120 {
		t.Errorf("properties: %d, want 120", n)
	}
	if n := unsafe.Sizeof(logFile{}); n != 448 {
		t.Errorf("logFile: %d, want 448", n)
	}
	if n := unsafe.Sizeof(record{}); n != 112 {
		t.Errorf("record: %d, want 112", n)
	}
}

func TestListingHoldsThisProcess(t *testing.T) {
	all, err := listProcesses()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		if p.pid == uint32(os.Getpid()) {
			if d := time.Since(time.UnixMilli(p.start)); d < 0 || d > time.Minute {
				t.Errorf("started %v ago", d)
			}
			return
		}
	}
	t.Fatal("this process is not listed")
}

// TestLiveSession is the run as administrator; without the rights it is skipped.
func TestLiveSession(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs administrator rights")
	}
	const secret = "Zq7xMadeUpLive99"
	var mu sync.Mutex
	var lines []histstore.Line
	lost := 0
	w := New(Options{Session: "FileDOSyswatchTest",
		Line: func(l histstore.Line) { mu.Lock(); lines = append(lines, l); mu.Unlock() },
		Lost: func(_, _ time.Time) { mu.Lock(); lost++; mu.Unlock() },
	})
	if dump := os.Getenv("SYSWATCH_DUMP"); dump != "" {
		w.tap = func(e rawEvent) {
			if strings.Contains(string(e.data), "e\x00x\x00i\x00t\x00 \x007\x00") {
				f, err := os.OpenFile(filepath.Clean(dump), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
				if err == nil {
					fmt.Fprintf(f, "%d %d %s\n", e.version, e.op, hex.EncodeToString(e.data))
					f.Close()
				}
			}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	began := time.Now()
	for end := time.Now().Add(10 * time.Second); !w.Watching(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			cancel()
			t.Fatalf("not watching: %v", <-done)
		}
	}
	t.Logf("watching after %v", time.Since(began))
	codes := map[uint32]int{}
	for i := range 40 {
		args := []string{"/c", fmt.Sprintf("exit %d", i)}
		if i == 39 {
			args = []string{"/c", "exit 39 & rem --password " + secret}
		}
		c := exec.Command("cmd.exe", args...)
		c.Run()
		codes[uint32(c.Process.Pid)] = i
	}
	// stopping the session flushes what is still on its way
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	starts, ends, live := map[uint32]int64{}, 0, 0
	self := filepath.Base(os.Args[0])
	for _, l := range lines {
		if strings.Contains(fmt.Sprintf("%+v", l), secret) {
			t.Error("the planted password is in a line")
		}
		if l.K == histstore.KindLive {
			live++
		}
		i, mine := codes[l.PID]
		if !mine {
			continue
		}
		switch l.K {
		case histstore.KindStart:
			starts[l.PID] = l.Start
			if l.PPID != uint32(os.Getpid()) || l.PName == "" || !strings.HasPrefix(self, l.PName) || l.Cmd == "" {
				t.Errorf("start %d: parent %d %q, command %q", i, l.PPID, l.PName, l.Cmd)
			}
			if i == 39 && !strings.Contains(l.Cmd, "--password ***") {
				t.Errorf("not masked: %q", l.Cmd)
			}
		case histstore.KindEnd:
			ends++
			if l.State != "" || int(l.Code) != i || l.Start != starts[l.PID] {
				t.Errorf("end %d: code %d, state %q", i, l.Code, l.State)
			}
		}
	}
	if len(starts) != 40 || ends != 40 || live == 0 {
		t.Errorf("starts %d, ends %d, live %d", len(starts), ends, live)
	}
	t.Logf("starts %d, ends %d, live %d, lost periods %d, refused %d", len(starts), ends, live, lost, w.Refused())
}

// TestLiveLostTime is run as administrator too: a leftover session is replaced,
// and lost events and a session ended from outside are reported as lost time.
func TestLiveLostTime(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("needs administrator rights")
	}
	const name = "FileDOSyswatchLost"
	if _, err := open(name); err != nil {
		t.Fatalf("the leftover: %v", err)
	}
	n, _ := windows.UTF16PtrFromString(name)
	defer control(n, controlStop)
	var lost atomic.Int32
	w := New(Options{Session: name, Lost: func(from, to time.Time) {
		if !from.Before(to) {
			t.Errorf("lost from %v to %v", from, to)
		}
		lost.Add(1)
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- w.Run(ctx) }()
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	wait := func(what string, ok func() bool) {
		for end := time.Now().Add(6 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal(what)
			}
		}
	}
	wait("not watching", w.Watching)
	current.Load().dropped.Add(1)
	wait("a lost event was not reported", func() bool { return lost.Load() == 1 })
	if _, err := control(n, controlStop); err != nil {
		t.Fatal(err)
	}
	wait("the end from outside was not reported", func() bool { return lost.Load() == 2 })
}
