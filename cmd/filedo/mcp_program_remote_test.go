//go:build windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type fakeRemoteCall struct {
	Host string
	Name string
	Args map[string]json.RawMessage
}

type fakePipeRemote struct {
	mu       sync.Mutex
	launches atomic.Int32
	calls    []fakeRemoteCall
	tools    []string
	onCall   func(host remoteHost, name string, args map[string]json.RawMessage) (map[string]interface{}, bool)
}

func (f *fakePipeRemote) record(host, name string, args map[string]json.RawMessage) {
	cp := make(map[string]json.RawMessage, len(args))
	for k, v := range args {
		cp[k] = append(json.RawMessage(nil), v...)
	}
	f.mu.Lock()
	f.calls = append(f.calls, fakeRemoteCall{Host: host, Name: name, Args: cp})
	f.mu.Unlock()
}

func (f *fakePipeRemote) callCount(tool string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	if tool == "" {
		return len(f.calls)
	}
	n := 0
	for _, c := range f.calls {
		if c.Name == tool {
			n++
		}
	}
	return n
}

func (f *fakePipeRemote) lastCall(tool string) (fakeRemoteCall, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i := len(f.calls) - 1; i >= 0; i-- {
		if tool == "" || f.calls[i].Name == tool {
			return f.calls[i], true
		}
	}
	return fakeRemoteCall{}, false
}

func (f *fakePipeRemote) newPool(t *testing.T, lookup func(string) (remoteHost, error)) *remoteMCPPool {
	t.Helper()
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		IdleTimeout: -1,
		Lookup:      lookup,
		Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
			f.launches.Add(1)
			inR, inW := io.Pipe()
			outR, outW := io.Pipe()
			done := make(chan struct{})
			proc := &remoteMCPProcess{
				stdin:  inW,
				stdout: outR,
				stderr: newRemoteStderrTail(1024),
				done:   done,
				kill: func() error {
					_ = inR.Close()
					_ = outW.Close()
					return nil
				},
			}
			go func() {
				defer close(done)
				defer outW.Close()
				enc := json.NewEncoder(outW)
				enc.SetEscapeHTML(false)
				r := bufio.NewReader(inR)
				for {
					line, err := r.ReadBytes('\n')
					if len(strings.TrimSpace(string(line))) > 0 {
						var req struct {
							ID     json.RawMessage `json:"id"`
							Method string          `json:"method"`
							Params struct {
								Name      string                     `json:"name"`
								Arguments map[string]json.RawMessage `json:"arguments"`
							} `json:"params"`
						}
						if json.Unmarshal(line, &req) != nil {
							continue
						}
						switch req.Method {
						case "initialize":
							_ = enc.Encode(map[string]interface{}{
								"jsonrpc": "2.0",
								"id":      req.ID,
								"result": map[string]interface{}{
									"protocolVersion": "2025-11-25",
									"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
									"serverInfo":      map[string]interface{}{"name": "filedo", "version": "2612291100"},
								},
							})
						case "notifications/initialized", "notifications/cancelled":
						case "ping":
							_ = enc.Encode(map[string]interface{}{
								"jsonrpc": "2.0",
								"id":      req.ID,
								"result":  map[string]interface{}{},
							})
						case "tools/list":
							list := make([]map[string]interface{}, 0, len(f.tools))
							for _, name := range f.tools {
								list = append(list, map[string]interface{}{"name": name})
							}
							_ = enc.Encode(map[string]interface{}{
								"jsonrpc": "2.0",
								"id":      req.ID,
								"result":  map[string]interface{}{"tools": list},
							})
						case "tools/call":
							f.record(host.Name, req.Params.Name, req.Params.Arguments)
							if f.onCall != nil {
								res, drop := f.onCall(host, req.Params.Name, req.Params.Arguments)
								if drop {
									return
								}
								_ = enc.Encode(map[string]interface{}{
									"jsonrpc": "2.0",
									"id":      req.ID,
									"result":  res,
								})
								continue
							}
							ans, _ := json.Marshal(map[string]interface{}{
								"schemaVersion": 1,
								"command":       req.Params.Name,
								"status":        "done",
								"verdict":       "Done",
								"exitCode":      0,
								"data":          map[string]interface{}{"ok": true},
							})
							_ = enc.Encode(map[string]interface{}{
								"jsonrpc": "2.0",
								"id":      req.ID,
								"result": map[string]interface{}{
									"content":           []map[string]interface{}{{"type": "text", "text": string(ans)}},
									"structuredContent": json.RawMessage(ans),
									"isError":           false,
								},
							})
						}
					}
					if err != nil {
						return
					}
				}
			}()
			return proc, nil
		},
		VersionProbe: func(context.Context, remoteHost) string { return "2612291100" },
	})
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func testMCPProgramRemoteServer(t *testing.T, noHistory bool, fake *fakePipeRemote) (*mcpServer, string) {
	t.Helper()
	s, stateDir, _ := testMCPProgramServer(t, noHistory)
	s.remotePoolFactory = func() *remoteMCPPool {
		return fake.newPool(t, resolveRemoteTarget)
	}
	t.Cleanup(func() {
		if s.remotePool != nil {
			_ = s.remotePool.Close()
		}
	})
	return s, stateDir
}

