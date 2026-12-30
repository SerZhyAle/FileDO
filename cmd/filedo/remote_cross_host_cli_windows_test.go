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

	// Cross-host compare BoxA -> BoxB with default flags (no --by-hash, --strict, or --limit).
	if err := os.Truncate(logPath, 0); err != nil {
		t.Fatal(err)
	}
	j, _, code = runRemoteCLIDispatch(t, true, "compare", boxADir, boxBDir, "--from-host", "BoxA", "--to-host", "BoxB")
	if code != 0 {
		t.Fatalf("default compare BoxA->BoxB failed: code=%d json=%s", code, j)
	}
	var ans machineAnswer
	if err := json.Unmarshal([]byte(j), &ans); err != nil {
		t.Fatalf("default compare BoxA->BoxB bad JSON %q: %v", j, err)
	}
	if ans.Verdict != string(VerdictDone) || ans.Host != "BoxA->BoxB" {
		t.Fatalf("default compare BoxA->BoxB unexpected answer: %+v", ans)
	}
	if same, ok := ans.Numbers["sameFiles"].(float64); !ok || same != 1 {
		t.Fatalf("default compare BoxA->BoxB sameFiles=%v (want 1); json=%s", ans.Numbers["sameFiles"], j)
	}
	logRaw, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	sawListA, sawListB := false, false
	for _, line := range strings.Split(string(logRaw), "\n") {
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
		t.Fatalf("expected TOOL=list for both BoxA and BoxB; log:\n%s", string(logRaw))
	}
}

