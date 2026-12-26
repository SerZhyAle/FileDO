//go:build windows

package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"filedo/statedir"
)

// mcpListBytesLimit holds the size of the function list an agent pays for in every session (FILEDO-1002, raised for the 13th in FILEDO-1029, for the 14th and 15th in FILEDO-1216, and for processes.threads in FILEDO-1507).
const mcpListBytesLimit = 13950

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
		c, ok := commands[tool.command]
		if !ok || !c.Capabilities.SupportsJSON {
			t.Errorf("%s: command %q is missing from the database or has no --json", tool.name, tool.command)
		}
		known := slices.Clone(c.SharedOptionRefs)
		for _, p := range c.Parameters {
			known = append(known, p.ID)
		}
		for property := range tool.inputSchema["properties"].(map[string]interface{}) {
			target := slices.ContainsFunc(tool.targets, func(m mcpTarget) bool { return m.name == property })
			if !target && !slices.Contains(known, property) {
				t.Errorf("%s: parameter %q is not in the command database", tool.name, property)
			}
		}
		for _, banned := range []string{"permanent", "no-undo", "del", "events", "stop-file", "logon-task"} {
			if _, ok := tool.inputSchema["properties"].(map[string]interface{})[banned]; ok {
				t.Errorf("%s offers %q", tool.name, banned)
			}
		}
	}
	want := []string{"sizes", "list", "checksum", "compare", "find_text", "read_text", "replace_text", "copy", "move", "delete", "undo", "wait", "file_info", "processes", "past", "exists"}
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

