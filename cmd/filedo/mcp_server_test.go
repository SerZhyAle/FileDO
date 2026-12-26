//go:build windows

package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"filedo/statedir"
)

const mcpTestMeta = `"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{}}`

type mcpClient struct {
	t     *testing.T
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan []byte
}

func startMcp(t *testing.T, wd string) *mcpClient {
	t.Helper()
	cmd := exec.Command(filedoExe, "mcp")
	cmd.Dir = wd
	cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+wd)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	c := &mcpClient{t: t, cmd: cmd, in: in, lines: make(chan []byte, 64)}
	go func() {
		defer close(c.lines)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 1<<20), 1<<24)
		for sc.Scan() {
			c.lines <- append([]byte(nil), sc.Bytes()...)
		}
	}()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return c
}

func (c *mcpClient) send(line string) {
	c.t.Helper()
	if _, err := io.WriteString(c.in, line+"\n"); err != nil {
		c.t.Fatal(err)
	}
}

// next reads one line of the server's stdout, which must be a protocol message.
func (c *mcpClient) next() map[string]interface{} {
	c.t.Helper()
	select {
	case line, ok := <-c.lines:
		if !ok {
			c.t.Fatal("the server closed stdout")
		}
		var m map[string]interface{}
		if err := json.Unmarshal(line, &m); err != nil || m["jsonrpc"] != "2.0" {
			c.t.Fatalf("stdout carried something that is not a message: %q", line)
		}
		return m
	case <-time.After(20 * time.Second):
		c.t.Fatal("no answer")
		return nil
	}
}

func (c *mcpClient) result(line string) map[string]interface{} {
	c.t.Helper()
	c.send(line)
	m := c.next()
	r, ok := m["result"].(map[string]interface{})
	if !ok {
		c.t.Fatalf("no result for %s: %v", line, m)
	}
	return r
}

func (c *mcpClient) errorCode(line string) int {
	c.t.Helper()
	c.send(line)
	m := c.next()
	e, ok := m["error"].(map[string]interface{})
	if !ok {
		c.t.Fatalf("no error for %s: %v", line, m)
	}
	return int(e["code"].(float64))
}

