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
	"filedo/gateway"
	"filedo/servwire"

	"golang.org/x/sys/windows"
)

// `filedo mcp` (FILEDO-1001): a Model Context Protocol server on stdin and stdout, one JSON-RPC message per line.
// It does no work itself except the pure reads `exists` (callExists), `processes` (callProcesses), and `list` of
// one local folder at depth 1, `read_text`, `file_info` and `checksum` of small local files, `read_archive` of small
// zip files, `replace_text` of one small local file, small local `copy`, and permanent one-file same-volume `move` (callSession): every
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
	mcpMetaClientInfo   = "io.modelcontextprotocol/clientInfo"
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
		"power shuts down, restarts, puts to sleep or wakes a computer, instead of shutdown, Restart-Computer or rundll32. " +
		"read_text reads text files and find_text searches inside them; read_archive reads files inside a zip without unpacking it. " +
		"list takes path globs in name (src/**/*.{ts,tsx}) and gitignore; find_text has the options of Grep: before/after, multiline, count, only-matching, offset, type and gitignore. " +
		"For shorter read_text and find_text answers pass compact and max-line-chars, and filter lines with include-line or exclude-line. " +
		"find_text caps answers by default (250 items / 48 KB) with truncated and nextOffset for offset paging (max-matches: 0 for all). " +
		"With host, single-host functions (reads, writes, delete, undo, compare, power) run on a configured remote computer over SSH (wait polls it back online) or on an Android device over adb (adb:<serial>, adb, or settings name; supports list, sizes, exists, file_info incl. device facts, read_text, checksum, processes, wait, copy, copy_batch, move, move_batch, delete, android_log, and android_packages; not compare). " +
		"With from-host and to-host, copy, move, copy_batch, move_batch and compare run across configured Windows SSH computers and local. " +
		"Pass background: true on copy, move, copy_batch, move_batch, delete, compare, checksum, sizes or find_text to run detached; use background_run to check, wait for, read result, stream stdout/stderr chunks (up to 64 KB), or cancel by id. " +
		"When enabled by the owner, run_program executes local external programs with separate args, stdin, env/secretEnv, timeouts, and optional background: true; run_chain links FileDO tools and external programs without a shell. " +
		"Use session to start (with slots/waitSeconds), list, inspect, read output, message, interrupt, stop managed local process sessions or query host resources. " +
		"Use agents to list active agents across projects and send, read or confirm coordination messages. " +
		"Use devices to list configured computers and Android devices with connectivity and lease state, or claim, release, renew and sweep device leases. " +
		"os_query, network, process_control, data, file_tools, archive, task and vm hold the other commands of this computer: pass action and args; action help lists the arguments of an action."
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

type mcpClientInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type mcpParams struct {
	ProtocolVersion string                     `json:"protocolVersion"`
	ClientInfo      *mcpClientInfo             `json:"clientInfo"`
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

	mu         sync.Mutex
	stopping   bool
	seq        int
	running    map[*mcpCall]bool // the calls not yet answered
	clientInfo *agentMCPClientInfo

	// The pool of children started ahead (mcp_spare_windows.go); mu guards all but the channel.
	spares      chan *mcpSpare
	spareTarget int           // 0: mcpSpares
	noSpares    bool          // the workers are the resident gateway's (FILEDO-1994)
	relay       *gatewayRelay // nil: the server works alone
	want        int           // spares the server aims to hold now
	warming     int           // spares being started
	busy        int           // children at work
	restAfter   time.Duration
	emptyAfter  time.Duration
	idle        *time.Timer
	idleGen     int
	gc          *sessionGC

	// Persistent SSH MCP client pool (FILEDO-1787), initialized lazily on first host call.
	remotePool        *remoteMCPPool
	remotePoolFactory func() *remoteMCPPool                  // test seam
	remoteXferFactory func() *remoteXferClientFactory        // test seam
	adbRunnerFactory  func(cfg remoteHostsConfig) *adbRunner // test seam
	remoteDone        chan struct{}                          // closed once in shutdown to cancel remote calls

	// Bounded per-session file-version cache for stale-write guards, initialized lazily under mu.
	versions *mcpVersionCache

	// Per-session read-only waiting-message hint tracker (AGENT-MESSAGES).
	agentNotes mcpAgentsNoteTracker

	// Stable per-server session identity for cross-session file activity hints.
	fileActivitySessionID string
	fileActivityProgram   string

	// Test-only seams for spawning the test binary as child CLI processes.
	childArgsPrefix  []string
	childBaseEnv     []string
	deviceOwnerPIDFn func() int // test seam for persistent device lease owner PID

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
		gc: startSessionGC(sessionGCIdleAfter), remoteDone: make(chan struct{})}
	s.initFileActivitySessionLocked()
	// Switched off, or in doubt, the server works alone (FILEDO-1994).
	if cfg, cerr := gateway.LoadConfig(); cerr == nil {
		if s.relay = newGatewayRelay(s, cfg); s.relay != nil {
			s.relay.start()
		}
	}
	s.startSpares()
	return s.serveStdio(os.Stdin)
}

func (s *mcpServer) initFileActivitySessionLocked() {
	if s.fileActivitySessionID != "" {
		return
	}
	base := resolveFileActivitySession()
	s.fileActivitySessionID = newMCPFileActivitySessionID(base.ID)
	s.fileActivityProgram = base.Program
}

func (s *mcpServer) activitySession(ci *agentMCPClientInfo) fileActivitySession {
	s.mu.Lock()
	s.initFileActivitySessionLocked()
	id := s.fileActivitySessionID
	prog := s.fileActivityProgram
	if ci == nil {
		ci = s.clientInfo
	}
	s.mu.Unlock()
	if ci != nil {
		if p := normalizeFileActivityProgram(ci.Name); p != "" {
			prog = p
		}
	}
	return fileActivitySession{ID: id, Program: prog}
}

