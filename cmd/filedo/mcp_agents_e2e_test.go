//go:build windows

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"filedo/statedir"
)

func mcpCallAgents(t *testing.T, c *mcpClient, id int, args map[string]interface{}) (map[string]interface{}, map[string]interface{}) {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{
		"name":      mcpAgentsToolName,
		"arguments": args,
	})
	if err != nil {
		t.Fatal(err)
	}
	res := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
	sc, ok := res["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("agents call %d (%v) missing structuredContent: %v", id, args, res)
	}
	return res, sc
}

func mcpInitLegacyWithClientInfo(t *testing.T, c *mcpClient, name, version string) {
	t.Helper()
	params, err := json.Marshal(map[string]interface{}{
		"protocolVersion": mcpLegacyVersion,
		"capabilities":    map[string]interface{}{},
		"clientInfo": map[string]string{
			"name":    name,
			"version": version,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":%s}`, params))
	c.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
}

func cliAgentsJSON(t *testing.T, stateDir string, args ...string) (map[string]interface{}, int) {
	t.Helper()
	full := append([]string{"--json", "agents"}, args...)
	cmd := exec.Command(filedoExe, full...)
	cmd.Dir = stateDir
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+stateDir)
	out, err := cmd.Output()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			t.Fatalf("cli agents %v failed to run: %v", args, err)
		}
	}
	var doc map[string]interface{}
	if jerr := json.Unmarshal(out, &doc); jerr != nil {
		t.Fatalf("cli agents %v invalid JSON (exit %d): %v\n%s", args, exitCode, jerr, out)
	}
	return doc, exitCode
}

func snapshotDirHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		raw, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		sum := sha256.Sum256(raw)
		rel, rerr := filepath.Rel(root, path)
		if rerr != nil {
			return rerr
		}
		out[filepath.ToSlash(rel)] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeAgentsFindingFixture(t *testing.T, rootDir, id, summary string, at time.Time) {
	t.Helper()
	fdir := filepath.Join(rootDir, "findings")
	if err := os.MkdirAll(fdir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := map[string]interface{}{
		"schema":  1,
		"stream":  "findings",
		"at":      at.UTC().Format(time.RFC3339Nano),
		"id":      id,
		"summary": summary,
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fdir, id+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func writeAgentsNameFixture(t *testing.T, rootDir, id, displayName string) {
	t.Helper()
	ndir := filepath.Join(rootDir, "names")
	if err := os.MkdirAll(ndir, 0o700); err != nil {
		t.Fatal(err)
	}
	rec := map[string]interface{}{
		"id":   id,
		"name": displayName,
	}
	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ndir, sanitizeAgentFileToken(id)+".json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMcpAgents_SchemaParityAndClientInfo(t *testing.T) {
	stateDir := t.TempDir()
	rootA := filepath.Join(t.TempDir(), "alpha-chat")
	msgDir := t.TempDir()
	now := time.Now().UTC()
	writeAgentsTestProgress(t, rootA, "agent-a", "AlphaOne", "cli-a", "T-1", "step", "implement", "working", now.Add(-1*time.Minute))
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
			"activityRoots": []map[string]string{
				{"project": "alpha", "path": rootA},
			},
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	c := startMcp(t, stateDir)
	mcpInitLegacyWithClientInfo(t, c, "e2e-mcp-client", "2.4.6")

	// Verify tools/list advertises agents with action enum.
	toolsRaw := c.result(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)["tools"].([]interface{})
	var found bool
	for _, raw := range toolsRaw {
		tool := raw.(map[string]interface{})
		if tool["name"] == mcpAgentsToolName {
			found = true
			props := tool["inputSchema"].(map[string]interface{})["properties"].(map[string]interface{})
			action := props["action"].(map[string]interface{})
			wantEnum := []interface{}{"list", "send", "read", "confirm", "ask", "answer", "exchanges"}
			if !reflect.DeepEqual(action["enum"], wantEnum) {
				t.Fatalf("agents action enum = %v, want %v", action["enum"], wantEnum)
			}
		}
	}
	if !found {
		t.Fatalf("tools/list missing %q tool", mcpAgentsToolName)
	}

	// Send without explicit program: clientInfo enriches caller.program and clientName/clientVersion.
	res, sc := mcpCallAgents(t, c, 3, map[string]interface{}{
		"action":   "send",
		"kind":     "attention",
		"to-agent": "recv-x",
		"text":     "Check clientInfo",
		"agent-id": "sender-x",
	})
	if res["isError"] != false || sc["exitCode"] != float64(0) {
		t.Fatalf("send with clientInfo failed: res=%v sc=%v", res, sc)
	}
	data := sc["data"].(map[string]interface{})
	caller := data["caller"].(map[string]interface{})
	sent := data["sent"].(map[string]interface{})
	sender := sent["sender"].(map[string]interface{})
	if caller["program"] != "e2e-mcp-client" || caller["clientName"] != "e2e-mcp-client" || caller["clientVersion"] != "2.4.6" {
		t.Fatalf("unexpected caller clientInfo enrichment: %v", caller)
	}
	if sender["program"] != "e2e-mcp-client" || data["authority"] != agentMessageAuthority {
		t.Fatalf("unexpected sent sender/authority: sent=%v data=%v", sent, data)
	}

	// Explicit program still wins over clientInfo.
	res2, sc2 := mcpCallAgents(t, c, 4, map[string]interface{}{
		"action":   "send",
		"kind":     "info",
		"to-agent": "recv-x",
		"text":     "Explicit program wins",
		"agent-id": "sender-x",
		"program":  "custom-prog",
	})
	if res2["isError"] != false {
		t.Fatalf("send with explicit program failed: %v", res2)
	}
	caller2 := sc2["data"].(map[string]interface{})["caller"].(map[string]interface{})
	if caller2["program"] != "custom-prog" || caller2["clientName"] != "e2e-mcp-client" || caller2["clientVersion"] != "2.4.6" {
		t.Fatalf("explicit program precedence broken: %v", caller2)
	}

	// Secret redaction parity via MCP and on disk.
	secret := "sk_" + "live_SUPERSECRETTOKEN999888"
	resSec, scSec := mcpCallAgents(t, c, 5, map[string]interface{}{
		"action":   "send",
		"kind":     "attention",
		"to-agent": "recv-sec",
		"text":     "Bearer " + secret + " rotated",
		"agent-id": "sender-x",
	})
	if resSec["isError"] != false {
		t.Fatalf("send secret failed: %v", resSec)
	}
	secData := scSec["data"].(map[string]interface{})
	secSent := secData["sent"].(map[string]interface{})
	if strings.Contains(secSent["text"].(string), secret) {
		t.Fatalf("MCP response leaked secret: %q", secSent["text"])
	}
	diskBytes, err := os.ReadFile(secData["path"].(string))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(diskBytes), secret) {
		t.Fatalf("message file on disk leaked secret: %s", string(diskBytes))
	}

	// Refusal parity: unbounded pause and broadcast target match CLI exitCode=10, reason=bad-argument.
	for idx, tc := range []struct {
		mcp map[string]interface{}
		cli []string
	}{
		{
			mcp: map[string]interface{}{"action": "send", "kind": "pause", "to-agent": "a", "text": "hold"},
			cli: []string{"send", "--kind", "pause", "--to-agent", "a", "--text", "hold", "nohist"},
		},
		{
			mcp: map[string]interface{}{"action": "send", "kind": "info", "to-project": "*", "text": "all"},
			cli: []string{"send", "--kind", "info", "--to-project", "*", "--text", "all", "nohist"},
		},
	} {
		mRes, mSC := mcpCallAgents(t, c, 10+idx, tc.mcp)
		cliDoc, cliCode := cliAgentsJSON(t, stateDir, tc.cli...)
		if mRes["isError"] != true || cliCode != 10 {
			t.Fatalf("refusal %d: mcp isError=%v cli exit=%d", idx, mRes["isError"], cliCode)
		}
		if mSC["exitCode"] != cliDoc["exitCode"] || mSC["reason"] != cliDoc["reason"] || mSC["reason"] != reasonBadArgument {
			t.Fatalf("refusal %d mismatch: mcp=(%v,%v) cli=(%v,%v)", idx, mSC["exitCode"], mSC["reason"], cliDoc["exitCode"], cliDoc["reason"])
		}
	}

	// List and read structuredContent match CLI (stripping volatile timestamps/age).
	_, mcpList := mcpCallAgents(t, c, 20, map[string]interface{}{"action": "list"})
	cliList, code := cliAgentsJSON(t, stateDir, "list", "nohist")
	if code != 0 || mcpList["exitCode"] != float64(0) {
		t.Fatalf("list failed: mcp=%v cli=%d", mcpList["exitCode"], code)
	}
	if !reflect.DeepEqual(withoutVolatileAgentsFields(mcpList["data"]), withoutVolatileAgentsFields(cliList["data"])) {
		t.Fatalf("list data mismatch:\nmcp=%v\ncli=%v", mcpList["data"], cliList["data"])
	}

	_, mcpRead := mcpCallAgents(t, c, 21, map[string]interface{}{
		"action":          "read",
		"agent-id":        "recv-x",
		"no-delivery-ack": true,
	})
	cliRead, code := cliAgentsJSON(t, stateDir, "read", "--agent-id", "recv-x", "--no-delivery-ack", "nohist")
	if code != 0 || mcpRead["exitCode"] != float64(0) {
		t.Fatalf("read failed: mcp=%v cli=%d", mcpRead["exitCode"], code)
	}
	mReadData := mcpRead["data"].(map[string]interface{})
	cReadData := cliRead["data"].(map[string]interface{})
	if !reflect.DeepEqual(mReadData["messages"], cReadData["messages"]) {
		t.Fatalf("read messages mismatch:\nmcp=%v\ncli=%v", mReadData["messages"], cReadData["messages"])
	}
}

func withoutVolatileAgentsFields(raw interface{}) interface{} {
	m, ok := raw.(map[string]interface{})
	if !ok {
		return raw
	}
	cp := make(map[string]interface{}, len(m))
	for k, v := range m {
		if k == "agents" {
			if list, ok := v.([]interface{}); ok {
				out := make([]interface{}, 0, len(list))
				for _, item := range list {
					if am, ok := item.(map[string]interface{}); ok {
						ac := make(map[string]interface{}, len(am))
						for ak, av := range am {
							if ak == "ageSeconds" || ak == "ageMinutes" {
								continue
							}
							ac[ak] = av
						}
						out = append(out, ac)
					} else {
						out = append(out, item)
					}
				}
				cp[k] = out
				continue
			}
		}
		cp[k] = v
	}
	return cp
}

func TestMcpAgents_E2E_EightAcceptanceChecks(t *testing.T) {
	// Check 6 (part A): unconfigured state returns explicit not-configured (exit 2).
	unconfDir := t.TempDir()
	cUnconf := startMcp(t, unconfDir)
	mcpInitLegacyWithClientInfo(t, cUnconf, "unconf-client", "1.0")
	rUnconf, scUnconf := mcpCallAgents(t, cUnconf, 2, map[string]interface{}{"action": "list"})
	if rUnconf["isError"] != true || scUnconf["exitCode"] != float64(2) || scUnconf["reason"] != reasonNotConfigured ||
		scUnconf["data"].(map[string]interface{})["status"] != agentsStatusNotConfigured {
		t.Fatalf("check 6 unconfigured list failed: res=%v sc=%v", rUnconf, scUnconf)
	}

	// Set up two projects with schema-1 progress/, findings/, and names/ fixtures.
	stateDir := t.TempDir()
	rootAlpha := filepath.Join(t.TempDir(), "alpha-chat")
	rootBeta := filepath.Join(t.TempDir(), "beta-chat")
	msgDir := t.TempDir()
	now := time.Now().UTC()

	writeAgentsTestProgress(t, rootAlpha, "agent-a", "AlphaOne", "prog-a", "T-1", "step", "implement", "editing alpha", now.Add(-2*time.Minute))
	writeAgentsFindingFixture(t, rootAlpha, "f-alpha-1", "alpha finding", now.Add(-3*time.Minute))
	writeAgentsNameFixture(t, rootAlpha, "agent-a", "AlphaOne")

	writeAgentsTestProgress(t, rootBeta, "agent-b", "BetaTwo", "prog-b", "T-2", "note", "review", "reviewing beta", now.Add(-5*time.Minute))
	writeAgentsFindingFixture(t, rootBeta, "f-beta-1", "beta finding", now.Add(-4*time.Minute))
	writeAgentsNameFixture(t, rootBeta, "agent-b", "BetaTwo")

	// Check 8 snapshot BEFORE any MCP/CLI operations.
	snapAlpha := snapshotDirHashes(t, rootAlpha)
	snapBeta := snapshotDirHashes(t, rootBeta)

	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
			"activityRoots": []map[string]string{
				{"project": "alpha", "path": rootAlpha},
				{"project": "beta", "path": rootBeta},
			},
			"silentMinutes":    45,
			"retentionMinutes": 180,
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	// Two separate MCP servers simulating two agents in different projects.
	cA := startMcp(t, stateDir)
	mcpInitLegacyWithClientInfo(t, cA, "client-alpha", "1.0")
	cB := startMcp(t, stateDir)
	mcpInitLegacyWithClientInfo(t, cB, "client-beta", "1.0")

	// Check 1: Two agents of different projects see each other in list.
	for label, cl := range map[string]*mcpClient{"A": cA, "B": cB} {
		res, sc := mcpCallAgents(t, cl, 2, map[string]interface{}{"action": "list"})
		if res["isError"] != false || sc["exitCode"] != float64(0) {
			t.Fatalf("check 1 (%s) list failed: %v %v", label, res, sc)
		}
		agents := sc["data"].(map[string]interface{})["agents"].([]interface{})
		if len(agents) != 2 {
			t.Fatalf("check 1 (%s): got %d agents, want 2 (%v)", label, len(agents), agents)
		}
		seen := map[string]bool{}
		for _, raw := range agents {
			a := raw.(map[string]interface{})
			seen[a["project"].(string)+":"+a["id"].(string)] = true
			if a["state"] != "alive" || a["program"] == "" || a["ticket"] == "" || a["ageSeconds"] == nil {
				t.Fatalf("check 1 (%s): incomplete agent row %v", label, a)
			}
		}
		if !seen["alpha:agent-a"] || !seen["beta:agent-b"] {
			t.Fatalf("check 1 (%s): missing expected agents: %v", label, seen)
		}
	}

	// Check 2: Direct message is read only by its addressee (others only with include-others).
	_, scDirect := mcpCallAgents(t, cA, 3, map[string]interface{}{
		"action":   "send",
		"kind":     "attention",
		"to-agent": "agent-b",
		"text":     "Direct ping for agent-b",
		"agent-id": "agent-a",
		"project":  "alpha",
	})
	directID := scDirect["data"].(map[string]interface{})["sent"].(map[string]interface{})["id"].(string)

	_, scBystander := mcpCallAgents(t, cA, 4, map[string]interface{}{
		"action":   "read",
		"agent-id": "agent-c",
		"project":  "gamma",
	})
	if len(scBystander["data"].(map[string]interface{})["messages"].([]interface{})) != 0 {
		t.Fatalf("check 2: bystander saw direct message: %v", scBystander)
	}
	_, scBystanderAll := mcpCallAgents(t, cA, 5, map[string]interface{}{
		"action":          "read",
		"agent-id":        "agent-c",
		"project":         "gamma",
		"include-others":  true,
		"no-delivery-ack": true,
	})
	if len(scBystanderAll["data"].(map[string]interface{})["messages"].([]interface{})) != 1 {
		t.Fatalf("check 2: bystander with include-others expected 1 message: %v", scBystanderAll)
	}
	_, scRecvB := mcpCallAgents(t, cB, 3, map[string]interface{}{
		"action":   "read",
		"agent-id": "agent-b",
		"project":  "beta",
	})
	recvBM := scRecvB["data"].(map[string]interface{})["messages"].([]interface{})
	if len(recvBM) != 1 || recvBM[0].(map[string]interface{})["id"] != directID {
		t.Fatalf("check 2: agent-b did not receive direct message %s: %v", directID, recvBM)
	}

	// Check 4 (on direct message): confirmed message is not shown again unless include-confirmed is true.
	_, scConfB := mcpCallAgents(t, cB, 4, map[string]interface{}{
		"action":   "confirm",
		"msg-id":   directID,
		"note":     "got direct",
		"agent-id": "agent-b",
		"project":  "beta",
	})
	if scConfB["exitCode"] != float64(0) || scConfB["data"].(map[string]interface{})["alreadyConfirmed"] != false {
		t.Fatalf("check 4: confirm failed: %v", scConfB)
	}
	_, scAfterConf := mcpCallAgents(t, cB, 5, map[string]interface{}{
		"action":   "read",
		"agent-id": "agent-b",
		"project":  "beta",
	})
	if len(scAfterConf["data"].(map[string]interface{})["messages"].([]interface{})) != 0 {
		t.Fatalf("check 4: confirmed direct message returned again: %v", scAfterConf)
	}
	_, scWithConf := mcpCallAgents(t, cB, 6, map[string]interface{}{
		"action":            "read",
		"agent-id":          "agent-b",
		"project":           "beta",
		"include-confirmed": true,
	})
	if len(scWithConf["data"].(map[string]interface{})["messages"].([]interface{})) != 1 {
		t.Fatalf("check 4: include-confirmed did not return direct message: %v", scWithConf)
	}

	// Check 3: Project message reaches each of its agents once (until confirmed).
	_, scProj := mcpCallAgents(t, cA, 6, map[string]interface{}{
		"action":     "send",
		"kind":       "info",
		"to-project": "beta",
		"text":       "Notice for beta project",
		"agent-id":   "agent-a",
		"project":    "alpha",
	})
	projID := scProj["data"].(map[string]interface{})["sent"].(map[string]interface{})["id"].(string)

	_, scBeta1Read := mcpCallAgents(t, cB, 7, map[string]interface{}{"action": "read", "agent-id": "beta-1", "project": "beta"})
	_, scBeta2Read := mcpCallAgents(t, cB, 8, map[string]interface{}{"action": "read", "agent-id": "beta-2", "project": "beta"})
	if len(scBeta1Read["data"].(map[string]interface{})["messages"].([]interface{})) != 1 ||
		len(scBeta2Read["data"].(map[string]interface{})["messages"].([]interface{})) != 1 {
		t.Fatalf("check 3: expected both beta agents to read project message: b1=%v b2=%v", scBeta1Read, scBeta2Read)
	}

	// beta-1 confirms -> beta-1 sees 0, beta-2 still sees 1.
	_, _ = mcpCallAgents(t, cB, 9, map[string]interface{}{"action": "confirm", "msg-id": projID, "note": "b1 ok", "agent-id": "beta-1", "project": "beta"})
	_, scBeta1After := mcpCallAgents(t, cB, 10, map[string]interface{}{"action": "read", "agent-id": "beta-1", "project": "beta"})
	_, scBeta2Still := mcpCallAgents(t, cB, 11, map[string]interface{}{"action": "read", "agent-id": "beta-2", "project": "beta"})
	if len(scBeta1After["data"].(map[string]interface{})["messages"].([]interface{})) != 0 ||
		len(scBeta2Still["data"].(map[string]interface{})["messages"].([]interface{})) != 1 {
		t.Fatalf("check 3: confirm by beta-1 affected beta-2 improperly: b1=%v b2=%v", scBeta1After, scBeta2Still)
	}

	// beta-2 confirms -> neither sees it.
	_, _ = mcpCallAgents(t, cB, 12, map[string]interface{}{"action": "confirm", "msg-id": projID, "note": "b2 ok", "agent-id": "beta-2", "project": "beta"})
	_, scBeta2After := mcpCallAgents(t, cB, 13, map[string]interface{}{"action": "read", "agent-id": "beta-2", "project": "beta"})
	if len(scBeta2After["data"].(map[string]interface{})["messages"].([]interface{})) != 0 {
		t.Fatalf("check 3: beta-2 still saw confirmed project message: %v", scBeta2After)
	}

	// Check 5: Sender sees deliveredTo and confirmedBy via both MCP and CLI with matching data.
	_, scSentMCP := mcpCallAgents(t, cA, 7, map[string]interface{}{
		"action":     "read",
		"agent-id":   "agent-a",
		"sent-by-me": true,
	})
	cliSent, cliCode := cliAgentsJSON(t, stateDir, "read", "--agent-id", "agent-a", "--sent-by-me", "nohist")
	if cliCode != 0 {
		t.Fatalf("check 5: cli sent-by-me exit=%d", cliCode)
	}
	mcpSentMsgs := scSentMCP["data"].(map[string]interface{})["messages"].([]interface{})
	cliSentMsgs := cliSent["data"].(map[string]interface{})["messages"].([]interface{})
	if !reflect.DeepEqual(mcpSentMsgs, cliSentMsgs) {
		t.Fatalf("check 5: MCP vs CLI sent-by-me mismatch:\nmcp=%v\ncli=%v", mcpSentMsgs, cliSentMsgs)
	}
	for _, raw := range mcpSentMsgs {
		m := raw.(map[string]interface{})
		switch m["id"] {
		case directID:
			if len(m["deliveredTo"].([]interface{})) != 1 || len(m["confirmedBy"].([]interface{})) != 1 {
				t.Fatalf("check 5: direct message missing delivery/confirm: %v", m)
			}
		case projID:
			if len(m["deliveredTo"].([]interface{})) != 2 || len(m["confirmedBy"].([]interface{})) != 2 {
				t.Fatalf("check 5: project message expected 2 delivered and 2 confirmed: %v", m)
			}
		}
	}

	// Check 7: Concurrent writes and concurrent confirms lose nothing.
	const perWriter = 6
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for wi, cl := range []*mcpClient{cA, cB} {
		wg.Add(1)
		go func(idx int, client *mcpClient) {
			defer wg.Done()
			for j := 0; j < perWriter; j++ {
				reqID := 100 + idx*20 + j
				params, _ := json.Marshal(map[string]interface{}{
					"name": mcpAgentsToolName,
					"arguments": map[string]interface{}{
						"action":     "send",
						"kind":       "info",
						"to-project": "conc-proj",
						"text":       fmt.Sprintf("concurrent-%d-%d", idx, j),
						"agent-id":   fmt.Sprintf("writer-%d", idx),
					},
				})
				// Each goroutine owns its own mcpClient pipe.
				client.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, reqID, params))
				msg := client.next()
				res, ok := msg["result"].(map[string]interface{})
				if !ok || res["isError"] != false {
					errs <- fmt.Errorf("writer %d msg %d failed: %v", idx, j, msg)
					return
				}
			}
		}(wi, cl)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	_, scConcRead := mcpCallAgents(t, cA, 200, map[string]interface{}{
		"action":          "read",
		"agent-id":        "conc-reader",
		"project":         "conc-proj",
		"no-delivery-ack": true,
	})
	if got := len(scConcRead["data"].(map[string]interface{})["messages"].([]interface{})); got != 2*perWriter {
		t.Fatalf("check 7 concurrent sends: got %d messages, want %d", got, 2*perWriter)
	}

	// Concurrent confirms from 6 distinct receivers on one project message.
	_, scTarget := mcpCallAgents(t, cA, 201, map[string]interface{}{
		"action":     "send",
		"kind":       "attention",
		"to-project": "fanout",
		"text":       "Confirm concurrently",
		"agent-id":   "agent-coord",
	})
	fanoutID := scTarget["data"].(map[string]interface{})["sent"].(map[string]interface{})["id"].(string)

	const receivers = 6
	var cwg sync.WaitGroup
	cErrs := make(chan error, receivers)
	for r := 0; r < receivers; r++ {
		cwg.Add(1)
		go func(idx int) {
			defer cwg.Done()
			cliDoc, code := cliAgentsJSON(t, stateDir, "confirm", fanoutID, "--agent-id", fmt.Sprintf("rx-%d", idx), "--note", fmt.Sprintf("ok-%d", idx), "nohist")
			if code != 0 || cliDoc["exitCode"] != float64(0) {
				cErrs <- fmt.Errorf("concurrent confirm rx-%d failed: code=%d doc=%v", idx, code, cliDoc)
			}
		}(r)
	}
	cwg.Wait()
	close(cErrs)
	for err := range cErrs {
		t.Fatal(err)
	}
	_, scCoordSent := mcpCallAgents(t, cA, 202, map[string]interface{}{
		"action":     "read",
		"agent-id":   "agent-coord",
		"sent-by-me": true,
	})
	var foundFanout bool
	for _, raw := range scCoordSent["data"].(map[string]interface{})["messages"].([]interface{}) {
		m := raw.(map[string]interface{})
		if m["id"] == fanoutID {
			foundFanout = true
			if got := len(m["confirmedBy"].([]interface{})); got != receivers {
				t.Fatalf("check 7 concurrent confirms: confirmedBy=%d, want %d (%v)", got, receivers, m["confirmedBy"])
			}
		}
	}
	if !foundFanout {
		t.Fatalf("check 7: fanout message %s missing from sent-by-me", fanoutID)
	}

	// Check 6 (part B): unreadable activity root and file blocking messagesDir return explicit "unknown".
	badStateDir := t.TempDir()
	missingRoot := filepath.Join(t.TempDir(), "missing-root")
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	badCfg, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": blockingFile,
			"activityRoots": []map[string]string{
				{"project": "alpha", "path": missingRoot},
			},
		},
	})
	writeAgentsTestSettings(t, badStateDir, string(badCfg))
	cBad := startMcp(t, badStateDir)
	mcpInitLegacyWithClientInfo(t, cBad, "bad-client", "1.0")

	rBadList, scBadList := mcpCallAgents(t, cBad, 2, map[string]interface{}{"action": "list"})
	badListData := scBadList["data"].(map[string]interface{})
	if rBadList["isError"] != true || scBadList["exitCode"] != float64(2) || scBadList["reason"] != reasonUnreadable ||
		badListData["status"] != agentsStatusUnknown || badListData["unknownRoots"] != float64(1) {
		t.Fatalf("check 6 unreadable root failed: res=%v sc=%v", rBadList, scBadList)
	}
	for idx, badArgs := range []map[string]interface{}{
		{"action": "send", "kind": "info", "to-agent": "x", "text": "hi"},
		{"action": "read", "agent-id": "x"},
		{"action": "confirm", "msg-id": "msg-1", "agent-id": "x"},
	} {
		rBad, scBad := mcpCallAgents(t, cBad, 10+idx, badArgs)
		if rBad["isError"] != true || scBad["exitCode"] != float64(2) || scBad["reason"] != reasonUnreadable ||
			scBad["data"].(map[string]interface{})["status"] != agentsStatusUnknown {
			t.Fatalf("check 6 unreadable messagesDir (%v) failed: res=%v sc=%v", badArgs["action"], rBad, scBad)
		}
	}

	// Check 8: Existing progress/, findings/, and names/ files remain byte-for-byte identical,
	// schema-1 fields intact, and all new files live strictly under messagesDir/messages and messagesDir/acks.
	if afterAlpha := snapshotDirHashes(t, rootAlpha); !reflect.DeepEqual(snapAlpha, afterAlpha) {
		t.Fatalf("check 8: rootAlpha modified:\nbefore=%v\nafter=%v", snapAlpha, afterAlpha)
	}
	if afterBeta := snapshotDirHashes(t, rootBeta); !reflect.DeepEqual(snapBeta, afterBeta) {
		t.Fatalf("check 8: rootBeta modified:\nbefore=%v\nafter=%v", snapBeta, afterBeta)
	}
	entries, err := os.ReadDir(msgDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.Name() != "messages" && e.Name() != "acks" {
			t.Fatalf("check 8: unexpected entry %q in messagesDir", e.Name())
		}
	}
	pFiles, err := filepath.Glob(filepath.Join(rootAlpha, "progress", "*.json"))
	if err != nil || len(pFiles) != 1 {
		t.Fatalf("check 8: expected 1 progress file in rootAlpha, got %v (err=%v)", pFiles, err)
	}
	pRaw, err := os.ReadFile(pFiles[0])
	if err != nil {
		t.Fatal(err)
	}
	var pDoc map[string]interface{}
	if err := json.Unmarshal(pRaw, &pDoc); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema", "stream", "at", "agent", "kind", "ticket", "phase", "note"} {
		if _, ok := pDoc[key]; !ok {
			t.Fatalf("check 8: progress record missing schema-1 key %q: %v", key, pDoc)
		}
	}
}

