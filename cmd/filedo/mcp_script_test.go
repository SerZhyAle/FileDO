//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"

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

// mcpConstantFunctions leaves out run_script, which a server under test lists when the owner's switch is on.
func mcpConstantFunctions(list []interface{}) []interface{} {
	return slices.DeleteFunc(slices.Clone(list), func(raw interface{}) bool {
		return raw.(map[string]interface{})["name"] == mcpScriptToolName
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

// No constant function of the server starts a script or names a way to change the list.
func TestMcpScriptIsNotAConstantFunction(t *testing.T) {
	for name, tool := range mcpTestTools(t) {
		if name == mcpScriptToolName || tool.command == "run" || tool.command == "chain" {
			t.Errorf("%s is always offered", name)
		}
	}
}
