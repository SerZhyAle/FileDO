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
)

// `filedo engine serve` (FILEDO-1628, FILEDO-1629, WINDOWS-FILE-ENGINE v0.1 rules 9, 13-16):
// resident stdio NDJSON engine session for Windows portfolio applications.
//
// Wire format: UTF-8 JSON objects, one per line terminated by `\n`, carrying
// `schemaVersion` (strict JSON integer 1). Stdout is reserved strictly for
// protocol lines; diagnostics go to stderr only. Zero TCP/UDP ports, zero
// elevation, kill-on-close Windows Job Object, isolated `FILEDO_STATE_DIR`
// inherited from host, default `nohist` per call.

const (
	engineWord               = "engine"
	engineServeSubword       = "serve"
	engineSchemaVersion      = 1
	engineDefaultIdleTimeout = 60 * time.Second
	engineEventsPollEvery    = 50 * time.Millisecond
	engineTempPrefix         = "filedo-engine-"
	engineMaxLineBytes       = 16 * 1024 * 1024
)

type engineCallRequest struct {
	SchemaVersion json.RawMessage `json:"schemaVersion"`
	Kind          string          `json:"kind"`
	RequestID     string          `json:"requestId"`
	Argv          []string        `json:"argv"`
	WorkingDir    string          `json:"workingDir"`
	StreamEvents  bool            `json:"streamEvents"`
	TimeoutMs     int64           `json:"timeoutMs"`
}

type engineEventFrame struct {
	SchemaVersion int             `json:"schemaVersion"`
	Kind          string          `json:"kind"`
	RequestID     string          `json:"requestId"`
	Event         json.RawMessage `json:"event"`
}

type engineActiveCall struct {
	req              engineCallRequest
	workDir          string
	startedAt        time.Time
	ctx              context.Context
	cancel           context.CancelFunc
	stopFile         string
	externalStopFile bool
	eventsFile       string
	externalEvents   bool
	cancelRequested  bool // guarded by engineServer.mu
	finished         bool // guarded by engineServer.outMu

	evMu             sync.Mutex
	sawDefectResult  bool
	sawDefectFinding bool
}

func (c *engineActiveCall) isCancelRequested(s *engineServer) bool {
	s.mu.Lock()
	v := c.cancelRequested
	s.mu.Unlock()
	return v
}

