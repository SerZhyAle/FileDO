//go:build windows

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"filedo/statedir"
	"filedo/supervise"
)

const (
	mcpProgramHelperEnv  = "FILEDO_TEST_MCP_PROGRAM_HELPER"
	mcpProgramExitEnv    = "FILEDO_TEST_MCP_PROGRAM_EXIT_CODE"
	mcpProgramMarkerEnv  = "FILEDO_TEST_MCP_PROGRAM_MARKER"
	mcpProgramEnvKeysEnv = "FILEDO_TEST_MCP_PROGRAM_ENV_KEYS"
)

// TestMcpProgramHelperProcess is invoked by run_program tests as an external executable
// (matched by helperRunArg in fdsec_cli_test.go so TestMain skips rebuilding filedoExe).
func TestMcpProgramHelperProcess(t *testing.T) {
	mode := os.Getenv(mcpProgramHelperEnv)
	if mode == "" {
		return
	}
	switch mode {
	case "echo":
		var userArgs []string
		for i, a := range os.Args {
			if a == "--" {
				userArgs = os.Args[i+1:]
				break
			}
		}
		stdinBytes, _ := io.ReadAll(os.Stdin)
		cwd, _ := os.Getwd()
		envMap := map[string]string{}
		if rawKeys := os.Getenv(mcpProgramEnvKeysEnv); rawKeys != "" {
			for _, k := range strings.Split(rawKeys, ",") {
				if v, ok := os.LookupEnv(k); ok {
					envMap[k] = v
				}
			}
		}
		payload := map[string]interface{}{
			"args":  userArgs,
			"cwd":   cwd,
			"stdin": string(stdinBytes),
			"env":   envMap,
		}
		b, _ := json.Marshal(payload)
		_, _ = os.Stdout.Write(b)
		_, _ = os.Stdout.Write([]byte("\n"))
		_, _ = os.Stderr.Write([]byte("stderr-line\n"))
		code, _ := strconv.Atoi(os.Getenv(mcpProgramExitEnv))
		os.Exit(code)

	case "big":
		// Write ~150 KiB containing multi-byte UTF-8 runes to stdout and ~5 KiB to stderr.
		unit := "line-0123456789-é-😀-abcdef\n"
		_, _ = os.Stdout.WriteString(strings.Repeat(unit, 150*1024/len(unit)+1))
		_, _ = os.Stderr.WriteString(strings.Repeat("err-0123456789\n", 350))
		os.Exit(0)

	case "silent":
		_, _ = os.Stdout.WriteString("started\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "stream":
		marker := os.Getenv(mcpProgramMarkerEnv)
		// First chunk > 64 KiB so cursor streaming must read multiple chunks.
		part1 := "part-1\n" + strings.Repeat("S", 70*1024) + "\n"
		_, _ = os.Stdout.WriteString(part1)
		if marker != "" {
			deadline := time.Now().Add(10 * time.Second)
			for time.Now().Before(deadline) {
				if _, err := os.Stat(marker); err == nil {
					break
				}
				time.Sleep(25 * time.Millisecond)
			}
		} else {
			time.Sleep(300 * time.Millisecond)
		}
		_, _ = os.Stdout.WriteString("part-2\n")
		_, _ = os.Stderr.WriteString("stream-err\n")
		os.Exit(0)

	case "grandchild":
		child := exec.Command(os.Args[0], "-test.run=^TestMcpProgramHelperProcess$")
		child.Env = append(os.Environ(), mcpProgramHelperEnv+"=sleep")
		if err := child.Start(); err != nil {
			fmt.Fprintf(os.Stderr, "spawn grandchild: %v\n", err)
			os.Exit(2)
		}
		fmt.Printf("GRANDCHILD_PID=%d\n", child.Process.Pid)
		time.Sleep(30 * time.Second)
		os.Exit(0)

	case "sleep":
		time.Sleep(30 * time.Second)
		os.Exit(0)

	default:
		fmt.Fprintf(os.Stderr, "unknown helper mode %q\n", mode)
		os.Exit(2)
	}
}

func testMCPProgramServer(t *testing.T, noHistory bool) (*mcpServer, string, string) {
	t.Helper()
	stateDir := t.TempDir()
	t.Setenv(statedir.EnvOverride, stateDir)
	runsDir, err := supervise.RunsDir()
	if err != nil {
		t.Fatalf("RunsDir: %v", err)
	}
	s := &mcpServer{
		exe:        filedoExe,
		stopDir:    t.TempDir(),
		slots:      make(chan struct{}, 2),
		running:    map[*mcpCall]bool{},
		noHistory:  noHistory,
		remoteDone: make(chan struct{}),
	}
	return s, stateDir, runsDir
}

func testMCPProgramDetachedExe(t *testing.T) {
	t.Helper()
	old := supervise.SupervisorExecutable
	supervise.SupervisorExecutable = func() (string, error) { return filedoExe, nil }
	t.Cleanup(func() { supervise.SupervisorExecutable = old })
}

func testMCPProgramCall(t *testing.T, s *mcpServer, arguments map[string]interface{}) (map[string]interface{}, bool) {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	tool := mcpProgramTool()
	a, err := tool.arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.call(testMCPBgNewCall("1"), tool, a)
	if err != nil {
		t.Fatal(err)
	}
	rawSC, ok := res["structuredContent"].(json.RawMessage)
	if !ok {
		t.Fatalf("no structuredContent in %v", res)
	}
	var ans map[string]interface{}
	if err := json.Unmarshal(rawSC, &ans); err != nil {
		t.Fatal(err)
	}
	return ans, res["isError"].(bool)
}

func helperArgs(extra ...string) []string {
	return append([]string{"-test.run=^TestMcpProgramHelperProcess$", "--"}, extra...)
}

func TestMcpProgramDisabledHiddenAndRefuses(t *testing.T) {
	s, stateDir, runsDir := testMCPProgramServer(t, true)
	testMCPProgramKey(t, "disabled")

	if got := mcpListedProgramTools(nil); len(got) != 0 {
		t.Fatalf("run_program must be omitted from tools/list while disabled, got %v", got)
	}
	callable := mcpCallableProgramTools(nil)
	if len(callable) != 2 || callable[0].name != mcpProgramToolName || callable[1].name != mcpProgramChainToolName {
		t.Fatalf("run_program and run_chain must always be callable, got %v", callable)
	}

	for _, bg := range []bool{false, true} {
		ans, isErr := testMCPProgramCall(t, s, map[string]interface{}{
			"program":    os.Args[0],
			"args":       helperArgs("should-not-run"),
			"background": bg,
		})
		if !isErr || ans["exitCode"] != float64(12) || ans["reason"] != reasonSwitchOff {
			t.Fatalf("bg=%v: expected switch-off exit 12, got isErr=%v ans=%v", bg, isErr, ans)
		}
		msg, _ := ans["message"].(string)
		for _, want := range []string{`HKLM\` + mcpProgramKeyPath, "disabled", "approved-list", "rules", "full-local"} {
			if !strings.Contains(msg, want) {
				t.Errorf("bg=%v: switch-off message %q missing %q", bg, msg, want)
			}
		}
	}
	if left, _ := filepath.Glob(filepath.Join(runsDir, "*.json")); len(left) != 0 {
		t.Fatalf("disabled calls must create no supervise records, found %v", left)
	}
	rawHist := string(rawTestHistory(t, stateDir))
	if !strings.Contains(rawHist, mcpProgramCommand) || !strings.Contains(rawHist, reasonSwitchOff) {
		t.Fatalf("expected refusal recorded in history even with noHistory=true, got %s", rawHist)
	}
}

func TestMcpProgramApprovedRulesAndFullLocalExecution(t *testing.T) {
	work := t.TempDir()
	other := t.TempDir()
	s, stateDir, _ := testMCPProgramServer(t, false)
	t.Setenv("FILEDO_TEST_PASSTHROUGH", "PassedSecretValue42")
	specialArgs := []string{
		"arg with spaces",
		`& | < > ; $ ` + "`" + ` " ' ( ) { } % ^ * ? !`,
	}

	for _, mode := range []string{"approved-list", "rules", "full-local"} {
		t.Run(mode, func(t *testing.T) {
			k := testMCPProgramKey(t, mode)
			if mode == "approved-list" || mode == "rules" {
				testMCPProgramAddRule(t, k, "allow-helper", "allow", os.Args[0], 10, true, []string{work}, 30)
			}
			if listed := mcpListedProgramTools(nil); len(listed) != 2 || listed[0].name != mcpProgramToolName || listed[1].name != mcpProgramChainToolName {
				t.Fatalf("%s: expected run_program and run_chain listed when enabled, got %v", mode, listed)
			}

			ans, isErr := testMCPProgramCall(t, s, map[string]interface{}{
				"program": os.Args[0],
				"args":    helperArgs(specialArgs...),
				"cwd":     work,
				"stdin":   "hello-stdin\nsecond-line",
				"env": map[string]interface{}{
					mcpProgramHelperEnv:  "echo",
					mcpProgramEnvKeysEnv: "MY_NONSECRET,FILEDO_TEST_PASSTHROUGH",
					"MY_NONSECRET":       "plain-val",
				},
				"secretEnv": []string{"FILEDO_TEST_PASSTHROUGH"},
			})
			if isErr || ans["exitCode"] != float64(0) || ans["status"] != "done" {
				t.Fatalf("%s: expected done exit 0, got isErr=%v ans=%v", mode, isErr, ans)
			}
			data := ans["data"].(map[string]interface{})
			var echoed struct {
				Args  []string          `json:"args"`
				Cwd   string            `json:"cwd"`
				Stdin string            `json:"stdin"`
				Env   map[string]string `json:"env"`
			}
			if err := json.Unmarshal([]byte(data["output"].(string)), &echoed); err != nil {
				t.Fatalf("%s: invalid helper json %q: %v", mode, data["output"], err)
			}
			if !slices.Equal(echoed.Args, specialArgs) {
				t.Fatalf("%s: args=%q, want %q", mode, echoed.Args, specialArgs)
			}
			if echoed.Stdin != "hello-stdin\nsecond-line" {
				t.Fatalf("%s: stdin=%q, want exact match", mode, echoed.Stdin)
			}
			if echoed.Env["MY_NONSECRET"] != "plain-val" || echoed.Env["FILEDO_TEST_PASSTHROUGH"] != "PassedSecretValue42" {
				t.Fatalf("%s: unexpected env %v", mode, echoed.Env)
			}
			if data["errorOutput"] != "stderr-line\n" {
				t.Fatalf("%s: errorOutput=%q, want stderr-line\\n", mode, data["errorOutput"])
			}

			// Missing secretEnv refuses cleanly with exit 10.
			missAns, missErr := testMCPProgramCall(t, s, map[string]interface{}{
				"program":   os.Args[0],
				"args":      helperArgs(),
				"cwd":       work,
				"secretEnv": []string{"FILEDO_TEST_DEFINITELY_MISSING_VAR"},
			})
			if !missErr || missAns["exitCode"] != float64(10) || missAns["reason"] != reasonBadArgument {
				t.Fatalf("%s: missing secretEnv got isErr=%v ans=%v", mode, missErr, missAns)
			}
		})
	}

	// Policy denial and folder denial in approved-list mode.
	k := testMCPProgramKey(t, "approved-list")
	testMCPProgramAddRule(t, k, "allow-helper", "allow", os.Args[0], 10, true, []string{work}, 30)
	denAns, denErr := testMCPProgramCall(t, s, map[string]interface{}{
		"program": "notepad.exe",
		"cwd":     work,
	})
	if !denErr || denAns["exitCode"] != float64(12) || denAns["reason"] != reasonPolicyDenied {
		t.Fatalf("expected policy-denied exit 12, got isErr=%v ans=%v", denErr, denAns)
	}
	outAns, outErr := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"cwd":     other,
	})
	if !outErr || outAns["exitCode"] != float64(12) || outAns["reason"] != reasonOutsideFolder {
		t.Fatalf("expected outside-folder exit 12, got isErr=%v ans=%v", outErr, outAns)
	}
	if strings.Contains(string(rawTestHistory(t, stateDir)), "PassedSecretValue42") {
		t.Fatal("secretEnv value leaked into history.json")
	}
}

