//go:build windows

package sessionhost

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const helperEnvVar = "GO_WANT_SESSIONHOST_HELPER"

func TestHelperProcess(t *testing.T) {
	mode := os.Getenv(helperEnvVar)
	if mode == "" {
		return
	}
	switch mode {
	case "env-dump":
		runHelperEnvDump()
	case "claude-fake":
		runHelperClaudeFake()
	case "codex-fake":
		runHelperCodexFake()
	case "acp-fake":
		runHelperACPFake()
	case "raw-fake":
		runHelperRawFake()
	case "spawn-grandchild":
		runHelperSpawnGrandchild()
	case "grandchild-sleep":
		time.Sleep(60 * time.Second)
	case "sibling-polite":
		runHelperSiblingPolite()
	case "host-server":
		runHelperHostServer()
	case "caller-start":
		runHelperCallerStart()
	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
	os.Exit(0)
}

func helperProfile(mode string, proto Protocol, extraArgs ...string) Profile {
	args := []string{"-test.run=^TestHelperProcess$"}
	if len(extraArgs) > 0 {
		args = append(args, "--")
		args = append(args, extraArgs...)
	}
	return Profile{
		Name:               "helper-" + mode,
		Program:            os.Args[0],
		Args:               args,
		Protocol:           proto,
		EnvAllow:           []string{helperEnvVar, "ALLOWED_OVERRIDE", "TEST_API_TOKEN", "LOG_LEVEL"},
		EnvStrip:           []string{"STRIP_ME"},
		InitTimeoutSeconds: 5,
	}
}

func isProcessAlive(pid uint32) bool {
	if pid == 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	if err := windows.GetExitCodeProcess(h, &code); err != nil {
		return false
	}
	return code == 259 // STILL_ACTIVE
}

func waitProcessDead(pid uint32, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !isProcessAlive(pid) {
			return true
		}
		time.Sleep(15 * time.Millisecond)
	}
	return !isProcessAlive(pid)
}

func runHelperEnvDump() {
	env := os.Environ()
	sort.Strings(env)
	for _, entry := range env {
		fmt.Println(entry)
	}
}

func runHelperRawFake() {
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		fmt.Printf("ECHO:%s\n", scanner.Text())
	}
}

func runHelperSiblingPolite() {
	fmt.Printf("SIBLING_PID=%d\n", os.Getpid())
	scanner := bufio.NewScanner(os.Stdin)
	for scanner.Scan() {
		fmt.Printf("SIBLING_ECHO:%s\n", scanner.Text())
	}
}

func runHelperSpawnGrandchild() {
	cmd := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$")
	cmd.Env = append(os.Environ(), helperEnvVar+"=grandchild-sleep")
	if err := cmd.Start(); err != nil {
		fmt.Fprintf(os.Stderr, "spawn grandchild failed: %v\n", err)
		os.Exit(3)
	}
	fmt.Printf("CHILD_PID=%d\n", os.Getpid())
	fmt.Printf("GRANDCHILD_PID=%d\n", cmd.Process.Pid)
	// Intentionally ignore stdin EOF so PoliteStop times out and TerminateJobObject must run.
	time.Sleep(60 * time.Second)
}

func emitHelperJSON(mu *sync.Mutex, v any) {
	data, err := json.Marshal(v)
	if err != nil {
		return
	}
	mu.Lock()
	defer mu.Unlock()
	fmt.Println(string(data))
}