func (c *engineActiveCall) noteStreamEvent(raw []byte) {
	var ev struct {
		Kind string `json:"kind"`
		Data struct {
			Verdict string `json:"verdict"`
			Type    string `json:"type"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &ev) != nil {
		return
	}
	switch strings.ToLower(strings.TrimSpace(ev.Kind)) {
	case string(EventKindResult):
		if strings.EqualFold(strings.TrimSpace(ev.Data.Verdict), string(VerdictFailed)) {
			c.evMu.Lock()
			c.sawDefectResult = true
			c.evMu.Unlock()
		}
	case string(EventKindFinding):
		if isEngineDefectFindingType(ev.Data.Type) {
			c.evMu.Lock()
			c.sawDefectFinding = true
			c.evMu.Unlock()
		}
	}
}

func (c *engineActiveCall) hadPriorDefect() bool {
	c.evMu.Lock()
	v := c.sawDefectResult || c.sawDefectFinding
	c.evMu.Unlock()
	return v
}

func isEngineDefectFindingType(t string) bool {
	switch strings.ToLower(strings.TrimSpace(t)) {
	case "defect", "checksum-mismatch", "damaged-files", "fake-capacity",
		"corrupt-entry", "missing-file", "new-file", "mismatch":
		return true
	}
	return false
}

type engineQueuedWork struct {
	call    *engineActiveCall
	errResp map[string]interface{}
}

type engineEventTailer struct {
	path   string
	offset int64
}

func (t *engineEventTailer) poll() ([]json.RawMessage, error) {
	if t.path == "" {
		return nil, nil
	}
	f, err := os.Open(t.path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()

	if t.offset > 0 {
		if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
			return nil, err
		}
	}
	buf, err := io.ReadAll(f)
	if err != nil || len(buf) == 0 {
		return nil, err
	}
	lastNL := bytes.LastIndexByte(buf, '\n')
	if lastNL < 0 {
		// Incomplete trailing line: keep offset unchanged until `\n` arrives.
		return nil, nil
	}
	complete := buf[:lastNL+1]
	t.offset += int64(len(complete))

	var out []json.RawMessage
	for _, rawLine := range bytes.Split(complete, []byte{'\n'}) {
		line := bytes.TrimRight(rawLine, "\r")
		line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
		line = bytes.TrimSpace(line)
		if len(line) == 0 || !json.Valid(line) {
			continue
		}
		cp := make([]byte, len(line))
		copy(cp, line)
		out = append(out, json.RawMessage(cp))
	}
	return out, nil
}

type engineServer struct {
	exe         string
	stopDir     string
	ownsStopDir bool
	idleTimeout time.Duration
	cancelGrace time.Duration

	outMu sync.Mutex
	out   io.Writer

	mu             sync.Mutex
	stopping       bool
	seq            int
	spares         chan *engineSpare
	want           int
	warming        int
	busy           int
	spareIdleAfter time.Duration
	spareTimer     *time.Timer
	spareGen       int
	gc             *sessionGC

	activeCalls map[*engineActiveCall]bool
	queue       []engineQueuedWork
	queueNotify chan struct{}
	queueClosed bool
	pendingWork int
	callsWG     sync.WaitGroup
}

// engineVerbMain claims `filedo engine serve [options]` before banner, history
// and event setup. Non-matching forms (such as `engine`, `engine info`,
// `engine serve --help`, or `.\engine`) fall through unchanged.
func engineVerbMain(args []string) (int, bool) {
	lead, rest := scanLeadingSharedOptions(args)
	if len(rest) < 2 || !strings.EqualFold(rest[0], engineWord) || !strings.EqualFold(rest[1], engineServeSubword) {
		return 0, false
	}

	reply := func(reason, message string, jsonOut bool) int {
		return printAppCmdResponse(appCmdResponse{
			SchemaVersion: appCmdSchemaVersion,
			RequestID:     newRequestID(),
			Command:       engineWord + " " + engineServeSubword,
			Status:        "refused",
			Verdict:       appCmdVerdict("refused", 10),
			ExitCode:      10,
			Reason:        reason,
			Message:       message,
		}, jsonOut)
	}

	idleTimeout := engineDefaultIdleTimeout
	var tail leadingSharedOpts
	rem := rest[2:]
	// Let help queries fall through to the catalog help card.
	for _, tok := range rem {
		if tok == "--" {
			break
		}
		if isHelpWord(tok) || strings.EqualFold(tok, "help") {
			return 0, false
		}
	}

	for i := 0; i < len(rem); i++ {
		tok := rem[i]
		if tok == "--" {
			if i+1 < len(rem) {
				opts := mergeLeadingSharedOpts(lead, tail)
				return reply(reasonBadArgument, fmt.Sprintf("unexpected argument %q for engine serve", rem[i+1]), opts.jsonSeen && opts.jsonEnabled), true
			}
			break
		}
		lower := strings.ToLower(tok)
		switch {
		case lower == "--idle-timeout":
			if i+1 >= len(rem) {
				opts := mergeLeadingSharedOpts(lead, tail)
				return reply(reasonBadArgument, "--idle-timeout needs a positive duration", opts.jsonSeen && opts.jsonEnabled), true
			}
			d, err := time.ParseDuration(strings.TrimSpace(rem[i+1]))
			if err != nil || d <= 0 {
				opts := mergeLeadingSharedOpts(lead, tail)
				return reply(reasonBadArgument, fmt.Sprintf("--idle-timeout must be a positive duration, not %q", rem[i+1]), opts.jsonSeen && opts.jsonEnabled), true
			}
			idleTimeout = d
			i++
		case strings.HasPrefix(lower, "--idle-timeout="):
			val := tok[len("--idle-timeout="):]
			d, err := time.ParseDuration(strings.TrimSpace(val))
			if err != nil || d <= 0 {
				opts := mergeLeadingSharedOpts(lead, tail)
				return reply(reasonBadArgument, fmt.Sprintf("--idle-timeout must be a positive duration, not %q", val), opts.jsonSeen && opts.jsonEnabled), true
			}
			idleTimeout = d
		case isNoHistSwitch(tok):
			tail.noHistory = true
		case lower == quietFlag:
			tail.quiet = true
		case lower == "--events":
			if i+1 < len(rem) {
				i++
			}
			tail.eventsSeen = true
		case strings.HasPrefix(lower, "--events="):
			tail.eventsSeen = true
		default:
			if isFlag, enabled, invalid, badVal := parseOptionalJSONFlag(tok); isFlag {
				tail.jsonSeen = true
				tail.jsonEnabled = enabled
				if invalid && tail.jsonBad == "" {
					tail.jsonBad = badVal
				}
				continue
			}
			opts := mergeLeadingSharedOpts(lead, tail)
			return reply(reasonBadArgument, fmt.Sprintf("unknown option %q for engine serve", tok), opts.jsonSeen && opts.jsonEnabled), true
		}
	}

	opts := mergeLeadingSharedOpts(lead, tail)
	if opts.jsonBad != "" {
		return reply(reasonBadArgument, fmt.Sprintf("--json takes true or false, not %q", opts.jsonBad), true), true
	}
	if opts.eventsSeen {
		return reply(reasonBadArgument, "engine serve does not write an event file; remove --events", opts.jsonSeen && opts.jsonEnabled), true
	}
	if opts.jsonSeen {
		return reply(reasonUnsupportedJSON, "engine serve speaks NDJSON on stdin/stdout and does not support --json; run filedo engine serve without --json", opts.jsonEnabled), true
	}
	return engineServeMain(idleTimeout), true
}

func engineServeMain(idleTimeout time.Duration) int {
	signal.Reset(os.Interrupt, syscall.SIGTERM)
	// The statistics of the answers this server gives itself, not of one process (FILEDO-1682).
	callstat.BecomeResident("filedo", version, catalogWord)
	defer callstat.EndResident()
	out := os.Stdout
	os.Stdout = os.Stderr

	exe, err := os.Executable()
	if err == nil {
		err = engineJoinJob()
	}
	var stopDir string
	if err == nil {
		cleanupStaleTempDirs(os.TempDir(), engineTempPrefix, staleTempDirMaxAge, time.Now())
		stopDir, err = os.MkdirTemp("", ownerTempPattern(engineTempPrefix))
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot start: %v\n", err)
		return 2
	}
	defer func() {
		if rerr := removeDirWithRetry(stopDir, tempDirRemoveRetry); rerr != nil {
			fmt.Fprintf(os.Stderr, "filedo engine serve: cannot remove temp dir %s: %v\n", stopDir, rerr)
		}
	}()

	s := &engineServer{
		exe:            exe,
		stopDir:        stopDir,
		idleTimeout:    idleTimeout,
		cancelGrace:    engineStopGrace,
		out:            out,
		spares:         make(chan *engineSpare, engineSpares),
		spareIdleAfter: engineSpareIdleAfter,
		gc:             startSessionGC(sessionGCIdleAfter),
		activeCalls:    make(map[*engineActiveCall]bool),
		queueNotify:    make(chan struct{}, 1),
	}
	code := s.serve(os.Stdin, out)
	s.shutdown()
	return code
}

func (s *engineServer) ensureInit() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeCalls == nil {
		s.activeCalls = make(map[*engineActiveCall]bool)
	}
	if s.queueNotify == nil {
		s.queueNotify = make(chan struct{}, 1)
	}
	s.queueClosed = false
	if s.stopDir == "" && s.exe != "" {
		if dir, err := os.MkdirTemp("", ownerTempPattern(engineTempPrefix)); err == nil {
			s.stopDir = dir
			s.ownsStopDir = true
		} else {
			fmt.Fprintf(os.Stderr, "filedo engine serve: cannot create temp dir: %v\n", err)
		}
	}
}

func (s *engineServer) cleanupOwnedStopDir() {
	s.mu.Lock()
	var dir string
	if s.ownsStopDir && s.stopDir != "" {
		dir = s.stopDir
		s.stopDir = ""
		s.ownsStopDir = false
	}
	s.mu.Unlock()
	if dir != "" {
		if rerr := removeDirWithRetry(dir, tempDirRemoveRetry); rerr != nil {
			fmt.Fprintf(os.Stderr, "filedo engine serve: cannot remove temp dir %s: %v\n", dir, rerr)
		}
	}
}

func (s *engineServer) shutdown() {
	s.mu.Lock()
	s.stopping = true
	s.want = 0
	s.stopSpareTimer()
	s.trimSpares()
	s.mu.Unlock()

	s.cancelAllActive()
	s.closeQueue()
	s.callsWG.Wait()
	s.gc.stop()
	s.cleanupOwnedStopDir()
}

func (s *engineServer) enqueueWork(w engineQueuedWork) {
	s.mu.Lock()
	if s.queueClosed {
		s.mu.Unlock()
		if w.call != nil {
			s.unregisterCall(w.call)
		}
		return
	}
	s.queue = append(s.queue, w)
	s.pendingWork++
	notify := s.queueNotify
	s.mu.Unlock()
	if notify != nil {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
}

func (s *engineServer) popQueue() (engineQueuedWork, bool) {
	for {
		s.mu.Lock()
		if len(s.queue) > 0 {
			item := s.queue[0]
			s.queue[0] = engineQueuedWork{}
			s.queue = s.queue[1:]
			if len(s.queue) == 0 {
				s.queue = nil
			}
			s.mu.Unlock()
			return item, true
		}
		if s.queueClosed {
			s.mu.Unlock()
			return engineQueuedWork{}, false
		}
		notify := s.queueNotify
		s.mu.Unlock()
		<-notify
	}
}

func (s *engineServer) finishOneWork(idleWake chan<- struct{}) {
	s.mu.Lock()
	if s.pendingWork > 0 {
		s.pendingWork--
	}
	idle := s.pendingWork == 0
	s.mu.Unlock()
	if idle && idleWake != nil {
		select {
		case idleWake <- struct{}{}:
		default:
		}
	}
}

func (s *engineServer) pendingWorkCount() int {
	s.mu.Lock()
	n := s.pendingWork
	s.mu.Unlock()
	return n
}

func (s *engineServer) closeQueue() {
	s.mu.Lock()
	s.queueClosed = true
	notify := s.queueNotify
	s.mu.Unlock()
	if notify != nil {
		select {
		case notify <- struct{}{}:
		default:
		}
	}
}

func (s *engineServer) registerCall(c *engineActiveCall) {
	s.mu.Lock()
	if s.activeCalls == nil {
		s.activeCalls = make(map[*engineActiveCall]bool)
	}
	s.activeCalls[c] = true
	s.mu.Unlock()
}

func (s *engineServer) unregisterCall(c *engineActiveCall) {
	s.mu.Lock()
	delete(s.activeCalls, c)
	s.mu.Unlock()
	if c.cancel != nil {
		c.cancel()
	}
	if c.stopFile != "" && !c.externalStopFile {
		_ = os.Remove(c.stopFile)
	}
	if c.eventsFile != "" && !c.externalEvents {
		_ = os.Remove(c.eventsFile)
	}
}

func (s *engineServer) cancelByRequestID(reqID string) {
	reqID = strings.TrimSpace(reqID)
	if reqID == "" {
		return
	}
	s.mu.Lock()
	var targets []*engineActiveCall
	for c := range s.activeCalls {
		if c.req.RequestID == reqID && !c.cancelRequested {
			c.cancelRequested = true
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()

	for _, c := range targets {
		createEngineStopFile(c.stopFile)
		if c.cancel != nil {
			c.cancel()
		}
	}
}

func (s *engineServer) cancelAllActive() {
	s.mu.Lock()
	var targets []*engineActiveCall
	for c := range s.activeCalls {
		if !c.cancelRequested {
			c.cancelRequested = true
			targets = append(targets, c)
		}
	}
	s.mu.Unlock()

	for _, c := range targets {
		createEngineStopFile(c.stopFile)
		if c.cancel != nil {
			c.cancel()
		}
	}
}

func createEngineStopFile(path string) {
	if path == "" {
		return
	}
	if _, err := os.Stat(path); err == nil {
		return
	}
	if werr := os.WriteFile(path, nil, 0o600); werr != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot create stop file: %v\n", werr)
	}
}

type engineLineItem struct {
	line []byte
	err  error
}

// readBoundedLine reads one `\n`-terminated line up to maxBytes, returning a
// non-EOF error if the line exceeds maxBytes before `\n`.
func readBoundedLine(r *bufio.Reader, maxBytes int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if len(buf)+len(frag) > maxBytes {
				return nil, fmt.Errorf("request line exceeds %d bytes", maxBytes)
			}
			buf = append(buf, frag...)
			continue
		}
		if len(buf)+len(frag) > maxBytes {
			return nil, fmt.Errorf("request line exceeds %d bytes", maxBytes)
		}
		if len(buf) == 0 {
			out := make([]byte, len(frag))
			copy(out, frag)
			return out, err
		}
		buf = append(buf, frag...)
		return buf, err
	}
}

func (s *engineServer) serve(in io.Reader, out io.Writer) int {
	if out != nil {
		s.outMu.Lock()
		s.out = out
		s.outMu.Unlock()
	}
	s.ensureInit()
	defer s.cleanupOwnedStopDir()

	idle := s.idleTimeout
	if idle <= 0 {
		idle = engineDefaultIdleTimeout
	}

	idleWake := make(chan struct{}, 1)
	workerDone := make(chan struct{})
	s.callsWG.Add(1)
	go func() {
		defer s.callsWG.Done()
		defer close(workerDone)
		for {
			item, ok := s.popQueue()
			if !ok {
				return
			}
			if item.errResp != nil {
				s.writeFrame(item.errResp)
			} else if item.call != nil {
				s.executeCall(item.call)
			}
			s.finishOneWork(idleWake)
		}
	}()

	linesCh := make(chan engineLineItem, 1)
	go func() {
		defer close(linesCh)
		br := bufio.NewReaderSize(in, 64*1024)
		first := true
		for {
			line, err := readBoundedLine(br, engineMaxLineBytes)
			if first {
				first = false
				line = bytes.TrimPrefix(line, []byte("\xef\xbb\xbf"))
			}
			line = bytes.TrimRight(line, "\r\n")
			linesCh <- engineLineItem{line: line, err: err}
			if err != nil {
				return
			}
		}
	}()

	idleTimer := time.NewTimer(idle)
	defer idleTimer.Stop()
	idleC := idleTimer.C

	stopIdle := func() {
		if !idleTimer.Stop() {
			select {
			case <-idleTimer.C:
			default:
			}
		}
		idleC = nil
	}
	resetIdle := func() {
		stopIdle()
		idleTimer.Reset(idle)
		idleC = idleTimer.C
	}

	for {
		select {
		case <-idleWake:
			if s.pendingWorkCount() == 0 {
				resetIdle()
			}
		case <-idleC:
			if s.pendingWorkCount() > 0 {
				idleC = nil
				continue
			}
			s.closeQueue()
			<-workerDone
			return 0
		case item, ok := <-linesCh:
			if !ok {
				s.closeQueue()
				<-workerDone
				return 0
			}
			if len(bytes.TrimSpace(item.line)) > 0 {
				stopIdle()
				s.handleLine(item.line)
				if s.pendingWorkCount() == 0 {
					resetIdle()
				}
			}
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					s.closeQueue()
					<-workerDone
					return 0
				}
				fmt.Fprintf(os.Stderr, "filedo engine serve: reading stdin: %v\n", item.err)
				s.cancelAllActive()
				s.closeQueue()
				waitGrace := s.cancelGraceOrDefault() + 2*time.Second
				select {
				case <-workerDone:
				case <-time.After(waitGrace):
				}
				return 2
			}
		}
	}
}

func parseEngineSchemaVersion(raw json.RawMessage) (int, bool) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return 0, false
	}
	for i := 0; i < len(trimmed); i++ {
		if trimmed[i] < '0' || trimmed[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.Atoi(string(trimmed))
	if err != nil {
		return 0, false
	}
	return v, true
}

func (s *engineServer) handleLine(line []byte) {
	s.gc.noteActivity()
	var req engineCallRequest
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult("", engineWord+" "+engineServeSubword, "refused", 10, reasonBadArgument, "malformed JSON request frame"),
		})
		return
	}
	var trailing interface{}
	if err := dec.Decode(&trailing); err != io.EOF {
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult("", engineWord+" "+engineServeSubword, "refused", 10, reasonBadArgument, "malformed JSON request frame"),
		})
		return
	}

	ver, ok := parseEngineSchemaVersion(req.SchemaVersion)
	if !ok {
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult(req.RequestID, engineWord+" "+engineServeSubword, "refused", 10, reasonBadArgument, "schemaVersion must be integer 1"),
		})
		return
	}
	if ver != engineSchemaVersion {
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult(req.RequestID, engineWord+" "+engineServeSubword, "refused", 10, reasonUnsupported,
				fmt.Sprintf("unsupported schemaVersion %d; supported schemaVersion is %d", ver, engineSchemaVersion)),
		})
		return
	}

	kind := strings.ToLower(strings.TrimSpace(req.Kind))
	switch kind {
	case "":
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult(req.RequestID, engineWord+" "+engineServeSubword, "refused", 10, reasonBadArgument, "request kind is required"),
		})
		return
	case "cancel":
		// Act immediately on stdin without waiting behind active calls.
		s.cancelByRequestID(req.RequestID)
		return
	case "call":
	default:
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult(req.RequestID, engineWord+" "+engineServeSubword, "refused", 10, reasonUnsupported,
				fmt.Sprintf("unsupported request kind %q", req.Kind)),
		})
		return
	}

	if len(req.Argv) == 0 {
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult(req.RequestID, engineWord+" "+engineServeSubword, "refused", 10, reasonBadArgument, "argv must not be empty"),
		})
		return
	}
	if isForbiddenEngineCallArgv(req.Argv) {
		s.enqueueWork(engineQueuedWork{
			errResp: buildEngineErrorResult(req.RequestID, engineWord+" "+engineServeSubword, "refused", 10, reasonBadArgument, "recursive server invocation is not allowed"),
		})
		return
	}

	workDir := strings.TrimSpace(req.WorkingDir)
	if workDir != "" {
		fi, err := os.Stat(workDir)
		if err != nil || !fi.IsDir() {
			s.enqueueWork(engineQueuedWork{
				errResp: buildEngineErrorResult(req.RequestID, commandNameFromArgv(req.Argv), "not-proven", 11, "target-missing", "workingDir does not exist or is not a directory"),
			})
			return
		}
	}

	callCtx, cancel := context.WithCancel(context.Background())
	stopFile, extStop := extractFlagValueBeforeDoubleDash(req.Argv, "--stop-file")
	eventsFile, extEvents := extractFlagValueBeforeDoubleDash(req.Argv, "--events")
	allocStop, allocEvents := s.nextCallChannelFiles(!extStop, req.StreamEvents && !extEvents)
	if !extStop {
		stopFile = allocStop
	}
	if req.StreamEvents && !extEvents {
		eventsFile = allocEvents
	}

	c := &engineActiveCall{
		req:              req,
		workDir:          workDir,
		ctx:              callCtx,
		cancel:           cancel,
		stopFile:         stopFile,
		externalStopFile: extStop,
		eventsFile:       eventsFile,
		externalEvents:   extEvents,
	}
	// Register before enqueuing so an immediate cancel on the next stdin line finds it.
	s.registerCall(c)
	s.enqueueWork(engineQueuedWork{call: c})
}

func extractFlagValueBeforeDoubleDash(argv []string, flag string) (string, bool) {
	prefix := strings.ToLower(flag) + "="
	target := strings.ToLower(flag)
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			break
		}
		low := strings.ToLower(tok)
		if low == target {
			if i+1 < len(argv) {
				return argv[i+1], true
			}
			return "", true
		}
		if strings.HasPrefix(low, prefix) {
			return tok[len(prefix):], true
		}
	}
	return "", false
}

func (s *engineServer) nextCallChannelFiles(needStop, needEvents bool) (stopFile, eventsFile string) {
	if s.stopDir == "" || (!needStop && !needEvents) {
		return "", ""
	}
	s.mu.Lock()
	s.seq++
	n := s.seq
	dir := s.stopDir
	s.mu.Unlock()
	base := filepath.Join(dir, strconv.Itoa(n))
	if needStop {
		stopFile = base + ".stop"
	}
	if needEvents {
		eventsFile = base + ".events"
	}
	return stopFile, eventsFile
}

func (s *engineServer) executeCall(c *engineActiveCall) {
	defer s.unregisterCall(c)
	c.startedAt = time.Now()
	cmdName := commandNameFromArgv(c.req.Argv)

	if c.isCancelRequested(s) {
		s.emitMachineAnswerResultFor(c, engineStoppedAnswer(cmdName, c.startedAt))
		return
	}

	runCtx := c.ctx
	var cancelTimeout context.CancelFunc
	if c.req.TimeoutMs > 0 {
		runCtx, cancelTimeout = context.WithTimeout(c.ctx, time.Duration(c.req.TimeoutMs)*time.Millisecond)
		defer cancelTimeout()
	}

	if !c.req.StreamEvents || s.exe == "" {
		if ans, handled := tryInProcess(runCtx, c.req.Argv, c.workDir); handled {
			// A change that is on the disk says so: its function answers a stop that came in time
			// by itself.
			if c.isCancelRequested(s) && ans.Verdict != string(VerdictFailed) && !changesDisk(ans.Command) {
				s.emitMachineAnswerResultFor(c, engineStoppedAnswer(cmdName, c.startedAt))
				return
			}
			callstat.EngineInproc(c.req.Argv, c.startedAt, ans.ExitCode)
			s.emitMachineAnswerResultFor(c, ans)
			return
		}
	}
	s.runChildCall(runCtx, c)
}

func (s *engineServer) startEventTailer(c *engineActiveCall) func() {
	if !c.req.StreamEvents || c.eventsFile == "" {
		return func() {}
	}
	tailer := &engineEventTailer{path: c.eventsFile}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	drain := func() {
		events, err := tailer.poll()
		if err != nil {
			return
		}
		for _, raw := range events {
			c.noteStreamEvent(raw)
			s.writeEventFrame(c, raw)
		}
	}
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(engineEventsPollEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				drain()
			case <-stopCh:
				drain()
				return
			}
		}
	}()
	return func() {
		close(stopCh)
		<-doneCh
	}
}

func isForbiddenEngineCallArgv(argv []string) bool {
	_, rest := scanLeadingSharedOptions(argv)
	if len(rest) == 0 {
		return true
	}
	first := strings.ToLower(rest[0])
	if first == mcpWord || first == mcpSpareWord || first == engineSpareWord {
		return true
	}
	if first == engineWord && len(rest) >= 2 && strings.EqualFold(rest[1], engineServeSubword) {
		return true
	}
	return false
}

func commandNameFromArgv(argv []string) string {
	_, rest := scanLeadingSharedOptions(argv)
	if len(rest) == 0 {
		return ""
	}
	if strings.EqualFold(rest[0], "query") && len(rest) >= 2 {
		return "query " + strings.ToLower(rest[1])
	}
	return strings.ToLower(rest[0])
}

// stripInProcessWrapperFlags removes only safe non-mutating wrapper flags
// before `--`. Any other global flag returns ok=false so the child CLI handles
// it identically to a one-shot invocation.
func stripInProcessWrapperFlags(argv []string) (rest []string, ok bool) {
	out := make([]string, 0, len(argv))
	endOpts := false
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if !endOpts && tok == "--" {
			endOpts = true
			out = append(out, argv[i:]...)
			break
		}
		if !endOpts {
			low := strings.ToLower(tok)
			switch {
			case low == "--json" || low == "--json=true" || low == "--quiet" || isNoHistSwitch(tok):
				continue
			case low == "--json=false" || strings.HasPrefix(low, "--json=") ||
				low == "--events" || strings.HasPrefix(low, "--events=") ||
				low == "--stop-file" || strings.HasPrefix(low, "--stop-file=") ||
				low == "--items-from" || strings.HasPrefix(low, "--items-from=") ||
				low == "--dry-run" || low == "--plan-out" || strings.HasPrefix(low, "--plan-out=") ||
				low == "--turbo" || low == "--background" || low == "--verified" ||
				low == "--origin" || strings.HasPrefix(low, "--origin=") ||
				low == "--run-id" || strings.HasPrefix(low, "--run-id=") ||
				low == "--logon-task":
				return nil, false
			}
		}
		out = append(out, tok)
	}
	return out, true
}

func isRelativeEnginePath(p string) bool {
	if p == "" {
		return false
	}
	if filepath.IsAbs(p) || driveRootSpelling.MatchString(p) {
		return false
	}
	if strings.HasPrefix(p, `\\`) || strings.HasPrefix(p, `//`) {
		return false
	}
	return true
}

func engineTimeoutAnswer(command string, startedAt time.Time) machineAnswer {
	now := time.Now()
	return machineAnswer{
		SchemaVersion: engineSchemaVersion,
		Command:       command,
		Status:        "not-proven",
		Verdict:       string(VerdictNotProven),
		ExitCode:      2,
		Reason:        reasonTimeout,
		Message:       "call timed out",
		ElapsedMs:     max(now.Sub(startedAt).Milliseconds(), 0),
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Next:          deriveDefaultNext(VerdictNotProven, 2, reasonTimeout, "call timed out", nil),
	}
}

func engineStoppedAnswer(command string, startedAt time.Time) machineAnswer {
	now := time.Now()
	return machineAnswer{
		SchemaVersion: engineSchemaVersion,
		Command:       command,
		Status:        "stopped",
		Verdict:       string(VerdictStopped),
		ExitCode:      16,
		Reason:        "stopped",
		ElapsedMs:     max(now.Sub(startedAt).Milliseconds(), 0),
		StartedAt:     startedAt.UTC().Format(time.RFC3339Nano),
		FinishedAt:    now.UTC().Format(time.RFC3339Nano),
		Next:          deriveDefaultNext(VerdictStopped, 16, "stopped", "", nil),
	}
}

// tryInProcess executes reads, and the write of one small file, directly inside
// the resident server without mutating global CLI state or spawning child processes.
// A panic leaves the call to a child, which meets it again and reports it.
func tryInProcess(ctx context.Context, argv []string, workDir string) (ans machineAnswer, handled bool) {
	defer func() {
		if recover() != nil {
			ans, handled = machineAnswer{}, false
		}
	}()
	rest, ok := stripInProcessWrapperFlags(argv)
	if !ok || len(rest) == 0 {
		return machineAnswer{}, false
	}
	verb := strings.ToLower(rest[0])
	if contains(list_of_flags_for_find_text, verb) {
		return engineSessionCall(ctx, "find-text", sessionFindText, rest[1:], workDir)
	}
	switch verb {
	case "exists":
		paths, resolve, err := parseExistsArgs(rest[1:])
		if err != nil {
			return machineAnswer{}, false
		}
		if workDir != "" {
			resolved := make([]string, len(paths))
			for i, p := range paths {
				if isASCIILetter(p) {
					return machineAnswer{}, false
				}
				if isRelativeEnginePath(p) {
					resolved[i] = filepath.Join(workDir, p)
				} else {
					resolved[i] = p
				}
			}
			paths = resolved
		}
		startedAt := time.Now()
		ans, wasStopped := existsMachineAnswer(paths, resolve, func() bool { return ctx.Err() != nil })
		if wasStopped {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return engineTimeoutAnswer("exists", startedAt), true
			}
			return engineStoppedAnswer("exists", startedAt), true
		}
		return ans, true

	case "list":
		return engineSessionCall(ctx, "list", sessionList, rest[1:], workDir)
	case "read-text":
		return engineSessionCall(ctx, "read-text", sessionReadText, rest[1:], workDir)
	case "hash":
		return engineSessionCall(ctx, "hash", sessionHash, rest[1:], workDir)
	case "archive":
		return engineSessionCall(ctx, "archive", sessionArchiveRead, rest[1:], workDir)
	case "write-text", "writetext", "wtext":
		if !sessionWriteArgvPlain(argv) {
			return machineAnswer{}, false
		}
		return engineSessionCall(ctx, "write-text", sessionWriteText, rest[1:], workDir)
	case "replace-text":
		if !sessionReplaceArgvPlain(argv) {
			return machineAnswer{}, false
		}
		return engineSessionCall(ctx, "replace-text", sessionReplaceText, rest[1:], workDir)
	case "copy", "cp":
		return engineSessionCall(ctx, "auto-copy", sessionCopy, rest[1:], workDir)
	case "move":
		return engineSessionCall(ctx, "move", sessionMove, rest[1:], workDir)
	case "mkdir", "md":
		return engineSessionCall(ctx, "mkdir", sessionMkdir, rest[1:], workDir)
	case "delete":
		return engineSessionCall(ctx, "delete", sessionDelete, rest[1:], workDir)
	case "sizes":
		return engineSessionCall(ctx, "sizes", sessionSizes, rest[1:], workDir)

	case "query":
		if len(rest) < 2 || !strings.EqualFold(rest[1], "processes") {
			return machineAnswer{}, false
		}
		qArgs, _ := stripQueryNoHist(rest[2:])
		parsed, err := parseQueryProcessArgs(qArgs)
		if err != nil || parsed.modules || parsed.threads {
			return machineAnswer{}, false
		}
		startedAt := time.Now()
		numbers := map[string]interface{}{}
		data, _, err := queryProcessesWith(ctx, qArgs, func(key string, value interface{}) { numbers[key] = value })
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return engineTimeoutAnswer("query processes", startedAt), true
		}
		if err != nil {
			return machineAnswer{}, false
		}
		now := time.Now()
		status, reason := machineStatusAndReason(VerdictDone, 0, "", "", false)
		return machineAnswer{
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
		}, true
	}
	// `info <path>` begins with the word, `<path> info` with the target.
	return engineSessionCall(ctx, "info", sessionInfo, rest, workDir)
}

