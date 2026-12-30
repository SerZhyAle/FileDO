//go:build windows

package main

import (
	"bufio"
	"bytes"
	"context"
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
	"strconv"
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
	if tools := old.result(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)["tools"].([]interface{}); len(mcpConstantFunctions(tools)) != len(mcpFuncs)+3+len(mcpGroupDefs) {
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
	if !strings.Contains(mcpInstructions, "adb:<serial>") || !strings.Contains(mcpInstructions, "Android") {
		t.Errorf("the instructions do not describe Android adb hosts: %q", mcpInstructions)
	}
	if !strings.Contains(mcpInstructions, "background_run") || !strings.Contains(mcpInstructions, "background: true") {
		t.Errorf("the instructions do not describe background execution: %q", mcpInstructions)
	}
	if !strings.Contains(mcpInstructions, "session") {
		t.Errorf("the instructions do not describe managed sessions: %q", mcpInstructions)
	}
	if !regexp.MustCompile(`\bagents\b`).MatchString(mcpInstructions) {
		t.Errorf("the instructions do not name agents: %q", mcpInstructions)
	}
	r := cur.result(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"tree"},` + mcpTestMeta + `}}`)
	if r["resultType"] != "complete" {
		t.Fatal(r)
	}
	check("current form", r)
}

// FILEDO-1637: `_meta["filedo/answerOnce"]` leaves the object in structuredContent only. A child answers `sizes`,
// the server itself `exists`; a failed call and a call without the key keep the text.
func TestMcpAnswerOnce(t *testing.T) {
	dir := sizesTree(t)
	call := func(name, arguments, meta string) string {
		return `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"` + name + `","arguments":` + arguments + meta + `}}`
	}
	textOf := func(r map[string]interface{}) string {
		return r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	}
	current := `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"filedo/answerOnce":true}`

	c := startMcp(t, dir)
	init := c.result(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-11-25","capabilities":{}}}`)
	disc := c.result(`{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{` + mcpTestMeta + `}}`)
	for _, r := range []map[string]interface{}{init, disc} {
		experimental, _ := r["capabilities"].(map[string]interface{})["experimental"].(map[string]interface{})
		if _, ok := experimental[mcpMetaAnswerOnce]; !ok {
			t.Fatalf("the option is not named: %v", r["capabilities"])
		}
	}

	for _, meta := range []string{`,"_meta":{"filedo/answerOnce":true}`, current} {
		for name, arguments := range map[string]string{"sizes": `{"path":"tree"}`, "exists": `{"paths":["tree"]}`} {
			r := c.result(call(name, arguments, meta))
			if r["isError"] != false || r["structuredContent"].(map[string]interface{})["data"] == nil || textOf(r) != mcpAnswerOnceText {
				t.Errorf("%s with the key: %v", name, r)
			}
		}
	}
	for _, meta := range []string{"", `,"_meta":{"filedo/answerOnce":false}`, `,"_meta":{"filedo/answerOnce":"true"}`} {
		if r := c.result(call("exists", `{"paths":["tree"]}`, meta)); !strings.HasPrefix(textOf(r), "{") {
			t.Errorf("meta %q: the text is not the object: %v", meta, r)
		}
	}
	failed := c.result(call("sizes", `{"path":"missing"}`, `,"_meta":{"filedo/answerOnce":true}`))
	if failed["isError"] != true || failed["structuredContent"] == nil || !strings.HasPrefix(textOf(failed), "{") {
		t.Errorf("a failed call: %v", failed)
	}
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
	for _, how := range []string{"kill", "close"} {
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
		{name: "unreadable", paths: []string{bad}, wantCode: 10, wantError: true},
		{name: "mixed unreadable", paths: []string{file, bad, missing}, resolve: true, wantCode: 10, wantError: true},
		{name: "capped unreadable items", paths: manyBad, wantCode: 10, wantError: true},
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

// sparePool is a server value that only keeps spares, with short quiet times
// (FILEDO-1556). Its spares are ended with the test.
func sparePool(t *testing.T, restAfter, emptyAfter time.Duration) *mcpServer {
	t.Helper()
	t.Setenv(statedir.EnvOverride, t.TempDir())
	s := &mcpServer{exe: filedoExe, stopDir: t.TempDir(), running: map[*mcpCall]bool{},
		spares: make(chan *mcpSpare, mcpSpares), restAfter: restAfter, emptyAfter: emptyAfter}
	t.Cleanup(func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.stopping = true
		s.stopIdleTimer()
		s.want = 0
		s.trimSpares()
	})
	s.startSpares()
	return s
}

func waitPooled(t *testing.T, s *mcpServer, want int) {
	t.Helper()
	for deadline := time.Now().Add(4 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		s.mu.Lock()
		got, warming := len(s.spares), s.warming
		s.mu.Unlock()
		if got == want && warming == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d spares pooled (%d starting), want %d", got, warming, want)
		}
	}
}

// pooledHandles opens the waiting spares, so their end can be seen.
func pooledHandles(t *testing.T, s *mcpServer) []windows.Handle {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	var handles []windows.Handle
	for range len(s.spares) {
		p := <-s.spares
		h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(p.cmd.Process.Pid))
		s.spares <- p
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		handles = append(handles, h)
	}
	return handles
}

// ended counts the processes that end within 3 s, waiting for want of them.
func ended(handles []windows.Handle, want int) int {
	n := 0
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		n = 0
		for _, h := range handles {
			if state, err := windows.WaitForSingleObject(h, 0); err == nil && state == windows.WAIT_OBJECT_0 {
				n++
			}
		}
		if n >= want || time.Now().After(deadline) {
			return n
		}
	}
}

// A quiet server gives back one spare, later the other, and the next call that
// needs a child is answered and fills the pool again (FILEDO-1556).
func TestMcpSparesIdleEvictAndRewarm(t *testing.T) {
	s := sparePool(t, time.Second, 1500*time.Millisecond)
	waitPooled(t, s, mcpSpares)
	spares := pooledHandles(t, s)

	waitPooled(t, s, mcpSpareRest)
	if got := ended(spares, mcpSpares-mcpSpareRest); got != mcpSpares-mcpSpareRest {
		t.Fatalf("after the rest time %d spares ended, want %d", got, mcpSpares-mcpSpareRest)
	}
	waitPooled(t, s, 0)
	if got := ended(spares, mcpSpares); got != mcpSpares {
		t.Fatalf("after the empty time %d spares ended, want %d", got, mcpSpares)
	}

	out, code, err := s.runChild([]string{"--json", "exists", t.TempDir(), "nohist"}, nil)
	if err != nil || code != 0 || !json.Valid(out) {
		t.Fatalf("call on an empty pool: code=%d err=%v out=%q", code, err, out)
	}
	waitPooled(t, s, mcpSpares)
}

// A child at work keeps the pool full however long it takes.
func TestMcpSparesStayWhileACallRuns(t *testing.T) {
	s := sparePool(t, 200*time.Millisecond, 0)
	waitPooled(t, s, mcpSpareRest)

	tool := mcpTestTools(t)["wait"]
	raw, _ := json.Marshal(map[string]interface{}{"path": filepath.Join(t.TempDir(), "never"), "exists": true, "timeout": "1500ms"})
	args, err := tool.arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	line, cleanup, err := tool.commandLine(args, s.stopDir)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if _, _, err := s.runChild(append([]string{"--json"}, line...), nil); err != nil {
			t.Error(err)
		}
	}()

	waitPooled(t, s, mcpSpares)
	time.Sleep(600 * time.Millisecond) // three rest times
	select {
	case <-done:
		t.Fatal("the call ended too early to prove anything")
	default:
	}
	waitPooled(t, s, mcpSpares)
	<-done
	waitPooled(t, s, mcpSpareRest)
}

// TestMcpProcessesInProcessParity proves that `processes` answered inside the
// server matches `filedo query processes .. --json` but for what changes
// between two looks at a process, and takes no child (FILEDO-1556).
func TestMcpProcessesInProcessParity(t *testing.T) {
	dir := t.TempDir()
	self := os.Getpid()
	steady := func(doc map[string]interface{}) map[string]interface{} {
		cp := maps.Clone(doc)
		delete(cp, "elapsedMs")
		delete(cp, "startedAt")
		delete(cp, "finishedAt")
		if numbers, ok := cp["numbers"].(map[string]interface{}); ok {
			numbers = maps.Clone(numbers)
			delete(numbers, "total")
			cp["numbers"] = numbers
		}
		if data, ok := cp["data"].(map[string]interface{}); ok {
			list, _ := data["processes"].([]interface{})
			for _, one := range list {
				p := one.(map[string]interface{})
				for _, key := range []string{"workingSetBytes", "peakWorkingSetBytes", "privateBytes", "peakPrivateBytes",
					"cpuSeconds", "handleCount", "threadCount", "gdiObjects", "userObjects"} {
					delete(p, key)
				}
			}
		}
		return cp
	}

	server := startMcp(t, dir)
	for _, h := range childrenAtWork(t, server.cmd.Process.Pid, 0) {
		windows.CloseHandle(h)
	}
	before := childPIDsOf(t, server.cmd.Process.Pid)
	call := func(id int, args map[string]interface{}) (map[string]interface{}, map[string]interface{}) {
		params, err := json.Marshal(map[string]interface{}{
			"name":      "processes",
			"arguments": args,
			"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		r := server.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
		got, ok := r["structuredContent"].(map[string]interface{})
		if !ok {
			t.Fatalf("missing structuredContent: %v", r)
		}
		return r, got
	}

	pid := fmt.Sprint(self)
	for i, tc := range []struct {
		args map[string]interface{}
		cli  []string
	}{
		{map[string]interface{}{"pid": []int{self}}, []string{"--pid", pid}},
		{map[string]interface{}{"pid": []int{self}, "details": true}, []string{"--pid", pid, "--details"}},
		{map[string]interface{}{"name": []string{"no-such-filedo-test.exe"}}, []string{"--name", "no-such-filedo-test.exe"}},
	} {
		cli := exec.Command(filedoExe, append(append([]string{"query", "processes"}, tc.cli...), "nohist", "--json")...)
		cli.Dir = dir
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+dir)
		out, err := cli.Output()
		if err != nil {
			t.Fatalf("cli %v: %v (%s)", tc.cli, err, out)
		}
		var want map[string]interface{}
		if err := json.Unmarshal(out, &want); err != nil {
			t.Fatalf("cli JSON %q: %v", out, err)
		}
		r, got := call(i+1, tc.args)
		if r["isError"] != false {
			t.Errorf("%v: isError=%v", tc.cli, r["isError"])
		}
		if !reflect.DeepEqual(steady(got), steady(want)) {
			t.Errorf("%v: parity mismatch:\n got=%v\nwant=%v", tc.cli, steady(got), steady(want))
		}
	}
	if after := childPIDsOf(t, server.cmd.Process.Pid); !slices.Equal(before, after) {
		t.Errorf("processes spawned or consumed children: before=%v after=%v", before, after)
	}

	// The probes that open other processes stay in a child.
	r, got := call(10, map[string]interface{}{"pid": []int{self}, "modules": true})
	if r["isError"] != false || got["command"] != "query processes" {
		t.Errorf("modules: %v", r)
	}
	if after := childPIDsOf(t, server.cmd.Process.Pid); slices.Equal(before, after) {
		t.Error("modules was answered without a child")
	}
}

// TestMcpProcessesInProcessConcurrencyAndCancel runs in-process `processes`
// calls side by side and cancelled (FILEDO-1556).
func TestMcpProcessesInProcessConcurrencyAndCancel(t *testing.T) {
	tool := mcpTestTools(t)["processes"]
	// No exe: a call that fell back to a child would fail.
	s := &mcpServer{stopDir: t.TempDir(), slots: make(chan struct{}, mcpParallel), running: map[*mcpCall]bool{}}
	newCall := func(id string) *mcpCall {
		return &mcpCall{key: id, cancel: make(chan struct{}), stopFile: filepath.Join(t.TempDir(), id+".stop")}
	}
	raw, _ := json.Marshal(map[string]interface{}{"pid": []int{os.Getpid()}})
	args, err := tool.arguments(raw)
	if err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := s.call(newCall(fmt.Sprint(i)), tool, args)
			if err != nil || res["isError"] != false {
				t.Errorf("worker %d: res=%v err=%v", i, res, err)
				return
			}
			var ans struct {
				Numbers struct{ Matched int }
			}
			if err := json.Unmarshal(res["structuredContent"].(json.RawMessage), &ans); err != nil || ans.Numbers.Matched != 1 {
				t.Errorf("worker %d: matched=%d err=%v", i, ans.Numbers.Matched, err)
			}
		}()
	}
	wg.Wait()

	pre := newCall("pre")
	close(pre.cancel)
	if res, err := s.call(pre, tool, args); res != nil || err != nil {
		t.Errorf("pre-cancelled call: res=%v err=%v, want nil, nil", res, err)
	}
	mid := newCall("mid")
	close(mid.cancel)
	if res, answered := s.callProcesses(mid, []string{"--details", "nohist"}); res != nil || !answered {
		t.Errorf("cancelled while collecting: res=%v answered=%v, want nil, true", res, answered)
	}
}

func TestMcpLeadingSharedOptions(t *testing.T) {
	// Non-matching forms must fall through unchanged.
	for _, args := range [][]string{
		{"mcp", "info"},
		{"--no-history", "mcp", "info"},
		{"--no-history", "mcp", "--help"},
		{`.\mcp`},
	} {
		if _, handled := mcpVerbMain(args); handled {
			t.Errorf("mcpVerbMain(%v) unexpectedly handled", args)
		}
	}

	// Refusal cases in-process.
	runVerb := func(args ...string) (string, string, int) {
		t.Helper()
		var outBuf, errBuf strings.Builder
		oldOut, oldErr := appCmdOut, appCmdErr
		appCmdOut, appCmdErr = &outBuf, &errBuf
		defer func() { appCmdOut, appCmdErr = oldOut, oldErr }()
		code, handled := mcpVerbMain(args)
		if !handled {
			t.Fatalf("mcpVerbMain(%v) was not handled", args)
		}
		return outBuf.String(), errBuf.String(), code
	}

	dir := t.TempDir()
	ev := filepath.Join(dir, "ev.jsonl")
	_, errOut, code := runVerb("--no-history", "--events", ev, "mcp")
	if code != 10 || !strings.Contains(errOut, "event stream") || !strings.Contains(errOut, "--events") {
		t.Errorf("--events mcp: exit %d, stderr %q", code, errOut)
	}
	out, _, code := runVerb("--json", "mcp")
	var resp appCmdResponse
	if err := json.Unmarshal([]byte(out), &resp); err != nil || code != 10 || resp.Reason != reasonUnsupportedJSON {
		t.Errorf("--json mcp: exit %d, err %v, %q", code, err, out)
	}

	// End-to-end subprocess checks against filedoExe.
	if err := os.MkdirAll(filepath.Join(dir, "mcp"), 0o755); err != nil {
		t.Fatal(err)
	}
	runCLI := func(args ...string) (stdout, stderr string, code int) {
		cmd := exec.Command(filedoExe, args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), statedir.EnvOverride+"="+filepath.Join(dir, "state"))
		cmd.Stdin = strings.NewReader("")
		var ob, eb strings.Builder
		cmd.Stdout, cmd.Stderr = &ob, &eb
		_ = cmd.Run()
		return ob.String(), eb.String(), cmd.ProcessState.ExitCode()
	}

	for _, args := range [][]string{
		{"--no-history", "mcp"},
		{"--quiet", "--no-history", "mcp"},
	} {
		so, se, c := runCLI(args...)
		if c != 0 || so != "" {
			t.Errorf("CLI %v: exit %d, stdout %q, stderr %q", args, c, so, se)
		}
	}
	_, se, c := runCLI("--no-history", "--events", ev, "mcp")
	if c != 10 || !strings.Contains(se, "event stream") || !strings.Contains(se, "--events") {
		t.Errorf("CLI --events mcp: exit %d, stderr %q", c, se)
	}
	so, _, c := runCLI("--json", "mcp")
	resp = appCmdResponse{}
	if err := json.Unmarshal([]byte(so), &resp); err != nil || c != 10 || resp.Reason != reasonUnsupportedJSON {
		t.Errorf("CLI --json mcp: exit %d, err %v, stdout %q", c, err, so)
	}
	so, se, c = runCLI("--no-history", "mcp", "--help")
	if c != 0 || !strings.Contains(so+se, "filedo mcp") {
		t.Errorf("CLI --no-history mcp --help: exit %d, out %q", c, so+se)
	}
	so, se, c = runCLI("--no-history", "mcp", "info")
	if c != 0 || !strings.Contains(so+se, "Folder") && !strings.Contains(strings.ToLower(so+se), "info") {
		t.Errorf("CLI --no-history mcp info: exit %d, out %q", c, so+se)
	}
	so, se, c = runCLI("--stop-file", filepath.Join(dir, "stop.txt"), "mcp")
	if c != 10 || !strings.Contains(so+se, "run options") || strings.Contains(so+se, "Unknown command") {
		t.Errorf("CLI --stop-file mcp: exit %d, out %q", c, so+se)
	}
}

