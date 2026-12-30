//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows/registry"
)

// The grouped functions of `filedo mcp` (FILEDO-1924). No test here changes a virtual machine, a drive, a task,
// a service or the power state: those actions are checked as command lines and refusals only.

// testMcpGroupPolicyOff points the program policy at a key that does not exist, so it reads as disabled.
func testMcpGroupPolicyOff(t *testing.T) {
	t.Helper()
	oldHive, oldPath := mcpProgramHive, mcpProgramKeyPath
	mcpProgramHive = registry.CURRENT_USER
	mcpProgramKeyPath = fmt.Sprintf(`Software\FileDO-test-mcp-group-off-%d-%d`, os.Getpid(), time.Now().UnixNano())
	t.Cleanup(func() { mcpProgramHive, mcpProgramKeyPath = oldHive, oldPath })
}

func mcpGroupTestArgs(action, args string) map[string]interface{} {
	return map[string]interface{}{"action": action, "args": json.RawMessage(args)}
}

func TestMcpGroupExamplesSpellACommand(t *testing.T) {
	testMCPProgramKey(t, "full-local")
	t.Chdir(t.TempDir())
	tools := mcpTestTools(t)
	for _, d := range mcpGroupDefs {
		tool := tools[d.name]
		if tool.group == nil {
			t.Fatalf("no grouped function %q", d.name)
		}
		for _, a := range d.actions {
			args := a.example
			if a.command == "task.register" {
				args = `{"name":"nightly","daily":"03:00","program":"cmd.exe","args":["/c","exit"],"dry-run":true}`
			}
			line, err := mcpTestLine(t, d.name, mcpGroupTestArgs(a.name, args))
			if err != nil {
				t.Errorf("%s %s: %v", d.name, a.name, err)
				continue
			}
			verb := a.verb
			if verb == "" {
				verb = strings.ReplaceAll(a.command, ".", " ")
			}
			if !strings.HasPrefix(strings.Join(line, " "), verb) {
				t.Errorf("%s %s: %q does not start with %q", d.name, a.name, line, verb)
			}
			for _, banned := range []string{"--permanent", "--no-undo", "--reveal", "del", "wipe", "sec", "--host"} {
				if slices.Contains(line, banned) && !(banned == "--host" && a.name == "ports") {
					t.Errorf("%s %s: %q holds %q", d.name, a.name, line, banned)
				}
			}
		}
	}
}

// `--host` of `query ports` is the bind address: the command line never reads it as a remote computer.
func TestMcpGroupPortsHostStaysLocal(t *testing.T) {
	line, err := mcpTestLine(t, "os_query", mcpGroupTestArgs("ports", `{"free":true,"host":"BoxA"}`))
	if err != nil || !argsTargetQueryPorts(line) {
		t.Errorf("%q %v", line, err)
	}
}

// The grouped functions are what FILEDO-1924 adds to every session: a few kilobytes for all their actions.
func TestMcpGroupListCost(t *testing.T) {
	list, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	size := func(tools []mcpTool) int {
		body, err := json.Marshal(mcpDescribeTools(tools))
		if err != nil {
			t.Fatal(err)
		}
		return len(body)
	}
	without := size(slices.DeleteFunc(slices.Clone(list), func(tool mcpTool) bool { return tool.group != nil }))
	actions := 0
	for _, d := range mcpGroupDefs {
		actions += len(d.actions)
	}
	t.Logf("function list: %d bytes, %d without the grouped ones; %d functions with %d actions", size(list), without, len(mcpGroupDefs), actions)
	if size(list)-without > 4500 {
		t.Errorf("the grouped functions cost %d bytes", size(list)-without)
	}
}

