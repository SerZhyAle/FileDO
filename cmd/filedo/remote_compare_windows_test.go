//go:build windows

package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCrossHostCompareHelperProcess is a fake child-process stand-in for
// `ssh -T -o BatchMode=yes -- <alias> filedo mcp`, serving file_info, list,
// checksum, and compare from a real local root folder without ever returning
// file contents across the wire.
func TestCrossHostCompareHelperProcess(t *testing.T) {
	if os.Getenv("FILEDO_TEST_XCOMPARE_MODE") == "" {
		return
	}
	hostTag := os.Getenv("FILEDO_TEST_XCOMPARE_HOST")
	mode := os.Getenv("FILEDO_TEST_XCOMPARE_MODE")
	logFile := os.Getenv("FILEDO_TEST_XCOMPARE_LOG")
	logCall := func(line string) {
		if logFile == "" {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		_, _ = f.WriteString(line + "\n")
		_ = f.Close()
	}

	if mode == "unreachable" {
		_, _ = os.Stderr.WriteString("ssh: connect to host " + hostTag + " port 22: Connection timed out\n")
		os.Exit(255)
	}

	writeMsg := func(v interface{}) {
		b, _ := json.Marshal(v)
		_, _ = os.Stdout.Write(append(b, '\n'))
	}
	writeToolResult := func(id json.RawMessage, env map[string]interface{}, isErr bool) {
		raw, _ := json.Marshal(env)
		writeMsg(map[string]interface{}{
			"jsonrpc": "2.0",
			"id":      id,
			"result": map[string]interface{}{
				"content":           []map[string]interface{}{{"type": "text", "text": string(raw)}},
				"structuredContent": json.RawMessage(raw),
				"isError":           isErr,
			},
		})
	}

	mcpTools, mcpErr := mcpToolList()
	if mcpErr != nil {
		_, _ = os.Stderr.WriteString("mcpToolList failed: " + mcpErr.Error() + "\n")
		os.Exit(1)
	}
	mcpToolsByName := make(map[string]mcpTool, len(mcpTools))
	for _, tool := range mcpTools {
		mcpToolsByName[tool.name] = tool
	}

	injectUnreadableRel := os.Getenv("FILEDO_TEST_XCOMPARE_UNREADABLE")
	injectCollision := os.Getenv("FILEDO_TEST_XCOMPARE_COLLISION") == "1"
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadBytes('\n')
		line = []byte(strings.TrimSpace(string(line)))
		if len(line) > 0 {
			var req struct {
				JSONRPC string          `json:"jsonrpc"`
				ID      json.RawMessage `json:"id"`
				Method  string          `json:"method"`
				Params  struct {
					Name      string                     `json:"name"`
					Arguments map[string]json.RawMessage `json:"arguments"`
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
						"capabilities":    map[string]interface{}{"tools": map[string]interface{}{}},
						"serverInfo":      map[string]interface{}{"name": "filedo", "version": "2612271200"},
					},
				})
			case "notifications/initialized", "notifications/cancelled":
			case "ping":
				writeMsg(map[string]interface{}{"jsonrpc": "2.0", "id": req.ID, "result": map[string]interface{}{}})
			case "tools/list":
				writeMsg(map[string]interface{}{
					"jsonrpc": "2.0",
					"id":      req.ID,
					"result": map[string]interface{}{
						"tools": []map[string]interface{}{
							{"name": "file_info"},
							{"name": "list"},
							{"name": "checksum"},
							{"name": "compare"},
						},
					},
				})
			case "tools/call":
				logCall(fmt.Sprintf("HOST=%s TOOL=%s ARGS=%s", hostTag, req.Params.Name, mustCompactJSON(req.Params.Arguments)))
				if tool, ok := mcpToolsByName[req.Params.Name]; ok {
					if verr := tool.validateRemoteArgs(req.Params.Arguments); verr != nil {
						writeMsg(map[string]interface{}{
							"jsonrpc": "2.0",
							"id":      req.ID,
							"result":  mcpFailedCall(verr.Error()),
						})
						continue
					}
				}
				switch req.Params.Name {
				case "file_info":
					var p, hashAlgo string
					_ = json.Unmarshal(req.Params.Arguments["path"], &p)
					_ = json.Unmarshal(req.Params.Arguments["hash"], &hashAlgo)
					info, serr := os.Stat(p)
					if serr != nil {
						code := 11
						reason := "target-missing"
						if errors.Is(serr, os.ErrPermission) {
							code = 12
							reason = "permission"
						}
						writeToolResult(req.ID, map[string]interface{}{
							"command":  "info",
							"exitCode": code,
							"reason":   reason,
							"message":  serr.Error(),
						}, true)
						continue
					}
					if info.IsDir() {
						if hashAlgo != "" {
							writeToolResult(req.ID, map[string]interface{}{
								"command":  "info",
								"exitCode": 10,
								"reason":   "bad-argument",
								"message":  "--hash and --text are only supported for file info",
							}, true)
							continue
						}
						writeToolResult(req.ID, map[string]interface{}{
							"command":  "info",
							"exitCode": 0,
							"data": map[string]interface{}{
								"type":    "folder",
								"path":    p,
								"modTime": info.ModTime().Format(time.RFC3339Nano),
							},
						}, false)
						continue
					}
					data := map[string]interface{}{
						"type":      "file",
						"path":      p,
						"sizeBytes": info.Size(),
						"modTime":   info.ModTime().Format(time.RFC3339Nano),
					}
					if strings.EqualFold(hashAlgo, "sha256") {
						b, rerr := os.ReadFile(p)
						if rerr != nil {
							writeToolResult(req.ID, map[string]interface{}{
								"command":  "info",
								"exitCode": 12,
								"message":  rerr.Error(),
							}, true)
							continue
						}
						sum := sha256.Sum256(b)
						data["checksum"] = map[string]interface{}{
							"algorithm": "sha256",
							"value":     hex.EncodeToString(sum[:]),
							"sizeBytes": info.Size(),
						}
					}
					writeToolResult(req.ID, map[string]interface{}{
						"command":  "info",
						"exitCode": 0,
						"data":     data,
					}, false)

				case "list":
					var root string
					_ = json.Unmarshal(req.Params.Arguments["path"], &root)
					scan := scanFiles(root)
					files := make([]map[string]interface{}, 0, len(scan.files))
					for _, fm := range scan.files {
						files = append(files, map[string]interface{}{
							"path":      filepath.ToSlash(fm.rel),
							"sizeBytes": fm.size,
							"modTime":   fm.mod.Format(time.RFC3339Nano),
						})
					}
					if injectCollision && len(files) > 0 {
						first := files[0]
						dupPath := strings.ToUpper(first["path"].(string))
						if dupPath == first["path"].(string) {
							dupPath = strings.ToLower(first["path"].(string))
						}
						files = append(files, map[string]interface{}{
							"path":      dupPath,
							"sizeBytes": first["sizeBytes"],
							"modTime":   first["modTime"],
						})
					}
					unreadable := []map[string]interface{}{}
					exitCode := 0
					incomplete := false
					if injectUnreadableRel != "" {
						unreadable = append(unreadable, map[string]interface{}{
							"path":       injectUnreadableRel,
							"reason":     "access is denied",
							"reasonCode": "permission",
						})
						exitCode = 12
						incomplete = true
					}
					writeToolResult(req.ID, map[string]interface{}{
						"command":  "list",
						"exitCode": exitCode,
						"data": map[string]interface{}{
							"root":           root,
							"files":          files,
							"unreadable":     unreadable,
							"rootUnreadable": false,
							"incomplete":     incomplete,
							"truncated":      false,
						},
					}, exitCode != 0)

				case "checksum":
					var single string
					var many []string
					if raw, ok := req.Params.Arguments["path"]; ok {
						_ = json.Unmarshal(raw, &single)
						many = []string{single}
					} else if raw, ok := req.Params.Arguments["paths"]; ok {
						_ = json.Unmarshal(raw, &many)
					}
					files := make([]map[string]interface{}, 0, len(many))
					unreadable := []map[string]interface{}{}
					singleHash := ""
					for _, p := range many {
						b, rerr := os.ReadFile(p)
						if rerr != nil {
							unreadable = append(unreadable, map[string]interface{}{
								"path":       p,
								"reason":     rerr.Error(),
								"reasonCode": "target-missing",
							})
							continue
						}
						sum := sha256.Sum256(b)
						hx := hex.EncodeToString(sum[:])
						if len(many) == 1 {
							singleHash = hx
						}
						files = append(files, map[string]interface{}{
							"path":      filepath.Base(p),
							"fullPath":  p,
							"hash":      hx,
							"sizeBytes": int64(len(b)),
						})
					}
					exitCode := 0
					if len(unreadable) > 0 {
						exitCode = 11
					}
					data := map[string]interface{}{
						"files":      files,
						"unreadable": unreadable,
						"incomplete": len(unreadable) > 0,
					}
					if singleHash != "" {
						data["hash"] = singleHash
					}
					writeToolResult(req.ID, map[string]interface{}{
						"command":  "hash",
						"exitCode": exitCode,
						"data":     data,
					}, exitCode != 0)

				case "compare":
					var src, dst string
					var byHash, strict bool
					_ = json.Unmarshal(req.Params.Arguments["source"], &src)
					_ = json.Unmarshal(req.Params.Arguments["destination"], &dst)
					_ = json.Unmarshal(req.Params.Arguments["by-hash"], &byHash)
					_ = json.Unmarshal(req.Params.Arguments["strict"], &strict)
					res, _ := compareFolders(src, dst)
					exitCode := 0
					verdict := string(VerdictDone)
					status := "done"
					reason := ""
					if strict {
						if res.OnlySourceFiles+res.OnlyTargetFiles+res.DiffFiles > 0 {
							exitCode = 1
							verdict = string(VerdictFailed)
							status = "defect"
							reason = compareDiffersReason
						} else {
							verdict = string(VerdictPassed)
						}
					}
					writeToolResult(req.ID, map[string]interface{}{
						"schemaVersion": 1,
						"command":       "compare",
						"status":        status,
						"verdict":       verdict,
						"exitCode":      exitCode,
						"reason":        reason,
						"numbers": map[string]interface{}{
							"onlyInSource":   res.OnlySourceFiles,
							"onlyInTarget":   res.OnlyTargetFiles,
							"differentFiles": res.DiffFiles,
							"sameFiles":      res.SameFiles,
							"totalSource":    res.SourceTotalFiles,
							"totalTarget":    res.TargetTotalFiles,
						},
						"data": map[string]interface{}{
							"onlyInSource":   res.OnlySourceFiles,
							"onlyInTarget":   res.OnlyTargetFiles,
							"differentFiles": res.DiffFiles,
							"sameFiles":      res.SameFiles,
							"diffs":          []interface{}{},
							"onlySource":     []interface{}{},
							"onlyTarget":     []interface{}{},
							"delegated":      true,
						},
					}, false)
				}
			}
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				os.Exit(0)
			}
			os.Exit(1)
		}
	}
}