// FILEDO-1561: forgiving aliases, stringified arrays, and existing-folder `to`
// work over live JSON-RPC while conflicts and unknown keys still return -32602.
func TestMcpForgivingAliasesOverJSONRPC(t *testing.T) {
	dir := sizesTree(t)
	tree := filepath.Join(dir, "tree")
	dst := filepath.Join(dir, "dst")
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatal(err)
	}
	textFile := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(textFile, []byte("hello needle world\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	c := startMcp(t, dir)
	call := func(id int, name string, args map[string]interface{}) map[string]interface{} {
		t.Helper()
		params, err := json.Marshal(map[string]interface{}{
			"name":      name,
			"arguments": args,
			"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
	}

	treeArr, _ := json.Marshal([]string{tree})
	canonicalList := call(1, "list", map[string]interface{}{"path": tree})
	strPathsList := call(2, "list", map[string]interface{}{"paths": string(treeArr)})
	strPathList := call(3, "list", map[string]interface{}{"path": string(treeArr)})
	wantData := withoutTimes(t, canonicalList["structuredContent"].(map[string]interface{}))
	for label, res := range map[string]map[string]interface{}{"paths stringified": strPathsList, "path stringified": strPathList} {
		if res["isError"] != false {
			t.Fatalf("list %s failed: %v", label, res)
		}
		gotData := withoutTimes(t, res["structuredContent"].(map[string]interface{}))
		if !reflect.DeepEqual(gotData, wantData) {
			t.Errorf("list %s mismatch:\n got=%v\nwant=%v", label, gotData, wantData)
		}
	}

	// copy with `source` + existing-folder `to`.
	cpRes := call(4, "copy", map[string]interface{}{"source": textFile, "to": dst})
	if cpRes["isError"] != false {
		t.Fatalf("copy source+to existing folder failed: %v", cpRes)
	}
	if _, err := os.Stat(filepath.Join(dst, "note.txt")); err != nil {
		t.Fatalf("copied note.txt missing in dst: %v", err)
	}

	// read_text via `file` and `path`.
	for i, key := range []string{"file", "path"} {
		rt := call(5+i, "read_text", map[string]interface{}{key: textFile})
		if rt["isError"] != false || !strings.Contains(rt["content"].([]interface{})[0].(map[string]interface{})["text"].(string), "hello needle world") {
			t.Errorf("read_text %s failed: %v", key, rt)
		}
	}

	// find_text via `path` and single-string `pattern`.
	ft := call(7, "find_text", map[string]interface{}{"path": textFile, "pattern": "needle"})
	if ft["isError"] != false {
		t.Fatalf("find_text alias failed: %v", ft)
	}
	if got := ft["structuredContent"].(map[string]interface{})["numbers"].(map[string]interface{})["matchCount"]; got != float64(1) {
		t.Errorf("find_text matchCount=%v, want 1", got)
	}

	// exists via `path`.
	ex := call(8, "exists", map[string]interface{}{"path": textFile})
	if ex["isError"] != false {
		t.Fatalf("exists alias failed: %v", ex)
	}
	if got := ex["structuredContent"].(map[string]interface{})["data"].(map[string]interface{})["allExist"]; got != true {
		t.Errorf("exists allExist=%v, want true", got)
	}

	// delete via `path` without `yes` stays refused with needs-confirmation.
	del := call(9, "delete", map[string]interface{}{"path": textFile})
	if del["isError"] != true {
		t.Fatalf("delete path without yes should fail: %v", del)
	}
	if got := del["structuredContent"].(map[string]interface{})["reason"]; got != "needs-confirmation" {
		t.Errorf("delete path reason=%v, want needs-confirmation", got)
	}
	if _, err := os.Stat(textFile); err != nil {
		t.Fatalf("unconfirmed delete removed note.txt: %v", err)
	}

	// Conflicts and unknown keys still return JSON-RPC -32602 (mcpInvalidParams).
	badCalls := []struct {
		name string
		args string
	}{
		{"copy", `{"source":"a","sources":["b"],"destination":"dst"}`},
		{"copy", `{"sources":["a"],"to":"b","destination":"dst"}`},
		{"list", `{"path":"tree","paths":["dst"]}`},
		{"delete", `{"path":"note.txt","paths":["note.txt"]}`},
		{"read_text", `{"file":"note.txt","files":["note.txt"]}`},
		{"read_text", `{"path":"note.txt","files":["note.txt"]}`},
		{"copy", `{"sources":["a"],"dest":"dst"}`},
		{"delete", `{"paths":["note.txt"],"permanent":true}`},
		{"sizes", `{"paths":["tree"]}`},
	}
	for i, bc := range badCalls {
		line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s,%s}}`, 20+i, bc.name, bc.args, mcpTestMeta)
		if code := c.errorCode(line); code != mcpInvalidParams {
			t.Errorf("%s %s: code %d, want %d", bc.name, bc.args, code, mcpInvalidParams)
		}
	}
}

func TestMcpTempDirLifecycle(t *testing.T) {
	t.Run("cleanup_rules", func(t *testing.T) {
		root := t.TempDir()
		now := time.Now()

		alive := exec.Command("cmd", "/c", "pause")
		in, err := alive.StdinPipe()
		if err != nil {
			t.Fatal(err)
		}
		if err := alive.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			_ = in.Close()
			_ = alive.Process.Kill()
			_ = alive.Wait()
		})
		livePID := alive.Process.Pid
		liveStart := processStartTime(livePID)
		if liveStart <= 0 {
			t.Fatalf("could not read start time for helper pid %d", livePID)
		}
		me := thisRunOwner()

		makeDir := func(name string, age time.Duration) string {
			p := filepath.Join(root, name)
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			if age > 0 {
				ts := now.Add(-age)
				if err := os.Chtimes(p, ts, ts); err != nil {
					t.Fatal(err)
				}
			}
			return name
		}

		deadOwner := makeDir(fmt.Sprintf("%sp4194300-%s-1", mcpTempPrefix, formatBase36(5)), 0)
		reusedOwner := makeDir(fmt.Sprintf("%sp%d-%s-1", mcpTempPrefix, livePID, formatBase36(liveStart-1)), 0)
		liveOwnerOld := makeDir(fmt.Sprintf("%sp%d-%s-1", mcpTempPrefix, livePID, formatBase36(liveStart)), 48*time.Hour)
		selfOwner := makeDir(fmt.Sprintf("%sp%d-%s-1", mcpTempPrefix, me.PID, formatBase36(me.PIDStart)), 48*time.Hour)
		legacyOld := makeDir(mcpTempPrefix+"legacy-old", 25*time.Hour)
		legacyFresh := makeDir(mcpTempPrefix+"legacy-fresh", time.Hour)
		legacyHeld := mcpTempPrefix + "legacy-held"
		heldDir := filepath.Join(root, legacyHeld)
		if err := os.MkdirAll(heldDir, 0o755); err != nil {
			t.Fatal(err)
		}
		heldFile := filepath.Join(heldDir, "open.lock")
		if err := os.WriteFile(heldFile, []byte("held"), 0o644); err != nil {
			t.Fatal(err)
		}
		releaseHeld := holdFileExclusive(t, heldFile)
		t.Cleanup(releaseHeld)
		oldTime := now.Add(-25 * time.Hour)
		if err := os.Chtimes(heldDir, oldTime, oldTime); err != nil {
			t.Fatal(err)
		}
		unrelatedOld := makeDir("other-temp-old", 48*time.Hour)

		cleanupStaleTempDirs(root, mcpTempPrefix, staleTempDirMaxAge, now)

		for _, name := range []string{deadOwner, reusedOwner, legacyOld} {
			if exists(filepath.Join(root, name)) {
				t.Errorf("%s should have been removed", name)
			}
		}
		for _, name := range []string{liveOwnerOld, selfOwner, legacyFresh, legacyHeld, unrelatedOld} {
			if !exists(filepath.Join(root, name)) {
				t.Errorf("%s should have been kept", name)
			}
		}
	})

	t.Run("normal_failed_killed_and_next_start", func(t *testing.T) {
		tmpRoot := t.TempDir()
		wd := sizesTree(t)

		type localMcp struct {
			cmd   *exec.Cmd
			in    io.WriteCloser
			lines chan []byte
			once  sync.Once
			werr  error
		}
		startOne := func() *localMcp {
			t.Helper()
			cmd := exec.Command(filedoExe, "mcp")
			cmd.Dir = wd
			cmd.Env = envWithTempDir(os.Environ(), tmpRoot, statedir.EnvOverride+"="+wd)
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
			lines := make(chan []byte, 32)
			go func() {
				defer close(lines)
				sc := bufio.NewScanner(out)
				sc.Buffer(make([]byte, 1<<16), 1<<20)
				for sc.Scan() {
					lines <- append([]byte(nil), sc.Bytes()...)
				}
			}()
			s := &localMcp{cmd: cmd, in: in, lines: lines}
			t.Cleanup(func() {
				_ = s.in.Close()
				s.once.Do(func() {
					done := make(chan struct{})
					go func() {
						s.werr = s.cmd.Wait()
						close(done)
					}()
					select {
					case <-done:
					case <-time.After(2 * time.Second):
						_ = s.cmd.Process.Kill()
						<-done
					}
				})
			})
			return s
		}
		waitOne := func(s *localMcp) error {
			s.once.Do(func() { s.werr = s.cmd.Wait() })
			return s.werr
		}
		ping := func(s *localMcp, id int) {
			t.Helper()
			line := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"server/discover","params":{%s}}`, id, mcpTestMeta)
			if _, err := io.WriteString(s.in, line+"\n"); err != nil {
				t.Fatal(err)
			}
			select {
			case raw, ok := <-s.lines:
				if !ok {
					t.Fatal("mcp server closed stdout before ping reply")
				}
				var m map[string]interface{}
				if err := json.Unmarshal(raw, &m); err != nil || m["result"] == nil {
					t.Fatalf("unexpected ping reply: %q (%v)", raw, err)
				}
			case <-time.After(15 * time.Second):
				t.Fatal("timeout waiting for mcp ping reply")
			}
		}

		// Normal run leaves no folder behind.
		s1 := startOne()
		ping(s1, 1)
		if dirs := listPrefixedDirs(t, tmpRoot, mcpTempPrefix); len(dirs) != 1 {
			t.Fatalf("normal start dirs = %v, want 1", dirs)
		}
		_ = s1.in.Close()
		if err := waitOne(s1); err != nil {
			t.Fatalf("normal exit error: %v", err)
		}
		if dirs := listPrefixedDirs(t, tmpRoot, mcpTempPrefix); len(dirs) != 0 {
			t.Fatalf("normal exit left dirs: %v", dirs)
		}

		// Failed JSON-RPC requests and tool call still leave no folder behind on exit.
		s2 := startOne()
		for _, msg := range []string{
			`{"jsonrpc":`,
			`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"sizes","arguments":{"path":"missing"},` + mcpTestMeta + `}}`,
		} {
			if _, err := io.WriteString(s2.in, msg+"\n"); err != nil {
				t.Fatal(err)
			}
			select {
			case _, ok := <-s2.lines:
				if !ok {
					t.Fatal("mcp server closed stdout during error test")
				}
			case <-time.After(15 * time.Second):
				t.Fatal("timeout waiting for mcp error reply")
			}
		}
		_ = s2.in.Close()
		if err := waitOne(s2); err != nil {
			t.Fatalf("error-session exit error: %v", err)
		}
		if dirs := listPrefixedDirs(t, tmpRoot, mcpTempPrefix); len(dirs) != 0 {
			t.Fatalf("error-session exit left dirs: %v", dirs)
		}

		// Killed run leaves its folder, which the next start removes while keeping a live sibling and fresh legacy dir.
		serverA := startOne()
		ping(serverA, 1)
		dirsA := listPrefixedDirs(t, tmpRoot, mcpTempPrefix)
		if len(dirsA) != 1 {
			t.Fatalf("serverA dirs = %v, want 1", dirsA)
		}
		dirA := dirsA[0]

		serverB := startOne()
		ping(serverB, 1)
		dirsAB := listPrefixedDirs(t, tmpRoot, mcpTempPrefix)
		if len(dirsAB) != 2 {
			t.Fatalf("serverA+serverB dirs = %v, want 2", dirsAB)
		}
		dirB := dirsAB[0]
		if dirB == dirA {
			dirB = dirsAB[1]
		}

		legacyOld := mcpTempPrefix + "legacy-old"
		legacyFresh := mcpTempPrefix + "legacy-fresh"
		for name, age := range map[string]time.Duration{legacyOld: 25 * time.Hour, legacyFresh: time.Hour} {
			p := filepath.Join(tmpRoot, name)
			if err := os.MkdirAll(p, 0o755); err != nil {
				t.Fatal(err)
			}
			ts := time.Now().Add(-age)
			if err := os.Chtimes(p, ts, ts); err != nil {
				t.Fatal(err)
			}
		}

		if err := serverA.cmd.Process.Kill(); err != nil {
			t.Fatal(err)
		}
		_ = waitOne(serverA)
		if !exists(filepath.Join(tmpRoot, dirA)) {
			t.Fatalf("killed serverA dir %s disappeared before next start", dirA)
		}

		serverC := startOne()
		ping(serverC, 1)
		if exists(filepath.Join(tmpRoot, dirA)) {
			t.Errorf("next start did not remove killed serverA dir %s", dirA)
		}
		if exists(filepath.Join(tmpRoot, legacyOld)) {
			t.Errorf("next start did not remove old legacy dir %s", legacyOld)
		}
		if !exists(filepath.Join(tmpRoot, dirB)) {
			t.Errorf("next start removed live serverB dir %s", dirB)
		}
		if !exists(filepath.Join(tmpRoot, legacyFresh)) {
			t.Errorf("next start removed fresh legacy dir %s", legacyFresh)
		}
		var dirC string
		for _, d := range listPrefixedDirs(t, tmpRoot, mcpTempPrefix) {
			if d != dirB && d != legacyFresh {
				dirC = d
			}
		}
		if dirC == "" {
			t.Fatalf("could not find serverC dir in %v", listPrefixedDirs(t, tmpRoot, mcpTempPrefix))
		}

		_ = serverB.in.Close()
		_ = serverC.in.Close()
		if err := waitOne(serverB); err != nil {
			t.Errorf("serverB exit: %v", err)
		}
		if err := waitOne(serverC); err != nil {
			t.Errorf("serverC exit: %v", err)
		}
		got := listPrefixedDirs(t, tmpRoot, mcpTempPrefix)
		if !slices.Equal(got, []string{legacyFresh}) {
			t.Errorf("final dirs = %v, want [%s]", got, legacyFresh)
		}
	})
}