func runHelperClaudeFake() {
	var outMu sync.Mutex
	sid := flagValueFromArgs(os.Args[1:], "--session-id")
	if sid == "" {
		sid = "claude-generated-id"
	}

	var mu sync.Mutex
	inTurn := false
	turnSeq := 0
	var midTurnNotes []string
	var activeCancel chan struct{}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var msg struct {
			Type      string `json:"type"`
			RequestID string `json:"request_id"`
			Message   struct {
				Content string `json:"content"`
			} `json:"message"`
			Request struct {
				Subtype string `json:"subtype"`
			} `json:"request"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &msg); err != nil {
			continue
		}

		switch msg.Type {
		case "control_request":
			if msg.Request.Subtype == "interrupt" {
				mu.Lock()
				ch := activeCancel
				activeCancel = nil
				inTurn = false
				mu.Unlock()
				if ch != nil {
					close(ch)
				}
				emitHelperJSON(&outMu, map[string]any{
					"type":       "control_response",
					"session_id": sid,
					"response": map[string]any{
						"subtype":    "success",
						"request_id": msg.RequestID,
					},
				})
				emitHelperJSON(&outMu, map[string]any{
					"type":        "result",
					"session_id":  sid,
					"stop_reason": "tool_use",
				})
			}
		case "user":
			content := msg.Message.Content
			mu.Lock()
			if inTurn {
				midTurnNotes = append(midTurnNotes, content)
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"type":       "user",
					"session_id": sid,
					"isReplay":   true,
					"message":    map[string]any{"role": "user", "content": content},
				})
				continue
			}
			inTurn = true
			turnSeq++
			thisTurn := turnSeq
			cancelCh := make(chan struct{})
			activeCancel = cancelCh
			midTurnNotes = nil
			mu.Unlock()

			if thisTurn == 1 {
				emitHelperJSON(&outMu, map[string]any{
					"type":       "system",
					"subtype":    "init",
					"session_id": sid,
				})
			}
			emitHelperJSON(&outMu, map[string]any{
				"type":       "assistant",
				"session_id": sid,
				"message":    map[string]any{"content": "TOOL_START:" + content},
			})

			if strings.Contains(content, "HOLD") {
				go func(base string, cch chan struct{}) {
					select {
					case <-cch:
						return
					case <-time.After(150 * time.Millisecond):
					}
					mu.Lock()
					if activeCancel != cch {
						mu.Unlock()
						return
					}
					notes := append([]string(nil), midTurnNotes...)
					midTurnNotes = nil
					inTurn = false
					activeCancel = nil
					mu.Unlock()

					reply := "DONE:" + base
					if len(notes) > 0 {
						reply += "|NOTES:" + strings.Join(notes, ";")
					}
					emitHelperJSON(&outMu, map[string]any{
						"type":       "assistant",
						"session_id": sid,
						"message":    map[string]any{"content": reply},
					})
					emitHelperJSON(&outMu, map[string]any{
						"type":        "result",
						"session_id":  sid,
						"stop_reason": "end_turn",
					})
				}(content, cancelCh)
			} else if strings.Contains(content, "WAIT_CANCEL") {
				// Stay in turn until interrupted.
			} else {
				mu.Lock()
				inTurn = false
				activeCancel = nil
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"type":       "assistant",
					"session_id": sid,
					"message":    map[string]any{"content": "REPLY:" + content},
				})
				emitHelperJSON(&outMu, map[string]any{
					"type":        "result",
					"session_id":  sid,
					"stop_reason": "end_turn",
				})
			}
		}
	}
}

func runHelperCodexFake() {
	var outMu sync.Mutex
	threadID := "thread-fake-001"

	var mu sync.Mutex
	turnSeq := 0
	activeTurnID := ""
	var steered []string
	var activeCancel chan struct{}

	extractInputText := func(raw json.RawMessage) string {
		var p struct {
			Input []struct {
				Text string `json:"text"`
			} `json:"input"`
		}
		_ = json.Unmarshal(raw, &p)
		var parts []string
		for _, item := range p.Input {
			parts = append(parts, item.Text)
		}
		return strings.Join(parts, " ")
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}

		switch req.Method {
		case "initialize":
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"userAgent": "codex-fake/1.0"},
			})
		case "initialized":
			// notification only
		case "thread/start":
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"thread": map[string]any{"id": threadID}},
			})
		case "turn/start":
			text := extractInputText(req.Params)
			mu.Lock()
			turnSeq++
			tid := fmt.Sprintf("turn-%d", turnSeq)
			activeTurnID = tid
			steered = nil
			cancelCh := make(chan struct{})
			activeCancel = cancelCh
			mu.Unlock()

			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"turn": map[string]any{"id": tid}},
			})
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/started",
				"params":  map[string]any{"turn": map[string]any{"id": tid}},
			})

			if strings.Contains(text, "HOLD") {
				go func(turnID, base string, cch chan struct{}) {
					select {
					case <-cch:
						return
					case <-time.After(150 * time.Millisecond):
					}
					mu.Lock()
					if activeTurnID != turnID {
						mu.Unlock()
						return
					}
					extra := append([]string(nil), steered...)
					steered = nil
					activeTurnID = ""
					activeCancel = nil
					mu.Unlock()
					emitHelperJSON(&outMu, map[string]any{
						"jsonrpc": "2.0",
						"method":  "item/completed",
						"params":  map[string]any{"text": "DONE:" + base + "|STEER:" + strings.Join(extra, ";")},
					})
					emitHelperJSON(&outMu, map[string]any{
						"jsonrpc": "2.0",
						"method":  "turn/completed",
						"params":  map[string]any{"turn": map[string]any{"id": turnID, "status": "completed"}},
					})
				}(tid, text, cancelCh)
			} else if strings.Contains(text, "WAIT_CANCEL") {
				// Stay working until turn/interrupt arrives.
			} else {
				mu.Lock()
				activeTurnID = ""
				activeCancel = nil
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"method":  "item/completed",
					"params":  map[string]any{"text": "REPLY:" + text},
				})
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"method":  "turn/completed",
					"params":  map[string]any{"turn": map[string]any{"id": tid, "status": "completed"}},
				})
			}
		case "turn/steer":
			var p struct {
				ExpectedTurnID string `json:"expectedTurnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			text := extractInputText(req.Params)
			mu.Lock()
			if activeTurnID == "" || p.ExpectedTurnID != activeTurnID {
				got := activeTurnID
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"error":   map[string]any{"code": -32001, "message": fmt.Sprintf("turn mismatch: expected %q active %q", p.ExpectedTurnID, got)},
				})
				continue
			}
			tid := activeTurnID
			steered = append(steered, text)
			mu.Unlock()
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"turnId": tid},
			})
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"method":  "item/completed",
				"params":  map[string]any{"type": "userMessage", "text": text},
			})
		case "turn/interrupt":
			var p struct {
				TurnID string `json:"turnId"`
			}
			_ = json.Unmarshal(req.Params, &p)
			mu.Lock()
			tid := p.TurnID
			if tid == "" {
				tid = activeTurnID
			}
			ch := activeCancel
			activeCancel = nil
			activeTurnID = ""
			mu.Unlock()
			if ch != nil {
				close(ch)
			}
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"method":  "turn/completed",
				"params":  map[string]any{"turn": map[string]any{"id": tid, "status": "interrupted"}},
			})
		}
	}
}

