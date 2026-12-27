//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"filedo/callstat"

	"golang.org/x/sys/windows"
)

// `filedo mcp` (FILEDO-1001): a Model Context Protocol server on stdin and stdout, one JSON-RPC message per line.
// It does no work itself except the pure reads `exists` (callExists), `processes` (callProcesses), and `list` of
// one local folder at depth 1, `read_text`, `file_info` and `checksum` of small local files, `read_archive` of small
// zip files, `replace_text` of one small local file, and permanent one-file same-volume `move` (callSession): every
// other call is a child `filedo .. --json` (mcp_run_windows.go), because the run state of this program belongs
// to one process. So the answer and the safety checks are those of the command.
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

	// mcpMetaAnswerOnce (FILEDO-1637): a client that reads structuredContent sets this key of a call's `_meta` to
	// true, and the text of content does not repeat the object. The server names it in capabilities.experimental.
	mcpMetaAnswerOnce = "filedo/answerOnce"
	mcpAnswerOnceText = "The answer is in structuredContent."

	mcpParseError     = -32700
	mcpInvalidRequest = -32600
	mcpNoMethod       = -32601
	mcpInvalidParams  = -32602
	mcpInternalError  = -32603
	mcpBadVersion     = -32022

	mcpParallel  = 8
	mcpStopGrace = 5 * time.Second
	mcpListTTLMs = 3600000

	mcpTempPrefix      = "filedo-mcp-"
	staleTempDirMaxAge = 24 * time.Hour
	tempDirRemoveRetry = 2 * time.Second

	// mcpInstructions goes out with `initialize` and `server/discover`. A client that defers the function
	// definitions shows the model only the names and this text, so it names every function (a test holds that)
	// and the shell commands each replaces (FILEDO-1425).
	mcpInstructions = "FileDO does file and system steps on this Windows computer and answers in JSON. " +
		"Use these functions rather than shell commands or throwaway scripts: " +
		"list and sizes instead of ls, dir, Get-ChildItem or du; " +
		"replace_text instead of sed or a script that reads, replaces and writes (quotes, line breaks and non-ASCII " +
		"text pass without temporary files, and encoding and line endings are kept); " +
		"write_text writes one or many whole files and makes their folders, instead of mkdir and shell redirection; " +
		"copy, move, copy_batch, move_batch (many file pairs to exact paths in one call) and delete (permanent in MCP, without the Recycle Bin; undo reverts CLI runs); " +
		"compare and checksum instead of Get-FileHash or sha256sum; " +
		"wait instead of a sleep loop; " +
		"exists checks whether paths exist, file_info for the facts of one file, processes for running processes, past for what happened earlier. " +
		"read_text reads text files and find_text searches inside them; read_archive reads files inside a zip without unpacking it."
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
	exe       string
	stopDir   string
	slots     chan struct{}
	calls     sync.WaitGroup
	noHistory bool

	outMu sync.Mutex
	out   io.Writer

	mu       sync.Mutex
	stopping bool
	seq      int
	running  map[*mcpCall]bool // the calls not yet answered

	// The pool of children started ahead (mcp_spare_windows.go); mu guards all but the channel.
	spares     chan *mcpSpare
	want       int // spares the server aims to hold now
	warming    int // spares being started
	busy       int // children at work
	restAfter  time.Duration
	emptyAfter time.Duration
	idle       *time.Timer
	idleGen    int
	gc         *sessionGC

	legacy bool // an `initialize` was answered; read and written by the reading loop only
}

