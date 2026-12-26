//go:build windows

package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"
)

// `filedo mcp` (FILEDO-1001): a Model Context Protocol server on stdin and stdout, one JSON-RPC message per line.
// It does no file work itself except pure read-only `exists` (callExists): every other call is a child
// `filedo .. --json` (mcp_run_windows.go), because the run state of this program belongs to one process.
// So the answer and the safety checks are those of the command.
//
// Two protocol forms: the older one opens with `initialize`; in the current one every request names its version in
// `params._meta` and needs no earlier message.

const (
	mcpWord = "mcp"

	mcpCurrentVersion = "2026-07-28"
	mcpLegacyVersion  = "2025-11-25"

	mcpMetaVersion      = "io.modelcontextprotocol/protocolVersion"
	mcpMetaCapabilities = "io.modelcontextprotocol/clientCapabilities"
	mcpMetaServerInfo   = "io.modelcontextprotocol/serverInfo"

	mcpParseError     = -32700
	mcpInvalidRequest = -32600
	mcpNoMethod       = -32601
	mcpInvalidParams  = -32602
	mcpInternalError  = -32603
	mcpBadVersion     = -32022

	mcpParallel  = 8
	mcpStopGrace = 5 * time.Second
	mcpListTTLMs = 3600000

	// mcpInstructions goes out with `initialize` and `server/discover`. A client that defers the function
	// definitions shows the model only the names and this text, so it names every function (a test holds that)
	// and the shell commands each replaces (FILEDO-1425).
	mcpInstructions = "FileDO does file and system steps on this Windows computer and answers in JSON. " +
		"Use these functions rather than shell commands or throwaway scripts: " +
		"list and sizes instead of ls, dir, Get-ChildItem or du; " +
		"replace_text instead of sed or a script that reads, replaces and writes (quotes, line breaks and non-ASCII " +
		"text pass without temporary files, and encoding and line endings are kept); " +
		"copy, move and delete (deletions go to the Recycle Bin, and undo reverts a run); " +
		"compare and checksum instead of Get-FileHash or sha256sum; " +
		"wait instead of a sleep loop; " +
		"exists checks whether paths exist, file_info for the facts of one file, processes for running processes, past for what happened earlier. " +
		"read_text reads text files and find_text searches inside them."
)

var (
	mcpLegacyVersions    = []string{"2025-11-25", "2025-06-18"}
	mcpSupportedVersions = append([]string{mcpCurrentVersion}, mcpLegacyVersions...)
)

type mcpMessage struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

type mcpParams struct {
	ProtocolVersion string                     `json:"protocolVersion"`
	Name            string                     `json:"name"`
	Arguments       json.RawMessage            `json:"arguments"`
	RequestID       json.RawMessage            `json:"requestId"`
	Meta            map[string]json.RawMessage `json:"_meta"`
}

type mcpError struct {
	Code    int         `json:"code"`
	Message string      `json:"message"`
	Data    interface{} `json:"data,omitempty"`
}

type mcpServer struct {
	exe     string
	stopDir string
	slots   chan struct{}
	calls   sync.WaitGroup

	outMu sync.Mutex
	out   io.Writer

	mu       sync.Mutex
	stopping bool
	seq      int
	running  map[*mcpCall]bool // the calls not yet answered
	spares   chan *mcpSpare

	legacy bool // an `initialize` was answered; read and written by the reading loop only
}

// mcpMain serves until stdin ends and returns the exit code of the server.
func mcpMain() int {
	// Ctrl+C ends the server as it ends any program; the children go with it through the job.
	signal.Reset(os.Interrupt, syscall.SIGTERM)
	// Stdout carries protocol messages only: whatever else prints goes to stderr.
	out := os.Stdout
	os.Stdout = os.Stderr

	exe, err := os.Executable()
	if err == nil {
		err = mcpJoinJob()
	}
	var stopDir string
	if err == nil {
		stopDir, err = os.MkdirTemp("", "filedo-mcp-*")
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: cannot start: %v\n", err)
		return 2
	}
	defer os.RemoveAll(stopDir)

	s := &mcpServer{exe: exe, stopDir: stopDir, out: out, slots: make(chan struct{}, mcpParallel), running: map[*mcpCall]bool{},
		spares: make(chan *mcpSpare, mcpSpares)}
	for range mcpSpares {
		go s.prepareSpare()
	}
	code := 0
	in := bufio.NewReader(os.Stdin)
	for {
		line, rerr := in.ReadBytes('\n')
		line = bytes.TrimSpace(bytes.TrimPrefix(line, []byte("\xef\xbb\xbf")))
		if len(line) > 0 {
			s.handle(line)
		}
		if rerr != nil {
			if rerr != io.EOF {
				fmt.Fprintf(os.Stderr, "filedo mcp: reading stdin: %v\n", rerr)
				code = 2
			}
			break
		}
	}
	s.shutdown()
	return code
}

