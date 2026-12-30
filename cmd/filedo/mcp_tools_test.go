//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"filedo/statedir"
)

// mcpListBytesLimit holds the size of the function list an agent pays for in every session (FILEDO-1002, raised for the 13th in FILEDO-1029, for the 14th and 15th in FILEDO-1216, and for processes.threads in FILEDO-1507, and for list.paths in FILEDO-1552, and for list.links and list.exclude-hidden in FILEDO-1635, and for read_archive in FILEDO-1662).
// Raised to 15300 for read_text if-exists and include-stat (FILEDO-1603).
// Raised to 16600 for write_text (FILEDO-1605).
// Raised to 18500 for copy_batch and move_batch (FILEDO-1606).
// Raised to 18700 for list summary-only, hash and fingerprint (FILEDO-1737).
// Raised to 19100 for read_text from-dir, name, exclude-dir and max-files (FILEDO-1743, 2026-12-27).
// Raised to 19500 for paths[] of checksum and file_info, with only and allow-missing (FILEDO-1610, 2026-12-27).
// Raised to 19700 for wait port, while-pid and listen-pid (FILEDO-1746, 2026-12-27).
// Raised to 20400 for optional host parameter on 11 read tools (FILEDO-1787, 2026-12-27).
// Raised to 20800 for optional host parameter on 8 write and undo tools (FILEDO-1799, 2026-12-27).
// Raised to 21502 for cross-host from-host/to-host and compare.host (FILEDO-1811, 2026-12-27; measured exact).
// Raised to 23222 for android_log and android_packages (FILEDO-1816, 2026-12-27; measured exact).
// Raised to 24382 for background param on 9 tools and background_run (FILEDO-1851, 2026-12-28; measured exact).
// Raised to 24455 for find_text in-archive (FILEDO-1859, 2026-12-28; measured exact).
// Raised to 24864 for read_text line filters and max-line-chars (FILEDO-1882, 2026-12-29; measured exact).
// Raised to 25038 for find_text max-line-chars and exclude-line (FILEDO-1883, 2026-12-29; measured exact).
// Raised to 25162 for compact on read_text and find_text (FILEDO-1884, 2026-12-29; measured exact).
// Raised to 25397 for before, after, and multiline on find_text (FILEDO-1889, 2026-12-29; measured exact).
// Raised to 25601 for count, only-matching, and offset on find_text (FILEDO-1890, 2026-12-29; measured exact).
// Raised to 25815 for find_text type and gitignore plus list gitignore (FILEDO-1891, 2026-12-29; measured exact).
// Raised to 25863 for the path glob text of list and find_text name (FILEDO-1892, 2026-12-29; measured exact).
// Raised to 25877 for the first-page hint of find_text offset (FILEDO-1888, 2026-12-29; measured exact).
// Raised to 27101 for power (FILEDO-1906, 2026-12-29; measured exact).
// Raised to 28463 for session (FILEDO-1939, 2026-12-29; measured exact).
// Raised to 30572 for agents (FILEDO-1933, 2026-12-29; measured exact).
// Raised to 31101 for devices (FILEDO-1947, 2026-12-29; measured exact).
// Raised to 31307 for session resources, slots, and waitSeconds (FILEDO-1943, 2026-12-29; measured exact).
// Raised to 31426 for write_text expect-version (FILEDO-1950, 2026-12-29; measured exact).
// Raised to 31788 for wait message, kind, agent-id, project, and ticket (FILEDO-1955, 2026-12-29; measured exact).
// Raised to 32275 for agents ask/answer/exchanges (exchange, max-rounds, status) and session agent-id/project/ticket (FILEDO-1960, 2026-12-29; measured exact).
// Raised to 32573 for background_run stream, offset, and maxBytes cursor streaming (FILEDO-1967, 2026-12-29; measured exact).
// Raised to 33285 for devices claim, release, renew, and sweep (FILEDO-1964, 2026-12-29; measured exact).
// Raised to 33343 for background_run host routing (FILEDO-1969, 2026-12-29; measured exact).
// Raised to 37196 for the eight grouped functions, 64 actions (FILEDO-1924, 2026-12-29; measured exact).
// Raised to 37223 for find_text max-matches and offset paging hints (FILEDO-2050, 2026-12-29; measured exact).
// Raised to 37321 for copy and copy_batch descriptions that say overwritten versions are lost (FILEDO-2055, 2026-12-29; measured exact).
// Raised to 37958 for desktop grouped function with 15 shell actions (FILEDO-2027, 2026-12-29; measured exact).
// Raised to 38405 for line-endings of replace_text and write_text and how \n matches in pairs (FILEDO-2056, 2026-12-29; measured exact).
// Raised to 38515 for find_text max-file-bytes (FILEDO-2057, 2026-12-29; measured exact).
const mcpListBytesLimit = 38515

func mcpTestTools(t *testing.T) map[string]mcpTool {
	t.Helper()
	list, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	tools := map[string]mcpTool{}
	for _, tool := range list {
		tools[tool.name] = tool
	}
	return tools
}

// mcpTestLine builds the command line of one call as the server does.
func mcpTestLine(t *testing.T, name string, arguments map[string]interface{}) ([]string, error) {
	t.Helper()
	tool := mcpTestTools(t)[name]
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	a, err := tool.arguments(raw)
	if err != nil {
		return nil, err
	}
	line, cleanup, err := tool.commandLine(a, t.TempDir())
	t.Cleanup(cleanup)
	return line, err
}

// mcpTestRun runs a call in this process, where the Recycle Bin can be a fake one.
func mcpTestRun(t *testing.T, name string, arguments map[string]interface{}) (machineAnswer, string, int) {
	t.Helper()
	line, err := mcpTestLine(t, name, arguments)
	if err != nil {
		t.Fatal(err)
	}
	return runJSONDispatch(t, append([]string{"--json"}, line...)...)
}

// mcpTestTarget gives a path parameter one value in the shape the parameter takes.
func mcpTestTarget(target mcpTarget, value string) interface{} {
	switch {
	case target.manifest:
		return []map[string]string{{"src": value, "dst": value}}
	case target.ranged:
		return []map[string]string{{"path": value, "lines": value}}
	case target.many:
		return []string{value}
	}
	return value
}

func TestMcpListIsTheTwelveOfTheCatalog(t *testing.T) {
	cat, err := loadHelpCatalog()
	if err != nil {
		t.Fatal(err)
	}
	commands := map[string]helpCommand{}
	for _, c := range cat.Commands {
		commands[c.ID] = c
	}
	list, err := mcpToolList()
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range list {
		names = append(names, tool.name)
		props := tool.inputSchema["properties"].(map[string]interface{})
		if tool.name == mcpBackgroundRunToolName {
			for _, req := range []string{"id", "wait", "result", "cancel", "stream", "offset", "maxBytes", "host"} {
				if _, ok := props[req]; !ok {
					t.Errorf("%s: missing expected property %q", tool.name, req)
				}
			}
			if _, ok := props["background"]; ok {
				t.Errorf("%s must not expose background", tool.name)
			}
			continue
		}
		if tool.name == mcpSessionToolName {
			for _, req := range []string{"action", "id", "profile", "cwd", "prompt", "title", "model", "env", "slots", "waitSeconds", "all", "offset", "max-bytes", "follow", "text", "sender", "agent-id", "project", "ticket", "grace"} {
				if _, ok := props[req]; !ok {
					t.Errorf("%s: missing expected property %q", tool.name, req)
				}
			}
			actionEnum, _ := props["action"].(map[string]interface{})["enum"].([]string)
			if !slices.Contains(actionEnum, "resources") {
				t.Errorf("%s: action enum %v missing %q", tool.name, actionEnum, "resources")
			}
			for _, banned := range []string{"background", "host", "command", "program", "args", "enabled"} {
				if _, ok := props[banned]; ok {
					t.Errorf("%s must not expose %q", tool.name, banned)
				}
			}
			continue
		}
		if tool.name == "devices" {
			if tool.readOnly {
				t.Errorf("%s must have readOnly=false after adding lease actions", tool.name)
			}
			for _, sub := range []string{"devices", "devices.claim", "devices.release", "devices.renew", "devices.sweep"} {
				c, ok := commands[sub]
				if !ok || !c.Capabilities.SupportsJSON {
					t.Errorf("%s: command %q is missing from the database or has no --json", tool.name, sub)
				}
			}
			allowed := map[string]bool{"action": true, "targets": true}
			for _, sub := range []string{"devices", "devices.claim", "devices.release", "devices.renew", "devices.sweep"} {
				if c, ok := commands[sub]; ok {
					for _, p := range c.Parameters {
						allowed[p.ID] = true
					}
				}
			}
			for property := range props {
				if !allowed[property] {
					t.Errorf("%s: unexpected property %q", tool.name, property)
				}
			}
			if req, _ := tool.inputSchema["required"].([]string); slices.Contains(req, "action") {
				t.Errorf("%s: action must be optional (default list), got required=%v", tool.name, req)
			}
			for _, banned := range []string{"background", "host", "permanent", "no-undo", "del", "events", "stop-file", "logon-task", "owner-pid", "transcript"} {
				if _, ok := props[banned]; ok {
					t.Errorf("%s must not expose %q", tool.name, banned)
				}
			}
			continue
		}
		if tool.name == mcpAgentsToolName {
			for _, sub := range []string{"agents.list", "agents.send", "agents.read", "agents.confirm", "agents.ask", "agents.answer", "agents.exchanges"} {
				c, ok := commands[sub]
				if !ok || !c.Capabilities.SupportsJSON {
					t.Errorf("%s: command %q is missing from the database or has no --json", tool.name, sub)
				}
			}
			allowed := map[string]bool{"action": true, "paths": true}
			for _, sub := range []string{"agents.list", "agents.send", "agents.read", "agents.confirm", "agents.ask", "agents.answer", "agents.exchanges"} {
				if c, ok := commands[sub]; ok {
					for _, p := range c.Parameters {
						allowed[p.ID] = true
					}
				}
			}
			for property := range props {
				if !allowed[property] {
					t.Errorf("%s: unexpected property %q", tool.name, property)
				}
			}
			for _, banned := range []string{"background", "host", "permanent", "no-undo", "del", "events", "stop-file", "logon-task"} {
				if _, ok := props[banned]; ok {
					t.Errorf("%s must not expose %q", tool.name, banned)
				}
			}
			continue
		}
		if tool.group != nil {
			if keys := slices.Sorted(maps.Keys(props)); !slices.Equal(keys, []string{"action", "args"}) {
				t.Errorf("%s: properties %v, want action and args", tool.name, keys)
			}
			for _, v := range tool.group.actions {
				if c, ok := commands[v.command]; !ok || !c.Capabilities.SupportsJSON {
					t.Errorf("%s: command %q is missing from the database or has no --json", tool.name, v.command)
				}
				for _, p := range v.params {
					if slices.Contains([]string{"permanent", "no-undo", "del", "wipe", "sec", "reveal", "events", "stop-file", "logon-task", "from-host", "to-host", "stdin", "run-level"}, p.name) {
						t.Errorf("%s %s offers %q", tool.name, v.name, p.name)
					}
				}
			}
			continue
		}
		c, ok := commands[tool.command]
		if !ok || !c.Capabilities.SupportsJSON {
			t.Errorf("%s: command %q is missing from the database or has no --json", tool.name, tool.command)
		}
		known := slices.Clone(c.SharedOptionRefs)
		for _, p := range c.Parameters {
			known = append(known, p.ID)
		}
		for property := range props {
			target := slices.ContainsFunc(tool.targets, func(m mcpTarget) bool { return m.name == property })
			shaped := tool.name == "write_text" && (property == "writes" || property == "mode") // fields of manifest rows
			bgAllowed := property == "background" && isMCPBackgroundTool(tool.name)
			if !target && !shaped && !bgAllowed && !slices.Contains(known, property) {
				t.Errorf("%s: parameter %q is not in the command database", tool.name, property)
			}
		}
		_, hasBG := props["background"]
		if hasBG != isMCPBackgroundTool(tool.name) {
			t.Errorf("%s: has background=%v, want %v", tool.name, hasBG, isMCPBackgroundTool(tool.name))
		}
		for _, banned := range []string{"permanent", "no-undo", "del", "events", "stop-file", "logon-task"} {
			if _, ok := props[banned]; ok {
				t.Errorf("%s offers %q", tool.name, banned)
			}
		}
	}
	want := []string{"sizes", "list", "checksum", "compare", "find_text", "read_text", "read_archive", "replace_text", "write_text", "copy", "move", "copy_batch", "move_batch", "delete", "undo", "wait", "file_info", "processes", "past", "exists", "android_log", "android_packages", "power", "devices", "background_run", "session", "agents", "os_query", "network", "process_control", "data", "file_tools", "archive", "task", "vm", "desktop"}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("functions %v, want %v", names, want)
	}
	body, err := json.Marshal(mcpDescribeTools(list))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("function list: %d bytes", len(body))
	if len(body) > mcpListBytesLimit {
		t.Fatalf("function list is %d bytes, limit %d", len(body), mcpListBytesLimit)
	}
}

func mcpTargetSets(tool mcpTool) [][]mcpTarget {
	if tool.name == "copy" || tool.name == "move" {
		// `destination` and `to` are mutually exclusive; test each form so neither is skipped.
		return [][]mcpTarget{{mcpSources, mcpDest}, {mcpSources, mcpExactTo}}
	}
	if tool.command == "list" { // `path` and `paths` likewise
		return [][]mcpTarget{{mcpListPath}, {mcpListPaths}}
	}
	if tool.command == "read-text" { // `files` and `from-dir` likewise
		return [][]mcpTarget{{tool.targets[0]}, {tool.targets[1]}}
	}
	return [][]mcpTarget{tool.targets}
}

// A function that fixes --permanent deletes for good, so its description may name the Recycle Bin only to say that
// data does not go there (FILEDO-2055).
func TestMcpPermanentFunctionsNeverSendDataToRecycleBin(t *testing.T) {
	negations := []string{"no Recycle Bin", "without the Recycle Bin", "without using the Recycle Bin", "does not use the Recycle Bin"}
	for name, tool := range mcpTestTools(t) {
		if !slices.Contains(tool.fixed, "--permanent") {
			continue
		}
		text := tool.description
		for _, phrase := range negations {
			text = strings.ReplaceAll(text, phrase, "")
		}
		if strings.Contains(text, "Recycle Bin") {
			t.Errorf("%s fixes --permanent but its description names the Recycle Bin as a destination: %q", name, tool.description)
		}
	}
}