// mcpVerbMain runs `mcp` when the command line asks for it, before the banner,
// history and events. Bare `mcp` with optional leading or trailing shared
// options is claimed; any other argument (such as `mcp info` or `mcp --help`)
// falls through so a folder named `mcp` and help queries keep working.
func mcpVerbMain(args []string) (int, bool) {
	lead, rest := scanLeadingSharedOptions(args)
	if len(rest) == 0 || rest[0] != mcpWord {
		return 0, false
	}
	tail, extra := scanLeadingSharedOptions(rest[1:])
	if len(extra) > 0 {
		return 0, false
	}
	opts := mergeLeadingSharedOpts(lead, tail)
	reply := func(reason, message string, jsonOut bool) int {
		return printAppCmdResponse(appCmdResponse{
			SchemaVersion: appCmdSchemaVersion,
			RequestID:     newRequestID(),
			Command:       mcpWord,
			Status:        "refused",
			Verdict:       appCmdVerdict("refused", 10),
			ExitCode:      10,
			Reason:        reason,
			Message:       message,
		}, jsonOut)
	}
	if opts.jsonBad != "" {
		return reply(reasonBadArgument, fmt.Sprintf("--json takes true or false, not %q", opts.jsonBad), true), true
	}
	if opts.eventsSeen {
		return reply(reasonBadArgument, "mcp does not write an event stream; remove --events", opts.jsonSeen && opts.jsonEnabled), true
	}
	if opts.jsonSeen {
		return reply(reasonUnsupportedJSON, "mcp speaks JSON-RPC on stdin/stdout and does not support --json; run filedo mcp without --json", opts.jsonEnabled), true
	}
	return mcpMain(opts.noHistory), true
}

// mcpMain serves until stdin ends and returns the exit code of the server.
func mcpMain(noHistory bool) int {
	// The statistics of the answers this server gives itself, not of one process (FILEDO-1682).
	callstat.BecomeResident("filedo", version, catalogWord)
	defer callstat.EndResident()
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
		cleanupStaleTempDirs(os.TempDir(), mcpTempPrefix, staleTempDirMaxAge, time.Now())
		stopDir, err = os.MkdirTemp("", ownerTempPattern(mcpTempPrefix))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: cannot start: %v\n", err)
		return 2
	}
	defer func() {
		if rerr := removeDirWithRetry(stopDir, tempDirRemoveRetry); rerr != nil {
			fmt.Fprintf(os.Stderr, "filedo mcp: cannot remove temp dir %s: %v\n", stopDir, rerr)
		}
	}()

	s := &mcpServer{exe: exe, stopDir: stopDir, out: out, slots: make(chan struct{}, mcpParallel), running: map[*mcpCall]bool{},
		spares: make(chan *mcpSpare, mcpSpares), restAfter: mcpRestAfter, emptyAfter: mcpEmptyAfter, noHistory: noHistory,
		gc: startSessionGC(sessionGCIdleAfter)}
	s.startSpares()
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

// ownerTempPattern names a temporary directory after the owning process and its
// start time so a later run can immediately reclaim directories left by dead
// processes without touching a still-running sibling of any age.
func ownerTempPattern(prefix string) string {
	o := thisRunOwner()
	if o.PID > 0 && o.PIDStart > 0 {
		return fmt.Sprintf("%sp%d-%s-*", prefix, o.PID, strconv.FormatInt(o.PIDStart, 36))
	}
	return prefix + "*"
}

// parseTempDirOwner extracts the owning process identity from a directory name
// created with ownerTempPattern. Legacy unmarked names return ok=false.
func parseTempDirOwner(name, prefix string) (runOwner, bool) {
	if len(name) <= len(prefix)+1 || !strings.EqualFold(name[:len(prefix)], prefix) {
		return runOwner{}, false
	}
	if name[len(prefix)] != 'p' && name[len(prefix)] != 'P' {
		return runOwner{}, false
	}
	parts := strings.Split(name[len(prefix)+1:], "-")
	if len(parts) != 3 || parts[2] == "" {
		return runOwner{}, false
	}
	pid, perr := strconv.Atoi(parts[0])
	start, serr := strconv.ParseInt(parts[1], 36, 64)
	if perr != nil || serr != nil || pid <= 0 || start <= 0 {
		return runOwner{}, false
	}
	return runOwner{PID: pid, PIDStart: start}, true
}