func (s *mcpServer) serveStdio(in io.Reader) int {
	code := 0
	r := bufio.NewReader(in)
	for {
		line, rerr := r.ReadBytes('\n')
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
	pool := s.remotePool
	s.remotePool = nil
	if s.remoteDone != nil {
		select {
		case <-s.remoteDone:
		default:
			close(s.remoteDone)
		}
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
	if pool != nil {
		_ = pool.Close()
	}
	if s.relay != nil {
		s.relay.close()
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
			s.setClientInfo(p.ClientInfo)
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
			result := map[string]interface{}{"tools": mcpDescribeTools(mcpListedPrivOpsTools(mcpListedProgramTools(mcpListedTools(tools))))}
			if current {
				result["ttlMs"] = mcpListTTLMs
				result["cacheScope"] = "public"
			}
			s.reply(m.ID, current, result)
			return
		}
		for _, t := range mcpCallablePrivOpsTools(mcpCallableProgramTools(mcpCallableTools(tools))) {
			if t.name != p.Name {
				continue
			}
			started := time.Now()
			ci := mcpExtractMetaClientInfo(p.Meta)
			if ci == nil {
				ci = s.getClientInfo()
			}
			arguments, err := t.arguments(p.Arguments)
			if err != nil {
				s.recordMCPCallStat(t.name, mcpRawAction(t, p.Arguments), ci, nil, started, 1)
				s.fail(m.ID, mcpInvalidParams, "Invalid params: "+err.Error(), nil)
				return
			}
			action := mcpCallAction(t, arguments)
			call := s.register(m.ID, p.Meta["progressToken"])
			call.clientInfo = ci
			call.statTool = t.name
			once := mcpWantsAnswerOnce(p.Meta)
			s.calls.Add(1)
			go func(t mcpTool) {
				defer s.calls.Done()
				defer s.unregister(call)
				result, err := s.callWithAnswerOnce(call, t, arguments, once)
				if err != nil {
					s.recordMCPCallStat(t.name, action, ci, nil, started, 1)
					s.sendFor(call, mcpErrorAnswer(m.ID, mcpInvalidParams, "Invalid params: "+err.Error(), nil), true)
					return
				}
				if result == nil {
					return
				}
				exit := 0
				if bad, _ := result["isError"].(bool); bad {
					exit = 1
				}
				s.recordMCPCallStat(t.name, action, ci, call.inprocLine, started, exit)
				s.attachAgentMessagesNote(call, t.name, arguments, result, once)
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

func (s *mcpServer) setClientInfo(ci *mcpClientInfo) {
	if ci == nil {
		return
	}
	name := cleanIdentityToken(ci.Name)
	ver := cleanIdentityToken(ci.Version)
	if name == "" && ver == "" {
		return
	}
	s.mu.Lock()
	s.clientInfo = &agentMCPClientInfo{Name: name, Version: ver}
	s.mu.Unlock()
}

func (s *mcpServer) getClientInfo() *agentMCPClientInfo {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.clientInfo == nil {
		return nil
	}
	cp := *s.clientInfo
	return &cp
}

func mcpExtractMetaClientInfo(meta map[string]json.RawMessage) *agentMCPClientInfo {
	raw, ok := meta[mcpMetaClientInfo]
	if !ok {
		return nil
	}
	var ci mcpClientInfo
	if json.Unmarshal(raw, &ci) != nil {
		return nil
	}
	name := cleanIdentityToken(ci.Name)
	ver := cleanIdentityToken(ci.Version)
	if name == "" && ver == "" {
		return nil
	}
	return &agentMCPClientInfo{Name: name, Version: ver}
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
	return s.callWithAnswerOnce(c, t, arguments, false)
}

func (s *mcpServer) callWithAnswerOnce(c *mcpCall, t mcpTool, arguments map[string]json.RawMessage, wantAnswerOnce bool) (map[string]interface{}, error) {
	if t.group != nil {
		return s.callGroupTool(c, t, arguments, wantAnswerOnce)
	}
	if t.name == mcpBackgroundRunToolName {
		return s.callBackgroundRun(c, arguments, wantAnswerOnce)
	}
	if t.name == mcpScriptToolName {
		return s.callRunScript(c, arguments)
	}
	if t.name == mcpProgramToolName {
		return s.callRunProgram(c, arguments)
	}
	if t.name == mcpProgramChainToolName {
		return s.callRunChain(c, arguments)
	}
	if t.name == mcpPrivOpsToolName {
		return s.callPrivileged(c, arguments)
	}
	if t.name == mcpSessionToolName {
		return s.callSessionTool(c, arguments)
	}
	bg, arguments, err := extractMCPBackground(arguments)
	if err != nil {
		return nil, err
	}
	if bg {
		return s.startBackground(c, t, arguments)
	}
	fromHost, toHost, crossArgs, hasCross, err := extractMCPCrossHost(arguments)
	if err != nil {
		return nil, err
	}
	if hasCross {
		fromLocal := strings.EqualFold(fromHost, crossHostLocalName)
		toLocal := strings.EqualFold(toHost, crossHostLocalName)
		switch {
		case fromLocal && toLocal:
			arguments = crossArgs
		case !fromLocal && !toLocal && strings.EqualFold(fromHost, toHost):
			return s.callRemote(c, t, fromHost, crossArgs, wantAnswerOnce)
		default:
			return s.callCrossHost(c, t, fromHost, toHost, crossArgs)
		}
	}
	hostName, remoteArgs, hasHost, err := extractMCPHost(arguments)
	if err != nil {
		return nil, err
	}
	if hasHost {
		return s.callRemote(c, t, hostName, remoteArgs, wantAnswerOnce)
	}
	if isAndroidOnlyMCPTool(t.name) {
		return s.androidOnlyRefusal(t, ""), nil
	}
	if t.name == "write_text" {
		arguments = s.applyWriteTextVersionGuard("", arguments)
	}
	started := time.Now()
	line, cleanup, err := t.commandLine(arguments, s.stopDir)
	if errors.Is(err, errMcpUnknownArgument) {
		return nil, err
	}
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}
	defer cleanup()
	if t.command == "devices" && len(line) >= 2 && line[1] == "claim" {
		if ownerPID := s.persistentDeviceOwnerPID(); ownerPID > 0 {
			withOwner := make([]string, 0, len(line)+1)
			withOwner = append(withOwner, line[0], line[1], "--owner-pid="+strconv.Itoa(ownerPID))
			withOwner = append(withOwner, line[2:]...)
			line = withOwner
		}
	}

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
		return inprocAnswer(c, line, started, res), err
	case "list":
		if result, answered := callSession(c, sessionList, line[1:]); answered {
			return inprocAnswer(c, line, started, result), nil
		}
	case "find-text": // read-only, so its line carries nohist (FILEDO-1998)
		if c.eventsFile == "" { // a call that asked for progress is the child's, which reports it
			if result, answered := callSession(c, sessionFindText, line[1:]); answered {
				return inprocAnswer(c, line, started, result), nil
			}
		}
	case "sizes": // read-only, so its line carries nohist (FILEDO-1981)
		if result, answered := callSession(c, sessionSizes, line[1:]); answered {
			return inprocAnswer(c, line, started, result), nil
		}
	case "query.processes":
		if result, answered := s.callProcesses(c, line[2:]); answered {
			return inprocAnswer(c, line, started, result), nil
		}
	case "read-text":
		sess := s.activitySession(c.clientInfo)
		if result, answered := callSession(c, func(args []string, workDir string, cancelled func() bool) (machineAnswer, bool, bool) {
			return sessionReadTextWithSession(args, workDir, cancelled, sess)
		}, line[1:]); answered {
			s.recordToolVersionResult("", t.name, arguments, result, c.clientInfo)
			return inprocAnswer(c, line, started, result), nil
		}
	case "info":
		if result, answered := callSession(c, sessionInfo, line); answered {
			return inprocAnswer(c, line, started, result), nil
		}
	case "hash":
		if result, answered := callSession(c, sessionHash, line[1:]); answered {
			return inprocAnswer(c, line, started, result), nil
		}
	case "archive.extract":
		if result, answered := callSession(c, sessionArchiveRead, line[1:]); answered {
			return inprocAnswer(c, line, started, result), nil
		}
	case "replace-text":
		sess := s.activitySession(c.clientInfo)
		if result, answered := callSession(c, func(args []string, workDir string, cancelled func() bool) (machineAnswer, bool, bool) {
			return sessionReplaceTextWithSession(args, workDir, cancelled, sess)
		}, line[1:]); answered {
			s.recordToolVersionResult("", t.name, arguments, result, c.clientInfo)
			return inprocAnswer(c, line, started, result), nil
		}
	case "copy":
		if t.name == "copy" && c.eventsFile == "" {
			if result, answered := s.callSessionCopy(c, line); answered {
				s.recordToolVersionResult("", t.name, arguments, result, c.clientInfo)
				return inprocAnswer(c, line, started, result), nil
			}
		}
	case "move":
		if t.name == "move" {
			if result, answered := callSession(c, sessionMove, line[1:]); answered {
				s.recordToolVersionResult("", t.name, arguments, result, c.clientInfo)
				return inprocAnswer(c, line, started, result), nil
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
	ci := c.clientInfo
	if ci == nil {
		ci = s.getClientInfo()
	}
	sess := s.activitySession(ci)
	extraEnv := mcpChildExtraEnv(sess.ID, ci)
	out, code, err := s.runChildWithEnv(append(words, line...), extraEnv, c.cancel)
	endProgress()
	if err != nil {
		if errors.Is(err, errGatewayLost) {
			return mcpFailedCall(err.Error()), nil
		}
		return mcpFailedCall(fmt.Sprintf("filedo did not run: %v", err)), nil
	}
	answer := bytes.TrimSpace(out)
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	if !bytes.HasPrefix(answer, []byte("{")) || !json.Valid(answer) {
		return mcpFailedCall(fmt.Sprintf("filedo exited with code %d and gave no JSON answer", code)), nil
	}
	result := map[string]interface{}{
		"content":           mcpText(string(answer)),
		"structuredContent": json.RawMessage(answer),
		"isError":           code == 2 || code >= 10 || code < 0,
	}
	s.recordToolVersionResult("", t.name, arguments, result, ci)
	return result, nil
}

func (s *mcpServer) persistentDeviceOwnerPID() int {
	if s.deviceOwnerPIDFn != nil {
		if pid := s.deviceOwnerPIDFn(); pid > 0 {
			return pid
		}
	}
	if list, err := defaultAgentAncestors(os.Getpid()); err == nil {
		if idx, outcome := resolveAgentHostWalk(list); idx >= 0 && outcome == "resolved" && list[idx].PID > 0 {
			return int(list[idx].PID)
		}
	}
	return os.Getpid()
}

func mcpChildExtraEnv(sessionID string, ci *agentMCPClientInfo) []string {
	var env []string
	if id := cleanIdentityToken(sessionID); id != "" {
		env = append(env, fileActivitySessionHintEnv+"="+truncateUTF8Bytes(id, servwire.MaxFileActivitySessionBytes))
	}
	if ci != nil {
		name := cleanIdentityToken(ci.Name)
		ver := cleanIdentityToken(ci.Version)
		if name != "" || ver != "" {
			env = append(env,
				agentMCPClientNameEnv+"="+name,
				agentMCPClientVersionEnv+"="+ver,
			)
		}
	}
	return env
}

// inprocAnswer records an answer the server gave inside its own process (FILEDO-1682)
// and returns it. When handled inside handle() for a non-chain tool, the CLI line is
// attached to c so the single route:"mcp" record carries verb/options without double-counting.
// A call with no answer (cancelled) is not counted.
func inprocAnswer(c *mcpCall, line []string, started time.Time, result map[string]interface{}) map[string]interface{} {
	if result != nil {
		if c != nil && c.statTool != "" && c.statTool != mcpProgramChainToolName {
			c.inprocLine = line
			return result
		}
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

// callSessionCopy answers plain small local `copy` in-process and records the
// matching history entry when history is enabled (FILEDO-2004).
func (s *mcpServer) callSessionCopy(c *mcpCall, line []string) (result map[string]interface{}, answered bool) {
	ans, answered, wasStopped := sessionCopy(line[1:], "", c.isCancelled)
	if !answered {
		return nil, false
	}
	if wasStopped || c.isCancelled() {
		return nil, true
	}
	s.recordSessionCopyHistory(c, line, ans)
	return mcpAnswerResult(ans), true
}

func (s *mcpServer) recordSessionCopyHistory(c *mcpCall, line []string, ans machineAnswer) {
	if s.noHistory || copyArgsHaveNoHist(line[1:]) || ans.ExitCode != 0 {
		return
	}
	prog := s.exe
	if prog == "" {
		prog = "filedo"
	}
	fullArgs := append([]string{prog}, line...)
	hl := NewHistoryLogger(fullArgs)
	pos, _ := splitCopyPositionals(line[1:])
	target := ""
	if len(pos) >= 3 {
		target = summarizeTargetList(pos[:len(pos)-1])
	} else if len(pos) >= 1 {
		target = pos[0]
	}
	hl.SetCommand("auto-copy", target, "auto-copy")
	hl.ApplyOutcomeSnapshot(historyOutcomeSnapshot{
		command:      ans.Command,
		verdict:      Verdict(ans.Verdict),
		exitCode:     ans.ExitCode,
		reason:       ans.Reason,
		errorMessage: ans.Message,
		elapsedMs:    ans.ElapsedMs,
		hasElapsed:   true,
		numbers:      ans.Numbers,
		artifacts:    ans.Artifacts,
		undo:         ans.Undo,
		detailFile:   ans.DetailFile,
	})
	hl.SetSuccess()
	hl.Finish()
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

func (s *mcpServer) getRemotePool() (*remoteMCPPool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping {
		return nil, errors.New("the server is stopping")
	}
	if s.remotePool == nil {
		if s.remotePoolFactory != nil {
			s.remotePool = s.remotePoolFactory()
		} else {
			s.remotePool = newRemoteMCPPool(remoteMCPPoolOptions{})
		}
	}
	return s.remotePool, nil
}

func (s *mcpServer) remoteContext(c *mcpCall) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	if c.isCancelled() {
		cancel()
		return ctx, cancel
	}
	if s.remoteDone != nil {
		select {
		case <-s.remoteDone:
			cancel()
			return ctx, cancel
		default:
		}
	}
	go func() {
		select {
		case <-c.cancel:
			cancel()
		case <-s.remoteDone:
			cancel()
		case <-ctx.Done():
		}
	}()
	return ctx, cancel
}

const androidMCPToolList = "list, sizes, exists, file_info, read_text, checksum, copy, copy_batch, move, move_batch, delete, processes, wait, android_log, android_packages"

func isAndroidSupportedMCPTool(name string) bool {
	switch name {
	case "list", "sizes", "exists", "file_info", "read_text", "checksum",
		"copy", "copy_batch", "move", "move_batch", "delete", "processes", "wait",
		"android_log", "android_packages":
		return true
	}
	return false
}

func isAndroidOnlyMCPTool(name string) bool {
	return name == "android_log" || name == "android_packages"
}

func (s *mcpServer) androidOnlyRefusal(t mcpTool, hostName string) map[string]interface{} {
	cmdName := strings.ReplaceAll(t.command, ".", " ")
	if hostName == "" {
		msg := fmt.Sprintf("tool %q requires host naming an Android device (adb, adb:<serial>, or configured Android host name). Nothing was run locally.", t.name)
		return mcpAnswerResult(newADBMachineAnswer(cmdName, "", time.Now(), VerdictNotProven, 10, reasonBadArgument, msg, "", nil, map[string]interface{}{
			"tool": t.name,
		}, nil, 0))
	}
	msg := fmt.Sprintf("tool %q is supported only on Android devices over adb, not computer %q. Nothing was run remotely or locally.", t.name, hostName)
	return mcpAnswerResult(newADBMachineAnswer(cmdName, hostName, time.Now(), VerdictNotProven, 10, reasonBadArgument, msg, "", nil, map[string]interface{}{
		"host": hostName,
		"tool": t.name,
	}, nil, 0))
}

func (s *mcpServer) getADBRunner(cfg remoteHostsConfig) *adbRunner {
	if s.adbRunnerFactory != nil {
		return s.adbRunnerFactory(cfg)
	}
	return defaultADBRunnerFactory(cfg)
}

func (s *mcpServer) callAndroid(c *mcpCall, t mcpTool, cfg remoteHostsConfig, host remoteHost, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	if !isAndroidSupportedMCPTool(t.name) {
		msg := fmt.Sprintf("tool %q is not supported on Android device %q; supported Android functions: %s. Nothing was run locally.",
			t.name, host.Name, androidMCPToolList)
		return mcpAnswerResult(newADBMachineAnswer(t.command, host.Name, time.Now(), VerdictNotProven, 10, reasonBadArgument, msg, "", nil, map[string]interface{}{
			"host":           host.Name,
			"tool":           t.name,
			"supportedTools": androidMCPToolList,
		}, nil, 0)), nil
	}
	if err := t.validateRemoteArgsFor(arguments, true); err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, err
		}
		return mcpFailedCall(err.Error()), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	case <-s.remoteDone:
		return mcpFailedCall("the server is stopping"), nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	ctx, cancel := s.remoteContext(c)
	defer cancel()

	hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
	if hookRes.Refused {
		return mcpForeignDeviceLeaseRefusal(t.command, host.Name, hookRes.Warning), nil
	}

	runner := s.getADBRunner(cfg)
	var (
		ans     machineAnswer
		handled bool
	)
	if ans, handled = dispatchADBReadTool(ctx, runner, host, t.name, arguments); !handled {
		opt := adbWriteOptions{
			NoHistory:   s.noHistory,
			Origin:      "mcp",
			FullCommand: "mcp " + t.name + " --host " + host.Name,
			Command:     t.command,
		}
		ans, handled = dispatchADBWriteTool(ctx, runner, host, t.name, arguments, opt)
	}
	if !handled {
		msg := fmt.Sprintf("tool %q is not supported on Android device %q; supported Android functions: %s. Nothing was run locally.",
			t.name, host.Name, androidMCPToolList)
		return mcpAnswerResult(newADBMachineAnswer(t.command, host.Name, time.Now(), VerdictNotProven, 10, reasonBadArgument, msg, "", nil, nil, nil, 0)), nil
	}
	if c.isCancelled() {
		return nil, nil
	}
	hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
	ans.DeviceLeaseWarning = hookRes.Warning
	return mcpAnswerResult(ans), nil
}

func (s *mcpServer) callCrossHost(c *mcpCall, t mcpTool, fromHost, toHost string, arguments map[string]json.RawMessage) (map[string]interface{}, error) {
	if err := t.validateRemoteArgs(arguments); err != nil {
		if errors.Is(err, errMcpUnknownArgument) {
			return nil, err
		}
		return mcpFailedCall(err.Error()), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	case <-s.remoteDone:
		return mcpFailedCall("the server is stopping"), nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	pool, err := s.getRemotePool()
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}
	ctx, cancel := s.remoteContext(c)
	defer cancel()

	hookRes := runDeviceHostHookForHostNames(ctx, fromHost, toHost)
	if hookRes.Refused {
		return mcpForeignDeviceLeaseRefusal(t.command, crossHostLabelFor(fromHost, toHost), hookRes.Warning), nil
	}

	if t.name == "compare" {
		var src, dst string
		_ = json.Unmarshal(arguments["source"], &src)
		_ = json.Unmarshal(arguments["destination"], &dst)
		ans, _ := runCrossHostCompare(ctx, pool, crossHostCompareRequest{
			FromHost: fromHost,
			ToHost:   toHost,
			Source:   src,
			Target:   dst,
			ByHash:   mcpBoolOn(arguments["by-hash"]),
			Strict:   mcpBoolOn(arguments["strict"]),
		})
		if c.isCancelled() {
			return nil, nil
		}
		ans.DeviceLeaseWarning = hookRes.Warning
		return mcpAnswerResult(ans), nil
	}

	req := crossHostTransferRequest{
		Command:       t.name,
		FromHost:      fromHost,
		ToHost:        toHost,
		Replace:       mcpBoolOn(arguments["replace"]),
		CreateParents: mcpBoolOn(arguments["create-parents"]),
		VerifySha256:  mcpBoolOn(arguments["verify-sha256"]),
		Yes:           mcpBoolOn(arguments["yes"]),
		DryRun:        mcpBoolOn(arguments["dry-run"]),
		NoHistory:     s.noHistory,
		Origin:        "mcp",
		FullCommand:   fmt.Sprintf("mcp %s --from-host %s --to-host %s", t.name, fromHost, toHost),
	}
	if raw, ok := arguments["sources"]; ok {
		_ = json.Unmarshal(raw, &req.Sources)
	}
	if raw, ok := arguments["destination"]; ok {
		_ = json.Unmarshal(raw, &req.Destination)
	}
	if raw, ok := arguments["to"]; ok {
		_ = json.Unmarshal(raw, &req.To)
	}
	if raw, ok := arguments["items"]; ok {
		_ = json.Unmarshal(raw, &req.Items)
	}

	var xf *remoteXferClientFactory
	if s.remoteXferFactory != nil {
		xf = s.remoteXferFactory()
		defer xf.Close()
	}

	var onProgress crossHostProgressFunc
	if c.token != nil {
		var progMu sync.Mutex
		var last int64 = -1
		onProgress = func(doneItems, totalItems, doneBytes, totalBytes int64, msg string) {
			progMu.Lock()
			defer progMu.Unlock()
			s.emitProgressNotification(c, &last, doneItems, totalItems, doneBytes, totalBytes, msg)
		}
	}

	ans, _ := runCrossHostTransfer(ctx, pool, xf, req, onProgress)
	if c.isCancelled() {
		return nil, nil
	}
	ans.DeviceLeaseWarning = hookRes.Warning
	return mcpAnswerResult(ans), nil
}

func (s *mcpServer) callRemote(c *mcpCall, t mcpTool, hostName string, arguments map[string]json.RawMessage, wantAnswerOnce bool) (map[string]interface{}, error) {
	if s.remotePoolFactory == nil {
		cfg, cfgErr := loadRemoteHosts()
		if cfgErr != nil {
			return mcpFailedCall(cfgErr.Error()), nil
		}
		resolved, herr := cfg.resolveHost(hostName)
		if herr == nil && resolved.Kind == remoteHostKindAndroid {
			return s.callAndroid(c, t, cfg, resolved, arguments)
		}
		if herr == nil && resolved.Kind != remoteHostKindAndroid && isAndroidOnlyMCPTool(t.name) {
			return s.androidOnlyRefusal(t, resolved.Name), nil
		}
		if herr != nil && isADBHostSelector(hostName) {
			return mcpFailedCall(herr.Error()), nil
		}
	}

	var (
		probeMode bool
		absent    bool
		timeout   time.Duration
		poll      time.Duration
		err       error
	)
	if t.name == "wait" {
		probeMode, absent, timeout, poll, err = mcpParseRemoteWaitArgs(arguments)
		if err == nil && !probeMode {
			err = t.validateRemoteArgsFor(arguments, isADBHostSelector(hostName))
		}
	} else if err = t.validateRemoteArgs(arguments); err == nil {
		err = mcpForwardNameGlobs(t.name, arguments)
	}
	if errors.Is(err, errMcpUnknownArgument) {
		return nil, err
	}
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}

	select {
	case s.slots <- struct{}{}:
	case <-c.cancel:
		return nil, nil
	case <-s.remoteDone:
		return mcpFailedCall("the server is stopping"), nil
	}
	defer func() { <-s.slots }()
	if c.isCancelled() {
		return nil, nil
	}

	pool, err := s.getRemotePool()
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}
	host, err := pool.lookupHost(hostName)
	if err != nil {
		return mcpFailedCall(err.Error()), nil
	}
	if host.Kind == remoteHostKindAndroid {
		cfg, cfgErr := loadRemoteHosts()
		if cfgErr != nil {
			return mcpFailedCall(cfgErr.Error()), nil
		}
		// Slot is already held by callRemote; call Android directly via shared dispatch.
		if !isAndroidSupportedMCPTool(t.name) {
			msg := fmt.Sprintf("tool %q is not supported on Android device %q; supported Android functions: %s. Nothing was run locally.",
				t.name, host.Name, androidMCPToolList)
			return mcpAnswerResult(newADBMachineAnswer(t.command, host.Name, time.Now(), VerdictNotProven, 10, reasonBadArgument, msg, "", nil, map[string]interface{}{
				"host":           host.Name,
				"tool":           t.name,
				"supportedTools": androidMCPToolList,
			}, nil, 0)), nil
		}
		if t.name == "wait" {
			if verr := t.validateRemoteArgsFor(arguments, true); verr != nil {
				if errors.Is(verr, errMcpUnknownArgument) {
					return nil, verr
				}
				return mcpFailedCall(verr.Error()), nil
			}
		}
		ctx, cancel := s.remoteContext(c)
		defer cancel()
		hookRes := runDeviceHostHookForHost(ctx, &cfg, host)
		if hookRes.Refused {
			return mcpForeignDeviceLeaseRefusal(t.command, host.Name, hookRes.Warning), nil
		}
		runner := s.getADBRunner(cfg)
		ans, handled := dispatchADBReadTool(ctx, runner, host, t.name, arguments)
		if !handled {
			opt := adbWriteOptions{
				NoHistory:   s.noHistory,
				Origin:      "mcp",
				FullCommand: "mcp " + t.name + " --host " + host.Name,
				Command:     t.command,
			}
			ans, _ = dispatchADBWriteTool(ctx, runner, host, t.name, arguments, opt)
		}
		if c.isCancelled() {
			return nil, nil
		}
		hookRes = runDeviceHostHookPostADB(ctx, &cfg, host, ans.Host, hookRes)
		ans.DeviceLeaseWarning = hookRes.Warning
		return mcpAnswerResult(ans), nil
	}
	if isAndroidOnlyMCPTool(t.name) {
		return s.androidOnlyRefusal(t, host.Name), nil
	}

	ctx, cancel := s.remoteContext(c)
	defer cancel()

	if t.name == "wait" && probeMode {
		hookRes := runDeviceHostHookForHost(ctx, nil, host)
		if hookRes.Refused {
			return mcpForeignDeviceLeaseRefusal(t.command, host.Name, hookRes.Warning), nil
		}
		res := mcpRemoteWaitHost(ctx, c, pool, host.Name, absent, timeout, poll)
		attachMCPDeviceLeaseWarning(res, hookRes.Warning, wantAnswerOnce)
		return res, nil
	}

	isMutating := mcpRemoteIsMutating(t.name, arguments)
	started := time.Now()
	var targetSummary string
	var paramsSummary map[string]interface{}
	if isMutating {
		targetSummary = mcpRemoteWriteTargetSummary(t.name, arguments)
		paramsSummary = mcpRemoteWriteParamsSummary(t.name, arguments)
		if gerr := mcpRunRemoteReadOnlyGuard(ctx, host, pool, t.name, arguments); gerr != nil {
			if c.isCancelled() || errors.Is(gerr, context.Canceled) {
				return nil, nil
			}
			elapsedMs := max(time.Since(started).Milliseconds(), 0)
			code := failureExitCode(gerr)
			if code == 0 {
				code = 2
			}
			reason := jsonRefusalReason(gerr)
			_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
				Host:        host.Name,
				Command:     t.command,
				Target:      targetSummary,
				Operation:   t.name,
				FullCommand: "mcp " + t.name + " --host " + host.Name,
				Parameters:  paramsSummary,
				ExitCode:    code,
				Verdict:     string(VerdictNotProven),
				Reason:      reason,
				ErrorMsg:    gerr.Error(),
				ElapsedMs:   elapsedMs,
				NoHistory:   s.noHistory,
			})
			return mcpRemoteReadOnlyRefusalResult(host.Name, t.command, gerr, elapsedMs), nil
		}
	}

	hookRes := runDeviceHostHookForHost(ctx, nil, host)
	if hookRes.Refused {
		if isMutating {
			elapsedMs := max(time.Since(started).Milliseconds(), 0)
			_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
				Host:        host.Name,
				Command:     t.command,
				Target:      targetSummary,
				Operation:   t.name,
				FullCommand: "mcp " + t.name + " --host " + host.Name,
				Parameters:  paramsSummary,
				ExitCode:    10,
				Verdict:     string(VerdictNotProven),
				Reason:      reasonConflict,
				ErrorMsg:    hookRes.Warning.Message,
				ElapsedMs:   elapsedMs,
				NoHistory:   s.noHistory,
			})
		}
		return mcpForeignDeviceLeaseRefusal(t.command, host.Name, hookRes.Warning), nil
	}

	if t.name == "write_text" {
		arguments = s.applyWriteTextVersionGuard(host.Name, arguments)
	}
	res, err := s.remoteCallTool(ctx, pool, host.Name, t.name, arguments, !isMutating)
	elapsedMs := max(time.Since(started).Milliseconds(), 0)
	if c.isCancelled() || errors.Is(err, context.Canceled) {
		return nil, nil
	}
	if err != nil {
		if isMutating {
			var re *remoteMCPError
			if errors.As(err, &re) && re.Kind == remoteErrTransportDrop {
				dropAns := remoteUnknownDropMachineAnswer(t.command, host.Name, re)
				dropAns.ElapsedMs = elapsedMs
				dropAns.DeviceLeaseWarning = hookRes.Warning
				_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
					Host:        host.Name,
					Command:     t.command,
					Target:      targetSummary,
					Operation:   t.name,
					FullCommand: "mcp " + t.name + " --host " + host.Name,
					Parameters:  paramsSummary,
					Results: map[string]interface{}{
						"remoteState": remoteStateUnknown,
						"retried":     false,
					},
					Summary:   dropAns.Message,
					ExitCode:  dropAns.ExitCode,
					Verdict:   dropAns.Verdict,
					Reason:    dropAns.Reason,
					ErrorMsg:  dropAns.Message,
					ElapsedMs: elapsedMs,
					NoHistory: s.noHistory,
				})
				return mcpAnswerResult(dropAns), nil
			}
			cliErr := remoteMCPErrorToCLI(host.Name, err)
			code := failureExitCode(cliErr)
			if code == 0 {
				code = 2
			}
			reason := jsonRefusalReason(cliErr)
			_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
				Host:        host.Name,
				Command:     t.command,
				Target:      targetSummary,
				Operation:   t.name,
				FullCommand: "mcp " + t.name + " --host " + host.Name,
				Parameters:  paramsSummary,
				ExitCode:    code,
				Verdict:     string(VerdictNotProven),
				Reason:      reason,
				ErrorMsg:    err.Error(),
				ElapsedMs:   elapsedMs,
				NoHistory:   s.noHistory,
			})
		}
		return mcpFailedCall(err.Error()), nil
	}
	if isMutating {
		mcpRecordRemoteWriteOutcome(host.Name, t.command, t.name, targetSummary, paramsSummary, res, elapsedMs, s.noHistory)
	}
	result := mcpFormatRemoteResult(res, wantAnswerOnce)
	attachMCPDeviceLeaseWarning(result, hookRes.Warning, wantAnswerOnce)
	s.recordToolVersionResult(host.Name, t.name, arguments, result, c.clientInfo)
	return result, nil
}