func TestMcpProgramHistoryAlwaysRecordedAndMasked(t *testing.T) {
	work := t.TempDir()
	s, stateDir, _ := testMCPProgramServer(t, true) // noHistory=true must still record run_program
	testMCPProgramKey(t, "full-local")

	const secretVal = "UltraSecretToken987654"
	const inlinePass = "InlinePass123"
	t.Setenv("FILEDO_TEST_SECRET_TOKEN", secretVal)

	ans, isErr := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs("--password="+inlinePass, secretVal),
		"cwd":     work,
		"env": map[string]interface{}{
			mcpProgramHelperEnv: "echo",
		},
		"secretEnv": []string{"FILEDO_TEST_SECRET_TOKEN"},
	})
	if isErr || ans["exitCode"] != float64(0) {
		t.Fatalf("expected done exit 0, got isErr=%v ans=%v", isErr, ans)
	}
	raw := string(rawTestHistory(t, stateDir))
	if !strings.Contains(raw, mcpProgramCommand) {
		t.Fatalf("expected run-program entry in history even with noHistory=true, got %s", raw)
	}
	if strings.Contains(raw, secretVal) {
		t.Fatalf("resolved secretEnv value leaked into history: %s", raw)
	}
	if strings.Contains(raw, inlinePass) {
		t.Fatalf("cmdmask inline password leaked into history: %s", raw)
	}
	if !strings.Contains(raw, "***") {
		t.Fatalf("expected masked placeholder *** in history: %s", raw)
	}
}

