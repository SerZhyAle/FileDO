//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"filedo/statedir"
	"filedo/supervise"
)

func testMCPBgTools(t *testing.T) map[string]mcpTool {
	t.Helper()
	list, err := mcpToolList()
	if err != nil {
		t.Fatalf("mcpToolList: %v", err)
	}
	byName := make(map[string]mcpTool, len(list))
	for _, tool := range list {
		byName[tool.name] = tool
	}
	return byName
}

func testMCPBgArgs(t *testing.T, m map[string]interface{}) map[string]json.RawMessage {
	t.Helper()
	out := make(map[string]json.RawMessage, len(m))
	for k, v := range m {
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("marshal arg %s: %v", k, err)
		}
		out[k] = b
	}
	return out
}

func testMCPBgDecodeAnswer(t *testing.T, res map[string]interface{}) machineAnswer {
	t.Helper()
	if res == nil {
		t.Fatal("expected refusal result, got nil")
	}
	if isErr, _ := res["isError"].(bool); !isErr {
		t.Fatalf("expected isError=true, got %v", res)
	}
	raw, ok := res["structuredContent"].(json.RawMessage)
	if !ok {
		t.Fatalf("expected structuredContent json.RawMessage, got %T (%v)", res["structuredContent"], res)
	}
	var ans machineAnswer
	if err := json.Unmarshal(raw, &ans); err != nil {
		t.Fatalf("unmarshal answer: %v (raw=%s)", err, raw)
	}
	return ans
}

func assertNoSuperviseRecords(t *testing.T, runsDir string) {
	t.Helper()
	entries, err := os.ReadDir(runsDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", runsDir, err)
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			t.Fatalf("unexpected run record allocated in %s: %s", runsDir, e.Name())
		}
	}
}

func TestMCPBackgroundAllowListAndStrip(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	runsDir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}

	wantAllowed := []string{
		"copy", "move", "copy_batch", "move_batch",
		"delete", "compare", "checksum", "sizes", "find_text",
	}
	if !slices.Equal(mcpBackgroundTools, wantAllowed) {
		t.Fatalf("mcpBackgroundTools=%v, want %v", mcpBackgroundTools, wantAllowed)
	}
	for _, name := range wantAllowed {
		if !isMCPBackgroundTool(name) {
			t.Errorf("expected %q to be allowed", name)
		}
	}

	tools := testMCPBgTools(t)
	s := &mcpServer{stopDir: t.TempDir()}

	disallowed := []string{
		"write_text", "replace_text", "list", "read_text", "read_archive",
		"undo", "wait", "file_info", "processes", "past", "exists",
		"android_log", "android_packages", "power", "devices",
	}
	for _, name := range disallowed {
		if isMCPBackgroundTool(name) {
			t.Errorf("expected %q to be disallowed", name)
		}
		tool, ok := tools[name]
		if !ok {
			t.Fatalf("missing tool %q in mcpToolList", name)
		}
		plan, res, perr := s.preflightBackground(context.Background(), tool, testMCPBgArgs(t, map[string]interface{}{
			"background": true,
		}))
		if perr != nil || plan != nil {
			t.Fatalf("%s: expected refusal, got plan=%v err=%v", name, plan, perr)
		}
		ans := testMCPBgDecodeAnswer(t, res)
		if ans.Status != "refused" || ans.ExitCode != 10 || ans.Reason != reasonBadArgument {
			t.Fatalf("%s: got status=%q code=%d reason=%q msg=%q", name, ans.Status, ans.ExitCode, ans.Reason, ans.Message)
		}
	}

	// extractMCPBackground handles absent, null, bool, and rejects invalid values.
	if bg, stripped, err := extractMCPBackground(testMCPBgArgs(t, map[string]interface{}{"path": "a"})); err != nil || bg || len(stripped) != 1 {
		t.Fatalf("absent: bg=%v stripped=%v err=%v", bg, stripped, err)
	}
	if bg, stripped, err := extractMCPBackground(testMCPBgArgs(t, map[string]interface{}{"path": "a", "background": nil})); err != nil || bg || len(stripped) != 1 {
		t.Fatalf("null: bg=%v stripped=%v err=%v", bg, stripped, err)
	}
	if bg, stripped, err := extractMCPBackground(testMCPBgArgs(t, map[string]interface{}{"path": "a", "background": true})); err != nil || !bg || stripped["background"] != nil {
		t.Fatalf("true: bg=%v stripped=%v err=%v", bg, stripped, err)
	}
	if bg, stripped, err := extractMCPBackground(testMCPBgArgs(t, map[string]interface{}{"path": "a", "background": false})); err != nil || bg || stripped["background"] != nil {
		t.Fatalf("false: bg=%v stripped=%v err=%v", bg, stripped, err)
	}
	if _, _, err := extractMCPBackground(testMCPBgArgs(t, map[string]interface{}{"background": "yes"})); !errors.Is(err, errMcpUnknownArgument) {
		t.Fatalf("bad type: got err=%v, want errMcpUnknownArgument", err)
	}

	for _, action := range []string{"claim", "release", "renew", "sweep"} {
		plan, res, perr := s.preflightBackground(context.Background(), tools["devices"], testMCPBgArgs(t, map[string]interface{}{
			"action":     action,
			"background": true,
		}))
		if perr != nil || plan != nil {
			t.Fatalf("devices %s: expected refusal, got plan=%v err=%v", action, plan, perr)
		}
		ans := testMCPBgDecodeAnswer(t, res)
		if ans.Status != "refused" || ans.ExitCode != 10 || ans.Reason != reasonBadArgument {
			t.Fatalf("devices %s: got status=%q code=%d reason=%q msg=%q", action, ans.Status, ans.ExitCode, ans.Reason, ans.Message)
		}
	}

	assertNoSuperviseRecords(t, runsDir)
}

