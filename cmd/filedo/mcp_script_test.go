//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

	"filedo/sandbox"
	"filedo/statedir"
	"filedo/supervise"
)

// testMCPScriptKey points the list at a scratch key of HKCU and returns it.
func testMCPScriptKey(t *testing.T, on bool) registry.Key {
	t.Helper()
	path := fmt.Sprintf(`Software\FileDO-test-mcp-%d-%d`, os.Getpid(), time.Now().UnixNano())
	k, _, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	hive, old := mcpScriptHive, mcpScriptKeyPath
	mcpScriptHive, mcpScriptKeyPath = registry.CURRENT_USER, path
	t.Cleanup(func() {
		mcpScriptHive, mcpScriptKeyPath = hive, old
		names, _ := k.ReadSubKeyNames(-1)
		for _, name := range names {
			_ = registry.DeleteKey(k, name)
		}
		k.Close()
		_ = registry.DeleteKey(registry.CURRENT_USER, path)
	})
	if on {
		if err := k.SetDWordValue("Enabled", 1); err != nil {
			t.Fatal(err)
		}
	}
	return k
}

func testMCPScriptAdd(t *testing.T, list registry.Key, name, project, script string, allowArgs bool, args ...string) {
	t.Helper()
	k, _, err := registry.CreateKey(list, name, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	allow := uint32(0)
	if allowArgs {
		allow = 1
	}
	for _, err := range []error{
		k.SetStringValue("Project", project), k.SetStringValue("Script", script), k.SetStringsValue("Args", args),
		k.SetDWordValue("AllowArgs", allow), k.SetDWordValue("TimeoutSeconds", 30),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
}

// testMCPScriptProject is a project whose script leaves a file behind, so a start is never missed.
func testMCPScriptProject(t *testing.T) (project, ran string) {
	t.Helper()
	project = t.TempDir()
	body := `[IO.File]::WriteAllText("$PSScriptRoot\ran.txt", 'x'); foreach ($a in $args) { "arg=$a" }; ` +
		`[Console]::Error.WriteLine('to-stderr'); exit 3`
	if err := os.WriteFile(filepath.Join(project, "echo.ps1"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return project, filepath.Join(project, "ran.txt")
}

func testMCPScriptCall(t *testing.T, s *mcpServer, arguments map[string]interface{}) (answer map[string]interface{}, isError bool) {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	tool := mcpScriptTool(nil)
	a, err := tool.arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.call(testMCPBgNewCall("1"), tool, a)
	if err != nil {
		t.Fatal(err)
	}
	raw, ok := res["structuredContent"].(json.RawMessage)
	if !ok {
		t.Fatalf("no answer object: %v", res)
	}
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatal(err)
	}
	return answer, res["isError"].(bool)
}

func TestMcpScriptRunsAnApprovedAction(t *testing.T) {
	s, _ := testMCPBgServer(t)
	list := testMCPScriptKey(t, true)
	project, _ := testMCPScriptProject(t)
	testMCPScriptAdd(t, list, "demo", project, "echo.ps1", true, "fixed")

	ans, isError := testMCPScriptCall(t, s, map[string]interface{}{"action": "demo", "args": []string{"-Id", "two words"}})
	data := ans["data"].(map[string]interface{})
	if isError || ans["exitCode"] != float64(1) || ans["status"] != "defect" || data["exitCode"] != float64(3) {
		t.Fatalf("answer %v", ans)
	}
	if data["output"] != "arg=fixed\narg=-Id\narg=two words" || data["errorOutput"] != "to-stderr" {
		t.Fatalf("output %v", data)
	}
}

// mcpConstantFunctions leaves out owner-gated run_script, run_program, run_chain and privileged, which a server under test lists when enabled.
func mcpConstantFunctions(list []interface{}) []interface{} {
	return slices.DeleteFunc(slices.Clone(list), func(raw interface{}) bool {
		name := raw.(map[string]interface{})["name"]
		return name == mcpScriptToolName || name == mcpProgramToolName || name == mcpProgramChainToolName || name == mcpPrivOpsToolName
	})
}

// background_run gives the script's own code and output, not "no JSON answer".
func TestMcpScriptBackgroundResult(t *testing.T) {
	testMCPBgServer(t)
	rec := testMCPBgWriteRun(t, supervise.Record{ID: 7, Status: supervise.StatusFailed, FinishedAt: time.Now(),
		MCP: &supervise.MCPMeta{Tool: mcpScriptToolName}}, "line\r\n", "bad")
	rec.Result = &supervise.Result{Status: supervise.StatusFailed, ExitCode: 4, LogPath: rec.Config.LogPath, ErrLogPath: rec.Config.ErrLogPath}
	var ans machineAnswer
	if err := json.Unmarshal(mcpBgReadResult(rec, false)["structuredContent"].(json.RawMessage), &ans); err != nil {
		t.Fatal(err)
	}
	if ans.ExitCode != 1 || ans.Data["exitCode"] != float64(4) || ans.Data["output"] != "line" || ans.Data["errorOutput"] != "bad" {
		t.Fatalf("answer %+v", ans)
	}
}

func TestMcpScriptRefusesBeforeAStart(t *testing.T) {
	s, runs := testMCPBgServer(t)
	project, ran := testMCPScriptProject(t)
	other, otherRan := testMCPScriptProject(t)

	refused := func(name, reason, inText string, arguments map[string]interface{}) {
		t.Helper()
		for _, bg := range []bool{false, true} {
			arguments["background"] = bg
			ans, isError := testMCPScriptCall(t, s, arguments)
			if !isError || ans["reason"] != reason || !strings.Contains(ans["message"].(string), inText) {
				t.Errorf("%s: %v", name, ans)
			}
		}
		for _, p := range []string{ran, otherRan} {
			if _, err := os.Stat(p); err == nil {
				t.Errorf("%s: the script ran", name)
			}
		}
		if left, _ := filepath.Glob(filepath.Join(runs, "*.json")); len(left) > 0 {
			t.Errorf("%s: a run was recorded: %v", name, left)
		}
	}

	off := testMCPScriptKey(t, false)
	testMCPScriptAdd(t, off, "demo", project, "echo.ps1", true)
	refused("switch off", reasonSwitchOff, mcpScriptKeyPath, map[string]interface{}{"action": "demo"})
	if got := mcpListedTools(nil); len(got) != 0 {
		t.Errorf("listed while the switch is off: %v", got)
	}

	list := testMCPScriptKey(t, true)
	testMCPScriptAdd(t, list, "demo", project, "echo.ps1", true)
	testMCPScriptAdd(t, list, "plain", project, "echo.ps1", false)
	testMCPScriptAdd(t, list, "dots", project, `..\`+filepath.Base(other)+`\echo.ps1`, true)
	testMCPScriptAdd(t, list, "full", project, filepath.Join(other, "echo.ps1"), true)
	testMCPScriptAdd(t, list, "program", project, "tool.exe", true)
	refused("not listed", reasonNotListed, "demo", map[string]interface{}{"action": "release"})
	refused("a path", reasonNotListed, "demo", map[string]interface{}{"action": filepath.Join(project, "echo.ps1")})
	refused("no arguments allowed", reasonBadArgument, "takes no arguments", map[string]interface{}{"action": "plain", "args": []string{"a"}})
	for _, name := range []string{"dots", "full", "program"} {
		refused(name, reasonOutsideDir, name, map[string]interface{}{"action": name})
	}
	makeJunction(t, filepath.Join(project, "link"), other)
	testMCPScriptAdd(t, list, "link", project, `link\echo.ps1`, true)
	refused("junction", reasonOutsideDir, "leads out", map[string]interface{}{"action": "link"})
	for _, bad := range []string{"a;b", "a|b", "a&b", "a>b", "a<b", "$x", "`x", `a"b`, "(a)", "{a}", "a\nb", "a\x00b"} {
		refused("argument "+bad, reasonBadArgument, "argument 2", map[string]interface{}{"action": "demo", "args": []string{"ok", bad}})
	}

	listed := mcpListedTools(nil)
	if len(listed) != 1 || listed[0].name != mcpScriptToolName {
		t.Fatalf("listed %v", listed)
	}
	props := listed[0].inputSchema["properties"].(map[string]interface{})
	if names := props["action"].(map[string]interface{})["enum"].([]string); !slices.Equal(names, []string{"demo", "dots", "full", "link", "plain", "program"}) {
		t.Fatalf("actions %v", names)
	}
	if _, has := props["host"]; has {
		t.Error("run_script offers host")
	}
}

func testMCPScriptValues(t *testing.T, list registry.Key, name string, values map[string]interface{}) {
	t.Helper()
	k, _, err := registry.CreateKey(list, name, registry.ALL_ACCESS)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	for value, v := range values {
		switch v := v.(type) {
		case string:
			err = k.SetStringValue(value, v)
		case []string:
			err = k.SetStringsValue(value, v)
		case int:
			err = k.SetDWordValue(value, uint32(v))
		}
		if err != nil {
			t.Fatal(err)
		}
	}
}

// testMCPScriptBody is a project with one script of the given text.
func testMCPScriptBody(t *testing.T, body string) string {
	t.Helper()
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, "run.ps1"), []byte("$ErrorActionPreference = 'Stop'\n"+body), 0o600); err != nil {
		t.Fatal(err)
	}
	return project
}

// The owner's sandbox applies in the foreground and in the background, and the answer and the history name it
// (FILEDO-1975). The registry values are those of a scratch key of HKCU.
func TestMcpScriptSandboxAppliesTheOwnersTier(t *testing.T) {
	s, _ := testMCPBgServer(t)
	old := supervise.SupervisorExecutable
	supervise.SupervisorExecutable = func() (string, error) { return filedoExe, nil }
	t.Cleanup(func() { supervise.SupervisorExecutable = old })
	list := testMCPScriptKey(t, true)

	protected := filepath.Join(t.TempDir(), "protected.txt")
	if err := os.WriteFile(protected, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := testMCPScriptBody(t, `[IO.File]::WriteAllText('`+protected+`', 'changed')`)
	testMCPScriptAdd(t, list, "light", project, "run.ps1", false)
	testMCPScriptValues(t, list, "light", map[string]interface{}{"SandboxTier": "light", "SandboxMaxMemoryMB": 1024})

	check := func(where string, data map[string]interface{}) {
		t.Helper()
		note := fmt.Sprint(data["sandboxNote"])
		if data["sandboxTier"] != "light" || data["sandboxDenied"] != true ||
			!strings.Contains(note, "access was denied") ||
			!strings.Contains(note, "SandboxReadWrite") ||
			strings.Contains(note, "ReadWritePaths") || strings.Contains(note, "--sandbox-rw") {
			t.Fatalf("%s: %v", where, data)
		}
		if got, err := os.ReadFile(protected); err != nil || string(got) != "keep" {
			t.Fatalf("%s: the protected file changed: %q, %v", where, got, err)
		}
	}
	ans, _ := testMCPScriptCall(t, s, map[string]interface{}{"action": "light"})
	if ans["status"] != "defect" {
		t.Fatalf("answer %v", ans)
	}
	check("foreground", ans["data"].(map[string]interface{}))
	if raw := string(rawTestHistory(t, os.Getenv(statedir.EnvOverride))); !strings.Contains(raw, "sandboxTier") || !strings.Contains(raw, "sandboxDenied") {
		t.Fatalf("history %s", raw)
	}

	ans, isError := testMCPScriptCall(t, s, map[string]interface{}{"action": "light", "background": true})
	if isError {
		t.Fatalf("background start: %v", ans)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rec, err := supervise.WaitRun(ctx, int(ans["id"].(float64)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { waitForSupervisorExit(os.Getenv(statedir.EnvOverride), strconv.Itoa(rec.ID)) })
	if rec.Config.Sandbox.Tier != sandbox.TierLight || rec.Config.Sandbox.MaxMemoryBytes != 1<<30 {
		t.Fatalf("recorded sandbox %+v", rec.Config.Sandbox)
	}
	var done machineAnswer
	if err := json.Unmarshal(mcpBgReadResult(rec, false)["structuredContent"].(json.RawMessage), &done); err != nil {
		t.Fatal(err)
	}
	check("background", done.Data)
}

// The strict tier writes the granted folder and reads nothing beside it.
func TestMcpScriptSandboxStrict(t *testing.T) {
	s, _ := testMCPBgServer(t)
	list := testMCPScriptKey(t, true)
	root := t.TempDir()
	work, secret := filepath.Join(root, "work"), filepath.Join(root, "secret")
	for _, d := range []string{work, secret} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(secret, "seed.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	project := testMCPScriptBody(t, `[IO.File]::WriteAllText('`+work+`\made.txt', 'ok'); "made"
[IO.File]::ReadAllText('`+secret+`\seed.txt')`)
	testMCPScriptAdd(t, list, "strict", project, "run.ps1", false)
	testMCPScriptValues(t, list, "strict", map[string]interface{}{"SandboxTier": "Strict", "SandboxReadWrite": []string{work}})

	ans, _ := testMCPScriptCall(t, s, map[string]interface{}{"action": "strict"})
	data := ans["data"].(map[string]interface{})
	note := fmt.Sprint(data["sandboxNote"])
	if data["sandboxTier"] != "strict" || data["sandboxDenied"] != true || !strings.Contains(fmt.Sprint(data["output"]), "made") ||
		strings.Contains(fmt.Sprint(ans), "top-secret") ||
		!strings.Contains(note, "SandboxReadOnly") || !strings.Contains(note, "SandboxReadWrite") ||
		strings.Contains(note, "ReadOnlyPaths") || strings.Contains(note, "ReadWritePaths") ||
		strings.Contains(note, "--sandbox-ro") || strings.Contains(note, "--sandbox-rw") {
		t.Fatalf("answer %v", ans)
	}
	if got, err := os.ReadFile(filepath.Join(work, "made.txt")); err != nil || string(got) != "ok" {
		t.Fatalf("work file %q, %v", got, err)
	}
	assertNoSandboxLeft(t, os.Getenv(statedir.EnvOverride), work, project, filepath.Join(project, "run.ps1"))
}

// Sandbox values that cannot be used refuse the call; nothing runs unprotected.
func TestMcpScriptSandboxRefusesBeforeAStart(t *testing.T) {
	t.Setenv(sandbox.EnvVMDisable, "1")
	s, runs := testMCPBgServer(t)
	list := testMCPScriptKey(t, true)
	project, ran := testMCPScriptProject(t)
	for name, values := range map[string]map[string]interface{}{
		"vm":            {"SandboxTier": "vm"},
		"vm-procs":      {"SandboxTier": "vm", "SandboxMaxProcesses": 4},
		"vm-cpu":        {"SandboxTier": "vm", "SandboxCPUPercent": 50},
		"vm-mem-small":  {"SandboxTier": "vm", "SandboxMaxMemoryMB": 512},
		"word":          {"SandboxTier": "tight"},
		"tier-type":     {"SandboxTier": 1},
		"path-type":     {"SandboxTier": "light", "SandboxReadWrite": `C:\x`},
		"relative":      {"SandboxTier": "light", "SandboxReadWrite": []string{`work`}},
		"number-type":   {"SandboxTier": "light", "SandboxMaxMemoryMB": "64"},
		"cpu-range":     {"SandboxTier": "light", "SandboxCPUPercent": 101},
		"light-net":     {"SandboxTier": "light", "SandboxNet": 1},
		"net-value":     {"SandboxTier": "strict", "SandboxNet": 2},
		"caps-no-tier":  {"SandboxMaxProcesses": 4},
		"misspelt-name": {"SandboxTeir": "strict"},
	} {
		testMCPScriptAdd(t, list, name, project, "echo.ps1", false)
		testMCPScriptValues(t, list, name, values)
		for _, bg := range []bool{false, true} {
			ans, isError := testMCPScriptCall(t, s, map[string]interface{}{"action": name, "background": bg})
			if !isError || ans["reason"] != reasonSandboxUnavailable || ans["exitCode"] != float64(12) ||
				!strings.Contains(fmt.Sprint(ans["message"]), "could not run in this sandbox") {
				t.Errorf("%s: %v", name, ans)
			}
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the script ran")
	}
	if left, _ := filepath.Glob(filepath.Join(runs, "*")); len(left) != 0 {
		t.Errorf("a log or a run record was made: %v", left)
	}
}

func TestMcpScriptSandboxVMValidatesAndFailsClosed(t *testing.T) {
	s, runs := testMCPBgServer(t)
	list := testMCPScriptKey(t, true)
	project, ran := testMCPScriptProject(t)
	roDir := t.TempDir()
	rwDir := t.TempDir()

	testMCPScriptAdd(t, list, "vm-full", project, "echo.ps1", false)
	testMCPScriptValues(t, list, "vm-full", map[string]interface{}{
		"SandboxTier":        "vm",
		"SandboxReadOnly":    []string{roDir},
		"SandboxReadWrite":   []string{rwDir},
		"SandboxNet":         1,
		"SandboxMaxMemoryMB": 2048,
	})

	entryKey, err := registry.OpenKey(list, "vm-full", registry.QUERY_VALUE|registry.WOW64_64KEY)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := mcpScriptSandbox(entryKey)
	entryKey.Close()
	if err != nil {
		t.Fatalf("mcpScriptSandbox(vm-full): %v", err)
	}
	if cfg.Tier != sandbox.TierVM || !cfg.AllowNetwork || cfg.MaxMemoryBytes != 2048<<20 {
		t.Fatalf("unexpected vm sandbox config: %+v", cfg)
	}

	t.Setenv(sandbox.EnvVMDisable, "1")
	for _, bg := range []bool{false, true} {
		ans, isError := testMCPScriptCall(t, s, map[string]interface{}{"action": "vm-full", "background": bg})
		if !isError || ans["reason"] != reasonSandboxUnavailable || ans["exitCode"] != float64(12) ||
			!strings.Contains(fmt.Sprint(ans["message"]), "could not run in this sandbox") {
			t.Errorf("vm-full (bg=%v): %v", bg, ans)
		}
	}
	if _, err := os.Stat(ran); err == nil {
		t.Error("the script ran")
	}
	if left, _ := filepath.Glob(filepath.Join(runs, "*")); len(left) != 0 {
		t.Errorf("a log or a run record was made: %v", left)
	}
}

// No constant function of the server starts a script or names a way to change the list.
func TestMcpScriptIsNotAConstantFunction(t *testing.T) {
	for name, tool := range mcpTestTools(t) {
		if name == mcpScriptToolName || tool.command == "run" || tool.command == "chain" {
			t.Errorf("%s is always offered", name)
		}
	}
}