func TestMcpGroupLines(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	abs := func(p string) string { return filepath.Join(wd, p) }
	for _, c := range []struct {
		tool, action, args string
		want               []string
	}{
		{"os_query", "ports", `{"listen":true,"port":80}`, []string{"query", "ports", "--listen", "--port=80", "nohist"}},
		{"os_query", "dns", `{"host":"example.com","type":"mx"}`, []string{"query", "dns", "example.com", "--type=mx", "nohist"}},
		{"network", "probe_port", `{"targets":"127.0.0.1:80"}`, []string{"probe", "127.0.0.1:80", "nohist"}},
		{"data", "patch", `{"file":"a.json","set":["a.b=1"],"dry_run":true}`, []string{"data", "patch", abs("a.json"), "--set=a.b=1", "--dry-run"}},
		{"file_tools", "touch", `{"paths":["a"],"date":"2026-01-31"}`, []string{"touch", abs("a"), "--date", "2026-01-31"}},
		{"data", "append", `{"file":"a.jsonl","record":{"k": 1}}`, []string{"data", "append", abs("a.jsonl"), `--record={"k":1}`}},
		{"file_tools", "attrib", `{"paths":["a"],"set":["+r","+h"]}`, []string{"attrib", abs("a"), "+r", "+h"}},
		{"file_tools", "eject", `{"drive":"e"}`, []string{"eject", "E:"}},
		{"file_tools", "lockStatus", `{"file":"l"}`, []string{"lock", "status", abs("l"), "nohist"}},
		{"archive", "create", `{"sources":["a","b"],"to":"out","level":6,"verify":true}`,
			[]string{"archive", abs("a"), abs("b"), "to", abs("out"), "level", "6", "verify"}},
		{"archive", "extract", `{"file":"a.zip","to":"out","entry":["x"]}`, []string{"archive", "extract", abs("a.zip"), "to", abs("out"), "--entry=x"}},
		{"process_control", "stop", `{"pid":7,"name":"a.exe","force":false}`, []string{"process", "stop", "--pid=7", "--name=a.exe"}},
		{"vm", "restart", `{"guest":"G","force":true}`, []string{"vm", "restart", "G", "--force"}},
	} {
		line, err := mcpTestLine(t, c.tool, mcpGroupTestArgs(c.action, c.args))
		if err != nil || !reflect.DeepEqual(line, c.want) {
			t.Errorf("%s %s %s: %q %v, want %q", c.tool, c.action, c.args, line, err, c.want)
		}
	}
}

func TestMcpGroupRefusals(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, c := range []struct{ tool, action, args, say string }{
		{"os_query", "nothing", `{}`, "unknown action"},
		{"os_query", "", `{}`, "action is required"},
		{"os_query", "ports", `{"bogus":1}`, "unknown argument"},
		{"os_query", "env", `{"reveal":true}`, "unknown argument"},
		{"os_query", "registry", `{"key":"HKLM","reveal":true}`, "unknown argument"},
		{"os_query", "ports", `[1]`, "args must be an object"},
		{"os_query", "ports", `{"protocol":"sctp"}`, "must be one of"},
		{"os_query", "ports", `{"port":70000}`, "at most"},
		{"os_query", "dns", `{}`, "host is required"},
		{"os_query", "dns", `{"host":"--permanent"}`, "reads as an option"},
		{"os_query", "env", `{"name":"nohist"}`, "reads as an option"},
		{"os_query", "git", `{"file":"\\\\.\\PhysicalDrive0"}`, "raw device"},
		{"network", "ping", `{"host":"/pause"}`, "reads as an option"},
		{"network", "probe_port", `{"targets":["C:"]}`, "invalid"},
		{"network", "probe_port", `{"targets":["--fix"]}`, "reads as an option"},
		{"data", "patch", `{"file":"a.json","no-undo":true}`, "unknown argument"},
		{"data", "validate", `{"file":"C:\\"}`, "drive or a device"},
		{"file_tools", "mkdir", `{"paths":["a"],"permanent":true}`, "unknown argument"},
		{"file_tools", "watch", `{"folder":"a"}`, "duration is required"},
		{"file_tools", "eject", `{"drive":"\\\\.\\PhysicalDrive0"}`, "not a drive letter"},
		{"file_tools", "attrib", `{"paths":["a"],"set":["--permanent"]}`, "must be one of"},
		{"archive", "create", `{"sources":["a"],"del":true}`, "unknown argument"},
		{"archive", "create", `{"sources":["a"],"stem":"--permanent","gen":1}`, "reads as an option"},
		{"archive", "backup", `{"source":"a","host":"BoxA"}`, "unknown argument"},
		{"process_control", "stop", `{"name":"a.exe"}`, "pid is required"},
		{"task", "register", `{"name":"a","program":"cmd.exe","run-level":"highest"}`, "unknown argument"},
		{"vm", "start", `{"guest":"-x"}`, "reads as an option"},
	} {
		_, err := mcpTestLine(t, c.tool, mcpGroupTestArgs(c.action, c.args))
		if err == nil || failureExitCode(err) != 10 || jsonRefusalReason(err) != reasonBadArgument || !strings.Contains(err.Error(), c.say) {
			t.Errorf("%s %s %s: %v, want a refusal saying %q", c.tool, c.action, c.args, err, c.say)
		}
	}
	for _, d := range mcpGroupDefs {
		if isMCPChainableTool(d.name) {
			t.Errorf("%s is a step of run_chain", d.name)
		}
	}
}

