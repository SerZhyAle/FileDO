//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"filedo/supervise"
)

const (
	mcpChainHelperEnv     = "FILEDO_TEST_MCP_CHAIN_HELPER"
	mcpChainPayloadEnv    = "FILEDO_TEST_MCP_CHAIN_PAYLOAD"
	mcpChainExitEnv       = "FILEDO_TEST_MCP_CHAIN_EXIT_CODE"
	mcpChainMarkerEnv     = "FILEDO_TEST_MCP_CHAIN_MARKER"
	mcpChainEnvKeysEnv    = "FILEDO_TEST_MCP_CHAIN_ENV_KEYS"
)

// TestMcpChainHelperProcess is invoked by run_chain tests as an external executable
// (matched by helperRunArg in fdsec_cli_test.go so TestMain skips rebuilding filedoExe).
func TestMcpChainHelperProcess(t *testing.T) {
	mode := os.Getenv(mcpChainHelperEnv)
	if mode == "" {
		return
	}
	if marker := os.Getenv(mcpChainMarkerEnv); marker != "" {
		_ = os.WriteFile(marker, []byte("ran"), 0o600)
	}
	switch mode {
	case "emit-raw":
		_, _ = os.Stdout.WriteString(os.Getenv(mcpChainPayloadEnv) + "\n")
		code, _ := strconv.Atoi(os.Getenv(mcpChainExitEnv))
		os.Exit(code)

	case "emit-json":
		val := os.Getenv(mcpChainPayloadEnv)
		payload := map[string]interface{}{
			"value": val,
			"items": []map[string]string{{"arg": val}},
		}
		b, _ := json.Marshal(payload)
		_, _ = os.Stdout.Write(b)
		_, _ = os.Stdout.Write([]byte("\n"))
		code, _ := strconv.Atoi(os.Getenv(mcpChainExitEnv))
		os.Exit(code)

	case "echo":
		var userArgs []string
		for i, a := range os.Args {
			if a == "--" {
				userArgs = os.Args[i+1:]
				break
			}
		}
		var stdinBuf strings.Builder
		buf := make([]byte, 4096)
		for {
			n, err := os.Stdin.Read(buf)
			if n > 0 {
				stdinBuf.Write(buf[:n])
			}
			if err != nil {
				break
			}
		}
		cwd, _ := os.Getwd()
		envMap := map[string]string{}
		if rawKeys := os.Getenv(mcpChainEnvKeysEnv); rawKeys != "" {
			for _, k := range strings.Split(rawKeys, ",") {
				if v, ok := os.LookupEnv(k); ok {
					envMap[k] = v
				}
			}
		}
		payload := map[string]interface{}{
			"args":  userArgs,
			"cwd":   cwd,
			"stdin": stdinBuf.String(),
			"ppid":  os.Getppid(),
			"env":   envMap,
		}
		b, _ := json.Marshal(payload)
		_, _ = os.Stdout.Write(b)
		_, _ = os.Stdout.Write([]byte("\n"))
		code, _ := strconv.Atoi(os.Getenv(mcpChainExitEnv))
		os.Exit(code)

	case "big":
		unit := "line-0123456789-é-😀-abcdef\n"
		_, _ = os.Stdout.WriteString(strings.Repeat(unit, 150*1024/len(unit)+1))
		errUnit := "err-0123456789-ё-xyz\n"
		_, _ = os.Stderr.WriteString(strings.Repeat(errUnit, 75*1024/len(errUnit)+1))
		os.Exit(0)

	case "silent":
		_, _ = os.Stdout.WriteString("started\n")
		time.Sleep(30 * time.Second)
		os.Exit(0)

	default:
		os.Exit(2)
	}
}

func chainHelperArgs(extra ...string) []interface{} {
	out := make([]interface{}, 0, len(extra)+2)
	out = append(out, "-test.run=^TestMcpChainHelperProcess$", "--")
	for _, a := range extra {
		out = append(out, a)
	}
	return out
}

func chainHelperArgsWithRefs(extra ...interface{}) []interface{} {
	out := make([]interface{}, 0, len(extra)+2)
	out = append(out, "-test.run=^TestMcpChainHelperProcess$", "--")
	out = append(out, extra...)
	return out
}