func mustCompactJSON(m map[string]json.RawMessage) string {
	b, _ := json.Marshal(m)
	return string(b)
}

func newCrossCompareTestPool(t *testing.T, hosts []remoteHost, extraEnv map[string]map[string]string, logPath string) *remoteMCPPool {
	t.Helper()
	pool := newRemoteMCPPool(remoteMCPPoolOptions{
		IdleTimeout: -1,
		Lookup: func(name string) (remoteHost, error) {
			cfg := remoteHostsConfig{Path: "cli-settings.json", Hosts: hosts}
			return cfg.lookup(name)
		},
		Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
			cmd := exec.Command(os.Args[0], "-test.run=^TestCrossHostCompareHelperProcess$")
			env := append(os.Environ(),
				"FILEDO_TEST_XCOMPARE_MODE=serve",
				"FILEDO_TEST_XCOMPARE_HOST="+host.Name,
				"FILEDO_TEST_XCOMPARE_LOG="+logPath,
			)
			for k, v := range extraEnv[strings.ToLower(host.Name)] {
				env = append(env, k+"="+v)
			}
			cmd.Env = env
			return startRemoteMCPCmd(cmd, nil, false)
		},
	})
	t.Cleanup(func() { _ = pool.Close() })
	return pool
}

func writeTestFileWithTime(t *testing.T, path string, data []byte, mt time.Time) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	if !mt.IsZero() {
		if err := os.Chtimes(path, mt, mt); err != nil {
			t.Fatal(err)
		}
	}
}