func TestMCPBackgroundLocalRefusalsNoRunID(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	t.Setenv("FILEDO_AUTO_CONFIRM", "1") // Must NOT bypass explicit yes in background MCP preflight.
	runsDir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}

	work := t.TempDir()
	srcFile := filepath.Join(work, "src.txt")
	dstDir := filepath.Join(work, "dst")
	if err := os.WriteFile(srcFile, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(work, "does-not-exist.txt")
	winDir := os.Getenv("SystemRoot")
	if winDir == "" {
		winDir = `C:\Windows`
	}
	protectedDst := filepath.Join(winDir, "filedo-bg-preflight-test.txt")

	tools := testMCPBgTools(t)
	s := &mcpServer{stopDir: t.TempDir()}

	expectRefusal := func(name, toolName string, args map[string]interface{}, wantCode int, wantReason string) {
		t.Helper()
		plan, res, perr := s.preflightBackground(context.Background(), tools[toolName], testMCPBgArgs(t, args))
		if perr != nil || plan != nil {
			t.Fatalf("%s: expected refusal, got plan=%v err=%v", name, plan, perr)
		}
		ans := testMCPBgDecodeAnswer(t, res)
		if ans.ExitCode != wantCode {
			t.Fatalf("%s: exitCode=%d, want %d (reason=%q msg=%q)", name, ans.ExitCode, wantCode, ans.Reason, ans.Message)
		}
		if wantReason != "" && ans.Reason != wantReason {
			t.Fatalf("%s: reason=%q, want %q (msg=%q)", name, ans.Reason, wantReason, ans.Message)
		}
	}

	// Bad argument / drive / raw device rules.
	expectRefusal("copy_no_dest", "copy", map[string]interface{}{"sources": []string{srcFile}, "background": true}, 10, "")
	expectRefusal("find_text_no_pattern", "find_text", map[string]interface{}{"paths": []string{work}, "background": true}, 10, "")
	expectRefusal("sizes_drive_root", "sizes", map[string]interface{}{"path": `C:\`, "background": true}, 10, "")
	expectRefusal("find_text_drive_root", "find_text", map[string]interface{}{"paths": []string{`C:\`}, "pattern": "x", "background": true}, 10, "")
	expectRefusal("copy_raw_device", "copy", map[string]interface{}{"sources": []string{`\\.\PhysicalDrive0`}, "destination": dstDir, "background": true}, 10, "")
	expectRefusal("copy_batch_trailing_sep", "copy_batch", map[string]interface{}{
		"items":      []map[string]string{{"src": srcFile, "dst": dstDir + `\`}},
		"background": true,
	}, 10, "")
	expectRefusal("copy_batch_wildcard", "copy_batch", map[string]interface{}{
		"items":      []map[string]string{{"src": filepath.Join(work, "*.txt"), "dst": filepath.Join(dstDir, "a.txt")}},
		"background": true,
	}, 10, "")

	// Confirmation refusals (even with FILEDO_AUTO_CONFIRM=1).
	for _, tc := range []struct {
		name string
		tool string
		args map[string]interface{}
	}{
		{"move_no_yes", "move", map[string]interface{}{"sources": []string{srcFile}, "destination": dstDir, "background": true}},
		{"move_batch_no_yes", "move_batch", map[string]interface{}{"items": []map[string]string{{"src": srcFile, "dst": filepath.Join(dstDir, "m.txt")}}, "background": true}},
		{"delete_no_yes", "delete", map[string]interface{}{"paths": []string{srcFile}, "background": true}},
	} {
		plan, res, perr := s.preflightBackground(context.Background(), tools[tc.tool], testMCPBgArgs(t, tc.args))
		if perr != nil || plan != nil {
			t.Fatalf("%s: expected confirmation refusal, got plan=%v err=%v", tc.name, plan, perr)
		}
		ans := testMCPBgDecodeAnswer(t, res)
		if ans.Status != "refused" || ans.ExitCode != 10 || ans.Reason != reasonNeedsConfirmation {
			t.Fatalf("%s: got status=%q code=%d reason=%q msg=%q", tc.name, ans.Status, ans.ExitCode, ans.Reason, ans.Message)
		}
		if ans.Next == nil || ans.Next.AllowOption != "--yes" {
			t.Fatalf("%s: expected next.allowOption=--yes, got %+v", tc.name, ans.Next)
		}
	}

	// dry-run: true satisfies confirmation check.
	if plan, res, perr := s.preflightBackground(context.Background(), tools["delete"], testMCPBgArgs(t, map[string]interface{}{
		"paths": []string{srcFile}, "dry-run": true, "background": true,
	})); perr != nil || res != nil || plan == nil {
		t.Fatalf("delete dry-run should pass: plan=%v res=%v err=%v", plan, res, perr)
	}

	// Missing source refusals (exit 11).
	expectRefusal("copy_missing", "copy", map[string]interface{}{"sources": []string{missing}, "destination": dstDir}, 11, "")
	expectRefusal("move_missing", "move", map[string]interface{}{"sources": []string{missing}, "destination": dstDir, "yes": true}, 11, "")
	expectRefusal("compare_missing_src", "compare", map[string]interface{}{"source": missing, "destination": dstDir}, 11, "")
	expectRefusal("compare_missing_dst", "compare", map[string]interface{}{"source": work, "destination": missing}, 11, "")
	expectRefusal("checksum_missing_one", "checksum", map[string]interface{}{"path": missing}, 11, "")
	expectRefusal("checksum_missing_many", "checksum", map[string]interface{}{"paths": []string{srcFile, missing}}, 11, "")
	expectRefusal("sizes_missing", "sizes", map[string]interface{}{"path": missing}, 11, "")
	expectRefusal("find_text_missing", "find_text", map[string]interface{}{"paths": []string{missing}, "pattern": "x"}, 11, "")
	expectRefusal("delete_missing", "delete", map[string]interface{}{"paths": []string{missing}, "yes": true}, 11, "")
	expectRefusal("copy_batch_missing", "copy_batch", map[string]interface{}{
		"items": []map[string]string{
			{"src": srcFile, "dst": filepath.Join(dstDir, "ok.txt")},
			{"src": missing, "dst": filepath.Join(dstDir, "miss.txt")},
		},
	}, 11, "")
	expectRefusal("move_batch_missing", "move_batch", map[string]interface{}{
		"items": []map[string]string{{"src": missing, "dst": filepath.Join(dstDir, "miss.txt")}},
		"yes":   true,
	}, 11, "")

	// delete with allow-missing: true passes missing target check.
	if plan, res, perr := s.preflightBackground(context.Background(), tools["delete"], testMCPBgArgs(t, map[string]interface{}{
		"paths": []string{missing}, "allow-missing": true, "yes": true,
	})); perr != nil || res != nil || plan == nil {
		t.Fatalf("delete allow-missing should pass: plan=%v res=%v err=%v", plan, res, perr)
	}

	// Protected path refusals (exit 12, protected-target), never bypassed by yes or allow-missing.
	expectRefusal("delete_protected_src", "delete", map[string]interface{}{"paths": []string{winDir}, "yes": true, "allow-missing": true}, 12, reasonProtectedTarget)
	expectRefusal("move_protected_src", "move", map[string]interface{}{"sources": []string{winDir}, "destination": dstDir, "yes": true}, 12, reasonProtectedTarget)
	expectRefusal("move_batch_protected_src", "move_batch", map[string]interface{}{
		"items": []map[string]string{{"src": winDir, "dst": filepath.Join(dstDir, "w")}},
		"yes":   true,
	}, 12, reasonProtectedTarget)
	expectRefusal("copy_protected_dst", "copy", map[string]interface{}{"sources": []string{srcFile}, "destination": winDir}, 12, reasonProtectedTarget)
	expectRefusal("move_protected_dst", "move", map[string]interface{}{"sources": []string{srcFile}, "destination": winDir, "yes": true}, 12, reasonProtectedTarget)
	expectRefusal("copy_batch_protected_dst", "copy_batch", map[string]interface{}{
		"items": []map[string]string{{"src": srcFile, "dst": protectedDst}},
	}, 12, reasonProtectedTarget)
	expectRefusal("move_batch_protected_dst", "move_batch", map[string]interface{}{
		"items": []map[string]string{{"src": srcFile, "dst": protectedDst}},
		"yes":   true,
	}, 12, reasonProtectedTarget)

	// find_text regex validation.
	expectRefusal("find_text_bad_regex", "find_text", map[string]interface{}{
		"paths": []string{srcFile}, "pattern": "[unclosed", "regex": true,
	}, 10, "")
	if plan, res, perr := s.preflightBackground(context.Background(), tools["find_text"], testMCPBgArgs(t, map[string]interface{}{
		"paths": []string{srcFile}, "pattern": "[unclosed", "regex": false,
	})); perr != nil || res != nil || plan == nil {
		t.Fatalf("find_text literal bracket should pass: plan=%v res=%v err=%v", plan, res, perr)
	}

	assertNoSuperviseRecords(t, runsDir)
}

func TestMCPBackgroundLocalArgsAndDurableInputs(t *testing.T) {
	t.Setenv(statedir.EnvOverride, t.TempDir())
	runsDir := t.TempDir()
	stopDir := t.TempDir()

	work := t.TempDir()
	f1 := filepath.Join(work, "one.txt")
	f2 := filepath.Join(work, "two.txt")
	dstDir := filepath.Join(work, "dst")
	for _, f := range []string{f1, f2} {
		if err := os.WriteFile(f, []byte("data"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dstDir, 0o700); err != nil {
		t.Fatal(err)
	}

	tools := testMCPBgTools(t)
	s := &mcpServer{stopDir: stopDir, noHistory: true}

	// Verify copy_batch writes durable pairs.jsonl and leaves stopDir clean.
	plan, res, err := s.preflightBackground(context.Background(), tools["copy_batch"], testMCPBgArgs(t, map[string]interface{}{
		"items": []map[string]string{
			{"src": f1, "dst": filepath.Join(dstDir, "o1.txt")},
			{"src": f2, "dst": filepath.Join(dstDir, "o2.txt")},
		},
		"background": true,
	}))
	if err != nil || res != nil || plan == nil {
		t.Fatalf("copy_batch preflight failed: plan=%v res=%v err=%v", plan, res, err)
	}
	cfg, inputPaths, serr := plan.setup(`C:\fake\filedo.exe`)(7, runsDir)
	if serr != nil {
		t.Fatalf("setup: %v", serr)
	}
	wantPairs := filepath.Join(runsDir, "7.input.pairs.jsonl")
	wantStop := filepath.Join(runsDir, "7.child.stop")
	if !slices.Equal(inputPaths, []string{wantPairs}) {
		t.Fatalf("inputPaths=%v, want [%s]", inputPaths, wantPairs)
	}
	if cfg.StopFilePath != wantStop || cfg.LogPath != filepath.Join(runsDir, "7.log") || cfg.ErrLogPath != filepath.Join(runsDir, "7.err.log") {
		t.Fatalf("unexpected cfg paths: %+v", cfg)
	}
	wantPrefix := []string{"--json", "--no-history", "--stop-file=" + wantStop}
	if !slices.Equal(cfg.Args[:3], wantPrefix) {
		t.Fatalf("args prefix=%v, want %v", cfg.Args[:3], wantPrefix)
	}
	if !slices.Contains(cfg.Args, "--map-from="+wantPairs) {
		t.Fatalf("args missing durable --map-from: %v", cfg.Args)
	}
	if !slices.Contains(cfg.Args, "--permanent") {
		t.Fatalf("args missing --permanent: %v", cfg.Args)
	}
	for _, a := range cfg.Args {
		if a == "--background" || a == "-background" {
			t.Fatalf("MCP background leaked as CLI %s: %v", a, cfg.Args)
		}
	}
	data, err := os.ReadFile(wantPairs)
	if err != nil {
		t.Fatalf("read durable pairs: %v", err)
	}
	rows, err := parseMapManifest(data)
	if err != nil || len(rows) != 2 {
		t.Fatalf("parseMapManifest: rows=%v err=%v", rows, err)
	}

	// Verify checksum with paths writes durable items.txt and includes nohist.
	cplan, cres, cerr := s.preflightBackground(context.Background(), tools["checksum"], testMCPBgArgs(t, map[string]interface{}{
		"paths":      []string{f1, f2},
		"background": true,
	}))
	if cerr != nil || cres != nil || cplan == nil {
		t.Fatalf("checksum preflight failed: plan=%v res=%v err=%v", cplan, cres, cerr)
	}
	ccfg, cinputs, cserr := cplan.setup(`C:\fake\filedo.exe`)(8, runsDir)
	if cserr != nil {
		t.Fatalf("checksum setup: %v", cserr)
	}
	wantItems := filepath.Join(runsDir, "8.input.items.txt")
	if !slices.Equal(cinputs, []string{wantItems}) {
		t.Fatalf("checksum inputPaths=%v, want [%s]", cinputs, wantItems)
	}
	if !slices.Contains(ccfg.Args, "--items-from="+wantItems) || !slices.Contains(ccfg.Args, "nohist") {
		t.Fatalf("checksum args=%v", ccfg.Args)
	}
	itemsData, err := os.ReadFile(wantItems)
	if err != nil || !strings.Contains(string(itemsData), f1) || !strings.Contains(string(itemsData), f2) {
		t.Fatalf("durable items.txt unexpected: %q err=%v", itemsData, err)
	}

	// Staged stopDir must have no leftover temp files.
	if leftover, _ := os.ReadDir(stopDir); len(leftover) != 0 {
		t.Fatalf("stopDir has leftover staged files: %v", leftover)
	}
}

func TestMCPBackgroundRemoteAndCrossHostPreflight(t *testing.T) {
	writePoolHosts(t, `{"hosts":[
		{"name":"BoxA","ssh":"box-a","readOnly":["D:\\Safe"]},
		{"name":"BoxB","ssh":"box-b"},
		{"name":"Pixel8","kind":"android","serial":"SER123"}
	]}`)
	runsDir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}
	trueVal := true
	existsJSON, _ := json.Marshal(map[string]remoteExistsEntry{
		`d:\safe`:       {Exists: &trueVal, Kind: "dir", Final: `D:\Safe`},
		`d:\safe\a.txt`: {Exists: &trueVal, Kind: "file", Final: `D:\Safe\a.txt`},
		`d:\work`:       {Exists: &trueVal, Kind: "dir", Final: `D:\Work`},
		`d:\work\a.txt`: {Exists: &trueVal, Kind: "file", Final: `D:\Work\a.txt`},
	})
	logA := filepath.Join(t.TempDir(), "boxa.log")
	logB := filepath.Join(t.TempDir(), "boxb.log")
	s, _ := newTestInProcMcpServer(t, func() *remoteMCPPool {
		return newRemoteMCPPool(remoteMCPPoolOptions{
			Launch: func(_ context.Context, host remoteHost) (*remoteMCPProcess, error) {
				lp := logA
				if host.Name == "BoxB" {
					lp = logB
				}
				return startMcpRemoteWriteHelper(
					"FILEDO_TEST_MCP_REMOTE_WRITE_MODE=serve",
					"FILEDO_TEST_MCP_REMOTE_LOG="+lp,
					"FILEDO_TEST_MCP_EXISTS_MAP="+string(existsJSON),
				)
			},
		})
	})

	tools := testMCPBgTools(t)

	// Unsupported Android tool (compare) refused immediately.
	plan, res, perr := s.preflightBackground(context.Background(), tools["compare"], testMCPBgArgs(t, map[string]interface{}{
		"source":      "/sdcard/a",
		"destination": "/sdcard/b",
		"host":        "Pixel8",
		"background":  true,
	}))
	if perr != nil || plan != nil {
		t.Fatalf("android compare should refuse: plan=%v err=%v", plan, perr)
	}
	ans := testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonBadArgument {
		t.Fatalf("android compare refusal: code=%d reason=%q msg=%q", ans.ExitCode, ans.Reason, ans.Message)
	}

	// Supported Android copy preserves trailing '/' for destination and emits --host=Pixel8.
	aplan, ares, aerr := s.preflightBackground(context.Background(), tools["copy"], testMCPBgArgs(t, map[string]interface{}{
		"sources":     []string{"/sdcard/a.txt"},
		"destination": "/sdcard/Download",
		"host":        "Pixel8",
		"background":  true,
	}))
	if aerr != nil || ares != nil || aplan == nil {
		t.Fatalf("android copy should pass: plan=%v res=%v err=%v", aplan, ares, aerr)
	}
	aargs, _, _, err := aplan.buildArgs(3, runsDir)
	if err != nil {
		t.Fatalf("android buildArgs: %v", err)
	}
	if !slices.Contains(aargs, "--host=Pixel8") || !slices.Contains(aargs, "/sdcard/Download/") {
		t.Fatalf("android args=%v", aargs)
	}

	// SSH readOnly guard refuses mutating op into BoxA readOnly folder.
	plan, res, perr = s.preflightBackground(context.Background(), tools["copy"], testMCPBgArgs(t, map[string]interface{}{
		"sources":     []string{`D:\Work\a.txt`},
		"destination": `D:\Safe`,
		"host":        "BoxA",
		"background":  true,
	}))
	if perr != nil || plan != nil {
		t.Fatalf("BoxA readOnly copy should refuse: plan=%v err=%v", plan, perr)
	}
	ans = testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonRemoteReadOnly {
		t.Fatalf("BoxA readOnly refusal: code=%d reason=%q msg=%q", ans.ExitCode, ans.Reason, ans.Message)
	}

	// SSH remote confirmation refusal carries host name.
	plan, res, perr = s.preflightBackground(context.Background(), tools["delete"], testMCPBgArgs(t, map[string]interface{}{
		"paths":      []string{`D:\Work\a.txt`},
		"host":       "BoxB",
		"background": true,
	}))
	if perr != nil || plan != nil {
		t.Fatalf("BoxB delete without yes should refuse: plan=%v err=%v", plan, perr)
	}
	ans = testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonNeedsConfirmation || ans.Host != "BoxB" {
		t.Fatalf("BoxB delete refusal: host=%q code=%d reason=%q", ans.Host, ans.ExitCode, ans.Reason)
	}

	// SSH remote checksum with multiple paths uses positional paths (not --items-from).
	hplan, hres, herr := s.preflightBackground(context.Background(), tools["checksum"], testMCPBgArgs(t, map[string]interface{}{
		"paths":      []string{`D:\Work\a.txt`, `D:\Safe\a.txt`},
		"host":       "BoxA",
		"background": true,
	}))
	if herr != nil || hres != nil || hplan == nil {
		t.Fatalf("BoxA checksum should pass: plan=%v res=%v err=%v", hplan, hres, herr)
	}
	hargs, _, hinputs, err := hplan.buildArgs(4, runsDir)
	if err != nil {
		t.Fatalf("BoxA checksum buildArgs: %v", err)
	}
	if len(hinputs) != 0 || !slices.Contains(hargs, "--host=BoxA") || !slices.Contains(hargs, `D:\Safe\a.txt`) {
		t.Fatalf("BoxA checksum args=%v inputs=%v", hargs, hinputs)
	}

	// Cross-host move FROM readOnly BoxA refuses immediately.
	plan, res, perr = s.preflightBackground(context.Background(), tools["move"], testMCPBgArgs(t, map[string]interface{}{
		"sources":     []string{`D:\Safe\a.txt`},
		"destination": `D:\Out`,
		"from-host":   "BoxA",
		"to-host":     "BoxB",
		"yes":         true,
		"background":  true,
	}))
	if perr != nil || plan != nil {
		t.Fatalf("cross-host move from readOnly should refuse: plan=%v err=%v", plan, perr)
	}
	ans = testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonRemoteReadOnly {
		t.Fatalf("cross-host move readOnly refusal: code=%d reason=%q msg=%q", ans.ExitCode, ans.Reason, ans.Message)
	}

	// Cross-host move without yes refuses with needs-confirmation.
	plan, res, perr = s.preflightBackground(context.Background(), tools["move"], testMCPBgArgs(t, map[string]interface{}{
		"sources":     []string{`D:\Work\a.txt`},
		"destination": `D:\Out`,
		"from-host":   "BoxB",
		"to-host":     "BoxA",
		"background":  true,
	}))
	if perr != nil || plan != nil {
		t.Fatalf("cross-host move without yes should refuse: plan=%v err=%v", plan, perr)
	}
	ans = testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonNeedsConfirmation {
		t.Fatalf("cross-host move confirmation refusal: code=%d reason=%q msg=%q", ans.ExitCode, ans.Reason, ans.Message)
	}

	// Cross-host copy passes and emits --from-host / --to-host and trailing backslash for destination.
	xplan, xres, xerr := s.preflightBackground(context.Background(), tools["copy"], testMCPBgArgs(t, map[string]interface{}{
		"sources":     []string{`D:\Work\a.txt`},
		"destination": `D:\Out`,
		"from-host":   "BoxA",
		"to-host":     "BoxB",
		"background":  true,
	}))
	if xerr != nil || xres != nil || xplan == nil {
		t.Fatalf("cross-host copy should pass: plan=%v res=%v err=%v", xplan, xres, xerr)
	}
	xargs, _, _, err := xplan.buildArgs(5, runsDir)
	if err != nil {
		t.Fatalf("cross-host buildArgs: %v", err)
	}
	if !slices.Contains(xargs, "--from-host=BoxA") || !slices.Contains(xargs, "--to-host=BoxB") || !slices.Contains(xargs, `D:\Out\`) {
		t.Fatalf("cross-host args=%v", xargs)
	}

	// Cross-host Android endpoint refused immediately.
	plan, res, perr = s.preflightBackground(context.Background(), tools["compare"], testMCPBgArgs(t, map[string]interface{}{
		"source":      "/sdcard/a",
		"destination": `D:\Work\a.txt`,
		"from-host":   "Pixel8",
		"to-host":     "BoxB",
		"background":  true,
	}))
	if perr != nil || plan != nil {
		t.Fatalf("cross-host android compare should refuse: plan=%v err=%v", plan, perr)
	}
	ans = testMCPBgDecodeAnswer(t, res)
	if ans.ExitCode != 10 || ans.Reason != reasonBadArgument {
		t.Fatalf("cross-host android compare refusal: code=%d reason=%q msg=%q", ans.ExitCode, ans.Reason, ans.Message)
	}

	assertNoSuperviseRecords(t, runsDir)
}
