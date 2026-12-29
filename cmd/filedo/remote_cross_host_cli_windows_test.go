//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"filedo/statedir"
)

func TestExtractCrossHostFlags(t *testing.T) {
	filtered, opts, err := extractCrossHostFlags([]string{"copy", "--from-host", "BoxA", "--to-host=BoxB", `C:\a`, `D:\b`}, true)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !opts.HasFrom || opts.FromHost != "BoxA" || !opts.HasTo || opts.ToHost != "BoxB" || opts.HasHost {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	if strings.Join(filtered, "|") != `copy|C:\a|D:\b` {
		t.Fatalf("filtered = %v", filtered)
	}

	// After --, flags stay untouched.
	filtered, opts, err = extractCrossHostFlags([]string{"copy", "--", "--from-host", "literal"}, true)
	if err != nil || opts.HasFrom || len(filtered) != 4 {
		t.Fatalf("after --: filtered=%v opts=%+v err=%v", filtered, opts, err)
	}

	// allowHost=false leaves --host alone for `query ports`.
	filtered, opts, err = extractCrossHostFlags([]string{"query", "ports", "--free", "--host", "127.0.0.1"}, false)
	if err != nil || opts.HasHost || opts.HasFrom || opts.HasTo || len(filtered) != 5 {
		t.Fatalf("query ports: filtered=%v opts=%+v err=%v", filtered, opts, err)
	}

	// Conflicts, duplicates, empty, control char, and credential tokens fail with exit class 10.
	badCases := [][]string{
		{"copy", "--host", "BoxA", "--from-host", "BoxB", "a", "b"},
		{"copy", "--host", "BoxA", "--to-host", "BoxB", "a", "b"},
		{"copy", "--from-host", "BoxA", "--from-host", "BoxB", "a", "b"},
		{"copy", "--to-host", "BoxA", "--to-host", "BoxB", "a", "b"},
		{"copy", "--from-host", "", "a", "b"},
		{"copy", "--to-host", "   ", "a", "b"},
		{"copy", "--from-host", "bad\nname", "a", "b"},
		{"copy", "--to-host", "p:secret123", "a", "b"},
		{"copy", "--from-host"},
		{"copy", "--to-host"},
	}
	for _, args := range badCases {
		_, _, err := extractCrossHostFlags(args, true)
		if err == nil || failureExitCode(err) != 10 {
			t.Errorf("bad args %v: err=%v code=%d, want exit 10", args, err, failureExitCode(err))
		}
	}
}

func TestCrossHostCLIDispatchAndRefusals(t *testing.T) {
	// Unsupported commands refuse with exit 10 naming command and supported commands, even when local.
	for _, tc := range []struct {
		args    []string
		wantCmd string
	}{
		{[]string{"list", "--from-host", "BoxA", `D:\`}, "list"},
		{[]string{"delete", "--to-host", "BoxA", `D:\x`}, "delete"},
		{[]string{"query", "ports", "--free", "--from-host", "BoxA"}, "query ports"},
		{[]string{"list", "--from-host", "local", "--to-host", "local", `D:\`}, "list"},
		{[]string{"help", "--from-host", "BoxA"}, "help"},
	} {
		j, _, code := runRemoteCLIDispatch(t, true, tc.args...)
		if code != 10 {
			t.Errorf("%v: exit=%d, want 10 (json=%s)", tc.args, code, j)
			continue
		}
		var ans machineAnswer
		if err := json.Unmarshal([]byte(j), &ans); err != nil {
			t.Fatalf("%v: bad JSON %q: %v", tc.args, j, err)
		}
		if !strings.Contains(ans.Message, tc.wantCmd) || !strings.Contains(ans.Message, "copy, move, compare") {
			t.Errorf("%v: message=%q missing command or supported list", tc.args, ans.Message)
		}
	}

	// Conflicting --host and --from-host / --to-host fails with exit 10.
	j, _, code := runRemoteCLIDispatch(t, true, "compare", "--host", "BoxA", "--from-host", "BoxB", "a", "b")
	if code != 10 || !strings.Contains(j, "--host") {
		t.Fatalf("conflict compare: code=%d json=%s", code, j)
	}

	// Both empty/local runs local copy/move/compare untouched.
	root := t.TempDir()
	src := filepath.Join(root, "src.txt")
	dst := filepath.Join(root, "dst.txt")
	if err := os.WriteFile(src, []byte("local-only"), 0o644); err != nil {
		t.Fatal(err)
	}
	if j, _, code := runRemoteCLIDispatch(t, true, "copy", "--from-host", "local", "--to-host", "local", src, dst); code != 0 {
		t.Fatalf("local copy failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(dst); err != nil || string(b) != "local-only" {
		t.Fatalf("local copy output: b=%q err=%v", string(b), err)
	}
	if j, _, code := runRemoteCLIDispatch(t, true, "compare", "--from-host", "local", "--to-host", "local", src, dst, "--strict"); code != 0 {
		t.Fatalf("local compare failed: code=%d json=%s", code, j)
	}
}

func TestCrossHostCLITransferBatchProgressAndReadOnly(t *testing.T) {
	savedPool := remoteCLIClientFactory
	savedXfer := remoteCLIXferFactory
	savedEventMgr := globalEventManager
	savedCrossInt := crossHostProgressInterval
	savedJobInt := jobProgressInterval
	savedState := os.Getenv(statedir.EnvOverride)
	t.Cleanup(func() {
		remoteCLIClientFactory = savedPool
		remoteCLIXferFactory = savedXfer
		globalEventManager = savedEventMgr
		crossHostProgressInterval = savedCrossInt
		jobProgressInterval = savedJobInt
		if savedState == "" {
			_ = os.Unsetenv(statedir.EnvOverride)
		} else {
			_ = os.Setenv(statedir.EnvOverride, savedState)
		}
	})

	crossHostProgressInterval = 0
	jobProgressInterval = 0

	root := t.TempDir()
	localDir := filepath.Join(root, "local")
	boxADir := filepath.Join(root, "boxA")
	boxARO := filepath.Join(boxADir, "ro")
	boxBDir := filepath.Join(root, "boxB")
	boxBRO := filepath.Join(boxBDir, "ro")
	stateLocal := filepath.Join(root, "stateLocal")
	stateA := filepath.Join(root, "stateA")
	stateB := filepath.Join(root, "stateB")
	for _, d := range []string{localDir, boxADir, boxARO, boxBDir, boxBRO, stateLocal, stateA, stateB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Setenv(statedir.EnvOverride, stateLocal)

	bigSrc := filepath.Join(localDir, "big.bin")
	bigData := make([]byte, maxXferDataChunk*2+512)
	for i := range bigData {
		bigData[i] = byte(i%247 + 1)
	}
	if err := os.WriteFile(bigSrc, bigData, 0o644); err != nil {
		t.Fatal(err)
	}
	roSrc := filepath.Join(boxARO, "ro.txt")
	if err := os.WriteFile(roSrc, []byte("ro-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	m1 := filepath.Join(localDir, "m1.txt")
	if err := os.WriteFile(m1, []byte("manifest-one"), 0o644); err != nil {
		t.Fatal(err)
	}
	dst1 := filepath.Join(boxADir, "m1-dst.txt")
	manifestPath := filepath.Join(root, "map.jsonl")
	rowBytes, _ := json.Marshal(map[string]string{"src": m1, "dst": dst1})
	if err := os.WriteFile(manifestPath, append(rowBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a", ReadOnly: []string{boxARO}},
		{Name: "BoxB", SSH: "box-b", ReadOnly: []string{boxBRO}},
	}
	stateDirs := map[string]string{"boxa": stateA, "boxb": stateB}
	remoteCLIClientFactory = func() *remoteMCPPool {
		return newXTGuardPool(t, hosts, nil, nil)
	}
	remoteCLIXferFactory = func() *remoteXferClientFactory {
		return newXTXferFactory(t, stateDirs, nil)
	}

	// Copy with --events captures CLI-EVENT-STREAM progress events.
	eventsPath := filepath.Join(root, "events.jsonl")
	em, err := InitEventManager(eventsPath)
	if err != nil {
		t.Fatalf("InitEventManager: %v", err)
	}
	bigDst := filepath.Join(boxADir, "big-dst.bin")
	j, _, code := runRemoteCLIDispatch(t, true, "copy", "--from-host", "local", "--to-host", "BoxA", bigSrc, bigDst)
	em.Close()
	globalEventManager = nil
	if code != 0 {
		t.Fatalf("cross-host copy failed: code=%d json=%s", code, j)
	}
	evRaw, err := os.ReadFile(eventsPath)
	if err != nil || !strings.Contains(string(evRaw), `"kind":"progress"`) {
		t.Fatalf("expected progress events in %s; err=%v content=%s", eventsPath, err, string(evRaw))
	}

	// Copy with --map-from routes to copy_batch.
	j, _, code = runRemoteCLIDispatch(t, true, "copy", "--from-host", "local", "--to-host", "BoxA", "--map-from", manifestPath)
	if code != 0 {
		t.Fatalf("cross-host copy --map-from failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(dst1); err != nil || string(b) != "manifest-one" {
		t.Fatalf("copy --map-from dst mismatch: b=%q err=%v", string(b), err)
	}

	// Destination readOnly refusal on copy.
	j, _, code = runRemoteCLIDispatch(t, true, "copy", "--from-host", "local", "--to-host", "BoxB", m1, filepath.Join(boxBRO, "denied.txt"))
	if code != 10 || !strings.Contains(j, reasonRemoteReadOnly) {
		t.Fatalf("expected dest readOnly refusal: code=%d json=%s", code, j)
	}

	// Move source readOnly refusal.
	j, _, code = runRemoteCLIDispatch(t, true, "move", "--from-host", "BoxA", "--to-host", "BoxB", "--yes", roSrc, filepath.Join(boxBDir, "denied.txt"))
	if code != 10 || !strings.Contains(j, reasonRemoteReadOnly) {
		t.Fatalf("expected move source readOnly refusal: code=%d json=%s", code, j)
	}
	if _, err := os.Stat(roSrc); err != nil {
		t.Fatalf("readOnly move source missing: %v", err)
	}

	// Move --map-from writable BoxA -> BoxB succeeds and deletes source.
	mvDst := filepath.Join(boxBDir, "m1-moved.txt")
	mvManifest := filepath.Join(root, "mv.jsonl")
	mvBytes, _ := json.Marshal(map[string]string{"src": dst1, "dst": mvDst})
	if err := os.WriteFile(mvManifest, append(mvBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	j, _, code = runRemoteCLIDispatch(t, true, "move", "--from-host", "BoxA", "--to-host", "BoxB", "--yes", "--map-from", mvManifest)
	if code != 0 {
		t.Fatalf("cross-host move --map-from failed: code=%d json=%s", code, j)
	}
	if _, err := os.Stat(dst1); !os.IsNotExist(err) {
		t.Fatalf("expected move --map-from source deleted, err=%v", err)
	}
}

func TestCrossHostCLICompareAndSameRemote(t *testing.T) {
	savedPool := remoteCLIClientFactory
	t.Cleanup(func() { remoteCLIClientFactory = savedPool })

	root := t.TempDir()
	boxADir := filepath.Join(root, "boxA")
	boxBDir := filepath.Join(root, "boxB")
	for _, d := range []string{boxADir, boxBDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "f.txt"), []byte("match"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	logPath := filepath.Join(root, "cli-cmp.log")
	hosts := []remoteHost{{Name: "BoxA", SSH: "box-a"}, {Name: "BoxB", SSH: "box-b"}}
	remoteCLIClientFactory = func() *remoteMCPPool {
		return newCrossCompareTestPool(t, hosts, nil, logPath)
	}

	// Single-host compare via --host.
	j, _, code := runRemoteCLIDispatch(t, true, "compare", "--host", "BoxA", boxADir, boxBDir, "--strict")
	if code != 0 || !strings.Contains(j, `"host":"BoxA"`) {
		t.Fatalf("compare --host BoxA failed: code=%d json=%s", code, j)
	}

	// Same remote host via --from-host BoxA --to-host BoxA routes to single-host remote compare.
	j, _, code = runRemoteCLIDispatch(t, true, "compare", "--from-host", "BoxA", "--to-host", "BoxA", boxADir, boxBDir, "--by-hash", "--strict")
	if code != 0 || !strings.Contains(j, `"host":"BoxA"`) {
		t.Fatalf("compare same remote host failed: code=%d json=%s", code, j)
	}

	// Cross-host compare BoxA -> BoxB.
	j, _, code = runRemoteCLIDispatch(t, true, "compare", "--from-host", "BoxA", "--to-host", "BoxB", boxADir, boxBDir, "--by-hash", "--strict")
	if code != 0 || !strings.Contains(j, `"host":"BoxA->BoxB"`) {
		t.Fatalf("compare BoxA->BoxB failed: code=%d json=%s", code, j)
	}
}