// changesDisk names the commands answered in process that change the disk.
func changesDisk(command string) bool {
	switch command {
	case "write-text", "copy", "auto-copy", "move", "replace-text", "mkdir", "delete":
		return true
	}
	return false
}

// engineSessionCall answers a call with one of the functions shared with
// `filedo mcp`; false: a child answers.
func engineSessionCall(ctx context.Context, command string, run sessionCall, args []string, workDir string) (machineAnswer, bool) {
	startedAt := time.Now()
	ans, answered, wasStopped := run(args, workDir, func() bool { return ctx.Err() != nil })
	if wasStopped {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return engineTimeoutAnswer(command, startedAt), true
		}
		return engineStoppedAnswer(command, startedAt), true
	}
	return ans, answered
}

func (s *engineServer) prepareChildArgs(argv []string, stopFile, eventsFile string) []string {
	hasJSON := false
	hasNoHist := false
	hasStopFile := false
	hasEvents := false
	endOpts := false
	for _, tok := range argv {
		if !endOpts && tok == "--" {
			endOpts = true
			continue
		}
		if endOpts {
			continue
		}
		low := strings.ToLower(tok)
		if low == "--json" || strings.HasPrefix(low, "--json=") {
			hasJSON = true
		} else if isNoHistSwitch(tok) {
			hasNoHist = true
		} else if low == "--stop-file" || strings.HasPrefix(low, "--stop-file=") {
			hasStopFile = true
		} else if low == "--events" || strings.HasPrefix(low, "--events=") {
			hasEvents = true
		}
	}

	skipGlobalChannelFlags := false
	_, rest := scanLeadingSharedOptions(argv)
	if len(rest) > 0 {
		if isProbeWord(rest[0]) {
			skipGlobalChannelFlags = true
		} else if e, _ := appCommandOf(rest); e != nil {
			skipGlobalChannelFlags = true
		}
	}

	prefix := make([]string, 0, 6)
	if !hasJSON {
		prefix = append(prefix, "--json")
	}
	if !hasNoHist {
		prefix = append(prefix, "--no-history")
	}
	if !hasStopFile && !skipGlobalChannelFlags && stopFile != "" {
		prefix = append(prefix, "--stop-file", stopFile)
	}
	if !hasEvents && !skipGlobalChannelFlags && eventsFile != "" {
		prefix = append(prefix, "--events", eventsFile)
	}
	out := make([]string, 0, len(prefix)+len(argv))
	out = append(out, prefix...)
	out = append(out, argv...)
	return out
}

