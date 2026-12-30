//go:build windows

package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"filedo/gateway"
)

func TestMcpVersionCacheKeyNormalizationAndEviction(t *testing.T) {
	if mcpVersionCacheLimit != 2048 {
		t.Fatalf("mcpVersionCacheLimit = %d, want 2048", mcpVersionCacheLimit)
	}

	dir := t.TempDir()
	localA := filepath.Join(dir, "Sample.txt")
	localB := strings.ToUpper(localA)
	v1 := fileVersionFromBytes([]byte("v1"))
	v2 := fileVersionFromBytes([]byte("v2"))
	v3 := fileVersionFromBytes([]byte("v3"))
	v4 := fileVersionFromBytes([]byte("v4"))

	c := newMCPVersionCache(3)
	// Invalid version tokens are ignored.
	c.set("", localA, "not-a-token")
	if c.len() != 0 {
		t.Fatalf("invalid token stored: len=%d", c.len())
	}
	// ADS streams are skipped for local keys.
	if _, ok := mcpVersionPathKey("", localA+":ads"); ok {
		t.Fatalf("expected ADS stream path to be rejected")
	}

	// Local keys normalize case via editTurnKey; lowercase prefix with uppercase hex normalizes to lowercase.
	upperHex := versionTokenPrefix + strings.ToUpper(strings.TrimPrefix(v1, versionTokenPrefix))
	c.set("", localA, upperHex)
	if got, ok := c.get("", localB); !ok || got != v1 {
		t.Fatalf("local case-insensitive get = (%q, %v), want (%q, true)", got, ok, v1)
	}

	// Remote keys normalize host and slash/case without local disk access.
	c.set("BoxA", `D:/Remote/File.txt`, v2)
	if got, ok := c.get("boxa", `d:\remote\file.txt`); !ok || got != v2 {
		t.Fatalf("remote case-insensitive get = (%q, %v), want (%q, true)", got, ok, v2)
	}
	// Different host keeps separate entry.
	if _, ok := c.get("BoxB", `D:\Remote\File.txt`); ok {
		t.Fatalf("remote entry leaked across hosts")
	}

	// Bounded LRU eviction at limit 3: order is now [localA, BoxA/File.txt].
	p3 := filepath.Join(dir, "three.txt")
	p4 := filepath.Join(dir, "four.txt")
	c.set("", p3, v3)
	// Refresh localA so BoxA/File.txt becomes the oldest.
	c.set("", localA, v1)
	c.set("", p4, v4)
	if c.len() != 3 {
		t.Fatalf("cache len = %d, want 3", c.len())
	}
	if _, ok := c.get("BoxA", `D:\Remote\File.txt`); ok {
		t.Fatalf("expected oldest entry (BoxA/File.txt) to be evicted")
	}
	for _, want := range []struct{ path, ver string }{{localA, v1}, {p3, v3}, {p4, v4}} {
		if got, ok := c.get("", want.path); !ok || got != want.ver {
			t.Fatalf("entry %q = (%q, %v), want (%q, true)", want.path, got, ok, want.ver)
		}
	}

	// Concurrent read/write safety.
	big := newMCPVersionCache(64)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				p := filepath.Join(dir, fmt.Sprintf("f-%d-%d.txt", id, j))
				ver := fileVersionFromBytes([]byte(fmt.Sprintf("%d-%d", id, j)))
				big.set("", p, ver)
				big.get("", p)
				if j%10 == 0 {
					big.forget("", p)
				}
			}
		}(i)
	}
	wg.Wait()
	if big.len() > 64 {
		t.Fatalf("concurrent cache exceeded limit: len=%d", big.len())
	}
}