// TestMcpMoveInProcessParity proves that permanent one-file same-volume `move`
// calls in `filedo mcp` (both `to` + `replace` and `to` with missing target /
// `--exact`) run in-process without consuming spare children, match the CLI
// envelope and disk state, and leave refused/unsupported moves to a child
// (FILEDO-1769).
func TestMcpMoveInProcessParity(t *testing.T) {
	dir := t.TempDir()
	server := startMcp(t, dir)
	waitChildren := childrenAtWork(t, server.cmd.Process.Pid, 0)
	for _, h := range waitChildren {
		windows.CloseHandle(h)
	}
	beforePIDs := childPIDsOf(t, server.cmd.Process.Pid)

	stripTimes := func(doc map[string]interface{}) map[string]interface{} {
		cp := maps.Clone(doc)
		delete(cp, "elapsedMs")
		delete(cp, "startedAt")
		delete(cp, "finishedAt")
		return cp
	}
	reqID := 1
	callTool := func(name string, args map[string]interface{}) map[string]interface{} {
		t.Helper()
		params, err := json.Marshal(map[string]interface{}{
			"name":      name,
			"arguments": args,
			"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		id, _ := json.Marshal(reqID)
		reqID++
		return server.result(`{"jsonrpc":"2.0","id":` + string(id) + `,"method":"tools/call","params":` + string(params) + `}`)
	}

	inprocCases := []struct {
		name      string
		preDst    bool
		replace   bool
		extraFlag string
	}{
		{name: "replace existing", preDst: true, replace: true, extraFlag: "--replace"},
		{name: "missing target exact", preDst: false, replace: false, extraFlag: "--exact"},
	}

	for _, tc := range inprocCases {
		t.Run(tc.name, func(t *testing.T) {
			mcpDir := t.TempDir()
			cliDir := t.TempDir()
			srcName, dstName := "src.txt", "dst.txt"
			payload := "mcp-move-payload-" + tc.name + "\r\n"

			for _, d := range []string{mcpDir, cliDir} {
				if err := os.WriteFile(filepath.Join(d, srcName), []byte(payload), 0o600); err != nil {
					t.Fatal(err)
				}
				if tc.preDst {
					if err := os.WriteFile(filepath.Join(d, dstName), []byte("old-dst\r\n"), 0o600); err != nil {
						t.Fatal(err)
					}
				}
			}

			cliArgs := []string{"move", filepath.Join(cliDir, srcName), filepath.Join(cliDir, dstName), tc.extraFlag, "--yes", "--permanent", "--no-history", "--json"}
			cli := exec.Command(filedoExe, cliArgs...)
			cli.Dir = cliDir
			cli.Env = append(os.Environ(), statedir.EnvOverride+"="+cliDir)
			wantRaw, err := cli.Output()
			if err != nil {
				t.Fatalf("cli %v: %v (%s)", cliArgs, err, wantRaw)
			}
			var want map[string]interface{}
			if err := json.Unmarshal(wantRaw, &want); err != nil {
				t.Fatalf("cli JSON %q: %v", wantRaw, err)
			}

			mcpArgs := map[string]interface{}{
				"sources": []string{filepath.Join(mcpDir, srcName)},
				"to":      filepath.Join(mcpDir, dstName),
				"yes":     true,
			}
			if tc.replace {
				mcpArgs["replace"] = true
			}
			r := callTool("move", mcpArgs)
			if r["isError"] != false {
				t.Fatalf("isError=%v, want false: %v", r["isError"], r)
			}
			got, ok := r["structuredContent"].(map[string]interface{})
			if !ok {
				t.Fatalf("missing structuredContent: %v", r)
			}
			gotRaw, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			esc := func(p string) string { return strings.ReplaceAll(p, `\`, `\\`) }
			normRaw := strings.ReplaceAll(string(gotRaw), esc(mcpDir), esc(cliDir))
			var gotNorm map[string]interface{}
			if err := json.Unmarshal([]byte(normRaw), &gotNorm); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(stripTimes(gotNorm), stripTimes(want)) {
				t.Errorf("parity mismatch:\n got=%v\nwant=%v", stripTimes(gotNorm), stripTimes(want))
			}

			var textDoc map[string]interface{}
			textRaw := r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
			if err := json.Unmarshal([]byte(textRaw), &textDoc); err != nil {
				t.Fatalf("content text JSON: %v", err)
			}
			if !reflect.DeepEqual(stripTimes(textDoc), stripTimes(got)) {
				t.Errorf("content text differs from structuredContent:\ntext=%v\nstruct=%v", textDoc, got)
			}

			if _, err := os.Stat(filepath.Join(mcpDir, srcName)); !os.IsNotExist(err) {
				t.Errorf("source still exists after move: err=%v", err)
			}
			gotBytes, err := os.ReadFile(filepath.Join(mcpDir, dstName))
			if err != nil || string(gotBytes) != payload {
				t.Errorf("dst bytes: err=%v got=%q want=%q", err, gotBytes, payload)
			}
		})
	}

	afterPIDs := childPIDsOf(t, server.cmd.Process.Pid)
	if !slices.Equal(beforePIDs, afterPIDs) {
		t.Errorf("in-process move spawned or consumed child processes: before=%v after=%v", beforePIDs, afterPIDs)
	}

	// Refused and non-exact-file calls still fall back to a child and behave identically.
	fbDir := t.TempDir()
	src := filepath.Join(fbDir, "a.txt")
	dst := filepath.Join(fbDir, "b.txt")
	folder := filepath.Join(fbDir, "sub")
	if err := os.Mkdir(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(src, []byte("alpha"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dst, []byte("beta"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Missing yes -> refused, files intact.
	rNoYes := callTool("move", map[string]interface{}{"sources": []string{src}, "to": dst, "replace": true})
	if rNoYes["isError"] != true {
		t.Errorf("move without yes: isError=%v, want true", rNoYes["isError"])
	}
	// Conflict without replace -> refused, files intact.
	rConflict := callTool("move", map[string]interface{}{"sources": []string{src}, "to": dst, "yes": true})
	if rConflict["isError"] != true {
		t.Errorf("move conflict without replace: isError=%v, want true", rConflict["isError"])
	}
	// Dry run -> succeeds, files intact.
	rDry := callTool("move", map[string]interface{}{"sources": []string{src}, "to": dst, "replace": true, "yes": true, "dry-run": true})
	if rDry["isError"] != false {
		t.Errorf("move dry-run: isError=%v, want false", rDry["isError"])
	}
	if _, err := os.Stat(src); err != nil {
		t.Fatalf("src vanished during refused/dry-run calls: %v", err)
	}
	// Destination folder -> handled by child, moves into folder.
	rFolder := callTool("move", map[string]interface{}{"sources": []string{src}, "destination": folder, "yes": true})
	if rFolder["isError"] != false {
		t.Errorf("move into destination folder: isError=%v, want false (%v)", rFolder["isError"], rFolder)
	}
	movedInFolder := filepath.Join(folder, "a.txt")
	if _, err := os.Stat(movedInFolder); err != nil {
		t.Errorf("expected %s after move into folder: %v", movedInFolder, err)
	}
	// move_batch -> handled by child.
	batchDst := filepath.Join(fbDir, "batch-out.txt")
	rBatch := callTool("move_batch", map[string]interface{}{
		"items": []map[string]string{{"src": movedInFolder, "dst": batchDst}},
		"yes":   true,
	})
	if rBatch["isError"] != false {
		t.Errorf("move_batch: isError=%v, want false (%v)", rBatch["isError"], rBatch)
	}
	if _, err := os.Stat(batchDst); err != nil {
		t.Errorf("expected %s after move_batch: %v", batchDst, err)
	}
}

// TestMcpRemoteHostHelperProcess is a local stand-in for `ssh <alias> filedo mcp`
// used by TestMcpRemoteHostEndToEnd when FILEDO_TEST_MCP_REMOTE_MODE is set.
func TestMcpRemoteHostHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_MCP_REMOTE_MODE")
	if mode == "" {
		return
	}
	logFile := os.Getenv("FILEDO_TEST_MCP_REMOTE_LOG")
	var logMu sync.Mutex
	logLine := func(s string) {
		if logFile == "" {
			return
		}
		logMu.Lock()
		defer logMu.Unlock()
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(s + "\n")
		_ = f.Close()
	}
	logLine(fmt.Sprintf("PID=%d MODE=%s", os.Getpid(), mode))

	switch mode {
	case "unreachable":
		_, _ = os.Stderr.WriteString("ssh: connect to host box port 22: Connection timed out\n")
		os.Exit(255)
	case "no_mcp":
		_, _ = os.Stderr.WriteString("Unknown command mcp\n")
		os.Exit(1)
	}

	versionStr := os.Getenv("FILEDO_TEST_MCP_REMOTE_VERSION")
	if versionStr == "" {
		versionStr = "2612271500"
	}
	hostTag := os.Getenv("FILEDO_TEST_MCP_TAG")
	barrierDir := os.Getenv("FILEDO_TEST_MCP_BARRIER")
	exitOnPing := os.Getenv("FILEDO_TEST_MCP_EXIT_ON_PING") == "1"
	readTools := []map[string]interface{}{}
	for _, name := range []string{"sizes", "list", "checksum", "find_text", "read_text", "read_archive", "wait", "file_info", "processes", "past", "exists"} {
		readTools = append(readTools, map[string]interface{}{"name": name})
	}

	var outMu sync.Mutex
	writeMsg := func(v interface{}) {
		b, _ := json.Marshal(v)
		outMu.Lock()
		_, _ = os.Stdout.Write(append(b, '\n'))
		outMu.Unlock()
	}
	var waitMu sync.Mutex
	waiters := map[string]chan struct{}{}

	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var req struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  struct {
					Name      string                     `json:"name"`
					Arguments json.RawMessage            `json:"arguments"`
					RequestID json.RawMessage            `json:"requestId"`
					Meta      map[string]json.RawMessage `json:"_meta"`
				} `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			logLine("METHOD=" + req.Method)
			switch req.Method {
			case "initialize":
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"protocolVersion": remoteMCPHandshakeVersion,
						"capabilities": map[string]interface{}{
							"tools":        map[string]interface{}{},
							"experimental": map[string]interface{}{mcpMetaAnswerOnce: map[string]interface{}{}},
						},
						"serverInfo": map[string]interface{}{"name": "filedo", "version": versionStr},
					},
				})
			case "notifications/initialized":
			case "ping":
				if exitOnPing {
					os.Exit(99)
				}
				writeMsg(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{}})
			case "tools/list":
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{"tools": readTools},
				})
			case "notifications/cancelled":
				key := strings.TrimSpace(string(req.Params.RequestID))
				logLine("CANCELLED=" + key)
				waitMu.Lock()
				if ch, ok := waiters[key]; ok {
					close(ch)
					delete(waiters, key)
				}
				waitMu.Unlock()
			case "tools/call":
				logLine("CALL=" + req.Params.Name)
				logLine("ARGS=" + string(bytes.TrimSpace(req.Params.Arguments)))
				if mode == "drop_on_first" {
					os.Exit(99)
				}
				if mode == "is_error" {
					writeMsg(map[string]interface{}{
						"jsonrpc": "2.0",
						"id":      req.ID,
						"result": map[string]interface{}{
							"content":           []map[string]interface{}{{"type": "text", "text": "target does not exist"}},
							"structuredContent": map[string]interface{}{"command": req.Params.Name, "exitCode": 10},
							"isError":           true,
						},
					})
					continue
				}
				if mode == "wait_cancel" && req.Params.Name == "wait" {
					key := strings.TrimSpace(string(req.ID))
					ch := make(chan struct{})
					waitMu.Lock()
					waiters[key] = ch
					waitMu.Unlock()
					go func() {
						select {
						case <-ch:
						case <-time.After(15 * time.Second):
						}
					}()
					continue
				}
				if barrierDir != "" && hostTag != "" {
					_ = os.WriteFile(filepath.Join(barrierDir, hostTag+".entered"), []byte("1"), 0o600)
					deadline := time.Now().Add(5 * time.Second)
					for time.Now().Before(deadline) {
						entries, _ := os.ReadDir(barrierDir)
						if len(entries) >= 2 {
							break
						}
						time.Sleep(10 * time.Millisecond)
					}
				}
				var argsObj interface{}
				_ = json.Unmarshal(req.Params.Arguments, &argsObj)
				payload := map[string]interface{}{
					"command":  req.Params.Name,
					"exitCode": 0,
					"data": map[string]interface{}{
						"pid":   os.Getpid(),
						"tag":   hostTag,
						"args":  argsObj,
						"large": int64(9007199254740993),
					},
				}
				payloadBytes, _ := json.Marshal(payload)
				textVal := string(payloadBytes)
				if string(req.Params.Meta[mcpMetaAnswerOnce]) == "true" {
					textVal = mcpAnswerOnceText
				}
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": textVal}},
						"structuredContent": json.RawMessage(payloadBytes),
						"isError":           false,
					},
				})
			}
		}
		if err != nil {
			os.Exit(0)
		}
	}
}

type chanLineWriter struct {
	ch  chan map[string]interface{}
	buf bytes.Buffer
}

func (w *chanLineWriter) Write(p []byte) (int, error) {
	w.buf.Write(p)
	for {
		data := w.buf.Bytes()
		i := bytes.IndexByte(data, '\n')
		if i < 0 {
			break
		}
		line := bytes.TrimSpace(data[:i])
		var m map[string]interface{}
		if err := json.Unmarshal(line, &m); err == nil {
			w.ch <- m
		}
		w.buf.Next(i + 1)
	}
	return len(p), nil
}

func startMcpRemoteHelper(envPairs ...string) (*remoteMCPProcess, error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMcpRemoteHostHelperProcess$")
	cmd.Env = append(os.Environ(), envPairs...)
	return startRemoteMCPCmd(cmd, nil, false)
}

func newTestInProcMcpServer(t *testing.T, factory func() *remoteMCPPool) (*mcpServer, chan map[string]interface{}) {
	t.Helper()
	out := &chanLineWriter{ch: make(chan map[string]interface{}, 64)}
	s := &mcpServer{
		stopDir:           t.TempDir(),
		out:               out,
		slots:             make(chan struct{}, mcpParallel),
		running:           map[*mcpCall]bool{},
		remotePoolFactory: factory,
		remoteDone:        make(chan struct{}),
	}
	t.Cleanup(func() { s.shutdown() })
	return s, out.ch
}

func waitMcpMsg(t *testing.T, ch chan map[string]interface{}) map[string]interface{} {
	t.Helper()
	select {
	case m := <-ch:
		return m
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for MCP message")
		return nil
	}
}