func (s *engineServer) runChildCall(ctx context.Context, c *engineActiveCall) {
	cmdName := commandNameFromArgv(c.req.Argv)
	if s.exe == "" {
		s.writeResultFrame(c, buildEngineErrorResult(c.req.RequestID, cmdName, "not-proven", 2, "not-proven", "child executable path is not configured"))
		return
	}
	if c.isCancelRequested(s) {
		s.emitMachineAnswerResultFor(c, engineStoppedAnswer(cmdName, c.startedAt))
		return
	}
	childArgs := s.prepareChildArgs(c.req.Argv, c.stopFile, c.eventsFile)
	stopTail := s.startEventTailer(c)
	rawOut, exitCode, killed, err := s.runChild(ctx, childArgs, c.workDir, c.stopFile)
	// Always flush and stop the tailer before writing result so no event can follow result.
	stopTail()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) && !c.isCancelRequested(s) {
		s.emitMachineAnswerResultFor(c, engineTimeoutAnswer(cmdName, c.startedAt))
		return
	}
	if err != nil {
		if c.isCancelRequested(s) {
			s.emitCancelledOutcome(c, cmdName)
			return
		}
		s.writeResultFrame(c, buildEngineErrorResult(c.req.RequestID, cmdName, "not-proven", 2, "not-proven", fmt.Sprintf("child execution failed: %v", err)))
		return
	}

	answer := bytes.TrimSpace(rawOut)
	if i := bytes.LastIndexByte(answer, '\n'); i >= 0 {
		answer = bytes.TrimSpace(answer[i+1:])
	}
	if !bytes.HasPrefix(answer, []byte("{")) {
		if c.isCancelRequested(s) || killed {
			s.emitCancelledOutcome(c, cmdName)
			return
		}
		s.writeResultFrame(c, buildEngineErrorResult(c.req.RequestID, cmdName, "not-proven", 2, "not-proven", fmt.Sprintf("child exited with code %d and gave no JSON answer", exitCode)))
		return
	}
	if s.passChildAnswer(c, answer, cmdName, exitCode) {
		return
	}

	var frame map[string]interface{}
	dec := json.NewDecoder(bytes.NewReader(answer))
	dec.UseNumber()
	if derr := dec.Decode(&frame); derr != nil || frame == nil {
		if c.isCancelRequested(s) || killed {
			s.emitCancelledOutcome(c, cmdName)
			return
		}
		s.writeResultFrame(c, buildEngineErrorResult(c.req.RequestID, cmdName, "not-proven", 2, "not-proven", fmt.Sprintf("child exited with code %d and gave invalid JSON", exitCode)))
		return
	}
	var trailing interface{}
	if derr := dec.Decode(&trailing); derr != io.EOF {
		if c.isCancelRequested(s) || killed {
			s.emitCancelledOutcome(c, cmdName)
			return
		}
		s.writeResultFrame(c, buildEngineErrorResult(c.req.RequestID, cmdName, "not-proven", 2, "not-proven", fmt.Sprintf("child exited with code %d and gave trailing output", exitCode)))
		return
	}

	completeChildFrame(frame, c.req.RequestID, cmdName, exitCode)
	s.writeResultFrame(c, frame)
}