func mcpRemoteIsMutating(toolName string, args map[string]json.RawMessage) bool {
	switch toolName {
	case "replace_text", "write_text", "copy", "move", "copy_batch", "move_batch", "delete":
		return true
	case "undo":
		_, hasRunID := args["run-id"]
		return hasRunID
	case "power":
		return mcpPowerAction(args) != "status"
	default:
		return false
	}
}

func mcpPowerAction(args map[string]json.RawMessage) string {
	var action string
	_ = json.Unmarshal(args["action"], &action)
	return action
}

func mcpRemoteWriteTargetSummary(toolName string, args map[string]json.RawMessage) string {
	switch toolName {
	case "replace_text", "delete":
		var paths []string
		_ = json.Unmarshal(args["paths"], &paths)
		return summarizeTargetList(paths)
	case "write_text":
		if raw, ok := args["writes"]; ok {
			var rows []struct {
				Path string `json:"path"`
			}
			if json.Unmarshal(raw, &rows) == nil && len(rows) > 0 {
				paths := make([]string, 0, len(rows))
				for _, r := range rows {
					paths = append(paths, r.Path)
				}
				return summarizeTargetList(paths)
			}
		}
		var path string
		_ = json.Unmarshal(args["path"], &path)
		return path
	case "copy", "move":
		var sources []string
		var dest, to string
		_ = json.Unmarshal(args["sources"], &sources)
		_ = json.Unmarshal(args["destination"], &dest)
		_ = json.Unmarshal(args["to"], &to)
		return fmt.Sprintf("%s -> %s", summarizeTargetList(sources), firstNonEmpty(dest, to))
	case "copy_batch", "move_batch":
		var items []mapFromRow
		if json.Unmarshal(args["items"], &items) == nil && len(items) > 0 {
			head := fmt.Sprintf("%s -> %s", items[0].Src, items[0].Dst)
			if len(items) > 1 {
				return fmt.Sprintf("%s (+%d more)", head, len(items)-1)
			}
			return head
		}
	case "undo":
		var runID int64
		if json.Unmarshal(args["run-id"], &runID) == nil && runID > 0 {
			return fmt.Sprintf("run %d", runID)
		}
		return "list"
	case "power":
		return mcpPowerAction(args)
	}
	return toolName
}