func TestMcpValuesNeverBecomeOptions(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	banned := []string{"--permanent", "/permanent", "--no-undo", "nohist", "yes", "--yes", "wipe", "/pause", "--json"}
	for name, tool := range mcpTestTools(t) {
		if name == mcpBackgroundRunToolName || name == mcpSessionToolName {
			continue
		}
		for _, word := range []string{"permanent", "no-undo", "del", "wipe"} {
			if _, err := tool.arguments(json.RawMessage(`{"` + word + `":true}`)); !errors.Is(err, errMcpUnknownArgument) {
				t.Errorf("%s accepts %q: %v", name, word, err)
			}
		}
		for _, value := range banned {
			for _, targets := range mcpTargetSets(tool) {
				arguments := map[string]interface{}{}
				for _, target := range targets {
					arguments[target.name] = mcpTestTarget(target, value)
				}
				if tool.name == "find_text" {
					arguments["pattern"], arguments["name"] = []string{value}, []string{value}
				}
				if tool.name == "replace_text" {
					arguments["pairs"] = []map[string]string{{"old": value, "new": value}}
				}
				if tool.name == "read_archive" {
					arguments["entry"] = []string{value}
				}
				if tool.name == "wait" {
					arguments["timeout"], arguments["contains"] = "1s", []string{value}
				}
				if tool.name == "list" {
					arguments["name"] = []string{value}
				}
				if tool.name == "processes" {
					arguments["name"] = value
				}
				if tool.name == "devices" {
					arguments["name"] = value
				}
				if tool.name == "past" {
					arguments["topic"], arguments["text"] = "processes", value
				}
				if tool.name == mcpAgentsToolName {
					arguments["action"], arguments["kind"], arguments["to-agent"], arguments["text"], arguments["paths"] = "send", "info", value, value, []string{value}
				}
				line, err := mcpTestLine(t, name, arguments)
				if err != nil {
					continue // refused is as good
				}
				for i, got := range line {
					if i == len(line)-1 && got == "nohist" && tool.name != "delete" {
						continue // the server's own word
					}
					if i == len(line)-1 && slices.Contains(tool.fixed, got) {
						continue // the tool's own fixed option (--permanent / --no-undo)
					}
					// As an executable name a word stands after its flag and is only that.
					if slices.Contains(banned, got) && !(i > 0 && line[i-1] == "--name") {
						t.Errorf("%s with %q: word %q in %q", name, value, got, line)
					}
				}
			}
		}
	}
	for _, p := range []string{`C:\`, "c:", `\\.\PhysicalDrive0`} {
		for _, name := range []string{"sizes", "file_info", "read_archive"} {
			if line, err := mcpTestLine(t, name, map[string]interface{}{"path": p}); err == nil {
				t.Errorf("%s accepts %q: %q", name, p, line)
			}
		}
	}
	if line, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{wd, `C:\`}, "pattern": []string{"a"}}); err == nil {
		t.Errorf("find_text accepts a drive: %q", line)
	}
	// No function takes a raw device, whatever its spelling.
	for _, p := range []string{`\\.\PhysicalDrive0`, `//./PhysicalDrive0`, `\\?\PhysicalDrive0`, `\\.\C:`, `\\?\C:`,
		`\\?\GLOBALROOT\Device\Harddisk0\Partition1`, `\\?\Volume{0}`, "NUL"} {
		for name, tool := range mcpTestTools(t) {
			if name == mcpBackgroundRunToolName || name == mcpSessionToolName {
				continue
			}
			for _, targets := range mcpTargetSets(tool) {
				for _, target := range targets {
					arguments := map[string]interface{}{"timeout": "1s", "pairs": []map[string]string{{"old": "a", "new": "b"}}}
					for _, other := range targets {
						value := "a"
						if other.name == target.name {
							value = p
						}
						arguments[other.name] = mcpTestTarget(other, value)
					}
					for id := range arguments {
						if _, ok := tool.inputSchema["properties"].(map[string]interface{})[id]; !ok {
							delete(arguments, id)
						}
					}
					if line, err := mcpTestLine(t, name, arguments); err == nil || !strings.Contains(err.Error(), "device") {
						t.Errorf("%s accepts %s %q: %q %v", name, target.name, p, line, err)
					}
				}
			}
		}
	}
	for _, p := range []string{`\\?\C:\a`, `\\?\UNC\srv\share\a`, `\\srv\share\a`, `\\?\Volume{0}\a`} {
		if got, err := mcpPathArg(p); err != nil || got != p {
			t.Errorf("%q: %q %v", p, got, err)
		}
	}
	if _, err := mcpTestLine(t, "replace_text", map[string]interface{}{"paths": []string{"a"}, "pairs": []map[string]string{{"oldFile": "x"}}}); !errors.Is(err, errMcpUnknownArgument) {
		t.Errorf("a pair reads a file: %v", err)
	}
	if _, err := mcpTestLine(t, "read_text", map[string]interface{}{"files": []map[string]string{{"path": "a", "encoding": "utf-8"}}}); !errors.Is(err, errMcpUnknownArgument) {
		t.Errorf("a file of read_text takes an unknown field: %v", err)
	}
}