func (s *engineServer) emitCancelledOutcome(c *engineActiveCall, cmdName string) {
	if c.hadPriorDefect() {
		now := time.Now()
		s.writeResultFrame(c, map[string]interface{}{
			"schemaVersion": engineSchemaVersion,
			"kind":          "result",
			"requestId":     c.req.RequestID,
			"command":       cmdName,
			"status":        "defect",
			"verdict":       string(VerdictFailed),
			"exitCode":      1,
			"reason":        "defect",
			"message":       "defect recorded before cancellation",
			"elapsedMs":     max(now.Sub(c.startedAt).Milliseconds(), 0),
			"startedAt":     c.startedAt.UTC().Format(time.RFC3339Nano),
			"finishedAt":    now.UTC().Format(time.RFC3339Nano),
		})
		return
	}
	s.emitMachineAnswerResultFor(c, engineStoppedAnswer(cmdName, c.startedAt))
}

func projectUndoMetadata(frame map[string]interface{}) {
	rawUndo, ok := frame["undo"]
	if !ok || rawUndo == nil {
		return
	}
	uMap, ok := rawUndo.(map[string]interface{})
	if !ok {
		return
	}
	if _, hasAvail := frame["undoAvailable"]; !hasAvail {
		if avail, ok := uMap["available"].(bool); ok {
			frame["undoAvailable"] = avail
		}
	}
	if _, hasRunID := frame["undoRunId"]; !hasRunID {
		if id, ok := nonZeroJSONRunID(uMap["runId"]); ok {
			frame["undoRunId"] = id
		}
	}
}