// cleanupStaleTempDirs removes abandoned temp directories matching prefix under
// root. Owner-tagged directories of dead processes go immediately; live-owner
// directories are kept regardless of age; unmarked legacy directories are
// removed only when older than maxAge and not held open.
func cleanupStaleTempDirs(root, prefix string, maxAge time.Duration, now time.Time) {
	if root == "" || prefix == "" {
		return
	}
	me := thisRunOwner()
	for _, fd := range findByPrefix(filepath.Join(root, prefix)) {
		if fd.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY == 0 ||
			fd.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			continue
		}
		name := windows.UTF16ToString(fd.FileName[:])
		if name == "." || name == ".." || len(name) < len(prefix) || !strings.EqualFold(name[:len(prefix)], prefix) {
			continue
		}
		if o, ok := parseTempDirOwner(name, prefix); ok {
			if o == me || o.otherAlive() {
				continue
			}
			_ = os.RemoveAll(filepath.Join(root, name))
			continue
		}
		modTime := time.Unix(0, fd.LastWriteTime.Nanoseconds())
		if now.Sub(modTime) <= maxAge {
			continue
		}
		_ = os.RemoveAll(filepath.Join(root, name))
	}
}

// removeDirWithRetry attempts to remove dir until it succeeds, disappears, or
// timeout elapses.
func removeDirWithRetry(dir string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		err := os.RemoveAll(dir)
		if err == nil {
			return nil
		}
		if _, statErr := os.Stat(dir); os.IsNotExist(statErr) {
			return nil
		}
		if time.Now().After(deadline) {
			return err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// shutdown asks every running child to stop and gives them mcpStopGrace; what is still there afterwards ends with
// the job when the server exits.
func (s *mcpServer) shutdown() {
	s.mu.Lock()
	s.stopping = true
	s.stopIdleTimer()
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
	s.gc.stop()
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
	s.gc.noteActivity()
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
				"capabilities":    mcpCapabilities(),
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
			"capabilities":      mcpCapabilities(),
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
			once := mcpWantsAnswerOnce(p.Meta)
			s.calls.Add(1)
			go func(t mcpTool) {
				defer s.calls.Done()
				defer s.unregister(call)
				result, err := s.call(call, t, arguments)
				if err != nil {
					s.sendFor(call, mcpErrorAnswer(m.ID, mcpInvalidParams, "Invalid params: "+err.Error(), nil), true)
					return
				}
				if once {
					mcpAnswerOnce(result)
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

// mcpCapabilities goes out with `initialize` and `server/discover`.
func mcpCapabilities() map[string]interface{} {
	return map[string]interface{}{
		"tools":        map[string]interface{}{},
		"experimental": map[string]interface{}{mcpMetaAnswerOnce: map[string]interface{}{}},
	}
}

// mcpWantsAnswerOnce is true only for the JSON value true.
func mcpWantsAnswerOnce(meta map[string]json.RawMessage) bool {
	var once bool
	return json.Unmarshal(meta[mcpMetaAnswerOnce], &once) == nil && once
}

// mcpAnswerOnce shortens the text of a result that carries its object. A failed call keeps its text: a client
// reads an error from content.
func mcpAnswerOnce(result map[string]interface{}) {
	if _, ok := result["structuredContent"]; !ok || result["isError"] != false {
		return
	}
	result["content"] = mcpText(mcpAnswerOnceText)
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
	started := time.Now()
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

	switch t.command {
	case "exists":
		res, err := s.callExists(c, line[1:])
		return inprocAnswer(line, started, res), err
	case "list":
		if result, answered := callSession(c, sessionList, line[1:]); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "query.processes":
		if result, answered := s.callProcesses(c, line[2:]); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "read-text":
		if result, answered := callSession(c, sessionReadText, line[1:]); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "info":
		if result, answered := callSession(c, sessionInfo, line); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "hash":
		if result, answered := callSession(c, sessionHash, line[1:]); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "archive.extract":
		if result, answered := callSession(c, sessionArchiveRead, line[1:]); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "replace-text":
		if result, answered := callSession(c, sessionReplaceText, line[1:]); answered {
			return inprocAnswer(line, started, result), nil
		}
	case "move":
		if t.name == "move" {
			if result, answered := callSession(c, sessionMove, line[1:]); answered {
				return inprocAnswer(line, started, result), nil
			}
		}
	}

	words := []string{"--json", "--stop-file", c.stopFile}
	if s.noHistory {
		words = append(words, "--no-history")
	}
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

// inprocAnswer records an answer the server gave inside its own process (FILEDO-1682)
// and returns it. A call with no answer (cancelled) is not counted.
func inprocAnswer(line []string, started time.Time, result map[string]interface{}) map[string]interface{} {
	if result != nil {
		exit := 0
		if bad, _ := result["isError"].(bool); bad {
			exit = 1
		}
		callstat.Inproc(line, started, exit)
	}
	return result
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
	return mcpAnswerResult(ans), nil
}

// callSession answers a call in-process with one of the functions shared with
// `filedo engine serve` (FILEDO-1604, FILEDO-1634, FILEDO-1636). answered false:
// a child answers.
func callSession(c *mcpCall, run sessionCall, args []string) (result map[string]interface{}, answered bool) {
	ans, answered, wasStopped := run(args, "", c.isCancelled)
	if !answered {
		return nil, false
	}
	if wasStopped || c.isCancelled() {
		return nil, true
	}
	return mcpAnswerResult(ans), true
}

// callProcesses answers `processes` in-process (FILEDO-1556) with the envelope of `filedo query processes ..
// --json`. answered false: a child answers instead - for the deep per-process probes (modules, threads) and
// for every failure, so that a refusal or an error is always the command's own.
func (s *mcpServer) callProcesses(c *mcpCall, args []string) (result map[string]interface{}, answered bool) {
	args, _ = stripQueryNoHist(args)
	parsed, err := parseQueryProcessArgs(args)
	if err != nil || parsed.modules || parsed.threads {
		return nil, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-c.cancel:
			cancel()
		case <-ctx.Done():
		}
	}()

	startedAt := time.Now()
	numbers := map[string]interface{}{}
	data, _, err := queryProcessesWith(ctx, args, func(key string, value interface{}) { numbers[key] = value })
	if c.isCancelled() {
		return nil, true
	}
	if err != nil {
		return nil, false
	}
	now := time.Now()
	status, reason := machineStatusAndReason(VerdictDone, 0, "", "", false)
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       "query processes",
		Status:        status,
		Verdict:       string(VerdictDone),
		Reason:        reason,
		ElapsedMs:     max(now.Sub(startedAt).Milliseconds(), 0),
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Next:          deriveDefaultNext(VerdictDone, 0, reason, "", nil),
		Numbers:       numbers,
		Data:          data,
	}), true
}

// mcpAnswerResult turns an envelope built in-process into the result of a call, as `call` does with the line
// of a child.
func mcpAnswerResult(ans machineAnswer) map[string]interface{} {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ans); err != nil {
		return mcpFailedCall(fmt.Sprintf("%s: cannot encode JSON answer: %v", ans.Command, err))
	}
	answer := bytes.TrimSpace(b.Bytes())
	code := ans.ExitCode
	return map[string]interface{}{
		"content":           mcpText(string(answer)),
		"structuredContent": json.RawMessage(answer),
		"isError":           code == 2 || code >= 10 || code < 0,
	}
}

func mcpText(text string) []map[string]interface{} {
	return []map[string]interface{}{{"type": "text", "text": text}}
}

func mcpFailedCall(message string) map[string]interface{} {
	return map[string]interface{}{"content": mcpText(message), "isError": true}
}
