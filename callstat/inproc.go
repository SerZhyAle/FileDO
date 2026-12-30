//go:build windows

package callstat

import (
	"encoding/json"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// A resident server (filedo mcp, filedo engine serve) lives for hours and answers
// many calls inside its own process (FILEDO-1682). Those answers have no process
// start, so their lines carry no process fields: no startMs, pid, parent or process
// counters. The server writes them from one background goroutine through a
// buffered queue; a full queue drops the line, so an answer never waits for the
// disk. Its sampler does not run: a resident process is not one call.

// RouteInproc marks a line of a call the resident server answered itself.
const (
	RouteInproc = "inproc"
	RouteEngine = "engine"
	RouteMCP    = "mcp"
)

const (
	inprocQueue       = 4096 // lines waiting for the disk; more are dropped
	inprocBatch       = 256  // lines written with one open of the file
	flushWait         = 2 * time.Second
	maxMCPToolBytes   = 48
	maxMCPActionBytes = 64
	maxMCPClientBytes = 64
	maxMCPVerBytes    = 48
)

// MCPCall describes one MCP tools/call handled by filedo mcp.
// Only canonical tool/action names and sanitized client identity are kept;
// Args is shaped through the catalog when the call was answered in-process.
type MCPCall struct {
	Tool          string
	Action        string
	Client        string
	ClientVersion string
	Args          []string // set only when answered in-process inside filedo mcp; shaped through catalog
	Started       time.Time
	Exit          int
}

// inprocLine is what a resident line holds: the line of a call without the process fields.
type inprocLine struct {
	V             int       `json:"v"`
	T             time.Time `json:"t"`
	Program       string    `json:"program"`
	Version       string    `json:"version"`
	Verb          string    `json:"verb,omitempty"`
	Options       []string  `json:"options,omitempty"`
	Exit          int       `json:"exit"`
	Ms            float64   `json:"ms"`
	Route         string    `json:"route"`
	Tool          string    `json:"tool,omitempty"`
	Action        string    `json:"action,omitempty"`
	Client        string    `json:"client,omitempty"`
	ClientVersion string    `json:"clientVersion,omitempty"`
}

type inprocItem struct {
	t    time.Time
	line inprocLine
}

// sink is the writer of one resident server.
type sink struct {
	ch      chan inprocItem
	stop    chan struct{}
	done    chan struct{}
	dir     string
	program string
	version string
	known   func(string) bool
}

var inproc atomic.Pointer[sink]

// BecomeResident is called when a resident server starts. It ends the process
// recorder of this process (no sampler, no line at exit) and, when the statistics
// are on, starts the writer of the in-process lines. known reports the catalog words.
func BecomeResident(program, version string, known func(string) bool) {
	if r := current.Swap(nil); r != nil {
		r.sampler.Stop()
	}
	if !SwitchedOn() {
		return
	}
	dir, err := Folder()
	if err != nil {
		return
	}
	s := &sink{
		ch: make(chan inprocItem, inprocQueue), stop: make(chan struct{}), done: make(chan struct{}),
		dir: dir, program: program, version: version, known: known,
	}
	go s.run()
	inproc.Store(s)
}

// Inproc records one call that the resident server answered itself. args is the
// command line of the call; only its catalog words are kept, never its arguments
// (rule R10). exit is 0 for an answer, 1 for an answer that says the call failed.
// It never blocks: when the queue is full the line is dropped.
func Inproc(args []string, started time.Time, exit int) {
	recordInproc(RouteInproc, args, started, exit)
}

// EngineInproc records one call answered in-process by filedo engine serve.
func EngineInproc(args []string, started time.Time, exit int) {
	recordInproc(RouteEngine, args, started, exit)
}

func recordInproc(route string, args []string, started time.Time, exit int) {
	s := inproc.Load()
	if s == nil {
		return
	}
	verb, options := shape(args, s.known)
	it := inprocItem{t: started, line: inprocLine{
		V: 1, T: started, Program: s.program, Version: s.version,
		Verb: verb, Options: options, Exit: exit, Ms: ms(time.Since(started)), Route: route,
	}}
	select {
	case s.ch <- it:
	default:
	}
}

// MCP records one MCP tools/call handled by filedo mcp. Unknown or malformed
// tool names are dropped; action, client and clientVersion are sanitized so no
// paths, arguments or control characters are ever written. It never blocks.
func MCP(c MCPCall) {
	s := inproc.Load()
	if s == nil {
		return
	}
	tool := strings.TrimSpace(c.Tool)
	if !mcpToolWord(tool) {
		return
	}
	action := strings.TrimSpace(c.Action)
	if !mcpActionWord(action) {
		action = ""
	}
	client := mcpClientToken(c.Client, maxMCPClientBytes)
	clientVer := mcpClientToken(c.ClientVersion, maxMCPVerBytes)
	var verb string
	var options []string
	if len(c.Args) > 0 {
		verb, options = shape(c.Args, s.known)
	}
	it := inprocItem{t: c.Started, line: inprocLine{
		V: 1, T: c.Started, Program: s.program, Version: s.version,
		Verb: verb, Options: options, Exit: c.Exit, Ms: ms(time.Since(c.Started)), Route: RouteMCP,
		Tool: tool, Action: action, Client: client, ClientVersion: clientVer,
	}}
	select {
	case s.ch <- it:
	default:
	}
}

func mcpToolWord(s string) bool {
	if len(s) == 0 || len(s) > maxMCPToolBytes {
		return false
	}
	if s[0] < 'a' || s[0] > 'z' {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func mcpActionWord(s string) bool {
	if len(s) == 0 || len(s) > maxMCPActionBytes || strings.Contains(s, "..") {
		return false
	}
	c0 := s[0]
	if !((c0 >= 'A' && c0 <= 'Z') || (c0 >= 'a' && c0 <= 'z') || (c0 >= '0' && c0 <= '9')) {
		return false
	}
	for i := 1; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func mcpClientToken(s string, maxBytes int) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	for _, r := range s {
		if r < 0x20 || r == 0x7f || r == '\\' {
			return ""
		}
	}
	if len(s) >= 2 && s[1] == ':' && ((s[0] >= 'A' && s[0] <= 'Z') || (s[0] >= 'a' && s[0] <= 'z')) {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	b := []byte(s)[:maxBytes]
	for len(b) > 0 && !utf8.Valid(b) {
		b = b[:len(b)-1]
	}
	return strings.TrimSpace(string(b))
}

// EndResident flushes the queued lines; the server calls it when its stdin ends. The
// wait is bounded, so a slow disk never holds the exit. A killed server loses its queue.
func EndResident() {
	s := inproc.Swap(nil)
	if s == nil {
		return
	}
	close(s.stop)
	select {
	case <-s.done:
	case <-time.After(flushWait):
	}
}

func (s *sink) run() {
	defer close(s.done)
	var batch []inprocItem
	for {
		select {
		case it := <-s.ch:
			batch = append(batch[:0], it)
			batch = s.take(batch)
			s.write(batch)
		case <-s.stop:
			for {
				batch = s.take(batch[:0])
				if len(batch) == 0 {
					return
				}
				s.write(batch)
			}
		}
	}
}

// take moves the lines already queued into batch, up to inprocBatch of them.
func (s *sink) take(batch []inprocItem) []inprocItem {
	for len(batch) < inprocBatch {
		select {
		case it := <-s.ch:
			batch = append(batch, it)
		default:
			return batch
		}
	}
	return batch
}

// write appends the lines, one file open for each day.
func (s *sink) write(batch []inprocItem) {
	for i := 0; i < len(batch); {
		day := batch[i].t.Format("20060102")
		var lines [][]byte
		j := i
		for ; j < len(batch) && batch[j].t.Format("20060102") == day; j++ {
			data, err := json.Marshal(batch[j].line)
			if err == nil {
				lines = append(lines, append(data, '\n'))
			}
		}
		_ = appendLines(s.dir, batch[i].t, lines)
		i = j
	}
}