func nonZeroJSONRunID(v interface{}) (interface{}, bool) {
	switch x := v.(type) {
	case json.Number:
		s := strings.TrimSpace(x.String())
		if s == "" || s == "0" || strings.ContainsAny(s, ".eE") {
			return nil, false
		}
		if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
			return x, true
		}
		return nil, false
	case int64:
		if x > 0 {
			return x, true
		}
	case int:
		if x > 0 {
			return x, true
		}
	case float64:
		if x > 0 && x == float64(int64(x)) {
			return int64(x), true
		}
	case string:
		s := strings.TrimSpace(x)
		if s != "" && s != "0" {
			return s, true
		}
	}
	return nil, false
}

func (s *engineServer) emitMachineAnswerResultFor(c *engineActiveCall, ans machineAnswer) {
	frame := map[string]interface{}{
		"schemaVersion": engineSchemaVersion,
		"kind":          "result",
		"requestId":     c.req.RequestID,
		"status":        ans.Status,
		"verdict":       ans.Verdict,
		"exitCode":      ans.ExitCode,
		"elapsedMs":     ans.ElapsedMs,
	}
	if ans.Command != "" {
		frame["command"] = ans.Command
	}
	if ans.Reason != "" {
		frame["reason"] = ans.Reason
	}
	if ans.Message != "" {
		frame["message"] = ans.Message
	}
	if ans.StartedAt != "" {
		frame["startedAt"] = ans.StartedAt
	}
	if ans.FinishedAt != "" {
		frame["finishedAt"] = ans.FinishedAt
	}
	if len(ans.Numbers) > 0 {
		frame["numbers"] = ans.Numbers
	}
	if len(ans.Artifacts) > 0 {
		frame["artifacts"] = ans.Artifacts
	}
	if ans.Undo != nil {
		frame["undo"] = ans.Undo
		frame["undoAvailable"] = ans.Undo.Available
		if ans.Undo.RunID > 0 {
			frame["undoRunId"] = ans.Undo.RunID
		}
	}
	if ans.Next != nil {
		frame["next"] = ans.Next
	}
	if len(ans.Items) > 0 {
		frame["items"] = ans.Items
	}
	if ans.MoreItems > 0 {
		frame["moreItems"] = ans.MoreItems
	}
	if len(ans.Data) > 0 {
		frame["data"] = ans.Data
	}
	if len(ans.FilesLeft) > 0 {
		frame["filesLeft"] = ans.FilesLeft
	}
	if len(ans.Reports) > 0 {
		frame["reports"] = ans.Reports
	}
	if ans.DetailFile != "" {
		frame["detailFile"] = ans.DetailFile
	}
	s.writeResultFrame(c, frame)
}