func testMCPProgramWriteSettings(t *testing.T, stateDir, leasesDir, foreignPolicy string, hosts []remoteHost) {
	t.Helper()
	devices := map[string]interface{}{}
	if leasesDir != "" {
		devices["leasesDir"] = leasesDir
	}
	if foreignPolicy != "" {
		devices["foreignHostPolicy"] = foreignPolicy
	}
	cfg := map[string]interface{}{
		"devices": devices,
		"hosts":   hosts,
	}
	data, err := json.Marshal(cfg)
	if err != nil {
		t.Fatalf("marshal cli-settings.json: %v", err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), data, 0o600); err != nil {
		t.Fatalf("write cli-settings.json: %v", err)
	}
}

func testCallMCPToolMap(t *testing.T, s *mcpServer, tool mcpTool, arguments map[string]interface{}) (map[string]interface{}, bool) {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	a, err := tool.arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.call(testMCPBgNewCall("1"), tool, a)
	if err != nil {
		t.Fatal(err)
	}
	rawSC, ok := res["structuredContent"].(json.RawMessage)
	if !ok {
		t.Fatalf("no structuredContent in %v", res)
	}
	var ans map[string]interface{}
	if err := json.Unmarshal(rawSC, &ans); err != nil {
		t.Fatal(err)
	}
	return ans, res["isError"].(bool)
}