func TestMcpWriteTextExpectVersionManifest(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	target := filepath.Join(dir, "a.txt")
	ver := fileVersionFromBytes([]byte("hello"))

	readManifest := func(line []string) []map[string]interface{} {
		t.Helper()
		var manifestPath string
		for _, w := range line {
			if strings.HasPrefix(w, "--writes-from=") {
				manifestPath = strings.TrimPrefix(w, "--writes-from=")
			}
		}
		if manifestPath == "" {
			t.Fatalf("missing --writes-from in %q", line)
		}
		raw, err := os.ReadFile(manifestPath)
		if err != nil {
			t.Fatal(err)
		}
		var rows []map[string]interface{}
		for _, ln := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			var row map[string]interface{}
			if err := json.Unmarshal([]byte(ln), &row); err != nil {
				t.Fatalf("bad manifest line %q: %v", ln, err)
			}
			rows = append(rows, row)
		}
		return rows
	}

	// Single-file top-level expect-version and expectVersion alias serialize as expectVersion.
	for _, key := range []string{"expect-version", "expectVersion"} {
		line, err := mcpTestLine(t, "write_text", map[string]interface{}{
			"path": "a.txt", "text": "new", "mode": "replace", key: ver,
		})
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		rows := readManifest(line)
		if len(rows) != 1 || rows[0]["path"] != target || rows[0]["expectVersion"] != ver {
			t.Fatalf("%s: manifest row = %v", key, rows)
		}
		if _, leaked := rows[0]["expect-version"]; leaked {
			t.Fatalf("%s: manifest leaked kebab key: %v", key, rows[0])
		}
	}

	// writes[] items with expect-version and expectVersion alias serialize as expectVersion.
	line, err := mcpTestLine(t, "write_text", map[string]interface{}{
		"writes": []map[string]interface{}{
			{"path": "a.txt", "text": "1", "mode": "replace", "expect-version": ver},
			{"path": "b.txt", "text": "2", "mode": "create", "expectVersion": versionTokenMissing},
		},
	})
	if err != nil {
		t.Fatalf("writes manifest: %v", err)
	}
	rows := readManifest(line)
	if len(rows) != 2 || rows[0]["expectVersion"] != ver || rows[1]["expectVersion"] != versionTokenMissing {
		t.Fatalf("writes manifest rows = %v", rows)
	}

	// Refusals: top-level expect-version + writes, kind dir + expect-version, non-string expect-version.
	for _, bad := range []map[string]interface{}{
		{"writes": []map[string]interface{}{{"path": "a.txt", "text": "1"}}, "expect-version": ver},
		{"writes": []map[string]interface{}{{"path": "sub\\", "kind": "dir", "expect-version": versionTokenMissing}}},
		{"path": "a.txt", "text": "1", "expect-version": 42},
	} {
		if line, err := mcpTestLine(t, "write_text", bad); err == nil {
			t.Errorf("expected refusal for %v, got %q", bad, line)
		}
	}
}