func TestCrossHostCompareTwoFilesAndDirections(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "calls.log")
	fixed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	localA := filepath.Join(tmp, "local файл A.bin")
	remoteA := filepath.Join(tmp, "remote файл A.bin")
	remoteB := filepath.Join(tmp, "remote файл B.bin")
	writeTestFileWithTime(t, localA, []byte("ABCD"), fixed)
	writeTestFileWithTime(t, remoteA, []byte("WXYZ"), fixed) // same size, different content
	writeTestFileWithTime(t, remoteB, []byte("ABCD"), fixed) // same size, same content

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a", Kind: remoteHostKindWindows},
		{Name: "BoxB", SSH: "box-b", Kind: remoteHostKindWindows},
	}
	pool := newCrossCompareTestPool(t, hosts, nil, logPath)

	// Local -> Remote without byHash: same size => identical.
	ans, err := runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local",
		ToHost:   "BoxA",
		Source:   localA,
		Target:   remoteA,
		ByHash:   false,
		Strict:   true,
	})
	if err != nil {
		t.Fatalf("local->remote size-only strict failed: %v", err)
	}
	if ans.ExitCode != 0 || ans.Verdict != string(VerdictPassed) || ans.Host != "BoxA" {
		t.Fatalf("unexpected answer: %+v", ans)
	}

	// Local -> Remote with byHash: same size, differing content => exit 1 Failed.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local",
		ToHost:   "BoxA",
		Source:   localA,
		Target:   remoteA,
		ByHash:   true,
		Strict:   true,
	})
	if err == nil || ans.ExitCode != 1 || ans.Verdict != string(VerdictFailed) || ans.Reason != compareDiffersReason {
		t.Fatalf("expected strict hash diff exit 1, got ans=%+v err=%v", ans, err)
	}

	// Remote -> Local with byHash matching => exit 0 Passed.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "BoxB",
		ToHost:   "local",
		Source:   remoteB,
		Target:   localA,
		ByHash:   true,
		Strict:   true,
	})
	if err != nil || ans.ExitCode != 0 || ans.Verdict != string(VerdictPassed) || ans.Host != "BoxB" {
		t.Fatalf("remote->local hash match failed: ans=%+v err=%v", ans, err)
	}

	// RemoteA -> RemoteB with byHash differing => exit 1 Failed, Host tagged BoxA->BoxB.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "BoxA",
		ToHost:   "BoxB",
		Source:   remoteA,
		Target:   remoteB,
		ByHash:   true,
		Strict:   true,
	})
	if err == nil || ans.ExitCode != 1 || ans.Host != "BoxA->BoxB" {
		t.Fatalf("remoteA->remoteB hash diff unexpected: ans=%+v err=%v", ans, err)
	}
	if ans.Data["fromHost"] != "BoxA" || ans.Data["toHost"] != "BoxB" {
		t.Fatalf("unexpected fromHost/toHost in data: %+v", ans.Data)
	}
}