func TestMcpProgramForegroundVerdictsAnd64KCap(t *testing.T) {
	work := t.TempDir()
	s, _, _ := testMCPProgramServer(t, false)
	testMCPProgramKey(t, "full-local")

	// Exit code 0 -> done / 0 / isError=false / data.exitCode=0.
	ans0, err0 := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs(),
		"cwd":     work,
		"env":     map[string]interface{}{mcpProgramHelperEnv: "echo", mcpProgramExitEnv: "0"},
	})
	if err0 || ans0["status"] != "done" || ans0["exitCode"] != float64(0) || ans0["data"].(map[string]interface{})["exitCode"] != float64(0) {
		t.Fatalf("exit 0 verdict mismatch: isErr=%v ans=%v", err0, ans0)
	}

	// Non-zero child exit -> defect / 1 / isError=false / data.exitCode=7.
	ans7, err7 := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs(),
		"cwd":     work,
		"env":     map[string]interface{}{mcpProgramHelperEnv: "echo", mcpProgramExitEnv: "7"},
	})
	if err7 || ans7["status"] != "defect" || ans7["exitCode"] != float64(1) || ans7["data"].(map[string]interface{})["exitCode"] != float64(7) {
		t.Fatalf("exit 7 verdict mismatch: isErr=%v ans=%v", err7, ans7)
	}

	// Wall-clock timeout -> not-proven / 2 / reason=timeout / isError=true / no data.exitCode.
	ansTO, errTO := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs(),
		"cwd":     work,
		"env":     map[string]interface{}{mcpProgramHelperEnv: "silent"},
		"timeout": "400ms",
	})
	if !errTO || ansTO["exitCode"] != float64(2) || ansTO["reason"] != reasonTimeout {
		t.Fatalf("timeout verdict mismatch: isErr=%v ans=%v", errTO, ansTO)
	}
	if _, has := ansTO["data"].(map[string]interface{})["exitCode"]; has {
		t.Fatalf("timed-out run must omit data.exitCode: %v", ansTO)
	}

	// Silence timeout -> not-proven / 2 / reason=went-silent / isError=true / no data.exitCode.
	ansSil, errSil := testMCPProgramCall(t, s, map[string]interface{}{
		"program":        os.Args[0],
		"args":           helperArgs(),
		"cwd":            work,
		"env":            map[string]interface{}{mcpProgramHelperEnv: "silent"},
		"timeout":        "5s",
		"silenceTimeout": "350ms",
	})
	if !errSil || ansSil["exitCode"] != float64(2) || ansSil["reason"] != reasonWentSilent {
		t.Fatalf("went-silent verdict mismatch: isErr=%v ans=%v", errSil, ansSil)
	}
	if _, has := ansSil["data"].(map[string]interface{})["exitCode"]; has {
		t.Fatalf("silent run must omit data.exitCode: %v", ansSil)
	}

	// Missing program -> did-not-start / 11 / isError=true.
	ansMiss, errMiss := testMCPProgramCall(t, s, map[string]interface{}{
		"program": filepath.Join(work, "does-not-exist-98765.exe"),
		"cwd":     work,
	})
	if !errMiss || ansMiss["exitCode"] != float64(11) || ansMiss["reason"] != reasonDidNotStart {
		t.Fatalf("did-not-start verdict mismatch: isErr=%v ans=%v", errMiss, ansMiss)
	}

	// Large >130 KiB UTF-8 output capped at 64 KiB with cursor metadata.
	ansBig, errBig := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs(),
		"cwd":     work,
		"env":     map[string]interface{}{mcpProgramHelperEnv: "big"},
	})
	if errBig || ansBig["exitCode"] != float64(0) {
		t.Fatalf("big run failed: isErr=%v ans=%v", errBig, ansBig)
	}
	data := ansBig["data"].(map[string]interface{})
	outStr := data["output"].(string)
	if len(outStr) == 0 || len(outStr) > supervise.MaxOutputChunkBytes {
		t.Fatalf("output len=%d exceeds 64 KiB cap", len(outStr))
	}
	if !utf8.ValidString(outStr) {
		t.Fatal("truncated output is not valid UTF-8")
	}
	if data["hasMore"] != true || data["outputTruncated"] != true || data["nextOffset"].(float64) <= 0 {
		t.Fatalf("missing truncation/cursor metadata: %v", data)
	}
}