func buildEngineErrorResult(requestID, command, status string, exitCode int, reason, message string) map[string]interface{} {
	return map[string]interface{}{
		"schemaVersion": engineSchemaVersion,
		"kind":          "result",
		"requestId":     requestID,
		"command":       command,
		"status":        status,
		"verdict":       string(VerdictNotProven),
		"exitCode":      exitCode,
		"reason":        reason,
		"message":       message,
	}
}

func (s *engineServer) writeEventFrame(c *engineActiveCall, rawEvent json.RawMessage) {
	ev := engineEventFrame{
		SchemaVersion: engineSchemaVersion,
		Kind:          "event",
		RequestID:     c.req.RequestID,
		Event:         rawEvent,
	}
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(ev); err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot encode event frame: %v\n", err)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if c.finished {
		return
	}
	if _, err := s.out.Write(b.Bytes()); err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot write event frame: %v\n", err)
	}
}

func (s *engineServer) writeResultFrame(c *engineActiveCall, v interface{}) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot encode frame: %v\n", err)
		return
	}
	s.writeResultLine(c, b.Bytes())
}

// writeResultLine writes a call's one result frame, its line end included.
func (s *engineServer) writeResultLine(c *engineActiveCall, line []byte) {
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if c.finished {
		return
	}
	c.finished = true
	if _, err := s.out.Write(line); err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot write frame: %v\n", err)
	}
}

func (s *engineServer) writeFrame(v interface{}) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot encode frame: %v\n", err)
		return
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	if _, err := s.out.Write(b.Bytes()); err != nil {
		fmt.Fprintf(os.Stderr, "filedo engine serve: cannot write frame: %v\n", err)
	}
}
