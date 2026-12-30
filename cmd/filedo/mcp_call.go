//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Progress and cancellation of one `tools/call` (FILEDO-1003). Both use what the command already has: its events file
// (CLI-EVENT-STREAM, only read here) and its stop file.

const (
	mcpProgressEvery = 250 * time.Millisecond
	mcpKillAfter     = 10 * time.Second // a cancelled child still running then is ended by force
)

// mcpCall is one call from its request to its answer, waiting in line included.
type mcpCall struct {
	key    string          // the request id in one spelling
	token  json.RawMessage // the progress token; nil: the request asked for no progress
	cancel chan struct{}   // closed by the cancellation

	stopFile   string
	eventsFile string              // empty without a token
	clientInfo *agentMCPClientInfo // optional caller identity from initialize or _meta
	statTool   string              // top-level MCP tool name tracked by handle()
	inprocLine []string            // CLI line captured when answered in-process inside handle()

	// Guarded by the output mutex: nothing of a call is written once either is set.
	cancelled, finished bool
}

// mcpKey spells a request id one way, so a cancellation finds it.
func mcpKey(raw json.RawMessage) string {
	var v interface{}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&v) != nil {
		return ""
	}
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	return string(b)
}

// register opens a call. It runs in the reading loop, so a cancellation read next already finds it.
func (s *mcpServer) register(id, token json.RawMessage) *mcpCall {
	// The protocol allows a string or a number.
	if len(token) > 0 && token[0] != '"' && token[0] != '-' && (token[0] < '0' || token[0] > '9') {
		token = nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seq++
	name := filepath.Join(s.stopDir, strconv.Itoa(s.seq))
	c := &mcpCall{key: mcpKey(id), token: token, cancel: make(chan struct{}), stopFile: name + ".stop"}
	if token != nil {
		c.eventsFile = name + ".events"
	}
	s.running[c] = true
	return c
}

func (s *mcpServer) unregister(c *mcpCall) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.running, c)
	_ = os.Remove(c.stopFile)
	if c.eventsFile != "" {
		_ = os.Remove(c.eventsFile)
	}
}

// cancelCall handles `notifications/cancelled`. An unknown or answered request is left alone.
func (s *mcpServer) cancelCall(requestID json.RawMessage) {
	key := mcpKey(requestID)
	if key == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.running {
		if c.key != key {
			continue
		}
		s.outMu.Lock()
		if !c.finished && !c.cancelled {
			c.cancelled = true
			close(c.cancel)
			mcpCreateStopFile(c.stopFile)
		}
		s.outMu.Unlock()
	}
}

func mcpCreateStopFile(path string) {
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		fmt.Fprintf(os.Stderr, "filedo mcp: cannot create a stop file: %v\n", err)
	}
}

func (c *mcpCall) isCancelled() bool {
	select {
	case <-c.cancel:
		return true
	default:
		return false
	}
}

// followProgress turns the `progress` events of the child into notifications until the returned function is called,
// which reads what is left and returns when nothing more will be sent.
func (s *mcpServer) followProgress(c *mcpCall) (end func()) {
	if c.eventsFile == "" {
		return func() {}
	}
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		var (
			offset int64
			rest   []byte
			last   int64 = -1
		)
		read := func() {
			f, err := os.Open(c.eventsFile)
			if err != nil {
				return // the child has not made it yet
			}
			defer f.Close()
			if _, err := f.Seek(offset, io.SeekStart); err != nil {
				return
			}
			added, _ := io.ReadAll(f)
			offset += int64(len(added))
			rest = append(rest, added...)
			for {
				i := bytes.IndexByte(rest, '\n')
				if i < 0 {
					return
				}
				s.progress(c, rest[:i], &last)
				rest = rest[i+1:]
			}
		}
		ticker := time.NewTicker(mcpProgressEvery)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				read()
			case <-stop:
				read()
				return
			}
		}
	}()
	return func() {
		close(stop)
		<-done
	}
}

// progress sends one event line as a notification: bytes when the total size is known, else items. The protocol
// demands growth, so a value that does not exceed the last one sent is dropped.
func (s *mcpServer) progress(c *mcpCall, line []byte, last *int64) {
	var ev struct {
		Kind EventKind `json:"kind"`
		Data struct {
			DoneItems  int64  `json:"doneItems"`
			TotalItems int64  `json:"totalItems"`
			DoneBytes  int64  `json:"doneBytes"`
			TotalBytes int64  `json:"totalBytes"`
			Message    string `json:"message"`
		} `json:"data"`
	}
	if json.Unmarshal(line, &ev) != nil || ev.Kind != EventKindProgress {
		return
	}
	s.emitProgressNotification(c, last, ev.Data.DoneItems, ev.Data.TotalItems, ev.Data.DoneBytes, ev.Data.TotalBytes, ev.Data.Message)
}

func (s *mcpServer) emitProgressNotification(c *mcpCall, last *int64, doneItems, totalItems, doneBytes, totalBytes int64, message string) {
	if c == nil || c.token == nil {
		return
	}
	done, total := doneItems, totalItems
	if totalBytes > 0 {
		done, total = doneBytes, totalBytes
	}
	if done <= *last {
		return
	}
	*last = done
	params := map[string]interface{}{"progressToken": c.token, "progress": done}
	if total > 0 {
		params["total"] = total
	}
	if message != "" {
		params["message"] = message
	}
	s.sendFor(c, map[string]interface{}{"jsonrpc": "2.0", "method": "notifications/progress", "params": params}, false)
}