func mcpRemoteWriteParamsSummary(toolName string, args map[string]json.RawMessage) map[string]interface{} {
	params := map[string]interface{}{}
	addBool := func(argKey, outKey string) {
		if mcpBoolOn(args[argKey]) {
			params[outKey] = true
		}
	}
	addLineEndings := func() {
		var v string
		if json.Unmarshal(args["line-endings"], &v) == nil && v != "" {
			params["lineEndings"] = v
		}
	}
	switch toolName {
	case "replace_text":
		var pairs []json.RawMessage
		if json.Unmarshal(args["pairs"], &pairs) == nil && len(pairs) > 0 {
			params["pairCount"] = len(pairs)
		}
		addBool("regex", "regex")
		addLineEndings()
		addBool("dry-run", "dryRun")
	case "write_text":
		if raw, ok := args["writes"]; ok {
			var rows []json.RawMessage
			if json.Unmarshal(raw, &rows) == nil && len(rows) > 0 {
				params["fileCount"] = len(rows)
			}
		} else {
			var mode string
			if json.Unmarshal(args["mode"], &mode) == nil && mode != "" {
				params["mode"] = mode
			}
			var ev string
			if json.Unmarshal(args["expect-version"], &ev) == nil && ev != "" {
				params["expectVersion"] = ev
			}
		}
		addBool("create-parents", "createParents")
		addBool("if-changed", "ifChanged")
		addLineEndings()
	case "copy", "move":
		var dest, to string
		if json.Unmarshal(args["destination"], &dest) == nil && dest != "" {
			params["destination"] = dest
		} else if json.Unmarshal(args["to"], &to) == nil && to != "" {
			params["to"] = to
		}
		addBool("replace", "replace")
		addBool("yes", "yes")
		addBool("dry-run", "dryRun")
	case "copy_batch", "move_batch":
		var items []json.RawMessage
		if json.Unmarshal(args["items"], &items) == nil && len(items) > 0 {
			params["pairCount"] = len(items)
		}
		addBool("create-parents", "createParents")
		addBool("replace", "replace")
		addBool("verify-sha256", "verifySha256")
		addBool("yes", "yes")
		addBool("dry-run", "dryRun")
	case "delete":
		addBool("yes", "yes")
		addBool("dry-run", "dryRun")
		addBool("allow-missing", "allowMissing")
	case "undo":
		var runID int64
		if json.Unmarshal(args["run-id"], &runID) == nil && runID > 0 {
			params["runId"] = runID
		}
		var limit int
		if json.Unmarshal(args["limit"], &limit) == nil && limit > 0 {
			params["limit"] = limit
		}
		addBool("all", "all")
		addBool("dry-run", "dryRun")
	case "power":
		params["action"] = mcpPowerAction(args)
		for argKey, outKey := range map[string]string{"delay": "delay", "wake-after": "wakeAfter", "mac": "mac"} {
			var v string
			if json.Unmarshal(args[argKey], &v) == nil && v != "" {
				params[outKey] = v
			}
		}
		addBool("reopen-apps", "reopenApps")
		addBool("force", "force")
		addBool("yes", "yes")
	}
	return params
}

