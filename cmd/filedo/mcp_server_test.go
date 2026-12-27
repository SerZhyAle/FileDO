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