func sizesTree(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	root := filepath.Join(dir, "tree")
	for name, size := range map[string]int{`a\one.bin`: 5000, `b\two.bin`: 70, `top.bin`: 9} {
		p := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, make([]byte, size), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func withoutTimes(t *testing.T, doc map[string]interface{}) map[string]interface{} {
	t.Helper()
	for _, k := range []string{"elapsedMs", "startedAt", "finishedAt"} {
		delete(doc, k)
	}
	// The two calls are apart in time: the disk index says how fresh it is, and an
	// installed service or a walk answers, whichever is there first.
	if data, ok := doc["data"].(map[string]interface{}); ok {
		delete(data, "index")
		delete(data, "answeredBy")
	}
	return doc
}

func TestMcpBothFormsAnswerAsTheCommandDoes(t *testing.T) {
	dir := sizesTree(t)

	cli := exec.Command(filedoExe, "sizes", `.\tree`, "--json", "nohist") // a kept look would change the next answer
	cli.Dir = dir
	cli.Env = append(os.Environ(), statedir.EnvOverride+"="+dir)
	out, err := cli.Output()
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]interface{}
	if err := json.Unmarshal(out, &want); err != nil {
		t.Fatal(err)
	}
	withoutTimes(t, want)

	check := func(form string, r map[string]interface{}) {
		t.Helper()
		got, ok := r["structuredContent"].(map[string]interface{})
		if !ok || r["isError"] != false {
			t.Fatalf("%s: %v", form, r)
		}
		var text map[string]interface{}
		if err := json.Unmarshal([]byte(r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)), &text); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(withoutTimes(t, got), want) || !reflect.DeepEqual(withoutTimes(t, text), want) {
			t.Fatalf("%s: got %v, want %v", form, got, want)
		}
	}

	old := startMcp(t, dir)
	init := old.result(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{}}}`)
	if init["protocolVersion"] != "2025-11-25" {
		t.Fatal(init)
	}
	old.send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	old.result(`{"jsonrpc":"2.0","id":2,"method":"ping"}`)
	if tools := old.result(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)["tools"].([]interface{}); len(tools) != len(mcpFuncs) {
		t.Fatal(tools)
	}
	check("older form", old.result(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"tree"}}}`))

	cur := startMcp(t, dir)
	list := cur.result(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + mcpTestMeta + `}}`)
	if list["resultType"] != "complete" || list["ttlMs"] == nil || list["cacheScope"] == nil {
		t.Fatal(list)
	}
	disc := cur.result(`{"jsonrpc":"2.0","id":2,"method":"server/discover","params":{` + mcpTestMeta + `}}`)
	if disc["resultType"] != "complete" || disc["supportedVersions"] == nil || disc["ttlMs"] == nil {
		t.Fatal(disc)
	}
	if init["instructions"] != mcpInstructions || disc["instructions"] != mcpInstructions {
		t.Fatalf("instructions: initialize %v, discover %v", init["instructions"], disc["instructions"])
	}
	for _, f := range mcpFuncs {
		if !regexp.MustCompile(`\b` + f.name + `\b`).MatchString(mcpInstructions) {
			t.Errorf("the instructions do not name %s", f.name)
		}
	}
	r := cur.result(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"tree"},` + mcpTestMeta + `}}`)
	if r["resultType"] != "complete" {
		t.Fatal(r)
	}
	check("current form", r)
}

func TestMcpErrorsLeaveTheServerWorking(t *testing.T) {
	c := startMcp(t, sizesTree(t))
	for line, code := range map[string]int{
		`{"jsonrpc":`: mcpParseError,
		`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`:                                                                             mcpInvalidParams,
		`{"jsonrpc":"2.0","id":2,"method":"nothing/here","params":{` + mcpTestMeta + `}}`:                                            mcpNoMethod,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"nothing",` + mcpTestMeta + `}}`:                             mcpInvalidParams,
		`{"jsonrpc":"2.0","id":4,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"1900-01-01"}}}`: mcpBadVersion,
		`{"jsonrpc":"2.0","id":5,"method":"tools/list","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}`: mcpInvalidParams,
	} {
		if got := c.errorCode(line); got != code {
			t.Errorf("%s: code %d, want %d", line, got, code)
		}
	}
	failed := c.result(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"missing"},` + mcpTestMeta + `}}`)
	if failed["isError"] != true || failed["structuredContent"] == nil {
		t.Fatal(failed)
	}
	// Two calls at once, one of them a name the command line would read as a flag.
	c.send(`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"tree"},` + mcpTestMeta + `}}`)
	c.send(`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"--dry-run"},` + mcpTestMeta + `}}`)
	failedByID := map[float64]interface{}{}
	for i := 0; i < 2; i++ {
		m := c.next()
		failedByID[m["id"].(float64)] = m["result"].(map[string]interface{})["isError"]
	}
	if failedByID[7] != false || failedByID[8] != true {
		t.Fatal(failedByID)
	}
}

// childrenOf opens every process whose parent is pid, so it can be watched after that parent is gone.
func childrenOf(t *testing.T, pid int) []windows.Handle {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	var found []windows.Handle
	e := windows.ProcessEntry32{}
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ParentProcessID == uint32(pid) && windows.UTF16ToString(e.ExeFile[:]) == filepath.Base(filedoExe) {
			if h, oerr := windows.OpenProcess(windows.SYNCHRONIZE, false, e.ProcessID); oerr == nil {
				found = append(found, h)
			}
		}
	}
	return found
}

// childrenAtWork waits until the server has the children of its running calls and its full set of spares
// (FILEDO-1184), and returns them all.
func childrenAtWork(t *testing.T, pid, calls int) []windows.Handle {
	t.Helper()
	want := calls + mcpSpares
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		children := childrenOf(t, pid)
		if len(children) == want {
			return children
		}
		for _, h := range children {
			windows.CloseHandle(h)
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d children seen, want %d", len(children), want)
		}
	}
}

// No child of the session is left, whether stdin is closed or the server is killed: neither the calls nor the
// spares. The calls wait for a file that never comes, so they are still running at that moment; the index
// answers sizes too fast for that.
func TestMcpNoProcessIsLeft(t *testing.T) {
	for _, how := range []string{"close", "kill"} {
		c := startMcp(t, t.TempDir())
		path, _ := json.Marshal(filepath.Join(t.TempDir(), "never"))
		for _, id := range []string{"1", "2"} {
			c.send(`{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"wait","arguments":{"path":` + string(path) + `,"exists":true,"timeout":"60s"},` + mcpTestMeta + `}}`)
		}
		children := childrenAtWork(t, c.cmd.Process.Pid, 2)
		if how == "close" {
			_ = c.in.Close()
		} else if err := c.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		for _, h := range children {
			if s, err := windows.WaitForSingleObject(h, 10000); err != nil || s != windows.WAIT_OBJECT_0 {
				t.Errorf("%s: a child is still running (%v, %v)", how, s, err)
			}
			windows.CloseHandle(h)
		}
	}
}

// mcpManyFiles is a source of many small files, so a copy of it lasts long enough to be cancelled.
func mcpManyFiles(t *testing.T, files int) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	body := make([]byte, 4096)
	for i := 0; i < files; i++ {
		if err := os.WriteFile(filepath.Join(dir, "src", fmt.Sprintf("%05d.bin", i)), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func mcpCopy(id, destination, token string) string {
	meta := mcpTestMeta
	if token != "" {
		meta = strings.Replace(meta, `"_meta":{`, `"_meta":{"progressToken":`+token+`,`, 1)
	}
	return `{"jsonrpc":"2.0","id":` + id + `,"method":"tools/call","params":{"name":"copy","arguments":{"sources":["src"],"destination":"` + destination + `"},` + meta + `}}`
}

func TestMcpProgressOnlyWithAToken(t *testing.T) {
	c := startMcp(t, mcpManyFiles(t, 50))
	answers := map[string]map[string]interface{}{}
	for _, call := range [][2]string{{"1", `"tok"`}, {"2", ""}} {
		id, token := call[0], call[1]
		c.send(mcpCopy(id, "dst"+id, token))
		last, seen := -1.0, 0
		for {
			m := c.next()
			if m["method"] == "notifications/progress" {
				p := m["params"].(map[string]interface{})
				if p["progressToken"] != "tok" || p["progress"].(float64) <= last {
					t.Fatalf("%s: %v after %v", id, p, last)
				}
				last, seen = p["progress"].(float64), seen+1
				continue
			}
			answers[id] = m["result"].(map[string]interface{})["structuredContent"].(map[string]interface{})
			break
		}
		if (seen > 0) != (token != "") {
			t.Fatalf("%s: %d progress messages", id, seen)
		}
	}
	// The events file changes nothing in the answer.
	if !slices.Equal(slices.Sorted(maps.Keys(answers["1"])), slices.Sorted(maps.Keys(answers["2"]))) ||
		answers["1"]["exitCode"] != answers["2"]["exitCode"] {
		t.Fatal(answers)
	}
}

func TestMcpCancel(t *testing.T) {
	const files = 3000
	dir := mcpManyFiles(t, files)
	c := startMcp(t, dir)
	// A call nobody cancels goes on beside the cancelled one.
	c.send(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{"path":"flag","exists":true,"timeout":"60s"},` + mcpTestMeta + `}}`)
	c.send(mcpCopy("2", "dst", ""))
	copiedFiles := func(check func(path string, info fs.FileInfo)) (count int) {
		_ = filepath.WalkDir(filepath.Join(dir, "dst"), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil
			}
			if info, ierr := d.Info(); ierr == nil {
				count++
				if check != nil {
					check(path, info)
				}
			}
			return nil
		})
		return count
	}
	for deadline := time.Now().Add(5 * time.Second); copiedFiles(nil) == 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the copy did not start")
		}
	}
	children := childrenAtWork(t, c.cmd.Process.Pid, 2)
	defer func() {
		for _, h := range children {
			windows.CloseHandle(h)
		}
	}()
	c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":2}}`)
	c.send(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":99}}`)
	// One of the children ends: the copy. The wait goes on, and the spares stay.
	if s, err := windows.WaitForMultipleObjects(children, false, 8000); err != nil || s >= windows.WAIT_OBJECT_0+uint32(len(children)) {
		t.Fatal("the cancelled child is still running", s, err)
	}
	copied := copiedFiles(func(path string, info fs.FileInfo) {
		if info.Size() != 4096 || filepath.Ext(path) != ".bin" {
			t.Errorf("half-written or temporary file left: %s (%d bytes)", path, info.Size())
		}
	})
	if copied >= files {
		t.Fatalf("all %d files copied: nothing was stopped", copied)
	}
	if err := os.WriteFile(filepath.Join(dir, "flag"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// The next message is the answer of the wait: the cancelled copy has none.
	if m := c.next(); m["id"] != 1.0 || m["result"].(map[string]interface{})["isError"] != false {
		t.Fatal(m)
	}
	c.result(`{"jsonrpc":"2.0","id":3,"method":"tools/list","params":{` + mcpTestMeta + `}}`)
}

// A child started ahead (FILEDO-1184) runs the command it gets, with no stdin left to ask on, and ends in silence
// when its server is gone.
func TestMcpSpareRunsOneCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(statedir.EnvOverride, dir)
	p, err := startMcpSpare(filedoExe)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if err := p.give([]string{"exists", dir, "--json", "nohist"}); err != nil {
		t.Fatal(err)
	}
	var ans machineAnswer
	if err := p.cmd.Wait(); err != nil || json.Unmarshal(p.out.Bytes(), &ans) != nil || ans.Data["allExist"] != true {
		t.Errorf("%v: %s", err, p.out)
	}
	if p, err = startMcpSpare(filedoExe); err != nil {
		t.Fatal(err)
	}
	_ = p.in.Close()
	if err := p.cmd.Wait(); err != nil || p.out.Len() > 0 {
		t.Errorf("without a command: %v, %q", err, p.out)
	}
}

func childPIDsOf(t *testing.T, pid int) []uint32 {
	t.Helper()
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(snap)
	var pids []uint32
	e := windows.ProcessEntry32{}
	e.Size = uint32(unsafe.Sizeof(e))
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		if e.ParentProcessID == uint32(pid) && windows.UTF16ToString(e.ExeFile[:]) == filepath.Base(filedoExe) {
			pids = append(pids, e.ProcessID)
		}
	}
	slices.Sort(pids)
	return pids
}