func mcpCallJSONTool(t *testing.T, srv *mcpClient, id int, name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
	t.Helper()
	argsJSON, err := json.Marshal(args)
	if err != nil {
		t.Fatal(err)
	}
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"tools/call","params":{"name":%q,"arguments":%s,%s}}`, id, name, argsJSON, mcpTestMeta)
	res := srv.result(req)
	isErr, _ := res["isError"].(bool)
	var sc map[string]interface{}
	if rawSC, ok := res["structuredContent"].(map[string]interface{}); ok {
		sc = rawSC
	}
	var text string
	if items, ok := res["content"].([]interface{}); ok && len(items) > 0 {
		if first, ok := items[0].(map[string]interface{}); ok {
			text, _ = first["text"].(string)
		}
	}
	return isErr, sc, text
}

func TestMcpVersionGuardSchemaAdvertised(t *testing.T) {
	tools := mcpTestTools(t)
	wt := tools["write_text"]
	props := wt.inputSchema["properties"].(map[string]interface{})
	if _, ok := props["expect-version"]; !ok {
		t.Fatalf("write_text schema missing top-level expect-version")
	}
	writesProp := props["writes"].(map[string]interface{})
	itemProps := writesProp["items"].(map[string]interface{})["properties"].(map[string]interface{})
	if _, ok := itemProps["expect-version"]; !ok {
		t.Fatalf("write_text writes.items schema missing expect-version")
	}
	if _, dup := itemProps["expectVersion"]; dup {
		t.Fatalf("write_text writes.items schema must not duplicate expectVersion alias")
	}
}

func TestMcpVersionGuardEndToEnd(t *testing.T) {
	dir := t.TempDir()
	srv := startMcp(t, dir)
	nextID := 0
	call := func(name string, args map[string]interface{}) (bool, map[string]interface{}, string) {
		nextID++
		return mcpCallJSONTool(t, srv, nextID, name, args)
	}

	readFileDisk := func(path string) string {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	writeFileDisk := func(path, body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	assertSourceChanged := func(label string, isErr bool, sc map[string]interface{}, text, wantKind string) {
		t.Helper()
		if !isErr {
			t.Fatalf("%s: expected isError=true, got %v (%s)", label, sc, text)
		}
		if code, _ := sc["exitCode"].(float64); int(code) != 12 {
			t.Fatalf("%s: exitCode = %v, want 12 (%s)", label, sc["exitCode"], text)
		}
		if sc["reason"] != reasonSourceChanged {
			t.Fatalf("%s: reason = %v, want %q (%s)", label, sc["reason"], reasonSourceChanged, text)
		}
		msg, _ := sc["message"].(string)
		if !strings.Contains(msg, "the file changed after you read it") {
			t.Fatalf("%s: message %q missing stale-version phrase", label, msg)
		}
		data, _ := sc["data"].(map[string]interface{})
		if data["changeKind"] != wantKind {
			t.Fatalf("%s: changeKind = %v, want %q (data=%v)", label, data["changeKind"], wantKind, data)
		}
	}

	// 1. read_text -> external edit -> write_text (no explicit token) refused, disk preserved; retry still refused.
	f1 := filepath.Join(dir, "ext.txt")
	writeFileDisk(f1, "alpha\n")
	isErr, sc, txt := call("read_text", map[string]interface{}{"files": []map[string]string{{"path": f1}}})
	if isErr {
		t.Fatalf("read_text failed: %s", txt)
	}
	v1 := sc["data"].(map[string]interface{})["version"].(string)
	if v1 != fileVersionFromBytes([]byte("alpha\n")) {
		t.Fatalf("read_text version = %q, want %q", v1, fileVersionFromBytes([]byte("alpha\n")))
	}
	writeFileDisk(f1, "external-change\n")
	isErr, sc, txt = call("write_text", map[string]interface{}{"path": f1, "text": "stale\n", "mode": "replace"})
	assertSourceChanged("external-edit", isErr, sc, txt, versionChangeModified)
	if got := readFileDisk(f1); got != "external-change\n" {
		t.Fatalf("disk file overwritten: %q", got)
	}
	isErr, sc, txt = call("write_text", map[string]interface{}{"path": f1, "text": "stale-retry\n", "mode": "replace"})
	assertSourceChanged("external-edit-retry", isErr, sc, txt, versionChangeModified)

	// 2. re-read -> write_text succeeds -> second write_text succeeds without extra read.
	isErr, sc, txt = call("read_text", map[string]interface{}{"files": []map[string]string{{"path": f1}}})
	if isErr {
		t.Fatalf("re-read failed: %s", txt)
	}
	isErr, sc, txt = call("write_text", map[string]interface{}{"path": f1, "text": "first-write\n", "mode": "replace"})
	if isErr {
		t.Fatalf("write_text after re-read failed: %s", txt)
	}
	isErr, sc, txt = call("write_text", map[string]interface{}{"path": f1, "text": "second-write\n", "mode": "replace"})
	if isErr {
		t.Fatalf("second write_text failed: %s", txt)
	}
	if got := readFileDisk(f1); got != "second-write\n" {
		t.Fatalf("disk file = %q, want second-write", got)
	}

	// 3. read_text -> replace_text -> write_text succeeds; external edit after replace_text is refused.
	f2 := filepath.Join(dir, "rep.txt")
	writeFileDisk(f2, "hello world\n")
	isErr, _, txt = call("read_text", map[string]interface{}{"files": []map[string]string{{"path": f2}}})
	if isErr {
		t.Fatalf("read_text f2 failed: %s", txt)
	}
	isErr, _, txt = call("replace_text", map[string]interface{}{
		"paths": []string{f2},
		"pairs": []map[string]string{{"old": "world", "new": "filedo"}},
	})
	if isErr {
		t.Fatalf("replace_text f2 failed: %s", txt)
	}
	isErr, _, txt = call("write_text", map[string]interface{}{"path": f2, "text": "after-replace\n", "mode": "replace"})
	if isErr {
		t.Fatalf("write_text after replace_text failed: %s", txt)
	}
	if got := readFileDisk(f2); got != "after-replace\n" {
		t.Fatalf("f2 = %q, want after-replace", got)
	}
	// Replace again in-session, then modify externally: write_text must refuse the stale edit.
	isErr, _, txt = call("replace_text", map[string]interface{}{
		"paths": []string{f2},
		"pairs": []map[string]string{{"old": "after-replace", "new": "after-replace-2"}},
	})
	if isErr {
		t.Fatalf("second replace_text f2 failed: %s", txt)
	}
	writeFileDisk(f2, "external-after-replace\n")
	isErr, sc, txt = call("write_text", map[string]interface{}{"path": f2, "text": "stale-after-replace\n", "mode": "replace"})
	assertSourceChanged("external-after-replace", isErr, sc, txt, versionChangeModified)
	if got := readFileDisk(f2); got != "external-after-replace\n" {
		t.Fatalf("f2 overwritten after external edit: %q", got)
	}

	// 4. Shared-MCP subagent simulation: caller A reads v1, caller B reads v1 & writes v2 with expect-version: v1,
	// caller A writes with expect-version: v1 -> refused, B's v2 preserved.
	f3 := filepath.Join(dir, "shared.txt")
	writeFileDisk(f3, "shared-v1\n")
	isErr, sc, txt = call("read_text", map[string]interface{}{"files": []map[string]string{{"path": f3}}})
	if isErr {
		t.Fatalf("read_text f3 failed: %s", txt)
	}
	sharedV1 := sc["data"].(map[string]interface{})["version"].(string)
	isErr, _, txt = call("write_text", map[string]interface{}{
		"path": f3, "text": "shared-v2-from-B\n", "mode": "replace", "expect-version": sharedV1,
	})
	if isErr {
		t.Fatalf("subagent B write failed: %s", txt)
	}
	// Session memory now holds v2, yet explicit expect-version: v1 from subagent A MUST win and fail.
	isErr, sc, txt = call("write_text", map[string]interface{}{
		"path": f3, "text": "shared-stale-from-A\n", "mode": "replace", "expect-version": sharedV1,
	})
	assertSourceChanged("subagent-A-stale-explicit", isErr, sc, txt, versionChangeModified)
	if got := readFileDisk(f3); got != "shared-v2-from-B\n" {
		t.Fatalf("subagent B write overwritten: %q", got)
	}

	// 5. read_text with if-exists: true on missing file ("missing") -> external creation -> write_text refused.
	f4 := filepath.Join(dir, "born.txt")
	isErr, sc, txt = call("read_text", map[string]interface{}{
		"files": []map[string]string{{"path": f4}}, "if-exists": true,
	})
	if isErr {
		t.Fatalf("read_text if-exists failed: %s", txt)
	}
	if sc["data"].(map[string]interface{})["version"] != versionTokenMissing {
		t.Fatalf("missing version = %v, want %q", sc["data"].(map[string]interface{})["version"], versionTokenMissing)
	}
	writeFileDisk(f4, "created-externally\n")
	for _, mode := range []string{"replace", "create"} {
		isErr, sc, txt = call("write_text", map[string]interface{}{"path": f4, "text": "clobber\n", "mode": mode})
		assertSourceChanged("missing-created-"+mode, isErr, sc, txt, versionChangeCreated)
		if got := readFileDisk(f4); got != "created-externally\n" {
			t.Fatalf("f4 overwritten on mode %s: %q", mode, got)
		}
	}

	// 6. Blind write_text mode: replace on unread file still succeeds.
	f5 := filepath.Join(dir, "blind.txt")
	writeFileDisk(f5, "old-blind\n")
	isErr, _, txt = call("write_text", map[string]interface{}{"path": f5, "text": "new-blind\n", "mode": "replace"})
	if isErr {
		t.Fatalf("blind replace failed: %s", txt)
	}
	if got := readFileDisk(f5); got != "new-blind\n" {
		t.Fatalf("f5 = %q, want new-blind", got)
	}

	// 7. read_text -> delete (yes: true) -> write_text succeeds (session marked missing).
	f6 := filepath.Join(dir, "del.txt")
	writeFileDisk(f6, "to-delete\n")
	isErr, _, txt = call("read_text", map[string]interface{}{"files": []map[string]string{{"path": f6}}})
	if isErr {
		t.Fatalf("read_text f6 failed: %s", txt)
	}
	isErr, _, txt = call("delete", map[string]interface{}{"paths": []string{f6}, "yes": true})
	if isErr {
		t.Fatalf("delete f6 failed: %s", txt)
	}
	isErr, _, txt = call("write_text", map[string]interface{}{"path": f6, "text": "recreated\n", "mode": "create"})
	if isErr {
		t.Fatalf("write_text after delete failed: %s", txt)
	}

	// 8. read_text -> move (yes: true) -> write_text on moved-from (create) and moved-to (replace) succeed.
	f7 := filepath.Join(dir, "move-src.txt")
	f8 := filepath.Join(dir, "move-dst.txt")
	writeFileDisk(f7, "move-body\n")
	isErr, _, txt = call("read_text", map[string]interface{}{"files": []map[string]string{{"path": f7}}})
	if isErr {
		t.Fatalf("read_text f7 failed: %s", txt)
	}
	isErr, _, txt = call("move", map[string]interface{}{"sources": []string{f7}, "to": f8, "yes": true})
	if isErr {
		t.Fatalf("move f7->f8 failed: %s", txt)
	}
	isErr, _, txt = call("write_text", map[string]interface{}{"path": f7, "text": "new-src\n", "mode": "create"})
	if isErr {
		t.Fatalf("write_text moved-from failed: %s", txt)
	}
	isErr, _, txt = call("write_text", map[string]interface{}{"path": f8, "text": "new-dst\n", "mode": "replace"})
	if isErr {
		t.Fatalf("write_text moved-to failed: %s", txt)
	}

	// 9. Multi-file read_text (data.parts[]) + batch write_text (writes[]): stale item aborts whole batch.
	b1 := filepath.Join(dir, "batch1.txt")
	b2 := filepath.Join(dir, "batch2.txt")
	writeFileDisk(b1, "b1-orig\n")
	writeFileDisk(b2, "b2-orig\n")
	isErr, sc, txt = call("read_text", map[string]interface{}{
		"files": []map[string]string{{"path": b1}, {"path": b2}},
	})
	if isErr {
		t.Fatalf("multi read_text failed: %s", txt)
	}
	parts := sc["data"].(map[string]interface{})["parts"].([]interface{})
	if len(parts) != 2 {
		t.Fatalf("parts len = %d, want 2", len(parts))
	}
	writeFileDisk(b2, "b2-external\n")
	isErr, sc, txt = call("write_text", map[string]interface{}{
		"writes": []map[string]interface{}{
			{"path": b1, "text": "b1-new\n", "mode": "replace"},
			{"path": b2, "text": "b2-new\n", "mode": "replace"},
		},
	})
	assertSourceChanged("batch-stale", isErr, sc, txt, versionChangeModified)
	if got := readFileDisk(b1); got != "b1-orig\n" {
		t.Fatalf("batch modified b1 despite stale b2: %q", got)
	}
	if got := readFileDisk(b2); got != "b2-external\n" {
		t.Fatalf("batch modified b2: %q", got)
	}
}

func TestMcpVersionCacheMultiSessionIsolationAndInvalidation(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(f, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1 := fileVersionFromBytes([]byte("v1\n"))
	v2 := fileVersionFromBytes([]byte("v2\n"))
	v3 := fileVersionFromBytes([]byte("v3\n"))

	c := newMCPVersionCache(gateway.MinMaxCacheEntries)
	// Agent B reads v1; Agent A reads v2. Agent A's read must NEVER overwrite or mask Agent B's v1.
	c.setForSession("agent-b", "", f, v1)
	c.setForSession("agent-a", "", f, v2)

	if got, ok, fresh := c.getFreshForSession("agent-b", "", f); !ok || got != v1 || !fresh {
		t.Fatalf("agent-b after agent-a read = (%q, %v, %v), want (%q, true, true)", got, ok, fresh, v1)
	}
	if got, ok, fresh := c.getFreshForSession("agent-a", "", f); !ok || got != v2 || !fresh {
		t.Fatalf("agent-a after read = (%q, %v, %v), want (%q, true, true)", got, ok, fresh, v2)
	}
	// Unread Agent C gets a cache miss.
	if _, ok := c.getForSession("agent-c", "", f); ok {
		t.Fatalf("unread agent-c unexpectedly hit cache")
	}

	// Agent A writes v3: Agent A stays fresh with v3, Agent B is marked invalidated while keeping v1.
	c.recordWriteForSession("agent-a", "", f, v3)
	if !c.isInvalidatedForSession("agent-b", "", f) {
		t.Fatalf("expected agent-b entry to be invalidated after agent-a write")
	}
	if got, ok, fresh := c.getFreshForSession("agent-b", "", f); !ok || got != v1 || fresh {
		t.Fatalf("agent-b after agent-a write = (%q, %v, %v), want (%q, true, false)", got, ok, fresh, v1)
	}
	// Guard injection for Agent B still injects its stale v1 token so the write is refused.
	rawPath, _ := json.Marshal(f)
	guarded := applyWriteTextVersionGuardOnCache(c, "agent-b", "", map[string]json.RawMessage{"path": rawPath})
	var injectedVer string
	if err := json.Unmarshal(guarded["expect-version"], &injectedVer); err != nil || injectedVer != v1 {
		t.Fatalf("agent-b guarded expect-version = %q (err=%v), want %q", injectedVer, err, v1)
	}
	// Re-reading by Agent B clears invalidated and updates to v3.
	c.setForSession("agent-b", "", f, v3)
	if c.isInvalidatedForSession("agent-b", "", f) {
		t.Fatalf("expected agent-b invalidation to clear after re-read")
	}

	// recordToolVersionResultForSession for write_text, replace_text, delete, move, move_batch.
	makeResult := func(data map[string]interface{}, numbers map[string]interface{}) map[string]interface{} {
		env := map[string]interface{}{"exitCode": 0, "data": data}
		if numbers != nil {
			env["numbers"] = numbers
		}
		b, _ := json.Marshal(env)
		return map[string]interface{}{"structuredContent": json.RawMessage(b), "isError": false}
	}
	// write_text by agent-a invalidates agent-b.
	recordToolVersionResultOnCache(c, "agent-a", "", "write_text", nil, makeResult(map[string]interface{}{
		"path": f, "status": writeWritten, "version": v2,
	}, nil), nil)
	if !c.isInvalidatedForSession("agent-b", "", f) {
		t.Fatalf("write_text by agent-a did not invalidate agent-b")
	}
	// writeSkippedUnchanged must NOT invalidate agent-b.
	c.setForSession("agent-b", "", f, v2)
	recordToolVersionResultOnCache(c, "agent-a", "", "write_text", nil, makeResult(map[string]interface{}{
		"path": f, "status": writeSkippedUnchanged, "version": v2,
	}, nil), nil)
	if c.isInvalidatedForSession("agent-b", "", f) {
		t.Fatalf("unchanged write_text should not invalidate agent-b")
	}
	// replace_text by agent-a invalidates agent-b.
	if err := os.WriteFile(f, []byte("v2-rep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	recordToolVersionResultOnCache(c, "agent-a", "", "replace_text", nil, makeResult(map[string]interface{}{
		"dryRun": false,
		"files":  []map[string]interface{}{{"path": f, "changed": true}},
	}, nil), nil)
	if !c.isInvalidatedForSession("agent-b", "", f) {
		t.Fatalf("replace_text by agent-a did not invalidate agent-b")
	}
	// delete by agent-a invalidates agent-b on a file only agent-b read.
	fDel := filepath.Join(dir, "only-b.txt")
	if err := os.WriteFile(fDel, []byte("gone\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	c.setForSession("agent-b", "", fDel, fileVersionFromBytes([]byte("gone\n")))
	if err := os.Remove(fDel); err != nil {
		t.Fatal(err)
	}
	delArgs, _ := json.Marshal([]string{fDel})
	recordToolVersionResultOnCache(c, "agent-a", "", "delete", map[string]json.RawMessage{"paths": delArgs}, makeResult(map[string]interface{}{}, map[string]interface{}{"deletedFiles": float64(1)}), nil)
	if !c.isInvalidatedForSession("agent-b", "", fDel) {
		t.Fatalf("delete by agent-a did not invalidate agent-b")
	}
	// move_batch by agent-a invalidates agent-b on src and dst.
	fSrc := filepath.Join(dir, "mb-src.txt")
	fDst := filepath.Join(dir, "mb-dst.txt")
	c.setForSession("agent-b", "", fSrc, v1)
	c.setForSession("agent-b", "", fDst, v1)
	shaHex := strings.TrimPrefix(v2, versionTokenPrefix)
	recordToolVersionResultOnCache(c, "agent-a", "", "move_batch", nil, makeResult(map[string]interface{}{
		"files": []map[string]interface{}{{"src": fSrc, "dst": fDst, "status": "moved", "sha256": shaHex}},
	}, nil), nil)
	if !c.isInvalidatedForSession("agent-b", "", fSrc) || !c.isInvalidatedForSession("agent-b", "", fDst) {
		t.Fatalf("move_batch by agent-a did not invalidate agent-b src/dst")
	}

	// Subtree move invalidates another session that read a file inside the moved directory.
	subSrc := filepath.Join(dir, "sub-src")
	subDst := filepath.Join(dir, "sub-dst")
	subFile := filepath.Join(subSrc, "inner.txt")
	c.setForSession("agent-b", "boxa", subFile, v1)
	c.remapSubtreeOnMoveForSession("agent-a", "boxa", subSrc, subDst)
	if !c.isInvalidatedForSession("agent-b", "boxa", subFile) {
		t.Fatalf("subtree move by agent-a did not invalidate agent-b entry")
	}

	// Counters and DropSession.
	stats := c.Stats()
	if stats.Hits == 0 || stats.Misses == 0 || stats.Invalidations < 5 || stats.Sessions != 2 {
		t.Fatalf("unexpected stats: %+v", stats)
	}
	dropped := c.DropSession("agent-b")
	if dropped == 0 {
		t.Fatalf("expected DropSession to remove agent-b entries")
	}
	if _, ok := c.getForSession("agent-b", "", f); ok {
		t.Fatalf("agent-b entry remained after DropSession")
	}
}

func TestMcpVersionCacheTrimPressureAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	c := newMCPVersionCache(10)
	for i := 0; i < 12; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f-%02d.txt", i))
		c.setForSession("s1", "", p, fileVersionFromBytes([]byte(fmt.Sprintf("body-%d", i))))
	}
	s := c.Stats()
	if s.Entries != 10 || s.Limit != 10 || s.Evictions != 2 {
		t.Fatalf("stats after overflow = %+v, want entries=10 limit=10 evictions=2", s)
	}

	// Normal pressure leaves entries alone.
	if n, err := c.TrimForPressure(gateway.PressureNormal); err != nil || n != 0 || c.len() != 10 {
		t.Fatalf("PressureNormal = (%d, %v), len=%d", n, err, c.len())
	}
	// Elevated pressure trims to half.
	if n, err := c.TrimForPressure(gateway.PressureElevated); err != nil || n != 5 || c.len() != 5 {
		t.Fatalf("PressureElevated = (%d, %v), len=%d", n, err, c.len())
	}
	// Explicit Trim(2).
	if n := c.Trim(2); n != 3 || c.len() != 2 {
		t.Fatalf("Trim(2) = %d, len=%d", n, c.len())
	}
	// High pressure clears everything.
	if n, err := c.TrimForPressure(gateway.PressureHigh); err != nil || n != 2 || c.len() != 0 {
		t.Fatalf("PressureHigh = (%d, %v), len=%d", n, err, c.len())
	}
	s = c.Stats()
	if s.Trims != 3 || s.Evictions != 12 {
		t.Fatalf("stats after trims = %+v, want trims=3 evictions=12", s)
	}

	// Concurrent multi-session stress.
	shared := newMCPVersionCache(32)
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			sess := fmt.Sprintf("sess-%d", id%4)
			for j := 0; j < 80; j++ {
				p := filepath.Join(dir, fmt.Sprintf("c-%d.txt", j%12))
				v := fileVersionFromBytes([]byte(fmt.Sprintf("%d-%d", id, j)))
				shared.setForSession(sess, "", p, v)
				shared.getFreshForSession(sess, "", p)
				if j%5 == 0 {
					shared.recordWriteForSession(sess, "", p, v)
				}
				if j%17 == 0 {
					shared.Trim(16)
				}
			}
		}(i)
	}
	wg.Wait()
	if shared.len() > 32 {
		t.Fatalf("concurrent multi-session cache exceeded limit: len=%d", shared.len())
	}
}
