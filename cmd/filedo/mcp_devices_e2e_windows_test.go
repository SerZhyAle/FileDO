//go:build windows

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"filedo/statedir"
)

func buildFakeDevicesProbes(t *testing.T) (binDir, adbExe, adbStateFile string) {
	t.Helper()
	binDir = t.TempDir()
	srcDir := t.TempDir()
	src := `package main

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	base := strings.ToLower(filepath.Base(os.Args[0]))
	if base == "adb.exe" {
		data, err := os.ReadFile(os.Getenv("FILEDO_TEST_ADB_STATE"))
		if err != nil {
			os.Exit(1)
		}
		_, _ = os.Stdout.Write(data)
		return
	}
	for _, arg := range os.Args[1:] {
		switch arg {
		case "win-on":
			os.Exit(0)
		case "win-hung":
			time.Sleep(15 * time.Second)
			os.Exit(255)
		}
	}
	os.Exit(255)
}
`
	srcFile := filepath.Join(srcDir, "main.go")
	if err := os.WriteFile(srcFile, []byte(src), 0o600); err != nil {
		t.Fatal(err)
	}
	sshExe := filepath.Join(binDir, "ssh.exe")
	cmd := exec.Command("go", "build", "-o", sshExe, srcFile)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build fake probe stub: %v\n%s", err, out)
	}
	adbExe = filepath.Join(binDir, "adb.exe")
	data, err := os.ReadFile(sshExe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(adbExe, data, 0o700); err != nil {
		t.Fatal(err)
	}
	adbStateFile = filepath.Join(t.TempDir(), "adb-devices.txt")
	if err := os.WriteFile(adbStateFile, []byte("List of devices attached\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return binDir, adbExe, adbStateFile
}

func envWithDevicesTest(stateDir, binDir, adbStateFile string) []string {
	env := os.Environ()
	out := make([]string, 0, len(env)+3)
	for _, kv := range env {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "PATH=") ||
			strings.HasPrefix(upper, strings.ToUpper(statedir.EnvOverride)+"=") ||
			strings.HasPrefix(upper, "FILEDO_TEST_ADB_STATE=") {
			continue
		}
		out = append(out, kv)
	}
	out = append(out,
		"PATH="+binDir+";"+os.Getenv("PATH"),
		statedir.EnvOverride+"="+stateDir,
		"FILEDO_TEST_ADB_STATE="+adbStateFile,
	)
	return out
}

func startMcpDevicesEnv(t *testing.T, wd, stateDir, binDir, adbStateFile string) *mcpClient {
	t.Helper()
	cmd := exec.Command(filedoExe, "mcp")
	cmd.Dir = wd
	cmd.Env = envWithDevicesTest(stateDir, binDir, adbStateFile)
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
				if rerr != io.EOF {
					return
				}
				return
			}
		}
	}()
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

func runCLIDevicesEnv(t *testing.T, wd, stateDir, binDir, adbStateFile string, args ...string) (map[string]interface{}, int) {
	t.Helper()
	cmdArgs := append([]string{"devices", "--json", "nohist"}, args...)
	cmd := exec.Command(filedoExe, cmdArgs...)
	cmd.Dir = wd
	cmd.Env = envWithDevicesTest(stateDir, binDir, adbStateFile)
	out, err := cmd.Output()
	code := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			code = exitErr.ExitCode()
		} else {
			t.Fatalf("run cli devices: %v", err)
		}
	}
	trimmed := bytes.TrimSpace(out)
	var doc map[string]interface{}
	if jerr := json.Unmarshal(trimmed, &doc); jerr != nil {
		t.Fatalf("cli devices invalid json (code=%d): %v\n%s", code, jerr, string(trimmed))
	}
	return doc, code
}