// shutdown asks every running child to stop and gives them mcpStopGrace; what is still there afterwards ends with
// the job when the server exits.
func (s *mcpServer) shutdown() {
	s.mu.Lock()
	s.stopping = true
	for c := range s.running {
		mcpCreateStopFile(c.stopFile)
	}
	s.mu.Unlock()

	done := make(chan struct{})
	go func() {
		s.calls.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(mcpStopGrace):
	}
}

func (s *mcpServer) send(message map[string]interface{}) { s.sendFor(nil, message, false) }

// sendFor writes one message. A message of a call is dropped once the call is answered or cancelled; the check and
// the write are under one mutex, so nothing of a call can follow its answer.
func (s *mcpServer) sendFor(c *mcpCall, message map[string]interface{}, answer bool) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(message); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: cannot encode an answer: %v\n", err)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if c != nil {
		if c.cancelled || c.finished {
			return
		}
		c.finished = answer
	}
	if _, err := s.out.Write(b.Bytes()); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: cannot write an answer: %v\n", err)
	}
}

func (s *mcpServer) fail(id json.RawMessage, code int, message string, data interface{}) {
	if len(id) == 0 {
		id = json.RawMessage("null")
	}
	s.send(mcpErrorAnswer(id, code, message, data))
}

func mcpErrorAnswer(id json.RawMessage, code int, message string, data interface{}) map[string]interface{} {
	return map[string]interface{}{"jsonrpc": "2.0", "id": id, "error": mcpError{Code: code, Message: message, Data: data}}
}

// reply sends a result; the current form adds its own fields to it.
func (s *mcpServer) reply(id json.RawMessage, current bool, result map[string]interface{}) {
	s.send(mcpResultAnswer(id, current, result))
}

func mcpResultAnswer(id json.RawMessage, current bool, result map[string]interface{}) map[string]interface{} {
	if current {
		result["resultType"] = "complete"
		result["_meta"] = map[string]interface{}{mcpMetaServerInfo: mcpServerInfo()}
	}
	return map[string]interface{}{"jsonrpc": "2.0", "id": id, "result": result}
}

func mcpServerInfo() map[string]interface{} {
	return map[string]interface{}{"name": "filedo", "version": version}
}

func (s *mcpServer) handle(line []byte) {
	if !json.Valid(line) {
		s.fail(nil, mcpParseError, "Parse error", nil)
		return
	}
	var m mcpMessage
	if err := json.Unmarshal(line, &m); err != nil {
		s.fail(nil, mcpInvalidRequest, "Invalid request", nil)
		return
	}
	// A notification gets no answer, and the only one acted on is the cancellation. The server sends no requests,
	// so a message without a method is nothing to it.
	if len(m.ID) == 0 {
		if m.Method == "" {
			s.fail(nil, mcpInvalidRequest, "Invalid request", nil)
		}
		if m.Method == "notifications/cancelled" {
			var p mcpParams
			if json.Unmarshal(m.Params, &p) == nil && len(p.RequestID) > 0 {
				s.cancelCall(p.RequestID)
			}
		}
		return
	}
	if m.Method == "" {
		s.fail(m.ID, mcpInvalidRequest, "Invalid request", nil)
		return
	}
	var p mcpParams
	if len(m.Params) > 0 {
		if err := json.Unmarshal(m.Params, &p); err != nil {
			s.fail(m.ID, mcpInvalidParams, "Invalid params", nil)
			return
		}
	}

	rawVersion, current := p.Meta[mcpMetaVersion]
	if current {
		var requested string
		if err := json.Unmarshal(rawVersion, &requested); err != nil {
			s.fail(m.ID, mcpInvalidParams, "Invalid params: "+mcpMetaVersion+" must be a string", nil)
			return
		}
		if requested != mcpCurrentVersion {
			s.fail(m.ID, mcpBadVersion, "Unsupported protocol version",
				map[string]interface{}{"supported": mcpSupportedVersions, "requested": requested})
			return
		}
		if _, ok := p.Meta[mcpMetaCapabilities]; !ok {
			s.fail(m.ID, mcpInvalidParams, "Invalid params: _meta misses "+mcpMetaCapabilities, nil)
			return
		}
	} else {
		switch m.Method {
		case "initialize":
			s.legacy = true
			answer := mcpLegacyVersion
			if contains(mcpLegacyVersions, p.ProtocolVersion) {
				answer = p.ProtocolVersion
			}
			s.reply(m.ID, false, map[string]interface{}{
				"protocolVersion": answer,
				"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
				"serverInfo":      mcpServerInfo(),
				"instructions":    mcpInstructions,
			})
			return
		case "ping":
			s.reply(m.ID, false, map[string]interface{}{})
			return
		case "server/discover", "tools/list", "tools/call":
			if m.Method == "server/discover" || !s.legacy {
				s.fail(m.ID, mcpInvalidParams, "Invalid params: _meta misses "+mcpMetaVersion, nil)
				return
			}
		}
	}

	switch {
	case m.Method == "server/discover":
		s.reply(m.ID, current, map[string]interface{}{
			"supportedVersions": mcpSupportedVersions,
			"capabilities":      map[string]interface{}{"tools": map[string]interface{}{}},
			"instructions":      mcpInstructions,
			"ttlMs":             mcpListTTLMs,
			"cacheScope":        "public",
		})
	case m.Method == "tools/list", m.Method == "tools/call":
		tools, err := mcpToolList()
		if err != nil {
			s.fail(m.ID, mcpInternalError, "Internal error: "+err.Error(), nil)
			return
		}
		if m.Method == "tools/list" {
			result := map[string]interface{}{"tools": mcpDescribeTools(tools)}
			if current {
				result["ttlMs"] = mcpListTTLMs
				result["cacheScope"] = "public"
			}
			s.reply(m.ID, current, result)
			return
		}
		for _, t := range tools {
			if t.name != p.Name {
				continue
			}
			arguments, err := t.arguments(p.Arguments)
			if err != nil {
				s.fail(m.ID, mcpInvalidParams, "Invalid params: "+err.Error(), nil)
				return
			}
			call := s.register(m.ID, p.Meta["progressToken"])
			s.calls.Add(1)
			go func(t mcpTool) {
				defer s.calls.Done()
				defer s.unregister(call)
				result, err := s.call(call, t, arguments)
				if err != nil {
					s.sendFor(call, mcpErrorAnswer(m.ID, mcpInvalidParams, "Invalid params: "+err.Error(), nil), true)
					return
				}
				s.sendFor(call, mcpResultAnswer(m.ID, current, result), true)
			}(t)
			return
		}
		s.fail(m.ID, mcpInvalidParams, "Unknown tool: "+p.Name, nil)
	default:
		s.fail(m.ID, mcpNoMethod, "Method not found: "+m.Method, nil)
	}
}