func TestMcpGroupTaskRegisterNeedsTheProgramSwitch(t *testing.T) {
	testMcpGroupPolicyOff(t)
	_, err := mcpTestLine(t, "task", mcpGroupTestArgs("register", `{"name":"a","logon":true,"program":"cmd.exe","dry-run":true}`))
	assertMCPProgramRefusal(t, err, 12, reasonSwitchOff, "disabled")
}

// The virtual-machine actions keep the owner's switch; here it is off and Hyper-V is never asked.
func TestMcpGroupVMKeepsTheOwnerSwitch(t *testing.T) {
	vmSwitchSeam(t, false, 0)
	vmNoScript(t)
	for _, action := range []string{"start", "stop", "save", "restart", "resume"} {
		ans, raw, code := mcpTestRun(t, "vm", mcpGroupTestArgs(action, `{"guest":"NoSuchGuest"}`))
		if code != 12 || ans.Reason != reasonSwitchOff || ans.Status != "refused" {
			t.Errorf("vm %s: exit %d reason %q: %s", action, code, ans.Reason, raw)
		}
	}
}

// Every option a grouped action spells is one its command reads: each line below is run by the command line itself
// in this process. The files are fixtures in a temporary folder.
func TestMcpGroupCommandsReadTheLines(t *testing.T) {
	testMCPProgramKey(t, "full-local")
	wd := t.TempDir()
	t.Chdir(wd)
	t.Setenv("FILEDO_STATE_DIR", t.TempDir())
	write := func(name, text string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("a.json", "{\n  \"server\": {\"port\": 1}\n}\n")
	write("log.jsonl", "{\"level\":\"error\",\"n\":1}\n")
	write("docs/note.txt", "note\n")
	for _, folder := range []string{"out", "saved"} {
		if err := os.Mkdir(folder, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write("big.bin", strings.Repeat("x", 3000))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("body")) }))
	defer server.Close()
	port := server.URL[strings.LastIndexByte(server.URL, ':')+1:]
	self := strconv.Itoa(os.Getpid())

	run := func(tool, action, args string, codes ...int) machineAnswer {
		t.Helper()
		ans, raw, code := mcpTestRun(t, tool, mcpGroupTestArgs(action, args))
		if len(codes) == 0 {
			codes = []int{0}
		}
		if !slices.Contains(codes, code) || ans.Reason == reasonBadArgument || ans.Reason == reasonUnknownVerb {
			t.Errorf("%s %s %s: exit %d, want %v: %s", tool, action, args, code, codes, raw)
		}
		return ans
	}
	run("os_query", "ports", `{"listen":true,"protocol":"tcp","port":`+port+`,"name":"x.exe","address":"127.0.0.1"}`, 0, 1)
	run("os_query", "ports", `{"free":true,"range":"20000-21000","host":"127.0.0.1"}`)
	run("os_query", "registry", `{"key":"HKLM\\SOFTWARE\\Microsoft\\Windows NT\\CurrentVersion","value":"ProductName","limit":1}`)
	run("os_query", "env", `{"name":"PATH","scope":"process"}`)
	run("os_query", "path", `{"program":["cmd"]}`)
	run("os_query", "memory", `{"limit":3,"group":"none"}`)
	run("os_query", "adapters", `{"all":true,"match":"a"}`, 0, 1)
	run("os_query", "certificates", `{"store":"Root","scope":"user","subject":"Microsoft"}`, 0, 1)
	run("os_query", "services", `{"state":"running","match":"a"}`, 0, 1)
	run("os_query", "events", `{"log":"System","level":"error","last":"1h","limit":2}`, 0, 1)
	run("network", "ping", `{"host":"127.0.0.1","count":1,"timeout":"1s"}`, 0, 1)
	run("network", "probe_port", `{"targets":["127.0.0.1:`+port+`"],"timeout":"1s","concurrency":2}`)
	run("network", "http_check", `{"url":"`+server.URL+`","method":"GET","timeout":"2s","max-redirects":1,"no-follow":true}`)
	run("network", "download", `{"url":"`+server.URL+`","dst":"got.bin","algo":"sha256","timeout":"2s","max-bytes":"1KB","header":["X-Test: 1"]}`)

	run("data", "validate", `{"file":"a.json","format":"json"}`)
	run("data", "get", `{"file":"a.json","path":"server.port"}`)
	run("data", "query", `{"file":"log.jsonl","where":["level = error"],"columns":["n"],"sort":"n:desc","limit":5}`)
	run("data", "append", `{"file":"log.jsonl","record":{"level":"info","n":2},"retry-locked":"1s"}`)
	run("data", "patch", `{"file":"a.json","set":["server.port=8080"],"dry-run":true}`)
	run("data", "patch", `{"file":"a.json","ops":[{"op":"set","path":"server.port","value":2}],"dry-run":true}`)

	run("file_tools", "mkdir", `{"paths":["new/deep"]}`)
	run("file_tools", "link", `{"link":"j","target":"docs","junction":true}`)
	run("file_tools", "touch", `{"paths":["docs/note.txt"],"date":"2026-01-31 12:00","modified":true,"max-files":1}`)
	run("file_tools", "attrib", `{"paths":["docs/note.txt"],"set":["+a"],"max-files":1}`)
	run("file_tools", "unblock", `{"paths":["docs/note.txt"],"dry-run":true}`)
	run("file_tools", "prune", `{"folder":"docs","older":"14d","keep-newest":3,"sort":"name","depth":1,"exclude":["*.keep"],"pin":["x"]}`)
	run("file_tools", "split", `{"file":"big.bin","size":"1KB","folder":"parts"}`, 0)
	run("file_tools", "combine", `{"first":"parts/big.bin.001","to":"joined.bin"}`)
	run("file_tools", "lock_acquire", `{"file":"l.lock","reason":"test","wait":"1s"}`)
	run("file_tools", "lock_status", `{"file":"l.lock"}`)
	run("file_tools", "lock_release", `{"file":"l.lock","token":"wrong"}`, 2)
	run("file_tools", "tail", `{"file":"log.jsonl","contains":["error"],"from-start":true,"duration":"100ms"}`, 0, 1)
	run("file_tools", "watch", `{"folder":"docs","recursive":true,"include":["*.txt"],"debounce":"50ms","duration":"100ms"}`, 0, 1)

	run("archive", "create", `{"sources":["docs"],"to":"out","level":1,"verify":true}`)
	zips, err := filepath.Glob(filepath.Join(wd, "out", "*.zip"))
	if err != nil || len(zips) != 1 {
		t.Fatalf("no archive: %v %v", zips, err)
	}
	zip := strings.ReplaceAll(zips[0], `\`, "/")
	run("archive", "list", `{"file":"`+zip+`"}`)
	run("archive", "test", `{"file":"`+zip+`"}`)
	run("archive", "add", `{"zip":"`+zip+`","sources":["a.json"],"name-in-archive":"extra.json","dry-run":true}`)
	run("archive", "extract", `{"file":"`+zip+`","to":"unpacked","reject-links":true,"max-files":10}`)
	run("archive", "backup", `{"source":"docs","to":"saved","level":1,"gen":2,"exclude-file":["*.tmp"],"yes":true}`)
	saved, err := filepath.Glob(filepath.Join(wd, "saved", "*.zip"))
	if err != nil || len(saved) != 1 {
		t.Fatalf("no backup: %v %v", saved, err)
	}
	kept := strings.ReplaceAll(saved[0], `\`, "/")
	run("archive", "backup_verify", `{"file":"`+kept+`"}`)
	run("archive", "restore", `{"file":"`+kept+`","to":"back","dry-run":true}`)
	run("archive", "mirror", `{"source":"docs","destination":"mirrored","strategy":"balanced","dry-run":true}`)
	run("archive", "offload", `{"source":"docs","destination":"moved","dry-run":true}`)

	run("process_control", "holders", `{"path":"docs/note.txt","max-files":5}`, 0, 1)
	run("process_control", "watch", `{"pid":`+self+`,"duration":"200ms","interval":"100ms","max-handles":1000000}`, 0, 1)
	// This process is on the command's own protected list.
	run("process_control", "stop", `{"pid":[`+self+`],"name":["no-such-program.exe"],"dry-run":true,"allow-missing":true}`, 12)

	task := `filedo-test-no-such-task-` + self
	ans := run("task", "register", `{"name":"`+task+`","logon":true,"program":"cmd.exe","args":["--permanent","--host=x"],"dry-run":true,"description":"test"}`, 0, 12)
	if got := fmt.Sprint(ans.Data); ans.ExitCode == 0 && (!strings.Contains(got, "--host=x") || !strings.Contains(got, "--permanent")) {
		t.Errorf("the program's arguments after -- are lost: %v", ans.Data)
	}
	run("task", "show", `{"name":"`+task+`"}`, 1, 2, 11)
}

func TestMcpGroupThroughTheServer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.json"), []byte("{\"n\": 1}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c := startMcp(t, dir)
	call := func(tool, arguments string) (map[string]interface{}, bool) {
		t.Helper()
		r := c.result(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + tool + `","arguments":` + arguments + `,` + mcpTestMeta + `}}`)
		sc, ok := r["structuredContent"].(map[string]interface{})
		if !ok {
			t.Fatalf("%s %s: %v", tool, arguments, r)
		}
		return sc, r["isError"] == true
	}
	sc, bad := call("data", `{"action":"patch","args":{"file":"a.json","set":["n=2"]}}`)
	if bad || sc["exitCode"] != 0.0 {
		t.Errorf("patch: %v", sc)
	}
	if body, err := os.ReadFile(filepath.Join(dir, "a.json")); err != nil || string(body) != "{\"n\": 2}\n" {
		t.Errorf("patched file: %q %v", body, err)
	}
	for _, refused := range []string{`{"action":"nothing"}`, `{"action":"get","args":{"file":"a.json","bogus":1}}`} {
		if sc, bad := call("data", refused); !bad || sc["status"] != "refused" || sc["reason"] != reasonBadArgument || sc["exitCode"] != 10.0 {
			t.Errorf("%s: %v", refused, sc)
		}
	}
	if code := c.errorCode(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"data","arguments":{"action":"get","host":"BoxA"},` + mcpTestMeta + `}}`); code != mcpInvalidParams {
		t.Errorf("host: %d", code)
	}
	for _, d := range mcpGroupDefs {
		sc, bad := call(d.name, `{"action":"help"}`)
		list, _ := sc["data"].(map[string]interface{})["actions"].([]interface{})
		if bad || len(list) != len(d.actions) {
			t.Errorf("%s help: %v", d.name, sc)
		}
		for _, a := range d.actions {
			sc, bad := call(d.name, `{"action":"help","args":{"action":"`+a.name+`"}}`)
			data, _ := sc["data"].(map[string]interface{})
			rows, _ := data["arguments"].([]interface{})
			if bad || data["example"] == nil || data["summary"] == "" {
				t.Errorf("%s help %s: %v", d.name, a.name, sc)
			}
			for _, raw := range rows {
				if row := raw.(map[string]interface{}); row["description"] == "" || row["type"] == "" {
					t.Errorf("%s %s: argument %v has no description", d.name, a.name, row["name"])
				}
			}
		}
	}
}