func TestMcpRemoteHostEndToEnd(t *testing.T) {
	t.Run("reuse_strip_verbatim_and_answer_once", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"box-a"}]}`)
		logPath := filepath.Join(t.TempDir(), "boxa.log")
		var launches atomic.Int32
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
					launches.Add(1)
					return startMcpRemoteHelper(
						"FILEDO_TEST_MCP_REMOTE_MODE=serve",
						"FILEDO_TEST_MCP_REMOTE_LOG="+logPath,
					)
				},
			})
		})

		s.handle([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"read_text","arguments":{"host":"BoxA","files":[{"path":"D:\\remote\\note.txt","lines":"1-5"}]},` + mcpTestMeta + `}}`))
		r1 := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if r1["isError"] != false {
			t.Fatalf("r1 error: %v", r1)
		}
		sc1 := r1["structuredContent"].(map[string]interface{})
		if sc1["host"] != "BoxA" {
			t.Fatalf("r1 host = %v, want BoxA", sc1["host"])
		}
		text1 := r1["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if text1 == mcpAnswerOnceText || !strings.Contains(text1, `"host":"BoxA"`) || !strings.Contains(text1, "9007199254740993") {
			t.Fatalf("r1 content text was not expanded with host/precision: %q", text1)
		}
		args1 := sc1["data"].(map[string]interface{})["args"].(map[string]interface{})
		if _, leaked := args1["host"]; leaked {
			t.Fatalf("host leaked to remote arguments: %v", args1)
		}
		files1 := args1["files"].([]interface{})[0].(map[string]interface{})
		if files1["path"] != `D:\remote\note.txt` || files1["lines"] != "1-5" {
			t.Fatalf("remote path mangled: %v", files1)
		}
		pid1 := sc1["data"].(map[string]interface{})["pid"].(float64)

		// Second call with case-insensitive host, relative path, and local filedo/answerOnce=true.
		onceMeta := `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"filedo/answerOnce":true}`
		s.handle([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"list","arguments":{"host":"boxa","path":"relative\\sub"}` + onceMeta + `}}`))
		r2 := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if r2["isError"] != false {
			t.Fatalf("r2 error: %v", r2)
		}
		sc2 := r2["structuredContent"].(map[string]interface{})
		if sc2["host"] != "BoxA" || sc2["data"].(map[string]interface{})["pid"].(float64) != pid1 {
			t.Fatalf("r2 did not reuse session/host: %v", sc2)
		}
		if gotText := r2["content"].([]interface{})[0].(map[string]interface{})["text"].(string); gotText != mcpAnswerOnceText {
			t.Fatalf("r2 answerOnce text = %q, want %q", gotText, mcpAnswerOnceText)
		}
		if gotPath := sc2["data"].(map[string]interface{})["args"].(map[string]interface{})["path"]; gotPath != `relative\sub` {
			t.Fatalf("relative path was rewritten: %v", gotPath)
		}

		// Third call with UNC path reuses the same child.
		s.handle([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"exists","arguments":{"host":"BOXA","paths":["\\\\srv\\share\\file.txt"]},` + mcpTestMeta + `}}`))
		r3 := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if r3["isError"] != false || r3["structuredContent"].(map[string]interface{})["data"].(map[string]interface{})["pid"].(float64) != pid1 {
			t.Fatalf("r3 did not reuse session: %v", r3)
		}
		if got := launches.Load(); got != 1 {
			t.Fatalf("launches = %d, want 1", got)
		}
		s.shutdown()
		if !waitForProcessExit(int(pid1), 5*time.Second) {
			t.Fatalf("persistent remote child pid %d stayed alive after shutdown", int(pid1))
		}
	})

	t.Run("parallel_two_hosts", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"a"},{"name":"BoxB","ssh":"b"}]}`)
		barrierDir := t.TempDir()
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
					return startMcpRemoteHelper(
						"FILEDO_TEST_MCP_REMOTE_MODE=serve",
						"FILEDO_TEST_MCP_BARRIER="+barrierDir,
						"FILEDO_TEST_MCP_TAG="+host.Name,
					)
				},
			})
		})
		s.handle([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"exists","arguments":{"host":"BoxA","paths":["D:\\a"]},` + mcpTestMeta + `}}`))
		s.handle([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"exists","arguments":{"host":"BoxB","paths":["D:\\b"]},` + mcpTestMeta + `}}`))
		got := map[float64]string{}
		for range 2 {
			m := waitMcpMsg(t, ch)
			r := m["result"].(map[string]interface{})
			if r["isError"] != false {
				t.Fatalf("parallel call failed: %v", m)
			}
			got[m["id"].(float64)] = r["structuredContent"].(map[string]interface{})["host"].(string)
		}
		if got[1] != "BoxA" || got[2] != "BoxB" {
			t.Fatalf("parallel hosts = %v, want {1:BoxA, 2:BoxB}", got)
		}
	})

	t.Run("reconnect_once_on_drop", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"a"}]}`)
		var launches atomic.Int32
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
					mode := "serve"
					if launches.Add(1) == 1 {
						mode = "drop_on_first"
					}
					return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=" + mode)
				},
			})
		})
		s.handle([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"exists","arguments":{"host":"BoxA","paths":["D:\\a"]},` + mcpTestMeta + `}}`))
		r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if r["isError"] != false || r["structuredContent"].(map[string]interface{})["host"] != "BoxA" {
			t.Fatalf("reconnect call failed: %v", r)
		}
		if got := launches.Load(); got != 2 {
			t.Fatalf("launches = %d, want 2", got)
		}
	})

	t.Run("cancel_forwarding", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"a"}]}`)
		logPath := filepath.Join(t.TempDir(), "cancel.log")
		var launches atomic.Int32
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
					launches.Add(1)
					return startMcpRemoteHelper(
						"FILEDO_TEST_MCP_REMOTE_MODE=wait_cancel",
						"FILEDO_TEST_MCP_REMOTE_LOG="+logPath,
					)
				},
			})
		})
		s.handle([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{"host":"BoxA","path":"D:\\flag","exists":true,"timeout":"30s"},` + mcpTestMeta + `}}`))
		deadline := time.Now().Add(5 * time.Second)
		for countPrefix(readLogLines(t, logPath), "CALL=wait") == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("remote wait never arrived; log=%v", readLogLines(t, logPath))
			}
			time.Sleep(10 * time.Millisecond)
		}
		s.handle([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":1}}`))
		deadline = time.Now().Add(5 * time.Second)
		for countPrefix(readLogLines(t, logPath), "CANCELLED=") == 0 {
			if time.Now().After(deadline) {
				t.Fatalf("cancellation was not forwarded; log=%v", readLogLines(t, logPath))
			}
			time.Sleep(10 * time.Millisecond)
		}
		// Follow-up call must arrive first (cancelled call emits no answer) on the same helper PID.
		s.handle([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"exists","arguments":{"host":"BoxA","paths":["D:\\ok"]},` + mcpTestMeta + `}}`))
		m := waitMcpMsg(t, ch)
		if m["id"].(float64) != 2 || m["result"].(map[string]interface{})["isError"] != false {
			t.Fatalf("expected follow-up id=2 answer after cancel, got %v", m)
		}
		if got := launches.Load(); got != 1 {
			t.Fatalf("launches = %d, want 1", got)
		}
	})

	t.Run("errors_no_local_fallback_and_answer_once", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"a"},{"name":"BrokenBox","ssh":"broken"},{"name":"OldBox","ssh":"old"},{"name":"ErrBox","ssh":"err"}]}`)
		localFile := filepath.Join(t.TempDir(), "exists-locally.txt")
		if err := os.WriteFile(localFile, []byte("local"), 0o600); err != nil {
			t.Fatal(err)
		}
		var launches atomic.Int32
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
					launches.Add(1)
					switch host.Name {
					case "BrokenBox":
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=unreachable")
					case "OldBox":
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=no_mcp")
					case "ErrBox":
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=is_error")
					default:
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=serve")
					}
				},
			})
		})
		// Raw device and drive root refused locally before launching SSH.
		for i, p := range []string{`\\.\PhysicalDrive0`, `C:\`} {
			pJSON, _ := json.Marshal(p)
			s.handle([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"sizes","arguments":{"host":"BoxA","path":%s},%s}}`, 1+i, pJSON, mcpTestMeta)))
			r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
			if r["isError"] != true {
				t.Errorf("sizes %s should fail: %v", p, r)
			}
		}
		if launches.Load() != 0 {
			t.Fatalf("device/drive refusals launched %d helper(s), want 0", launches.Load())
		}
		// Unknown host on existing local file must fail naming host and configured hosts.
		localJSON, _ := json.Marshal([]string{localFile})
		s.handle([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"exists","arguments":{"host":"UnknownBox","paths":%s},%s}}`, localJSON, mcpTestMeta)))
		rUnk := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		unkText := rUnk["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if rUnk["isError"] != true || !strings.Contains(unkText, "UnknownBox") || !strings.Contains(unkText, "BoxA") {
			t.Fatalf("unknown host result = %v", rUnk)
		}
		// Unreachable and no_mcp errors name the computer.
		s.handle([]byte(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"exists","arguments":{"host":"BrokenBox","paths":["D:\\x"]},` + mcpTestMeta + `}}`))
		rBroken := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		brokenText := rBroken["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if rBroken["isError"] != true || !strings.Contains(brokenText, "BrokenBox") {
			t.Fatalf("broken host result = %v", rBroken)
		}
		s.handle([]byte(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"exists","arguments":{"host":"OldBox","paths":["D:\\x"]},` + mcpTestMeta + `}}`))
		rOld := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		oldText := rOld["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if rOld["isError"] != true || !strings.Contains(oldText, "OldBox") || !strings.Contains(strings.ToLower(oldText), "mcp") {
			t.Fatalf("old host result = %v", rOld)
		}
		// Remote isError keeps full diagnostic even when local caller sets filedo/answerOnce=true.
		onceMeta := `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"filedo/answerOnce":true}`
		s.handle([]byte(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"exists","arguments":{"host":"ErrBox","paths":["D:\\missing"]}` + onceMeta + `}}`))
		rErr := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		errText := rErr["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if rErr["isError"] != true || errText == mcpAnswerOnceText || !strings.Contains(errText, "ErrBox") || rErr["structuredContent"].(map[string]interface{})["host"] != "ErrBox" {
			t.Fatalf("remote isError with answerOnce = %v", rErr)
		}
		// Empty host, host+from-host conflict, and unsupported tool with from-host return -32602.
		for i, line := range []string{
			`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"exists","arguments":{"host":"","paths":["D:\\x"]},` + mcpTestMeta + `}}`,
			`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"compare","arguments":{"host":"BoxA","from-host":"BoxB","source":"a","destination":"b"},` + mcpTestMeta + `}}`,
			`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"list","arguments":{"from-host":"BoxA","path":"D:\\x"},` + mcpTestMeta + `}}`,
		} {
			s.handle([]byte(line))
			m := waitMcpMsg(t, ch)
			e, ok := m["error"].(map[string]interface{})
			if !ok || int(e["code"].(float64)) != mcpInvalidParams {
				t.Errorf("case %d: got %v, want error code %d", i, m, mcpInvalidParams)
			}
		}
	})

	t.Run("wait_reboot_online_absent_and_condition_forward", func(t *testing.T) {
		writePoolHosts(t, `{"hosts":[{"name":"RebootBox","ssh":"rb"},{"name":"AbsentBox","ssh":"ab"},{"name":"CondBox","ssh":"cb"}]}`)
		var rebootCalls, absentCalls atomic.Int32
		condLog := filepath.Join(t.TempDir(), "cond.log")
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
					switch host.Name {
					case "RebootBox":
						if rebootCalls.Add(1) <= 2 {
							return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=unreachable")
						}
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=serve", "FILEDO_TEST_MCP_REMOTE_VERSION=2612271500")
					case "AbsentBox":
						if absentCalls.Add(1) == 1 {
							return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=serve", "FILEDO_TEST_MCP_EXIT_ON_PING=1")
						}
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=unreachable")
					default:
						return startMcpRemoteHelper("FILEDO_TEST_MCP_REMOTE_MODE=serve", "FILEDO_TEST_MCP_REMOTE_LOG="+condLog)
					}
				},
			})
		})

		// Online recovery after 2 failed probes.
		s.handle([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"wait","arguments":{"host":"RebootBox","timeout":"20s","poll":"15ms"},` + mcpTestMeta + `}}`))
		rOn := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		scOn := rOn["structuredContent"].(map[string]interface{})
		dataOn := scOn["data"].(map[string]interface{})
		if rOn["isError"] != false || scOn["host"] != "RebootBox" || dataOn["condition"] != "host-online" || dataOn["satisfied"] != true || dataOn["attempts"].(float64) != 3 || dataOn["remoteVersion"] != "2612271500" {
			t.Fatalf("wait host-online = %v", rOn)
		}

		// Absent: first probe succeeds (still up), second ping drops and reconnect is unreachable -> satisfied.
		s.handle([]byte(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"wait","arguments":{"host":"AbsentBox","absent":true,"timeout":"20s","poll":"15ms"},` + mcpTestMeta + `}}`))
		rAb := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		scAb := rAb["structuredContent"].(map[string]interface{})
		dataAb := scAb["data"].(map[string]interface{})
		if rAb["isError"] != false || scAb["host"] != "AbsentBox" || dataAb["condition"] != "host-absent" || dataAb["satisfied"] != true || dataAb["attempts"].(float64) != 2 {
			t.Fatalf("wait host-absent = %v", rAb)
		}

		// Wait with a file condition forwards to the remote host verbatim.
		s.handle([]byte(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"wait","arguments":{"host":"CondBox","path":"D:\\ready.flag","exists":true,"timeout":"20s"},` + mcpTestMeta + `}}`))
		rCond := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		scCond := rCond["structuredContent"].(map[string]interface{})
		condArgs := scCond["data"].(map[string]interface{})["args"].(map[string]interface{})
		if rCond["isError"] != false || scCond["host"] != "CondBox" || condArgs["path"] != `D:\ready.flag` || condArgs["host"] != nil {
			t.Fatalf("wait condition forward = %v", rCond)
		}
		if countPrefix(readLogLines(t, condLog), "CALL=wait") != 1 {
			t.Fatalf("expected wait tool call forwarded to CondBox; log=%v", readLogLines(t, condLog))
		}
	})
}

func TestMcpHostSubprocess(t *testing.T) {
	dir := sizesTree(t)
	if err := os.WriteFile(filepath.Join(dir, cliSettingsFileName), []byte(`{"hosts":[{"name":"BoxA","ssh":"box-a"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	c := startMcp(t, dir)
	list := c.result(`{"jsonrpc":"2.0","id":1,"method":"tools/list","params":{` + mcpTestMeta + `}}`)["tools"].([]interface{})
	list = mcpConstantFunctions(list)
	if want := len(mcpFuncs) + 3 + len(mcpGroupDefs); len(list) != want {
		t.Fatalf("tools/list count = %d, want %d", len(list), want)
	}
	bgSet := map[string]bool{
		"copy": true, "move": true, "copy_batch": true, "move_batch": true, "delete": true,
		"compare": true, "checksum": true, "sizes": true, "find_text": true,
	}
	hostSet := map[string]bool{
		"sizes": true, "list": true, "checksum": true, "compare": true, "find_text": true, "read_text": true, "read_archive": true,
		"replace_text": true, "write_text": true, "copy": true, "move": true, "copy_batch": true, "move_batch": true, "delete": true, "undo": true,
		"wait": true, "file_info": true, "processes": true, "past": true, "exists": true,
		"android_log": true, "android_packages": true, "power": true, "background_run": true,
	}
	crossHostSet := map[string]bool{
		"compare": true, "copy": true, "move": true, "copy_batch": true, "move_batch": true,
	}
	for _, raw := range list {
		tool := raw.(map[string]interface{})
		name := tool["name"].(string)
		props := tool["inputSchema"].(map[string]interface{})["properties"].(map[string]interface{})
		if _, has := props["host"]; has != hostSet[name] {
			t.Errorf("%s: hasHost=%v, want %v", name, has, hostSet[name])
		}
		if _, has := props["from-host"]; has != crossHostSet[name] {
			t.Errorf("%s: hasFromHost=%v, want %v", name, has, crossHostSet[name])
		}
		if _, has := props["to-host"]; has != crossHostSet[name] {
			t.Errorf("%s: hasToHost=%v, want %v", name, has, crossHostSet[name])
		}
		if _, has := props["background"]; has != bgSet[name] {
			t.Errorf("%s: hasBackground=%v, want %v", name, has, bgSet[name])
		}
	}
	// Local read without host stays unchanged and carries no "host" key.
	localJSON, _ := json.Marshal([]string{filepath.Join(dir, "tree")})
	rLocal := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"exists","arguments":{"paths":%s},%s}}`, localJSON, mcpTestMeta))
	if rLocal["isError"] != false {
		t.Fatalf("local exists failed: %v", rLocal)
	}
	if _, has := rLocal["structuredContent"].(map[string]interface{})["host"]; has {
		t.Fatalf("local answer unexpectedly carried host: %v", rLocal["structuredContent"])
	}
	// Unknown host never falls back to local file.
	rUnk := c.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"exists","arguments":{"host":"MissingBox","paths":%s},%s}}`, localJSON, mcpTestMeta))
	unkText := rUnk["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
	if rUnk["isError"] != true || !strings.Contains(unkText, "MissingBox") || !strings.Contains(unkText, "BoxA") {
		t.Fatalf("unknown host in subprocess = %v", rUnk)
	}
	// Combining host with from-host/to-host is refused with -32602.
	if code := c.errorCode(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"compare","arguments":{"host":"BoxA","from-host":"BoxB","source":"a","destination":"b"},` + mcpTestMeta + `}}`); code != mcpInvalidParams {
		t.Fatalf("compare with host+from-host code = %d, want %d", code, mcpInvalidParams)
	}
	// Android-only tools refuse missing host and Windows SSH host with exit 10.
	rNoHost := c.result(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"android_log","arguments":{},` + mcpTestMeta + `}}`)
	noHostSC, _ := rNoHost["structuredContent"].(map[string]interface{})
	if rNoHost["isError"] != true || noHostSC["exitCode"].(float64) != 10 || !strings.Contains(noHostSC["message"].(string), "Android") {
		t.Fatalf("android_log without host = %v", rNoHost)
	}
	rWinPkg := c.result(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"android_packages","arguments":{"host":"BoxA"},` + mcpTestMeta + `}}`)
	winPkgSC, _ := rWinPkg["structuredContent"].(map[string]interface{})
	if rWinPkg["isError"] != true || winPkgSC["exitCode"].(float64) != 10 || !strings.Contains(winPkgSC["message"].(string), "BoxA") {
		t.Fatalf("android_packages on Windows SSH host = %v", rWinPkg)
	}
}

// TestMcpRemoteWriteHelperProcess is a local stand-in for `ssh <alias> filedo mcp`
// supporting the 8 write/undo tools plus exists(resolve=true), undo dry-run, and past.
func TestMcpRemoteWriteHelperProcess(t *testing.T) {
	mode := os.Getenv("FILEDO_TEST_MCP_REMOTE_WRITE_MODE")
	if mode == "" {
		return
	}
	logFile := os.Getenv("FILEDO_TEST_MCP_REMOTE_LOG")
	var logMu sync.Mutex
	logLine := func(s string) {
		if logFile == "" {
			return
		}
		logMu.Lock()
		defer logMu.Unlock()
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(s + "\n")
		_ = f.Close()
	}
	logLine(fmt.Sprintf("PID=%d MODE=%s", os.Getpid(), mode))

	var existsMap map[string]remoteExistsEntry
	if raw := os.Getenv("FILEDO_TEST_MCP_EXISTS_MAP"); raw != "" {
		_ = json.Unmarshal([]byte(raw), &existsMap)
	}
	var undoAffected []string
	hasUndoAffected := false
	if raw := os.Getenv("FILEDO_TEST_MCP_UNDO_AFFECTED"); raw != "" {
		hasUndoAffected = json.Unmarshal([]byte(raw), &undoAffected) == nil
	}

	toolNames := []string{
		"sizes", "list", "checksum", "find_text", "read_text", "read_archive",
		"replace_text", "write_text", "copy", "move", "copy_batch", "move_batch", "delete", "undo",
		"wait", "file_info", "processes", "past", "exists",
	}
	tools := make([]map[string]interface{}, 0, len(toolNames))
	for _, name := range toolNames {
		tools = append(tools, map[string]interface{}{"name": name})
	}

	writeMsg := func(v interface{}) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadBytes('\n')
		line = bytes.TrimSpace(line)
		if len(line) > 0 {
			var req struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  struct {
					Name      string                     `json:"name"`
					Arguments map[string]json.RawMessage `json:"arguments"`
					Meta      map[string]json.RawMessage `json:"_meta"`
				} `json:"params"`
			}
			if json.Unmarshal(line, &req) != nil {
				continue
			}
			switch req.Method {
			case "initialize":
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"protocolVersion": remoteMCPHandshakeVersion,
						"capabilities": map[string]interface{}{
							"tools":        map[string]interface{}{},
							"experimental": map[string]interface{}{mcpMetaAnswerOnce: map[string]interface{}{}},
						},
						"serverInfo": map[string]interface{}{"name": "filedo", "version": "2612271600"},
					},
				})
			case "notifications/initialized":
			case "ping":
				writeMsg(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{}})
			case "tools/list":
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result":  map[string]interface{}{"tools": tools},
				})
			case "tools/call":
				argsBytes, _ := json.Marshal(req.Params.Arguments)
				logLine("CALL=" + req.Params.Name + " ARGS=" + string(argsBytes))
				isUndoRestore := false
				if req.Params.Name == "undo" {
					_, isUndoRestore = req.Params.Arguments["run-id"]
				}
				isUndoDryRun := isUndoRestore && mcpBoolOn(req.Params.Arguments["dry-run"])
				isMutatingCall := req.Params.Name == "replace_text" || req.Params.Name == "write_text" ||
					req.Params.Name == "copy" || req.Params.Name == "move" ||
					req.Params.Name == "copy_batch" || req.Params.Name == "move_batch" ||
					req.Params.Name == "delete" || (isUndoRestore && !isUndoDryRun)

				if mode == "drop_on_write" && (isMutatingCall || (isUndoRestore && isUndoDryRun && os.Getenv("FILEDO_TEST_MCP_DROP_ON_DRY") == "1")) {
					os.Exit(99)
				}
				if mode == "drop_on_undo_list_once" && req.Params.Name == "undo" && !isUndoRestore {
					os.Exit(99)
				}

				var payload map[string]interface{}
				switch req.Params.Name {
				case "exists":
					var paths []string
					_ = json.Unmarshal(req.Params.Arguments["paths"], &paths)
					entries := make([]remoteExistsEntry, 0, len(paths))
					for _, p := range paths {
						if e, ok := existsMap[strings.ToLower(p)]; ok {
							e.Path = p
							entries = append(entries, e)
						} else {
							f := false
							entries = append(entries, remoteExistsEntry{Path: p, Exists: &f})
						}
					}
					payload = map[string]interface{}{
						"command":  "exists",
						"exitCode": 0,
						"verdict":  "Done",
						"data":     map[string]interface{}{"paths": entries},
					}
				case "undo":
					if isUndoRestore {
						data := map[string]interface{}{
							"pid":    os.Getpid(),
							"args":   req.Params.Arguments,
							"source": "remote-undo-journal",
						}
						if isUndoDryRun && hasUndoAffected {
							data["affectedPaths"] = undoAffected
						}
						payload = map[string]interface{}{
							"command":  "undo",
							"exitCode": 0,
							"verdict":  "Done",
							"data":     data,
						}
					} else {
						payload = map[string]interface{}{
							"command":  "undo",
							"exitCode": 0,
							"verdict":  "Done",
							"data": map[string]interface{}{
								"pid":  os.Getpid(),
								"runs": []map[string]interface{}{{"id": 42, "command": "delete", "origin": "remote"}},
							},
						}
					}
				case "past":
					payload = map[string]interface{}{
						"command":  "query past",
						"exitCode": 0,
						"verdict":  "Done",
						"data": map[string]interface{}{
							"entries": []map[string]interface{}{{"command": "write-text", "origin": "remote-history"}},
						},
					}
				default:
					payload = map[string]interface{}{
						"command":  req.Params.Name,
						"exitCode": 0,
						"verdict":  "Done",
						"numbers":  map[string]interface{}{"changed": 1},
						"message":  "ok",
						"data": map[string]interface{}{
							"pid":  os.Getpid(),
							"args": req.Params.Arguments,
						},
					}
				}
				payloadBytes, _ := json.Marshal(payload)
				textVal := string(payloadBytes)
				if string(req.Params.Meta[mcpMetaAnswerOnce]) == "true" {
					textVal = mcpAnswerOnceText
				}
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"content":           []map[string]interface{}{{"type": "text", "text": textVal}},
						"structuredContent": json.RawMessage(payloadBytes),
						"isError":           false,
					},
				})
			}
		}
		if err != nil {
			os.Exit(0)
		}
	}
}

func startMcpRemoteWriteHelper(envPairs ...string) (*remoteMCPProcess, error) {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMcpRemoteWriteHelperProcess$")
	cmd.Env = append(os.Environ(), envPairs...)
	return startRemoteMCPCmd(cmd, nil, false)
}

func TestMcpRemoteHostWriteEndToEnd(t *testing.T) {
	t.Run("all_8_tools_forward_verbatim_tag_host_answer_once_and_history", func(t *testing.T) {
		savedNoHist := noHistoryFlag
		noHistoryFlag = false
		t.Cleanup(func() { noHistoryFlag = savedNoHist })

		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"box-a"}]}`)
		stateDir := os.Getenv(statedir.EnvOverride)
		logPath := filepath.Join(t.TempDir(), "write.log")
		var launches atomic.Int32
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
					launches.Add(1)
					return startMcpRemoteWriteHelper(
						"FILEDO_TEST_MCP_REMOTE_WRITE_MODE=serve",
						"FILEDO_TEST_MCP_REMOTE_LOG="+logPath,
					)
				},
			})
		})

		onceMeta := `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"filedo/answerOnce":true}`
		calls := []struct {
			id      int
			name    string
			args    string
			once    bool
			wantCmd string
			wantTgt string
		}{
			{1, "replace_text", `{"host":"BoxA","paths":["D:\\remote\\a.txt"],"pairs":[{"old":"foo","new":"bar"}]}`, false, "replace_text", `D:\remote\a.txt`},
			{2, "write_text", `{"host":"BoxA","path":"D:\\remote\\note.txt","text":"hi","mode":"replace"}`, true, "write_text", `D:\remote\note.txt`},
			{3, "write_text", `{"host":"BoxA","writes":[{"path":"relative\\one.txt","text":"1"},{"path":"\\\\srv\\share\\two.txt","text":"2"}]}`, false, "write_text", `relative\one.txt (+1 more)`},
			{4, "copy", `{"host":"BoxA","sources":["D:\\src\\a.txt"],"destination":"D:\\dst"}`, false, "copy", `D:\src\a.txt -> D:\dst`},
			{5, "move", `{"host":"BoxA","sources":["D:\\src\\b.txt"],"to":"D:\\dst\\b2.txt","yes":true}`, false, "move", `D:\src\b.txt -> D:\dst\b2.txt`},
			{6, "copy_batch", `{"host":"BoxA","items":[{"src":"D:\\s1.txt","dst":"D:\\d1.txt"},{"src":"D:\\s2.txt","dst":"D:\\d2.txt"}]}`, false, "copy_batch", `D:\s1.txt -> D:\d1.txt (+1 more)`},
			{7, "move_batch", `{"host":"BoxA","items":[{"src":"D:\\m1.txt","dst":"D:\\n1.txt"}],"yes":true}`, false, "move_batch", `D:\m1.txt -> D:\n1.txt`},
			{8, "delete", `{"host":"BoxA","paths":["D:\\tmp\\gone.txt"],"yes":true}`, false, "delete", `D:\tmp\gone.txt`},
			{9, "undo", `{"host":"BoxA","limit":5}`, false, "", ""},
			{10, "undo", `{"host":"BoxA","run-id":42}`, false, "undo", "run 42"},
			{11, "past", `{"host":"BoxA","topic":"processes"}`, false, "", ""},
		}
		for _, tc := range calls {
			meta := "," + mcpTestMeta
			if tc.once {
				meta = onceMeta
			}
			s.handle([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"%s","arguments":%s%s}}`, tc.id, tc.name, tc.args, meta)))
			r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
			if r["isError"] != false {
				t.Fatalf("call %d (%s) error: %v", tc.id, tc.name, r)
			}
			sc := r["structuredContent"].(map[string]interface{})
			if sc["host"] != "BoxA" {
				t.Fatalf("call %d (%s) host = %v, want BoxA", tc.id, tc.name, sc["host"])
			}
			text := r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
			if tc.once && text != mcpAnswerOnceText {
				t.Fatalf("call %d (%s) expected answerOnce text, got %q", tc.id, tc.name, text)
			}
			if !tc.once && (text == mcpAnswerOnceText || !strings.Contains(text, `"host":"BoxA"`)) {
				t.Fatalf("call %d (%s) expected expanded content with host, got %q", tc.id, tc.name, text)
			}
			if dataArgs, ok := sc["data"].(map[string]interface{})["args"].(map[string]interface{}); ok {
				if _, leaked := dataArgs["host"]; leaked {
					t.Fatalf("call %d (%s) leaked host to remote: %v", tc.id, tc.name, dataArgs)
				}
			}
			if tc.id == 3 {
				writes := sc["data"].(map[string]interface{})["args"].(map[string]interface{})["writes"].([]interface{})
				p0 := writes[0].(map[string]interface{})["path"].(string)
				p1 := writes[1].(map[string]interface{})["path"].(string)
				if p0 != `relative\one.txt` || p1 != `\\srv\share\two.txt` {
					t.Fatalf("write_text paths mangled: %q %q", p0, p1)
				}
			}
			if tc.id == 9 {
				runs := sc["data"].(map[string]interface{})["runs"].([]interface{})
				if runs[0].(map[string]interface{})["origin"] != "remote" {
					t.Fatalf("undo list did not use remote journal: %v", runs)
				}
			}
			if tc.id == 10 {
				if sc["data"].(map[string]interface{})["source"] != "remote-undo-journal" {
					t.Fatalf("undo restore did not use remote journal: %v", sc)
				}
			}
			if tc.id == 11 {
				entries := sc["data"].(map[string]interface{})["entries"].([]interface{})
				if entries[0].(map[string]interface{})["origin"] != "remote-history" {
					t.Fatalf("past did not use remote history: %v", entries)
				}
			}
		}
		if got := launches.Load(); got != 1 {
			t.Fatalf("launches = %d, want 1 (session reused)", got)
		}

		// Local history holds strictly the 9 mutating calls (not undo list, not past).
		hist, err := readMergedHistory(filepath.Join(stateDir, "history.json"))
		if err != nil {
			t.Fatalf("readMergedHistory: %v", err)
		}
		if len(hist) != 9 {
			t.Fatalf("got %d local history entries, want 9: %+v", len(hist), hist)
		}
		idx := 0
		for _, tc := range calls {
			if tc.wantCmd == "" {
				continue
			}
			e := hist[idx]
			idx++
			if e.Host != "BoxA" || e.Operation != tc.wantCmd || e.Target != tc.wantTgt || e.ExitCode != 0 {
				t.Errorf("history[%d] = {host:%q op:%q target:%q exit:%d}, want {BoxA %s %s 0}", idx-1, e.Host, e.Operation, e.Target, e.ExitCode, tc.wantCmd, tc.wantTgt)
			}
		}

		// s.noHistory suppresses local recording.
		s.noHistory = true
		s.handle([]byte(`{"jsonrpc":"2.0","id":20,"method":"tools/call","params":{"name":"write_text","arguments":{"host":"BoxA","path":"D:\\remote\\nohist.txt","text":"skip"},` + mcpTestMeta + `}}`))
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != false {
			t.Fatalf("noHistory write failed: %v", r)
		}
		histAfter, err := readMergedHistory(filepath.Join(stateDir, "history.json"))
		if err != nil || len(histAfter) != 9 {
			t.Fatalf("s.noHistory leaked entry: len=%d err=%v", len(histAfter), err)
		}

		// Unknown nested key returns -32602 without calling remote.
		beforeLog := len(readLogLines(t, logPath))
		s.handle([]byte(`{"jsonrpc":"2.0","id":21,"method":"tools/call","params":{"name":"copy_batch","arguments":{"host":"BoxA","items":[{"src":"D:\\a","dst":"D:\\b","bad":1}]},` + mcpTestMeta + `}}`))
		m := waitMcpMsg(t, ch)
		if e, ok := m["error"].(map[string]interface{}); !ok || int(e["code"].(float64)) != mcpInvalidParams {
			t.Fatalf("nested unknown arg = %v, want code %d", m, mcpInvalidParams)
		}
		if len(readLogLines(t, logPath)) != beforeLog {
			t.Fatalf("nested unknown arg reached remote")
		}
	})

	t.Run("readonly_guard_all_bypasses_and_flags", func(t *testing.T) {
		savedNoHist := noHistoryFlag
		noHistoryFlag = false
		t.Cleanup(func() { noHistoryFlag = savedNoHist })

		writePoolHosts(t, `{"hosts":[{"name":"BoxA","ssh":"box-a","readOnly":["D:\\Safe"]},{"name":"BoxB","ssh":"box-b","readOnly":["D:\\Parent\\Safe"]}]}`)
		stateDir := os.Getenv(statedir.EnvOverride)
		trueVal := true
		existsMap := map[string]remoteExistsEntry{
			`d:\safe`:             {Exists: &trueVal, Kind: "dir", Final: `D:\Safe`},
			`d:\safe\a.txt`:       {Exists: &trueVal, Kind: "file", Final: `D:\Safe\a.txt`},
			`d:\safe\x.txt`:       {Exists: &trueVal, Kind: "file", Final: `D:\Safe\x.txt`},
			`d:\safe~1\x.txt`:     {Exists: &trueVal, Kind: "file", Final: `D:\Safe\x.txt`},
			`d:\safe~1\a.txt`:     {Exists: &trueVal, Kind: "file", Final: `D:\Safe\a.txt`},
			`d:\linktosafe\x.txt`: {Exists: &trueVal, Kind: "file", Final: `D:\Safe\x.txt`},
			`d:\parent`:           {Exists: &trueVal, Kind: "dir", Final: `D:\Parent`},
			`d:\parent\safe`:      {Exists: &trueVal, Kind: "dir", Final: `D:\Parent\Safe`},
			`d:\work`:             {Exists: &trueVal, Kind: "dir", Final: `D:\Work`},
			`d:\work\ok.txt`:      {Exists: &trueVal, Kind: "file", Final: `D:\Work\ok.txt`},
		}
		existsJSON, _ := json.Marshal(existsMap)

		logA := filepath.Join(t.TempDir(), "boxa.log")
		logB := filepath.Join(t.TempDir(), "boxb.log")
		undoEnv := `["D:\\Safe\\restored.txt"]`
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
					logPath := logA
					if host.Name == "BoxB" {
						logPath = logB
					}
					return startMcpRemoteWriteHelper(
						"FILEDO_TEST_MCP_REMOTE_WRITE_MODE=serve",
						"FILEDO_TEST_MCP_REMOTE_LOG="+logPath,
						"FILEDO_TEST_MCP_EXISTS_MAP="+string(existsJSON),
						"FILEDO_TEST_MCP_UNDO_AFFECTED="+undoEnv,
					)
				},
			})
		})

		onceMeta := `,"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientCapabilities":{},"filedo/answerOnce":true}`
		refusals := []struct {
			name   string
			args   string
			host   string
			folder string
			once   bool
		}{
			{"write_text", `{"host":"BoxA","path":"d:/safe/x.txt","text":"no","mode":"replace","create-parents":true}`, "BoxA", `D:\Safe`, true},
			{"write_text", `{"host":"BoxA","path":"\\\\?\\D:\\Safe\\x.txt","text":"no"}`, "BoxA", `D:\Safe`, false},
			{"write_text", `{"host":"BoxA","path":"D:\\Work\\..\\Safe\\x.txt","text":"no"}`, "BoxA", `D:\Safe`, false},
			{"write_text", `{"host":"BoxA","path":"D:\\SAFE~1\\x.txt","text":"no"}`, "BoxA", `D:\Safe`, false},
			{"write_text", `{"host":"BoxA","path":"D:\\LinkToSafe\\x.txt","text":"no"}`, "BoxA", `D:\Safe`, false},
			{"write_text", `{"host":"BoxA","writes":[{"path":"D:\\Work\\ok.txt","text":"ok"},{"path":"D:\\Safe\\x.txt","text":"no"}]}`, "BoxA", `D:\Safe`, false},
			{"replace_text", `{"host":"BoxA","paths":["D:\\Safe\\*.txt"],"pairs":[{"old":"a","new":"b"}],"dry-run":true}`, "BoxA", `D:\Safe`, false},
			{"copy", `{"host":"BoxA","sources":["D:\\Work\\ok.txt"],"destination":"D:\\Safe","replace":true}`, "BoxA", `D:\Safe`, false},
			{"move", `{"host":"BoxA","sources":["D:\\Safe\\a.txt"],"destination":"D:\\Work","yes":true,"replace":true}`, "BoxA", `D:\Safe`, false},
			{"move", `{"host":"BoxA","sources":["D:\\Work\\ok.txt"],"to":"D:\\Safe\\x.txt","yes":true}`, "BoxA", `D:\Safe`, false},
			{"move", `{"host":"BoxB","sources":["D:\\Parent"],"destination":"D:\\Other","yes":true}`, "BoxB", `D:\Parent\Safe`, false},
			{"copy_batch", `{"host":"BoxA","items":[{"src":"D:\\Work\\ok.txt","dst":"D:\\Safe\\x.txt"}]}`, "BoxA", `D:\Safe`, false},
			{"move_batch", `{"host":"BoxA","items":[{"src":"D:\\SAFE~1\\a.txt","dst":"D:\\Work\\a.txt"}],"yes":true}`, "BoxA", `D:\Safe`, false},
			{"delete", `{"host":"BoxA","paths":["D:\\Safe\\x.txt"],"yes":true,"allow-missing":true,"dry-run":true}`, "BoxA", `D:\Safe`, false},
			{"delete", `{"host":"BoxA","paths":["D:\\SAFE~1\\x.txt"],"yes":true}`, "BoxA", `D:\Safe`, false},
			{"delete", `{"host":"BoxB","paths":["D:\\Parent"],"yes":true,"dry-run":true}`, "BoxB", `D:\Parent\Safe`, false},
			{"undo", `{"host":"BoxA","run-id":42,"dry-run":true}`, "BoxA", `D:\Safe`, false},
		}
		for i, rc := range refusals {
			meta := "," + mcpTestMeta
			if rc.once {
				meta = onceMeta
			}
			s.handle([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":"%s","arguments":%s%s}}`, i+1, rc.name, rc.args, meta)))
			r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
			if r["isError"] != true {
				t.Fatalf("refusal %d (%s %s) unexpectedly succeeded: %v", i, rc.name, rc.args, r)
			}
			sc := r["structuredContent"].(map[string]interface{})
			data := sc["data"].(map[string]interface{})
			msg := sc["message"].(string)
			text := r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
			if sc["status"] != "refused" || sc["exitCode"].(float64) != 10 || sc["reason"] != reasonRemoteReadOnly {
				t.Fatalf("refusal %d unexpected envelope: %v", i, sc)
			}
			if data["readOnlyFolder"] != rc.folder || data["host"] != rc.host {
				t.Fatalf("refusal %d data = %v, want folder=%s host=%s", i, data, rc.folder, rc.host)
			}
			if !strings.Contains(msg, rc.folder) || !strings.Contains(msg, rc.host) || text == mcpAnswerOnceText {
				t.Fatalf("refusal %d msg=%q text=%q missing folder/host or shortened by answerOnce", i, msg, text)
			}
		}

		// Zero mutating RPCs reached BoxA or BoxB (only exists and undo dry-run probes).
		for _, logPath := range []string{logA, logB} {
			for _, line := range readLogLines(t, logPath) {
				if strings.HasPrefix(line, "PID=") || strings.HasPrefix(line, "CALL=exists ") {
					continue
				}
				if strings.HasPrefix(line, "CALL=undo ") && strings.Contains(line, `"dry-run":true`) {
					continue
				}
				t.Fatalf("refused call leaked remote RPC in %s: %s", logPath, line)
			}
		}

		// Every refusal was recorded in local history.
		hist, err := readMergedHistory(filepath.Join(stateDir, "history.json"))
		if err != nil {
			t.Fatalf("readMergedHistory: %v", err)
		}
		if len(hist) != len(refusals) {
			t.Fatalf("got %d refusal history entries, want %d", len(hist), len(refusals))
		}
		for i, rc := range refusals {
			if hist[i].Host != rc.host || hist[i].ExitCode != 10 || hist[i].Reason != reasonRemoteReadOnly {
				t.Errorf("refusal history[%d] = {host:%q exit:%d reason:%q}, want {%s 10 %s}", i, hist[i].Host, hist[i].ExitCode, hist[i].Reason, rc.host, reasonRemoteReadOnly)
			}
		}

		// Copy FROM a readOnly folder TO a writable folder is allowed, and undo list is allowed.
		s.handle([]byte(`{"jsonrpc":"2.0","id":100,"method":"tools/call","params":{"name":"copy","arguments":{"host":"BoxA","sources":["D:\\Safe\\a.txt"],"destination":"D:\\Work"},` + mcpTestMeta + `}}`))
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != false {
			t.Fatalf("copy from readOnly to writable failed: %v", r)
		}
		s.handle([]byte(`{"jsonrpc":"2.0","id":101,"method":"tools/call","params":{"name":"undo","arguments":{"host":"BoxA"},` + mcpTestMeta + `}}`))
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != false {
			t.Fatalf("undo list with readOnly failed: %v", r)
		}
		// s.noHistory suppresses recording read-only refusals too.
		s.noHistory = true
		s.handle([]byte(`{"jsonrpc":"2.0","id":102,"method":"tools/call","params":{"name":"delete","arguments":{"host":"BoxA","paths":["D:\\Safe\\x.txt"],"yes":true},` + mcpTestMeta + `}}`))
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != true {
			t.Fatalf("noHistory refusal unexpectedly succeeded: %v", r)
		}
		histAfter, err := readMergedHistory(filepath.Join(stateDir, "history.json"))
		if err != nil || len(histAfter) != len(refusals)+1 {
			t.Fatalf("s.noHistory leaked refusal entry: len=%d want=%d err=%v", len(histAfter), len(refusals)+1, err)
		}
	})

	t.Run("mid_change_drop_unknown_no_retry_and_undo_list_retries", func(t *testing.T) {
		savedNoHist := noHistoryFlag
		noHistoryFlag = false
		t.Cleanup(func() { noHistoryFlag = savedNoHist })

		writePoolHosts(t, `{"hosts":[{"name":"DropBox","ssh":"drop"},{"name":"UndoListBox","ssh":"ul"}]}`)
		stateDir := os.Getenv(statedir.EnvOverride)
		for i, tc := range []struct {
			name    string
			args    string
			wantCmd string
			wantTgt string
		}{
			{"write_text", `{"host":"DropBox","path":"D:\\a.txt","text":"x"}`, "write-text", `D:\a.txt`},
			{"delete", `{"host":"DropBox","paths":["D:\\a.txt"],"yes":true}`, "delete", `D:\a.txt`},
			{"undo", `{"host":"DropBox","run-id":9}`, "undo", "run 9"},
		} {
			logPath := filepath.Join(t.TempDir(), fmt.Sprintf("drop-%d.log", i))
			var launches atomic.Int32
			s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
				return newRemoteMCPPool(remoteMCPPoolOptions{
					Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
						launches.Add(1)
						return startMcpRemoteWriteHelper(
							"FILEDO_TEST_MCP_REMOTE_WRITE_MODE=drop_on_write",
							"FILEDO_TEST_MCP_REMOTE_LOG="+logPath,
						)
					},
				})
			})
			s.handle([]byte(fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"%s","arguments":%s,%s}}`, tc.name, tc.args, mcpTestMeta)))
			r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
			if r["isError"] != true {
				t.Fatalf("drop %s isError = %v, want true", tc.name, r)
			}
			sc := r["structuredContent"].(map[string]interface{})
			data := sc["data"].(map[string]interface{})
			if sc["status"] != remoteUnknownDropStatus || sc["status"] == "done" || sc["exitCode"].(float64) != float64(remoteUnknownDropExitCode) || sc["reason"] != reasonRemoteConnectionLost || sc["host"] != "DropBox" {
				t.Fatalf("drop %s envelope = %v", tc.name, sc)
			}
			if data["host"] != "DropBox" || data["remoteState"] != remoteStateUnknown || data["retried"] != false {
				t.Fatalf("drop %s data = %v", tc.name, data)
			}
			if next, ok := sc["next"].(map[string]interface{}); ok && next["retryable"] == true {
				t.Fatalf("drop %s must not be retryable: %v", tc.name, next)
			}
			if got := launches.Load(); got != 1 {
				t.Fatalf("drop %s launches = %d, want 1 (never retried)", tc.name, got)
			}
			if gotCalls := countPrefix(readLogLines(t, logPath), "CALL="+tc.name+" "); gotCalls != 1 {
				t.Fatalf("drop %s RPC count = %d, want 1 (log=%v)", tc.name, gotCalls, readLogLines(t, logPath))
			}
			s.shutdown()
		}

		// Local history recorded all 3 unknown-drop entries.
		hist, err := readMergedHistory(filepath.Join(stateDir, "history.json"))
		if err != nil {
			t.Fatalf("readMergedHistory: %v", err)
		}
		if len(hist) != 3 {
			t.Fatalf("got %d unknown-drop history entries, want 3: %+v", len(hist), hist)
		}
		for i, want := range []struct {
			cmd, tgt string
		}{
			{"write-text", `D:\a.txt`},
			{"delete", `D:\a.txt`},
			{"undo", "run 9"},
		} {
			if hist[i].Host != "DropBox" || hist[i].Command != want.cmd || hist[i].Target != want.tgt || hist[i].ExitCode != remoteUnknownDropExitCode || hist[i].Reason != reasonRemoteConnectionLost || hist[i].Results["remoteState"] != remoteStateUnknown || hist[i].Results["retried"] != false {
				t.Errorf("drop history[%d] = %+v, want host=DropBox cmd=%s tgt=%s exit=15 unknown/not-retried", i, hist[i], want.cmd, want.tgt)
			}
		}

		// undo without run-id (list-only read) retries once on transport drop and succeeds.
		var ulLaunches atomic.Int32
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newRemoteMCPPool(remoteMCPPoolOptions{
				Launch: func(_ context.Context, _ remoteHost) (*remoteMCPProcess, error) {
					mode := "serve"
					if ulLaunches.Add(1) == 1 {
						mode = "drop_on_undo_list_once"
					}
					return startMcpRemoteWriteHelper("FILEDO_TEST_MCP_REMOTE_WRITE_MODE=" + mode)
				},
			})
		})
		s.handle([]byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"undo","arguments":{"host":"UndoListBox"},` + mcpTestMeta + `}}`))
		r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if r["isError"] != false || r["structuredContent"].(map[string]interface{})["host"] != "UndoListBox" {
			t.Fatalf("undo list reconnect failed: %v", r)
		}
		if got := ulLaunches.Load(); got != 2 {
			t.Fatalf("undo list launches = %d, want 2", got)
		}
	})
}