func testMCPChainCall(t *testing.T, s *mcpServer, arguments map[string]interface{}) (map[string]interface{}, bool) {
	t.Helper()
	raw, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	tool := mcpProgramChainTool()
	a, err := tool.arguments(raw)
	if err != nil {
		t.Fatal(err)
	}
	res, err := s.call(testMCPBgNewCall("chain-1"), tool, a)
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

func assertFileNotExists(t *testing.T, path, msg string) {
	t.Helper()
	if _, err := os.Stat(path); err == nil {
		t.Fatalf("%s: sentinel file %s exists", msg, path)
	}
}

func TestMcpChainDisabledHiddenAndRefuses(t *testing.T) {
	work := t.TempDir()
	marker := filepath.Join(work, "should-not-exist")
	s, stateDir, _ := testMCPProgramServer(t, true)
	testMCPProgramKey(t, "disabled")

	if got := mcpListedProgramTools(nil); len(got) != 0 {
		t.Fatalf("run_chain must be omitted from tools/list while disabled, got %v", got)
	}
	callable := mcpCallableProgramTools(nil)
	if len(callable) != 2 || callable[1].name != mcpProgramChainToolName {
		t.Fatalf("run_chain must always be callable, got %v", callable)
	}

	ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
		"steps": []interface{}{
			map[string]interface{}{
				"kind":    "program",
				"program": os.Args[0],
				"args":    chainHelperArgs("nope"),
				"cwd":     work,
				"env": map[string]interface{}{
					mcpChainHelperEnv: "echo",
					mcpChainMarkerEnv: marker,
				},
			},
		},
	})
	if !isErr || ans["exitCode"] != float64(12) || ans["reason"] != reasonSwitchOff {
		t.Fatalf("expected switch-off exit 12, got isErr=%v ans=%v", isErr, ans)
	}
	msg, _ := ans["message"].(string)
	for _, want := range []string{`HKLM\` + mcpProgramKeyPath, "disabled", "approved-list", "rules", "full-local"} {
		if !strings.Contains(msg, want) {
			t.Errorf("switch-off message %q missing %q", msg, want)
		}
	}
	assertFileNotExists(t, marker, "disabled chain must not start any process")
	rawHist := string(rawTestHistory(t, stateDir))
	if !strings.Contains(rawHist, mcpProgramChainCommand) || !strings.Contains(rawHist, reasonSwitchOff) {
		t.Fatalf("expected run-chain refusal recorded in history even with noHistory=true, got %s", rawHist)
	}
}

func TestMcpChainFileDOToProgramNoShell(t *testing.T) {
	work := t.TempDir()
	specialFile := "a & b (1).txt"
	if err := os.WriteFile(filepath.Join(work, specialFile), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	s, _, _ := testMCPProgramServer(t, false)
	testMCPProgramKey(t, "full-local")

	ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
		"cwd": work,
		"steps": []interface{}{
			map[string]interface{}{
				"id":   "ls",
				"kind": "filedo",
				"tool": "list",
				"arguments": map[string]interface{}{
					"path": work,
				},
			},
			map[string]interface{}{
				"id":        "consume",
				"kind":      "program",
				"program":   os.Args[0],
				"stdinFrom": "prev.json",
				"args": chainHelperArgsWithRefs(
					map[string]interface{}{
						"from":   "step:ls.json",
						"path":   "data.files.0.path",
						"prefix": "--picked=",
					},
				),
				"env": map[string]interface{}{
					mcpChainHelperEnv: "echo",
				},
			},
		},
	})
	if isErr || ans["exitCode"] != float64(0) || ans["status"] != "done" {
		t.Fatalf("expected done exit 0, got isErr=%v ans=%v", isErr, ans)
	}
	data := ans["data"].(map[string]interface{})
	if data["completedSteps"] != float64(2) || data["executedSteps"] != float64(2) {
		t.Fatalf("unexpected counts: %v", data)
	}
	if _, has := data["failedStep"]; has {
		t.Fatalf("passing chain must omit failedStep: %v", data)
	}
	steps := data["steps"].([]interface{})
	step2 := steps[1].(map[string]interface{})
	var echoed struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
		PPID  int      `json:"ppid"`
	}
	if err := json.Unmarshal([]byte(step2["output"].(string)), &echoed); err != nil {
		t.Fatalf("invalid step 2 output %q: %v", step2["output"], err)
	}
	if len(echoed.Args) != 1 || echoed.Args[0] != "--picked="+specialFile {
		t.Fatalf("expected discrete arg %q, got %q", "--picked="+specialFile, echoed.Args)
	}
	if !strings.Contains(echoed.Stdin, specialFile) || !json.Valid([]byte(echoed.Stdin)) {
		t.Fatalf("expected step 1 JSON on step 2 stdin containing %q, got %q", specialFile, echoed.Stdin)
	}
	if echoed.PPID != os.Getpid() {
		t.Fatalf("step 2 PPID=%d, want current process %d (no shell interpreter)", echoed.PPID, os.Getpid())
	}
}

func TestMcpChainProgramToProgramStdinAndTypedArgs(t *testing.T) {
	work := t.TempDir()
	special := "two words & | < > ; $ ` \" ' ( ) { } % ^ * ? !"
	s, _, _ := testMCPProgramServer(t, false)
	testMCPProgramKey(t, "full-local")

	ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
		"cwd": work,
		"steps": []interface{}{
			map[string]interface{}{
				"id":      "gen",
				"kind":    "program",
				"program": os.Args[0],
				"args":    chainHelperArgs(),
				"env": map[string]interface{}{
					mcpChainHelperEnv:  "emit-raw",
					mcpChainPayloadEnv: special,
				},
			},
			map[string]interface{}{
				"id":        "recv",
				"kind":      "program",
				"program":   os.Args[0],
				"stdinFrom": "step:gen.stdout",
				"args": chainHelperArgsWithRefs(
					map[string]interface{}{"from": "prev.stdout"},
				),
				"env": map[string]interface{}{
					mcpChainHelperEnv: "echo",
				},
			},
			map[string]interface{}{
				"name":    "json-gen",
				"kind":    "program",
				"program": os.Args[0],
				"args":    chainHelperArgs(),
				"env": map[string]interface{}{
					mcpChainHelperEnv:  "emit-json",
					mcpChainPayloadEnv: special,
				},
			},
			map[string]interface{}{
				"id":      "json-recv",
				"kind":    "program",
				"program": os.Args[0],
				"args": chainHelperArgsWithRefs(
					map[string]interface{}{"from": "step:json-gen.json", "path": "items.0.arg", "prefix": "v="},
				),
				"env": map[string]interface{}{
					mcpChainHelperEnv: "echo",
				},
			},
		},
	})
	if isErr || ans["exitCode"] != float64(0) {
		t.Fatalf("expected exit 0, got isErr=%v ans=%v", isErr, ans)
	}
	steps := ans["data"].(map[string]interface{})["steps"].([]interface{})
	var echoed2, echoed4 struct {
		Args  []string `json:"args"`
		Stdin string   `json:"stdin"`
		PPID  int      `json:"ppid"`
	}
	if err := json.Unmarshal([]byte(steps[1].(map[string]interface{})["output"].(string)), &echoed2); err != nil {
		t.Fatalf("decode step 2: %v", err)
	}
	if echoed2.Stdin != special+"\n" {
		t.Fatalf("step 2 stdin=%q, want %q", echoed2.Stdin, special+"\n")
	}
	if !slices.Equal(echoed2.Args, []string{special}) {
		t.Fatalf("step 2 args=%q, want [%q]", echoed2.Args, special)
	}
	if echoed2.PPID != os.Getpid() {
		t.Fatalf("step 2 PPID=%d, want %d (no shell)", echoed2.PPID, os.Getpid())
	}

	if err := json.Unmarshal([]byte(steps[3].(map[string]interface{})["output"].(string)), &echoed4); err != nil {
		t.Fatalf("decode step 4: %v", err)
	}
	if !slices.Equal(echoed4.Args, []string{"v=" + special}) {
		t.Fatalf("step 4 args=%q, want [%q]", echoed4.Args, "v="+special)
	}
	if echoed4.PPID != os.Getpid() {
		t.Fatalf("step 4 PPID=%d, want %d (no shell)", echoed4.PPID, os.Getpid())
	}
}