func callMcpDevices(t *testing.T, c *mcpClient, id int, arguments map[string]interface{}) (map[string]interface{}, map[string]interface{}) {
	t.Helper()
	argBytes, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"devices","arguments":%s,%s}}`, id, argBytes, mcpTestMeta)
	res := c.result(req)
	sc, ok := res["structuredContent"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing structuredContent: %v", res)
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

func normalizeDevicesEnvelopeForParity(doc map[string]interface{}) map[string]interface{} {
	raw, _ := json.Marshal(doc)
	var cp map[string]interface{}
	_ = json.Unmarshal(raw, &cp)
	delete(cp, "elapsedMs")
	delete(cp, "startedAt")
	delete(cp, "finishedAt")
	if nums, ok := cp["numbers"].(map[string]interface{}); ok {
		delete(nums, "probeAgeMs")
	}
	if data, ok := cp["data"].(map[string]interface{}); ok {
		delete(data, "probeAgeMs")
		if devs, ok := data["devices"].([]interface{}); ok {
			for _, item := range devs {
				if dev, ok := item.(map[string]interface{}); ok {
					delete(dev, "probeAgeMs")
					if lease, ok := dev["lease"].(map[string]interface{}); ok {
						delete(lease, "lastActivityAgeSeconds")
					}
				}
			}
		}
	}
	return cp
}

func decodeDevicesFromEnvelope(t *testing.T, doc map[string]interface{}) map[string]DeviceStatus {
	t.Helper()
	data, ok := doc["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing data in envelope: %v", doc)
	}
	raw, err := json.Marshal(data["devices"])
	if err != nil {
		t.Fatal(err)
	}
	var devs []DeviceStatus
	if err := json.Unmarshal(raw, &devs); err != nil {
		t.Fatalf("decode devices: %v", err)
	}
	return mapDevicesByName(devs)
}

func writeTestSettings(t *testing.T, stateDir string, payload map[string]interface{}) {
	t.Helper()
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stateDir, cliSettingsFileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMcpDevicesE2E_ParityOfflineBoundedTimeoutLeaseAndReadOnly(t *testing.T) {
	binDir, adbExe, adbStateFile := buildFakeDevicesProbes(t)
	wd := t.TempDir()
	stateDir := t.TempDir()
	leasesDir := t.TempDir()

	now := time.Now().UTC()
	leasePath := filepath.Join(leasesDir, "node_win-on.json")
	leasePayload := map[string]interface{}{
		"schema":     1,
		"id":         "node:win-on",
		"sessionId":  "sess-other-42",
		"holder":     "worker-b",
		"project":    "demo-proj",
		"pid":        os.Getpid(),
		"reason":     "running e2e verification",
		"claimedAt":  now.Add(-20 * time.Second).UnixMilli(),
		"lastSeenAt": now.Add(-10 * time.Second).UnixMilli(),
	}
	origLease, err := json.MarshalIndent(leasePayload, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(leasePath, origLease, 0o600); err != nil {
		t.Fatal(err)
	}
	leaseInfoBefore, err := os.Stat(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	leaseHashBefore := sha256.Sum256(origLease)

	if err := os.WriteFile(adbStateFile, []byte("List of devices attached\nSER-PHONE-1\tdevice model:TestModel product:TestProd\nSER-EXTRA-9\tdevice\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeTestSettings(t, stateDir, map[string]interface{}{
		"adbPath": adbExe,
		"devices": map[string]interface{}{
			"leasesDir":       leasesDir,
			"probeTimeoutMs":  600,
			"cacheTtlSeconds": 30,
		},
		"hosts": []map[string]interface{}{
			{"name": "win-on", "kind": "windows", "ssh": "win-on"},
			{"name": "win-off", "kind": "windows", "ssh": "win-off"},
			{"name": "win-hung", "kind": "windows", "ssh": "win-hung"},
			{"name": "phone-1", "kind": "android", "serial": "SER-PHONE-1", "leaseKey": "SER-PHONE-1"},
		},
	})

	c := startMcpDevicesEnv(t, wd, stateDir, binDir, adbStateFile)

	// Check 1 (bounded timeout on off/silent devices) + Check 3 (lease holder visible).
	start := time.Now()
	res1, sc1 := callMcpDevices(t, c, 1, map[string]interface{}{"fresh": true, "timeout": "400ms"})
	elapsed := time.Since(start)
	if res1["isError"] != false {
		t.Fatalf("devices call failed: %v", res1)
	}
	if elapsed >= 4*time.Second {
		t.Fatalf("devices took %s; silent host should be bounded near 400ms (stub sleeps 15s)", elapsed)
	}
	data1 := sc1["data"].(map[string]interface{})
	if data1["leasesStatus"] != devicesLeasesStatusOK || data1["adbStatus"] != devicesADBStatusOK || data1["probeCached"] != false {
		t.Fatalf("unexpected data1 metadata: %v", data1)
	}
	devs1 := decodeDevicesFromEnvelope(t, sc1)
	if len(devs1) != 5 {
		t.Fatalf("got %d devices, want 5: %+v", len(devs1), devs1)
	}
	winOn := devs1["win-on"]
	if !winOn.Configured || !winOn.Connected || winOn.ConnectionState != devicesConnConnected || winOn.Use != devicesUseInUse || winOn.Lease == nil {
		t.Fatalf("unexpected win-on: %+v", winOn)
	}
	if winOn.Lease.SessionID != "sess-other-42" || winOn.Lease.Holder != "worker-b" || winOn.Lease.Project != "demo-proj" ||
		winOn.Lease.Reason != "running e2e verification" || winOn.Lease.LastActivityAt == "" ||
		winOn.Lease.LastActivityAgeSeconds == nil || *winOn.Lease.LastActivityAgeSeconds < 5 ||
		winOn.Lease.OwnerProcessAlive != devicesOwnerAliveYes {
		t.Fatalf("unexpected win-on lease: %+v", winOn.Lease)
	}
	if d := devs1["win-off"]; !d.Configured || d.Connected || d.ConnectionState != devicesConnDisconnected || d.Use != devicesUseFree || d.Lease != nil {
		t.Fatalf("unexpected win-off: %+v", d)
	}
	if d := devs1["win-hung"]; !d.Configured || d.Connected || d.ConnectionState != devicesConnDisconnected || d.Use != devicesUseFree || d.Lease != nil {
		t.Fatalf("unexpected win-hung: %+v", d)
	}
	if d := devs1["phone-1"]; !d.Configured || !d.Connected || d.ConnectionState != devicesConnConnected || d.Use != devicesUseFree || d.Lease != nil {
		t.Fatalf("unexpected phone-1: %+v", d)
	}
	if d := devs1["SER-EXTRA-9"]; d.Configured || !d.Connected || d.ConnectionState != devicesConnConnected || d.Use != devicesUseFree || d.Lease != nil {
		t.Fatalf("unexpected SER-EXTRA-9: %+v", d)
	}

	// MCP/CLI exact schema & answer parity on warm cache.
	cliDoc, cliCode := runCLIDevicesEnv(t, wd, stateDir, binDir, adbStateFile)
	if cliCode != 0 {
		t.Fatalf("cli devices exit=%d doc=%v", cliCode, cliDoc)
	}
	resWarm, scWarm := callMcpDevices(t, c, 2, map[string]interface{}{})
	if resWarm["isError"] != false {
		t.Fatalf("warm mcp devices failed: %v", resWarm)
	}
	if scWarm["data"].(map[string]interface{})["probeCached"] != true || cliDoc["data"].(map[string]interface{})["probeCached"] != true {
		t.Fatalf("expected warm cache hit: mcp=%v cli=%v", scWarm["data"], cliDoc["data"])
	}
	normMcp := normalizeDevicesEnvelopeForParity(scWarm)
	normCLI := normalizeDevicesEnvelopeForParity(cliDoc)
	if !reflect.DeepEqual(normMcp, normCLI) {
		t.Fatalf("MCP and CLI envelopes differ:\nmcp=%v\ncli=%v", normMcp, normCLI)
	}

	// MCP filter checks & invalid-argument refusals.
	_, scAndroid := callMcpDevices(t, c, 3, map[string]interface{}{"kind": "android"})
	devsAndroid := decodeDevicesFromEnvelope(t, scAndroid)
	if len(devsAndroid) != 2 || devsAndroid["phone-1"].Name != "phone-1" || devsAndroid["SER-EXTRA-9"].Name != "SER-EXTRA-9" {
		t.Fatalf("kind=android filter got: %+v", devsAndroid)
	}
	_, scWinOn := callMcpDevices(t, c, 4, map[string]interface{}{"kind": "windows", "name": "win-on"})
	devsWinOn := decodeDevicesFromEnvelope(t, scWinOn)
	if len(devsWinOn) != 1 || devsWinOn["win-on"].Name != "win-on" {
		t.Fatalf("kind=windows name=win-on filter got: %+v", devsWinOn)
	}
	_, scBySerial := callMcpDevices(t, c, 5, map[string]interface{}{"name": "SER-PHONE-1"})
	devsBySerial := decodeDevicesFromEnvelope(t, scBySerial)
	if len(devsBySerial) != 1 || devsBySerial["phone-1"].Name != "phone-1" {
		t.Fatalf("name=SER-PHONE-1 filter got: %+v", devsBySerial)
	}
	if code := c.errorCode(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"devices","arguments":{"host":"x"},` + mcpTestMeta + `}}`); code != mcpInvalidParams {
		t.Fatalf("devices with host param code=%d, want %d", code, mcpInvalidParams)
	}
	rBadKind := c.result(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"devices","arguments":{"kind":"linux"},` + mcpTestMeta + `}}`)
	badKindText := rBadKind["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	if rBadKind["isError"] != true || !strings.Contains(badKindText, "windows, android") {
		t.Fatalf("devices with kind=linux expected enum error, got: %v", rBadKind)
	}

	// Check 2: unplugged Android phone stays cached on non-fresh call, updates on fresh call.
	if err := os.WriteFile(adbStateFile, []byte("List of devices attached\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, scStillCached := callMcpDevices(t, c, 8, map[string]interface{}{})
	if scStillCached["data"].(map[string]interface{})["probeCached"] != true {
		t.Fatalf("expected cached answer before fresh call: %v", scStillCached["data"])
	}
	if !decodeDevicesFromEnvelope(t, scStillCached)["phone-1"].Connected {
		t.Fatalf("expected cached phone-1 to still appear connected before fresh call")
	}

	_, scFresh := callMcpDevices(t, c, 9, map[string]interface{}{"fresh": true})
	if scFresh["data"].(map[string]interface{})["probeCached"] != false {
		t.Fatalf("expected fresh answer after unplug: %v", scFresh["data"])
	}
	devsFresh := decodeDevicesFromEnvelope(t, scFresh)
	if ph := devsFresh["phone-1"]; ph.Connected || ph.ConnectionState != devicesConnDisconnected {
		t.Fatalf("expected phone-1 disconnected after fresh call, got: %+v", ph)
	}
	if _, exists := devsFresh["SER-EXTRA-9"]; exists {
		t.Fatalf("expected unplugged unconfigured SER-EXTRA-9 to disappear after fresh call")
	}

	cliFresh, cliFreshCode := runCLIDevicesEnv(t, wd, stateDir, binDir, adbStateFile, "--fresh", "--kind", "android")
	if cliFreshCode != 0 {
		t.Fatalf("cli fresh android exit=%d doc=%v", cliFreshCode, cliFresh)
	}
	if ph := decodeDevicesFromEnvelope(t, cliFresh)["phone-1"]; ph.Connected || ph.ConnectionState != devicesConnDisconnected {
		t.Fatalf("expected cli fresh phone-1 disconnected, got: %+v", ph)
	}

	// Check 5: lease directory and file are byte-for-byte identical after all MCP and CLI calls.
	entries, err := os.ReadDir(leasesDir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "node_win-on.json" {
		t.Fatalf("leasesDir entries changed: %v (err=%v)", entries, err)
	}
	afterLease, err := os.ReadFile(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(afterLease, origLease) || sha256.Sum256(afterLease) != leaseHashBefore {
		t.Fatalf("lease file bytes changed after MCP/CLI calls")
	}
	leaseInfoAfter, err := os.Stat(leasePath)
	if err != nil {
		t.Fatal(err)
	}
	if !leaseInfoAfter.ModTime().Equal(leaseInfoBefore.ModTime()) {
		t.Fatalf("lease file modtime changed: before=%v after=%v", leaseInfoBefore.ModTime(), leaseInfoAfter.ModTime())
	}
}

func TestMcpDevicesE2E_MissingUnreadableOrUnconfiguredLeaseDirReportsUnknown(t *testing.T) {
	binDir, adbExe, adbStateFile := buildFakeDevicesProbes(t)
	wd := t.TempDir()

	regularFile := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(regularFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	corruptDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(corruptDir, "bad.json"), []byte("{bad json"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(t.TempDir(), "does-not-exist")

	cases := []struct {
		name       string
		devicesCfg map[string]interface{}
		wantStatus string
	}{
		{"unconfigured", map[string]interface{}{"probeTimeoutMs": 500, "cacheTtlSeconds": 0}, devicesLeasesStatusNotConfigured},
		{"missing", map[string]interface{}{"leasesDir": missingDir, "probeTimeoutMs": 500, "cacheTtlSeconds": 0}, devicesLeasesStatusUnknown},
		{"not-a-directory", map[string]interface{}{"leasesDir": regularFile, "probeTimeoutMs": 500, "cacheTtlSeconds": 0}, devicesLeasesStatusUnknown},
		{"corrupt-json", map[string]interface{}{"leasesDir": corruptDir, "probeTimeoutMs": 500, "cacheTtlSeconds": 0}, devicesLeasesStatusUnknown},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stateDir := t.TempDir()
			writeTestSettings(t, stateDir, map[string]interface{}{
				"adbPath": adbExe,
				"devices": tc.devicesCfg,
				"hosts": []map[string]interface{}{
					{"name": "win-on", "kind": "windows", "ssh": "win-on"},
				},
			})
			c := startMcpDevicesEnv(t, wd, stateDir, binDir, adbStateFile)
			res, sc := callMcpDevices(t, c, 1, map[string]interface{}{"fresh": true})
			if res["isError"] != false {
				t.Fatalf("unexpected error: %v", res)
			}
			data := sc["data"].(map[string]interface{})
			if data["leasesStatus"] != tc.wantStatus {
				t.Fatalf("leasesStatus=%v, want %q", data["leasesStatus"], tc.wantStatus)
			}
			devs := decodeDevicesFromEnvelope(t, sc)
			if d := devs["win-on"]; d.Use != devicesUseUnknown {
				t.Fatalf("use=%q, want %q (never free)", d.Use, devicesUseUnknown)
			}
		})
	}
}

func TestMcpDevices_NoHardcodedDeviceLeaseOrCanonNames(t *testing.T) {
	// Behavioural check: empty state directory yields zero devices and not-configured leases.
	binDir, adbExe, adbStateFile := buildFakeDevicesProbes(t)
	emptyStateDir := t.TempDir()
	writeTestSettings(t, emptyStateDir, map[string]interface{}{
		"adbPath": adbExe,
	})
	c := startMcpDevicesEnv(t, t.TempDir(), emptyStateDir, binDir, adbStateFile)
	res, sc := callMcpDevices(t, c, 1, map[string]interface{}{"fresh": true})
	if res["isError"] != false {
		t.Fatalf("empty state devices failed: %v", res)
	}
	data := sc["data"].(map[string]interface{})
	if data["leasesStatus"] != devicesLeasesStatusNotConfigured {
		t.Fatalf("leasesStatus=%v, want %q", data["leasesStatus"], devicesLeasesStatusNotConfigured)
	}
	if devs := decodeDevicesFromEnvelope(t, sc); len(devs) != 0 {
		t.Fatalf("expected 0 devices with empty config, got: %+v", devs)
	}
	if def := defaultRemoteDevicesConfig(); def.LeasesDir != "" {
		t.Fatalf("defaultRemoteDevicesConfig().LeasesDir=%q, want empty", def.LeasesDir)
	}

	// Static check: no lease paths or canon names appear in devices/MCP code, schemas, or instructions.
	forbidden := []string{
		".sza",
		"portfolio",
		"device-lease",
		"sza_portfolio_root",
		"sza-unified-rules",
		"sza-canon",
		"canon-home",
		"spec_catalog",
	}
	files := []string{
		"devices_cmd_windows.go",
		"devices_probe_windows.go",
		"devices_leases_windows.go",
		"remote_hosts.go",
		"mcp_tools.go",
		"mcp_server.go",
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatalf("read %s: %v", f, err)
		}
		lower := strings.ToLower(string(raw))
		for _, tok := range forbidden {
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
	for _, tok := range forbidden {
		if strings.Contains(schemaLower, tok) {
			t.Errorf("MCP tool schemas contain forbidden token %q", tok)
		}
		if strings.Contains(instrLower, tok) {
			t.Errorf("mcpInstructions contains forbidden token %q", tok)
		}
	}
}