func TestMcpCrossHostEndToEnd(t *testing.T) {
	t.Run("copy_move_batches_progress_readonly_and_answer_once", func(t *testing.T) {
		savedInterval := crossHostProgressInterval
		crossHostProgressInterval = 0
		t.Cleanup(func() { crossHostProgressInterval = savedInterval })

		root := t.TempDir()
		localDir := filepath.Join(root, "local")
		boxADir := filepath.Join(root, "boxA")
		boxARO := filepath.Join(boxADir, "ro")
		boxBDir := filepath.Join(root, "boxB")
		boxBRO := filepath.Join(boxBDir, "ro")
		stateA := filepath.Join(root, "stateA")
		stateB := filepath.Join(root, "stateB")
		for _, d := range []string{localDir, boxADir, boxARO, boxBDir, boxBRO, stateA, stateB} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		// Large multi-chunk file for monotonic notifications/progress.
		bigSrc := filepath.Join(localDir, "big.bin")
		bigData := make([]byte, maxXferDataChunk*2+1234)
		for i := range bigData {
			bigData[i] = byte(i%251 + 1)
		}
		if err := os.WriteFile(bigSrc, bigData, 0o644); err != nil {
			t.Fatal(err)
		}
		roSrc := filepath.Join(boxARO, "keep.txt")
		if err := os.WriteFile(roSrc, []byte("from-readonly"), 0o644); err != nil {
			t.Fatal(err)
		}
		moveSrc := filepath.Join(boxADir, "move-me.txt")
		if err := os.WriteFile(moveSrc, []byte("move-payload"), 0o644); err != nil {
			t.Fatal(err)
		}
		batch1 := filepath.Join(localDir, "b1.txt")
		batch2 := filepath.Join(localDir, "b2.txt")
		if err := os.WriteFile(batch1, []byte("batch-one"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(batch2, []byte("batch-two"), 0o644); err != nil {
			t.Fatal(err)
		}

		hosts := []remoteHost{
			{Name: "BoxA", SSH: "box-a", ReadOnly: []string{boxARO}},
			{Name: "BoxB", SSH: "box-b", ReadOnly: []string{boxBRO}},
		}
		stateDirs := map[string]string{"boxa": stateA, "boxb": stateB}
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newXTGuardPool(t, hosts, nil, nil)
		})
		s.remoteXferFactory = func() *remoteXferClientFactory {
			return newXTXferFactory(t, stateDirs, nil)
		}
		s.noHistory = true

		// 1. Multi-chunk local -> BoxA copy with progressToken and answerOnce.
		bigDst := filepath.Join(boxADir, "big-copy.bin")
		req1, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name": "copy",
				"arguments": map[string]interface{}{
					"from-host": "local",
					"to-host":   "BoxA",
					"sources":   []string{bigSrc},
					"to":        bigDst,
				},
				"_meta": map[string]interface{}{
					mcpMetaVersion:      mcpCurrentVersion,
					mcpMetaCapabilities: map[string]interface{}{},
					"progressToken":     "xfer-1",
					mcpMetaAnswerOnce:   true,
				},
			},
		})
		s.handle(req1)

		var progressVals []float64
		var res1 map[string]interface{}
		for {
			msg := waitMcpMsg(t, ch)
			if msg["method"] == "notifications/progress" {
				p := msg["params"].(map[string]interface{})
				if p["progressToken"] != "xfer-1" {
					t.Fatalf("unexpected progressToken: %v", p)
				}
				progressVals = append(progressVals, p["progress"].(float64))
				continue
			}
			res1 = msg["result"].(map[string]interface{})
			break
		}
		if res1["isError"] != false {
			t.Fatalf("multi-chunk copy failed: %v", res1)
		}
		if gotText := res1["content"].([]interface{})[0].(map[string]interface{})["text"].(string); gotText != mcpAnswerOnceText {
			t.Fatalf("expected answerOnce text on copy, got %q", gotText)
		}
		if len(progressVals) < 2 {
			t.Fatalf("expected multiple progress notifications, got %v", progressVals)
		}
		for i := 1; i < len(progressVals); i++ {
			if progressVals[i] <= progressVals[i-1] {
				t.Fatalf("progress not strictly increasing: %v", progressVals)
			}
		}
		if int(progressVals[len(progressVals)-1]) != len(bigData) {
			t.Fatalf("final progress = %v, want %d", progressVals[len(progressVals)-1], len(bigData))
		}

		// 2. Copy FROM BoxA readOnly folder to writable BoxB succeeds.
		roDst := filepath.Join(boxBDir, "from-ro.txt")
		req2, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name": "copy",
				"arguments": map[string]interface{}{
					"from-host": "BoxA",
					"to-host":   "BoxB",
					"sources":   []string{roSrc},
					"to":        roDst,
				},
				"_meta": map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(req2)
		res2 := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if res2["isError"] != false {
			t.Fatalf("copy from readOnly failed: %v", res2)
		}

		// 3. Move FROM BoxA readOnly folder refuses with remote-read-only and keeps full content under answerOnce.
		req3, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name": "move",
				"arguments": map[string]interface{}{
					"from-host": "BoxA",
					"to-host":   "BoxB",
					"sources":   []string{roSrc},
					"to":        filepath.Join(boxBDir, "nope.txt"),
					"yes":       true,
				},
				"_meta": map[string]interface{}{
					mcpMetaVersion:      mcpCurrentVersion,
					mcpMetaCapabilities: map[string]interface{}{},
					mcpMetaAnswerOnce:   true,
				},
			},
		})
		s.handle(req3)
		res3 := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		sc3 := res3["structuredContent"].(map[string]interface{})
		txt3 := res3["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		if res3["isError"] != true || sc3["exitCode"].(float64) != 10 || sc3["reason"] != reasonRemoteReadOnly || txt3 == mcpAnswerOnceText {
			t.Fatalf("move from readOnly = %v", res3)
		}

		// 4. Destination readOnly refusal on copy, copy_batch, and move_batch.
		for id, call := range []struct {
			name string
			args map[string]interface{}
		}{
			{"copy", map[string]interface{}{"from-host": "local", "to-host": "BoxB", "sources": []string{batch1}, "to": filepath.Join(boxBRO, "x.txt")}},
			{"copy_batch", map[string]interface{}{"from-host": "local", "to-host": "BoxB", "items": []map[string]string{{"src": batch1, "dst": filepath.Join(boxBRO, "x.txt")}}}},
			{"move_batch", map[string]interface{}{"from-host": "BoxA", "to-host": "BoxB", "items": []map[string]string{{"src": roSrc, "dst": filepath.Join(boxBDir, "y.txt")}}, "yes": true}},
		} {
			b, _ := json.Marshal(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      10 + id,
				"method":  "tools/call",
				"params": map[string]interface{}{
					"name":      call.name,
					"arguments": call.args,
					"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
				},
			})
			s.handle(b)
			r := waitMcpMsg(t, ch)["result"].(map[string]interface{})
			sc := r["structuredContent"].(map[string]interface{})
			if r["isError"] != true || sc["exitCode"].(float64) != 10 || sc["reason"] != reasonRemoteReadOnly {
				t.Fatalf("readOnly refusal %s = %v", call.name, r)
			}
		}

		// 5. Writable copy_batch, move, and move_batch succeed.
		bDst1 := filepath.Join(boxADir, "b1-dst.txt")
		bDst2 := filepath.Join(boxADir, "b2-dst.txt")
		reqCB, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      20,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name": "copy_batch",
				"arguments": map[string]interface{}{
					"from-host": "local",
					"to-host":   "BoxA",
					"items":     []map[string]string{{"src": batch1, "dst": bDst1}, {"src": batch2, "dst": bDst2}},
				},
				"_meta": map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(reqCB)
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != false {
			t.Fatalf("copy_batch failed: %v", r)
		}

		moveDst := filepath.Join(boxBDir, "moved.txt")
		reqMV, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      21,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name": "move",
				"arguments": map[string]interface{}{
					"from-host": "BoxA",
					"to-host":   "BoxB",
					"sources":   []string{moveSrc},
					"to":        moveDst,
					"yes":       true,
				},
				"_meta": map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(reqMV)
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != false {
			t.Fatalf("move failed: %v", r)
		}
		if _, err := os.Stat(moveSrc); !os.IsNotExist(err) {
			t.Fatalf("expected move source removed, err=%v", err)
		}

		mbDst := filepath.Join(boxBDir, "b1-moved.txt")
		reqMB, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      22,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name": "move_batch",
				"arguments": map[string]interface{}{
					"from-host": "BoxA",
					"to-host":   "BoxB",
					"items":     []map[string]string{{"src": bDst1, "dst": mbDst}},
					"yes":       true,
				},
				"_meta": map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(reqMB)
		if r := waitMcpMsg(t, ch)["result"].(map[string]interface{}); r["isError"] != false {
			t.Fatalf("move_batch failed: %v", r)
		}
		if _, err := os.Stat(bDst1); !os.IsNotExist(err) {
			t.Fatalf("expected move_batch source removed, err=%v", err)
		}
	})

	t.Run("compare_single_host_same_host_cross_host_and_local", func(t *testing.T) {
		root := t.TempDir()
		localDir := filepath.Join(root, "local")
		boxADir := filepath.Join(root, "boxA")
		boxBDir := filepath.Join(root, "boxB")
		for _, d := range []string{localDir, boxADir, boxBDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, "same.txt"), []byte("identical"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		logPath := filepath.Join(root, "cmp.log")
		hosts := []remoteHost{{Name: "BoxA", SSH: "box-a"}, {Name: "BoxB", SSH: "box-b"}}
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newCrossCompareTestPool(t, hosts, nil, logPath)
		})
		s.noHistory = true

		// Single-host compare via host.
		reqHost, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name":      "compare",
				"arguments": map[string]interface{}{"host": "BoxA", "source": boxADir, "destination": boxBDir, "strict": true},
				"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(reqHost)
		rHost := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if rHost["isError"] != false || rHost["structuredContent"].(map[string]interface{})["host"] != "BoxA" {
			t.Fatalf("compare host = %v", rHost)
		}

		// Same remote host via from-host == to-host delegates to callRemote.
		reqSame, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name":      "compare",
				"arguments": map[string]interface{}{"from-host": "BoxA", "to-host": "BoxA", "source": boxADir, "destination": boxBDir, "by-hash": true, "strict": true},
				"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(reqSame)
		rSame := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		if rSame["isError"] != false || rSame["structuredContent"].(map[string]interface{})["host"] != "BoxA" {
			t.Fatalf("compare same remote host = %v", rSame)
		}

		// Cross-host BoxA -> BoxB compare.
		reqCross, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      3,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name":      "compare",
				"arguments": map[string]interface{}{"from-host": "BoxA", "to-host": "BoxB", "source": boxADir, "destination": boxBDir, "by-hash": true, "strict": true},
				"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(reqCross)
		rCross := waitMcpMsg(t, ch)["result"].(map[string]interface{})
		scCross := rCross["structuredContent"].(map[string]interface{})
		if rCross["isError"] != false || scCross["host"] != "BoxA->BoxB" || scCross["verdict"] != string(VerdictPassed) {
			t.Fatalf("compare cross-host = %v", rCross)
		}
	})

	t.Run("cancellation_suppresses_response", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src.bin")
		if err := os.WriteFile(src, []byte("hello"), 0o644); err != nil {
			t.Fatal(err)
		}
		entered := make(chan struct{})
		canceled := make(chan struct{})
		hosts := []remoteHost{{Name: "SlowBox", SSH: "slow-box"}}
		s, ch := newTestInProcMcpServer(t, func() *remoteMCPPool {
			return newXTGuardPool(t, hosts, nil, nil)
		})
		s.remoteXferFactory = func() *remoteXferClientFactory {
			return newRemoteXferClientFactory(remoteXferClientFactoryOptions{
				Launch: func(ctx context.Context, _ remoteHost) (*remoteXferProcess, error) {
					close(entered)
					<-ctx.Done()
					close(canceled)
					return nil, ctx.Err()
				},
			})
		}
		s.noHistory = true

		req, _ := json.Marshal(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      77,
			"method":  "tools/call",
			"params": map[string]interface{}{
				"name":      "copy",
				"arguments": map[string]interface{}{"from-host": "local", "to-host": "SlowBox", "sources": []string{src}, "to": filepath.Join(root, "dst.bin")},
				"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
			},
		})
		s.handle(req)
		select {
		case <-entered:
		case <-time.After(5 * time.Second):
			t.Fatal("transfer launch was not entered")
		}
		s.handle([]byte(`{"jsonrpc":"2.0","method":"notifications/cancelled","params":{"requestId":77}}`))
		select {
		case <-canceled:
		case <-time.After(5 * time.Second):
			t.Fatal("transfer context was not canceled")
		}
		select {
		case msg := <-ch:
			t.Fatalf("unexpected message after cancellation: %v", msg)
		case <-time.After(100 * time.Millisecond):
		}
	})
}

