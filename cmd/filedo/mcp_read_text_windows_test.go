//go:build windows

package main

import (
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
)

func mcpReadTextTestCall(t *testing.T, arguments map[string]interface{}) (map[string]interface{}, bool, []string) {
	t.Helper()
	line, err := mcpTestLine(t, "read_text", arguments)
	if err != nil {
		t.Fatalf("%v: %v", arguments, err)
	}
	result, answered := callSession(&mcpCall{cancel: make(chan struct{})}, sessionReadText, line[1:])
	return result, answered, line
}

func mcpSteadyAnswer(t *testing.T, raw []byte) map[string]interface{} {
	t.Helper()
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("not JSON: %v: %s", err, raw)
	}
	doc = maps.Clone(doc)
	delete(doc, "elapsedMs")
	delete(doc, "startedAt")
	delete(doc, "finishedAt")
	return doc
}

func TestMcpReadTextInProcessParity(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	a := write("a.txt", "one\r\ntwo\nthree\r\n")
	b := write("b.txt", "\xef\xbb\xbf\xd0\xbf <&>\nlast")
	empty := write("empty.txt", "")
	one := func(p string) []map[string]string { return []map[string]string{{"path": p}} }

	for _, arguments := range []map[string]interface{}{
		{"files": one(a)},
		{"files": one(empty)},
		{"files": one(a), "keep-eol": true},
		{"files": one(a), "keep_eol": true, "head": 2},
		{"files": one(a), "base64": true},
		{"files": one(a), "base64": true, "offset": "2", "length": "4"},
		{"files": one(a), "only": "lines", "tail": 1},
		{"files": one(b), "encoding": "utf-8"},
		{"files": []map[string]string{{"path": a, "lines": "1,3-"}, {"path": b}}, "keep-eol": true},
	} {
		result, answered, line := mcpReadTextTestCall(t, arguments)
		if !answered {
			t.Errorf("%v: not answered in-process", arguments)
			continue
		}
		_, raw, code := runJSONDispatch(t, append(line, "--json")...)
		if code != 0 {
			t.Fatalf("%v: the command exits %d: %s", arguments, code, raw)
		}
		got := mcpSteadyAnswer(t, result["structuredContent"].(json.RawMessage))
		if want := mcpSteadyAnswer(t, []byte(raw)); !reflect.DeepEqual(got, want) {
			t.Errorf("%v:\n got %v\nwant %v", arguments, got, want)
		}
	}
}

func TestMcpReadTextLeftToTheChild(t *testing.T) {
	dir := t.TempDir()
	text := filepath.Join(dir, "a.txt")
	binary := filepath.Join(dir, "a.bin")
	large := filepath.Join(dir, "large.txt")
	for p, content := range map[string]string{text: "abc\n", binary: "a\x00b", large: strings.Repeat("x\n", int(sessionMaxFile/2)+1)} {
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, arguments := range []map[string]interface{}{
		{"files": []map[string]string{{"path": filepath.Join(dir, "missing")}}},
		{"files": []map[string]string{{"path": text}, {"path": binary}}},
		{"files": []map[string]string{{"path": dir}}},
		{"files": []map[string]string{{"path": large}}, "head": 1},
		{"files": []map[string]string{{"path": `\\server\share\a.txt`}}},
		{"files": []map[string]string{{"path": text}}, "max-bytes": "1B"},
		{"files": []map[string]string{{"path": text}}, "base64": true, "keep-eol": true},
	} {
		if result, answered, _ := mcpReadTextTestCall(t, arguments); answered {
			t.Errorf("%v: answered in-process: %v", arguments, result)
		}
	}
}

func TestMcpReadTextConcurrencyAndCancel(t *testing.T) {
	file := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(file, []byte("abc\ndef\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	args := []string{file, "--only=text", "nohist"}
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, answered := callSession(&mcpCall{cancel: make(chan struct{})}, sessionReadText, args)
			if !answered || result["isError"] != false {
				t.Errorf("concurrent call: %v %v", answered, result)
			}
		}()
	}
	wg.Wait()

	cancelled := &mcpCall{cancel: make(chan struct{})}
	close(cancelled.cancel)
	if result, answered := callSession(cancelled, sessionReadText, args); result != nil || !answered {
		t.Errorf("cancelled call: %v %v, want nil, true", result, answered)
	}
}

// `read_text` takes folders as the command does, beside `files` or never (FILEDO-1743).
func TestMcpReadTextFromDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "skip"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.md", "b.md", "c.txt", filepath.Join("skip", "d.md")} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	arguments := map[string]interface{}{"from_dirs": []string{dir}, "name": "*.md", "exclude_dir": []string{"skip"}, "max_files": 1}
	result, answered, line := mcpReadTextTestCall(t, arguments)
	if answered {
		t.Fatalf("answered in-process: %v", result)
	}
	want := []string{"read-text", "--from-dir=" + dir, "--name=*.md", "--exclude-dir=skip", "--max-files=1", "--only=text", "nohist"}
	if !reflect.DeepEqual(line, want) {
		t.Fatalf("line %q, want %q", line, want)
	}
	got, _, gotCode := mcpTestRun(t, "read_text", arguments)
	cli, _, cliCode := runJSONDispatch(t, "--json", "read-text", "--from-dir", dir, "--name", "*.md", "--exclude-dir", "skip", "--max-files", "1", "--only=text", "nohist")
	if gotCode != 0 || cliCode != 0 {
		t.Fatalf("exit %d and %d", gotCode, cliCode)
	}
	if !reflect.DeepEqual(got.Numbers, cli.Numbers) || !reflect.DeepEqual(got.Data, cli.Data) {
		t.Errorf("\n got %v %v\nwant %v %v", got.Numbers, got.Data, cli.Numbers, cli.Data)
	}

	for _, name := range []string{"from-dir", "from_dir"} {
		if line, err := mcpTestLine(t, "read_text", map[string]interface{}{name: dir}); err != nil || line[1] != "--from-dir="+dir {
			t.Errorf("%s: %q %v", name, line, err)
		}
	}
	for _, arguments := range []map[string]interface{}{
		{},
		{"name": "*.md"},
		{"from_dirs": []string{}},
		{"from_dirs": dir, "files": []map[string]string{{"path": "a"}}},
		{"from_dirs": dir, "from-dir": dir},
	} {
		if line, err := mcpTestLine(t, "read_text", arguments); err == nil {
			t.Errorf("read_text accepts %v: %q", arguments, line)
		}
	}
}