func TestMcpChainStopsCleanlyOnFailure(t *testing.T) {
	work := t.TempDir()
	s, _, _ := testMCPProgramServer(t, false)
	testMCPProgramKey(t, "full-local")

	step2 := func(marker string) map[string]interface{} {
		return map[string]interface{}{
			"id":      "second",
			"kind":    "program",
			"program": os.Args[0],
			"args":    chainHelperArgs(),
			"env": map[string]interface{}{
				mcpChainHelperEnv: "echo",
				mcpChainMarkerEnv: marker,
			},
		}
	}

	t.Run("program-nonzero", func(t *testing.T) {
		marker := filepath.Join(work, "m-nonzero")
		ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
			"cwd": work,
			"steps": []interface{}{
				map[string]interface{}{
					"id":      "first",
					"kind":    "program",
					"program": os.Args[0],
					"args":    chainHelperArgs(),
					"env": map[string]interface{}{
						mcpChainHelperEnv: "echo",
						mcpChainExitEnv:   "7",
					},
				},
				step2(marker),
			},
		})
		if isErr || ans["status"] != "defect" || ans["exitCode"] != float64(1) {
			t.Fatalf("expected defect/1, got isErr=%v ans=%v", isErr, ans)
		}
		data := ans["data"].(map[string]interface{})
		if data["failedStep"] != float64(1) || data["completedSteps"] != float64(0) || data["executedSteps"] != float64(1) {
			t.Fatalf("unexpected data: %v", data)
		}
		steps := data["steps"].([]interface{})
		if len(steps) != 1 || steps[0].(map[string]interface{})["exitCode"] != float64(7) {
			t.Fatalf("expected 1 step with exitCode 7, got %v", steps)
		}
		assertFileNotExists(t, marker, "step 2 must not start after step 1 exit 7")
	})

	t.Run("filedo-refusal", func(t *testing.T) {
		marker := filepath.Join(work, "m-filedo")
		missing := filepath.Join(work, "missing-file-1968.txt")
		ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
			"cwd": work,
			"steps": []interface{}{
				map[string]interface{}{
					"id":   "read-missing",
					"kind": "filedo",
					"tool": "read_text",
					"arguments": map[string]interface{}{
						"files": []string{missing},
					},
				},
				step2(marker),
			},
		})
		data := ans["data"].(map[string]interface{})
		if !isErr && ans["exitCode"] == float64(0) {
			t.Fatalf("expected failing filedo step, got ans=%v", ans)
		}
		if data["failedStep"] != float64(1) || data["executedSteps"] != float64(1) || len(data["steps"].([]interface{})) != 1 {
			t.Fatalf("unexpected data: %v", data)
		}
		assertFileNotExists(t, marker, "step 2 must not start after filedo refusal")
	})

	t.Run("timeout", func(t *testing.T) {
		marker := filepath.Join(work, "m-timeout")
		ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
			"cwd": work,
			"steps": []interface{}{
				map[string]interface{}{
					"id":      "slow",
					"kind":    "program",
					"program": os.Args[0],
					"args":    chainHelperArgs(),
					"timeout": "350ms",
					"env":     map[string]interface{}{mcpChainHelperEnv: "silent"},
				},
				step2(marker),
			},
		})
		data := ans["data"].(map[string]interface{})
		if !isErr || ans["exitCode"] != float64(2) || ans["reason"] != reasonTimeout || data["failedStep"] != float64(1) {
			t.Fatalf("expected timeout exit 2 failedStep 1, got isErr=%v ans=%v", isErr, ans)
		}
		assertFileNotExists(t, marker, "step 2 must not start after timeout")
	})

	t.Run("went-silent", func(t *testing.T) {
		marker := filepath.Join(work, "m-silent")
		ans, isErr := testMCPChainCall(t, s, map[string]interface{}{
			"cwd": work,
			"steps": []interface{}{
				map[string]interface{}{
					"id":             "quiet",
					"kind":           "program",
					"program":        os.Args[0],
					"args":           chainHelperArgs(),
					"timeout":        "5s",
					"silenceTimeout": "350ms",
					"env":            map[string]interface{}{mcpChainHelperEnv: "silent"},
				},
				step2(marker),
			},
		})
		data := ans["data"].(map[string]interface{})
		if !isErr || ans["exitCode"] != float64(2) || ans["reason"] != reasonWentSilent || data["failedStep"] != float64(1) {
			t.Fatalf("expected went-silent exit 2 failedStep 1, got isErr=%v ans=%v", isErr, ans)
		}
		assertFileNotExists(t, marker, "step 2 must not start after silence stop")
	})
}