// TestMcpExistsParity proves that in-process MCP `exists` matches
// `filedo exists ... nohist --json` field-for-field (except timestamps and
// elapsedMs), applies the same isError rule, and spawns zero extra child
// processes (FILEDO-1485).
func TestMcpExistsParity(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	empty := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(empty, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(dir, "SubDir")
	if err := os.Mkdir(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "no-such-path")
	bad := filepath.Join(dir, "a<b>c")
	mixedCase := filepath.Join(dir, "subdir", "..", "SUBDIR")

	targetDir := filepath.Join(dir, "junction-target")
	if err := os.Mkdir(targetDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dangling := filepath.Join(dir, "dangling-link")
	hasDangling := false
	if err := createJunction(dangling, targetDir); err == nil {
		if rerr := os.Remove(targetDir); rerr != nil {
			t.Fatal(rerr)
		}
		hasDangling = true
	} else {
		t.Logf("createJunction unavailable (%v); skipping dangling link case", err)
	}

	manyBad := make([]string, 25)
	for i := range manyBad {
		manyBad[i] = filepath.Join(dir, fmt.Sprintf("bad<%d>name", i))
	}

	mixed := []string{missing, file, folder, empty}
	if hasDangling {
		mixed = append(mixed, dangling)
	}

	cases := []struct {
		name      string
		paths     []string
		resolve   bool
		wantCode  float64
		wantError bool
	}{
		{name: "file", paths: []string{file}, wantCode: 0, wantError: false},
		{name: "empty file", paths: []string{empty}, wantCode: 0, wantError: false},
		{name: "folder", paths: []string{folder}, wantCode: 0, wantError: false},
		{name: "missing", paths: []string{missing}, wantCode: 0, wantError: false},
		{name: "mixed order", paths: mixed, wantCode: 0, wantError: false},
		{name: "resolve", paths: []string{mixedCase, file, missing}, resolve: true, wantCode: 0, wantError: false},
		{name: "unreadable", paths: []string{bad}, wantCode: 11, wantError: true},
		{name: "mixed unreadable", paths: []string{file, bad, missing}, resolve: true, wantCode: 11, wantError: true},
		{name: "capped unreadable items", paths: manyBad, wantCode: 11, wantError: true},
	}
	if hasDangling {
		cases = append(cases,
			struct {
				name      string
				paths     []string
				resolve   bool
				wantCode  float64
				wantError bool
			}{name: "dangling link", paths: []string{dangling}, wantCode: 0, wantError: false},
			struct {
				name      string
				paths     []string
				resolve   bool
				wantCode  float64
				wantError bool
			}{name: "dangling resolve", paths: []string{dangling}, resolve: true, wantCode: 0, wantError: false},
		)
	}

	stripTimes := func(doc map[string]interface{}) map[string]interface{} {
		cp := maps.Clone(doc)
		delete(cp, "elapsedMs")
		delete(cp, "startedAt")
		delete(cp, "finishedAt")
		return cp
	}

	server := startMcp(t, dir)
	waitChildren := childrenAtWork(t, server.cmd.Process.Pid, 0)
	for _, h := range waitChildren {
		windows.CloseHandle(h)
	}
	beforePIDs := childPIDsOf(t, server.cmd.Process.Pid)

	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cliArgs := append([]string{"exists"}, tc.paths...)
			if tc.resolve {
				cliArgs = append(cliArgs, "--resolve")
			}
			cliArgs = append(cliArgs, "nohist", "--json")
			cli := exec.Command(filedoExe, cliArgs...)
			cli.Dir = dir
			cli.Env = append(os.Environ(), statedir.EnvOverride+"="+dir)
			out, _ := cli.Output()
			var want map[string]interface{}
			if err := json.Unmarshal(out, &want); err != nil {
				t.Fatalf("cli JSON %q: %v", out, err)
			}

			args := map[string]interface{}{"paths": tc.paths}
			if tc.resolve {
				args["resolve"] = true
			}
			params, err := json.Marshal(map[string]interface{}{
				"name":      "exists",
				"arguments": args,
				"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			})
			if err != nil {
				t.Fatal(err)
			}
			reqID, _ := json.Marshal(i + 1)
			r := server.result(`{"jsonrpc":"2.0","id":` + string(reqID) + `,"method":"tools/call","params":` + string(params) + `}`)
			got, ok := r["structuredContent"].(map[string]interface{})
			if !ok {
				t.Fatalf("missing structuredContent: %v", r)
			}
			if r["isError"] != tc.wantError {
				t.Errorf("isError=%v, want %v (exitCode=%v)", r["isError"], tc.wantError, got["exitCode"])
			}
			if got["exitCode"] != tc.wantCode {
				t.Errorf("exitCode=%v, want %v", got["exitCode"], tc.wantCode)
			}
			// Verify content[0].text decodes identically to structuredContent.
			var textDoc map[string]interface{}
			textRaw := r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
			if err := json.Unmarshal([]byte(textRaw), &textDoc); err != nil {
				t.Fatalf("content text JSON: %v", err)
			}
			if !reflect.DeepEqual(stripTimes(textDoc), stripTimes(got)) {
				t.Errorf("content text differs from structuredContent:\ntext=%v\nstruct=%v", textDoc, got)
			}
			// Timing envelope fields must be present with valid types/formats.
			if ms, ok := got["elapsedMs"].(float64); !ok || ms < 0 {
				t.Errorf("invalid elapsedMs: %#v", got["elapsedMs"])
			}
			for _, tk := range []string{"startedAt", "finishedAt"} {
				ts, ok := got[tk].(string)
				if !ok {
					t.Errorf("missing %s: %#v", tk, got[tk])
					continue
				}
				if _, perr := time.Parse(time.RFC3339Nano, ts); perr != nil {
					t.Errorf("invalid %s=%q: %v", tk, ts, perr)
				}
			}
			if !reflect.DeepEqual(stripTimes(got), stripTimes(want)) {
				t.Errorf("parity mismatch:\n got=%v\nwant=%v", stripTimes(got), stripTimes(want))
			}
			if tc.name == "capped unreadable items" {
				if items, ok := got["items"].([]interface{}); !ok || len(items) != maxOutcomeItems {
					t.Errorf("items len=%d, want %d", len(items), maxOutcomeItems)
				}
				if got["moreItems"] != float64(len(manyBad)-maxOutcomeItems) {
					t.Errorf("moreItems=%v, want %d", got["moreItems"], len(manyBad)-maxOutcomeItems)
				}
			}
		})
	}

	afterPIDs := childPIDsOf(t, server.cmd.Process.Pid)
	if !slices.Equal(beforePIDs, afterPIDs) {
		t.Errorf("exists spawned or consumed child processes: before=%v after=%v", beforePIDs, afterPIDs)
	}
}

// TestMcpExistsConcurrencyAndCancel verifies concurrent in-process `exists`
// calls and deterministic cancellation before, during, and while queued for a
// server slot (FILEDO-1485).
func TestMcpExistsConcurrencyAndCancel(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f.txt")
	if err := os.WriteFile(file, []byte("abc"), 0o644); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(dir, "missing")
	bad := filepath.Join(dir, "a<b>c")

	tool := mcpTestTools(t)["exists"]
	newServer := func() *mcpServer {
		return &mcpServer{
			stopDir: t.TempDir(),
			slots:   make(chan struct{}, mcpParallel),
			running: map[*mcpCall]bool{},
		}
	}
	newCall := func(id string) *mcpCall {
		return &mcpCall{
			key:      id,
			cancel:   make(chan struct{}),
			stopFile: filepath.Join(t.TempDir(), id+".stop"),
		}
	}

	// 1. Concurrent calls.
	s := newServer()
	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			var args map[string]json.RawMessage
			wantErr := false
			switch i % 3 {
			case 0:
				raw, _ := json.Marshal(map[string]interface{}{"paths": []string{file, dir}, "resolve": true})
				args, _ = tool.arguments(raw)
			case 1:
				raw, _ := json.Marshal(map[string]interface{}{"paths": []string{missing, file}})
				args, _ = tool.arguments(raw)
			case 2:
				raw, _ := json.Marshal(map[string]interface{}{"paths": []string{bad}})
				args, _ = tool.arguments(raw)
				wantErr = true
			}
			res, err := s.call(newCall(fmt.Sprintf("%d", i)), tool, args)
			if err != nil {
				errs <- fmt.Errorf("worker %d: unexpected err: %v", i, err)
				return
			}
			if res["isError"] != wantErr {
				errs <- fmt.Errorf("worker %d: isError=%v, want %v (res=%v)", i, res["isError"], wantErr, res)
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}

	// 2. Pre-cancelled call returns nil, nil.
	rawValid, _ := json.Marshal(map[string]interface{}{"paths": []string{file}})
	validArgs, _ := tool.arguments(rawValid)
	pre := newCall("pre")
	close(pre.cancel)
	if res, err := s.call(pre, tool, validArgs); res != nil || err != nil {
		t.Errorf("pre-cancelled call: res=%v err=%v, want nil, nil", res, err)
	}

	// 3. Cancellation while waiting for a slot returns nil, nil.
	full := newServer()
	for i := 0; i < mcpParallel; i++ {
		full.slots <- struct{}{}
	}
	queued := newCall("queued")
	done := make(chan struct{})
	go func() {
		defer close(done)
		if res, err := full.call(queued, tool, validArgs); res != nil || err != nil {
			t.Errorf("queued cancelled call: res=%v err=%v, want nil, nil", res, err)
		}
	}()
	time.Sleep(20 * time.Millisecond)
	close(queued.cancel)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("queued cancelled call did not return")
	}

	// 4. Stopping server refuses call cleanly.
	stopping := newServer()
	stopping.stopping = true
	if res, err := stopping.call(newCall("stop"), tool, validArgs); err != nil || res["isError"] != true {
		t.Errorf("stopping call: res=%v err=%v, want isError=true", res, err)
	}

	// 5. Mid-batch cancellation stops evalExists early and returns nil, nil.
	origStat := inspectStat
	t.Cleanup(func() { inspectStat = origStat })
	const batchLen = 64
	paths := make([]string, batchLen)
	for i := range paths {
		paths[i] = filepath.Join(dir, fmt.Sprintf("item-%02d", i))
	}
	rawBatch, _ := json.Marshal(map[string]interface{}{"paths": paths})
	batchArgs, _ := tool.arguments(rawBatch)
	mid := newCall("mid")
	var statCount atomic.Int32
	var cancelOnce sync.Once
	inspectStat = func(name string) (os.FileInfo, error) {
		statCount.Add(1)
		cancelOnce.Do(func() { close(mid.cancel) })
		return os.Stat(name)
	}
	if res, err := s.call(mid, tool, batchArgs); res != nil || err != nil {
		t.Errorf("mid-batch cancelled call: res=%v err=%v, want nil, nil", res, err)
	}
	if got := statCount.Load(); got >= batchLen {
		t.Errorf("mid-batch cancel did not stop early: statCount=%d, batchLen=%d", got, batchLen)
	}
}