func TestMcpProgramDetachedStreamingAndCleanStop(t *testing.T) {
	testMCPProgramDetachedExe(t)
	work := t.TempDir()
	s, _, runsDir := testMCPProgramServer(t, false)
	testMCPProgramKey(t, "full-local")
	bgTool := mcpBackgroundRunTool()

	callBg := func(args map[string]interface{}) map[string]interface{} {
		t.Helper()
		raw, _ := json.Marshal(args)
		a, err := bgTool.arguments(raw)
		if err != nil {
			t.Fatal(err)
		}
		res, err := s.call(testMCPBgNewCall("bg"), bgTool, a)
		if err != nil {
			t.Fatal(err)
		}
		if res["isError"] == true {
			t.Fatalf("background_run returned error: %v", res)
		}
		var sc map[string]interface{}
		if err := json.Unmarshal(res["structuredContent"].(json.RawMessage), &sc); err != nil {
			t.Fatal(err)
		}
		return sc
	}

	// 1. Detached echo with stdin, env, secretEnv: zero secrets in <id>.json.
	const secret = "DetachedSecretValue777"
	t.Setenv("FILEDO_TEST_DET_SECRET", secret)
	startEcho, errEcho := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs("det-arg"),
		"cwd":     work,
		"stdin":   "detached-stdin",
		"env": map[string]interface{}{
			mcpProgramHelperEnv:  "echo",
			mcpProgramEnvKeysEnv: "FILEDO_TEST_DET_SECRET",
		},
		"secretEnv":  []string{"FILEDO_TEST_DET_SECRET"},
		"background": true,
	})
	if errEcho || startEcho["status"] != "running" {
		t.Fatalf("detached echo start failed: isErr=%v ans=%v", errEcho, startEcho)
	}
	echoID := int(startEcho["id"].(float64))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = supervise.CancelRun(ctx, echoID)
	})
	recBytes, err := os.ReadFile(filepath.Join(runsDir, fmt.Sprintf("%d.json", echoID)))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(recBytes), secret) || strings.Contains(string(recBytes), `"env"`) {
		t.Fatalf("secret or env persisted in run record: %s", recBytes)
	}
	echoRes := callBg(map[string]interface{}{"id": echoID, "wait": "15s", "result": true})
	if echoRes["exitCode"] != float64(0) {
		t.Fatalf("detached echo result failed: %v", echoRes)
	}
	echoOut := echoRes["data"].(map[string]interface{})["output"].(string)
	if !strings.Contains(echoOut, "detached-stdin") || !strings.Contains(echoOut, secret) || !strings.Contains(echoOut, "det-arg") {
		t.Fatalf("detached echo output missing expected values: %q", echoOut)
	}

	// 2. Detached streaming > 64 KiB via background_run cursor (maxBytes clamped to 65536).
	marker := filepath.Join(work, "release.txt")
	startStream, errStream := testMCPProgramCall(t, s, map[string]interface{}{
		"program": os.Args[0],
		"args":    helperArgs(),
		"cwd":     work,
		"env": map[string]interface{}{
			mcpProgramHelperEnv: "stream",
			mcpProgramMarkerEnv: marker,
		},
		"background": true,
	})
	if errStream || startStream["status"] != "running" {
		t.Fatalf("detached stream start failed: isErr=%v ans=%v", errStream, startStream)
	}
	streamID := int(startStream["id"].(float64))
	t.Cleanup(func() {
		_ = os.WriteFile(marker, []byte("go"), 0o600)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = supervise.CancelRun(ctx, streamID)
	})

	c1 := callBg(map[string]interface{}{"id": streamID, "stream": "stdout", "offset": 0, "maxBytes": 131072, "wait": "10s"})
	part1 := c1["chunk"].(string)
	if len(part1) == 0 || len(part1) > supervise.MaxOutputChunkBytes {
		t.Fatalf("chunk 1 len=%d outside (0, 65536]", len(part1))
	}
	_ = os.WriteFile(marker, []byte("go"), 0o600)
	var full strings.Builder
	full.WriteString(part1)
	offset := int64(c1["nextOffset"].(float64))
	for i := 0; i < 40; i++ {
		ch := callBg(map[string]interface{}{"id": streamID, "stream": "stdout", "offset": offset, "maxBytes": 65536, "wait": "2s"})
		full.WriteString(ch["chunk"].(string))
		offset = int64(ch["nextOffset"].(float64))
		if ch["eof"] == true && ch["hasMore"] == false {
			break
		}
	}
	gotAll := full.String()
	if !strings.HasPrefix(gotAll, "part-1\n") || !strings.HasSuffix(gotAll, "part-2\n") {
		t.Fatalf("streamed output mismatch: len=%d head=%q tail=%q", len(gotAll), gotAll[:min(20, len(gotAll))], gotAll[max(0, len(gotAll)-20):])
	}
	errCh := callBg(map[string]interface{}{"id": streamID, "stream": "stderr", "offset": 0})
	if errCh["chunk"] != "stream-err\n" {
		t.Fatalf("stderr chunk=%q, want stream-err\\n", errCh["chunk"])
	}

	// 3. Detached grandchild run stopped cleanly with zero leftover child/grandchild processes.
	startGC, errGC := testMCPProgramCall(t, s, map[string]interface{}{
		"program":    os.Args[0],
		"args":       helperArgs(),
		"cwd":        work,
		"env":        map[string]interface{}{mcpProgramHelperEnv: "grandchild"},
		"background": true,
	})
	if errGC || startGC["status"] != "running" {
		t.Fatalf("detached grandchild start failed: isErr=%v ans=%v", errGC, startGC)
	}
	gcID := int(startGC["id"].(float64))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = supervise.CancelRun(ctx, gcID)
	})
	gcChunk := callBg(map[string]interface{}{"id": gcID, "stream": "stdout", "offset": 0, "wait": "10s"})
	gcLine := strings.TrimSpace(gcChunk["chunk"].(string))
	if !strings.HasPrefix(gcLine, "GRANDCHILD_PID=") {
		t.Fatalf("expected GRANDCHILD_PID line, got %q", gcLine)
	}
	gcPID, err := strconv.Atoi(strings.TrimPrefix(gcLine, "GRANDCHILD_PID="))
	if err != nil || gcPID <= 0 {
		t.Fatalf("invalid grandchild pid from %q: %v", gcLine, err)
	}
	rec, err := supervise.LoadRun(gcID)
	if err != nil {
		t.Fatal(err)
	}
	cancelled := callBg(map[string]interface{}{"id": gcID, "cancel": true, "wait": "15s"})
	if cancelled["status"] != "cancelled" || cancelled["cancelled"] != true {
		t.Fatalf("expected cancelled status, got %v", cancelled)
	}
	deadline := time.Now().Add(3 * time.Second)
	for (isProcessAlive(uint32(gcPID)) || (rec.SupervisorPID > 0 && isProcessAlive(uint32(rec.SupervisorPID)))) && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
	}
	if isProcessAlive(uint32(gcPID)) {
		t.Fatalf("grandchild pid %d still alive after cancel", gcPID)
	}
	if rec.SupervisorPID > 0 && isProcessAlive(uint32(rec.SupervisorPID)) {
		t.Fatalf("supervisor pid %d still alive after cancel", rec.SupervisorPID)
	}
}