func mcpRunRemoteReadOnlyGuard(ctx context.Context, host remoteHost, pool *remoteMCPPool, toolName string, args map[string]json.RawMessage) error {
	if len(host.ReadOnly) == 0 {
		return nil
	}
	switch toolName {
	case "replace_text":
		var paths []string
		if err := json.Unmarshal(args["paths"], &paths); err != nil {
			return remoteGuardFailClosed(host, "replace-text", err.Error(), err)
		}
		return guardRemoteWildcardTargets(ctx, host, pool, "replace-text", false, paths...)
	case "write_text":
		if raw, ok := args["writes"]; ok {
			var rows []struct {
				Path string `json:"path"`
			}
			if err := json.Unmarshal(raw, &rows); err != nil {
				return remoteGuardFailClosed(host, "write-text", err.Error(), err)
			}
			paths := make([]string, 0, len(rows))
			for _, r := range rows {
				paths = append(paths, r.Path)
			}
			return guardRemoteWriteTargets(ctx, host, pool, "write-text", paths...)
		}
		var path string
		if err := json.Unmarshal(args["path"], &path); err != nil {
			return remoteGuardFailClosed(host, "write-text", err.Error(), err)
		}
		return guardRemoteWriteTargets(ctx, host, pool, "write-text", path)
	case "copy", "move":
		var sources []string
		var dest, to string
		if err := json.Unmarshal(args["sources"], &sources); err != nil {
			return remoteGuardFailClosed(host, toolName, err.Error(), err)
		}
		if raw, ok := args["destination"]; ok {
			if err := json.Unmarshal(raw, &dest); err != nil {
				return remoteGuardFailClosed(host, toolName, err.Error(), err)
			}
		}
		if raw, ok := args["to"]; ok {
			if err := json.Unmarshal(raw, &to); err != nil {
				return remoteGuardFailClosed(host, toolName, err.Error(), err)
			}
		}
		// Pass destination=firstNonEmpty(dest, to) so an existing remote folder at `to`
		// holding a read-only child matching basename(src) is caught before calling remote.
		return guardRemoteCopyMove(ctx, host, pool, toolName, sources, firstNonEmpty(dest, to), "", toolName == "move")
	case "copy_batch", "move_batch":
		var rows []mapFromRow
		if err := json.Unmarshal(args["items"], &rows); err != nil {
			return remoteGuardFailClosed(host, toolName, err.Error(), err)
		}
		isMove := toolName == "move_batch"
		op := "copy"
		if isMove {
			op = "move"
		}
		targets := make([]remoteReadOnlyTarget, 0, len(rows)*3)
		for _, r := range rows {
			if isMove {
				targets = append(targets, remoteReadOnlyTarget{
					Path: r.Src,
					Mode: remoteCheckAtOrUnderAndParent,
				})
			}
			targets = append(targets, remoteReadOnlyTarget{
				Path: r.Dst,
				Mode: remoteCheckAtOrUnder,
			})
			if strings.HasSuffix(r.Dst, `\`) || strings.HasSuffix(r.Dst, "/") {
				if base := remoteWindowsBase(r.Src); base != "" {
					targets = append(targets, remoteReadOnlyTarget{
						Path: joinRemoteWindowsPath(r.Dst, base),
						Mode: remoteCheckAtOrUnder,
					})
				}
			}
		}
		return guardRemoteReadOnly(ctx, host, pool, remoteReadOnlyRequest{
			Operation: op,
			Targets:   targets,
		})
	case "delete":
		var paths []string
		if err := json.Unmarshal(args["paths"], &paths); err != nil {
			return remoteGuardFailClosed(host, "delete", err.Error(), err)
		}
		return guardRemoteWildcardTargets(ctx, host, pool, "delete", true, paths...)
	case "undo":
		var runID int64
		if err := json.Unmarshal(args["run-id"], &runID); err != nil {
			return remoteGuardFailClosed(host, "undo", err.Error(), err)
		}
		return guardRemoteUndoRestore(ctx, host, pool, runID)
	default:
		return nil
	}
}

func mcpRemoteReadOnlyRefusalResult(hostName, op string, err error, elapsedMs int64) map[string]interface{} {
	var ro *remoteReadOnlyRefusalError
	if errors.As(err, &ro) {
		data := map[string]interface{}{
			"host":           ro.Host,
			"readOnlyFolder": ro.ReadOnlyFolder,
			"target":         ro.Target,
			"operation":      ro.Operation,
			"parentContains": ro.ParentContains,
			"wildcard":       ro.Wildcard,
		}
		if ro.ResolvedTarget != "" {
			data["resolvedTarget"] = ro.ResolvedTarget
		}
		return mcpAnswerResult(machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       op,
			Host:          ro.Host,
			Status:        "refused",
			Verdict:       string(VerdictNotProven),
			ExitCode:      10,
			Reason:        reasonRemoteReadOnly,
			Message:       ro.Message,
			ElapsedMs:     elapsedMs,
			Next: &outcomeNext{
				Retryable: false,
				Hint:      fmt.Sprintf("Remove %q from readOnly for remote computer %q in cli-settings.json to allow this operation.", ro.ReadOnlyFolder, ro.Host),
			},
			Data: data,
		})
	}
	code := failureExitCode(err)
	if code == 0 {
		code = 2
	}
	reason := jsonRefusalReason(err)
	status, normReason := machineStatusAndReason(VerdictNotProven, code, reason, "", false)
	return mcpAnswerResult(machineAnswer{
		SchemaVersion: SchemaVersion,
		Command:       op,
		Host:          hostName,
		Status:        status,
		Verdict:       string(VerdictNotProven),
		ExitCode:      code,
		Reason:        normReason,
		Message:       err.Error(),
		ElapsedMs:     elapsedMs,
		Next:          &outcomeNext{Retryable: false},
		Data: map[string]interface{}{
			"host":       hostName,
			"operation":  op,
			"failClosed": true,
		},
	})
}

func mcpRecordRemoteWriteOutcome(hostName, command, toolName, targetSummary string, paramsSummary map[string]interface{}, res remoteMCPResult, elapsedMs int64, noHistory bool) {
	var meta remoteAnswerMeta
	if len(res.StructuredContent) > 0 {
		_ = json.Unmarshal(res.StructuredContent, &meta)
	}
	if meta.Command == "" {
		meta.Command = command
	}
	if res.IsError && meta.ExitCode == 0 {
		meta.ExitCode = 2
	}
	if meta.Verdict == "" {
		if meta.ExitCode == 0 {
			meta.Verdict = string(VerdictDone)
		} else {
			meta.Verdict = string(VerdictNotProven)
		}
	}
	summary := meta.Message
	if summary == "" && (meta.ExitCode != 0 || len(res.StructuredContent) == 0) {
		summary = remoteContentText(res.Content)
	}
	errMsg := ""
	if meta.ExitCode != 0 {
		errMsg = summary
	}
	_ = recordRemoteWriteHistory(remoteWriteHistoryRecord{
		Host:        hostName,
		Command:     meta.Command,
		Target:      targetSummary,
		Operation:   toolName,
		FullCommand: "mcp " + toolName + " --host " + hostName,
		Parameters:  paramsSummary,
		Results:     meta.Numbers,
		Summary:     summary,
		ExitCode:    meta.ExitCode,
		Verdict:     meta.Verdict,
		Reason:      meta.Reason,
		ErrorMsg:    errMsg,
		ElapsedMs:   elapsedMs,
		NoHistory:   noHistory,
	})
}

func mcpFormatRemoteResult(res remoteMCPResult, wantAnswerOnce bool) map[string]interface{} {
	content := res.Content
	if res.AnswerOnceUsed && !wantAnswerOnce && len(res.StructuredContent) > 0 && !res.IsError {
		// pool.callTool asks capable remotes for answerOnce to save SSH bandwidth;
		// restore content when the local caller did not request answerOnce.
		content = mcpText(string(res.StructuredContent))
	} else if len(content) == 0 {
		if len(res.StructuredContent) > 0 {
			content = mcpText(string(res.StructuredContent))
		} else if res.IsError {
			content = mcpText(fmt.Sprintf("remote computer %q returned an error", res.Host))
		}
	}
	result := map[string]interface{}{
		"content": content,
		"isError": res.IsError,
	}
	if len(res.StructuredContent) > 0 {
		result["structuredContent"] = res.StructuredContent
	}
	return result
}

func mcpRemoteWaitHost(ctx context.Context, c *mcpCall, pool *remoteMCPPool, hostName string, absent bool, timeout, poll time.Duration) map[string]interface{} {
	cond := "host-online"
	if absent {
		cond = "host-absent"
	}
	start := waitNowFn()
	deadline := start.Add(timeout)
	attempts := 0
	var lastVersion string
	var lastErrMsg string

	makeAnswer := func(exitCode int, verdict Verdict, reason, message string, satisfied bool, next *outcomeNext) map[string]interface{} {
		now := waitNowFn()
		elapsed := now.Sub(start)
		if elapsed < 0 {
			elapsed = 0
		}
		data := map[string]interface{}{
			"host":      hostName,
			"condition": cond,
			"satisfied": satisfied,
			"attempts":  attempts,
			"elapsedMs": elapsed.Milliseconds(),
		}
		if lastVersion != "" {
			data["remoteVersion"] = lastVersion
		}
		if lastErrMsg != "" && !satisfied {
			data["lastError"] = lastErrMsg
		} else if absent && satisfied && lastErrMsg != "" {
			data["lastError"] = lastErrMsg
		}
		status, normReason := machineStatusAndReason(verdict, exitCode, reason, "", false)
		if next == nil {
			next = deriveDefaultNext(verdict, exitCode, normReason, "", nil)
		}
		return mcpAnswerResult(machineAnswer{
			SchemaVersion: SchemaVersion,
			Command:       "wait",
			Host:          hostName,
			Status:        status,
			Verdict:       string(verdict),
			ExitCode:      exitCode,
			Reason:        normReason,
			Message:       message,
			ElapsedMs:     elapsed.Milliseconds(),
			StartedAt:     start.UTC().Format(time.RFC3339Nano),
			FinishedAt:    now.UTC().Format(time.RFC3339Nano),
			Next:          next,
			Numbers:       map[string]interface{}{"attempts": attempts},
			Data:          data,
		})
	}

	for {
		if c.isCancelled() || ctx.Err() != nil {
			return nil
		}
		now := waitNowFn()
		remaining := deadline.Sub(now)
		if attempts > 0 && remaining <= 0 {
			break
		}
		attemptCtx := ctx
		var cancel context.CancelFunc
		if remaining > 0 {
			attemptCtx, cancel = context.WithTimeout(ctx, remaining)
		}
		attempts++
		probe, perr := pool.probe(attemptCtx, hostName)
		if cancel != nil {
			cancel()
		}
		if c.isCancelled() || ctx.Err() != nil {
			return nil
		}

		if !absent {
			if perr == nil {
				lastVersion = probe.Version
				lastErrMsg = ""
				return makeAnswer(0, VerdictDone, "", "", true, nil)
			}
			var re *remoteMCPError
			if errors.As(perr, &re) && (re.Kind == remoteErrUnknownHost || re.Kind == remoteErrNoFileDO || re.Kind == remoteErrNoMCP) {
				return mcpFailedCall(re.Message)
			}
			lastErrMsg = perr.Error()
		} else {
			if perr != nil {
				var re *remoteMCPError
				if errors.As(perr, &re) && (re.Kind == remoteErrUnreachable || re.Kind == remoteErrTransportDrop) {
					lastErrMsg = perr.Error()
					return makeAnswer(0, VerdictDone, "", "", true, nil)
				}
				if errors.Is(perr, context.DeadlineExceeded) {
					lastErrMsg = perr.Error()
					break
				}
				return mcpFailedCall(perr.Error())
			}
			lastVersion = probe.Version
			lastErrMsg = fmt.Sprintf("remote computer %q is still responding", hostName)
		}

		remaining = deadline.Sub(waitNowFn())
		if remaining <= 0 {
			break
		}
		sleepFor := poll
		if sleepFor > remaining {
			sleepFor = remaining
		}
		if !remoteWaitSleep(ctx, sleepFor) {
			return nil
		}
	}

	elapsed := waitNowFn().Sub(start)
	if elapsed < 0 {
		elapsed = 0
	}
	msg := fmt.Sprintf("timed out after %s waiting for remote computer %q (%s) after %d attempt(s)", formatWaitDuration(elapsed), hostName, cond, attempts)
	if lastErrMsg != "" {
		msg += ": " + lastErrMsg
	}
	return makeAnswer(2, VerdictNotProven, reasonTimeout, msg, false, &outcomeNext{
		Retryable:   true,
		AllowOption: "--timeout",
		Hint:        "Increase timeout or check the remote computer's SSH reachability and power state.",
	})
}
