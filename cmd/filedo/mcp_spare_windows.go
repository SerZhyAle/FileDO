//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/windows"

	"filedo/callstat"
)

// Children started ahead (FILEDO-1184). Most of a small call was the start of
// its process, so the MCP server keeps a few filedo processes that have started
// and wait for their command line on stdin. Each runs one command, by the same
// code as any other start, and ends; the server then starts the next one.

const (
	mcpSpareWord = "__mcp-spare"
	mcpSpares    = 2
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

// prepareSpare starts one more child if the server has room for it.
func (s *mcpServer) prepareSpare() {
	p, err := startMcpSpare(s.exe)
	if err != nil {
		return // the next call starts its own child
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopping {
		select {
		case s.spares <- p:
			return
		default:
		}
	}
	_ = p.in.Close() // it ends by itself
	go func() { _ = p.cmd.Wait() }()
}

// childFor returns a started child that has the command line.
func (s *mcpServer) childFor(args []string) (*exec.Cmd, *bytes.Buffer, error) {
	select {
	case p := <-s.spares:
		go s.prepareSpare()
		if p.give(args) == nil {
			return p.cmd, p.out, nil
		}
	default:
	}
	cmd, out := exec.Command(s.exe, args...), &bytes.Buffer{}
	cmd.Stdout = out
	cmd.WaitDelay = 2 * time.Second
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
	os.Args = append(os.Args[:1:1], args...)
	return true
}
