//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"filedo/callstat"
)

// Children started ahead (FILEDO-1184). Most of a small call was the start of
// its process, so the MCP server keeps a few filedo processes that have started
// and wait for their command line on stdin. Each runs one command, by the same
// code as any other start, and ends; the server then starts the next one.
//
// A spare that waits costs about 48 MB of private memory, and many servers live
// on one computer, so a quiet server gives them back (FILEDO-1556): the next
// call that needs a child fills the pool again.

const (
	mcpSpareWord = "__mcp-spare"
	mcpSpares    = 2

	mcpSpareRest  = 1                // kept after mcpRestAfter without a child at work
	mcpRestAfter  = 90 * time.Second // the next call still finds a child waiting
	mcpEmptyAfter = 15 * time.Minute // after this long none is kept
)

type mcpSpare struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bytes.Buffer
}

func startMcpSpare(exe string) (*mcpSpare, error) {
	p := &mcpSpare{cmd: exec.Command(exe, mcpSpareWord), out: &bytes.Buffer{}}
	p.cmd.Stdout = p.out
	// A process the child leaves behind must not hold the answer back through the inherited pipe.
	p.cmd.WaitDelay = 2 * time.Second
	p.cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(0)}
	in, err := p.cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	p.in = in
	return p, p.cmd.Start()
}

// give hands the command line over. After an error the spare did not take it.
func (p *mcpSpare) give(args []string) error {
	line, err := json.Marshal(args)
	if err == nil {
		_, err = p.in.Write(append(line, '\n'))
	}
	if cerr := p.in.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = p.cmd.Process.Kill()
		_ = p.cmd.Wait()
	}
	return err
}

// release ends a spare that will get no command line.
func (p *mcpSpare) release() {
	_ = p.in.Close() // it ends by itself
	go func() { _ = p.cmd.Wait() }()
}

// startSpares fills the pool and starts counting the quiet time.
func (s *mcpServer) startSpares() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.want = mcpSpares
	s.fillSpares()
	s.restSpares()
}

// fillSpares starts what the pool is short of. The caller holds s.mu.
func (s *mcpServer) fillSpares() {
	// Never more than the channel holds (none for a server value without a pool), so a send cannot block.
	for !s.stopping && len(s.spares)+s.warming < min(s.want, cap(s.spares)) {
		s.warming++
		go s.prepareSpare()
	}
}

// prepareSpare starts one child of fillSpares and keeps it if it is still wanted.
func (s *mcpServer) prepareSpare() {
	p, err := startMcpSpare(s.exe)
	s.mu.Lock()
	defer s.mu.Unlock()
	s.warming--
	if err != nil {
		return // the next call starts its own child
	}
	// Every send is under s.mu and below the capacity, so this cannot block.
	if !s.stopping && len(s.spares) < min(s.want, cap(s.spares)) {
		s.spares <- p
		return
	}
	p.release()
}

// childStarted marks a child at work: the pool is wanted in full and nothing is
// given back until childDone has seen the last one end.
func (s *mcpServer) childStarted() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy++
	s.want = mcpSpares
	s.stopIdleTimer()
}

func (s *mcpServer) childDone() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.busy--
	if s.busy == 0 {
		s.restSpares()
	}
}

// restSpares counts the quiet time from now: first down to mcpSpareRest, later
// to none. restAfter 0 keeps the pool. The caller holds s.mu.
func (s *mcpServer) restSpares() {
	s.stopIdleTimer()
	if s.stopping || s.restAfter <= 0 {
		return
	}
	s.afterQuiet(s.restAfter, mcpSpareRest, func() {
		if s.emptyAfter > s.restAfter {
			s.afterQuiet(s.emptyAfter-s.restAfter, 0, nil)
		}
	})
}

// afterQuiet brings the pool down to keep after d, unless a child was started
// meanwhile. The caller holds s.mu, and so does then when it runs.
func (s *mcpServer) afterQuiet(d time.Duration, keep int, then func()) {
	gen := s.idleGen
	s.idle = time.AfterFunc(d, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		// A timer that has fired cannot be stopped: the generation tells that it is out of date.
		if gen != s.idleGen || s.stopping {
			return
		}
		s.want = keep
		s.trimSpares()
		if then != nil {
			then()
		}
	})
}

// stopIdleTimer forgets the quiet time counted so far. The caller holds s.mu.
func (s *mcpServer) stopIdleTimer() {
	s.idleGen++
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
}

// trimSpares ends the spares over the wanted number. The caller holds s.mu.
func (s *mcpServer) trimSpares() {
	for len(s.spares) > s.want {
		select {
		case p := <-s.spares:
			p.release()
		default:
			return // a call took it first
		}
	}
}

// childFor returns a started child that has the command line.
func (s *mcpServer) childFor(args []string) (*exec.Cmd, *bytes.Buffer, error) {
	var p *mcpSpare
	select {
	case p = <-s.spares:
	default:
	}
	// Also when none was waiting: a quiet server has given its spares back.
	s.mu.Lock()
	s.fillSpares()
	s.mu.Unlock()
	if p != nil && p.give(args) == nil {
		return p.cmd, p.out, nil
	}
	cmd, out := exec.Command(s.exe, args...), &bytes.Buffer{}
	cmd.Stdout = out
	cmd.WaitDelay = 2 * time.Second
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(0)}
	return cmd, out, cmd.Start()
}

// becomeMcpCall waits for the command line of this process and puts it in
// place. false: the server ended without one.
func becomeMcpCall() bool {
	line, err := bufio.NewReader(os.Stdin).ReadBytes('\n')
	var args []string
	if err != nil || json.Unmarshal(line, &args) != nil {
		return false
	}
	callstat.Called = time.Now()
	// From here on stdin is the null device, as for every child of the server, so no question can hang.
	if null, err := os.Open(os.DevNull); err == nil {
		os.Stdin = null
		_ = windows.SetStdHandle(windows.STD_INPUT_HANDLE, windows.Handle(null.Fd()))
	}
	mcpCallChild = true
	os.Args = append(os.Args[:1:1], args...)
	return true
}