func TestCrossHostCompareFolderTreesAndByHashBatch(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "calls.log")
	fixed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	srcDir := filepath.Join(tmp, "src tree")
	dstDir := filepath.Join(tmp, "dst tree")

	// Same file (spaces + Cyrillic)
	writeTestFileWithTime(t, filepath.Join(srcDir, "sub dir", "привет мир.txt"), []byte("hello"), fixed)
	writeTestFileWithTime(t, filepath.Join(dstDir, "sub dir", "привет мир.txt"), []byte("hello"), fixed)
	// Same size, different content (only caught by --by-hash)
	writeTestFileWithTime(t, filepath.Join(srcDir, "same_size.bin"), []byte("1234"), fixed)
	writeTestFileWithTime(t, filepath.Join(dstDir, "same_size.bin"), []byte("5678"), fixed)
	// Unique files (must never be hashed by --by-hash)
	writeTestFileWithTime(t, filepath.Join(srcDir, "only_src.bin"), []byte("unique-src"), fixed)
	writeTestFileWithTime(t, filepath.Join(dstDir, "only_dst.bin"), []byte("unique-dst"), fixed)

	hosts := []remoteHost{{Name: "Srv", SSH: "srv", Kind: remoteHostKindWindows}}
	pool := newCrossCompareTestPool(t, hosts, nil, logPath)

	ans, err := runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local",
		ToHost:   "Srv",
		Source:   srcDir,
		Target:   dstDir,
		ByHash:   true,
		Strict:   true,
	})
	if err == nil || ans.ExitCode != 1 || ans.Verdict != string(VerdictFailed) {
		t.Fatalf("expected exit 1 Failed, got ans=%+v err=%v", ans, err)
	}
	if ans.Numbers["sameFiles"] != int64(1) || ans.Numbers["differentFiles"] != int64(1) ||
		ans.Numbers["onlyInSource"] != int64(1) || ans.Numbers["onlyInTarget"] != int64(1) ||
		ans.Numbers["totalSource"] != int64(3) || ans.Numbers["totalTarget"] != int64(3) {
		t.Fatalf("unexpected numbers: %+v", ans.Numbers)
	}

	// Verify unique files were never passed to remote checksum (zero extra wire work).
	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logStr := string(logData)
	if !strings.Contains(logStr, "TOOL=checksum") {
		t.Fatalf("expected checksum tool call in log:\n%s", logStr)
	}
	if strings.Contains(logStr, "only_src.bin") || strings.Contains(logStr, "only_dst.bin") {
		t.Fatalf("unique files must never be hashed:\n%s", logStr)
	}

	// Non-strict mode returns exit 0 Done with same counts.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local",
		ToHost:   "Srv",
		Source:   srcDir,
		Target:   dstDir,
		ByHash:   true,
		Strict:   false,
	})
	if err != nil || ans.ExitCode != 0 || ans.Verdict != string(VerdictDone) {
		t.Fatalf("expected non-strict exit 0 Done, got ans=%+v err=%v", ans, err)
	}
}

