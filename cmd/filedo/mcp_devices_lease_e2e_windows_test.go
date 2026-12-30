//go:build windows

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"

	"golang.org/x/sys/windows"
)

func envWithLeaseState(stateDir string, extra ...string) []string {
	skip := map[string]bool{
		strings.ToUpper(statedir.EnvOverride): true,
		"FILEDO_AGENT_ID":                     true,
		"FILEDO_PROJECT":                      true,
		"FILEDO_DEVICE_HOLDER":                true,
		"FILEDO_MCP_CLIENT_NAME":              true,
		"FILEDO_MCP_CLIENT_VERSION":           true,
	}
	for _, kv := range extra {
		if k, _, ok := strings.Cut(kv, "="); ok && k != "" {
			skip[strings.ToUpper(k)] = true
		}
	}
	out := make([]string, 0, len(os.Environ())+len(extra)+1)
	for _, kv := range os.Environ() {
		if k, _, ok := strings.Cut(kv, "="); ok && skip[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	out = append(out, statedir.EnvOverride+"="+stateDir)
	return append(out, extra...)
}

func newMcpClientFromPipes(t *testing.T, cmd *exec.Cmd, in io.WriteCloser, stdout io.ReadCloser) *mcpClient {
	t.Helper()
	c := &mcpClient{t: t, cmd: cmd, in: in, lines: make(chan []byte, 64)}
	go func() {
		defer close(c.lines)
		data := make([]byte, 0, 4096)
		buf := make([]byte, 4096)
		for {
			n, rerr := stdout.Read(buf)
			if n > 0 {
				data = append(data, buf[:n]...)
				for {
					idx := bytes.IndexByte(data, '\n')
					if idx < 0 {
						break
					}
					line := bytes.TrimSpace(data[:idx])
					data = data[idx+1:]
					if len(line) > 0 {
						cp := make([]byte, len(line))
						copy(cp, line)
						c.lines <- cp
					}
				}
			}
			if rerr != nil {
				return
			}
		}
	}()
	return c
}

func startMcpWithStateAndEnv(t *testing.T, wd, stateDir string, extraEnv ...string) *mcpClient {
	t.Helper()
	cmd := exec.Command(filedoExe, "mcp")
	cmd.Dir = wd
	cmd.Env = envWithLeaseState(stateDir, extraEnv...)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := newMcpClientFromPipes(t, cmd, in, stdout)
	t.Cleanup(func() {
		_ = in.Close()
		done := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(done)
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	})
	return c
}

func initMcpLegacyClient(t *testing.T, c *mcpClient, name, ver string) {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{
		"protocolVersion": mcpLegacyVersion,
		"capabilities":    map[string]interface{}{},
		"clientInfo":      map[string]string{"name": name, "version": ver},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, params))
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

func callMcpDevicesLegacy(t *testing.T, c *mcpClient, id int, arguments map[string]interface{}) (map[string]interface{}, map[string]interface{}) {
	t.Helper()
	argBytes, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"devices","arguments":%s}}`, id, argBytes)
	res := c.result(req)
	sc, ok := res["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("devices call %d missing structuredContent: %v", id, res)
	}
	content := res["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	var textDoc map[string]interface{}
	if err := json.Unmarshal([]byte(content), &textDoc); err != nil {
		t.Fatalf("content text is not JSON: %v\n%s", err, content)
	}
	if !reflect.DeepEqual(sc, textDoc) {
		t.Fatalf("structuredContent != content text:\nsc=%v\ntext=%v", sc, textDoc)
	}
	return res, sc
}

func readLeaseJSONFile(t *testing.T, path string) map[string]interface{} {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read lease %s: %v", path, err)
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		t.Fatalf("lease file %s must not contain UTF-8 BOM", path)
	}
	var obj map[string]interface{}
	if err := json.Unmarshal(raw, &obj); err != nil {
		t.Fatalf("decode lease %s: %v\n%s", path, err, raw)
	}
	return obj
}

func writeLeaseJSONFile(t *testing.T, path string, payload map[string]interface{}) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	raw = append(raw, '\n')
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return raw
}

func killAndWaitPID(pid int) {
	if pid <= 0 {
		return
	}
	proc, err := os.FindProcess(pid)
	if err != nil {
		return
	}
	_ = proc.Kill()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		h, oerr := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
		if oerr != nil {
			return
		}
		var code uint32
		gerr := windows.GetExitCodeProcess(h, &code)
		_ = windows.CloseHandle(h)
		if gerr != nil || code != windowsStillActiveExitCode {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func readSingleJSONLineFromPipe(r io.Reader) ([]byte, error) {
	buf := make([]byte, 0, 4096)
	tmp := make([]byte, 1024)
	for {
		n, err := r.Read(tmp)
		if n > 0 {
			buf = append(buf, tmp[:n]...)
			if idx := bytes.IndexByte(buf, '\n'); idx >= 0 {
				return bytes.TrimSpace(buf[:idx]), nil
			}
		}
		if err != nil {
			return nil, err
		}
	}
}

func TestMcpDevicesLeaseHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_DEVICE_LEASE_HELPER")
	if mode == "" {
		return
	}
	exe := os.Getenv("FILEDO_TEST_FILEDO_EXE")
	outPath := os.Getenv("FILEDO_TEST_HELPER_OUT")
	stateDir := os.Getenv(statedir.EnvOverride)
	switch mode {
	case "mcp-claim-and-hold":
		cmd := exec.Command(exe, "mcp")
		cmd.Dir = stateDir
		cmd.Env = os.Environ()
		in, err := cmd.StdinPipe()
		if err != nil {
			t.Fatalf("helper stdin: %v", err)
		}
		out, err := cmd.StdoutPipe()
		if err != nil {
			t.Fatalf("helper stdout: %v", err)
		}
		if err := cmd.Start(); err != nil {
			t.Fatalf("helper start mcp: %v", err)
		}
		// Initialize legacy session with clientInfo.
		if _, err := fmt.Fprintf(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":%q,"capabilities":{},"clientInfo":{"name":"helper-host","version":"1.0"}}}`+"\n", mcpLegacyVersion); err != nil {
			t.Fatalf("write init: %v", err)
		}
		if _, err := readSingleJSONLineFromPipe(out); err != nil {
			t.Fatalf("read init: %v", err)
		}
		if _, err := io.WriteString(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n"); err != nil {
			t.Fatalf("write initialized: %v", err)
		}
		target := os.Getenv("FILEDO_TEST_HELPER_TARGET")
		session := os.Getenv("FILEDO_TEST_HELPER_SESSION")
		claimReq := fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"devices","arguments":{"action":"claim","targets":[%q],"session":%q,"reason":"held-by-live-helper"}}}`+"\n", target, session)
		if _, err := io.WriteString(in, claimReq); err != nil {
			t.Fatalf("write claim: %v", err)
		}
		respLine, err := readSingleJSONLineFromPipe(out)
		if err != nil {
			t.Fatalf("read claim: %v", err)
		}
		var rpc struct {
			Result struct {
				StructuredContent json.RawMessage `json:"structuredContent"`
				IsError           bool            `json:"isError"`
			} `json:"result"`
		}
		if err := json.Unmarshal(respLine, &rpc); err != nil {
			t.Fatalf("unmarshal claim resp: %v\n%s", err, respLine)
		}
		rec := map[string]interface{}{
			"helperPid":         os.Getpid(),
			"mcpPid":            cmd.Process.Pid,
			"isError":           rpc.Result.IsError,
			"structuredContent": rpc.Result.StructuredContent,
		}
		raw, _ := json.Marshal(rec)
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			t.Fatalf("write helper out: %v", err)
		}
		// Keep both helper and MCP server alive until parent kills the helper.
		time.Sleep(30 * time.Second)
		_ = in.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	case "spawn-mcp-and-exit":
		cmd := exec.Command(exe, "mcp")
		cmd.Dir = stateDir
		cmd.Env = os.Environ()
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Start(); err != nil {
			t.Fatalf("spawn mcp: %v", err)
		}
		raw, _ := json.Marshal(map[string]interface{}{"mcpPid": cmd.Process.Pid})
		if err := os.WriteFile(outPath, raw, 0o600); err != nil {
			t.Fatalf("write spawn out: %v", err)
		}
		_ = cmd.Process.Release()
		os.Exit(0)
	case "exit-immediately":
		os.Exit(0)
	}
}

func setupLeaseE2EEnv(t *testing.T, hosts []map[string]interface{}) (wd, stateDir, leasesDir string) {
	t.Helper()
	wd = t.TempDir()
	stateDir = t.TempDir()
	leasesDir = t.TempDir()
	settings := map[string]interface{}{
		"devices": map[string]interface{}{
			"leasesDir":       leasesDir,
			"probeTimeoutMs":  500,
			"cacheTtlSeconds": 0,
		},
		"hosts": hosts,
	}
	writeTestSettings(t, stateDir, settings)
	return wd, stateDir, leasesDir
}

func TestMcpDevicesLeaseE2E_SimultaneousClaimRace(t *testing.T) {
	wd, stateDir, _ := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "race-box", "kind": "windows", "ssh": "race-box"},
	})
	const contenders = 4
	clients := make([]*mcpClient, contenders)
	for i := 0; i < contenders; i++ {
		clients[i] = startMcpWithStateAndEnv(t, wd, stateDir)
		initMcpLegacyClient(t, clients[i], fmt.Sprintf("racer-%d", i), "1.0")
	}

	type outcome struct {
		idx int
		res map[string]interface{}
		sc  map[string]interface{}
	}
	start := make(chan struct{})
	results := make([]outcome, contenders)
	var wg sync.WaitGroup
	for i := 0; i < contenders; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			res, sc := callMcpDevicesLegacy(t, clients[idx], 2, map[string]interface{}{
				"action":  "claim",
				"targets": []string{"node:race-box"},
				"session": fmt.Sprintf("sess-race-%d", idx),
				"holder":  fmt.Sprintf("holder-%d", idx),
				"project": "proj-race",
				"reason":  fmt.Sprintf("attempt-%d", idx),
			})
			results[idx] = outcome{idx: idx, res: res, sc: sc}
		}(i)
	}
	close(start)
	wg.Wait()

	winners := 0
	var winnerIdx int
	losers := 0
	for _, r := range results {
		if r.res["isError"] != false {
			t.Fatalf("contender %d unexpected isError: %v", r.idx, r.res)
		}
		if int(r.sc["exitCode"].(float64)) != 0 || r.sc["status"] != "done" {
			t.Fatalf("contender %d unexpected envelope: %v", r.idx, r.sc)
		}
		data := r.sc["data"].(map[string]interface{})
		switch data["outcome"] {
		case "claimed":
			if data["claimed"] != true {
				t.Fatalf("winner %d claimed!=true: %v", r.idx, data)
			}
			winners++
			winnerIdx = r.idx
		case "busy":
			if data["claimed"] != false {
				t.Fatalf("loser %d claimed!=false: %v", r.idx, data)
			}
			busyList, ok := data["busy"].([]interface{})
			if !ok || len(busyList) != 1 {
				t.Fatalf("loser %d missing busy holder list: %v", r.idx, data)
			}
			losers++
		default:
			t.Fatalf("contender %d unexpected outcome: %v", r.idx, data)
		}
	}
	if winners != 1 || losers != contenders-1 {
		t.Fatalf("expected 1 winner and %d losers, got winners=%d losers=%d", contenders-1, winners, losers)
	}
	wantSess := fmt.Sprintf("sess-race-%d", winnerIdx)
	wantHolder := fmt.Sprintf("holder-%d", winnerIdx)
	wantReason := fmt.Sprintf("attempt-%d", winnerIdx)
	for _, r := range results {
		data := r.sc["data"].(map[string]interface{})
		if data["outcome"] != "busy" {
			continue
		}
		b := data["busy"].([]interface{})[0].(map[string]interface{})
		if b["sessionId"] != wantSess || b["holder"] != wantHolder || b["project"] != "proj-race" || b["reason"] != wantReason {
			t.Fatalf("loser %d saw wrong holder %v, want session=%s holder=%s reason=%s", r.idx, b, wantSess, wantHolder, wantReason)
		}
	}
}

func TestMcpDevicesLeaseE2E_MultiKeyRollbackAndAny(t *testing.T) {
	wd, stateDir, leasesDir := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "pre-owned", "kind": "windows", "ssh": "pre-owned"},
		{"name": "free-a", "kind": "windows", "ssh": "free-a"},
		{"name": "busy-b", "kind": "windows", "ssh": "busy-b"},
	})
	c1 := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c1, "client-1", "1.0")
	c2 := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c2, "client-2", "1.0")

	// Session 1 claims pre-owned; Session 2 claims busy-b.
	_, sc := callMcpDevicesLegacy(t, c1, 2, map[string]interface{}{
		"action": "claim", "targets": []string{"node:pre-owned"}, "session": "sess-1", "reason": "mine",
	})
	if sc["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("s1 pre-owned failed: %v", sc)
	}
	_, sc = callMcpDevicesLegacy(t, c2, 2, map[string]interface{}{
		"action": "claim", "targets": []string{"node:busy-b"}, "session": "sess-2", "reason": "theirs",
	})
	if sc["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("s2 busy-b failed: %v", sc)
	}

	// Multi-key claim rolls back free-a while keeping pre-owned intact.
	res, sc := callMcpDevicesLegacy(t, c1, 3, map[string]interface{}{
		"action":  "claim",
		"targets": []string{"node:pre-owned", "node:free-a", "node:busy-b"},
		"session": "sess-1",
	})
	data := sc["data"].(map[string]interface{})
	if res["isError"] != false || data["outcome"] != "busy" || data["claimed"] != false {
		t.Fatalf("expected normal busy on multi-key loss: res=%v sc=%v", res, sc)
	}
	if _, err := os.Stat(filepath.Join(leasesDir, "node_free-a.json")); !os.IsNotExist(err) {
		t.Fatalf("expected node_free-a.json rolled back, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(leasesDir, "node_pre-owned.json")); err != nil {
		t.Fatalf("expected node_pre-owned.json preserved, err=%v", err)
	}
	busy0 := data["busy"].([]interface{})[0].(map[string]interface{})
	if busy0["sessionId"] != "sess-2" || busy0["key"] != "node:busy-b" {
		t.Fatalf("unexpected busy holder: %v", busy0)
	}

	// any: true picks first free key (node:free-a).
	_, sc = callMcpDevicesLegacy(t, c1, 4, map[string]interface{}{
		"action":  "claim",
		"targets": []string{"node:busy-b", "node:free-a"},
		"any":     true,
		"session": "sess-1",
		"reason":  "any-pick",
	})
	data = sc["data"].(map[string]interface{})
	if data["outcome"] != "claimed" || data["claimed"] != true {
		t.Fatalf("expected any claim to win free-a: %v", data)
	}
	keys := data["keys"].([]interface{})
	if len(keys) != 1 || keys[0] != "node:free-a" {
		t.Fatalf("expected claimed key node:free-a, got %v", keys)
	}
	freePath := filepath.Join(leasesDir, "node_free-a.json")
	claimedAtBefore := int64(readLeaseJSONFile(t, freePath)["claimedAt"].(float64))

	time.Sleep(30 * time.Millisecond)
	_, sc = callMcpDevicesLegacy(t, c1, 5, map[string]interface{}{
		"action": "claim", "targets": []string{"node:free-a"}, "session": "sess-1",
	})
	data = sc["data"].(map[string]interface{})
	if data["outcome"] != "already-mine" || data["claimed"] != true {
		t.Fatalf("expected already-mine on re-claim: %v", data)
	}
	claimedAtAfter := int64(readLeaseJSONFile(t, freePath)["claimedAt"].(float64))
	if claimedAtAfter != claimedAtBefore {
		t.Fatalf("claimedAt changed on already-mine re-claim: before=%d after=%d", claimedAtBefore, claimedAtAfter)
	}
}

func TestMcpDevicesLeaseE2E_Schema1Interop(t *testing.T) {
	wd, stateDir, leasesDir := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "interop-a", "kind": "windows", "ssh": "interop-a"},
		{"name": "interop-legacy", "kind": "windows", "ssh": "interop-legacy"},
	})
	c := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c, "interop-client", "2.0")

	// FileDO -> Schema-1 reader.
	_, sc := callMcpDevicesLegacy(t, c, 2, map[string]interface{}{
		"action":  "claim",
		"targets": []string{"interop-a"},
		"session": "sess-fdo",
		"holder":  "h-1",
		"project": "proj-i",
		"reason":  "interop-test",
	})
	if sc["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("claim interop-a failed: %v", sc)
	}
	leaseA := readLeaseJSONFile(t, filepath.Join(leasesDir, "node_interop-a.json"))
	if int(leaseA["schema"].(float64)) != 1 || leaseA["id"] != "node:interop-a" ||
		leaseA["sessionId"] != "sess-fdo" || leaseA["holder"] != "h-1" ||
		leaseA["project"] != "proj-i" || leaseA["reason"] != "interop-test" {
		t.Fatalf("unexpected schema-1 lease fields: %+v", leaseA)
	}
	if int64(leaseA["pid"].(float64)) <= 0 || int64(leaseA["ownerPid"].(float64)) <= 0 ||
		int64(leaseA["ownerPidStartTicks"].(float64)) <= 0 ||
		int64(leaseA["claimedAt"].(float64)) < 100000000000 ||
		int64(leaseA["lastSeenAt"].(float64)) < 100000000000 {
		t.Fatalf("expected positive pid/ownerPid/ownerPidStartTicks and Unix ms timestamps: %+v", leaseA)
	}
	store := loadDeviceLeases(leasesDir)
	if store.Status != devicesLeasesStatusOK {
		t.Fatalf("loadDeviceLeases status=%q, want ok", store.Status)
	}
	if got, ok := store.ByID["node:interop-a"]; !ok || got.SessionID != "sess-fdo" || got.Holder != "h-1" {
		t.Fatalf("loadDeviceLeases did not read FileDO lease: %+v", store.ByID)
	}

	// Legacy schema-1 JSON (RFC3339 timestamps, no ownerPid/ownerPidStartTicks, unknown field) -> FileDO.
	now := time.Now().UTC()
	legacyClaimed := now.Add(-5 * time.Minute).Truncate(time.Millisecond)
	legacySeen := now.Add(-2 * time.Minute).Truncate(time.Millisecond)
	legacyPath := filepath.Join(leasesDir, "node_interop-legacy.json")
	writeLeaseJSONFile(t, legacyPath, map[string]interface{}{
		"schema":     1,
		"id":         "node:interop-legacy",
		"sessionId":  "sess-legacy",
		"holder":     "leg-a",
		"project":    "proj-leg",
		"host":       "HOST-LEG",
		"pid":        os.Getpid(),
		"reason":     "legacy-script-lease",
		"claimedAt":  legacyClaimed.Format(time.RFC3339Nano),
		"lastSeenAt": legacySeen.Format(time.RFC3339Nano),
		"customTag":  "legacy-v1",
	})

	// List sees legacy lease as in-use.
	_, scList := callMcpDevicesLegacy(t, c, 3, map[string]interface{}{"action": "list", "name": "interop-legacy"})
	devs := decodeDevicesFromEnvelope(t, scList)
	leg := devs["interop-legacy"]
	if leg.Use != devicesUseInUse || leg.Lease == nil || leg.Lease.SessionID != "sess-legacy" || leg.Lease.Holder != "leg-a" {
		t.Fatalf("expected interop-legacy in-use with legacy holder, got %+v", leg)
	}

	// Foreign claim gets normal busy.
	resBusy, scBusy := callMcpDevicesLegacy(t, c, 4, map[string]interface{}{
		"action": "claim", "targets": []string{"interop-legacy"}, "session": "sess-other",
	})
	if resBusy["isError"] != false || scBusy["data"].(map[string]interface{})["outcome"] != "busy" {
		t.Fatalf("expected busy on legacy lease: res=%v sc=%v", resBusy, scBusy)
	}

	// Foreign release is refused with exit 10 conflict.
	resRef, scRef := callMcpDevicesLegacy(t, c, 5, map[string]interface{}{
		"action": "release", "targets": []string{"interop-legacy"}, "session": "sess-other",
	})
	if resRef["isError"] != true || int(scRef["exitCode"].(float64)) != 10 || scRef["reason"] != reasonConflict {
		t.Fatalf("expected foreign release refusal on legacy lease: res=%v sc=%v", resRef, scRef)
	}

	// Owner renew refreshes lastSeenAt while keeping claimedAt and unknown field customTag intact.
	resRenew, scRenew := callMcpDevicesLegacy(t, c, 6, map[string]interface{}{
		"action": "renew", "targets": []string{"interop-legacy"}, "session": "sess-legacy", "holder": "LEG-A",
	})
	if resRenew["isError"] != false || scRenew["data"].(map[string]interface{})["outcome"] != "renewed" {
		t.Fatalf("expected owner renew success: res=%v sc=%v", resRenew, scRenew)
	}
	renewed := readLeaseJSONFile(t, legacyPath)
	if renewed["customTag"] != "legacy-v1" {
		t.Fatalf("unknown field customTag lost on renew: %+v", renewed)
	}
	if renewed["claimedAt"] != legacyClaimed.Format(time.RFC3339Nano) {
		t.Fatalf("claimedAt mutated on renew: got=%v want=%s", renewed["claimedAt"], legacyClaimed.Format(time.RFC3339Nano))
	}
	if int64(renewed["lastSeenAt"].(float64)) <= legacySeen.UnixMilli() {
		t.Fatalf("lastSeenAt did not advance on renew: got=%v old=%d", renewed["lastSeenAt"], legacySeen.UnixMilli())
	}

	// Owner release removes legacy lease.
	resRel, scRel := callMcpDevicesLegacy(t, c, 7, map[string]interface{}{
		"action": "release", "targets": []string{"interop-legacy"}, "session": "sess-legacy", "holder": "leg-a",
	})
	if resRel["isError"] != false || scRel["data"].(map[string]interface{})["outcome"] != "released" {
		t.Fatalf("expected owner release success: res=%v sc=%v", resRel, scRel)
	}
	if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
		t.Fatalf("expected legacy lease removed after release, err=%v", err)
	}
}

func TestMcpDevicesLeaseE2E_ProcessLivenessAndOwnerHold(t *testing.T) {
	wd, stateDir, leasesDir := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "live-host", "kind": "windows", "ssh": "live-host"},
		{"name": "mcp-self", "kind": "windows", "ssh": "mcp-self"},
		{"name": "unknown-leg", "kind": "windows", "ssh": "unknown-leg"},
		{"name": "hold-box", "kind": "windows", "ssh": "hold-box"},
	})

	// 1) Real child host process claims node:live-host -> ownerPid == helperPid.
	helperOut := filepath.Join(t.TempDir(), "helper-out.json")
	helperCmd := exec.Command(os.Args[0], "-test.run=^TestMcpDevicesLeaseHelperProcess$")
	helperCmd.Env = envWithLeaseState(stateDir,
		"FILEDO_TEST_DEVICE_LEASE_HELPER=mcp-claim-and-hold",
		"FILEDO_TEST_FILEDO_EXE="+filedoExe,
		"FILEDO_TEST_HELPER_OUT="+helperOut,
		"FILEDO_TEST_HELPER_TARGET=node:live-host",
		"FILEDO_TEST_HELPER_SESSION=sess-helper",
	)
	if err := helperCmd.Start(); err != nil {
		t.Fatal(err)
	}
	var helperInfo struct {
		HelperPid int  `json:"helperPid"`
		McpPid    int  `json:"mcpPid"`
		IsError   bool `json:"isError"`
	}
	t.Cleanup(func() {
		killAndWaitPID(helperInfo.McpPid)
		if helperCmd.Process != nil {
			_ = helperCmd.Process.Kill()
			_ = helperCmd.Wait()
		}
	})
	deadline := time.Now().Add(5 * time.Second)
	for {
		if raw, err := os.ReadFile(helperOut); err == nil {
			if jerr := json.Unmarshal(raw, &helperInfo); jerr == nil && helperInfo.HelperPid > 0 {
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for helper claim output")
		}
		time.Sleep(25 * time.Millisecond)
	}
	if helperInfo.IsError {
		t.Fatalf("helper claim returned error")
	}
	livePath := filepath.Join(leasesDir, "node_live-host.json")
	liveRec := readLeaseJSONFile(t, livePath)
	if int(liveRec["ownerPid"].(float64)) != helperInfo.HelperPid || int64(liveRec["ownerPidStartTicks"].(float64)) <= 0 {
		t.Fatalf("expected ownerPid=%d with start ticks, got %+v", helperInfo.HelperPid, liveRec)
	}

	c := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c, "checker", "1.0")

	// While helper is alive: sweep keeps it, competing claim gets busy.
	_, scSweep := callMcpDevicesLegacy(t, c, 2, map[string]interface{}{"action": "sweep"})
	if int(scSweep["data"].(map[string]interface{})["kept"].(float64)) != 1 {
		t.Fatalf("expected live helper lease kept on sweep: %v", scSweep)
	}
	_, scBusy := callMcpDevicesLegacy(t, c, 3, map[string]interface{}{
		"action": "claim", "targets": []string{"node:live-host"}, "session": "sess-takeover",
	})
	if scBusy["data"].(map[string]interface{})["outcome"] != "busy" {
		t.Fatalf("expected live helper lease busy: %v", scBusy)
	}

	// Kill helper -> competing claim sweeps dead lease automatically and wins.
	killAndWaitPID(helperInfo.HelperPid)
	_ = helperCmd.Wait()
	killAndWaitPID(helperInfo.McpPid)
	_, scWin := callMcpDevicesLegacy(t, c, 4, map[string]interface{}{
		"action": "claim", "targets": []string{"node:live-host"}, "session": "sess-takeover",
	})
	if scWin["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("expected takeover after helper kill, got %v", scWin)
	}

	// 2) Orphaned MCP server (parent exited immediately) uses its own os.Getpid() as ownerPid.
	inR, inW, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		_ = inR.Close()
		_ = inW.Close()
		t.Fatal(err)
	}
	spawnOut := filepath.Join(t.TempDir(), "spawn-out.json")
	spawner := exec.Command(os.Args[0], "-test.run=^TestMcpDevicesLeaseHelperProcess$")
	spawner.Env = envWithLeaseState(stateDir,
		"FILEDO_TEST_DEVICE_LEASE_HELPER=spawn-mcp-and-exit",
		"FILEDO_TEST_FILEDO_EXE="+filedoExe,
		"FILEDO_TEST_HELPER_OUT="+spawnOut,
	)
	spawner.Stdin = inR
	spawner.Stdout = outW
	if err := spawner.Start(); err != nil {
		t.Fatal(err)
	}
	_ = inR.Close()
	_ = outW.Close()
	_ = spawner.Wait()

	var spawnInfo struct {
		McpPid int `json:"mcpPid"`
	}
	rawSpawn, err := os.ReadFile(spawnOut)
	if err != nil || json.Unmarshal(rawSpawn, &spawnInfo) != nil || spawnInfo.McpPid <= 0 {
		_ = inW.Close()
		_ = outR.Close()
		t.Fatalf("spawn-mcp-and-exit failed: raw=%s err=%v", rawSpawn, err)
	}
	t.Cleanup(func() {
		_ = inW.Close()
		_ = outR.Close()
		killAndWaitPID(spawnInfo.McpPid)
	})

	orphanClient := newMcpClientFromPipes(t, nil, inW, outR)
	initMcpLegacyClient(t, orphanClient, "orphan-client", "1.0")
	_, scOrphan := callMcpDevicesLegacy(t, orphanClient, 2, map[string]interface{}{
		"action": "claim", "targets": []string{"node:mcp-self"}, "session": "sess-orphan",
	})
	if scOrphan["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("orphan mcp claim failed: %v", scOrphan)
	}
	selfRec := readLeaseJSONFile(t, filepath.Join(leasesDir, "node_mcp-self.json"))
	if int(selfRec["ownerPid"].(float64)) != spawnInfo.McpPid || int64(selfRec["ownerPidStartTicks"].(float64)) <= 0 {
		t.Fatalf("expected orphaned mcp ownerPid=%d, got %+v", spawnInfo.McpPid, selfRec)
	}
	// While orphaned MCP server lives: competing claim gets busy.
	_, scBusy2 := callMcpDevicesLegacy(t, c, 5, map[string]interface{}{
		"action": "claim", "targets": []string{"node:mcp-self"}, "session": "sess-takeover-2",
	})
	if scBusy2["data"].(map[string]interface{})["outcome"] != "busy" {
		t.Fatalf("expected live orphaned mcp lease busy: %v", scBusy2)
	}
	// Kill orphaned MCP server -> next claim sweeps and wins.
	_ = inW.Close()
	_ = outR.Close()
	killAndWaitPID(spawnInfo.McpPid)
	_, scWin2 := callMcpDevicesLegacy(t, c, 6, map[string]interface{}{
		"action": "claim", "targets": []string{"node:mcp-self"}, "session": "sess-takeover-2",
	})
	if scWin2["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("expected takeover after orphaned mcp kill, got %v", scWin2)
	}

	// 3) Undetermined liveness stays: (a) fresh legacy lease with pid=0 via MCP sweep; (b) ACCESS_DENIED probe in-process.
	now := time.Now().UTC()
	unkPath := filepath.Join(leasesDir, "node_unknown-leg.json")
	writeLeaseJSONFile(t, unkPath, map[string]interface{}{
		"schema":     1,
		"id":         "node:unknown-leg",
		"sessionId":  "sess-unk",
		"holder":     "",
		"pid":        0,
		"claimedAt":  now.Add(-2 * time.Minute).UnixMilli(),
		"lastSeenAt": now.Add(-1 * time.Minute).UnixMilli(),
	})
	_, _ = callMcpDevicesLegacy(t, c, 7, map[string]interface{}{"action": "sweep"})
	if _, err := os.Stat(unkPath); err != nil {
		t.Fatalf("expected undetermined legacy lease to stay after sweep, err=%v", err)
	}

	origProbe := devicesLeaseStoreProbeProcessFn
	t.Cleanup(func() { devicesLeaseStoreProbeProcessFn = origProbe })
	devicesLeaseStoreProbeProcessFn = func(int) (deviceLeaseProcessProbe, error) {
		return deviceLeaseProcessProbe{}, windows.ERROR_ACCESS_DENIED
	}
	accessDeniedDir := t.TempDir()
	adPath := filepath.Join(accessDeniedDir, "node_ad.json")
	writeLeaseJSONFile(t, adPath, map[string]interface{}{
		"schema":             1,
		"id":                 "node:ad",
		"sessionId":          "sess-ad",
		"holder":             "",
		"ownerPid":           999999,
		"ownerPidStartTicks": 123456,
		"claimedAt":          now.Add(-2 * time.Minute).UnixMilli(),
		"lastSeenAt":         now.Add(-2 * time.Minute).UnixMilli(),
	})
	if _, err := SweepDeviceLeases(context.Background(), DeviceLeaseSweepOptions{
		Devices: remoteDevicesConfig{LeasesDir: accessDeniedDir},
	}); err != nil {
		t.Fatalf("SweepDeviceLeases access denied: %v", err)
	}
	if _, err := os.Stat(adPath); err != nil {
		t.Fatalf("expected ACCESS_DENIED ownerPid lease to stay, err=%v", err)
	}
	devicesLeaseStoreProbeProcessFn = origProbe

	// 4) owner-hold stays past ceiling across claim, release (explicit/all/owner-session), and sweep.
	holdPath := filepath.Join(leasesDir, "node_hold-box.json")
	holdBytes := writeLeaseJSONFile(t, holdPath, map[string]interface{}{
		"schema":     1,
		"id":         "node:hold-box",
		"sessionId":  "owner-hold",
		"holder":     "",
		"reason":     "manual maintenance",
		"claimedAt":  now.Add(-48 * time.Hour).UnixMilli(),
		"lastSeenAt": now.Add(-48 * time.Hour).UnixMilli(),
	})
	_, scHoldClaim := callMcpDevicesLegacy(t, c, 8, map[string]interface{}{
		"action": "claim", "targets": []string{"node:hold-box"}, "session": "sess-agent",
	})
	if scHoldClaim["data"].(map[string]interface{})["outcome"] != "busy" {
		t.Fatalf("expected owner-hold claim busy: %v", scHoldClaim)
	}
	resHoldRel, scHoldRel := callMcpDevicesLegacy(t, c, 9, map[string]interface{}{
		"action": "release", "targets": []string{"node:hold-box"}, "session": "sess-agent",
	})
	if resHoldRel["isError"] != true || int(scHoldRel["exitCode"].(float64)) != 10 {
		t.Fatalf("expected owner-hold explicit release refused: res=%v sc=%v", resHoldRel, scHoldRel)
	}
	_, _ = callMcpDevicesLegacy(t, c, 10, map[string]interface{}{
		"action": "release", "all": true, "session": "owner-hold",
	})
	resHoldOwner, scHoldOwner := callMcpDevicesLegacy(t, c, 11, map[string]interface{}{
		"action": "release", "owner-session": "owner-hold",
	})
	if resHoldOwner["isError"] != true || int(scHoldOwner["exitCode"].(float64)) != 10 {
		t.Fatalf("expected owner-session owner-hold refused: res=%v sc=%v", resHoldOwner, scHoldOwner)
	}
	_, _ = callMcpDevicesLegacy(t, c, 12, map[string]interface{}{"action": "sweep"})
	afterHold, err := os.ReadFile(holdPath)
	if err != nil || !bytes.Equal(afterHold, holdBytes) {
		t.Fatalf("owner-hold lease changed or removed: err=%v", err)
	}
}

func TestMcpDevicesLeaseE2E_ReleaseOwnershipAllAndOwnerSession(t *testing.T) {
	wd, stateDir, leasesDir := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "r1", "kind": "windows", "ssh": "r1"},
		{"name": "r2", "kind": "windows", "ssh": "r2"},
		{"name": "r3", "kind": "windows", "ssh": "r3"},
		{"name": "r4", "kind": "windows", "ssh": "r4"},
		{"name": "r5", "kind": "windows", "ssh": "r5"},
	})
	c := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c, "rel-client", "1.0")

	callMcpDevicesLegacy(t, c, 2, map[string]interface{}{"action": "claim", "targets": []string{"node:r1", "node:r2"}, "session": "sess-a"})
	callMcpDevicesLegacy(t, c, 3, map[string]interface{}{"action": "claim", "targets": []string{"node:r3"}, "session": "sess-a", "holder": "sub-1"})
	callMcpDevicesLegacy(t, c, 4, map[string]interface{}{"action": "claim", "targets": []string{"node:r4"}, "session": "sess-b"})
	now := time.Now().UTC()
	writeLeaseJSONFile(t, filepath.Join(leasesDir, "node_r5.json"), map[string]interface{}{
		"schema": 1, "id": "node:r5", "sessionId": "owner-hold", "holder": "",
		"claimedAt": now.UnixMilli(), "lastSeenAt": now.UnixMilli(),
	})

	// Foreign session release refused.
	res, sc := callMcpDevicesLegacy(t, c, 5, map[string]interface{}{
		"action": "release", "targets": []string{"node:r1"}, "session": "sess-b",
	})
	if res["isError"] != true || int(sc["exitCode"].(float64)) != 10 || sc["reason"] != reasonConflict || sc["data"].(map[string]interface{})["outcome"] != "refused" {
		t.Fatalf("expected foreign release refused: res=%v sc=%v", res, sc)
	}

	// Sibling holder release refused for both unlabeled and other holder.
	res, sc = callMcpDevicesLegacy(t, c, 6, map[string]interface{}{
		"action": "release", "targets": []string{"node:r1", "node:r3"}, "session": "sess-a", "holder": "sub-2",
	})
	if res["isError"] != true || int(sc["exitCode"].(float64)) != 10 || sc["reason"] != reasonConflict {
		t.Fatalf("expected sibling release refused: res=%v sc=%v", res, sc)
	}

	// all: true for sess-a (unlabeled) removes r1, r2 only; keeps r3, r4, r5.
	res, sc = callMcpDevicesLegacy(t, c, 7, map[string]interface{}{
		"action": "release", "all": true, "session": "sess-a",
	})
	if res["isError"] != false || sc["data"].(map[string]interface{})["outcome"] != "released" {
		t.Fatalf("expected all release ok: res=%v sc=%v", res, sc)
	}
	for _, gone := range []string{"node_r1.json", "node_r2.json"} {
		if _, err := os.Stat(filepath.Join(leasesDir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s removed, err=%v", gone, err)
		}
	}
	for _, kept := range []string{"node_r3.json", "node_r4.json", "node_r5.json"} {
		if _, err := os.Stat(filepath.Join(leasesDir, kept)); err != nil {
			t.Fatalf("expected %s kept, err=%v", kept, err)
		}
	}

	// owner-session cleanup for sess-a removes r3; keeps r4 and owner-hold r5.
	res, sc = callMcpDevicesLegacy(t, c, 8, map[string]interface{}{
		"action": "release", "owner-session": "sess-a",
	})
	if res["isError"] != false || sc["data"].(map[string]interface{})["outcome"] != "released" {
		t.Fatalf("expected owner-session release ok: res=%v sc=%v", res, sc)
	}
	if _, err := os.Stat(filepath.Join(leasesDir, "node_r3.json")); !os.IsNotExist(err) {
		t.Fatalf("expected node_r3.json removed, err=%v", err)
	}
	for _, kept := range []string{"node_r4.json", "node_r5.json"} {
		if _, err := os.Stat(filepath.Join(leasesDir, kept)); err != nil {
			t.Fatalf("expected %s kept, err=%v", kept, err)
		}
	}
}

func TestMcpDevicesLeaseE2E_HostRenewAndForeignWarning(t *testing.T) {
	wd, stateDir, leasesDir := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "Box1", "kind": "windows", "ssh": "box1-ssh"},
		{"name": "Box2", "kind": "windows", "ssh": "box2-ssh"},
	})
	t.Setenv(statedir.EnvOverride, stateDir)
	t.Setenv("FILEDO_AGENT_ID", "sess-caller")

	c := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c, "host-client", "1.0")
	_, sc1 := callMcpDevicesLegacy(t, c, 2, map[string]interface{}{
		"action": "claim", "targets": []string{"Box1"}, "session": "sess-caller", "reason": "own-work",
	})
	if sc1["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("claim Box1 failed: %v", sc1)
	}
	_, sc2 := callMcpDevicesLegacy(t, c, 3, map[string]interface{}{
		"action": "claim", "targets": []string{"Box2"}, "session": "sess-foreign", "holder": "worker-x", "reason": "busy-run",
	})
	if sc2["data"].(map[string]interface{})["outcome"] != "claimed" {
		t.Fatalf("claim Box2 failed: %v", sc2)
	}

	// Backdate Box1 timestamps so renewal advance is unambiguous.
	box1Path := filepath.Join(leasesDir, "node_Box1.json")
	box1Map := readLeaseJSONFile(t, box1Path)
	oldClaimed := time.Now().UTC().Add(-10 * time.Minute).UnixMilli()
	oldSeen := time.Now().UTC().Add(-5 * time.Minute).UnixMilli()
	box1Map["claimedAt"] = oldClaimed
	box1Map["lastSeenAt"] = oldSeen
	writeLeaseJSONFile(t, box1Path, box1Map)

	cfg, err := loadRemoteHosts()
	if err != nil {
		t.Fatalf("loadRemoteHosts: %v", err)
	}
	tools, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	var existsTool mcpTool
	for _, tl := range tools {
		if tl.name == "exists" {
			existsTool = tl
			break
		}
	}
	s := &mcpServer{
		slots:      make(chan struct{}, 2),
		remoteDone: make(chan struct{}),
		remotePoolFactory: func() *remoteMCPPool {
			return testHostHookFakePool(t, cfg)
		},
	}
	t.Cleanup(func() {
		if s.remotePool != nil {
			_ = s.remotePool.Close()
		}
	})
	call := &mcpCall{cancel: make(chan struct{})}

	// MCP host call on Box1 renews own lease, keeps claimedAt frozen, no warning.
	resOwn, err := s.callRemote(call, existsTool, "Box1", map[string]json.RawMessage{"paths": json.RawMessage(`["D:\\a"]`)}, false)
	if err != nil || resOwn["isError"] == true {
		t.Fatalf("MCP callRemote Box1 failed: err=%v res=%v", err, resOwn)
	}
	if strings.Contains(string(resOwn["structuredContent"].(json.RawMessage)), "deviceLeaseWarning") {
		t.Fatalf("unexpected deviceLeaseWarning for own lease")
	}
	box1After := readLeaseJSONFile(t, box1Path)
	if int64(box1After["claimedAt"].(float64)) != oldClaimed {
		t.Fatalf("Box1 claimedAt mutated: got=%v want=%d", box1After["claimedAt"], oldClaimed)
	}
	if int64(box1After["lastSeenAt"].(float64)) <= oldSeen {
		t.Fatalf("Box1 lastSeenAt did not advance: got=%v old=%d", box1After["lastSeenAt"], oldSeen)
	}

	// MCP host call on Box2 warns without refusing.
	resFor, err := s.callRemote(call, existsTool, "Box2", map[string]json.RawMessage{"paths": json.RawMessage(`["D:\\a"]`)}, false)
	if err != nil || resFor["isError"] == true {
		t.Fatalf("MCP callRemote Box2 failed: err=%v res=%v", err, resFor)
	}
	var env map[string]interface{}
	if err := json.Unmarshal(resFor["structuredContent"].(json.RawMessage), &env); err != nil {
		t.Fatal(err)
	}
	warn, ok := env["deviceLeaseWarning"].(map[string]interface{})
	if !ok || warn["key"] != "node:Box2" || warn["sessionId"] != "sess-foreign" || warn["holder"] != "worker-x" || warn["reason"] != "busy-run" {
		t.Fatalf("unexpected MCP deviceLeaseWarning: %v", env["deviceLeaseWarning"])
	}

	// CLI remote host hook renews own lease and emits warning on foreign holder without refusing.
	oldSeen2 := time.Now().UTC().Add(-4 * time.Minute).UnixMilli()
	box1Map = readLeaseJSONFile(t, box1Path)
	box1Map["lastSeenAt"] = oldSeen2
	writeLeaseJSONFile(t, box1Path, box1Map)
	hookOwn := runDeviceHostHookForHost(context.Background(), &cfg, cfg.Hosts[0])
	if hookOwn.Refused || hookOwn.Warning != nil || len(hookOwn.Renewed) != 1 || hookOwn.Renewed[0] != "node:Box1" {
		t.Fatalf("CLI hook own unexpected: %+v", hookOwn)
	}
	box1After2 := readLeaseJSONFile(t, box1Path)
	if int64(box1After2["claimedAt"].(float64)) != oldClaimed || int64(box1After2["lastSeenAt"].(float64)) <= oldSeen2 {
		t.Fatalf("CLI hook did not refresh Box1 properly: %+v", box1After2)
	}
	hookFor := runDeviceHostHookForHost(context.Background(), &cfg, cfg.Hosts[1])
	if hookFor.Refused || hookFor.Warning == nil || hookFor.Warning.Key != "node:Box2" ||
		hookFor.Warning.SessionID != "sess-foreign" || hookFor.Warning.Holder != "worker-x" || hookFor.Warning.Reason != "busy-run" {
		t.Fatalf("CLI hook foreign unexpected: %+v", hookFor)
	}
}

func TestMcpDevicesLeaseE2E_ListReadOnlyClientInfoAndNoHardcodedNames(t *testing.T) {
	wd, stateDir, leasesDir := setupLeaseE2EEnv(t, []map[string]interface{}{
		{"name": "ro-live", "kind": "windows", "ssh": "ro-live"},
		{"name": "ro-dead", "kind": "windows", "ssh": "ro-dead"},
	})

	// Spawn and wait an exited child so its PID is genuinely dead.
	deadCmd := exec.Command(os.Args[0], "-test.run=^TestMcpDevicesLeaseHelperProcess$")
	deadCmd.Env = append(os.Environ(), "FILEDO_TEST_DEVICE_LEASE_HELPER=exit-immediately")
	if err := deadCmd.Run(); err != nil {
		t.Fatal(err)
	}
	deadPID := deadCmd.Process.Pid

	now := time.Now().UTC()
	livePath := filepath.Join(leasesDir, "node_ro-live.json")
	deadPath := filepath.Join(leasesDir, "node_ro-dead.json")
	liveBytes := writeLeaseJSONFile(t, livePath, map[string]interface{}{
		"schema": 1, "id": "node:ro-live", "sessionId": "sess-live", "holder": "",
		"pid": os.Getpid(), "ownerPid": os.Getpid(), "claimedAt": now.Add(-1 * time.Minute).UnixMilli(), "lastSeenAt": now.UnixMilli(),
	})
	deadBytes := writeLeaseJSONFile(t, deadPath, map[string]interface{}{
		"schema": 1, "id": "node:ro-dead", "sessionId": "sess-dead", "holder": "",
		"ownerPid": deadPID, "claimedAt": now.Add(-5 * time.Minute).UnixMilli(), "lastSeenAt": now.Add(-5 * time.Minute).UnixMilli(),
	})
	liveStatBefore, _ := os.Stat(livePath)
	deadStatBefore, _ := os.Stat(deadPath)

	c := startMcpWithStateAndEnv(t, wd, stateDir)
	initMcpLegacyClient(t, c, "ro-client", "3.1")
	for id, args := range map[int]map[string]interface{}{
		2: {},
		3: {"action": "list"},
	} {
		res, _ := callMcpDevicesLegacy(t, c, id, args)
		if res["isError"] != false {
			t.Fatalf("read-only devices call %d failed: %v", id, res)
		}
	}

	entries, err := os.ReadDir(leasesDir)
	if err != nil || len(entries) != 2 {
		t.Fatalf("leasesDir entries changed after read-only list: %v (err=%v)", entries, err)
	}
	if after, _ := os.ReadFile(livePath); sha256.Sum256(after) != sha256.Sum256(liveBytes) {
		t.Fatalf("live lease modified by read-only list")
	}
	if after, _ := os.ReadFile(deadPath); sha256.Sum256(after) != sha256.Sum256(deadBytes) {
		t.Fatalf("dead lease modified or swept by read-only list")
	}
	liveStatAfter, _ := os.Stat(livePath)
	deadStatAfter, _ := os.Stat(deadPath)
	if !liveStatAfter.ModTime().Equal(liveStatBefore.ModTime()) || !deadStatAfter.ModTime().Equal(deadStatBefore.ModTime()) {
		t.Fatalf("lease file modtimes changed after read-only list")
	}

	// Verify initialize clientInfo propagates via env into resolveDeviceLeaseIdentity -> resolveCallerIdentity.
	envMap := map[string]string{
		agentMCPClientNameEnv:    "test-mcp-client",
		agentMCPClientVersionEnv: "9.8.7",
	}
	getenv := func(k string) string { return envMap[k] }
	ci := &agentMCPClientInfo{Name: "test-mcp-client", Version: "9.8.7"}
	if gotEnv := mcpChildExtraEnv("sess-x", ci); !reflect.DeepEqual(gotEnv, []string{
		fileActivitySessionHintEnv + "=sess-x",
		agentMCPClientNameEnv + "=test-mcp-client",
		agentMCPClientVersionEnv + "=9.8.7",
	}) {
		t.Fatalf("mcpChildExtraEnv unexpected: %v", gotEnv)
	}
	caller := resolveCallerIdentity(defaultAgentsConfig(""), agentIdentityOptions{
		ClientInfo: ci,
		Getenv:     getenv,
		SelfPID:    os.Getpid(),
		Ancestors: func() ([]agentAncestorProcess, error) {
			return []agentAncestorProcess{{PID: 123, Name: "agent-host.exe", StartTicks: 100}}, nil
		},
	})
	if caller.ClientName != "test-mcp-client" || caller.ClientVersion != "9.8.7" || caller.Program != "test-mcp-client" {
		t.Fatalf("clientInfo not propagated into resolveCallerIdentity: %+v", caller)
	}
	if _, err := resolveDeviceLeaseIdentity(defaultAgentsConfig(""), defaultRemoteDevicesConfig(), DeviceLeaseCallerOptions{
		Getenv:  getenv,
		SelfPID: os.Getpid(),
		Ancestors: func() ([]agentAncestorProcess, error) {
			return []agentAncestorProcess{{PID: 123, Name: "agent-host.exe", StartTicks: 100}}, nil
		},
	}); err != nil {
		t.Fatalf("resolveDeviceLeaseIdentity with clientInfo env failed: %v", err)
	}

	// Verify zero hardcoded device/lease/canon names.
	forbiddenAll := []string{
		".sza", "portfolio", "device-lease", "sza_portfolio_root",
		"sza-unified-rules", "sza-canon", "canon-home", "spec_catalog",
	}
	forbiddenStore := []string{
		".sza", "portfolio", "device-lease.ps1", "sza_portfolio_root",
		"sza-unified-rules", "sza-canon", "canon-home", "spec_catalog",
		"hw11", "staging", "w25", "szamedia", "canonr-", `p:\contracts`,
	}
	for _, f := range []string{
		"devices_cmd_windows.go", "devices_probe_windows.go", "devices_leases_windows.go",
		"remote_hosts.go", "mcp_tools.go", "mcp_server.go",
	} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		lower := strings.ToLower(string(raw))
		for _, tok := range forbiddenAll {
			if strings.Contains(lower, tok) {
				t.Errorf("%s contains forbidden token %q", f, tok)
			}
		}
	}
	for _, f := range []string{"devices_lease_store_windows.go", "devices_host_hook_windows.go"} {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		lower := strings.ToLower(string(raw))
		for _, tok := range forbiddenStore {
			if strings.Contains(lower, tok) {
				t.Errorf("%s contains forbidden token %q", f, tok)
			}
		}
	}
	list, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	schemaBytes, err := json.Marshal(mcpDescribeTools(list))
	if err != nil {
		t.Fatal(err)
	}
	schemaLower := strings.ToLower(string(schemaBytes))
	instrLower := strings.ToLower(mcpInstructions)
	for _, tok := range forbiddenAll {
		if strings.Contains(schemaLower, tok) {
			t.Errorf("MCP tool schemas contain forbidden token %q", tok)
		}
		if strings.Contains(instrLower, tok) {
			t.Errorf("mcpInstructions contains forbidden token %q", tok)
		}
	}
}