func TestMcpAgents_E2E_WaitMessageAndNoteChecks(t *testing.T) {
	callMCPTool := func(t *testing.T, cl *mcpClient, id int, name string, args map[string]interface{}) (map[string]interface{}, map[string]interface{}, string) {
		t.Helper()
		params, err := json.Marshal(map[string]interface{}{
			"name":      name,
			"arguments": args,
		})
		if err != nil {
			t.Fatal(err)
		}
		res := cl.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
		text := ""
		if content, ok := res["content"].([]interface{}); ok && len(content) > 0 {
			if first, ok := content[0].(map[string]interface{}); ok {
				text, _ = first["text"].(string)
			}
		}
		sc, _ := res["structuredContent"].(map[string]interface{})
		return res, sc, text
	}
	noteOf := func(sc map[string]interface{}) map[string]interface{} {
		if sc == nil {
			return nil
		}
		n, _ := sc["agentMessages"].(map[string]interface{})
		return n
	}

	stateDir := t.TempDir()
	msgDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(msgDir, "messages"), 0o700); err != nil {
		t.Fatal(err)
	}
	cfgJSON, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": msgDir,
			"idEnv":       []string{"TEST_MCP_E2E_AGENT_ID"},
			"projectEnv":  "TEST_MCP_E2E_PROJECT",
			"ticketEnv":   "TEST_MCP_E2E_TICKET",
		},
	})
	writeAgentsTestSettings(t, stateDir, string(cfgJSON))

	t.Setenv("TEST_MCP_E2E_AGENT_ID", "e2e-agent-1")
	t.Setenv("TEST_MCP_E2E_PROJECT", "e2e-proj")
	t.Setenv("TEST_MCP_E2E_TICKET", "E2E-1")

	sampleFile := filepath.Join(stateDir, "sample.txt")
	if err := os.WriteFile(sampleFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}

	c := startMcp(t, stateDir)
	mcpInitLegacyWithClientInfo(t, c, "e2e-wait-client", "3.1.0")

	// Baseline: no waiting message -> no agentMessages field.
	nextID := 2
	resBase, scBase, txtBase := callMCPTool(t, c, nextID, "exists", map[string]interface{}{"paths": []string{sampleFile}})
	nextID++
	if resBase["isError"] != false || scBase["exitCode"] != float64(0) || scBase["verdict"] != "Done" || noteOf(scBase) != nil || strings.Contains(txtBase, "agentMessages") {
		t.Fatalf("baseline exists unexpected: res=%v sc=%v txt=%q", resBase, scBase, txtBase)
	}

	// Check 1: Non-urgent attention and info messages are noted once, absent on the next answer.
	for _, tc := range []struct {
		kind   string
		secret string
		sender string
	}{
		{"attention", "SECRET_ATTN_BODY_1955", "SenderAttn"},
		{"info", "SECRET_INFO_BODY_1955", "SenderInfo"},
	} {
		doc, code := cliAgentsJSON(t, stateDir, "send", "--kind", tc.kind, "--to-agent", "e2e-agent-1",
			"--agent-id", "sender-a", "--agent-name", tc.sender, "--text", tc.secret, "nohist")
		if code != 0 {
			t.Fatalf("check 1 send %s failed (exit %d): %v", tc.kind, code, doc)
		}
		r1, sc1, txt1 := callMCPTool(t, c, nextID, "exists", map[string]interface{}{"paths": []string{sampleFile}})
		nextID++
		n1 := noteOf(sc1)
		if r1["isError"] != false || sc1["exitCode"] != float64(0) || sc1["verdict"] != "Done" {
			t.Fatalf("check 1 %s changed tool result: res=%v sc=%v", tc.kind, r1, sc1)
		}
		if n1 == nil || n1["waiting"] != float64(1) || n1["topKind"] != tc.kind || n1["sender"] != tc.sender || n1["readWith"] != "agents" {
			t.Fatalf("check 1 %s bad note: %v (txt=%q)", tc.kind, n1, txt1)
		}
		if strings.Contains(txt1, tc.secret) {
			t.Fatalf("check 1 %s leaked message body: %s", tc.kind, txt1)
		}
		r2, sc2, txt2 := callMCPTool(t, c, nextID, "exists", map[string]interface{}{"paths": []string{sampleFile}})
		nextID++
		if r2["isError"] != false || noteOf(sc2) != nil || strings.Contains(txt2, "agentMessages") {
			t.Fatalf("check 1 %s repeated on next answer: sc=%v txt=%q", tc.kind, sc2, txt2)
		}
	}

	// Check 2: Unconfirmed stop and active pause repeat until confirmed via MCP agents confirm.
	for _, tc := range []struct {
		kind   string
		extra  []string
		secret string
	}{
		{"stop", nil, "SECRET_STOP_BODY_1955"},
		{"pause", []string{"--ttl-minutes", "30"}, "SECRET_PAUSE_BODY_1955"},
	} {
		args := append([]string{"send", "--kind", tc.kind, "--to-agent", "e2e-agent-1",
			"--agent-id", "lead-1", "--agent-name", "Lead", "--text", tc.secret}, tc.extra...)
		args = append(args, "nohist")
		doc, code := cliAgentsJSON(t, stateDir, args...)
		if code != 0 {
			t.Fatalf("check 2 send %s failed (exit %d): %v", tc.kind, code, doc)
		}
		msgID := doc["data"].(map[string]interface{})["sent"].(map[string]interface{})["id"].(string)

		for attempt := 1; attempt <= 2; attempt++ {
			res, sc, txt := callMCPTool(t, c, nextID, "exists", map[string]interface{}{"paths": []string{sampleFile}})
			nextID++
			n := noteOf(sc)
			if res["isError"] != false || n == nil || n["topKind"] != tc.kind || n["waiting"] != float64(1) || n["readWith"] != "agents" {
				t.Fatalf("check 2 %s attempt %d expected repeating note, got res=%v sc=%v", tc.kind, attempt, res, sc)
			}
			if strings.Contains(txt, tc.secret) {
				t.Fatalf("check 2 %s leaked body text: %s", tc.kind, txt)
			}
		}

		rConf, scConf, txtConf := callMCPTool(t, c, nextID, mcpAgentsToolName, map[string]interface{}{
			"action": "confirm",
			"msg-id": msgID,
			"note":   "confirmed in e2e",
		})
		nextID++
		if rConf["isError"] != false || scConf["exitCode"] != float64(0) || noteOf(scConf) != nil || strings.Contains(txtConf, `"agentMessages"`) {
			t.Fatalf("check 2 %s confirm did not clear note immediately: res=%v sc=%v txt=%q", tc.kind, rConf, scConf, txtConf)
		}
		_, scAfter, txtAfter := callMCPTool(t, c, nextID, "exists", map[string]interface{}{"paths": []string{sampleFile}})
		nextID++
		if noteOf(scAfter) != nil || strings.Contains(txtAfter, "agentMessages") {
			t.Fatalf("check 2 %s note still present after confirm: sc=%v txt=%q", tc.kind, scAfter, txtAfter)
		}
	}

	// Check 3: No waiting message and missing/unreadable store leave the MCP answer unchanged.
	stableFields := func(sc map[string]interface{}) map[string]interface{} {
		out := map[string]interface{}{}
		for _, k := range []string{"schemaVersion", "command", "status", "verdict", "exitCode", "data"} {
			out[k] = sc[k]
		}
		return out
	}
	wantFields := stableFields(scBase)

	otherMsgDir := t.TempDir()
	otherStateDir := t.TempDir()
	otherCfgRaw, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": otherMsgDir,
			"idEnv":       []string{"TEST_MCP_E2E_AGENT_ID"},
		},
	})
	writeAgentsTestSettings(t, otherStateDir, string(otherCfgRaw))
	otherCfg, cerr := parseAgentsConfig(otherCfgRaw, filepath.Join(otherStateDir, cliSettingsFileName))
	if cerr != nil {
		t.Fatal(cerr)
	}
	mustSendNoteMsg(t, otherCfg, agentSendRequest{
		Kind: agentMsgKindStop, ToAgent: "someone-else", MsgID: "msg-other-e2e-1",
		Sender: agentIdentity{ID: "s"}, Text: "not for caller",
	}, time.Now().UTC())

	emptyStateDir := t.TempDir()
	emptyMsgDir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(emptyMsgDir, "messages"), 0o700)
	emptyCfgRaw, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": emptyMsgDir}})
	writeAgentsTestSettings(t, emptyStateDir, string(emptyCfgRaw))

	missingStateDir := t.TempDir()
	missingCfgRaw, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": filepath.Join(t.TempDir(), "does-not-exist")}})
	writeAgentsTestSettings(t, missingStateDir, string(missingCfgRaw))

	unreadableStateDir := t.TempDir()
	blockingFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blockingFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	unreadableCfgRaw, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": blockingFile}})
	writeAgentsTestSettings(t, unreadableStateDir, string(unreadableCfgRaw))

	for _, tc := range []struct {
		label string
		dir   string
	}{
		{"unconfigured", t.TempDir()},
		{"empty-messages", emptyStateDir},
		{"other-agents-only", otherStateDir},
		{"missing-messagesDir", missingStateDir},
		{"unreadable-messagesDir", unreadableStateDir},
	} {
		cl := startMcp(t, tc.dir)
		mcpInitLegacyWithClientInfo(t, cl, "e2e-check3", "1.0")
		res, sc, txt := callMCPTool(t, cl, 2, "exists", map[string]interface{}{"paths": []string{sampleFile}})
		if res["isError"] != false || noteOf(sc) != nil || strings.Contains(txt, "agentMessages") {
			t.Fatalf("check 3 (%s) altered answer: res=%v sc=%v txt=%q", tc.label, res, sc, txt)
		}
		if got := stableFields(sc); !reflect.DeepEqual(got, wantFields) {
			t.Fatalf("check 3 (%s) structuredContent mismatch:\ngot=%v\nwant=%v", tc.label, got, wantFields)
		}
	}

	// Check 4: MCP wait with message: true.
	// 4a. tools/list advertises compact wait message parameters.
	toolsRaw := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/list"}`, nextID))["tools"].([]interface{})
	nextID++
	var foundWait bool
	for _, raw := range toolsRaw {
		tool := raw.(map[string]interface{})
		if tool["name"] == "wait" {
			foundWait = true
			props := tool["inputSchema"].(map[string]interface{})["properties"].(map[string]interface{})
			for _, p := range []string{"message", "kind", "agent-id", "project", "ticket"} {
				if _, ok := props[p]; !ok {
					t.Fatalf("check 4a: wait tool missing property %q", p)
				}
			}
		}
	}
	if !foundWait {
		t.Fatal("check 4a: tools/list missing wait tool")
	}

	// 4b. Remote host refusal (local-only) fails fast instead of probing for timeout.
	remStart := time.Now()
	rRem, _, txtRem := callMCPTool(t, c, nextID, "wait", map[string]interface{}{
		"message": true,
		"timeout": "2s",
		"host":    "remote-box",
	})
	nextID++
	if rRem["isError"] != true || !strings.Contains(strings.ToLower(txtRem), "local-only") || time.Since(remStart) > 1500*time.Millisecond {
		t.Fatalf("check 4b: expected fast local-only refusal, got err=%v elapsed=%v txt=%q", rRem["isError"], time.Since(remStart), txtRem)
	}

	// 4c. Pre-existing unconfirmed pause does not wake wait; new matching attention wakes promptly and read-only.
	preDoc, preCode := cliAgentsJSON(t, stateDir, "send", "--kind", "pause", "--to-agent", "e2e-wait-rx",
		"--ttl-minutes", "30", "--agent-id", "sender-pre", "--text", "pre-existing pause", "nohist")
	if preCode != 0 {
		t.Fatalf("check 4c pre-seed pause failed (exit %d): %v", preCode, preDoc)
	}

	cWait := startMcp(t, stateDir)
	mcpInitLegacyWithClientInfo(t, cWait, "e2e-wait-rx-client", "3.1.0")
	type waitOut struct {
		res map[string]interface{}
		sc  map[string]interface{}
		txt string
	}
	waitCh := make(chan waitOut, 1)
	waitStarted := time.Now()
	go func() {
		params, _ := json.Marshal(map[string]interface{}{
			"name": "wait",
			"arguments": map[string]interface{}{
				"message":  true,
				"kind":     []string{"stop", "attention"},
				"agent-id": "e2e-wait-rx",
				"timeout":  "5s",
				"poll":     "50ms",
			},
		})
		cWait.send(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":%s}`, params))
		msg := cWait.next()
		res, _ := msg["result"].(map[string]interface{})
		txt := ""
		if content, ok := res["content"].([]interface{}); ok && len(content) > 0 {
			if first, ok := content[0].(map[string]interface{}); ok {
				txt, _ = first["text"].(string)
			}
		}
		sc, _ := res["structuredContent"].(map[string]interface{})
		waitCh <- waitOut{res: res, sc: sc, txt: txt}
	}()

	time.Sleep(150 * time.Millisecond)
	newDoc, newCode := cliAgentsJSON(t, stateDir, "send", "--kind", "attention", "--to-agent", "e2e-wait-rx",
		"--agent-id", "sender-w", "--agent-name", "SenderW", "--text", "WAIT_SECRET_BODY_1955", "nohist")
	if newCode != 0 {
		t.Fatalf("check 4c send new attention failed (exit %d): %v", newCode, newDoc)
	}
	newID := newDoc["data"].(map[string]interface{})["sent"].(map[string]interface{})["id"].(string)

	var gotWait waitOut
	select {
	case gotWait = <-waitCh:
	case <-time.After(5 * time.Second):
		t.Fatal("check 4c: MCP wait --message did not finish in time")
	}
	waitElapsed := time.Since(waitStarted)
	if gotWait.res["isError"] != false || gotWait.sc["exitCode"] != float64(0) || waitElapsed >= 4*time.Second {
		t.Fatalf("check 4c: wait failed or slow (%v): res=%v sc=%v", waitElapsed, gotWait.res, gotWait.sc)
	}
	wData := gotWait.sc["data"].(map[string]interface{})
	wMsg := wData["message"].(map[string]interface{})
	if wData["condition"] != "agent-message" || wData["satisfied"] != true ||
		wMsg["id"] != newID || wMsg["kind"] != "attention" || wMsg["readWith"] != "agents" {
		t.Fatalf("check 4c: unexpected wait data: %v", wData)
	}
	if strings.Contains(gotWait.txt, "WAIT_SECRET_BODY_1955") {
		t.Fatalf("check 4c: wait leaked message body: %s", gotWait.txt)
	}
	// Strictly read-only: no delivered/confirmed ack written for newID.
	if ackEntries, aerr := os.ReadDir(filepath.Join(msgDir, "acks")); aerr == nil {
		for _, e := range ackEntries {
			if strings.HasPrefix(e.Name(), newID+"_") {
				t.Fatalf("check 4c: wait wrote unexpected ack file %s", e.Name())
			}
		}
	}

	// 4d. Timeout when no new message arrives.
	rTO, scTO, _ := callMCPTool(t, cWait, 3, "wait", map[string]interface{}{
		"message":  true,
		"agent-id": "e2e-wait-rx",
		"timeout":  "250ms",
		"poll":     "50ms",
	})
	if rTO["isError"] != true || scTO["exitCode"] != float64(2) || scTO["reason"] != reasonTimeout {
		t.Fatalf("check 4d: expected timeout exit 2, got res=%v sc=%v", rTO, scTO)
	}
	toData := scTO["data"].(map[string]interface{})
	if toData["condition"] != "agent-message" || toData["satisfied"] != false || toData["message"] != nil {
		t.Fatalf("check 4d: unexpected timeout data: %v", toData)
	}
}