func TestMcpProgramRemoteRefusesUnknownUnconfiguredAndAndroidBeforeNetwork(t *testing.T) {
	fake := &fakePipeRemote{tools: []string{"exists", "run_program", "run_chain", "background_run"}}
	s, stateDir := testMCPProgramRemoteServer(t, true, fake)
	progTool := mcpProgramTool()
	chainTool := mcpProgramChainTool()
	bgTool := mcpBackgroundRunTool()

	// 1. Local policy disabled refuses run_program and run_chain with host before any network I/O.
	testMCPProgramKey(t, "disabled")
	testMCPProgramWriteSettings(t, stateDir, "", "", []remoteHost{
		{Name: "BoxA", SSH: "boxa-alias", Kind: remoteHostKindWindows},
		{Name: "PhoneA", Serial: "SER-001", Kind: remoteHostKindAndroid},
	})
	for _, tc := range []struct {
		name string
		tool mcpTool
		args map[string]interface{}
	}{
		{"run_program", progTool, map[string]interface{}{"host": "BoxA", "program": "tool.exe"}},
		{"run_chain", chainTool, map[string]interface{}{"host": "BoxA", "steps": []map[string]interface{}{{"kind": "program", "program": "tool.exe"}}}},
	} {
		ans, isErr := testCallMCPToolMap(t, s, tc.tool, tc.args)
		if !isErr || ans["exitCode"] != float64(12) || ans["reason"] != reasonSwitchOff || ans["host"] != "BoxA" {
			t.Fatalf("disabled %s: got isErr=%v ans=%v", tc.name, isErr, ans)
		}
	}
	if fake.launches.Load() != 0 {
		t.Fatalf("disabled mode must not launch SSH, got %d", fake.launches.Load())
	}
	rawHist := string(rawTestHistory(t, stateDir))
	if !strings.Contains(rawHist, `"host":"BoxA"`) && !strings.Contains(rawHist, `"host": "BoxA"`) {
		t.Fatalf("expected host attribution in disabled refusal history, got %s", rawHist)
	}

	// 2. Unconfigured hosts refuse before network.
	testMCPProgramKey(t, "full-local")
	testMCPProgramWriteSettings(t, stateDir, "", "", nil)
	for _, tc := range []struct {
		name string
		tool mcpTool
		args map[string]interface{}
	}{
		{"run_program unconfigured", progTool, map[string]interface{}{"host": "Missing", "program": "tool.exe"}},
		{"run_chain unconfigured", chainTool, map[string]interface{}{"host": "Missing", "steps": []map[string]interface{}{{"kind": "program", "program": "tool.exe"}}}},
		{"background_run unconfigured", bgTool, map[string]interface{}{"host": "Missing", "id": 1}},
	} {
		ans, isErr := testCallMCPToolMap(t, s, tc.tool, tc.args)
		if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonBadArgument {
			t.Fatalf("%s: got isErr=%v ans=%v", tc.name, isErr, ans)
		}
	}

	// 3. Unknown host, bare adb, adb:<serial>, and configured kind:"android" all refuse before network.
	testMCPProgramWriteSettings(t, stateDir, "", "", []remoteHost{
		{Name: "BoxA", SSH: "boxa-alias", Kind: remoteHostKindWindows},
		{Name: "PhoneA", Serial: "SER-001", Kind: remoteHostKindAndroid},
	})
	for _, host := range []string{"NoSuchBox", "adb", "adb:SER-001", "PhoneA"} {
		for _, tc := range []struct {
			name string
			tool mcpTool
			args map[string]interface{}
		}{
			{"run_program", progTool, map[string]interface{}{"host": host, "program": "tool.exe"}},
			{"run_chain", chainTool, map[string]interface{}{"host": host, "steps": []map[string]interface{}{{"kind": "program", "program": "tool.exe"}}}},
			{"background_run", bgTool, map[string]interface{}{"host": host, "id": 1}},
		} {
			ans, isErr := testCallMCPToolMap(t, s, tc.tool, tc.args)
			if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonBadArgument {
				t.Fatalf("%s host=%q: got isErr=%v ans=%v", tc.name, host, isErr, ans)
			}
		}
	}
	if fake.launches.Load() != 0 {
		t.Fatalf("refused targets must not launch SSH, got %d", fake.launches.Load())
	}
}

