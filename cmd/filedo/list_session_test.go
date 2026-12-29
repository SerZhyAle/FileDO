//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"filedo/servwire"
	"filedo/statedir"
)

// sessionListFixture is a tree with what the answer of `list` can differ by.
func sessionListFixture(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if !plainLocalFolder(root) {
		t.Fatalf("the temp folder %s is not a plain folder of a fixed drive", root)
	}
	for _, dir := range []string{"empty", "full", `full\sub`, "linked", "target", "denied"} {
		if err := os.Mkdir(filepath.Join(root, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, size := range map[string]int{`full\b.txt`: 3, `full\A.log`: 20, `full\hidden.txt`: 5, `full\sub\deep.txt`: 1, `target\t.txt`: 2} {
		if err := os.WriteFile(filepath.Join(root, name), make([]byte, size), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	hidden, err := windows.UTF16PtrFromString(filepath.Join(root, `full\hidden.txt`))
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetFileAttributes(hidden, windows.FILE_ATTRIBUTE_HIDDEN); err != nil {
		t.Fatal(err)
	}
	makeJunction(t, filepath.Join(root, `full\junction`), filepath.Join(root, "target"))
	makeJunction(t, filepath.Join(root, `linked\through`), filepath.Join(root, "target"))
	return root
}

// steadyAnswer is an answer without what changes from one run to the next.
func steadyAnswer(t *testing.T, raw []byte) map[string]interface{} {
	t.Helper()
	var doc map[string]interface{}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("not a JSON answer %q: %v", raw, err)
	}
	for _, key := range []string{"elapsedMs", "startedAt", "finishedAt"} {
		delete(doc, key)
	}
	return doc
}

// The answer made without a child is the command's own, field by field.
func TestSessionListParity(t *testing.T) {
	root := sessionListFixture(t)
	state := t.TempDir()
	cases := [][]string{
		{"empty", "--depth", "1"},
		{"full", "--depth", "1"},
		{"full", "--type", "all", "--depth", "1"},
		{"full", "--type", "dir", "--depth", "1"},
		{"full", "--type", "all", "--links", "--depth", "1"},
		{"full", "--exclude-hidden", "--depth", "1"},
		{"full", "--type", "all", "--links", "--exclude-hidden", "--depth", "1"},
		{"full", "--sort", "size", "--limit", "1", "--type", "all", "--depth", "1"},
		{"full", "--name", "*.txt", "--min-size", "4B", "--depth", "1"},
		{filepath.Join(root, "full"), "--depth", "1"},
		{"target", "--depth", "1"},
		{"empty"},
		{"full"},
		{"full", "--type", "all"},
		{"full", "--type", "dir"},
		{"full", "--type", "all", "--links"},
		{"full", "--exclude-hidden"},
		{"full", "--sort", "size", "--limit", "2", "--type", "all"},
		{"full", "--name", "*.txt"},
		{"full", "--glob", "**/*.{txt,log}"},
		{".", "--name", "full/**/{deep,b}.txt"},
		{"full", "--depth", "2"},
		{"target"},
	}
	for _, args := range cases {
		out, want := cliListThatWalked(t, root, state, args)
		ans, answered, stopped := sessionList(args, root, func() bool { return false })
		if !answered || stopped {
			t.Errorf("%v: answered=%v stopped=%v, want an answer", args, answered, stopped)
			continue
		}
		got, _ := mcpAnswerResult(ans)["structuredContent"].(json.RawMessage)
		if !reflect.DeepEqual(steadyAnswer(t, got), want) {
			t.Errorf("%v:\n got %s\nwant %s", args, got, out)
		}
	}
}

// cliListThatWalked is the command's answer and its steady part. On a machine
// with the service, the index may be there before the walk; the command is asked
// again, since the resident process only ever walks. Which of the two answered is
// left out should the index always win.
func cliListThatWalked(t *testing.T, dir, state string, args []string) ([]byte, map[string]interface{}) {
	t.Helper()
	for try := 1; ; try++ {
		cli := exec.Command(filedoExe, append(append([]string{"list"}, args...), "nohist", "--json")...)
		cli.Dir = dir
		cli.Env = append(os.Environ(), statedir.EnvOverride+"="+state)
		out, err := cli.Output()
		if err != nil {
			t.Fatalf("cli %v: %v (%s)", args, err, out)
		}
		doc := steadyAnswer(t, out)
		data, _ := doc["data"].(map[string]interface{})
		if data["answeredBy"] == "walk" {
			return out, doc
		}
		if try == 10 {
			delete(data, "index")
			data["answeredBy"] = "walk"
			return out, doc
		}
	}
}

// Everything that is not a clean listing of one local folder at depth 1 is left
// to a child: errors, unreadable folders, shares, links on the way, recursion,
// several folders and folders above the limit.
func TestSessionListLeavesToChild(t *testing.T) {
	root := sessionListFixture(t)
	denied := filepath.Join(root, "denied")
	if out, err := exec.Command("icacls", denied, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v (%s)", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("icacls", denied, "/remove:d", "*S-1-1-0").Run() })

	full := filepath.Join(root, "full")
	never := func() bool { return false }
	for name, args := range map[string][]string{
		"missing folder":                  {filepath.Join(root, "no-such"), "--depth", "1"},
		"file":                            {filepath.Join(full, "b.txt"), "--depth", "1"},
		"denied folder":                   {denied, "--depth", "1"},
		"share":                           {`\\no-such-server\share`, "--depth", "1"},
		"junction":                        {filepath.Join(full, "junction"), "--depth", "1"},
		"through a junction":              {filepath.Join(root, "linked", "through"), "--depth", "1"},
		"recursive with denied subfolder": {root},
		"depth 2 with denied subfolder":   {root, "--depth", "2"},
		"two folders":                     {full, filepath.Join(root, "empty"), "--depth", "1"},
		"refused option":                  {full, "--depth", "1", "--no-such-option"},
		"drive-relative path":             {"C:full", "--depth", "1"},
	} {
		if _, answered, _ := sessionList(args, root, never); answered {
			t.Errorf("%s: answered without a child", name)
		}
	}

	saved := sessionListLimit
	savedTree := sessionListTreeLimit
	t.Cleanup(func() {
		sessionListLimit = saved
		sessionListTreeLimit = savedTree
	})
	entries, err := os.ReadDir(full)
	if err != nil {
		t.Fatal(err)
	}
	subEntries, err := os.ReadDir(filepath.Join(full, "sub"))
	if err != nil {
		t.Fatal(err)
	}
	args := []string{full, "--depth", "1"}
	sessionListLimit = len(entries)
	if _, answered, _ := sessionList(args, "", never); !answered {
		t.Error("a folder at the limit was not answered")
	}
	sessionListLimit = len(entries) - 1
	if _, answered, _ := sessionList(args, "", never); answered {
		t.Error("a folder above the limit was answered without a child")
	}
	sessionListLimit = saved

	recArgs := []string{full}
	treeTotal := len(entries) + len(subEntries)
	sessionListTreeLimit = treeTotal
	if _, answered, _ := sessionList(recArgs, "", never); !answered {
		t.Error("a recursive tree at the limit was not answered")
	}
	sessionListTreeLimit = treeTotal - 1
	if _, answered, _ := sessionList(recArgs, "", never); answered {
		t.Error("a recursive tree above the limit was answered without a child")
	}
	sessionListTreeLimit = savedTree

	if _, answered, stopped := sessionList(args, "", func() bool { return true }); !answered || !stopped {
		t.Errorf("cancelled: answered=%v stopped=%v, want true, true", answered, stopped)
	}
	if _, answered, stopped := sessionList(recArgs, "", func() bool { return true }); !answered || !stopped {
		t.Errorf("recursive cancelled: answered=%v stopped=%v, want true, true", answered, stopped)
	}
}

// Both servers answer a depth-1 or small recursive `list` without a child and
// leave an unreadable tree to one.
func TestSessionListInServers(t *testing.T) {
	root := sessionListFixture(t)
	denied := filepath.Join(root, "denied")
	if out, err := exec.Command("icacls", denied, "/deny", "*S-1-1-0:(RD)").CombinedOutput(); err != nil {
		t.Fatalf("icacls: %v (%s)", err, out)
	}
	t.Cleanup(func() { _ = exec.Command("icacls", denied, "/remove:d", "*S-1-1-0").Run() })
	full := filepath.Join(root, "full")

	if ans, handled := tryInProcess(context.Background(), []string{"list", "full", "--depth", "1", "--json"}, root); !handled || ans.ExitCode != 0 {
		t.Errorf("engine serve: handled=%v exit=%d", handled, ans.ExitCode)
	}
	if ans, handled := tryInProcess(context.Background(), []string{"list", "full"}, root); !handled || ans.ExitCode != 0 {
		t.Errorf("engine serve recursive: handled=%v exit=%d", handled, ans.ExitCode)
	}
	if _, handled := tryInProcess(context.Background(), []string{"list", root}, root); handled {
		t.Error("engine serve answered a recursive list with an unreadable folder without a child")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if ans, handled := tryInProcess(cancelled, []string{"list", "full", "--depth", "1"}, root); !handled || ans.Status != "stopped" {
		t.Errorf("engine serve, cancelled: handled=%v status=%q", handled, ans.Status)
	}

	server := startMcp(t, root)
	for _, h := range childrenAtWork(t, server.cmd.Process.Pid, 0) {
		windows.CloseHandle(h)
	}
	before := childPIDsOf(t, server.cmd.Process.Pid)
	call := func(id int, args map[string]interface{}, wantErr bool) {
		params, err := json.Marshal(map[string]interface{}{
			"name":      "list",
			"arguments": args,
			"_meta":     map[string]interface{}{mcpMetaVersion: mcpCurrentVersion, mcpMetaCapabilities: map[string]interface{}{}},
		})
		if err != nil {
			t.Fatal(err)
		}
		r := server.result(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":%s}`, id, params))
		if r["isError"] != wantErr {
			t.Errorf("%v: isError=%v, want %v (%v)", args, r["isError"], wantErr, r)
		}
	}
	call(1, map[string]interface{}{"path": full, "depth": 1}, false)
	call(2, map[string]interface{}{"paths": []string{full}, "depth": 1}, false)
	call(3, map[string]interface{}{"path": full}, false)
	if after := childPIDsOf(t, server.cmd.Process.Pid); !slices.Equal(before, after) {
		t.Errorf("a depth-1 or small recursive list took a child: before=%v after=%v", before, after)
	}
	call(4, map[string]interface{}{"path": root}, true)
	if after := childPIDsOf(t, server.cmd.Process.Pid); slices.Equal(before, after) {
		t.Error("a recursive list with an unreadable folder was answered without a child")
	}
}

// A tree over the walk bound is answered from the index service inside the
// resident session with the same JSON shape as the CLI index answer.
func TestSessionListIndexParity(t *testing.T) {
	root := sessionListFixture(t)
	full := filepath.Join(root, "full")
	savedLimit, savedTree := sessionListLimit, sessionListTreeLimit
	savedCap, savedTimeout := sessionListIndexRowCap, sessionListIndexTimeout
	savedHeadStart := listHeadStart
	t.Cleanup(func() {
		sessionListLimit, sessionListTreeLimit = savedLimit, savedTree
		sessionListIndexRowCap, sessionListIndexTimeout = savedCap, savedTimeout
		listHeadStart = savedHeadStart
	})
	sessionListLimit = 1
	sessionListTreeLimit = 2
	listHeadStart = 0

	asked := 0
	useIndexPipe(t, serveIndex(t, indexHandler(t, root, &asked)), os.Getpid())

	cases := [][]string{
		{full},
		{full, "--type", "all"},
		{full, "--type", "dir"},
		{full, "--sort", "size", "--limit", "2", "--type", "all"},
		{full, "--name", "*.txt"},
		{full, "--depth", "2"},
		{full, "--depth", "1"},
	}
	never := func() bool { return false }
	for _, args := range cases {
		before := asked
		_, wantRaw, wantCode := runJSONDispatch(t, append(append([]string{"list"}, args...), "nohist", "--json")...)
		if wantCode != 0 {
			t.Fatalf("cli %v: exit=%d raw=%s", args, wantCode, wantRaw)
		}
		want := steadyAnswer(t, []byte(wantRaw))
		ans, answered, stopped := sessionList(args, root, never)
		if !answered || stopped {
			t.Errorf("%v: answered=%v stopped=%v, want index answer", args, answered, stopped)
			continue
		}
		if asked != before+2 {
			t.Errorf("%v: asked=%d, want %d", args, asked, before+2)
		}
		gotRaw, _ := mcpAnswerResult(ans)["structuredContent"].(json.RawMessage)
		got := steadyAnswer(t, gotRaw)
		gotData, _ := got["data"].(map[string]interface{})
		if gotData["answeredBy"] != "index" || gotData["index"] == nil {
			t.Errorf("%v: missing index metadata in %s", args, gotRaw)
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("%v:\n got %s\nwant %s", args, gotRaw, wantRaw)
		}
	}
}

// Refusals, timeouts, unreadable entries, oversized results, non-indexable flags
// and non-plain-local roots fall back cleanly without mutating global state.
func TestSessionListIndexFallback(t *testing.T) {
	root := sessionListFixture(t)
	full := filepath.Join(root, "full")
	savedLimit, savedTree := sessionListLimit, sessionListTreeLimit
	savedCap, savedTimeout := sessionListIndexRowCap, sessionListIndexTimeout
	t.Cleanup(func() {
		sessionListLimit, sessionListTreeLimit = savedLimit, savedTree
		sessionListIndexRowCap, sessionListIndexTimeout = savedCap, savedTimeout
	})
	sessionListLimit = 1
	sessionListTreeLimit = 2
	never := func() bool { return false }

	// Every refusal falls back to a child.
	refusal := ""
	useIndexPipe(t, serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return servwire.Refuse(refusal)
	}), os.Getpid())
	for _, refusal = range []string{
		servwire.RefusalNotIndexed, servwire.RefusalNotReady, servwire.RefusalBehind,
		servwire.RefusalNotFound, servwire.RefusalTooLarge, servwire.RefusalUnreadableToService,
		servwire.RefusalBadRequest, servwire.RefusalProtocol,
	} {
		if _, answered, stopped := sessionList([]string{full}, root, never); answered || stopped {
			t.Errorf("refusal %s: answered=%v stopped=%v, want false, false", refusal, answered, stopped)
		}
	}

	// Unreadable entry falls back to a child (never calls leaveOutWindowsOwn).
	at := time.Now()
	zero := int64(0)
	useIndexPipe(t, serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return &servwire.Answer{
			OK: true, AsOf: at, FilledAt: at,
			List: &servwire.List{
				Shown:        []servwire.Entry{{Path: "b.txt", SizeBytes: 3, ModNanos: at.UnixNano()}},
				MatchedCount: 1, MatchedBytes: 3, ScannedFiles: 1, SkippedLinks: &zero,
				Unreadable: []string{"locked"},
			},
		}
	}), os.Getpid())
	if _, answered, stopped := sessionList([]string{full}, root, never); answered || stopped {
		t.Errorf("unreadable entry: answered=%v stopped=%v, want false, false", answered, stopped)
	}

	// Row cap boundary: at cap answers, above cap falls back to a child.
	rows := []servwire.Entry{
		{Path: "a.txt", SizeBytes: 1, ModNanos: at.UnixNano()},
		{Path: "b.txt", SizeBytes: 2, ModNanos: at.UnixNano()},
		{Path: "c.txt", SizeBytes: 3, ModNanos: at.UnixNano()},
	}
	useIndexPipe(t, serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		return &servwire.Answer{
			OK: true, AsOf: at, FilledAt: at,
			List: &servwire.List{
				Shown: rows, MatchedCount: 3, MatchedBytes: 6, ScannedFiles: 3, SkippedLinks: &zero,
			},
		}
	}), os.Getpid())
	sessionListIndexRowCap = len(rows)
	if _, answered, stopped := sessionList([]string{full}, root, never); !answered || stopped {
		t.Errorf("at row cap: answered=%v stopped=%v, want true, false", answered, stopped)
	}
	sessionListIndexRowCap = len(rows) - 1
	if _, answered, stopped := sessionList([]string{full}, root, never); answered || stopped {
		t.Errorf("above row cap: answered=%v stopped=%v, want false, false", answered, stopped)
	}
	sessionListIndexRowCap = savedCap

	// Timeout falls back to a child; call cancellation stops the call.
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	useIndexPipe(t, serveIndex(t, func(context.Context, *servwire.Request, windows.Token) *servwire.Answer {
		<-release
		return nil
	}), os.Getpid())
	sessionListIndexTimeout = 50 * time.Millisecond
	start := time.Now()
	if _, answered, stopped := sessionList([]string{full}, root, never); answered || stopped || time.Since(start) > 2*time.Second {
		t.Errorf("timeout: answered=%v stopped=%v after %s, want false, false quickly", answered, stopped, time.Since(start))
	}
	sessionListIndexTimeout = 5 * time.Second
	var stopFlag atomic.Bool
	cancelAt := time.AfterFunc(50*time.Millisecond, func() { stopFlag.Store(true) })
	t.Cleanup(func() { cancelAt.Stop() })
	start = time.Now()
	if _, answered, stopped := sessionList([]string{full}, root, stopFlag.Load); !answered || !stopped || time.Since(start) > 2*time.Second {
		t.Errorf("cancelled while waiting: answered=%v stopped=%v after %s, want true, true quickly", answered, stopped, time.Since(start))
	}

	// Non-indexable options and non-plain-local roots never query the service.
	asked := 0
	useIndexPipe(t, serveIndex(t, indexHandler(t, root, &asked)), os.Getpid())
	for _, args := range [][]string{
		{full, "--exclude-hidden"},
		{full, "--links"},
		{full, "--exclude-dir", "sub"},
		{full, "--full-walk"},
		{`\\no-such-server\share`},
		{filepath.Join(full, "junction")},
	} {
		if _, answered, stopped := sessionList(args, root, never); answered || stopped {
			t.Errorf("non-indexable %v: answered=%v stopped=%v, want false, false", args, answered, stopped)
		}
	}
	if asked != 0 {
		t.Errorf("non-indexable or non-plain-local calls asked the service %d times", asked)
	}
}