func TestMcpAgents_NoMessageOverheadE2E(t *testing.T) {
	const iters = 200
	sampleFile := filepath.Join(t.TempDir(), "probe.txt")
	if err := os.WriteFile(sampleFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TEST_MCP_BENCH_AGENT_ID", "bench-agent")

	measure := func(label, stateDir string) float64 {
		t.Helper()
		cl := startMcp(t, stateDir)
		mcpInitLegacyWithClientInfo(t, cl, "e2e-bench", "1.0")
		argsJSON, _ := json.Marshal(map[string]interface{}{"name": "exists", "arguments": map[string]interface{}{"paths": []string{sampleFile}}})
		call := func(id int) {
			res := cl.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, argsJSON))
			sc, _ := res["structuredContent"].(map[string]interface{})
			if res["isError"] != false || sc["agentMessages"] != nil {
				t.Fatalf("%s call %d unexpected result: %v", label, id, res)
			}
		}
		// Warm cache once.
		call(2)
		start := time.Now()
		for i := 0; i < iters; i++ {
			call(3 + i)
		}
		elapsed := time.Since(start)
		usPerCall := float64(elapsed.Microseconds()) / float64(iters)
		t.Logf("e2e-overhead[%s]: %d calls in %v (%.2f us/call)", label, iters, elapsed, usPerCall)
		return usPerCall
	}

	unconfDir := t.TempDir()
	unconfUS := measure("unconfigured", unconfDir)

	emptyStateDir := t.TempDir()
	emptyMsgDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(emptyMsgDir, "messages"), 0o700); err != nil {
		t.Fatal(err)
	}
	emptyCfg, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": emptyMsgDir,
			"idEnv":       []string{"TEST_MCP_BENCH_AGENT_ID"},
		},
	})
	writeAgentsTestSettings(t, emptyStateDir, string(emptyCfg))
	emptyUS := measure("empty-messages", emptyStateDir)

	popStateDir := t.TempDir()
	popMsgDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(popMsgDir, "messages"), 0o700); err != nil {
		t.Fatal(err)
	}
	popCfgRaw, _ := json.Marshal(map[string]interface{}{
		"agents": map[string]interface{}{
			"messagesDir": popMsgDir,
			"idEnv":       []string{"TEST_MCP_BENCH_AGENT_ID"},
		},
	})
	writeAgentsTestSettings(t, popStateDir, string(popCfgRaw))
	popCfg, err := parseAgentsConfig(popCfgRaw, filepath.Join(popStateDir, cliSettingsFileName))
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().UTC()
	for i := 0; i < 100; i++ {
		mustSendNoteMsg(t, popCfg, agentSendRequest{
			Kind: agentMsgKindInfo, ToAgent: fmt.Sprintf("other-%03d", i), MsgID: fmt.Sprintf("msg-e2e-b-%03d", i),
			Sender: agentIdentity{ID: "sender"}, Text: "unrelated",
		}, base)
	}
	popUS := measure("populated-100-others", popStateDir)

	t.Logf("e2e-overhead-delta: empty-vs-unconfigured=%+.2f us/call, populated-100-vs-unconfigured=%+.2f us/call",
		emptyUS-unconfUS, popUS-unconfUS)
}