func TestMcpProgramRemoteLeaseEnforcement(t *testing.T) {
	now := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	testHostHookSetNow(t, now)
	testHostHookSetProbe(t, func(pid int) (deviceLeaseProcessProbe, error) {
		if pid == 9001 {
			return deviceLeaseProcessProbe{Running: true, HasStart: true, StartedAt: now.Add(-5 * time.Minute), StartTicks: 111}, nil
		}
		return deviceLeaseProcessProbe{Running: false}, nil
	})
	t.Setenv("FILEDO_AGENT_ID", "sess-caller")
	testMCPProgramKey(t, "full-local")

	leasesDir := t.TempDir()
	claimedMs := now.Add(-10 * time.Minute).UnixMilli()
	oldSeenMs := now.Add(-2 * time.Minute).UnixMilli()

	// Note foreignHostPolicy is "warn", yet remote program gateway must still refuse fail-closed.
	hosts := []remoteHost{
		{Name: "BoxWarn", SSH: "boxwarn-alias", Kind: remoteHostKindWindows},
		{Name: "BoxReq", SSH: "boxreq-alias", Kind: remoteHostKindWindows, LeaseKey: "node:BoxReq"},
	}
	fake := &fakePipeRemote{tools: []string{"exists", "run_program", "run_chain", "background_run"}}
	s, _ := testMCPProgramRemoteServer(t, false, fake)
	testHostHookWriteSettings(t, leasesDir, devicesForeignHostPolicyWarn, hosts)

	progTool := mcpProgramTool()
	chainTool := mcpProgramChainTool()
	bgTool := mcpBackgroundRunTool()

	// 1. Foreign live holder refuses run_program, run_chain, and background_run even under warn policy.
	testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":             1,
		"id":                 "node:BoxWarn",
		"sessionId":          "sess-other",
		"ownerPid":           9001,
		"ownerPidStartTicks": 111,
		"reason":             "other-job",
		"claimedAt":          claimedMs,
		"lastSeenAt":         oldSeenMs,
	}, "node:BoxWarn")
	for _, tc := range []struct {
		name string
		tool mcpTool
		args map[string]interface{}
	}{
		{"run_program", progTool, map[string]interface{}{"host": "BoxWarn", "program": "tool.exe"}},
		{"run_chain", chainTool, map[string]interface{}{"host": "BoxWarn", "steps": []map[string]interface{}{{"kind": "program", "program": "tool.exe"}}}},
		{"background_run", bgTool, map[string]interface{}{"host": "BoxWarn", "id": 7}},
	} {
		ans, isErr := testCallMCPToolMap(t, s, tc.tool, tc.args)
		if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonConflict || ans["deviceLeaseWarning"] == nil {
			t.Fatalf("foreign lease %s: got isErr=%v ans=%v", tc.name, isErr, ans)
		}
	}

	// 2. owner-hold refuses fail-closed.
	testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":     1,
		"id":         "node:BoxWarn",
		"sessionId":  deviceLeaseOwnerHoldSession,
		"reason":     "manual-work",
		"claimedAt":  claimedMs,
		"lastSeenAt": oldSeenMs,
	}, "node:BoxWarn")
	ansHold, errHold := testCallMCPToolMap(t, s, progTool, map[string]interface{}{"host": "BoxWarn", "program": "tool.exe"})
	if !errHold || ansHold["exitCode"] != float64(10) || ansHold["reason"] != reasonConflict {
		t.Fatalf("owner-hold: got isErr=%v ans=%v", errHold, ansHold)
	}

	// 3. Required leaseKey missing lease file refuses fail-closed.
	ansMiss, errMiss := testCallMCPToolMap(t, s, progTool, map[string]interface{}{"host": "BoxReq", "program": "tool.exe"})
	if !errMiss || ansMiss["exitCode"] != float64(10) || ansMiss["reason"] != reasonConflict {
		t.Fatalf("missing required lease: got isErr=%v ans=%v", errMiss, ansMiss)
	}
	if data, _ := ansMiss["data"].(map[string]interface{}); data["leaseRequired"] != true {
		t.Fatalf("missing required lease should set data.leaseRequired=true, got %v", ansMiss)
	}

	// 4. Required leaseKey with unconfigured leasesDir refuses fail-closed.
	testHostHookWriteSettings(t, "", devicesForeignHostPolicyWarn, hosts)
	ansNoDir, errNoDir := testCallMCPToolMap(t, s, progTool, map[string]interface{}{"host": "BoxReq", "program": "tool.exe"})
	if !errNoDir || ansNoDir["exitCode"] != float64(10) || ansNoDir["reason"] != reasonConflict {
		t.Fatalf("unconfigured leasesDir for required lease: got isErr=%v ans=%v", errNoDir, ansNoDir)
	}
	if fake.launches.Load() != 0 {
		t.Fatalf("all lease refusals must precede SSH launch, got %d", fake.launches.Load())
	}

	// 5. Required leaseKey held by caller renews lastSeenAt atomically and forwards.
	testHostHookWriteSettings(t, leasesDir, devicesForeignHostPolicyWarn, hosts)
	ownPath := testHostHookWriteLease(t, leasesDir, map[string]interface{}{
		"schema":             1,
		"id":                 "node:BoxReq",
		"sessionId":          "sess-caller",
		"ownerPid":           9001,
		"ownerPidStartTicks": 111,
		"claimedAt":          claimedMs,
		"lastSeenAt":         oldSeenMs,
		"customTag":          "keep-me",
	}, "node:BoxReq")
	ansOK, errOK := testCallMCPToolMap(t, s, progTool, map[string]interface{}{"host": "BoxReq", "program": "tool.exe"})
	if errOK || ansOK["exitCode"] != float64(0) {
		t.Fatalf("caller lease should succeed, got isErr=%v ans=%v", errOK, ansOK)
	}
	rec := testHostHookReadLeaseMap(t, ownPath)
	if int64(rec["lastSeenAt"].(float64)) != now.UnixMilli() {
		t.Fatalf("caller lease lastSeenAt not renewed: got %v, want %d", rec["lastSeenAt"], now.UnixMilli())
	}
	if int64(rec["claimedAt"].(float64)) != claimedMs || rec["customTag"] != "keep-me" {
		t.Fatalf("caller lease lost metadata on renew: %v", rec)
	}
	if fake.callCount("run_program") != 1 {
		t.Fatalf("expected 1 forwarded run_program call, got %d", fake.callCount("run_program"))
	}
}