func TestMcpChainPreflightRefusalBeforeStep1(t *testing.T) {
	work := t.TempDir()
	other := t.TempDir()
	s, _, _ := testMCPProgramServer(t, false)

	step1 := func(marker string) map[string]interface{} {
		return map[string]interface{}{
			"id":      "one",
			"kind":    "program",
			"program": os.Args[0],
			"args":    chainHelperArgs(),
			"cwd":     work,
			"env": map[string]interface{}{
				mcpChainHelperEnv: "echo",
				mcpChainMarkerEnv: marker,
			},
		}
	}

	k := testMCPProgramKey(t, "approved-list")
	testMCPProgramAddRule(t, k, "allow-helper", "allow", os.Args[0], 10, true, []string{work}, 30)

	cases := []struct {
		name       string
		steps      []interface{}
		wantCode   float64
		wantReason string
		wantFailed float64
		setup      func(t *testing.T)
	}{
		{
			name: "step2-policy-denied",
			steps: []interface{}{
				step1(filepath.Join(work, "pf-denied")),
				map[string]interface{}{
					"id":      "two",
					"kind":    "program",
					"program": "notepad.exe",
					"cwd":     work,
				},
			},
			wantCode:   12,
			wantReason: reasonPolicyDenied,
			wantFailed: 2,
		},
		{
			name: "step2-outside-folder",
			steps: []interface{}{
				step1(filepath.Join(work, "pf-folder")),
				map[string]interface{}{
					"id":      "two",
					"kind":    "program",
					"program": os.Args[0],
					"cwd":     other,
				},
			},
			wantCode:   12,
			wantReason: reasonOutsideFolder,
			wantFailed: 2,
		},
		{
			name: "step2-allow-args-false-with-ref",
			setup: func(t *testing.T) {
				rk := testMCPProgramKey(t, "rules")
				testMCPProgramAddRule(t, rk, "allow-helper", "allow", os.Args[0], 10, true, []string{work}, 30)
				testMCPProgramAddRule(t, rk, "no-args", "allow", "cmd-noargs-fake.exe", 20, false, []string{work}, 30)
			},
			steps: []interface{}{
				step1(filepath.Join(work, "pf-noargs")),
				map[string]interface{}{
					"id":      "two",
					"kind":    "program",
					"program": "cmd-noargs-fake.exe",
					"cwd":     work,
					"args":    []interface{}{map[string]interface{}{"from": "prev.stdout"}},
				},
			},
			wantCode:   12,
			wantReason: reasonPolicyDenied,
			wantFailed: 2,
		},
		{
			name: "step1-prev-ref-invalid",
			steps: []interface{}{
				map[string]interface{}{
					"id":        "one",
					"kind":      "program",
					"program":   os.Args[0],
					"cwd":       work,
					"stdinFrom": "prev.stdout",
				},
			},
			wantCode:   10,
			wantReason: reasonBadArgument,
			wantFailed: 1,
		},
		{
			name: "step1-forward-ref-invalid",
			steps: []interface{}{
				map[string]interface{}{
					"id":        "one",
					"kind":      "program",
					"program":   os.Args[0],
					"cwd":       work,
					"stdinFrom": "step:two.stdout",
					"env":       map[string]interface{}{mcpChainHelperEnv: "echo", mcpChainMarkerEnv: filepath.Join(work, "pf-fwd")},
				},
				map[string]interface{}{
					"id":      "two",
					"kind":    "program",
					"program": os.Args[0],
					"cwd":     work,
				},
			},
			wantCode:   10,
			wantReason: reasonBadArgument,
			wantFailed: 1,
		},
		{
			name: "step2-unknown-step-id",
			steps: []interface{}{
				step1(filepath.Join(work, "pf-unk")),
				map[string]interface{}{
					"id":        "two",
					"kind":      "program",
					"program":   os.Args[0],
					"cwd":       work,
					"stdinFrom": "step:ghost.stdout",
				},
			},
			wantCode:   10,
			wantReason: reasonBadArgument,
			wantFailed: 2,
		},
		{
			name: "step2-missing-secretEnv",
			steps: []interface{}{
				step1(filepath.Join(work, "pf-sec")),
				map[string]interface{}{
					"id":        "two",
					"kind":      "program",
					"program":   os.Args[0],
					"cwd":       work,
					"secretEnv": []string{"FILEDO_CHAIN_MISSING_SECRET_XYZ"},
				},
			},
			wantCode:   10,
			wantReason: reasonBadArgument,
			wantFailed: 2,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.setup != nil {
				tc.setup(t)
			} else {
				tk := testMCPProgramKey(t, "approved-list")
				testMCPProgramAddRule(t, tk, "allow-helper", "allow", os.Args[0], 10, true, []string{work}, 30)
			}
			ans, isErr := testMCPChainCall(t, s, map[string]interface{}{"steps": tc.steps})
			data := ans["data"].(map[string]interface{})
			if !isErr || ans["exitCode"] != tc.wantCode || ans["reason"] != tc.wantReason {
				t.Fatalf("got isErr=%v exit=%v reason=%v msg=%v, want %v/%v", isErr, ans["exitCode"], ans["reason"], ans["message"], tc.wantCode, tc.wantReason)
			}
			if data["failedStep"] != tc.wantFailed || data["executedSteps"] != float64(0) {
				t.Fatalf("expected failedStep=%v executedSteps=0, got %v", tc.wantFailed, data)
			}
			msg, _ := ans["message"].(string)
			wantStepText := "step " + strconv.Itoa(int(tc.wantFailed))
			if !strings.Contains(msg, wantStepText) {
				t.Errorf("message %q does not name %q", msg, wantStepText)
			}
			// Verify step 1 marker never appeared.
			if s1, ok := tc.steps[0].(map[string]interface{}); ok {
				if env, ok := s1["env"].(map[string]interface{}); ok {
					if m, ok := env[mcpChainMarkerEnv].(string); ok {
						assertFileNotExists(t, m, "step 1 must never start on pre-flight refusal")
					}
				}
			}
		})
	}
}