func TestMcpAgentMessageNoteEndToEnd(t *testing.T) {
	t.Run("no_message_byte_identical", func(t *testing.T) {
		rawAns := json.RawMessage(`{"schemaVersion":1,"command":"exists","status":"done","verdict":"Done","exitCode":0,"data":{"paths":[]}}`)
		makeRes := func() map[string]interface{} {
			return map[string]interface{}{
				"content":           mcpText(string(rawAns)),
				"structuredContent": append(json.RawMessage(nil), rawAns...),
				"isError":           false,
			}
		}
		assertUnchanged := func(label string, res map[string]interface{}) {
			t.Helper()
			gotSC, ok := res["structuredContent"].(json.RawMessage)
			if !ok || !bytes.Equal(gotSC, rawAns) {
				t.Fatalf("%s: structuredContent changed: got %s want %s", label, gotSC, rawAns)
			}
			gotTxt := res["content"].([]map[string]interface{})[0]["text"].(string)
			if gotTxt != string(rawAns) {
				t.Fatalf("%s: content text changed: got %s want %s", label, gotTxt, rawAns)
			}
			if res["isError"] != false {
				t.Fatalf("%s: isError changed: %v", label, res["isError"])
			}
		}

		// Unconfigured.
		t.Setenv(statedir.EnvOverride, t.TempDir())
		s, _ := newTestInProcMcpServer(t, nil)
		r1 := makeRes()
		s.attachAgentMessagesNote(&mcpCall{}, "exists", nil, r1, false)
		assertUnchanged("unconfigured", r1)

		// Empty messages/.
		stateDir, msgDir, _ := setupAgentsNoteTestEnv(t, nil)
		_ = os.MkdirAll(filepath.Join(msgDir, "messages"), 0o700)
		s2, _ := newTestInProcMcpServer(t, nil)
		r2 := makeRes()
		s2.attachAgentMessagesNote(&mcpCall{}, "exists", nil, r2, false)
		assertUnchanged("empty-messages", r2)

		// Missing configured messagesDir.
		missingPath := filepath.Join(t.TempDir(), "missing-store")
		rawCfg, _ := json.Marshal(map[string]interface{}{"agents": map[string]interface{}{"messagesDir": missingPath}})
		cfgFile := filepath.Join(stateDir, cliSettingsFileName)
		if err := os.WriteFile(cfgFile, rawCfg, 0o600); err != nil {
			t.Fatal(err)
		}
		future := time.Now().Add(2 * time.Second)
		_ = os.Chtimes(cfgFile, future, future)
		s3, _ := newTestInProcMcpServer(t, nil)
		r3 := makeRes()
		s3.attachAgentMessagesNote(&mcpCall{}, "exists", nil, r3, false)
		assertUnchanged("missing-messagesDir", r3)
	})

	t.Run("full_mcp_lifecycle", func(t *testing.T) {
		stateDir, msgDir, cfg := setupAgentsNoteTestEnv(t, map[string]interface{}{
			"idEnv": []string{"TEST_MCP_NOTE_AGENT"},
		})
		if err := os.MkdirAll(filepath.Join(msgDir, "messages"), 0o700); err != nil {
			t.Fatal(err)
		}
		t.Setenv("TEST_MCP_NOTE_AGENT", "agent-mcp-1")

		sampleFile := filepath.Join(stateDir, "hello.txt")
		if err := os.WriteFile(sampleFile, []byte("ok"), 0o644); err != nil {
			t.Fatal(err)
		}
		c := startMcp(t, stateDir)
		callTool := func(id int, name string, args map[string]interface{}, answerOnce bool) map[string]interface{} {
			t.Helper()
			meta := map[string]interface{}{
				mcpMetaVersion:      mcpCurrentVersion,
				mcpMetaCapabilities: map[string]interface{}{},
			}
			if answerOnce {
				meta[mcpMetaAnswerOnce] = true
			}
			req, err := json.Marshal(map[string]interface{}{
				"jsonrpc": "2.0",
				"id":      id,
				"method":  "tools/call",
				"params": map[string]interface{}{
					"name":      name,
					"arguments": args,
					"_meta":     meta,
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			return c.result(string(req))
		}
		textOf := func(r map[string]interface{}) string {
			return r["content"].([]interface{})[0].(map[string]interface{})["text"].(string)
		}
		noteOf := func(r map[string]interface{}) map[string]interface{} {
			sc, _ := r["structuredContent"].(map[string]interface{})
			n, _ := sc["agentMessages"].(map[string]interface{})
			return n
		}

		// 1. No waiting message -> no agentMessages key anywhere.
		r0 := callTool(1, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		if r0["isError"] != false || noteOf(r0) != nil || strings.Contains(textOf(r0), "agentMessages") {
			t.Fatalf("expected no agentMessages when store empty: %v", r0)
		}

		// 2. Non-urgent info message -> noted once (no body text), absent on next answer.
		now := time.Now().UTC()
		mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: agentMsgKindInfo, ToAgent: "agent-mcp-1", MsgID: "msg-e2e-info-1",
			Sender: agentIdentity{ID: "sender-1", Name: "PeerOne"}, Text: "DO NOT LEAK BODY",
		}, now)
		r1 := callTool(2, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		n1 := noteOf(r1)
		if n1 == nil || n1["waiting"] != float64(1) || n1["topKind"] != "info" || n1["sender"] != "PeerOne" || n1["readWith"] != "agents" {
			t.Fatalf("unexpected info note: %v", r1)
		}
		if strings.Contains(textOf(r1), "DO NOT LEAK BODY") || !strings.Contains(textOf(r1), "agentMessages") {
			t.Fatalf("content text must carry note without body: %s", textOf(r1))
		}
		r2 := callTool(3, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		if noteOf(r2) != nil || strings.Contains(textOf(r2), "agentMessages") {
			t.Fatalf("info message must not repeat: %v", r2)
		}

		// 3. agents read skips attaching agentMessages while marking seen attention IDs as noted.
		mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: agentMsgKindAttention, ToAgent: "agent-mcp-1", MsgID: "msg-e2e-attn-1",
			Sender: agentIdentity{ID: "sender-2", Name: "PeerTwo"}, Text: "check this",
		}, now.Add(time.Second))
		rRead := callTool(4, "agents", map[string]interface{}{"action": "read"}, false)
		if rRead["isError"] != false || noteOf(rRead) != nil || strings.Contains(textOf(rRead), `"agentMessages"`) {
			t.Fatalf("agents read must skip attaching agentMessages: %v", rRead)
		}
		rAfterRead := callTool(5, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		if noteOf(rAfterRead) != nil {
			t.Fatalf("attention read via agents read must be marked noted: %v", rAfterRead)
		}

		// 4. Unconfirmed stop repeats across calls, preserves answerOnce, structured error, and plain-text mcpFailedCall.
		stopMsg := mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: agentMsgKindStop, ToAgent: "agent-mcp-1", MsgID: "msg-e2e-stop-1",
			Sender: agentIdentity{ID: "lead-1", Name: "Lead"}, Text: "STOP SECRET",
		}, now.Add(2*time.Second))

		rStopOnce := callTool(6, "exists", map[string]interface{}{"paths": []string{sampleFile}}, true)
		nOnce := noteOf(rStopOnce)
		if nOnce == nil || nOnce["topKind"] != "stop" || nOnce["waiting"] != float64(1) || textOf(rStopOnce) != mcpAnswerOnceText {
			t.Fatalf("answerOnce must keep content text and carry structuredContent note: %v", rStopOnce)
		}
		// Structured error answer (sizes on missing path) keeps isError/verdict/exitCode while carrying note.
		rErrStruct := callTool(7, "sizes", map[string]interface{}{"path": filepath.Join(stateDir, "no-such-dir")}, false)
		scErr := rErrStruct["structuredContent"].(map[string]interface{})
		if rErrStruct["isError"] != true || scErr["exitCode"] == float64(0) || noteOf(rErrStruct) == nil || noteOf(rErrStruct)["topKind"] != "stop" {
			t.Fatalf("structured error must preserve isError/exitCode and attach note: %v", rErrStruct)
		}
		// Plain-text mcpFailedCall stays untouched without structuredContent.
		rPlainFail := callTool(8, "agents", map[string]interface{}{"action": "bogus"}, false)
		if rPlainFail["isError"] != true || rPlainFail["structuredContent"] != nil || strings.Contains(textOf(rPlainFail), "agentMessages") {
			t.Fatalf("plain mcpFailedCall must stay untouched: %v", rPlainFail)
		}

		// 5. Confirm clears stop immediately on the confirm answer itself.
		rConfirm := callTool(9, "agents", map[string]interface{}{"action": "confirm", "msg-id": stopMsg.ID}, false)
		if rConfirm["isError"] != false || noteOf(rConfirm) != nil {
			t.Fatalf("agents confirm must clear stop immediately on its own answer: %v", rConfirm)
		}
		rAfterConfirm := callTool(10, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		if noteOf(rAfterConfirm) != nil {
			t.Fatalf("stop must remain cleared after confirm: %v", rAfterConfirm)
		}

		// 6. Active pause repeats until confirmed.
		pauseMsg := mustSendNoteMsg(t, cfg, agentSendRequest{
			Kind: agentMsgKindPause, ToAgent: "agent-mcp-1", MsgID: "msg-e2e-pause-1", TTLMinutes: 30,
			Sender: agentIdentity{ID: "lead-2", Name: "LeadTwo"}, Text: "PAUSE SECRET",
		}, now.Add(3*time.Second))
		rP1 := callTool(11, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		rP2 := callTool(12, "exists", map[string]interface{}{"paths": []string{sampleFile}}, false)
		if noteOf(rP1) == nil || noteOf(rP1)["topKind"] != "pause" || noteOf(rP2) == nil || noteOf(rP2)["topKind"] != "pause" {
			t.Fatalf("active pause must repeat: p1=%v p2=%v", rP1, rP2)
		}
		rPConfirm := callTool(13, "agents", map[string]interface{}{"action": "confirm", "msg-id": pauseMsg.ID}, false)
		if noteOf(rPConfirm) != nil || rPConfirm["isError"] != false {
			t.Fatalf("pause confirm must clear immediately: %v", rPConfirm)
		}
	})
}

func TestMcpFindTextDefaultAnswerCap(t *testing.T) {
	dir := t.TempDir()
	// Build a tree matching 5 patterns across 220 .md files with long names so uncapped
	// non-compact count:true exceeds 200 KB (reproducing FILEDO-2050 section 0).
	mdDir := filepath.Join(dir, "long_markdown_folder_for_default_answer_cap_verification")
	if err := os.MkdirAll(mdDir, 0o755); err != nil {
		t.Fatal(err)
	}
	patterns := []string{"alphaCap", "betaCap", "gammaCap", "deltaCap", "epsilonCap"}
	wantRows := make(map[string]int)
	for i := 0; i < 220; i++ {
		name := fmt.Sprintf("document_%03d_with_a_very_long_descriptive_slug_name_to_inflate_json.md", i)
		p := filepath.Join(mdDir, name)
		var b strings.Builder
		for pi, pat := range patterns {
			reps := (i+pi)%2 + 1
			for r := 0; r < reps; r++ {
				fmt.Fprintf(&b, "%s entry %03d %d\n", pat, i, r)
			}
			wantRows[pat+"\x00"+p] = reps
		}
		if err := os.WriteFile(p, []byte(b.String()), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	server := startMcp(t, dir)
	callFT := func(id int, args map[string]interface{}) map[string]interface{} {
		params, err := json.Marshal(map[string]interface{}{
			"name":      "find_text",
			"arguments": args,
			"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return server.result(`{"jsonrpc":"2.0","id":` + strconv.Itoa(id) + `,"method":"tools/call","params":` + string(params) + `}`)
	}

	// 1. Default 5-pattern count:true (non-compact) caps at <= 49152 bytes and pages losslessly.
	seenRows := make(map[string]int)
	offset := 0
	pages := 0
	id := 1
	for {
		args := map[string]interface{}{
			"paths":   []string{mdDir},
			"pattern": patterns,
			"count":   true,
		}
		if pages > 0 {
			args["offset"] = offset
		}
		res := callFT(id, args)
		id++
		if res["isError"] != false {
			t.Fatalf("page %d failed: %v", pages, res)
		}
		rawBytes, err := json.Marshal(res["structuredContent"])
		if err != nil {
			t.Fatal(err)
		}
		if len(rawBytes) > mcpFindTextDefaultMaxAnswerBytes {
			t.Fatalf("page %d structuredContent=%d bytes > cap %d", pages, len(rawBytes), mcpFindTextDefaultMaxAnswerBytes)
		}
		sc := res["structuredContent"].(map[string]interface{})
		data := sc["data"].(map[string]interface{})
		numbers := sc["numbers"].(map[string]interface{})
		results := data["results"].([]interface{})
		for _, r := range results {
			rm := r.(map[string]interface{})
			pat := rm["pattern"].(string)
			for _, c := range rm["counts"].([]interface{}) {
				cm := c.(map[string]interface{})
				key := pat + "\x00" + cm["path"].(string)
				if _, dup := seenRows[key]; dup {
					t.Fatalf("duplicate row on page %d: %q", pages, key)
				}
				seenRows[key] = int(cm["count"].(float64))
			}
		}
		pages++
		trunc, _ := data["truncated"].(bool)
		if !trunc {
			if data["nextOffset"] != nil {
				t.Fatalf("final page must omit nextOffset: %v", data["nextOffset"])
			}
			break
		}
		if pages == 1 {
			if data["offset"] != float64(0) {
				t.Fatalf("page 1 offset=%v, want 0", data["offset"])
			}
			if numbers["totalMatches"].(float64) <= numbers["matchCount"].(float64) {
				t.Fatalf("page 1 totalMatches=%v must exceed matchCount=%v", numbers["totalMatches"], numbers["matchCount"])
			}
		}
		nextF, ok := data["nextOffset"].(float64)
		if !ok || int(nextF) <= offset {
			t.Fatalf("page %d invalid nextOffset=%v (offset=%d)", pages, data["nextOffset"], offset)
		}
		offset = int(nextF)
		if pages > 100 {
			t.Fatalf("default paging did not converge after %d pages", pages)
		}
	}
	if pages < 3 {
		t.Fatalf("expected >= 3 pages for >200KB uncapped result, got %d", pages)
	}
	if len(seenRows) != len(wantRows) {
		t.Fatalf("paged row count=%d, want %d", len(seenRows), len(wantRows))
	}
	for k, w := range wantRows {
		if seenRows[k] != w {
			t.Fatalf("row %q count=%d, want %d", k, seenRows[k], w)
		}
	}

	// 2. Explicit max-matches: 0 opts out of both default caps.
	uncapped := callFT(id, map[string]interface{}{
		"paths":       []string{mdDir},
		"pattern":     patterns,
		"count":       true,
		"max-matches": 0,
	})
	id++
	if uncapped["isError"] != false {
		t.Fatalf("uncapped call failed: %v", uncapped)
	}
	uncappedBytes, _ := json.Marshal(uncapped["structuredContent"])
	if len(uncappedBytes) <= mcpFindTextDefaultMaxAnswerBytes {
		t.Fatalf("uncapped result (%d bytes) should exceed default cap (%d)", len(uncappedBytes), mcpFindTextDefaultMaxAnswerBytes)
	}
	uncappedData := uncapped["structuredContent"].(map[string]interface{})["data"].(map[string]interface{})
	if uncappedData["truncated"] != false || uncappedData["nextOffset"] != nil {
		t.Fatalf("uncapped result must not truncate: truncated=%v nextOffset=%v", uncappedData["truncated"], uncappedData["nextOffset"])
	}

	// 3. Entry-cap-only path: 260 tiny files with files-only caps page 1 at 250 items and page 2 at 10 items.
	tinyDir := filepath.Join(dir, "t")
	if err := os.MkdirAll(tinyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 260; i++ {
		if err := os.WriteFile(filepath.Join(tinyDir, fmt.Sprintf("%03d.txt", i)), []byte("hit\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	p1 := callFT(id, map[string]interface{}{"paths": []string{tinyDir}, "pattern": "hit", "files-only": true})
	id++
	p1Data := p1["structuredContent"].(map[string]interface{})["data"].(map[string]interface{})
	if p1["isError"] != false || len(p1Data["files"].([]interface{})) != 250 || p1Data["truncated"] != true || p1Data["offset"] != float64(0) || p1Data["nextOffset"] != float64(250) {
		t.Fatalf("entry-cap page 1 unexpected: files=%d truncated=%v offset=%v nextOffset=%v", len(p1Data["files"].([]interface{})), p1Data["truncated"], p1Data["offset"], p1Data["nextOffset"])
	}
	p2 := callFT(id, map[string]interface{}{"paths": []string{tinyDir}, "pattern": "hit", "files-only": true, "offset": 250})
	p2Data := p2["structuredContent"].(map[string]interface{})["data"].(map[string]interface{})
	if p2["isError"] != false || len(p2Data["files"].([]interface{})) != 10 || p2Data["truncated"] != false || p2Data["nextOffset"] != nil {
		t.Fatalf("entry-cap page 2 unexpected: files=%d truncated=%v nextOffset=%v", len(p2Data["files"].([]interface{})), p2Data["truncated"], p2Data["nextOffset"])
	}
}