func TestCrossHostCLICopyIntoAndTo(t *testing.T) {
	savedPool := remoteCLIClientFactory
	savedXfer := remoteCLIXferFactory
	savedCrossInt := crossHostProgressInterval
	savedJobInt := jobProgressInterval
	savedState := os.Getenv(statedir.EnvOverride)
	t.Cleanup(func() {
		remoteCLIClientFactory = savedPool
		remoteCLIXferFactory = savedXfer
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
	boxBDir := filepath.Join(root, "boxB")
	stateLocal := filepath.Join(root, "stateLocal")
	stateA := filepath.Join(root, "stateA")
	stateB := filepath.Join(root, "stateB")
	for _, d := range []string{localDir, boxADir, boxBDir, stateLocal, stateA, stateB} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.Setenv(statedir.EnvOverride, stateLocal)

	remoteFile := filepath.Join(boxADir, "from-a.txt")
	if err := os.WriteFile(remoteFile, []byte("from-boxA"), 0o644); err != nil {
		t.Fatal(err)
	}
	localFile := filepath.Join(localDir, "from-local.txt")
	if err := os.WriteFile(localFile, []byte("from-local"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingFile := filepath.Join(localDir, "existing.txt")
	if err := os.WriteFile(existingFile, []byte("already-here"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingRemoteFile := filepath.Join(boxADir, "existing-remote.txt")
	if err := os.WriteFile(existingRemoteFile, []byte("remote-file"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingFolder := filepath.Join(localDir, "existing-dir")
	if err := os.MkdirAll(existingFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestPath := filepath.Join(root, "map.jsonl")
	rowBytes, _ := json.Marshal(map[string]string{"src": localFile, "dst": filepath.Join(boxADir, "mapped.txt")})
	if err := os.WriteFile(manifestPath, append(rowBytes, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}

	hosts := []remoteHost{
		{Name: "BoxA", SSH: "box-a"},
		{Name: "BoxB", SSH: "box-b"},
	}
	stateDirs := map[string]string{"boxa": stateA, "boxb": stateB}
	remoteCLIClientFactory = func() *remoteMCPPool {
		return newXTGuardPool(t, hosts, nil, nil)
	}
	remoteCLIXferFactory = func() *remoteXferClientFactory {
		return newXTXferFactory(t, stateDirs, nil)
	}

	// Direction 1: --from-host BoxA -> local.
	localIntoDir := filepath.Join(localDir, "new-into-dir")
	j, _, code := runRemoteCLIDispatch(t, true, "copy", remoteFile, localIntoDir, "--from-host", "BoxA", "--into", "--dry-run")
	if code != 0 {
		t.Fatalf("from-host --into --dry-run failed: code=%d json=%s", code, j)
	}
	if _, err := os.Stat(localIntoDir); !os.IsNotExist(err) {
		t.Fatalf("--dry-run must not create %s, err=%v", localIntoDir, err)
	}
	if !strings.Contains(j, `"dst":"`+strings.ReplaceAll(filepath.Join(localIntoDir, "from-a.txt"), `\`, `\\`)+`"`) {
		t.Fatalf("from-host --into --dry-run unexpected dst in %s", j)
	}

	j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, localIntoDir, "--from-host", "BoxA", "--into")
	if code != 0 {
		t.Fatalf("from-host --into failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(filepath.Join(localIntoDir, "from-a.txt")); err != nil || string(b) != "from-boxA" {
		t.Fatalf("from-host --into output: b=%q err=%v", string(b), err)
	}

	localIntoDir2 := filepath.Join(localDir, "new-into-inline")
	j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, "--from-host", "BoxA", "--into="+localIntoDir2)
	if code != 0 {
		t.Fatalf("from-host --into=<dir> failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(filepath.Join(localIntoDir2, "from-a.txt")); err != nil || string(b) != "from-boxA" {
		t.Fatalf("from-host --into=<dir> output: b=%q err=%v", string(b), err)
	}

	localExact := filepath.Join(localDir, "exact-a.txt")
	j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, localExact, "--from-host", "BoxA", "--to", "--dry-run")
	if code != 0 {
		t.Fatalf("from-host --to --dry-run failed: code=%d json=%s", code, j)
	}
	if _, err := os.Stat(localExact); !os.IsNotExist(err) {
		t.Fatalf("--dry-run must not create %s", localExact)
	}
	j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, localExact, "--from-host", "BoxA", "--to")
	if code != 0 {
		t.Fatalf("from-host --to failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(localExact); err != nil || string(b) != "from-boxA" {
		t.Fatalf("from-host --to output: b=%q err=%v", string(b), err)
	}

	localExact2 := filepath.Join(localDir, "exact-b.txt")
	j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, "--from-host", "BoxA", "--to", localExact2)
	if code != 0 {
		t.Fatalf("from-host --to <path> failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(localExact2); err != nil || string(b) != "from-boxA" {
		t.Fatalf("from-host --to <path> output: b=%q err=%v", string(b), err)
	}

	localExact3 := filepath.Join(localDir, "exact-c.txt")
	j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, "--from-host", "BoxA", "--to="+localExact3)
	if code != 0 {
		t.Fatalf("from-host --to=<path> failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(localExact3); err != nil || string(b) != "from-boxA" {
		t.Fatalf("from-host --to=<path> output: b=%q err=%v", string(b), err)
	}

	// Direction 2: local -> --to-host BoxA.
	remoteIntoDir := filepath.Join(boxADir, "remote-into")
	j, _, code = runRemoteCLIDispatch(t, true, "copy", localFile, remoteIntoDir, "--to-host", "BoxA", "--into", "--dry-run")
	if code != 0 {
		t.Fatalf("to-host --into --dry-run failed: code=%d json=%s", code, j)
	}
	if _, err := os.Stat(remoteIntoDir); !os.IsNotExist(err) {
		t.Fatalf("--dry-run must not create %s", remoteIntoDir)
	}
	j, _, code = runRemoteCLIDispatch(t, true, "copy", localFile, remoteIntoDir, "--to-host", "BoxA", "--into")
	if code != 0 {
		t.Fatalf("to-host --into failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(filepath.Join(remoteIntoDir, "from-local.txt")); err != nil || string(b) != "from-local" {
		t.Fatalf("to-host --into output: b=%q err=%v", string(b), err)
	}

	remoteExact := filepath.Join(boxADir, "remote-exact.txt")
	j, _, code = runRemoteCLIDispatch(t, true, "copy", localFile, remoteExact, "--to-host", "BoxA", "--to", "--dry-run")
	if code != 0 {
		t.Fatalf("to-host --to --dry-run failed: code=%d json=%s", code, j)
	}
	j, _, code = runRemoteCLIDispatch(t, true, "copy", localFile, remoteExact, "--to-host", "BoxA", "--to")
	if code != 0 {
		t.Fatalf("to-host --to failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(remoteExact); err != nil || string(b) != "from-local" {
		t.Fatalf("to-host --to output: b=%q err=%v", string(b), err)
	}

	// Cross-remote: --from-host BoxA --to-host BoxB.
	bIntoDir := filepath.Join(boxBDir, "b-into")
	if j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, bIntoDir, "--from-host", "BoxA", "--to-host", "BoxB", "--into"); code != 0 {
		t.Fatalf("BoxA->BoxB --into failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(filepath.Join(bIntoDir, "from-a.txt")); err != nil || string(b) != "from-boxA" {
		t.Fatalf("BoxA->BoxB --into output: b=%q err=%v", string(b), err)
	}
	bExact := filepath.Join(boxBDir, "b-exact.txt")
	if j, _, code = runRemoteCLIDispatch(t, true, "copy", remoteFile, bExact, "--from-host", "BoxA", "--to-host", "BoxB", "--to"); code != 0 {
		t.Fatalf("BoxA->BoxB --to failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(bExact); err != nil || string(b) != "from-boxA" {
		t.Fatalf("BoxA->BoxB --to output: b=%q err=%v", string(b), err)
	}

	// Local-to-local: --from-host local --to-host local routes to local copy.
	lIntoDir := filepath.Join(localDir, "local-into")
	if j, _, code = runRemoteCLIDispatch(t, true, "copy", localFile, lIntoDir, "--from-host", "local", "--to-host", "local", "--into"); code != 0 {
		t.Fatalf("local->local --into failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(filepath.Join(lIntoDir, "from-local.txt")); err != nil || string(b) != "from-local" {
		t.Fatalf("local->local --into output: b=%q err=%v", string(b), err)
	}
	lExact := filepath.Join(localDir, "local-exact.txt")
	if j, _, code = runRemoteCLIDispatch(t, true, "copy", localFile, lExact, "--from-host", "local", "--to-host", "local", "--to"); code != 0 {
		t.Fatalf("local->local --to failed: code=%d json=%s", code, j)
	}
	if b, err := os.ReadFile(lExact); err != nil || string(b) != "from-local" {
		t.Fatalf("local->local --to output: b=%q err=%v", string(b), err)
	}

	// Refusals (exit 10) naming replacements.
	refusals := []struct {
		name string
		args []string
		want string
	}{
		{"into+to", []string{"copy", remoteFile, localIntoDir, "--from-host", "BoxA", "--into", "--to"}, "--to"},
		{"into-existing-file-dry-run", []string{"copy", remoteFile, existingFile, "--from-host", "BoxA", "--into", "--dry-run"}, "--to"},
		{"into-existing-remote-file", []string{"copy", localFile, existingRemoteFile, "--to-host", "BoxA", "--into"}, "--to"},
		{"to-existing-folder", []string{"copy", remoteFile, existingFolder, "--from-host", "BoxA", "--to"}, "--into"},
		{"to-multi-source", []string{"copy", remoteFile, localFile, localExact, "--from-host", "BoxA", "--to"}, "--into"},
		{"to-wildcard", []string{"copy", filepath.Join(boxADir, "*.txt"), localExact, "--from-host", "BoxA", "--to"}, "--into"},
		{"to-trailing-slash", []string{"copy", remoteFile, localIntoDir + `\`, "--from-host", "BoxA", "--to"}, "--into"},
		{"to-drive-root", []string{"copy", remoteFile, `D:\`, "--from-host", "BoxA", "--to"}, "--into"},
		{"into-map-from", []string{"copy", "--from-host", "BoxA", "--map-from", manifestPath, "--into"}, "--map-from"},
		{"to-map-from", []string{"copy", "--from-host", "BoxA", "--map-from", manifestPath, "--to"}, "--map-from"},
		{"plan-out", []string{"copy", remoteFile, localExact, "--from-host", "BoxA", "--plan-out", filepath.Join(root, "p.json")}, "--dry-run"},
		{"atomic", []string{"copy", remoteFile, localExact, "--from-host", "BoxA", "--atomic"}, "atomically"},
		{"resume", []string{"copy", remoteFile, localExact, "--from-host", "BoxA", "--resume"}, "automatically"},
		{"items-from", []string{"copy", "--from-host", "BoxA", "--items-from", manifestPath, localIntoDir}, "--map-from"},
		{"exclude-dir", []string{"copy", remoteFile, localIntoDir, "--from-host", "BoxA", "--exclude-dir", "tmp"}, "--map-from"},
		{"keep-tree", []string{"copy", remoteFile, localIntoDir, "--from-host", "BoxA", "--keep-tree"}, "--map-from"},
		{"exact-on-copy", []string{"copy", remoteFile, localExact, "--from-host", "BoxA", "--exact"}, "--to"},
	}
	for _, tc := range refusals {
		j, _, code := runRemoteCLIDispatch(t, true, tc.args...)
		if code != 10 {
			t.Errorf("%s: exit=%d, want 10 (json=%s)", tc.name, code, j)
			continue
		}
		if !strings.Contains(j, tc.want) {
			t.Errorf("%s: json=%s missing replacement hint %q", tc.name, j, tc.want)
		}
	}

	// Help output names both --into and --to.
	helpText, ok := renderHelpForQuery([]string{"copy"})
	if !ok {
		t.Fatal("renderHelpForQuery([\"copy\"]) returned ok=false")
	}
	if !strings.Contains(helpText, "--into") || !strings.Contains(helpText, "--to") {
		t.Fatalf("copy help missing --into or --to:\n%s", helpText)
	}
}