func TestMcpChainOutputCapAndMaskedHistory(t *testing.T) {
	work := t.TempDir()
	s, stateDir, _ := testMCPProgramServer(t, true) // noHistory=true must still record chain + program steps
	testMCPProgramKey(t, "full-local")

	// 1. Output cap > 64 KiB for both stdout and stderr with valid UTF-8.
	ansBig, errBig := testMCPChainCall(t, s, map[string]interface{}{
		"cwd": work,
		"steps": []interface{}{
			map[string]interface{}{
				"id":      "big",
				"kind":    "program",
				"program": os.Args[0],
				"args":    chainHelperArgs(),
				"env":     map[string]interface{}{mcpChainHelperEnv: "big"},
			},
		},
	})
	if errBig || ansBig["exitCode"] != float64(0) {
		t.Fatalf("big chain failed: isErr=%v ans=%v", errBig, ansBig)
	}
	stepBig := ansBig["data"].(map[string]interface{})["steps"].([]interface{})[0].(map[string]interface{})
	outStr := stepBig["output"].(string)
	errStr := stepBig["errorOutput"].(string)
	if len(outStr) == 0 || len(outStr) > supervise.MaxOutputChunkBytes || !utf8.ValidString(outStr) {
		t.Fatalf("stdout len=%d valid=%v exceeds 64 KiB cap", len(outStr), utf8.ValidString(outStr))
	}
	if len(errStr) == 0 || len(errStr) > supervise.MaxOutputChunkBytes || !utf8.ValidString(errStr) {
		t.Fatalf("stderr len=%d valid=%v exceeds 64 KiB cap", len(errStr), utf8.ValidString(errStr))
	}
	if stepBig["outputTruncated"] != true {
		t.Fatalf("expected outputTruncated=true: %v", stepBig)
	}

	// 2. Secret masking in both run-chain and run-program history records.
	const secretVal = "ChainUltraSecretToken5512"
	const inlinePass = "InlineChainSecret998"
	t.Setenv("FILEDO_TEST_CHAIN_SECRET", secretVal)

	ansSec, errSec := testMCPChainCall(t, s, map[string]interface{}{
		"cwd": work,
		"steps": []interface{}{
			map[string]interface{}{
				"id":      "s1",
				"kind":    "program",
				"program": os.Args[0],
				"args":    chainHelperArgs("--password="+inlinePass, secretVal),
				"env":     map[string]interface{}{mcpChainHelperEnv: "echo"},
				"secretEnv": []string{
					"FILEDO_TEST_CHAIN_SECRET",
				},
			},
		},
	})
	if errSec || ansSec["exitCode"] != float64(0) {
		t.Fatalf("secret chain failed: isErr=%v ans=%v", errSec, ansSec)
	}
	raw := string(rawTestHistory(t, stateDir))
	if !strings.Contains(raw, mcpProgramChainCommand) {
		t.Fatalf("missing run-chain history entry: %s", raw)
	}
	if !strings.Contains(raw, mcpProgramCommand) {
		t.Fatalf("missing run-program history entry: %s", raw)
	}
	if strings.Contains(raw, secretVal) {
		t.Fatalf("resolved secretEnv value leaked into history: %s", raw)
	}
	if strings.Contains(raw, inlinePass) {
		t.Fatalf("inline password leaked into history: %s", raw)
	}
	if !strings.Contains(raw, "***") {
		t.Fatalf("expected masked placeholder *** in history: %s", raw)
	}
}