func TestMcpValuesNeverBecomeOptions(t *testing.T) {
	wd := t.TempDir()
	t.Chdir(wd)
	banned := []string{"--permanent", "/permanent", "--no-undo", "nohist", "yes", "--yes", "wipe", "/pause", "--json"}
	for name, tool := range mcpTestTools(t) {
		for _, word := range []string{"permanent", "no-undo", "del", "wipe"} {
			if _, err := tool.arguments(json.RawMessage(`{"` + word + `":true}`)); !errors.Is(err, errMcpUnknownArgument) {
				t.Errorf("%s accepts %q: %v", name, word, err)
			}
		}
		for _, value := range banned {
			targetSets := [][]mcpTarget{tool.targets}
			if tool.command == "copy" || tool.command == "move" {
				// `destination` and `to` are mutually exclusive; test each form so neither is skipped.
				targetSets = [][]mcpTarget{{mcpSources, mcpDest}, {mcpSources, mcpExactTo}}
			}
			for _, targets := range targetSets {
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
				if tool.name == "wait" {
					arguments["timeout"], arguments["contains"] = "1s", []string{value}
				}
				if tool.name == "list" {
					arguments["name"] = []string{value}
				}
				if tool.name == "processes" {
					arguments["name"] = value
				}
				if tool.name == "past" {
					arguments["topic"], arguments["text"] = "processes", value
				}
				line, err := mcpTestLine(t, name, arguments)
				if err != nil {
					continue // refused is as good
				}
				for i, got := range line {
					if i == len(line)-1 && got == "nohist" && tool.name != "delete" {
						continue // the server's own word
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
		for _, name := range []string{"sizes", "file_info"} {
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
			for _, target := range tool.targets {
				arguments := map[string]interface{}{"timeout": "1s", "pairs": []map[string]string{{"old": "a", "new": "b"}}}
				for _, other := range tool.targets {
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
	if want := []string{"find-text", a, b, "--pattern=--x", "--pattern=nohist", "--context=2", "nohist"}; err != nil || !reflect.DeepEqual(line, want) {
		t.Errorf("find_text: %q %v, want %q", line, err, want)
	}
	for _, files := range []interface{}{[]string{"a"}, []map[string]string{}, []map[string]string{{"lines": "1"}}} {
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

	// Without Recycle Bin, replacing via `to` is still refused.
	fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})
	for name, args := range map[string]map[string]interface{}{
		"copy": {"sources": []string{"a.txt"}, "to": "b.txt", "replace": true},
		"move": {"sources": []string{"a.txt"}, "to": "b.txt", "replace": true, "yes": true},
	} {
		_, raw, code := mcpTestRun(t, name, args)
		if body, _ := os.ReadFile(filepath.Join(work, "b.txt")); code == 0 || string(body) != "alpha-new" {
			t.Errorf("%s to without Recycle Bin: code=%d body=%q raw=%s", name, code, body, raw)
		}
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
		{"existing folder as to", map[string]interface{}{"sources": []string{"a.txt"}, "to": "dirCopy"}},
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
	if fb.singleCalls+fb.batchCalls == 0 {
		t.Fatal("the file did not go to the Recycle Bin")
	}

	// Without a Recycle Bin, delete and replacing copy and move refuse.
	kept := write("keep.txt", "old")
	source := write(`in\keep.txt`, "new")
	fb.setVolume(filepath.VolumeName(work)+`\`, recycleVolumeInfo{Supported: false, Reason: "no Recycle Bin here"})
	for name, arguments := range map[string]map[string]interface{}{
		"delete": {"paths": []string{"keep.txt"}, "yes": true},
		"copy":   {"sources": []string{`in\keep.txt`}, "destination": work, "replace": true},
		"move":   {"sources": []string{`in\keep.txt`}, "destination": work, "replace": true, "yes": true},
	} {
		_, raw, code := mcpTestRun(t, name, arguments)
		old, _ := os.ReadFile(kept)
		if _, err := os.Stat(source); err != nil || code == 0 || string(old) != "old" {
			t.Errorf("%s without a Recycle Bin: code %d, file %q, %v: %s", name, code, old, err, raw)
		}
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
		{"checksum", map[string]interface{}{"path": file, "algo": "md5"}, []string{"hash", file, "--algo", "md5"}},
		{"compare", map[string]interface{}{"source": tree, "destination": other, "strict": true}, []string{"compare", tree, other, "--strict"}},
		{"find_text", map[string]interface{}{"paths": []string{tree, lines}, "pattern": []string{"привет \"мир\"", "THIRD"}, "ignore-case": true, "context": 1},
			[]string{"find-text", tree, lines, "--pattern", "привет \"мир\"", "--pattern", "THIRD", "--ignore-case", "--context", "1"}},
		{"find_text", map[string]interface{}{"paths": []string{lines}, "pattern": []string{"absent"}}, []string{"find-text", lines, "--pattern", "absent"}},
		{"read_text", map[string]interface{}{"files": []map[string]string{{"path": lines, "lines": "1,3-"}, {"path": text}}},
			[]string{"read-text", lines, "--lines", "1,3-", text, "--only", "text"}},
		{"read_text", map[string]interface{}{"files": []map[string]string{{"path": missing}, {"path": lines, "lines": "2"}}},
			[]string{"read-text", missing, lines, "--lines", "2", "--only", "text"}},
		{"replace_text", map[string]interface{}{"paths": []string{text}, "pairs": []map[string]string{{"old": "one", "new": "two"}}, "dry-run": true},
			[]string{"replace-text", text, "--pairs", pairs, "--dry-run"}},
		{"copy", map[string]interface{}{"sources": []string{file}, "destination": other, "dry-run": true}, []string{"copy", file, other, "--dry-run"}},
		{"copy", map[string]interface{}{"sources": []string{file}, "to": filepath.Join(dir, "renamed.bin"), "dry-run": true}, []string{"copy", file, filepath.Join(dir, "renamed.bin"), "--dry-run"}},
		{"move", map[string]interface{}{"sources": []string{file}, "destination": other, "dry-run": true}, []string{"move", file, other, "--dry-run"}},
		{"move", map[string]interface{}{"sources": []string{file}, "to": filepath.Join(dir, "moved.bin"), "dry-run": true}, []string{"move", file, filepath.Join(dir, "moved.bin"), "--dry-run"}},
		{"delete", map[string]interface{}{"paths": []string{file}}, []string{"delete", file}},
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
					strings.HasSuffix(k, "PerSec") || k == "runId" {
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