func TestCrossHostCompareSameRemoteDelegates(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "calls.log")
	fixed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	dirA := filepath.Join(tmp, "a")
	dirB := filepath.Join(tmp, "b")
	writeTestFileWithTime(t, filepath.Join(dirA, "one.txt"), []byte("123"), fixed)
	writeTestFileWithTime(t, filepath.Join(dirB, "one.txt"), []byte("123"), fixed)

	hosts := []remoteHost{{Name: "BoxA", SSH: "box-a", Kind: remoteHostKindWindows}}
	pool := newCrossCompareTestPool(t, hosts, nil, logPath)

	ans, err := runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "boxa",
		ToHost:   "BOXA",
		Source:   dirA,
		Target:   dirB,
		Strict:   true,
	})
	if err != nil || ans.ExitCode != 0 || ans.Verdict != string(VerdictPassed) || ans.Host != "BoxA" {
		t.Fatalf("expected same-remote delegation pass, got ans=%+v err=%v", ans, err)
	}
	if ans.Data["delegated"] != true {
		t.Fatalf("expected delegated=true in data: %+v", ans.Data)
	}
	logData, _ := os.ReadFile(logPath)
	if !strings.Contains(string(logData), "TOOL=compare") {
		t.Fatalf("expected TOOL=compare call in log:\n%s", string(logData))
	}
}