func mcpDescribeTools(tools []mcpTool) []map[string]interface{} {
	list := make([]map[string]interface{}, 0, len(tools))
	for _, t := range tools {
		list = append(list, map[string]interface{}{
			"name": t.name, "title": t.title, "description": t.description, "inputSchema": t.inputSchema,
		})
	}
	return list
}

// call runs one function and builds its result. Exit 1 is a finding, not a failed call. The error is an argument
// the table does not have, found below the top level. A cancelled call has no answer, so its result is not read.
func (s *mcpServer) call(c *mcpCall, t mcpTool, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	line, cleanup, err := t.commandLine(arguments, s.stopDir)
	if errors.Is(err, errMcpUnknownArgument) {
		return nil, err
	}
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}
	defer cleanup()

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	s.mu.Lock()
	stopping := s.stopping
	s.mu.Unlock()
	if stopping {
		return mcpFailedCall("the server is stopping"), nil
	}

	if t.command == "exists" {
		return s.callExists(c, line[1:])
	}

	words := []string{"--json", "--stop-file", c.stopFile}
	if c.eventsFile != "" {
		words = append(words, "--events", c.eventsFile)
	}
	endProgress := s.followProgress(c)
	out, code, err := s.runChild(append(words, line...), c.cancel)
	endProgress()
	if err != nil {
		return mcpFailedCall(fmt.Sprintf("filedo did not run: %v", err)), nil
	}
	answer := bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	if !bytes.HasPrefix(answer, []byte("{")) || !json.Valid(answer) {
		return mcpFailedCall(fmt.Sprintf("filedo exited with code %d and gave no JSON answer", code)), nil
	}
	return map[string]interface{}{
		"content":           mcpText(string(answer)),
		"structuredContent": json.RawMessage(answer),
		"isError":           code == 2 || code >= 10 || code < 0,
	}, nil
}

// callExists answers `exists` directly in-process without spawning a child
// process (FILEDO-1485), producing the same machineAnswer envelope and isError
// rule as `filedo exists ... nohist --json`.
func (s *mcpServer) callExists(c *mcpCall, args []string) (map[string]interface{}, error) {
	paths, resolve, err := parseExistsArgs(args)
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}
	ans, wasStopped := existsMachineAnswer(paths, resolve, c.isCancelled)
	if wasStopped || c.isCancelled() {
		return nil, nil
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ans); err != nil {
		return mcpFailedCall(fmt.Sprintf("exists: cannot encode JSON answer: %v", err)), nil
	}
	answer := bytes.TrimSpace(b.Bytes())
	code := ans.ExitCode
	return map[string]interface{}{
		"content":           mcpText(string(answer)),
		"structuredContent": json.RawMessage(answer),
		"isError":           code == 2 || code >= 10 || code < 0,
	}, nil
}

func mcpText(text string) []map[string]interface{} {
	return []map[string]interface{}{{"type": "text", "text": text}}
}

func mcpFailedCall(message string) map[string]interface{} {
	return map[string]interface{}{"content": mcpText(message), "isError": true}
}