func TestMcpProgramRemoteReadOnlyGuardFailClosed(t *testing.T) {
	testMCPProgramKey(t, "full-local")
	hosts := []remoteHost{
		{Name: "BoxRO", SSH: "boxro-alias", Kind: remoteHostKindWindows, ReadOnly: []string{`D:\Protected`}},
	}
	var existsMode string
	fake := &fakePipeRemote{
		tools: []string{"exists", "run_program", "run_chain"},
		onCall: func(_ remoteHost, name string, args map[string]json.RawMessage) (map[string]interface{}, bool) {
			if name == "exists" {
				if existsMode == "error" {
					return map[string]interface{}{
						"content": []map[string]interface{}{{"type": "text", "text": "probe failed"}},
						"isError": true,
					}, false
				}
				var paths []string
				_ = json.Unmarshal(args["paths"], &paths)
				items := make([]map[string]interface{}, 0, len(paths))
				for _, p := range paths {
					item := map[string]interface{}{
						"path":   p,
						"exists": true,
					}
					if existsMode == "symlink" && strings.EqualFold(p, `D:\LinkToRO`) {
						item["finalPath"] = `D:\Protected\Sub`
					} else {
						item["finalPath"] = p
					}
					items = append(items, item)
				}
				ans, _ := json.Marshal(map[string]interface{}{
					"schemaVersion": 1,
					"command":       "exists",
					"status":        "done",
					"verdict":       "Done",
					"exitCode":      0,
					"items":         items,
					"data":          map[string]interface{}{"paths": items},
				})
				return map[string]interface{}{
					"content":           []map[string]interface{}{{"type": "text", "text": string(ans)}},
					"structuredContent": json.RawMessage(ans),
					"isError":           false,
				}, false
			}
			ans, _ := json.Marshal(map[string]interface{}{
				"schemaVersion": 1,
				"command":       name,
				"status":        "done",
				"verdict":       "Done",
				"exitCode":      0,
			})
			return map[string]interface{}{
				"content":           []map[string]interface{}{{"type": "text", "text": string(ans)}},
				"structuredContent": json.RawMessage(ans),
				"isError":           false,
			}, false
		},
	}
	s, stateDir := testMCPProgramRemoteServer(t, false, fake)
	testMCPProgramWriteSettings(t, stateDir, "", "", hosts)
	progTool := mcpProgramTool()
	chainTool := mcpProgramChainTool()

	// 1. cwd inside readOnly folder refused.
	ans, isErr := testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":    "BoxRO",
		"program": "tool.exe",
		"cwd":     `D:\Protected\Work`,
	})
	if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonRemoteReadOnly {
		t.Fatalf("cwd under readOnly: got isErr=%v ans=%v", isErr, ans)
	}

	// 2. writePaths hitting readOnly folder refused even when cwd is outside.
	ans, isErr = testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":       "BoxRO",
		"program":    "tool.exe",
		"cwd":        `D:\Safe`,
		"writePaths": []string{`D:\Protected\out.txt`},
	})
	if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonRemoteReadOnly {
		t.Fatalf("writePaths under readOnly: got isErr=%v ans=%v", isErr, ans)
	}

	// 3. Symlink/junction resolving into readOnly caught via exists(resolve=true).
	existsMode = "symlink"
	ans, isErr = testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":    "BoxRO",
		"program": "tool.exe",
		"cwd":     `D:\LinkToRO`,
	})
	if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonRemoteReadOnly {
		t.Fatalf("symlink to readOnly: got isErr=%v ans=%v", isErr, ans)
	}

	// 4. Probe failure fails closed.
	existsMode = "error"
	ans, isErr = testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":    "BoxRO",
		"program": "tool.exe",
		"cwd":     `D:\Safe`,
	})
	if !isErr || ans["exitCode"] != float64(2) {
		t.Fatalf("exists probe failure should fail closed exit 2, got isErr=%v ans=%v", isErr, ans)
	}
	if data, _ := ans["data"].(map[string]interface{}); data["failClosed"] != true {
		t.Fatalf("expected failClosed=true, got %v", ans)
	}

	// 5. run_chain mutating filedo step targeting readOnly or using dynamic $ref fails closed.
	existsMode = "ok"
	ans, isErr = testCallMCPToolMap(t, s, chainTool, map[string]interface{}{
		"host": "BoxRO",
		"steps": []map[string]interface{}{
			{"kind": "filedo", "tool": "write_text", "arguments": map[string]interface{}{"path": `D:\Protected\a.txt`, "text": "x"}},
		},
	})
	if !isErr || ans["exitCode"] != float64(10) || ans["reason"] != reasonRemoteReadOnly {
		t.Fatalf("chain write_text under readOnly: got isErr=%v ans=%v", isErr, ans)
	}
	ans, isErr = testCallMCPToolMap(t, s, chainTool, map[string]interface{}{
		"host": "BoxRO",
		"steps": []map[string]interface{}{
			{"kind": "program", "program": "tool.exe", "cwd": `D:\Safe`},
			{"kind": "filedo", "tool": "write_text", "arguments": map[string]interface{}{"path": map[string]interface{}{"$ref": "prev.stdout"}, "text": "x"}},
		},
	})
	if !isErr || ans["exitCode"] != float64(2) {
		t.Fatalf("chain dynamic $ref mutating step should fail closed, got isErr=%v ans=%v", isErr, ans)
	}
	if fake.callCount("run_program") != 0 || fake.callCount("run_chain") != 0 {
		t.Fatalf("readOnly refusals must never forward run_program/run_chain, got prog=%d chain=%d",
			fake.callCount("run_program"), fake.callCount("run_chain"))
	}

	// 6. Clean path outside readOnly is allowed and forwarded.
	existsMode = "ok"
	ans, isErr = testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":       "BoxRO",
		"program":    "tool.exe",
		"cwd":        `D:\Safe`,
		"writePaths": []string{`sub\out.txt`},
	})
	if isErr || ans["exitCode"] != float64(0) {
		t.Fatalf("safe path should forward, got isErr=%v ans=%v", isErr, ans)
	}
	if fake.callCount("run_program") != 1 {
		t.Fatalf("expected 1 forwarded run_program, got %d", fake.callCount("run_program"))
	}
}