func TestCrossHostCompareUnreadableAndCaseCollision(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "calls.log")
	fixed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	srcDir := filepath.Join(tmp, "src")
	dstDir := filepath.Join(tmp, "dst")
	writeTestFileWithTime(t, filepath.Join(srcDir, "alpha.txt"), []byte("a"), fixed)
	writeTestFileWithTime(t, filepath.Join(dstDir, "alpha.txt"), []byte("a"), fixed)

	hosts := []remoteHost{
		{Name: "Unr", SSH: "unr", Kind: remoteHostKindWindows},
		{Name: "Col", SSH: "col", Kind: remoteHostKindWindows},
	}
	pool := newCrossCompareTestPool(t, hosts, map[string]map[string]string{
		"unr": {"FILEDO_TEST_XCOMPARE_UNREADABLE": "locked/private.bin"},
		"col": {"FILEDO_TEST_XCOMPARE_COLLISION": "1"},
	}, logPath)

	// Unreadable entry on remote side => Not proven (exit 12), still reports counts.
	ans, err := runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local",
		ToHost:   "Unr",
		Source:   srcDir,
		Target:   dstDir,
		Strict:   true,
	})
	if err == nil || ans.ExitCode != 12 || ans.Verdict != string(VerdictNotProven) {
		t.Fatalf("expected exit 12 Not proven for unreadable entry, got ans=%+v err=%v", ans, err)
	}

	// Case collision on remote side => Not proven (exit 2), collision recorded in items and data.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local",
		ToHost:   "Col",
		Source:   srcDir,
		Target:   dstDir,
		Strict:   true,
	})
	if err == nil || ans.ExitCode != 2 || ans.Verdict != string(VerdictNotProven) {
		t.Fatalf("expected exit 2 Not proven for case collision, got ans=%+v err=%v", ans, err)
	}
	if _, ok := ans.Data["collisions"]; !ok {
		t.Fatalf("expected collisions in data: %+v", ans.Data)
	}
}

func TestCrossHostCompareRefusals(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "calls.log")
	fixed := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)

	localFile := filepath.Join(tmp, "f.txt")
	localDir := filepath.Join(tmp, "d")
	writeTestFileWithTime(t, localFile, []byte("x"), fixed)
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}

	hosts := []remoteHost{
		{Name: "WinBox", SSH: "win", Kind: remoteHostKindWindows},
		{Name: "Phone", Serial: "EMU1", Kind: remoteHostKindAndroid},
		{Name: "Down", SSH: "down", Kind: remoteHostKindWindows},
	}
	pool := newCrossCompareTestPool(t, hosts, map[string]map[string]string{
		"down": {"FILEDO_TEST_XCOMPARE_MODE": "unreachable"},
	}, logPath)

	// Unknown host => exit 10 listing configured names.
	ans, err := runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local", ToHost: "Nope", Source: localDir, Target: localDir,
	})
	if err == nil || ans.ExitCode != 10 || !strings.Contains(ans.Message, "WinBox") {
		t.Fatalf("expected unknown host exit 10 listing WinBox, got ans=%+v err=%v", ans, err)
	}

	// Android configured host and adb: selector => exit 10 pointing to --host.
	for _, h := range []string{"Phone", "adb:EMU1"} {
		ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
			FromHost: "local", ToHost: h, Source: localDir, Target: "/sdcard",
		})
		if err == nil || ans.ExitCode != 10 || !strings.Contains(ans.Message, "--host") {
			t.Fatalf("expected Android refusal exit 10 for %q, got ans=%+v err=%v", h, ans, err)
		}
	}

	// File vs folder mismatch => exit 10.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local", ToHost: "WinBox", Source: localFile, Target: localDir,
	})
	if err == nil || ans.ExitCode != 10 {
		t.Fatalf("expected file-vs-folder exit 10, got ans=%+v err=%v", ans, err)
	}

	// Mutating delete and sync-plan sub-operations => exit 10.
	for _, tc := range []crossHostCompareRequest{
		{FromHost: "local", ToHost: "WinBox", Source: localDir, Target: localDir, SyncPlan: true},
		{FromHost: "local", ToHost: "WinBox", Source: localDir, Target: localDir, DeleteMode: "source"},
		{FromHost: "local", ToHost: "WinBox", Source: localDir, Target: localDir, ExtraArgs: []string{"del", "source"}},
		{FromHost: "local", ToHost: "WinBox", Source: localDir, Target: localDir, ExtraArgs: []string{"--sync-plan"}},
	} {
		ans, err = runCrossHostCompare(context.Background(), pool, tc)
		if err == nil || ans.ExitCode != 10 {
			t.Fatalf("expected mutating op refusal exit 10 for %+v, got ans=%+v err=%v", tc, ans, err)
		}
	}

	// Unreachable remote host => exit 15.
	ans, err = runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "local", ToHost: "Down", Source: localDir, Target: localDir,
	})
	if err == nil || ans.ExitCode != 15 || ans.Verdict != string(VerdictNotProven) {
		t.Fatalf("expected unreachable exit 15, got ans=%+v err=%v", ans, err)
	}
}

