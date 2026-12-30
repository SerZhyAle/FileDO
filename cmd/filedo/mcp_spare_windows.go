//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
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

type mcpSparePayload struct {
	Args []string `json:"args"`
	Env  []string `json:"env,omitempty"`
	// ReplaceEnv makes Env the whole environment, not overrides of the spare's
	// own, and Dir is the working folder: a worker of the resident gateway is
	// given the calling agent's environment and folder (FILEDO-1993).
	ReplaceEnv bool   `json:"replaceEnv,omitempty"`
	Dir        string `json:"dir,omitempty"`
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
	return p.giveWithEnv(args, nil)
}

// giveWithEnv hands the command line and optional per-call environment overrides
// to the spare. Legacy callers without env overrides keep the array wire form.
func (p *mcpSpare) giveWithEnv(args, extraEnv []string) error {
	if len(extraEnv) == 0 {
		return p.send(args)
	}
	return p.send(mcpSparePayload{Args: args, Env: extraEnv})
}

// giveIn hands the command line over with the whole environment and the folder
// of the caller.
func (p *mcpSpare) giveIn(args, env []string, dir string) error {
	return p.send(mcpSparePayload{Args: args, Env: env, ReplaceEnv: true, Dir: dir})
}

func (p *mcpSpare) send(v interface{}) error {
	line, err := json.Marshal(v)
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
	s.want = s.spareGoal()
	s.fillSpares()
	s.restSpares()
}

// setNoSpares gives the spares up while the resident gateway runs the workers,
// and takes them back when the server works alone again.
func (s *mcpServer) setNoSpares(off bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.noSpares == off {
		return
	}
	s.noSpares = off
	if s.stopping {
		return
	}
	if off {
		s.stopIdleTimer()
		for len(s.spares) > 0 {
			select {
			case p := <-s.spares:
				p.release()
			default:
			}
		}
		return
	}
	s.want = s.spareGoal()
	s.fillSpares()
	if s.busy == 0 {
		s.restSpares()
	}
}

// spareGoal is how many spares a busy pool aims to hold.
func (s *mcpServer) spareGoal() int {
	if s.spareTarget > 0 {
		return s.spareTarget
	}
	return mcpSpares
}

// fillSpares starts what the pool is short of. The caller holds s.mu.
func (s *mcpServer) fillSpares() {
	// Never more than the channel holds (none for a server value without a pool), so a send cannot block.
	for !s.stopping && !s.noSpares && len(s.spares)+s.warming < min(s.want, cap(s.spares)) {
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
	if !s.stopping && !s.noSpares && len(s.spares) < min(s.want, cap(s.spares)) {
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
	s.want = s.spareGoal()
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
	return s.childForWithEnv(args, nil)
}

// childForWithEnv returns a started child (preferring a pre-started spare) with
// the command line and optional per-call environment overrides applied.
func (s *mcpServer) childForWithEnv(args, extraEnv []string) (*exec.Cmd, *bytes.Buffer, error) {
	var p *mcpSpare
	select {
	case p = <-s.spares:
	default:
	}
	// Also when none was waiting: a quiet server has given its spares back.
	s.mu.Lock()
	s.fillSpares()
	s.mu.Unlock()
	if p != nil && p.giveWithEnv(args, extraEnv) == nil {
		return p.cmd, p.out, nil
	}
	// A relay keeps no spare, and starts the command the way a spare would run it.
	if p == nil && s.relay != nil {
		if fresh, err := startMcpSpare(s.exe); err == nil && fresh.giveWithEnv(args, extraEnv) == nil {
			return fresh.cmd, fresh.out, nil
		}
	}
	cmd, out := exec.Command(s.exe, args...), &bytes.Buffer{}
	cmd.Stdout = out
	cmd.WaitDelay = 2 * time.Second
	if len(extraEnv) > 0 {
		cmd.Env = mergeChildEnv(os.Environ(), extraEnv)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: childCreationFlags(0)}
	return cmd, out, cmd.Start()
}

// decodeMcpSpareLine decodes either the legacy JSON args array or a
// {args, env} payload sent by giveWithEnv.
func decodeMcpSpareLine(line []byte) ([]string, []string, bool) {
	p, ok := decodeMcpSparePayload(line)
	return p.Args, p.Env, ok
}

func decodeMcpSparePayload(line []byte) (mcpSparePayload, bool) {
	var payload mcpSparePayload
	trimmed := bytes.TrimSpace(line)
	if len(trimmed) == 0 {
		return payload, false
	}
	if trimmed[0] == '{' {
		if json.Unmarshal(trimmed, &payload) != nil || len(payload.Args) == 0 {
			return mcpSparePayload{}, false
		}
		return payload, true
	}
	if json.Unmarshal(trimmed, &payload.Args) != nil {
		return mcpSparePayload{}, false
	}
	return payload, true
}

// applyMcpSparePayload puts the environment and folder of the payload in place.
// A folder that cannot be entered must stop the command: run in another one, a
// relative path would name another file.
func applyMcpSparePayload(p mcpSparePayload) error {
	if p.ReplaceEnv {
		os.Clearenv()
	}
	for _, kv := range p.Env {
		if k, v, hasEq := strings.Cut(kv, "="); hasEq && k != "" {
			_ = os.Setenv(k, v)
		}
	}
	if p.Dir != "" {
		return os.Chdir(p.Dir)
	}
	return nil
}

// becomeMcpCall waits for the command line of this process and puts it in
// place. false: the server ended without one.
func becomeMcpCall() bool {
	line, err := bufio.NewReader(os.Stdin).ReadBytes('\n')
	if err != nil {
		return false
	}
	payload, ok := decodeMcpSparePayload(line)
	if !ok {
		return false
	}
	if err := applyMcpSparePayload(payload); err != nil {
		fmt.Fprintf(os.Stderr, "filedo: cannot enter the working folder of the call: %v\n", err)
		os.Exit(2)
	}
	args := payload.Args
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