// `list` takes one folder as `path` or several as `paths`, never both and never none (FILEDO-1552).
func TestMcpListTakesOnePathOrSeveral(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	a, b := filepath.Join(wd, "a"), filepath.Join(wd, "b")
	line, err := mcpTestLine(t, "list", map[string]interface{}{"path": "a", "limit": 3})
	if want := []string{"list", a, "--limit=3", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("path: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"paths": []string{"a", "b"}, "limit": 3})
	if want := []string{"list", a, b, "--limit=3", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("paths: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "links": true, "exclude-hidden": true})
	if want := []string{"list", a, "--links", "--exclude-hidden", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("links: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "links": false, "exclude-hidden": false})
	if want := []string{"list", a, "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("links off: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "summary-only": true, "fingerprint": true, "hash": "crc32"})
	if want := []string{"list", a, "--summary-only", "--hash=crc32", "--fingerprint", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("summary/hash/fingerprint: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "summary_only": true})
	if want := []string{"list", a, "--summary-only", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("summary_only alias: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "summary-only": false, "fingerprint": false})
	if want := []string{"list", a, "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("summary/fingerprint off: %q %v, want %q", line, err, want)
	}
	for _, arguments := range []map[string]interface{}{
		{},
		{"path": "a", "paths": []string{"b"}},
		{"paths": []string{}},
		{"paths": []string{""}},
		{"path": "a", "summary-only": true, "summary_only": true},
	} {
		if line, err := mcpTestLine(t, "list", arguments); err == nil {
			t.Errorf("list accepts %v: %q", arguments, line)
		}
	}
}

// `list` answers for `hash`, `fingerprint` and `summary-only` (and alias `summary_only`) as the CLI does (FILEDO-1737).
func TestMcpListHashFingerprintSummaryAsTheCommand(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "b.txt"), []byte("beta"), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		mcp  map[string]interface{}
		cli  []string
	}{
		{"summary-only", map[string]interface{}{"path": dir, "summary-only": true}, []string{"--json", "list", dir, "--summary-only", "nohist"}},
		{"summary_only", map[string]interface{}{"path": dir, "summary_only": true}, []string{"--json", "list", dir, "--summary-only", "nohist"}},
		{"hash", map[string]interface{}{"path": dir, "hash": "crc32"}, []string{"--json", "list", dir, "--hash=crc32", "nohist"}},
		{"fingerprint", map[string]interface{}{"path": dir, "fingerprint": true}, []string{"--json", "list", dir, "--fingerprint", "nohist"}},
		{"all", map[string]interface{}{"path": dir, "summary_only": true, "hash": "sha256", "fingerprint": true}, []string{"--json", "list", dir, "--summary-only", "--hash=sha256", "--fingerprint", "nohist"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _, gotCode := mcpTestRun(t, "list", tc.mcp)
			want, _, wantCode := runJSONDispatch(t, tc.cli...)
			if gotCode != wantCode {
				t.Fatalf("exit %d, want %d", gotCode, wantCode)
			}
			if !reflect.DeepEqual(got.Numbers, want.Numbers) {
				t.Errorf("numbers %v, want %v", got.Numbers, want.Numbers)
			}
			if !reflect.DeepEqual(got.Data, want.Data) {
				t.Errorf("data %v, want %v", got.Data, want.Data)
			}
		})
	}
}

// `list` answers about links and hidden entries as the command does, whether the server answers itself (depth 1)
// or a child does (FILEDO-1635).
func TestMcpListLinksAndHiddenAsTheCommand(t *testing.T) {
	dir := t.TempDir()
	tree, real := filepath.Join(dir, "tree"), filepath.Join(dir, "real")
	for _, d := range []string{filepath.Join(tree, "plain"), filepath.Join(tree, "hiddendir"), real} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{filepath.Join(tree, "a.txt"), filepath.Join(tree, "hidden.txt"), filepath.Join(real, "inside.txt")} {
		if err := os.WriteFile(f, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"hidden.txt", "hiddendir"} {
		p, err := syscall.UTF16PtrFromString(filepath.Join(tree, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := syscall.SetFileAttributes(p, syscall.FILE_ATTRIBUTE_HIDDEN); err != nil {
			t.Fatal(err)
		}
	}
	makeJunction(t, filepath.Join(tree, "junction"), real)
	// Symbolic links need developer mode or elevation; without them the junction still proves the options.
	wantLinks := 1
	for link, target := range map[string]string{"dirlink": real, "filelink": filepath.Join(real, "inside.txt"), "broken": filepath.Join(dir, "gone")} {
		if err := os.Symlink(target, filepath.Join(tree, link)); err != nil {
			t.Logf("no symbolic link: %v", err)
			break
		}
		wantLinks++
	}

	server := startMcp(t, dir)
	id := 0
	entries := func(doc map[string]interface{}) interface{} {
		data, _ := doc["data"].(map[string]interface{})
		if data == nil {
			t.Fatalf("no data in %v", doc)
		}
		return data["entries"]
	}
	for _, links := range []bool{false, true} {
		for _, noHidden := range []bool{false, true} {
			for _, depth := range []int{1, 0} {
				arguments := map[string]interface{}{"path": tree, "type": "all", "links": links, "exclude-hidden": noHidden}
				command := []string{"list", tree, "--type", "all"}
				if depth > 0 {
					arguments["depth"] = depth
					command = append(command, "--depth", strconv.Itoa(depth))
				}
				if links {
					command = append(command, "--links")
				}
				if noHidden {
					command = append(command, "--exclude-hidden")
				}

				cli := exec.Command(filedoExe, append(command, "--json", "nohist")...)
				cli.Env = append(os.Environ(), statedir.EnvOverride+"="+dir)
				out, err := cli.Output()
				var want map[string]interface{}
				if jerr := json.Unmarshal(out, &want); err != nil || jerr != nil {
					t.Fatalf("%q: %v %v %s", command, err, jerr, out)
				}

				id++
				params, err := json.Marshal(map[string]interface{}{"name": "list", "arguments": arguments,
					"_meta": map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}}})
				if err != nil {
					t.Fatal(err)
				}
				r := server.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
				got, ok := r["structuredContent"].(map[string]interface{})
				if !ok {
					t.Fatalf("%q: %v", command, r)
				}
				if !reflect.DeepEqual(entries(got), entries(want)) {
					t.Errorf("%q:\n got %v\nwant %v", command, entries(got), entries(want))
				}

				// What the options are for: the links are named only when asked, the hidden left out only when asked.
				named, hidden := 0, 0
				for _, e := range entries(want).([]interface{}) {
					m := e.(map[string]interface{})
					if m["link"] != nil {
						named++
					}
					if strings.HasPrefix(m["path"].(string), "hidden") {
						hidden++
					}
				}
				if want := map[bool]int{true: wantLinks}[links]; named != want {
					t.Errorf("%q: %d links named, want %d", command, named, want)
				}
				if want := map[bool]int{false: 2}[noHidden]; hidden != want {
					t.Errorf("%q: %d hidden entries, want %d", command, hidden, want)
				}
			}
		}
	}
}

// A line range stays with its file, and neither text function leaves a history entry.
func TestMcpTextFunctionsBuildTheirLine(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	a, b := filepath.Join(wd, "a"), filepath.Join(wd, "b")
	line, err := mcpTestLine(t, "read_text", map[string]interface{}{
		"files": []map[string]string{{"path": "a", "lines": "1-2,5-"}, {"path": "b"}}, "max-bytes": "2MB"})
	if want := []string{"read-text", a, "--lines=1-2,5-", b, "--max-bytes=2MB", "--only=text", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("read_text: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a", "b"}, "pattern": []string{"--x", "nohist"}, "context": 2})
	if want := []string{"find-text", a, b, "--pattern=--x", "--pattern=nohist", "--context=2", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("find_text: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "file_type": []string{"go", "py"}, "gitignore": true})
	if want := []string{"find-text", a, "--pattern=needle", "--type=go", "--type=py", "--gitignore", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("find_text type/gitignore: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "type": "ts", "gitignore": false})
	if want := []string{"find-text", a, "--pattern=needle", "--type=ts", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("find_text type scalar/gitignore false: %q %v, want %q", line, err, want)
	}
	if _, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "type": "go", "file_type": "py"}); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Errorf("find_text type + file_type should conflict, got %v", err)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "gitignore": true})
	if want := []string{"list", a, "--gitignore", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("list gitignore: %q %v, want %q", line, err, want)
	}
	line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", "gitignore": false})
	if want := []string{"list", a, "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("list gitignore false: %q %v, want %q", line, err, want)
	}
	for _, key := range []string{"name", "glob", "pattern"} {
		line, err = mcpTestLine(t, "list", map[string]interface{}{"path": "a", key: "src/**/*.{ts,tsx}"})
		if want := []string{"list", a, "--name=src/**/*.{ts,tsx}", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
			t.Errorf("list %s: %q %v, want %q", key, line, err, want)
		}
	}
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "glob": []string{"*.go", "**/x.md"}})
	if want := []string{"find-text", a, "--pattern=needle", "--name=*.go", "--name=**/x.md", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("find_text glob: %q %v, want %q", line, err, want)
	}
	if _, err := mcpTestLine(t, "list", map[string]interface{}{"path": "a", "name": "*.go", "glob": "*.md"}); err == nil || !strings.Contains(err.Error(), "conflicting") {
		t.Errorf("list name + glob should conflict, got %v", err)
	}
	for _, files := range []interface{}{[]int{1}, []map[string]string{}, []map[string]string{{"lines": "1"}}} {
		if line, err := mcpTestLine(t, "read_text", map[string]interface{}{"files": files}); err == nil {
			t.Errorf("read_text accepts %v: %q", files, line)
		}
	}
}

// `destination` of copy and move is the folder the sources go into, whether or not it exists (FILEDO-1090).
func TestMcpCopyAndMoveKeepTheFolderName(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	t.Chdir(work)
	write := func(name string) {
		p := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write(`src\f1.txt`)
	write(`src\in\f2.txt`)
	write("one.txt")
	if err := os.Mkdir(filepath.Join(work, "dst"), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(name, source, destination string, want ...string) machineAnswer {
		arguments := map[string]interface{}{"sources": []string{source}, "destination": destination}
		if name == "move" {
			arguments["yes"] = true
		}
		ans, raw, code := mcpTestRun(t, name, arguments)
		if code != 0 {
			t.Fatalf("%s %s %s: %s", name, source, destination, raw)
		}
		for _, file := range want {
			if _, err := os.Stat(filepath.Join(work, destination, file)); err != nil {
				t.Errorf("%s %s %s: %v: %s", name, source, destination, err, raw)
			}
		}
		return ans
	}

	ans := run("copy", "src", "dst", `src\f1.txt`, `src\in\f2.txt`)
	if got := ans.Artifacts["destination"]; !strings.EqualFold(got, filepath.Join(work, "dst", "src")) {
		t.Errorf("the answer names %q", got)
	}
	run("copy", "src", "new", `src\f1.txt`)
	run("copy", "one.txt", "files", "one.txt")
	// Without `yes` a move only asks; the server never adds it (FILEDO-1091).
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	asked, raw, code := mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"one.txt"}, "destination": "moved-file"})
	if code != 10 || asked.Reason != "needs-confirmation" {
		t.Fatalf("move without yes: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(work, "one.txt")); err != nil {
		t.Fatalf("an unconfirmed move moved the file: %v", err)
	}
	run("move", "one.txt", "moved-file", "one.txt")
	run("move", "src", "moved", `src\f1.txt`, `src\in\f2.txt`)
	if _, err := os.Stat(filepath.Join(work, "src")); !os.IsNotExist(err) {
		t.Errorf("the moved folder is still there: %v", err)
	}

	write("plain")
	for _, name := range []string{"copy", "move"} {
		if _, err := mcpTestLine(t, name, map[string]interface{}{"sources": []string{"dst"}, "destination": "plain"}); err == nil {
			t.Errorf("%s into a file is not refused", name)
		}
	}
}

// `to` gives one source an exact target path (rename or copy under a new name),
// and `--dry-run` shows the final destination path of every file (FILEDO-1436).
func TestMcpCopyAndMoveExactTarget(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	t.Chdir(work)
	write := func(name, body string) {
		p := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	previewDestinations := func(ans machineAnswer) []string {
		t.Helper()
		raw, ok := ans.Data["preview"].([]interface{})
		if !ok {
			t.Fatalf("missing data.preview in %+v", ans.Data)
		}
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			m, ok := item.(map[string]interface{})
			if !ok {
				t.Fatalf("non-object preview entry %#v", item)
			}
			dst, _ := m["destination"].(string)
			out = append(out, dst)
		}
		return out
	}

	write("a.txt", "alpha")
	write("m.txt", "mike")
	write(`dirA\f1.txt`, "folder-file")

	// Dry-run: destination="c.txt" (absent) previews ...\c.txt\a.txt; to="c.txt" previews ...\c.txt.
	ans, raw, code := mcpTestRun(t, "copy", map[string]interface{}{"sources": []string{"a.txt"}, "destination": "c.txt", "dry-run": true})
	if code != 0 {
		t.Fatalf("copy destination dry-run: %d %s", code, raw)
	}
	if got := previewDestinations(ans); len(got) != 1 || !strings.EqualFold(got[0], filepath.Join(work, "c.txt", "a.txt")) {
		t.Fatalf("copy destination dry-run preview = %v, want %s", got, filepath.Join(work, "c.txt", "a.txt"))
	}
	ans, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"sources": []string{"a.txt"}, "to": "c.txt", "dry-run": true})
	if code != 0 {
		t.Fatalf("copy to dry-run: %d %s", code, raw)
	}
	if got := previewDestinations(ans); len(got) != 1 || !strings.EqualFold(got[0], filepath.Join(work, "c.txt")) {
		t.Fatalf("copy to dry-run preview = %v, want %s", got, filepath.Join(work, "c.txt"))
	}
	if _, err := os.Stat(filepath.Join(work, "c.txt")); !os.IsNotExist(err) {
		t.Fatalf("dry-run created c.txt: %v", err)
	}

	// Same distinction for move --dry-run.
	ans, raw, code = mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"m.txt"}, "destination": "n.txt", "dry-run": true})
	if code != 0 {
		t.Fatalf("move destination dry-run: %d %s", code, raw)
	}
	if got := previewDestinations(ans); len(got) != 1 || !strings.EqualFold(got[0], filepath.Join(work, "n.txt", "m.txt")) {
		t.Fatalf("move destination dry-run preview = %v, want %s", got, filepath.Join(work, "n.txt", "m.txt"))
	}
	ans, raw, code = mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"m.txt"}, "to": "n.txt", "dry-run": true})
	if code != 0 {
		t.Fatalf("move to dry-run: %d %s", code, raw)
	}
	if got := previewDestinations(ans); len(got) != 1 || !strings.EqualFold(got[0], filepath.Join(work, "n.txt")) {
		t.Fatalf("move to dry-run preview = %v, want %s", got, filepath.Join(work, "n.txt"))
	}

	// Real copy with `to` creates a file, not a folder.
	if _, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"sources": []string{"a.txt"}, "to": "b.txt"}); code != 0 {
		t.Fatalf("copy to b.txt: %d %s", code, raw)
	}
	info, err := os.Stat(filepath.Join(work, "b.txt"))
	if err != nil || info.IsDir() {
		t.Fatalf("b.txt is not a regular file: info=%v err=%v", info, err)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "b.txt")); string(body) != "alpha" {
		t.Fatalf("b.txt body = %q, want alpha", body)
	}

	// Real copy with `to` + `replace` overwrites an existing file via Recycle Bin.
	write("a2.txt", "alpha-new")
	if _, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"sources": []string{"a2.txt"}, "to": "b.txt", "replace": true}); code != 0 {
		t.Fatalf("copy to b.txt replace: %d %s", code, raw)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "b.txt")); string(body) != "alpha-new" {
		t.Fatalf("replaced b.txt body = %q, want alpha-new", body)
	}

	// Real copy with `destination` (missing folder) + `replace` still puts the file inside that folder.
	if _, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"sources": []string{"a.txt"}, "destination": "missing-dir", "replace": true}); code != 0 {
		t.Fatalf("copy destination missing-dir replace: %d %s", code, raw)
	}
	if info, err := os.Stat(filepath.Join(work, "missing-dir", "a.txt")); err != nil || info.IsDir() {
		t.Fatalf("missing-dir\\a.txt missing: info=%v err=%v", info, err)
	}

	// Real move with `to` still requires `yes`, then renames the file directly.
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	asked, raw, code := mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"m.txt"}, "to": "n.txt"})
	if code != 10 || asked.Reason != "needs-confirmation" {
		t.Fatalf("move to without yes: %d %s", code, raw)
	}
	if _, raw, code = mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"m.txt"}, "to": "n.txt", "yes": true}); code != 0 {
		t.Fatalf("move to n.txt: %d %s", code, raw)
	}
	if info, err := os.Stat(filepath.Join(work, "n.txt")); err != nil || info.IsDir() {
		t.Fatalf("n.txt is not a regular file: info=%v err=%v", info, err)
	}
	if _, err := os.Stat(filepath.Join(work, "m.txt")); !os.IsNotExist(err) {
		t.Fatalf("m.txt still exists after move: %v", err)
	}

	// Single folder copy/move with `to` names the target folder directly (no nesting).
	if _, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"sources": []string{"dirA"}, "to": "dirCopy"}); code != 0 {
		t.Fatalf("copy dirA to dirCopy: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(work, "dirCopy", "f1.txt")); err != nil {
		t.Fatalf("dirCopy\\f1.txt missing: %v", err)
	}
	if _, raw, code = mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"dirA"}, "to": "dirMoved", "yes": true}); code != 0 {
		t.Fatalf("move dirA to dirMoved: %d %s", code, raw)
	}
	if _, err := os.Stat(filepath.Join(work, "dirMoved", "f1.txt")); err != nil {
		t.Fatalf("dirMoved\\f1.txt missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(work, "dirA")); !os.IsNotExist(err) {
		t.Fatalf("dirA still exists: %v", err)
	}
	// Case-only folder rename via `move` + `to` is allowed.
	if _, raw, code = mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"dirMoved"}, "to": "DIRMOVED", "yes": true}); code != 0 {
		t.Fatalf("case-only folder rename: %d %s", code, raw)
	}

	// Without Recycle Bin, replacing via `to` succeeds permanently in MCP without using the Recycle Bin.
	fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})
	beforeRB := fb.singleCalls + fb.batchCalls
	for _, tc := range []struct {
		name string
		args map[string]interface{}
	}{
		{"copy", map[string]interface{}{"sources": []string{"a.txt"}, "to": "b.txt", "replace": true}},
		{"move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "b.txt", "replace": true, "yes": true}},
	} {
		_, raw, code := mcpTestRun(t, tc.name, tc.args)
		if body, _ := os.ReadFile(filepath.Join(work, "b.txt")); code != 0 || string(body) != "alpha" {
			t.Errorf("%s to without Recycle Bin: code=%d body=%q raw=%s", tc.name, code, body, raw)
		}
	}
	if got := (fb.singleCalls + fb.batchCalls) - beforeRB; got != 0 {
		t.Errorf("copy/move to used Recycle Bin %d time(s)", got)
	}

	// Ambiguous or invalid shapes are refused before invoking the CLI.
	badCases := []struct {
		label string
		args  map[string]interface{}
	}{
		{"neither target", map[string]interface{}{"sources": []string{"a.txt"}}},
		{"both targets", map[string]interface{}{"sources": []string{"a.txt"}, "destination": "d", "to": "b.txt"}},
		{"multiple sources with to", map[string]interface{}{"sources": []string{"a.txt", "a2.txt"}, "to": "out.txt"}},
		{"wildcard source with to", map[string]interface{}{"sources": []string{"*.txt"}, "to": "out.txt"}},
		{"trailing backslash on to", map[string]interface{}{"sources": []string{"a.txt"}, "to": `sub\`}},
		{"trailing slash on to", map[string]interface{}{"sources": []string{"a.txt"}, "to": "sub/"}},
		{"drive root as to", map[string]interface{}{"sources": []string{"a.txt"}, "to": `C:`}},
	}
	for _, name := range []string{"copy", "move"} {
		for _, bc := range badCases {
			if line, err := mcpTestLine(t, name, bc.args); err == nil {
				t.Errorf("%s (%s) was not refused: %q", name, bc.label, line)
			}
		}
	}
}

// FILEDO-1494: same-volume single-source move with `to` (no replace, no dry-run)
// passes --exact so a target appearing after the pre-check refuses atomically.
func TestMcpMoveToUsesExact(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	t.Chdir(work)
	if err := os.WriteFile(filepath.Join(work, "a.txt"), []byte("alpha"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "existing.txt"), []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(work, "dirA"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "dirA", "f1.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}

	lineCases := []struct {
		label     string
		tool      string
		args      map[string]interface{}
		wantExact bool
	}{
		{"move to default", "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt"}, true},
		{"move to replace false", "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt", "replace": false}, true},
		{"move to dry-run false", "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt", "dry-run": false}, true},
		{"move to yes true", "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt", "yes": true}, true},
		{"move to replace true", "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt", "replace": true}, false},
		{"move to dry-run true", "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt", "dry-run": true}, false},
		{"copy to", "copy", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt"}, false},
		{"move destination", "move", map[string]interface{}{"sources": []string{"a.txt"}, "destination": "outDir"}, false},
	}
	for _, tc := range lineCases {
		line, err := mcpTestLine(t, tc.tool, tc.args)
		if err != nil {
			t.Fatalf("%s: unexpected error: %v", tc.label, err)
		}
		if got := slices.Contains(line, "--exact"); got != tc.wantExact {
			t.Errorf("%s: --exact=%v in %q, want %v", tc.label, got, line, tc.wantExact)
		}
	}

	// Malformed replace value must still be rejected before returning a command line.
	if line, err := mcpTestLine(t, "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt", "replace": "yes"}); err == nil {
		t.Errorf("invalid replace was accepted: %q", line)
	}

	// Cross-volume move with `to` must not pass --exact.
	func() {
		saved := sameVolumePath
		sameVolumePath = func(a, b string) bool { return false }
		defer func() { sameVolumePath = saved }()
		line, err := mcpTestLine(t, "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "out.txt"})
		if err != nil {
			t.Fatalf("cross-volume move to: unexpected error: %v", err)
		}
		if slices.Contains(line, "--exact") {
			t.Errorf("cross-volume move to passed --exact: %q", line)
		}
	}()

	// Dry-run onto an existing file keeps the conflict preview (exit 0).
	ans, raw, code := mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "existing.txt", "dry-run": true})
	if code != 0 || ans.Data["conflicts"] != float64(1) {
		t.Fatalf("move to existing dry-run: code=%d raw=%s", code, raw)
	}

	// Real move onto an existing file without replace refuses with conflict.
	ans, raw, code = mcpTestRun(t, "move", map[string]interface{}{"sources": []string{"a.txt"}, "to": "existing.txt", "yes": true})
	if code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("move to existing file: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "a.txt")); string(body) != "alpha" {
		t.Fatalf("a.txt changed: %q", body)
	}
	if body, _ := os.ReadFile(filepath.Join(work, "existing.txt")); string(body) != "keep" {
		t.Fatalf("existing.txt changed: %q", body)
	}

	// A folder created at `to` after the MCP pre-check refuses atomically with conflict.
	line, err := mcpTestLine(t, "move", map[string]interface{}{"sources": []string{"dirA"}, "to": "raced", "yes": true})
	if err != nil || !slices.Contains(line, "--exact") {
		t.Fatalf("expected --exact line for raced folder move, got %q err=%v", line, err)
	}
	raced := filepath.Join(work, "raced")
	if err := os.Mkdir(raced, 0o755); err != nil {
		t.Fatal(err)
	}
	ans, raw, code = runJSONDispatch(t, append([]string{"--json"}, line...)...)
	if code != 10 || ans.Reason != reasonConflict {
		t.Fatalf("move to raced folder: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if _, err := os.Stat(filepath.Join(work, "dirA", "f1.txt")); err != nil {
		t.Fatalf("dirA\\f1.txt missing after refused move: %v", err)
	}
	if entries, err := os.ReadDir(raced); err != nil || len(entries) != 0 {
		t.Fatalf("raced folder was modified: %v %v", entries, err)
	}
}

func TestMcpDeleteAndReplaceKeepTheirGuards(t *testing.T) {
	work, fb := setupUndoTestEnv(t)
	t.Chdir(work)
	write := func(name, body string) string {
		p := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}

	// Texts with quotes, line breaks and Cyrillic go in as plain values.
	target := write("text.txt", "a \"b\"\r\nold line\r\n")
	ans, raw, code := mcpTestRun(t, "replace_text", map[string]interface{}{"paths": []string{"text.txt"},
		"pairs": []map[string]interface{}{{"old": "a \"b\"\r\nold line", "new": "Привет \"мир\"\r\n--permanent"}}})
	if got, _ := os.ReadFile(target); code != 0 || ans.Status != "done" || string(got) != "Привет \"мир\"\r\n--permanent\r\n" {
		t.Fatalf("replace: %q %s", got, raw)
	}

	// A file named like a flag is a file.
	named := write("--permanent", "x")
	ans, raw, code = mcpTestRun(t, "delete", map[string]interface{}{"paths": []string{"--permanent"}})
	if code != 10 || ans.Reason != "needs-confirmation" {
		t.Fatalf("delete without yes: %d %s", code, raw)
	}
	if _, err := os.Stat(named); err != nil {
		t.Fatal(err)
	}
	if _, raw, code = mcpTestRun(t, "delete", map[string]interface{}{"paths": []string{"--permanent"}, "yes": true}); code != 0 {
		t.Fatalf("delete: %s", raw)
	}
	if fb.singleCalls+fb.batchCalls != 0 {
		t.Fatalf("MCP delete unexpectedly used the Recycle Bin (single=%d batch=%d)", fb.singleCalls, fb.batchCalls)
	}

	// Without a Recycle Bin, MCP delete, replace_text, and replacing copy/move still succeed permanently.
	kept := write("keep.txt", "old")
	source := write(`in\keep.txt`, "new")
	repFile := write("rep.txt", "hello")
	fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})
	for _, tc := range []struct {
		name      string
		arguments map[string]interface{}
	}{
		{"copy", map[string]interface{}{"sources": []string{`in\keep.txt`}, "destination": work, "replace": true}},
		{"move", map[string]interface{}{"sources": []string{`in\keep.txt`}, "destination": work, "replace": true, "yes": true}},
		{"replace_text", map[string]interface{}{"paths": []string{repFile}, "pairs": []map[string]interface{}{{"old": "hello", "new": "world"}}}},
		{"delete", map[string]interface{}{"paths": []string{"keep.txt"}, "yes": true}},
	} {
		_, raw, code := mcpTestRun(t, tc.name, tc.arguments)
		if code != 0 {
			t.Errorf("%s without a Recycle Bin: code %d: %s", tc.name, code, raw)
		}
	}
	if _, err := os.Stat(kept); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("keep.txt should have been deleted permanently: %v", err)
	}
	if _, err := os.Stat(source); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("source should have been moved: %v", err)
	}
	if got, _ := os.ReadFile(repFile); string(got) != "world" {
		t.Errorf("rep.txt got %q, want %q", got, "world")
	}
	if fb.singleCalls+fb.batchCalls != 0 {
		t.Fatalf("MCP calls unexpectedly used the Recycle Bin (single=%d batch=%d)", fb.singleCalls, fb.batchCalls)
	}
}

// The answer of a function is the answer of the same command with --json.
func TestMcpAnswersAreTheCommandsOwn(t *testing.T) {
	dir := sizesTree(t)
	tree := filepath.Join(dir, "tree")
	other := filepath.Join(dir, "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(tree, "top.bin")
	pairs := filepath.Join(dir, "pairs.json")
	text := filepath.Join(dir, "t.txt")
	if err := os.WriteFile(text, []byte("one\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	lines := filepath.Join(dir, "lines.txt")
	if err := os.WriteFile(lines, []byte("first\nпривет \"мир\"\nthird\nfourth\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	archive := filepath.Join(dir, "a.zip")
	writeZipEntries(t, archive, map[string][]byte{"in/привет.txt": []byte("inside\n"), "b.bin": {0, 1, 2}})
	missing := filepath.Join(dir, "missing.txt")
	if err := os.WriteFile(pairs, []byte(`{"pairs":[{"old":"one","new":"two"}]}`), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		arguments map[string]interface{}
		command   []string
	}{
		{"sizes", map[string]interface{}{"path": tree, "depth": 2, "limit": 1}, []string{"sizes", tree, "--depth", "2", "--limit", "1"}},
		{"list", map[string]interface{}{"path": tree, "name": []string{"*.bin"}, "sort": "size"}, []string{"list", tree, "--name", "*.bin", "--sort", "size"}},
		{"list", map[string]interface{}{"paths": []string{tree, other}, "sort": "size"}, []string{"list", tree, other, "--sort", "size"}},
		{"checksum", map[string]interface{}{"path": file, "algo": "md5"}, []string{"hash", file, "--algo", "md5"}},
		{"compare", map[string]interface{}{"source": tree, "destination": other, "strict": true}, []string{"compare", tree, other, "--strict"}},
		{"find_text", map[string]interface{}{"paths": []string{tree, lines}, "pattern": []string{"привет \"мир\"", "THIRD"}, "ignore-case": true, "context": 1},
			[]string{"find-text", tree, lines, "--pattern", "привет \"мир\"", "--pattern", "THIRD", "--ignore-case", "--context", "1"}},
		{"find_text", map[string]interface{}{"paths": []string{lines}, "pattern": []string{"absent"}}, []string{"find-text", lines, "--pattern", "absent"}},
		{"read_text", map[string]interface{}{"files": []map[string]string{{"path": lines, "lines": "1,3-"}, {"path": text}}},
			[]string{"read-text", lines, "--lines", "1,3-", text, "--only", "text"}},
		{"read_text", map[string]interface{}{"files": []map[string]string{{"path": missing}, {"path": lines, "lines": "2"}}},
			[]string{"read-text", missing, lines, "--lines", "2", "--only", "text"}},
		{"read_archive", map[string]interface{}{"path": archive, "entry": "in/привет.txt"},
			[]string{"archive", "extract", archive, "--entry", "in/привет.txt", "--text"}},
		{"read_archive", map[string]interface{}{"path": archive, "entry": []string{"b.bin"}, "base64": true},
			[]string{"archive", "extract", archive, "--entry", "b.bin", "--base64"}},
		{"read_archive", map[string]interface{}{"path": archive, "entry": []string{"in/привет.txt", "gone", "b.bin"}},
			[]string{"archive", "extract", archive, "--entry", "in/привет.txt", "--entry", "gone", "--entry", "b.bin", "--text"}},
		{"replace_text", map[string]interface{}{"paths": []string{text}, "pairs": []map[string]string{{"old": "one", "new": "two"}}, "dry-run": true},
			[]string{"replace-text", text, "--pairs", pairs, "--dry-run", "--no-undo"}},
		{"copy", map[string]interface{}{"sources": []string{file}, "destination": other, "dry-run": true}, []string{"copy", file, other, "--dry-run", "--permanent"}},
		{"copy", map[string]interface{}{"sources": []string{file}, "to": filepath.Join(dir, "renamed.bin"), "dry-run": true}, []string{"copy", file, filepath.Join(dir, "renamed.bin"), "--dry-run", "--permanent"}},
		{"move", map[string]interface{}{"sources": []string{file}, "destination": other, "dry-run": true}, []string{"move", file, other, "--dry-run", "--permanent"}},
		{"move", map[string]interface{}{"sources": []string{file}, "to": filepath.Join(dir, "moved.bin"), "dry-run": true}, []string{"move", file, filepath.Join(dir, "moved.bin"), "--dry-run", "--permanent"}},
		{"delete", map[string]interface{}{"paths": []string{file}}, []string{"delete", file, "--permanent"}},
		{"undo", map[string]interface{}{}, []string{"undo"}},
		{"wait", map[string]interface{}{"path": file, "exists": true, "timeout": "2s"}, []string{"wait", file, "--exists", "--timeout", "2s"}},
		{"file_info", map[string]interface{}{"path": file, "hash": "sha1"}, []string{file, "info", "--hash", "sha1"}},
		{"processes", map[string]interface{}{"name": "no-such-program.exe"}, []string{"query", "processes", "--name", "no-such-program.exe"}},
		{"processes", map[string]interface{}{"name": []string{"no-such-program.exe", "nor-this"}, "pid": []int{4, 8}},
			[]string{"query", "processes", "--name", "no-such-program.exe", "--name", "nor-this", "--pid", "4", "--pid", "8"}},
		{"processes", map[string]interface{}{"name": "no-such-program.exe", "pid": 4}, []string{"query", "processes", "--name", "no-such-program.exe", "--pid", "4"}},
		{"past", map[string]interface{}{"topic": "processes", "last": "30m", "limit": 10}, []string{"query", "past", "processes", "--last", "30m", "--limit", "10"}},
		{"exists", map[string]interface{}{"paths": []string{missing, file, tree}}, []string{"exists", missing, file, tree}},
		{"exists", map[string]interface{}{"paths": []string{file, missing}, "resolve": true}, []string{"exists", file, missing, "--resolve"}},
		{"exists", map[string]interface{}{"paths": []string{filepath.Join(dir, "a<b>c")}}, []string{"exists", filepath.Join(dir, "a<b>c")}},
	}
	// Only times, run numbers and temporary paths may differ.
	var clean func(v interface{}) interface{}
	clean = func(v interface{}) interface{} {
		switch x := v.(type) {
		case map[string]interface{}:
			for k, e := range x {
				if strings.HasSuffix(k, "Ms") || strings.HasSuffix(k, "At") || strings.HasSuffix(k, "Seconds") ||
					strings.HasSuffix(k, "PerSec") || k == "runId" || k == "otherSessionHint" || k == "otherSessions" {
					delete(x, k)
					continue
				}
				x[k] = clean(e)
			}
		case []interface{}:
			for i := range x {
				x[i] = clean(x[i])
			}
		case string:
			if strings.Contains(x, "pairs") && strings.HasSuffix(x, ".json") {
				return "pairs"
			}
		}
		return v
	}
	server := startMcp(t, dir)
	for i, c := range cases {
		cli := exec.Command(filedoExe, append(c.command, "--json", "nohist")...)
		cli.Dir = dir
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+dir)
		out, _ := cli.Output()
		var want map[string]interface{}
		if err := json.Unmarshal(out, &want); err != nil {
			t.Fatalf("%s: command answer %q: %v", c.name, out, err)
		}
		params, err := json.Marshal(map[string]interface{}{"name": c.name, "arguments": c.arguments,
			"_meta": map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}}})
		if err != nil {
			t.Fatal(err)
		}
		id, _ := json.Marshal(i + 1)
		r := server.result(`{"jsonrpc":"2.0","id":` + string(id) + `,"method":"tools/call","params":` + string(params) + `}`)
		got, ok := r["structuredContent"].(map[string]interface{})
		if !ok {
			t.Errorf("%s: %v", c.name, r)
			continue
		}
		if c.name == "processes" { // how many programs run changes between the two answers
			for _, doc := range []map[string]interface{}{got, want} {
				if numbers, ok := doc["numbers"].(map[string]interface{}); ok && numbers["total"] != nil {
					numbers["total"] = "live"
				}
			}
		}
		if c.name == "sizes" || c.name == "list" { // an installed service or a walk, whichever is there first
			for _, doc := range []map[string]interface{}{got, want} {
				if data, ok := doc["data"].(map[string]interface{}); ok {
					delete(data, "answeredBy")
					delete(data, "index")
				}
				if numbers, ok := doc["numbers"].(map[string]interface{}); ok {
					delete(numbers, "skippedLinks") // only a walk counts them
				}
			}
		}
		if c.name == "past" { // the journal it reads grows between the two answers
			for _, doc := range []map[string]interface{}{got, want} {
				for _, live := range []string{"data", "numbers", "items", "moreItems"} {
					delete(doc, live)
				}
			}
		}
		if !reflect.DeepEqual(clean(got), clean(want)) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, want)
		}
	}
	if code := server.errorCode(`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":{"name":"delete","arguments":{"paths":["a"],"permanent":true},` + mcpTestMeta + `}}`); code != mcpInvalidParams {
		t.Errorf("unknown parameter: code %d", code)
	}
}

// FILEDO-1561: forgiving aliases, stringified JSON arrays, and existing-folder `to`
// normalize before strict validation without weakening conflicts or safety guards.
func TestMcpForgivingAliasesAndNormalization(t *testing.T) {
	work, _ := setupUndoTestEnv(t)
	t.Chdir(work)
	write := func(name, body string) string {
		p := filepath.Join(work, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	abs := func(name string) string { return filepath.Join(work, name) }
	write("a.txt", "alpha")
	write("b.txt", "bravo")
	write(`dirA\f1.txt`, "inside")
	if err := os.MkdirAll(abs("dirCopy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(abs("dirMoved"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(`dirCopy\dup.txt`, "keep")
	write("dup.txt", "new")

	mustLine := func(tool string, args map[string]interface{}) []string {
		t.Helper()
		line, err := mcpTestLine(t, tool, args)
		if err != nil {
			t.Fatalf("%s(%v): unexpected error: %v", tool, args, err)
		}
		return line
	}
	normLine := func(line []string) []string {
		out := slices.Clone(line)
		for i, w := range out {
			if strings.HasPrefix(w, "--pairs=") && strings.HasSuffix(w, ".json") {
				out[i] = "--pairs=<tmp>"
			}
		}
		return out
	}
	sameLine := func(label, tool string, gotArgs, wantArgs map[string]interface{}) {
		t.Helper()
		got := normLine(mustLine(tool, gotArgs))
		want := normLine(mustLine(tool, wantArgs))
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%s: got %q, want %q", label, got, want)
		}
	}

	// 1. copy / move `source` alias (string, array, stringified array).
	for _, tool := range []string{"copy", "move"} {
		wantOne := map[string]interface{}{"sources": []string{"a.txt"}, "destination": "dirCopy"}
		sameLine(tool+" source string", tool, map[string]interface{}{"source": "a.txt", "destination": "dirCopy"}, wantOne)
		sameLine(tool+" source array", tool, map[string]interface{}{"source": []string{"a.txt"}, "destination": "dirCopy"}, wantOne)
		sameLine(tool+" source stringified", tool, map[string]interface{}{"source": `["a.txt","b.txt"]`, "destination": "dirCopy"},
			map[string]interface{}{"sources": []string{"a.txt", "b.txt"}, "destination": "dirCopy"})
	}

	// 2. list path / paths shapes and stringified arrays.
	sameLine("list path string", "list", map[string]interface{}{"path": "dirA"}, map[string]interface{}{"path": "dirA"})
	sameLine("list path array", "list", map[string]interface{}{"path": []string{"dirA", "dirCopy"}}, map[string]interface{}{"paths": []string{"dirA", "dirCopy"}})
	sameLine("list path stringified", "list", map[string]interface{}{"path": `["dirA"]`}, map[string]interface{}{"paths": []string{"dirA"}})
	sameLine("list paths string", "list", map[string]interface{}{"paths": "dirA"}, map[string]interface{}{"paths": []string{"dirA"}})
	sameLine("list paths stringified", "list", map[string]interface{}{"paths": `["dirA","dirCopy"]`}, map[string]interface{}{"paths": []string{"dirA", "dirCopy"}})
	for _, bad := range []map[string]interface{}{{"path": "[]"}, {"paths": "[]"}} {
		if line, err := mcpTestLine(t, "list", bad); err == nil {
			t.Errorf("list(%v) should refuse empty array, got %q", bad, line)
		}
	}

	// 3. delete, find_text, replace_text, exists path <-> paths.
	pairs := []map[string]string{{"old": "a", "new": "b"}}
	for _, tc := range []struct {
		tool  string
		extra map[string]interface{}
	}{
		{"delete", nil},
		{"exists", nil},
		{"find_text", map[string]interface{}{"pattern": []string{"x"}}},
		{"replace_text", map[string]interface{}{"pairs": pairs}},
	} {
		merge := func(k string, v interface{}) map[string]interface{} {
			m := map[string]interface{}{k: v}
			for ek, ev := range tc.extra {
				m[ek] = ev
			}
			return m
		}
		wantOne := merge("paths", []string{"a.txt"})
		wantTwo := merge("paths", []string{"a.txt", "b.txt"})
		sameLine(tc.tool+" path string", tc.tool, merge("path", "a.txt"), wantOne)
		sameLine(tc.tool+" path array", tc.tool, merge("path", []string{"a.txt", "b.txt"}), wantTwo)
		sameLine(tc.tool+" path stringified", tc.tool, merge("path", `["a.txt","b.txt"]`), wantTwo)
		sameLine(tc.tool+" paths string", tc.tool, merge("paths", "a.txt"), wantOne)
		sameLine(tc.tool+" paths stringified", tc.tool, merge("paths", `["a.txt","b.txt"]`), wantTwo)
	}

	// 4. read_text file / path / paths / files normalization.
	wantRT1 := map[string]interface{}{"files": []map[string]string{{"path": "a.txt"}}}
	wantRT2 := map[string]interface{}{"files": []map[string]string{{"path": "a.txt"}, {"path": "b.txt"}}}
	wantRTObj := map[string]interface{}{"files": []map[string]string{{"path": "a.txt", "lines": "1-3"}}}
	for _, key := range []string{"file", "path", "paths", "files"} {
		sameLine("read_text "+key+" string", "read_text", map[string]interface{}{key: "a.txt"}, wantRT1)
		sameLine("read_text "+key+" []string", "read_text", map[string]interface{}{key: []string{"a.txt", "b.txt"}}, wantRT2)
		sameLine("read_text "+key+" stringified []string", "read_text", map[string]interface{}{key: `["a.txt","b.txt"]`}, wantRT2)
		sameLine("read_text "+key+" object", "read_text", map[string]interface{}{key: map[string]string{"path": "a.txt", "lines": "1-3"}}, wantRTObj)
		sameLine("read_text "+key+" stringified []object", "read_text", map[string]interface{}{key: `[{"path":"a.txt","lines":"1-3"}]`}, wantRTObj)
	}
	// Numeric-looking bracketed name stays a literal filename, not an array unwrap.
	if got := mustLine("read_text", map[string]interface{}{"file": "[1,2]"}); !reflect.DeepEqual(got, []string{"read-text", abs("[1,2]"), "--only=text", "nohist"}) {
		t.Errorf("read_text numeric bracket filename: got %q", got)
	}
	// Refused shapes and raw devices via aliases.
	for _, bad := range []map[string]interface{}{
		{"files": []string{}},
		{"file": "[]"},
		{"file": map[string]string{"path": "a.txt", "bad": "x"}},
		{"files": map[string]string{"path": "a.txt", "bad": "x"}},
		{"file": `\\.\PhysicalDrive0`},
		{"path": "NUL"},
	} {
		if line, err := mcpTestLine(t, "read_text", bad); err == nil {
			t.Errorf("read_text(%v) should be refused, got %q", bad, line)
		}
	}

	// 5. find_text pattern single string, stringified array, and literal bracketed element.
	sameLine("find_text pattern string", "find_text",
		map[string]interface{}{"path": "a.txt", "pattern": "hello"},
		map[string]interface{}{"paths": []string{"a.txt"}, "pattern": []string{"hello"}})
	sameLine("find_text pattern stringified", "find_text",
		map[string]interface{}{"path": "a.txt", "pattern": `["a","b"]`},
		map[string]interface{}{"paths": []string{"a.txt"}, "pattern": []string{"a", "b"}})
	if got := mustLine("find_text", map[string]interface{}{"paths": []string{"a.txt"}, "pattern": []string{`["foo"]`}}); !slices.Contains(got, `--pattern=["foo"]`) {
		t.Errorf("find_text literal bracketed pattern lost: %q", got)
	}

	// 6. Other string[] parameters unwrap stringified JSON arrays.
	sameLine("list name stringified", "list",
		map[string]interface{}{"path": "dirA", "name": `["*.go","*.vb"]`},
		map[string]interface{}{"path": "dirA", "name": []string{"*.go", "*.vb"}})
	sameLine("wait contains stringified", "wait",
		map[string]interface{}{"path": "a.txt", "contains": `["ready"]`, "timeout": "1s"},
		map[string]interface{}{"path": "a.txt", "contains": []string{"ready"}, "timeout": "1s"})
	sameLine("processes name stringified", "processes",
		map[string]interface{}{"name": `["foo.exe"]`},
		map[string]interface{}{"name": []string{"foo.exe"}})

	// 7. Explicit null sibling does not trigger conflict.
	sameLine("copy null sources ignored", "copy",
		map[string]interface{}{"source": "a.txt", "sources": nil, "destination": "dirCopy"},
		map[string]interface{}{"sources": []string{"a.txt"}, "destination": "dirCopy"})

	// 8. Conflicting alias and exclusive pairs fail in arguments().
	tools := mcpTestTools(t)
	conflicts := []struct {
		tool string
		raw  string
	}{
		{"copy", `{"source":"a.txt","sources":["b.txt"],"destination":"dirCopy"}`},
		{"move", `{"source":"a.txt","sources":["b.txt"],"destination":"dirCopy"}`},
		{"copy", `{"sources":["a.txt"],"destination":"dirCopy","to":"out.txt"}`},
		{"move", `{"sources":["a.txt"],"destination":"dirCopy","to":"out.txt"}`},
		{"list", `{"path":"dirA","paths":["dirCopy"]}`},
		{"delete", `{"path":"a.txt","paths":["b.txt"]}`},
		{"find_text", `{"path":"a.txt","paths":["b.txt"],"pattern":"x"}`},
		{"replace_text", `{"path":"a.txt","paths":["b.txt"],"pairs":[{"old":"a","new":"b"}]}`},
		{"exists", `{"path":"a.txt","paths":["b.txt"]}`},
		{"read_text", `{"file":"a.txt","files":["b.txt"]}`},
		{"read_text", `{"path":"a.txt","paths":["b.txt"]}`},
		{"read_text", `{"path":"a.txt","files":["b.txt"]}`},
		{"read_text", `{"file":"a.txt","path":"b.txt"}`},
	}
	for _, tc := range conflicts {
		if got, err := tools[tc.tool].arguments(json.RawMessage(tc.raw)); err == nil || !strings.Contains(err.Error(), "conflicting") {
			t.Errorf("%s %s: got %v err=%v, want conflict error", tc.tool, tc.raw, got, err)
		}
	}

	// 9. Unknown keys still fail with errMcpUnknownArgument.
	unknowns := []struct {
		tool string
		raw  string
	}{
		{"delete", `{"paths":["a.txt"],"permanent":true}`},
		{"copy", `{"sources":["a.txt"],"dest":"dirCopy"}`},
		{"list", `{"path":"dirA","foo":"bar"}`},
		{"sizes", `{"paths":["dirA"]}`},
	}
	for _, tc := range unknowns {
		if _, err := tools[tc.tool].arguments(json.RawMessage(tc.raw)); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("%s %s: err=%v, want errMcpUnknownArgument", tc.tool, tc.raw, err)
		}
	}

	// 10. copy/move `to` pointing to an existing folder routes into it without --exact.
	ans, raw, code := mcpTestRun(t, "copy", map[string]interface{}{"source": "a.txt", "to": "dirCopy", "dry-run": true})
	if code != 0 {
		t.Fatalf("copy to existing folder dry-run: %d %s", code, raw)
	}
	preview := ans.Data["preview"].([]interface{})
	if dst := preview[0].(map[string]interface{})["destination"].(string); !strings.EqualFold(dst, abs(`dirCopy\a.txt`)) {
		t.Errorf("copy to existing folder preview destination = %q, want %q", dst, abs(`dirCopy\a.txt`))
	}
	// Real copy into existing folder via `source` + `to`.
	if _, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"source": "a.txt", "to": "dirCopy"}); code != 0 {
		t.Fatalf("copy to existing folder: %d %s", code, raw)
	}
	if _, err := os.Stat(abs(`dirCopy\a.txt`)); err != nil {
		t.Fatalf("copied file missing inside dirCopy: %v", err)
	}
	// Overwrite guard intact: copy without replace onto existing file inside dirCopy keeps the target untouched.
	if ans, raw, code = mcpTestRun(t, "copy", map[string]interface{}{"source": "dup.txt", "to": "dirCopy"}); code != 2 || ans.Reason != "incomplete" || ans.Numbers["keptFiles"] != float64(1) {
		t.Errorf("copy without replace into existing folder: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if body, _ := os.ReadFile(abs(`dirCopy\dup.txt`)); string(body) != "keep" {
		t.Errorf("copy without replace modified dirCopy\\dup.txt: %q", body)
	}
	// move without yes still refuses needs-confirmation.
	t.Setenv("FILEDO_AUTO_CONFIRM", "")
	if ans, raw, code = mcpTestRun(t, "move", map[string]interface{}{"source": "b.txt", "to": "dirCopy"}); code != 10 || ans.Reason != "needs-confirmation" {
		t.Errorf("move to existing folder without yes: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	// Real move with yes moves into dirCopy without --exact.
	mvLine := mustLine("move", map[string]interface{}{"source": "b.txt", "to": "dirCopy", "yes": true})
	if slices.Contains(mvLine, "--exact") {
		t.Errorf("move to existing folder must not pass --exact: %q", mvLine)
	}
	if _, raw, code = mcpTestRun(t, "move", map[string]interface{}{"source": "b.txt", "to": "dirCopy", "yes": true}); code != 0 {
		t.Fatalf("move to existing folder: %d %s", code, raw)
	}
	if _, err := os.Stat(abs(`dirCopy\b.txt`)); err != nil {
		t.Fatalf("moved file missing inside dirCopy: %v", err)
	}
	// Single folder copy and multiple sources into existing folder via `to`.
	if got := mustLine("copy", map[string]interface{}{"sources": []string{"dirA"}, "to": "dirCopy"}); !reflect.DeepEqual(got, []string{"copy", abs("dirA"), abs(`dirCopy\dirA`), "--permanent"}) {
		t.Errorf("copy folder to existing folder: got %q", got)
	}
	if got := mustLine("copy", map[string]interface{}{"sources": []string{"a.txt", "dup.txt"}, "to": "dirCopy"}); !reflect.DeepEqual(got, []string{"copy", abs("a.txt"), abs("dup.txt"), abs("dirCopy"), "--permanent"}) {
		t.Errorf("copy multiple sources to existing folder: got %q", got)
	}
	// Case-only folder rename via move `to` still uses exact target and --exact (does not nest).
	caseLine := mustLine("move", map[string]interface{}{"source": "dirMoved", "to": "DIRMOVED", "yes": true})
	if !slices.Contains(caseLine, "--exact") || !strings.EqualFold(caseLine[2], abs("DIRMOVED")) {
		t.Errorf("case-only folder rename: got %q", caseLine)
	}
	// Drive roots remain refused even though os.Stat reports IsDir()==true.
	for _, root := range []string{"C:", `C:\`} {
		if line, err := mcpTestLine(t, "copy", map[string]interface{}{"sources": []string{"a.txt"}, "to": root}); err == nil {
			t.Errorf("copy to drive root %q should fail, got %q", root, line)
		}
	}
	// delete via `path` alias without yes still requires confirmation.
	if ans, raw, code = mcpTestRun(t, "delete", map[string]interface{}{"path": "dup.txt"}); code != 10 || ans.Reason != "needs-confirmation" {
		t.Errorf("delete path without yes: code=%d reason=%q raw=%s", code, ans.Reason, raw)
	}
	if _, err := os.Stat(abs("dup.txt")); err != nil {
		t.Fatalf("unconfirmed delete via path alias removed dup.txt: %v", err)
	}
	// delete accepts allow_missing alias and canonical allow-missing.
	if line := mustLine("delete", map[string]interface{}{"paths": []string{"missing.txt"}, "allow_missing": true, "yes": true}); !slices.Contains(line, "--allow-missing") {
		t.Errorf("delete allow_missing did not pass --allow-missing: %q", line)
	}
	if ans, raw, code = mcpTestRun(t, "delete", map[string]interface{}{"paths": []string{"missing.txt"}, "allow_missing": true, "yes": true}); code != 0 {
		t.Errorf("delete allow_missing missing.txt: code=%d raw=%s", code, raw)
	}
}

func TestMcpHostParamSchemaAndValidation(t *testing.T) {
	tools := mcpTestTools(t)
	hostTools := []string{
		"sizes", "list", "checksum", "compare", "find_text", "read_text", "read_archive",
		"replace_text", "write_text", "copy", "move", "copy_batch", "move_batch", "delete", "undo",
		"wait", "file_info", "processes", "past", "exists", "android_log", "android_packages", "power",
		"background_run",
	}
	// devices, agents, session and the grouped functions take no host.
	if want := len(hostTools) + 3 + len(mcpGroupDefs); len(tools) != want {
		t.Fatalf("got %d tools, want %d", len(tools), want)
	}
	for _, d := range mcpGroupDefs {
		if _, has := tools[d.name].inputSchema["properties"].(map[string]interface{})["host"]; has {
			t.Errorf("%s must not expose host", d.name)
		}
	}
	devTool, ok := tools["devices"]
	if !ok {
		t.Fatalf("missing tool devices")
	}
	devProps := devTool.inputSchema["properties"].(map[string]interface{})
	if _, has := devProps["host"]; has {
		t.Errorf("devices must not expose host")
	}
	agentsTool, ok := tools[mcpAgentsToolName]
	if !ok {
		t.Fatalf("missing tool %s", mcpAgentsToolName)
	}
	agentsProps := agentsTool.inputSchema["properties"].(map[string]interface{})
	if _, has := agentsProps["host"]; has {
		t.Errorf("%s must not expose host", mcpAgentsToolName)
	}
	sessTool, ok := tools[mcpSessionToolName]
	if !ok {
		t.Fatalf("missing tool %s", mcpSessionToolName)
	}
	sessProps := sessTool.inputSchema["properties"].(map[string]interface{})
	if _, has := sessProps["host"]; has {
		t.Errorf("%s must not expose host", mcpSessionToolName)
	}
	for _, name := range hostTools {
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("missing tool %s", name)
		}
		props := tool.inputSchema["properties"].(map[string]interface{})
		prop, ok := props["host"].(map[string]interface{})
		if !ok || prop["type"] != "string" {
			t.Errorf("%s: host schema = %#v, want string", name, props["host"])
		}
	}
	crossHostSet := map[string]bool{
		"compare": true, "copy": true, "move": true, "copy_batch": true, "move_batch": true,
	}
	for name, tool := range tools {
		props := tool.inputSchema["properties"].(map[string]interface{})
		for _, key := range []string{"from-host", "to-host"} {
			prop, has := props[key].(map[string]interface{})
			if crossHostSet[name] {
				if !has || prop["type"] != "string" {
					t.Errorf("%s: %s schema = %#v, want string", name, key, props[key])
				}
			} else {
				if has {
					t.Errorf("%s must not expose %s", name, key)
				}
				if _, err := tool.arguments(json.RawMessage(`{"` + key + `":"BoxA"}`)); !errors.Is(err, errMcpUnknownArgument) {
					t.Errorf("%s accepted %s: %v", name, key, err)
				}
			}
		}
	}

	// extractMCPCrossHost leaves absent maps untouched, defaults omitted sides to local,
	// strips valid values, and refuses conflicts and invalid tokens.
	origCross := map[string]json.RawMessage{"source": json.RawMessage(`"a"`)}
	if f, to, out, has, err := extractMCPCrossHost(origCross); err != nil || has || f != "" || to != "" || len(out) != 1 {
		t.Fatalf("absent cross-host: %q %q %v %v %v", f, to, out, has, err)
	}
	if f, to, out, has, err := extractMCPCrossHost(map[string]json.RawMessage{
		"from-host": json.RawMessage(`"  BoxA  "`),
		"source":    json.RawMessage(`"D:\\a"`),
	}); err != nil || !has || f != "BoxA" || to != "local" || out["from-host"] != nil || string(out["source"]) != `"D:\\a"` {
		t.Fatalf("from-only cross-host: %q %q %v %v %v", f, to, out, has, err)
	}
	if f, to, out, has, err := extractMCPCrossHost(map[string]json.RawMessage{
		"to-host": json.RawMessage(`"BoxB"`),
		"sources": json.RawMessage(`["D:\\a"]`),
	}); err != nil || !has || f != "local" || to != "BoxB" || out["to-host"] != nil {
		t.Fatalf("to-only cross-host: %q %q %v %v %v", f, to, out, has, err)
	}
	for _, bad := range []map[string]json.RawMessage{
		{"host": json.RawMessage(`"BoxA"`), "from-host": json.RawMessage(`"BoxB"`)},
		{"host": json.RawMessage(`"BoxA"`), "to-host": json.RawMessage(`"BoxB"`)},
		{"from-host": json.RawMessage(`""`)},
		{"to-host": json.RawMessage(`"   "`)},
		{"from-host": json.RawMessage(`123`)},
		{"to-host": json.RawMessage(`"bad\nname"`)},
		{"from-host": json.RawMessage(`"p:secret123"`)},
	} {
		if _, _, _, _, err := extractMCPCrossHost(bad); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("bad cross-host %v: err = %v, want errMcpUnknownArgument", bad, err)
		}
	}

	// extractMCPHost leaves absent maps untouched and trims/strips valid values.
	orig := map[string]json.RawMessage{"path": json.RawMessage(`"a"`)}
	if h, out, has, err := extractMCPHost(orig); err != nil || has || h != "" || len(out) != 1 {
		t.Fatalf("absent host: %q %v %v %v", h, out, has, err)
	}
	withHost := map[string]json.RawMessage{"path": json.RawMessage(`"D:\\work"`), "host": json.RawMessage(`"  BoxA  "`)}
	if h, out, has, err := extractMCPHost(withHost); err != nil || !has || h != "BoxA" || out["host"] != nil || string(out["path"]) != `"D:\\work"` || withHost["host"] == nil {
		t.Fatalf("valid host: %q %v %v %v", h, out, has, err)
	}
	for _, bad := range []string{`""`, `"   "`, `123`, `"bad\nname"`, `"p:secret123"`} {
		if _, _, _, err := extractMCPHost(map[string]json.RawMessage{"host": json.RawMessage(bad)}); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("bad host %s: err = %v, want errMcpUnknownArgument", bad, err)
		}
	}

	// Remote validation preserves Windows/UNC/relative paths without filepath.Abs.
	for _, p := range []string{`D:\remote\notes.txt`, `\\srv\share\a`, `relative\file.txt`, `\\?\C:\long\a`, `\\?\UNC\srv\share\a`, `\\?\Volume{0}\a`} {
		if err := mcpCheckRemotePath(p, true); err != nil {
			t.Errorf("mcpCheckRemotePath(%q, true) unexpected error: %v", p, err)
		}
	}
	for _, p := range []string{`\\.\PhysicalDrive0`, `//./PhysicalDrive0`, `\\?\PhysicalDrive0`, `\\.\C:`, `\\?\C:`,
		`\\?\GLOBALROOT\Device\Harddisk0\Partition1`, `\\?\Volume{0}`, "NUL", "nul.txt", `C:\dir\CON`, `C:\dir\COM1:`} {
		if err := mcpCheckRemotePath(p, false); err == nil || !strings.Contains(err.Error(), "device") {
			t.Errorf("mcpCheckRemotePath(%q, false) = %v, want device refusal", p, err)
		}
	}
	for _, p := range []string{`C:\`, "c:", `C:/`} {
		if err := mcpCheckRemotePath(p, true); err == nil || !strings.Contains(err.Error(), "drive") {
			t.Errorf("mcpCheckRemotePath(%q, true) = %v, want drive refusal", p, err)
		}
		if err := mcpCheckRemotePath(p, false); err != nil {
			t.Errorf("mcpCheckRemotePath(%q, false) unexpected error: %v", p, err)
		}
	}

	// Tool-level remote checks refuse missing targets/required fields.
	badRemote := []struct {
		tool string
		args map[string]interface{}
	}{
		{"list", map[string]interface{}{}},
		{"checksum", map[string]interface{}{}},
		{"file_info", map[string]interface{}{}},
		{"read_text", map[string]interface{}{}},
		{"past", map[string]interface{}{}},
		{"find_text", map[string]interface{}{"paths": []string{`D:\x`}}},
		{"read_archive", map[string]interface{}{"path": `D:\a.zip`}},
		{"sizes", map[string]interface{}{"path": `C:\`}},
		{"sizes", map[string]interface{}{"path": `\\.\PhysicalDrive0`}},
	}
	for _, bc := range badRemote {
		raw, _ := json.Marshal(bc.args)
		a, err := tools[bc.tool].arguments(raw)
		if err != nil {
			t.Fatalf("%s %v: arguments() error: %v", bc.tool, bc.args, err)
		}
		if err := tools[bc.tool].validateRemoteArgs(a); err == nil {
			t.Errorf("%s %v: validateRemoteArgs returned nil, want error", bc.tool, bc.args)
		}
	}

	// wait probe vs forward parsing.
	probe, absent, timeout, poll, err := mcpParseRemoteWaitArgs(map[string]json.RawMessage{"timeout": json.RawMessage(`"5s"`)})
	if err != nil || !probe || absent || timeout != 5*time.Second || poll != defaultRemoteWaitPoll {
		t.Errorf("default wait probe: %v %v %v %v %v", probe, absent, timeout, poll, err)
	}
	probe, absent, timeout, poll, err = mcpParseRemoteWaitArgs(map[string]json.RawMessage{
		"timeout": json.RawMessage(`"3s"`), "poll": json.RawMessage(`"50ms"`), "absent": json.RawMessage(`true`),
	})
	if err != nil || !probe || !absent || timeout != 3*time.Second || poll != 50*time.Millisecond {
		t.Errorf("absent wait probe: %v %v %v %v %v", probe, absent, timeout, poll, err)
	}
	for _, args := range []map[string]json.RawMessage{
		{"timeout": json.RawMessage(`"5s"`), "path": json.RawMessage(`"D:\\flag"`)},
		{"timeout": json.RawMessage(`"5s"`), "path": json.RawMessage(`"D:\\flag"`), "absent": json.RawMessage(`true`)},
		{"timeout": json.RawMessage(`"5s"`), "pid": json.RawMessage(`[123]`)},
		{"timeout": json.RawMessage(`"5s"`), "port": json.RawMessage(`"127.0.0.1:8080"`)},
		{"timeout": json.RawMessage(`"5s"`), "exists": json.RawMessage(`true`)},
	} {
		probe, _, _, _, err := mcpParseRemoteWaitArgs(args)
		if err != nil || probe {
			t.Errorf("condition wait %v: probe=%v err=%v, want false, nil", args, probe, err)
		}
	}
	for _, bad := range []map[string]json.RawMessage{
		{},
		{"timeout": json.RawMessage(`"bad"`)},
		{"timeout": json.RawMessage(`"5s"`), "poll": json.RawMessage(`"0s"`)},
		{"timeout": json.RawMessage(`"5s"`), "absent": json.RawMessage(`"yes"`)},
		{"timeout": json.RawMessage(`"5s"`), "exists": json.RawMessage(`"yes"`)},
		{"timeout": json.RawMessage(`"5s"`), "message": json.RawMessage(`true`)},
		{"timeout": json.RawMessage(`"5s"`), "message": json.RawMessage(`"yes"`)},
		{"timeout": json.RawMessage(`"5s"`), "kind": json.RawMessage(`["stop"]`)},
		{"timeout": json.RawMessage(`"5s"`), "agent-id": json.RawMessage(`"a"`)},
		{"timeout": json.RawMessage(`"5s"`), "project": json.RawMessage(`"p"`)},
		{"timeout": json.RawMessage(`"5s"`), "ticket": json.RawMessage(`"T-1"`)},
	} {
		if probe, _, _, _, err := mcpParseRemoteWaitArgs(bad); err == nil || probe {
			t.Errorf("bad wait args %v: probe=%v err=%v, want false, non-nil", bad, probe, err)
		}
	}
	if probe, _, _, _, err := mcpParseRemoteWaitArgs(map[string]json.RawMessage{
		"timeout": json.RawMessage(`"5s"`), "message": json.RawMessage(`false`),
	}); err != nil || !probe {
		t.Errorf("wait message=false: probe=%v err=%v, want true, nil", probe, err)
	}
	for _, androidBad := range []map[string]interface{}{
		{"timeout": "5s", "message": true},
		{"timeout": "5s", "kind": []string{"stop"}},
		{"timeout": "5s", "agent-id": "a"},
		{"timeout": "5s", "project": "p"},
		{"timeout": "5s", "ticket": "T-1"},
	} {
		raw, _ := json.Marshal(androidBad)
		a, err := tools["wait"].arguments(raw)
		if err != nil {
			t.Fatalf("android wait %v: arguments() error: %v", androidBad, err)
		}
		if err := tools["wait"].validateRemoteArgsFor(a, true); err == nil {
			t.Errorf("android wait %v: validateRemoteArgsFor(true) returned nil, want error", androidBad)
		}
	}

	// Valid remote write/undo args pass without local filepath.Abs.
	goodRemoteWrites := []struct {
		tool string
		args map[string]interface{}
	}{
		{"replace_text", map[string]interface{}{"paths": []string{`D:\remote\a.txt`, `relative\*.txt`}, "pairs": []map[string]interface{}{{"old": "a", "new": "b", "expect": "all"}}}},
		{"write_text", map[string]interface{}{"path": `D:\remote\note.txt`, "text": "hello", "mode": "replace", "create-parents": true, "if-changed": true}},
		{"write_text", map[string]interface{}{"path": `D:\remote\note.txt`, "text": "hello", "mode": "replace", "expect-version": "missing"}},
		{"write_text", map[string]interface{}{"writes": []map[string]interface{}{{"path": `D:\remote\dir\`, "kind": "dir"}, {"path": `\\srv\share\f.txt`, "text": "ok", "expect-version": "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"}}}},
		{"write_text", map[string]interface{}{"writes": []map[string]interface{}{{"path": `D:\remote\f.txt`, "text": "ok", "expectVersion": "missing"}}}},
		{"copy", map[string]interface{}{"sources": []string{`D:\a.txt`, `D:\b.txt`}, "destination": `D:\out`}},
		{"copy", map[string]interface{}{"sources": []string{`D:\a.txt`}, "to": `D:\out\b.txt`}},
		{"move", map[string]interface{}{"sources": []string{`relative\a.txt`}, "to": `relative\b.txt`, "yes": true}},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": `D:\a.txt`, "dst": `D:\b.txt`, "expectSha256": "abc"}}}},
		{"move_batch", map[string]interface{}{"items": []map[string]string{{"src": `D:\a.txt`, "dst": `D:\b.txt`}}, "yes": true}},
		{"delete", map[string]interface{}{"paths": []string{`D:\remote\old\*`}, "yes": true, "allow-missing": true, "dry-run": true}},
		{"undo", map[string]interface{}{}},
		{"undo", map[string]interface{}{"limit": 10, "all": true}},
		{"undo", map[string]interface{}{"run-id": 7, "dry-run": true}},
	}
	for _, gc := range goodRemoteWrites {
		raw, _ := json.Marshal(gc.args)
		a, err := tools[gc.tool].arguments(raw)
		if err != nil {
			t.Fatalf("good %s %v: arguments() error: %v", gc.tool, gc.args, err)
		}
		if err := tools[gc.tool].validateRemoteArgs(a); err != nil {
			t.Errorf("good %s %v: validateRemoteArgs error: %v", gc.tool, gc.args, err)
		}
	}

	// Invalid remote write/undo args are refused; unknown nested keys wrap errMcpUnknownArgument.
	badRemoteWrites := []struct {
		tool       string
		args       map[string]interface{}
		wantUnkArg bool
	}{
		{"replace_text", map[string]interface{}{"paths": []string{`D:\a.txt`}}, false},
		{"replace_text", map[string]interface{}{"paths": []string{`\\.\PhysicalDrive0`}, "pairs": []map[string]string{{"old": "a", "new": "b"}}}, false},
		{"replace_text", map[string]interface{}{"paths": []string{`D:\a.txt`}, "pairs": []map[string]string{{"old": "a"}}}, false},
		{"replace_text", map[string]interface{}{"paths": []string{`D:\a.txt`}, "pairs": []map[string]string{{"old": "a", "new": "b", "oldFile": "x"}}}, true},
		{"write_text", map[string]interface{}{"text": "no path"}, false},
		{"write_text", map[string]interface{}{"path": `D:\a.txt`, "writes": []map[string]string{{"path": `D:\b.txt`}}}, false},
		{"write_text", map[string]interface{}{"path": `D:\dir\`}, false},
		{"write_text", map[string]interface{}{"path": `D:\a.txt`, "mode": "bad"}, false},
		{"write_text", map[string]interface{}{"writes": []map[string]string{{"path": `\\.\PhysicalDrive0`}}}, false},
		{"write_text", map[string]interface{}{"writes": []map[string]string{{"path": `D:\a.txt`, "extra": "x"}}}, true},
		{"write_text", map[string]interface{}{"writes": []map[string]string{{"path": `D:\dir\`, "kind": "file"}}}, false},
		{"write_text", map[string]interface{}{"path": `D:\a.txt`, "create-parents": "yes"}, false},
		{"write_text", map[string]interface{}{"path": `D:\a.txt`, "text": "x", "expect-version": 123}, false},
		{"write_text", map[string]interface{}{"writes": []map[string]string{{"path": `D:\b.txt`, "text": "x"}}, "expect-version": "missing"}, false},
		{"write_text", map[string]interface{}{"writes": []map[string]string{{"path": `D:\dir\`, "kind": "dir", "expect-version": "missing"}}}, false},
		{"write_text", map[string]interface{}{"writes": []map[string]interface{}{{"path": `D:\a.txt`, "text": "x", "expect-version": 123}}}, false},
		{"copy", map[string]interface{}{"sources": []string{`D:\a.txt`}}, false},
		{"copy", map[string]interface{}{"sources": []string{`D:\a.txt`, `D:\b.txt`}, "to": `D:\c.txt`}, false},
		{"copy", map[string]interface{}{"sources": []string{`D:\*.txt`}, "to": `D:\c.txt`}, false},
		{"copy", map[string]interface{}{"sources": []string{`D:\a.txt`}, "to": `D:\dir\`}, false},
		{"copy", map[string]interface{}{"sources": []string{`D:\a.txt`}, "to": `C:\`}, false},
		{"move", map[string]interface{}{"sources": []string{`NUL`}, "destination": `D:\out`}, false},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{}}, false},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": `D:\a.txt`}}}, false},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": `D:\a.txt`, "dst": `\\.\C:`}}}, false},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": `D:\a.txt`, "dst": `D:\b.txt`, "bogus": "x"}}}, true},
		{"copy_batch", map[string]interface{}{"items": []map[string]interface{}{{"src": `D:\a.txt`, "dst": `D:\b.txt`, "bad": 1}}}, true},
		{"copy_batch", map[string]interface{}{"items": []map[string]interface{}{{"src": `D:\a.txt`, "dst": `D:\b.txt`, "expectSha256": 123}}}, false},
		{"move_batch", map[string]interface{}{"items": []map[string]string{{"src": "NUL", "dst": `D:\b.txt`}}}, false},
		{"delete", map[string]interface{}{"paths": []string{`\\.\PhysicalDrive0`}}, false},
		{"undo", map[string]interface{}{"run-id": 0}, false},
		{"undo", map[string]interface{}{"run-id": -1}, false},
		{"undo", map[string]interface{}{"run-id": 1.5}, false},
		{"undo", map[string]interface{}{"limit": 0}, false},
		{"undo", map[string]interface{}{"all": "yes"}, false},
		{"undo", map[string]interface{}{"dry-run": "yes"}, false},
	}
	for _, bc := range badRemoteWrites {
		raw, _ := json.Marshal(bc.args)
		a, err := tools[bc.tool].arguments(raw)
		if err != nil {
			t.Fatalf("bad %s %v: arguments() error: %v", bc.tool, bc.args, err)
		}
		err = tools[bc.tool].validateRemoteArgs(a)
		if err == nil {
			t.Errorf("bad %s %v: validateRemoteArgs returned nil, want error", bc.tool, bc.args)
		} else if bc.wantUnkArg && !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("bad %s %v: err=%v, want errMcpUnknownArgument", bc.tool, bc.args, err)
		}
	}
}

func TestMcpValidateRemoteArgsForAndroid(t *testing.T) {
	tools := mcpTestTools(t)
	goodAndroid := []struct {
		tool string
		args map[string]interface{}
	}{
		{"list", map[string]interface{}{"path": "/sdcard/aux"}},
		{"sizes", map[string]interface{}{"path": "/"}},
		{"exists", map[string]interface{}{"paths": []string{"/sdcard/NUL", "run-as:com.example.app/files/a.txt"}}},
		{"file_info", map[string]interface{}{"path": "run-as:com.example.app/shared_prefs"}},
		{"read_text", map[string]interface{}{"files": []map[string]string{{"path": "run-as:com.example.app/files/note.txt"}}}},
		{"checksum", map[string]interface{}{"path": "/sdcard/Download/file.bin"}},
		{"copy", map[string]interface{}{"sources": []string{`C:\temp\a.txt`}, "to": "/sdcard/Download/a.txt"}},
		{"copy", map[string]interface{}{"sources": []string{"run-as:com.example.app/files/a.txt"}, "destination": `C:\out\`}},
		{"copy", map[string]interface{}{"sources": []string{`local:sub\a.txt`}, "to": "/sdcard/aux/a.txt"}},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": `C:\a.txt`, "dst": "/sdcard/aux/b.txt"}}}},
		{"move", map[string]interface{}{"sources": []string{"/sdcard/a.txt"}, "to": "/sdcard/b.txt", "yes": true}},
		{"move_batch", map[string]interface{}{"items": []map[string]string{{"src": "/sdcard/a.txt", "dst": "/sdcard/b.txt"}}, "yes": true}},
		{"delete", map[string]interface{}{"paths": []string{"/sdcard/aux/file.txt"}, "yes": true}},
		{"android_log", map[string]interface{}{"app": "com.example.app", "tag": []string{"Main"}, "level": "W", "limit": 50, "timeout": "2s", "contains": []string{"ready"}, "from-start": true, "all": true, "clear": false}},
		{"android_packages", map[string]interface{}{"name": "example", "third-party": true, "limit": 20}},
		{"android_packages", map[string]interface{}{"install": `C:\temp\app.apk`}},
	}
	for _, tc := range goodAndroid {
		raw, _ := json.Marshal(tc.args)
		a, err := tools[tc.tool].arguments(raw)
		if err != nil {
			t.Fatalf("good android %s %v: arguments() error: %v", tc.tool, tc.args, err)
		}
		if err := tools[tc.tool].validateRemoteArgsFor(a, true); err != nil {
			t.Errorf("good android %s %v: validateRemoteArgsFor(true) error: %v", tc.tool, tc.args, err)
		}
	}

	badAndroid := []struct {
		tool string
		args map[string]interface{}
	}{
		{"copy", map[string]interface{}{"sources": []string{`\\.\PhysicalDrive0`}, "to": "/sdcard/a.bin"}},
		{"copy", map[string]interface{}{"sources": []string{`local:NUL`}, "to": "/sdcard/a.txt"}},
		{"copy", map[string]interface{}{"sources": []string{"/sdcard/a.txt"}, "to": `C:\`}},
		{"copy_batch", map[string]interface{}{"items": []map[string]string{{"src": `\\.\C:`, "dst": "/sdcard/a.bin"}}}},
		{"list", map[string]interface{}{"path": "/sdcard/bad\npath"}},
		{"delete", map[string]interface{}{"paths": []string{""}}},
	}
	for _, tc := range badAndroid {
		raw, _ := json.Marshal(tc.args)
		a, err := tools[tc.tool].arguments(raw)
		if err != nil {
			t.Fatalf("bad android %s %v: arguments() error: %v", tc.tool, tc.args, err)
		}
		if err := tools[tc.tool].validateRemoteArgsFor(a, true); err == nil {
			t.Errorf("bad android %s %v: validateRemoteArgsFor(true) returned nil, want error", tc.tool, tc.args)
		}
	}

	// Windows SSH validation stays unchanged: POSIX-looking Windows reserved name is still rejected.
	raw, _ := json.Marshal(map[string]interface{}{"path": "/sdcard/aux"})
	a, err := tools["list"].arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := tools["list"].validateRemoteArgs(a); err == nil {
		t.Errorf("windows validateRemoteArgs unexpectedly accepted /sdcard/aux")
	}

	// android_packages must never expose uninstall or clear-data.
	for _, banned := range []string{"uninstall", "clear-data", "clear", "downgrade"} {
		if _, err := tools["android_packages"].arguments(json.RawMessage(`{"` + banned + `":true}`)); !errors.Is(err, errMcpUnknownArgument) {
			t.Errorf("android_packages accepted forbidden option %q: %v", banned, err)
		}
	}
}

// FILEDO-1895: generic case-style normalization across every MCP tool and
// nested object items without altering advertised schemas or weakening conflicts.
func TestMcpGenericCaseStyleNormalization(t *testing.T) {
	tools := mcpTestTools(t)

	// 1. Fold collision guard: no tool's properties, aliases, or nested item properties may collide under mcpKeyFold.
	for toolName, tool := range tools {
		props := tool.inputSchema["properties"].(map[string]interface{})
		seen := map[string]string{}
		for prop := range props {
			k := mcpKeyFold(prop)
			if prev, exists := seen[k]; exists {
				t.Errorf("tool %s: properties %q and %q collide under mcpKeyFold (%q)", toolName, prev, prop, k)
			}
			seen[k] = prop
			if itemProps, ok := mcpObjectArrayItemProperties(props[prop]); ok {
				nestedSeen := map[string]string{}
				for np := range itemProps {
					nk := mcpKeyFold(np)
					if prev, exists := nestedSeen[nk]; exists {
						t.Errorf("tool %s.%s: item properties %q and %q collide under mcpKeyFold (%q)", toolName, prop, prev, np, nk)
					}
					nestedSeen[nk] = np
				}
			}
		}
		for alias, canon := range mcpArgAliases[toolName] {
			if _, ok := props[canon]; !ok {
				t.Errorf("tool %s: alias %q targets unknown property %q", toolName, alias, canon)
			}
			k := mcpKeyFold(alias)
			if prev, exists := seen[k]; exists {
				t.Errorf("tool %s: alias %q collides with %q under mcpKeyFold (%q)", toolName, alias, prev, k)
			}
			seen[k] = alias
		}
	}

	// 2. Transcript-observed and cross-tool case-style variants resolve to canonical keys.
	cases := []struct {
		label string
		tool  string
		raw   string
		want  []string // canonical keys expected in returned map
	}{
		{"find_text snake+camel", "find_text",
			`{"paths":["a.txt"],"pattern":"x","max_matches":5,"filesOnly":true,"ignoreCase":true}`,
			[]string{"paths", "pattern", "max-matches", "files-only", "ignore-case"}},
		{"find_text files_only+maxMatches+fileType", "find_text",
			`{"paths":["a.txt"],"pattern":"x","files_only":true,"maxMatches":3,"fileType":"go"}`,
			[]string{"paths", "pattern", "files-only", "max-matches", "type"}},
		{"copy_batch createparents+verifySha256", "copy_batch",
			`{"items":[{"src":"a.txt","dst":"b.txt"}],"createparents":true,"verifySha256":true}`,
			[]string{"items", "create-parents", "verify-sha256"}},
		{"copy_batch create_parents+verify_sha256", "copy_batch",
			`{"items":[{"src":"a.txt","dst":"b.txt"}],"create_parents":true,"verify_sha256":true}`,
			[]string{"items", "create-parents", "verify-sha256"}},
		{"move_batch camelCase+fromHost+toHost", "move_batch",
			`{"items":[{"src":"a.txt","dst":"b.txt"}],"createParents":true,"verifySha256":true,"dryRun":true,"fromHost":"W25","toHost":"HW11"}`,
			[]string{"items", "create-parents", "verify-sha256", "dry-run", "from-host", "to-host"}},
		{"write_text camelCase", "write_text",
			`{"path":"a.txt","text":"hi","createParents":true,"ifChanged":true,"expectVersion":"missing"}`,
			[]string{"path", "text", "create-parents", "if-changed", "expect-version"}},
		{"read_text semantic aliases in camelCase", "read_text",
			`{"file":"a.txt","maxFileBytes":1024,"allowMissing":true,"includeStat":true,"keepEol":true}`,
			[]string{"files", "max-bytes", "if-exists", "include-stat", "keep-eol"}},
		{"read_text fromDirs camelCase", "read_text",
			`{"fromDirs":"dirA","excludeDir":["bin"],"maxFiles":10,"maxLineChars":80}`,
			[]string{"from-dir", "exclude-dir", "max-files", "max-line-chars"}},
		{"list PascalCase and camelCase", "list",
			`{"Path":"dirA","MinSize":"1KB","maxSize":"10MB","excludeHidden":true,"summaryOnly":true}`,
			[]string{"path", "min-size", "max-size", "exclude-hidden", "summary-only"}},
		{"compare byHash", "compare",
			`{"source":"a","destination":"b","byHash":true}`,
			[]string{"source", "destination", "by-hash"}},
		{"undo runId+dryRun", "undo",
			`{"runId":1,"dryRun":true}`,
			[]string{"run-id", "dry-run"}},
		{"wait fromStart+whilePid+listenPid+allowMissing", "wait",
			`{"path":"a.txt","fromStart":true,"whilePid":12,"listenPid":34,"allowMissing":true,"timeout":"1s"}`,
			[]string{"path", "from-start", "while-pid", "listen-pid", "allow-missing", "timeout"}},
		{"android_packages thirdParty", "android_packages",
			`{"thirdParty":true,"host":"adb:em1"}`,
			[]string{"third-party", "host"}},
		{"background_run PascalCase", "background_run",
			`{"ID":1,"Wait":"5s","Result":true}`,
			[]string{"id", "wait", "result"}},
		{"agents camelCase and path alias", "agents",
			`{"action":"send","toAgent":"a1","ttlMinutes":5,"agentId":"s1","senderTicket":"T-1","path":"x.go"}`,
			[]string{"action", "to-agent", "ttl-minutes", "agent-id", "sender-ticket", "paths"}},
		{"agents ask maxRounds camelCase", "agents",
			`{"action":"ask","toAgent":"a1","ticket":"T-1","text":"q","maxRounds":2}`,
			[]string{"action", "to-agent", "ticket", "text", "max-rounds"}},
		{"session slot alias and wait_seconds", "session",
			`{"action":"start","profile":"p","slot":"gpu","wait_seconds":5}`,
			[]string{"action", "profile", "slots", "waitSeconds"}},
		{"session identity camelCase", "session",
			`{"action":"start","profile":"p","agentId":"a1","project":"pr","ticket":"T-1"}`,
			[]string{"action", "profile", "agent-id", "project", "ticket"}},
	}
	for _, tc := range cases {
		got, err := tools[tc.tool].arguments(json.RawMessage(tc.raw))
		if err != nil {
			t.Errorf("%s (%s): unexpected error: %v", tc.label, tc.tool, err)
			continue
		}
		for _, k := range tc.want {
			if _, ok := got[k]; !ok {
				t.Errorf("%s (%s): missing canonical key %q in %v", tc.label, tc.tool, k, slices.Sorted(maps.Keys(got)))
			}
		}
		if len(got) != len(tc.want) {
			t.Errorf("%s (%s): got keys %v, want %v", tc.label, tc.tool, slices.Sorted(maps.Keys(got)), tc.want)
		}
	}

	// 3. Nested object items normalize case styles (copy_batch items, read_text files, replace_text pairs, write_text writes).
	cbArgs, err := tools["copy_batch"].arguments(json.RawMessage(`{"items":[{"Src":"a.txt","Dst":"b.txt","expect_sha256":"abc"}]}`))
	if err != nil {
		t.Fatalf("copy_batch nested expect_sha256: %v", err)
	}
	var cbItems []map[string]string
	if err := json.Unmarshal(cbArgs["items"], &cbItems); err != nil || len(cbItems) != 1 || cbItems[0]["src"] != "a.txt" || cbItems[0]["dst"] != "b.txt" || cbItems[0]["expectSha256"] != "abc" {
		t.Errorf("copy_batch nested normalized items = %s (err=%v)", cbArgs["items"], err)
	}
	rtArgs, err := tools["read_text"].arguments(json.RawMessage(`{"files":{"Path":"a.txt","Lines":"1-3"}}`))
	if err != nil {
		t.Fatalf("read_text nested Path/Lines: %v", err)
	}
	var rtFiles []map[string]string
	if err := json.Unmarshal(rtArgs["files"], &rtFiles); err != nil || len(rtFiles) != 1 || rtFiles[0]["path"] != "a.txt" || rtFiles[0]["lines"] != "1-3" {
		t.Errorf("read_text nested normalized files = %s (err=%v)", rtArgs["files"], err)
	}
	wtNestArgs, err := tools["write_text"].arguments(json.RawMessage(`{"writes":[{"path":"a.txt","text":"hi","expectVersion":"missing"}]}`))
	if err != nil {
		t.Fatalf("write_text nested expectVersion: %v", err)
	}
	var wtNestRows []map[string]string
	if err := json.Unmarshal(wtNestArgs["writes"], &wtNestRows); err != nil || len(wtNestRows) != 1 || wtNestRows[0]["expect-version"] != "missing" {
		t.Errorf("write_text nested normalized writes = %s (err=%v)", wtNestArgs["writes"], err)
	}

	// 4. Duplicate parameter under different case styles is refused with a conflict error.
	conflicts := []struct {
		tool string
		raw  string
	}{
		{"find_text", `{"paths":["a.txt"],"pattern":"x","max-matches":5,"maxMatches":10}`},
		{"find_text", `{"paths":["a.txt"],"pattern":"x","max_matches":5,"maxMatches":10}`},
		{"copy_batch", `{"items":[{"src":"a","dst":"b"}],"createparents":true,"create-parents":false}`},
		{"copy_batch", `{"items":[{"src":"a","dst":"b","expectSha256":"1","expect_sha256":"2"}]}`},
		{"read_text", `{"files":["a.txt"],"allowMissing":true,"if-exists":false}`},
		{"read_text", `{"files":["a.txt"],"fromDir":"d"}`},
		{"copy", `{"Source":"a.txt","source":"b.txt","destination":"d"}`},
		{"write_text", `{"path":"a.txt","text":"hi","expect-version":"missing","expectVersion":"missing"}`},
		{"write_text", `{"writes":[{"path":"a.txt","text":"hi","expect-version":"missing","expectVersion":"missing"}]}`},
	}
	for _, tc := range conflicts {
		if got, err := tools[tc.tool].arguments(json.RawMessage(tc.raw)); err == nil || !strings.Contains(err.Error(), "conflicting") {
			t.Errorf("%s %s: got %v err=%v, want conflict error", tc.tool, tc.raw, got, err)
		}
	}

	// 5. Unknown keys stay refused (including misplaced top-level create-parents inside write_text.writes).
	if _, err := tools["find_text"].arguments(json.RawMessage(`{"paths":["a.txt"],"pattern":"x","max.matches":5}`)); !errors.Is(err, errMcpUnknownArgument) {
		t.Errorf("find_text dot-separated key: err=%v, want errMcpUnknownArgument", err)
	}
	wtArgs, err := tools["write_text"].arguments(json.RawMessage(`{"writes":[{"path":"a.txt","text":"hi","create-parents":true}]}`))
	if err != nil {
		t.Fatalf("write_text arguments() unexpected error: %v", err)
	}
	if err := tools["write_text"].validateRemoteArgs(wtArgs); !errors.Is(err, errMcpUnknownArgument) {
		t.Errorf("write_text create-parents inside writes item: err=%v, want errMcpUnknownArgument", err)
	}

	// 6. Advertised tool schemas remain canonical (no camelCase/snake_case alias keys leaked into properties).
	ftProps := tools["find_text"].inputSchema["properties"].(map[string]interface{})
	for _, alias := range []string{"max_matches", "maxMatches", "filesOnly", "files_only", "ignoreCase", "file_type"} {
		if _, ok := ftProps[alias]; ok {
			t.Errorf("find_text schema must not advertise alias %q", alias)
		}
	}
	if _, ok := ftProps["max-matches"]; !ok {
		t.Errorf("find_text schema missing canonical max-matches")
	}
}

func TestMcpWaitMessageArgsAndClientEnv(t *testing.T) {
	line, err := mcpTestLine(t, "wait", map[string]interface{}{
		"message":  true,
		"kind":     []string{"stop", "attention"},
		"agent-id": "a1",
		"project":  "proj",
		"ticket":   "T-1",
		"timeout":  "5s",
		"poll":     "100ms",
	})
	if err != nil {
		t.Fatalf("wait message commandLine error: %v", err)
	}
	want := []string{"wait", "--message", "--kind=stop", "--kind=attention", "--agent-id=a1", "--project=proj", "--ticket=T-1", "--timeout=5s", "--poll=100ms", "nohist"}
	if !reflect.DeepEqual(line, want) {
		t.Fatalf("wait message line = %v, want %v", line, want)
	}

	lineSingle, err := mcpTestLine(t, "wait", map[string]interface{}{
		"message": true,
		"kind":    "pause",
		"timeout": "5s",
	})
	if err != nil {
		t.Fatalf("wait single kind commandLine error: %v", err)
	}
	wantSingle := []string{"wait", "--message", "--kind=pause", "--timeout=5s", "nohist"}
	if !reflect.DeepEqual(lineSingle, wantSingle) {
		t.Fatalf("wait single kind line = %v, want %v", lineSingle, wantSingle)
	}

	ci := &agentMCPClientInfo{Name: "test-client", Version: "1.2.3"}
	wantClientEnv := []string{
		agentMCPClientNameEnv + "=test-client",
		agentMCPClientVersionEnv + "=1.2.3",
	}
	wantBothEnv := []string{
		fileActivitySessionHintEnv + "=sess-1",
		agentMCPClientNameEnv + "=test-client",
		agentMCPClientVersionEnv + "=1.2.3",
	}
	for _, tc := range []struct {
		name      string
		sessionID string
		ci        *agentMCPClientInfo
		want      []string
	}{
		{"session and clientInfo", "sess-1", ci, wantBothEnv},
		{"session only", "sess-1", nil, []string{fileActivitySessionHintEnv + "=sess-1"}},
		{"clientInfo only", "", ci, wantClientEnv},
		{"empty", "", nil, nil},
	} {
		if got := mcpChildExtraEnv(tc.sessionID, tc.ci); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: mcpChildExtraEnv = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestMcpDevicesCommandLineAndValidation(t *testing.T) {
	// Default (omitted action) and explicit list stay read-only with nohist.
	line, err := mcpTestLine(t, "devices", map[string]interface{}{})
	if want := []string{"devices", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("default list: line=%v err=%v, want %v", line, err, want)
	}
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"fresh": true, "kind": "android", "name": "dev1", "timeout": "500ms",
	})
	if want := []string{"devices", "--fresh", "--kind=android", "--name=dev1", "--timeout=500ms", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("default filtered list: line=%v err=%v, want %v", line, err, want)
	}
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action": "list", "fresh": true,
	})
	if want := []string{"devices", "--fresh", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("explicit list: line=%v err=%v, want %v", line, err, want)
	}

	// Claim emits -- before targets, supports singular target alias, and omits nohist.
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action":  "claim",
		"targets": []string{"node:box-a", "node:box-b"},
		"any":     true,
		"reason":  "e2e run",
		"holder":  "sub-1",
		"session": "sess-1",
		"project": "proj-x",
	})
	wantClaim := []string{"devices", "claim", "--any", "--reason=e2e run", "--holder=sub-1", "--session=sess-1", "--project=proj-x", "--", "node:box-a", "node:box-b"}
	if err != nil || !reflect.DeepEqual(line, wantClaim) {
		t.Fatalf("claim: line=%v err=%v, want %v", line, err, wantClaim)
	}
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action": "claim", "target": "node:box-a", "holder": "", "reason": "",
	})
	wantAlias := []string{"devices", "claim", "--reason=", "--holder=", "--", "node:box-a"}
	if err != nil || !reflect.DeepEqual(line, wantAlias) {
		t.Fatalf("claim alias/empty holder: line=%v err=%v, want %v", line, err, wantAlias)
	}

	// Flag-like target stays safely after --.
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action": "claim", "targets": []string{"--permanent", "nohist"},
	})
	wantFlagTarget := []string{"devices", "claim", "--", "--permanent", "nohist"}
	if err != nil || !reflect.DeepEqual(line, wantFlagTarget) {
		t.Fatalf("claim flag-like target: line=%v err=%v, want %v", line, err, wantFlagTarget)
	}

	// Release supports targets, all, holder, session, owner-session (and camelCase ownerSession).
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action": "release", "targets": []string{"node:box-a"}, "holder": "sub-1", "session": "sess-1",
	})
	wantRelease := []string{"devices", "release", "--holder=sub-1", "--session=sess-1", "--", "node:box-a"}
	if err != nil || !reflect.DeepEqual(line, wantRelease) {
		t.Fatalf("release targets: line=%v err=%v, want %v", line, err, wantRelease)
	}
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action": "release", "all": true, "ownerSession": "sess-done",
	})
	wantReleaseOwner := []string{"devices", "release", "--all", "--owner-session=sess-done"}
	if err != nil || !reflect.DeepEqual(line, wantReleaseOwner) {
		t.Fatalf("release ownerSession: line=%v err=%v, want %v", line, err, wantReleaseOwner)
	}

	// Renew and sweep.
	line, err = mcpTestLine(t, "devices", map[string]interface{}{
		"action": "renew", "targets": []string{"node:box-a"}, "all": false, "holder": "h1", "session": "s1",
	})
	wantRenew := []string{"devices", "renew", "--holder=h1", "--session=s1", "--", "node:box-a"}
	if err != nil || !reflect.DeepEqual(line, wantRenew) {
		t.Fatalf("renew: line=%v err=%v, want %v", line, err, wantRenew)
	}
	line, err = mcpTestLine(t, "devices", map[string]interface{}{"action": "sweep"})
	if want := []string{"devices", "sweep"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("sweep: line=%v err=%v, want %v", line, err, want)
	}

	// Reject invalid actions, cross-action parameters, empty targets, and control characters.
	invalid := []struct {
		name string
		args map[string]interface{}
	}{
		{"bad action", map[string]interface{}{"action": "drop"}},
		{"fresh on claim", map[string]interface{}{"action": "claim", "targets": []string{"a"}, "fresh": true}},
		{"targets on list", map[string]interface{}{"action": "list", "targets": []string{"a"}}},
		{"any on release", map[string]interface{}{"action": "release", "any": true}},
		{"owner-session on claim", map[string]interface{}{"action": "claim", "targets": []string{"a"}, "owner-session": "s"}},
		{"targets on sweep", map[string]interface{}{"action": "sweep", "targets": []string{"a"}}},
		{"missing targets on claim", map[string]interface{}{"action": "claim"}},
		{"empty targets on claim", map[string]interface{}{"action": "claim", "targets": []string{}}},
		{"blank target on claim", map[string]interface{}{"action": "claim", "targets": []string{"   "}}},
		{"nul in target", map[string]interface{}{"action": "claim", "targets": []string{"a\x00b"}}},
		{"nul in reason", map[string]interface{}{"action": "claim", "targets": []string{"a"}, "reason": "bad\x00x"}},
		{"blank session", map[string]interface{}{"action": "claim", "targets": []string{"a"}, "session": "  "}},
		{"owner-pid rejected", map[string]interface{}{"action": "claim", "targets": []string{"a"}, "owner-pid": 123}},
		{"transcript rejected", map[string]interface{}{"action": "claim", "targets": []string{"a"}, "transcript": "x"}},
	}
	for _, tc := range invalid {
		if got, err := mcpTestLine(t, "devices", tc.args); err == nil {
			t.Errorf("%s: expected error, got line %v", tc.name, got)
		}
	}
}

func TestMcpFindTextDefaultCapArgs(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	a := filepath.Join(wd, "a")

	// Omitted max-matches injects both default entry and byte caps.
	line, err := mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle"})
	want := []string{"find-text", a, "--pattern=needle", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}
	if err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("omitted max-matches: line=%q err=%v, want %q", line, err, want)
	}

	// Explicit max-matches: 0 opts out of both default caps.
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "max-matches": 0})
	want = []string{"find-text", a, "--pattern=needle", "--max-matches=0", "nohist"}
	if err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("max-matches 0: line=%q err=%v, want %q", line, err, want)
	}

	// Explicit max-matches > 0 overrides entry cap while keeping byte cap.
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "max-matches": 40})
	want = []string{"find-text", a, "--pattern=needle", "--max-matches=40", "--max-answer-bytes=49152", "nohist"}
	if err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("max-matches 40: line=%q err=%v, want %q", line, err, want)
	}

	// Omitted max-matches with offset injects both defaults alongside offset.
	line, err = mcpTestLine(t, "find_text", map[string]interface{}{"paths": []string{"a"}, "pattern": "needle", "offset": 10})
	want = []string{"find-text", a, "--pattern=needle", "--offset=10", "--max-matches=250", "--max-answer-bytes=49152", "nohist"}
	if err != nil || !reflect.DeepEqual(line, want) {
		t.Fatalf("offset without max-matches: line=%q err=%v, want %q", line, err, want)
	}
}
