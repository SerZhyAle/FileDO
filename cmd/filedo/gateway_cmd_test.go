//go:build windows

package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filedo/gateway"
	"filedo/statedir"
)

// gatewayCLI runs the built program's gateway verb against a private state folder.
func gatewayCLI(t *testing.T, stateDir string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(filedoExe, args...)
	cmd.Dir = stateDir
	cmd.Env = mergeChildEnv(os.Environ(), []string{statedir.EnvOverride + "=" + stateDir})
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		t.Fatalf("%v: %v", args, err)
	}
	return out.String(), cmd.ProcessState.ExitCode()
}

func gatewayCLIData(t *testing.T, stateDir string, args ...string) map[string]interface{} {
	t.Helper()
	out, code := gatewayCLI(t, stateDir, args...)
	lines := strings.Split(strings.TrimSpace(out), "\n")
	var answer struct {
		ExitCode int                    `json:"exitCode"`
		Data     map[string]interface{} `json:"data"`
	}
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &answer); err != nil || code != 0 || answer.ExitCode != 0 {
		t.Fatalf("%v: exit %d %v\n%s", args, code, err, out)
	}
	return answer.Data
}

func TestGatewayVerbs(t *testing.T) {
	stateDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(stateDir, gateway.CLISettingsFileName),
		[]byte(`{"gateway":{"enabled":true,"memoryBudgetMB":256}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	data := gatewayCLIData(t, stateDir, "gateway", "status", "--json", "nohist")
	if data["running"] != false || data["enabled"] != true || data["budgetMB"] != float64(256) {
		t.Fatalf("status of a stopped engine: %v", data)
	}
	if out, code := gatewayCLI(t, stateDir, "gateway", "status", "nohist"); code != 0 || !strings.Contains(out, "Gateway: not running (switched on)") {
		t.Fatalf("text status, stopped: %d %s", code, out)
	}
	if data := gatewayCLIData(t, stateDir, "gateway", "stop", "--json", "nohist"); data["stopped"] != false {
		t.Fatalf("stop of nothing: %v", data)
	}

	engine := exec.Command(filedoExe, gatewayWord, gatewayHostWord)
	engine.Env = mergeChildEnv(os.Environ(), []string{statedir.EnvOverride + "=" + stateDir})
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}
	ended := make(chan error, 1)
	go func() { ended <- engine.Wait() }()
	t.Cleanup(func() {
		select {
		case <-ended:
		default:
			_ = engine.Process.Kill()
			<-ended
		}
	})
	waitFor(t, "the engine", func() bool {
		data = gatewayCLIData(t, stateDir, "gateway", "status", "--json", "nohist")
		return data["running"] == true
	})
	memory, _ := data["memory"].(map[string]interface{})
	caches, _ := data["caches"].(map[string]interface{})
	if data["pid"] != float64(engine.Process.Pid) || data["connectedAgents"] != float64(0) || data["version"] == "" ||
		memory == nil || memory["budgetMB"] != float64(256) || caches["workers"] == nil {
		t.Fatalf("status of a running engine: %v", data)
	}
	if out, code := gatewayCLI(t, stateDir, "gateway", "status", "nohist"); code != 0 ||
		!strings.Contains(out, "Gateway: running") || !strings.Contains(out, "Memory: ") {
		t.Fatalf("text status, running: %d %s", code, out)
	}
	data = gatewayCLIData(t, stateDir, "gateway", "stop", "--json", "nohist")
	if data["stopped"] != true || data["processExited"] != true {
		t.Fatalf("stop: %v", data)
	}
	select {
	case err := <-ended:
		ended <- err
	case <-time.After(10 * time.Second):
		t.Fatal("the engine did not end")
	}
	if out, code := gatewayCLI(t, stateDir, "gateway", "stop", "nohist"); code != 0 || !strings.Contains(out, "already stopped") {
		t.Fatalf("stop when stopped: %d %s", code, out)
	}

	for _, args := range [][]string{{"gateway", "nohist"}, {"gateway", "bogus", "nohist"}, {"gateway", "status", "--force", "nohist"},
		{"gateway", "status", "extra", "nohist"}, {"gateway", "stop", "--kill", "nohist"}} {
		if out, code := gatewayCLI(t, stateDir, args...); code != 10 {
			t.Errorf("%v: exit %d, want 10\n%s", args, code, out)
		}
	}
}

func TestGatewayEnableDisable(t *testing.T) {
	stateDir := t.TempDir()
	settingsPath := filepath.Join(stateDir, gateway.CLISettingsFileName)

	// Missing file: disable is idempotent and does not create the file.
	data := gatewayCLIData(t, stateDir, "gateway", "disable", "--json", "nohist")
	if data["enabled"] != false || data["previous"] != false || data["changed"] != false ||
		filepath.Clean(data["settingsPath"].(string)) != filepath.Clean(settingsPath) ||
		!strings.Contains(data["note"].(string), "reconnect") {
		t.Fatalf("disable missing file: %v", data)
	}
	if _, err := os.Stat(settingsPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disable should not create missing file: %v", err)
	}
	st := gatewayCLIData(t, stateDir, "gateway", "status", "--json", "nohist")
	if st["running"] != false || st["enabled"] != false {
		t.Fatalf("status after disable missing: %v", st)
	}

	// Missing file: enable creates cli-settings.json and does not start an engine.
	data = gatewayCLIData(t, stateDir, "gateway", "enable", "--json", "nohist")
	if data["enabled"] != true || data["previous"] != false || data["changed"] != true ||
		!strings.Contains(data["note"].(string), "reconnect") {
		t.Fatalf("enable missing file: %v", data)
	}
	cfg, err := gateway.LoadConfigFromPath(settingsPath)
	if err != nil || !cfg.Enabled {
		t.Fatalf("LoadConfig after enable: cfg=%+v err=%v", cfg, err)
	}
	st = gatewayCLIData(t, stateDir, "gateway", "status", "--json", "nohist")
	if st["running"] != false || st["enabled"] != true {
		t.Fatalf("status after enable: %v", st)
	}

	// Repeat enable: idempotent text and JSON.
	if out, code := gatewayCLI(t, stateDir, "gateway", "enable", "nohist"); code != 0 ||
		!strings.Contains(out, "already enabled") || !strings.Contains(out, "reconnect") {
		t.Fatalf("repeat enable text: %d %s", code, out)
	}
	data = gatewayCLIData(t, stateDir, "gateway", "enable", "--json", "nohist")
	if data["enabled"] != true || data["previous"] != true || data["changed"] != false {
		t.Fatalf("repeat enable json: %v", data)
	}

	// Preserve hosts, sessions, historyLimit, budgets, and unknown keys.
	rich := `{
  "hosts": [{"name": "BoxA", "ssh": "box-a"}],
  "sessions": {"enabled": false},
  "historyLimit": 42,
  "customTop": {"keep": true},
  "gateway": {
    "enabled": false,
    "memoryBudgetMB": 384,
    "maxIdleSpares": 4,
    "idleShutdownSeconds": 120,
    "customFlag": "keep"
  }
}`
	if err := os.WriteFile(settingsPath, []byte(rich), 0o600); err != nil {
		t.Fatal(err)
	}
	data = gatewayCLIData(t, stateDir, "gateway", "enable", "--json", "nohist")
	if data["enabled"] != true || data["previous"] != false || data["changed"] != true {
		t.Fatalf("enable rich: %v", data)
	}
	cfg, err = gateway.LoadConfigFromPath(settingsPath)
	if err != nil || !cfg.Enabled || cfg.MemoryBudgetMB != 384 || cfg.MaxIdleSpares != 4 || cfg.IdleShutdownSeconds != 120 {
		t.Fatalf("LoadConfig rich enabled: cfg=%+v err=%v", cfg, err)
	}
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]interface{}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	gwMap := parsed["gateway"].(map[string]interface{})
	if parsed["historyLimit"] != float64(42) || parsed["hosts"] == nil || parsed["sessions"] == nil ||
		parsed["customTop"] == nil || gwMap["customFlag"] != "keep" {
		t.Fatalf("rich settings not preserved: %s", string(raw))
	}

	data = gatewayCLIData(t, stateDir, "gateway", "disable", "--json", "nohist")
	if data["enabled"] != false || data["previous"] != true || data["changed"] != true ||
		!strings.Contains(data["note"].(string), "reconnect") {
		t.Fatalf("disable rich: %v", data)
	}
	cfg, err = gateway.LoadConfigFromPath(settingsPath)
	if err != nil || cfg.Enabled || cfg.MemoryBudgetMB != 384 || cfg.MaxIdleSpares != 4 || cfg.IdleShutdownSeconds != 120 {
		t.Fatalf("LoadConfig rich disabled: cfg=%+v err=%v", cfg, err)
	}
	raw, err = os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatal(err)
	}
	gwMap = parsed["gateway"].(map[string]interface{})
	if parsed["historyLimit"] != float64(42) || parsed["hosts"] == nil || parsed["sessions"] == nil ||
		parsed["customTop"] == nil || gwMap["customFlag"] != "keep" {
		t.Fatalf("rich settings not preserved after disable: %s", string(raw))
	}

	// Case-folded keys and UTF-8 BOM are updated in place without duplicates.
	bomContent := append([]byte{0xEF, 0xBB, 0xBF}, []byte(`{"Gateway":{"Enabled":false,"memoryBudgetMB":256},"hosts":[{"name":"BoxA"}]}`)...)
	if err := os.WriteFile(settingsPath, bomContent, 0o600); err != nil {
		t.Fatal(err)
	}
	data = gatewayCLIData(t, stateDir, "gateway", "enable", "--json", "nohist")
	if data["enabled"] != true || data["previous"] != false || data["changed"] != true {
		t.Fatalf("enable BOM folded: %v", data)
	}
	cfg, err = gateway.LoadConfigFromPath(settingsPath)
	if err != nil || !cfg.Enabled || cfg.MemoryBudgetMB != 256 {
		t.Fatalf("LoadConfig after BOM folded enable: cfg=%+v err=%v", cfg, err)
	}

	// Null gateway object preserves sibling keys.
	if err := os.WriteFile(settingsPath, []byte(`{"gateway":null,"hosts":[{"name":"BoxA"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	data = gatewayCLIData(t, stateDir, "gateway", "enable", "--json", "nohist")
	if data["enabled"] != true || data["previous"] != false || data["changed"] != true {
		t.Fatalf("enable null gateway: %v", data)
	}
	raw, err = os.ReadFile(settingsPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "BoxA") {
		t.Fatalf("hosts lost after enabling null gateway: %s", string(raw))
	}

	// Fail closed on corrupt / invalid settings: exit 2 and file untouched.
	badInputs := []struct {
		name string
		body string
	}{
		{"corrupt", `{corrupt`},
		{"array", `[]`},
		{"non-object gateway", `{"gateway":true}`},
		{"dup top-level", `{"gateway":{},"Gateway":{}}`},
		{"dup nested", `{"gateway":{"enabled":true,"Enabled":false}}`},
		{"non-bool enabled", `{"gateway":{"enabled":"yes"}}`},
	}
	for _, tc := range badInputs {
		t.Run(tc.name, func(t *testing.T) {
			badDir := t.TempDir()
			badPath := filepath.Join(badDir, gateway.CLISettingsFileName)
			orig := []byte(tc.body)
			if err := os.WriteFile(badPath, orig, 0o600); err != nil {
				t.Fatal(err)
			}
			for _, verb := range []string{"enable", "disable"} {
				out, code := gatewayCLI(t, badDir, "gateway", verb, "--json", "nohist")
				if code != 2 {
					t.Errorf("%s %s: exit %d, want 2\n%s", tc.name, verb, code, out)
				}
				after, rerr := os.ReadFile(badPath)
				if rerr != nil || !bytes.Equal(after, orig) {
					t.Errorf("%s %s: file altered: %q (err=%v)", tc.name, verb, string(after), rerr)
				}
			}
		})
	}

	// Strict arguments and dry-run refusal (exit 10).
	for _, args := range [][]string{
		{"gateway", "enable", "--force", "nohist"},
		{"gateway", "disable", "--force", "nohist"},
		{"gateway", "enable", "extra", "nohist"},
		{"gateway", "disable", "--unknown", "nohist"},
		{"gateway", "enable", "--dry-run", "nohist"},
	} {
		if out, code := gatewayCLI(t, stateDir, args...); code != 10 {
			t.Errorf("%v: exit %d, want 10\n%s", args, code, out)
		}
	}
}

func TestGatewayVerbsNotExposedOverMCP(t *testing.T) {
	tools, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	for _, tool := range tools {
		if strings.HasPrefix(strings.ToLower(tool.name), "gateway") ||
			strings.HasPrefix(strings.ToLower(tool.command), "gateway") {
			t.Errorf("gateway verb exposed over MCP: name=%q command=%q", tool.name, tool.command)
		}
		if tool.group != nil {
			for _, entry := range tool.group.actions {
				if strings.HasPrefix(strings.ToLower(entry.command), "gateway") ||
					strings.HasPrefix(strings.ToLower(entry.name), "gateway") ||
					strings.HasPrefix(strings.ToLower(entry.verb), "gateway") {
					t.Errorf("gateway verb exposed in MCP group %q: action=%q command=%q verb=%q", tool.name, entry.name, entry.command, entry.verb)
				}
			}
		}
	}
}

func TestGatewayCatalogAnswerFields(t *testing.T) {
	raw, err := os.ReadFile("../../catalog/commands.json")
	if err != nil {
		t.Fatal(err)
	}
	var cat struct {
		AnswerFields map[string]answerFieldSet `json:"answerFields"`
		Commands     []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
		} `json:"commands"`
	}
	if err := json.Unmarshal(raw, &cat); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, c := range cat.Commands {
		if c.Name == "gateway enable" || c.Name == "gateway disable" {
			found[c.Name] = true
		}
	}
	for _, name := range []string{"gateway enable", "gateway disable"} {
		if !found[name] {
			t.Errorf("catalog commands missing %q", name)
		}
		spec, ok := cat.AnswerFields[name]
		if !ok {
			t.Errorf("catalog answerFields missing %q", name)
			continue
		}
		if spec.SameAs != "" {
			spec, ok = cat.AnswerFields[spec.SameAs]
			if !ok {
				t.Errorf("catalog answerFields %q sameAs missing target", name)
				continue
			}
		}
		for _, key := range []string{"enabled", "previous", "changed", "settingsPath", "note"} {
			if _, has := spec.Data[key]; !has {
				t.Errorf("answerFields for %q missing data.%s", name, key)
			}
		}
	}

	stateDir := t.TempDir()
	for _, verb := range []string{"enable", "disable"} {
		data := gatewayCLIData(t, stateDir, "gateway", verb, "--json", "nohist")
		name := "gateway " + verb
		spec := cat.AnswerFields[name]
		if spec.SameAs != "" {
			spec = cat.AnswerFields[spec.SameAs]
		}
		for key := range data {
			if _, has := spec.Data[key]; !has {
				t.Errorf("%s emitted undocumented key data.%s", name, key)
			}
		}
	}
}