func runHelperACPFake() {
	var outMu sync.Mutex
	sid := "acp-fake-001"

	var mu sync.Mutex
	handoffActive := false
	handoffFirstID := json.RawMessage(nil)
	handoffFirstText := ""
	cancelActive := false
	cancelPromptID := json.RawMessage(nil)

	extractPrompt := func(raw json.RawMessage) string {
		var p struct {
			Prompt []struct {
				Text string `json:"text"`
			} `json:"prompt"`
		}
		_ = json.Unmarshal(raw, &p)
		var parts []string
		for _, item := range p.Prompt {
			parts = append(parts, item.Text)
		}
		return strings.Join(parts, " ")
	}

	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	for scanner.Scan() {
		var req struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
			continue
		}

		switch req.Method {
		case "initialize":
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"protocolVersion": 1},
			})
		case "session/new":
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result": map[string]any{
					"sessionId": sid,
					"configOptions": []map[string]any{
						{"id": "model"},
					},
				},
			})
		case "session/set_config_option":
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{},
			})
		case "session/prompt":
			text := extractPrompt(req.Params)
			mu.Lock()
			if handoffActive {
				firstID := handoffFirstID
				firstText := handoffFirstText
				handoffActive = false
				handoffFirstID = nil
				handoffFirstText = ""
				mu.Unlock()

				// Mimic agy acp response-slot handoff: first prompt returns end_turn
				// immediately while tool_call tc-1 remains in_progress.
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"id":      firstID,
					"result":  map[string]any{"stopReason": "end_turn"},
				})
				go func(secondID json.RawMessage, t1, t2 string) {
					time.Sleep(120 * time.Millisecond)
					emitHelperJSON(&outMu, map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "tool_call_update",
								"toolCallId":    "tc-1",
								"status":        "completed",
							},
						},
					})
					emitHelperJSON(&outMu, map[string]any{
						"jsonrpc": "2.0",
						"method":  "session/update",
						"params": map[string]any{
							"sessionId": sid,
							"update": map[string]any{
								"sessionUpdate": "agent_message_chunk",
								"content":       map[string]any{"text": "COMBINED:" + t1 + "|" + t2},
							},
						},
					})
					emitHelperJSON(&outMu, map[string]any{
						"jsonrpc": "2.0",
						"id":      secondID,
						"result":  map[string]any{"stopReason": "end_turn"},
					})
				}(append(json.RawMessage(nil), req.ID...), firstText, text)
				continue
			}

			if strings.Contains(text, "HOLD_HANDOFF") {
				handoffActive = true
				handoffFirstID = append(json.RawMessage(nil), req.ID...)
				handoffFirstText = text
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "tc-1",
							"status":        "in_progress",
						},
					},
				})
				continue
			}

			if strings.Contains(text, "HOLD_CANCEL") {
				cancelActive = true
				cancelPromptID = append(json.RawMessage(nil), req.ID...)
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call",
							"toolCallId":    "tc-2",
							"status":        "in_progress",
						},
					},
				})
				continue
			}
			mu.Unlock()

			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"method":  "session/update",
				"params": map[string]any{
					"sessionId": sid,
					"update": map[string]any{
						"sessionUpdate": "agent_message_chunk",
						"content":       map[string]any{"text": "REPLY:" + text},
					},
				},
			})
			emitHelperJSON(&outMu, map[string]any{
				"jsonrpc": "2.0",
				"id":      req.ID,
				"result":  map[string]any{"stopReason": "end_turn"},
			})
		case "session/cancel":
			mu.Lock()
			if cancelActive {
				pid := cancelPromptID
				cancelActive = false
				cancelPromptID = nil
				mu.Unlock()
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"method":  "session/update",
					"params": map[string]any{
						"sessionId": sid,
						"update": map[string]any{
							"sessionUpdate": "tool_call_update",
							"toolCallId":    "tc-2",
							"status":        "failed",
						},
					},
				})
				emitHelperJSON(&outMu, map[string]any{
					"jsonrpc": "2.0",
					"id":      pid,
					"result":  map[string]any{"stopReason": "cancelled"},
				})
			} else {
				mu.Unlock()
			}
		}
	}
}