func TestMcpProgramRemoteStructuredForwardingAndSecretMasking(t *testing.T) {
	testMCPProgramKey(t, "full-local")
	hosts := []remoteHost{
		{Name: "BoxFwd", SSH: "boxfwd-alias", Kind: remoteHostKindWindows},
		{Name: "BoxOff", SSH: "boxoff-alias", Kind: remoteHostKindWindows},
		{Name: "BoxDrop", SSH: "boxdrop-alias", Kind: remoteHostKindWindows},
	}
	const localSecret = "RemoteTestSecretVal999"
	const inlinePass = "InlineRemotePass555"
	const stdinSecret = "StdinMustNotPersist777"
	t.Setenv("FILEDO_TEST_REMOTE_SECRET_VAR", localSecret)

	fake := &fakePipeRemote{
		// BoxOff simulates a remote whose HKLM policy is disabled (tools omitted from tools/list).
		tools: []string{"exists", "background_run"},
		onCall: func(host remoteHost, name string, args map[string]json.RawMessage) (map[string]interface{}, bool) {
			if host.Name == "BoxDrop" {
				return nil, true
			}
			if host.Name == "BoxOff" && name == "run_program" {
				ans, _ := json.Marshal(map[string]interface{}{
					"schemaVersion": 1,
					"command":       "run-program",
					"status":        "refused",
					"verdict":       "Not proven",
					"exitCode":      12,
					"reason":        reasonSwitchOff,
					"message":       "remote policy mode is disabled",
				})
				return map[string]interface{}{
					"content":           []map[string]interface{}{{"type": "text", "text": string(ans)}},
					"structuredContent": json.RawMessage(ans),
					"isError":           true,
				}, false
			}
			ans, _ := json.Marshal(map[string]interface{}{
				"schemaVersion": 1,
				"command":       name,
				"status":        "done",
				"verdict":       "Done",
				"exitCode":      0,
				"data":          map[string]interface{}{"forwarded": name},
			})
			return map[string]interface{}{
				"content":           []map[string]interface{}{{"type": "text", "text": string(ans)}},
				"structuredContent": json.RawMessage(ans),
				"isError":           false,
			}, false
		},
	}
	s, stateDir := testMCPProgramRemoteServer(t, true, fake)
	testMCPProgramWriteSettings(t, stateDir, "", "", hosts)
	progTool := mcpProgramTool()
	chainTool := mcpProgramChainTool()
	bgTool := mcpBackgroundRunTool()

	// 1. run_program strips host & writePaths, keeps metacharacters literally, passes secretEnv names only.
	specialArg := `& | < > ; $ " ' % ^ * ?`
	ans, isErr := testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":       "BoxFwd",
		"program":    "tool.exe",
		"args":       []string{specialArg, "--password=" + inlinePass, localSecret},
		"writePaths": []string{`D:\Work\out.txt`},
		"stdin":      stdinSecret,
		"env":        map[string]interface{}{"PLAIN": "PlainEnvVal123"},
		"secretEnv":  []string{"FILEDO_TEST_REMOTE_SECRET_VAR"},
	})
	if isErr || ans["exitCode"] != float64(0) || ans["host"] != "BoxFwd" {
		t.Fatalf("forwarded run_program: got isErr=%v ans=%v", isErr, ans)
	}
	lastProg, ok := fake.lastCall("run_program")
	if !ok {
		t.Fatal("missing forwarded run_program call")
	}
	if _, hasHost := lastProg.Args["host"]; hasHost {
		t.Fatalf("forwarded run_program must strip host: %v", lastProg.Args)
	}
	if _, hasWP := lastProg.Args["writePaths"]; hasWP {
		t.Fatalf("forwarded run_program must strip writePaths: %v", lastProg.Args)
	}
	var gotArgs []string
	if err := json.Unmarshal(lastProg.Args["args"], &gotArgs); err != nil || len(gotArgs) != 3 || gotArgs[0] != specialArg {
		t.Fatalf("metacharacters altered in forwarded args: %q %v", gotArgs, err)
	}
	if strings.Contains(string(lastProg.Args["secretEnv"]), localSecret) {
		t.Fatalf("secretEnv must forward variable names only, got %s", lastProg.Args["secretEnv"])
	}

	// 2. Remote disabled policy (omitted from tools/list) still forwards and returns remote exit 12 switch-off.
	ansOff, errOff := testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":    "BoxOff",
		"program": "tool.exe",
	})
	if !errOff || ansOff["exitCode"] != float64(12) || ansOff["reason"] != reasonSwitchOff || ansOff["host"] != "BoxOff" {
		t.Fatalf("remote disabled switch-off: got isErr=%v ans=%v", errOff, ansOff)
	}

	// 3. run_chain strips top-level and step writePaths; refuses inner filedo host/from-host/to-host before network.
	ansChain, errChain := testCallMCPToolMap(t, s, chainTool, map[string]interface{}{
		"host":       "BoxFwd",
		"writePaths": []string{`D:\Work\top.txt`},
		"steps": []map[string]interface{}{
			{"kind": "program", "program": "step1.exe", "writePaths": []string{`D:\Work\step.txt`}},
		},
	})
	if errChain || ansChain["exitCode"] != float64(0) || ansChain["host"] != "BoxFwd" {
		t.Fatalf("forwarded run_chain: got isErr=%v ans=%v", errChain, ansChain)
	}
	lastChain, ok := fake.lastCall("run_chain")
	if !ok {
		t.Fatal("missing forwarded run_chain call")
	}
	if _, hasHost := lastChain.Args["host"]; hasHost {
		t.Fatalf("forwarded run_chain must strip host: %v", lastChain.Args)
	}
	if _, hasWP := lastChain.Args["writePaths"]; hasWP {
		t.Fatalf("forwarded run_chain must strip top-level writePaths: %v", lastChain.Args)
	}
	if strings.Contains(string(lastChain.Args["steps"]), `"writePaths"`) {
		t.Fatalf("forwarded run_chain must strip step writePaths: %s", lastChain.Args["steps"])
	}
	beforeChainCalls := fake.callCount("run_chain")
	for _, hop := range []string{"host", "from-host", "to-host"} {
		ansHop, errHop := testCallMCPToolMap(t, s, chainTool, map[string]interface{}{
			"host": "BoxFwd",
			"steps": []map[string]interface{}{
				{"kind": "filedo", "tool": "exists", "arguments": map[string]interface{}{"paths": []string{`D:\a`}, hop: "BoxOff"}},
			},
		})
		if !errHop || ansHop["exitCode"] != float64(10) || ansHop["reason"] != reasonBadArgument {
			t.Fatalf("inner %s should be refused, got isErr=%v ans=%v", hop, errHop, ansHop)
		}
	}
	if fake.callCount("run_chain") != beforeChainCalls {
		t.Fatal("inner multi-hop chain refusal must not forward to remote")
	}

	// 4. background_run forwards stream/cancel with host stripped and tags host.
	ansBg, errBg := testCallMCPToolMap(t, s, bgTool, map[string]interface{}{
		"host":     "BoxFwd",
		"id":       42,
		"stream":   "stdout",
		"offset":   10,
		"maxBytes": 2048,
	})
	if errBg || ansBg["exitCode"] != float64(0) || ansBg["host"] != "BoxFwd" {
		t.Fatalf("forwarded background_run: got isErr=%v ans=%v", errBg, ansBg)
	}
	lastBg, ok := fake.lastCall("background_run")
	if !ok {
		t.Fatal("missing forwarded background_run call")
	}
	if _, hasHost := lastBg.Args["host"]; hasHost {
		t.Fatalf("forwarded background_run must strip host: %v", lastBg.Args)
	}

	// 5. Transport drop mid-run_program returns exit 15 connection-lost, unknown, retried=false, callCount=1.
	beforeDrop := fake.callCount("run_program")
	ansDrop, errDrop := testCallMCPToolMap(t, s, progTool, map[string]interface{}{
		"host":    "BoxDrop",
		"program": "tool.exe",
	})
	if !errDrop || ansDrop["exitCode"] != float64(15) || ansDrop["reason"] != reasonRemoteConnectionLost || ansDrop["status"] != remoteUnknownDropStatus {
		t.Fatalf("transport drop: got isErr=%v ans=%v", errDrop, ansDrop)
	}
	if data, _ := ansDrop["data"].(map[string]interface{}); data["remoteState"] != remoteStateUnknown || data["retried"] != false {
		t.Fatalf("transport drop data mismatch: %v", ansDrop)
	}
	if got := fake.callCount("run_program") - beforeDrop; got != 1 {
		t.Fatalf("transport drop must not retry mutating run_program, got %d calls", got)
	}

	// 6. Local history records host attribution even with noHistory=true and masks secrets without leaking stdin/env.
	rawHist := string(rawTestHistory(t, stateDir))
	if !strings.Contains(rawHist, `"host":"BoxFwd"`) && !strings.Contains(rawHist, `"host": "BoxFwd"`) {
		t.Fatalf("expected host BoxFwd in history, got %s", rawHist)
	}
	for _, secret := range []string{localSecret, inlinePass, stdinSecret, "PlainEnvVal123"} {
		if strings.Contains(rawHist, secret) {
			t.Fatalf("sensitive value %q leaked into local history: %s", secret, rawHist)
		}
	}
	if !strings.Contains(rawHist, "***") {
		t.Fatalf("expected masked placeholder *** in local history: %s", rawHist)
	}
}

func TestMcpProgramRemoteNoHardcodedNames(t *testing.T) {
	raw, err := os.ReadFile("mcp_program_remote.go")
	if err != nil {
		t.Fatalf("read mcp_program_remote.go: %v", err)
	}
	low := strings.ToLower(string(raw))
	for _, banned := range []string{"hw11", "staging", "w25", "szamedia", "sza-unified-rules", "canonr-", "device-lease.ps1", `p:\contracts`, ".sza"} {
		if strings.Contains(low, banned) {
			t.Errorf("mcp_program_remote.go must not contain hardcoded name %q", banned)
		}
	}
}