func TestCrossHostCompareRemoteToRemoteFolderDefault(t *testing.T) {
	// Verify the MCP schema gate itself rejects limit=0 on remote `list`.
	tools, err := mcpToolList()
	if err != nil {
		t.Fatalf("mcpToolList failed: %v", err)
	}
	var listTool mcpTool
	found := false
	for _, tool := range tools {
		if tool.name == "list" {
			listTool = tool
			found = true
			break
		}
	}
	if !found {
		t.Fatal("mcpToolList missing list tool")
	}
	tmp := t.TempDir()
	badArgs := map[string]json.RawMessage{
		"path":  json.RawMessage(`"` + strings.ReplaceAll(tmp, `\`, `\\`) + `"`),
		"type":  json.RawMessage(`"file"`),
		"limit": json.RawMessage(`0`),
	}
	verr := listTool.validateRemoteArgs(badArgs)
	if verr == nil || !strings.Contains(verr.Error(), "limit: must be at least 1") {
		t.Fatalf("expected list.validateRemoteArgs to reject limit=0 with \"limit: must be at least 1\", got %v", verr)
	}

	logPath := filepath.Join(tmp, "calls.log")
	fixed := time.Date(2026, 12, 29, 12, 0, 0, 0, time.UTC)
	boxADir := filepath.Join(tmp, "boxA")
	boxBDir := filepath.Join(tmp, "boxB")
	writeTestFileWithTime(t, filepath.Join(boxADir, "root.txt"), []byte("alpha"), fixed)
	writeTestFileWithTime(t, filepath.Join(boxADir, "sub", "nested.txt"), []byte("bravo"), fixed)
	writeTestFileWithTime(t, filepath.Join(boxBDir, "root.txt"), []byte("alpha"), fixed)
	writeTestFileWithTime(t, filepath.Join(boxBDir, "sub", "nested.txt"), []byte("bravo"), fixed)

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a", Kind: remoteHostKindWindows},
		{Name: "BoxB", SSH: "box-b", Kind: remoteHostKindWindows},
	}
	pool := newCrossCompareTestPool(t, hosts, nil, logPath)

	ans, err := runCrossHostCompare(context.Background(), pool, crossHostCompareRequest{
		FromHost: "BoxA",
		ToHost:   "BoxB",
		Source:   boxADir,
		Target:   boxBDir,
		ByHash:   false,
		Strict:   false,
	})
	if err != nil {
		t.Fatalf("remote-to-remote default compare failed: %v (ans=%+v)", err, ans)
	}
	if ans.ExitCode != 0 || ans.Verdict != string(VerdictDone) || ans.Host != "BoxA->BoxB" {
		t.Fatalf("unexpected answer: %+v", ans)
	}
	if ans.Numbers["sameFiles"] != int64(2) || ans.Numbers["differentFiles"] != int64(0) ||
		ans.Numbers["onlyInSource"] != int64(0) || ans.Numbers["onlyInTarget"] != int64(0) {
		t.Fatalf("unexpected numbers: %+v", ans.Numbers)
	}

	logData, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	sawListA, sawListB := false, false
	for _, line := range strings.Split(string(logData), "\n") {
		if !strings.Contains(line, "TOOL=list") {
			continue
		}
		if strings.Contains(line, `"limit"`) {
			t.Fatalf("remote list call must omit limit; got: %s", line)
		}
		if strings.Contains(line, "HOST=BoxA") {
			sawListA = true
		}
		if strings.Contains(line, "HOST=BoxB") {
			sawListB = true
		}
	}
	if !sawListA || !sawListB {
		t.Fatalf("expected TOOL=list on both BoxA and BoxB; log:\n%s", string(logData))
	}
}