func runHelperHostServer() {
	pipePath := os.Getenv("SESSIONHOST_TEST_PIPE")
	mutexName := os.Getenv("SESSIONHOST_TEST_MUTEX")
	idle := 10 * time.Second
	if raw := os.Getenv("SESSIONHOST_TEST_IDLE_MS"); raw != "" {
		if ms, err := strconv.Atoi(raw); err == nil {
			idle = time.Duration(ms) * time.Millisecond
		}
	}
	host, err := NewHost(HostOptions{
		PipePath:      pipePath,
		MutexName:     mutexName,
		IdleShutdown:  idle,
		StopGrace:     300 * time.Millisecond,
		ShutdownGrace: 300 * time.Millisecond,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper host init failed: %v\n", err)
		os.Exit(1)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := host.Run(ctx); err != nil && err != ErrHostAlreadyRunning {
		fmt.Fprintf(os.Stderr, "helper host run failed: %v\n", err)
		os.Exit(1)
	}
}

func runHelperCallerStart() {
	pipePath := os.Getenv("SESSIONHOST_TEST_PIPE")
	mutexName := os.Getenv("SESSIONHOST_TEST_MUTEX")
	profile := os.Getenv("SESSIONHOST_TEST_PROFILE")
	if profile == "" {
		profile = "raw"
	}
	auto := true
	client, err := NewClient(ClientOptions{
		PipePath:   pipePath,
		MutexName:  mutexName,
		AutoStart:  &auto,
		Executable: os.Args[0],
		StartArgs:  []string{"-test.run=^TestHelperProcess$"},
		ExtraEnv: []string{
			helperEnvVar + "=host-server",
			"SESSIONHOST_TEST_PIPE=" + pipePath,
			"SESSIONHOST_TEST_MUTEX=" + mutexName,
			"SESSIONHOST_TEST_IDLE_MS=15000",
		},
		StartTimeout: 4 * time.Second,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper caller client failed: %v\n", err)
		os.Exit(1)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	info, err := client.Start(ctx, StartRequest{
		Profile: profile,
		Title:   "survives-caller",
		Env: map[string]string{
			helperEnvVar: "raw-fake",
		},
	}, "caller", SenderRoleOwner)
	if err != nil {
		fmt.Fprintf(os.Stderr, "helper caller start failed: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(info.ID)
}
